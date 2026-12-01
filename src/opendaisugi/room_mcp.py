"""Opt-in zero-dependency stdio JSON-RPC 2.0 MCP server for Willow rooms.

Pure Python 3.12 standard library only (no ``mcp`` extra required). Exposes
exactly four focused tools so GUI or desktop clients can keep tool context
minimal:

1. ``willow_view`` -- render a bounded (<= 32 KiB default) markdown or JSON view
2. ``willow_post`` -- append a room event (defaults to ``kind="bot_reply"``,
   fail-closed on summary; ``kind="human"`` auto-derives summary if omitted)
3. ``willow_show`` -- fetch verbatim full text or JSON of any event/blob
4. ``willow_sync`` -- sync using saved ``room.json`` remote or explicit transport

MCP owns ``stdout`` (newline-delimited JSON-RPC 2.0 messages). Diagnostics, if
any, are written exclusively to ``stderr``.
"""

from __future__ import annotations

import json
import sys
from collections.abc import Mapping
from pathlib import Path
from typing import Any, TextIO

from opendaisugi.room import (
    DEFAULT_MAX_VIEW_BYTES,
    MIN_VIEW_BYTES,
    VALID_KINDS,
    VALID_TRANSPORTS,
    RoomError,
    canonical_json,
    load_room,
    post_event,
    read_room_remote,
    room_dir,
    save_room_remote,
    sync_dir,
    sync_git,
    sync_http,
    sync_ssh,
    sync_with_remote,
    validate_room_name,
)

SERVER_NAME = "daisugi-willow"
SERVER_VERSION = "1.0.0"
DEFAULT_PROTOCOL_VERSION = "2024-11-05"
SUPPORTED_PROTOCOL_VERSIONS = frozenset({"2024-11-05", "2025-03-26", "2025-06-18"})

SERVER_INSTRUCTIONS = (
    "Willow BFT CRDT room tools. Use willow_view to read bounded room context, "
    "willow_post to append events (bot_reply and system require a 1-240 char "
    "single-line summary; human auto-derives one when omitted), willow_show to "
    "fetch verbatim event or blob content, and willow_sync to synchronize with "
    "the room remote."
)

JSONRPC_PARSE_ERROR = -32700
JSONRPC_INVALID_REQUEST = -32600
JSONRPC_METHOD_NOT_FOUND = -32601
JSONRPC_INVALID_PARAMS = -32602
JSONRPC_INTERNAL_ERROR = -32603


def _jsonrpc_result(req_id: Any, result: dict[str, Any]) -> dict[str, Any]:
    return {"jsonrpc": "2.0", "id": req_id, "result": result}


def _jsonrpc_error(
    req_id: Any,
    code: int,
    message: str,
    *,
    data: Any = None,
) -> dict[str, Any]:
    err: dict[str, Any] = {"code": code, "message": message}
    if data is not None:
        err["data"] = data
    return {"jsonrpc": "2.0", "id": req_id, "error": err}


def _tool_ok(text: str) -> dict[str, Any]:
    return {
        "content": [{"type": "text", "text": text}],
        "isError": False,
    }


def _tool_error(
    message: str,
    *,
    code: str = "room_error",
    hint: str | None = None,
) -> dict[str, Any]:
    payload: dict[str, Any] = {"ok": False, "code": code, "error": message}
    if hint:
        payload["hint"] = hint
    return {
        "content": [{"type": "text", "text": canonical_json(payload)}],
        "isError": True,
    }


def _tool_error_from_exc(exc: RoomError) -> dict[str, Any]:
    hint = exc.hint
    if exc.code == "room_not_found" and not hint:
        hint = "Initialize the room with 'daisugi willow init <room>' or 'daisugi willow join <uri>' first."
    return _tool_error(str(exc), code=exc.code, hint=hint)


def _opt_str(args: Mapping[str, Any], key: str) -> str | None:
    if key not in args or args[key] is None:
        return None
    val = args[key]
    if not isinstance(val, str):
        raise RoomError(f"{key!r} must be a string", code=f"invalid_{key}")
    return val


def _req_str(args: Mapping[str, Any], key: str, *, allow_empty: bool = False) -> str:
    if key not in args or args[key] is None:
        raise RoomError(f"missing required argument {key!r}", code=f"missing_{key}")
    val = args[key]
    if not isinstance(val, str):
        raise RoomError(f"{key!r} must be a string", code=f"invalid_{key}")
    if not allow_empty and not val.strip():
        raise RoomError(f"{key!r} must be a non-empty string", code=f"invalid_{key}")
    return val


class WillowMcpServer:
    """Stdlib JSON-RPC 2.0 MCP server exposing 4 focused Willow room tools."""

    def __init__(
        self,
        *,
        default_room: str | None = None,
        root: Path | str | None = None,
    ) -> None:
        self.default_room = validate_room_name(default_room) if default_room is not None else None
        self.root = Path(root) if root is not None else None

    def tool_definitions(self) -> list[dict[str, Any]]:
        room_prop: dict[str, Any] = {
            "type": "string",
            "description": (
                f"Room name (optional; defaults to {self.default_room!r})."
                if self.default_room is not None
                else "Willow room name."
            ),
        }
        room_req = [] if self.default_room is not None else ["room"]

        return [
            {
                "name": "willow_view",
                "description": (
                    "Render a bounded Willow room view (default <= 32 KiB) in markdown "
                    "or JSON, keeping event summaries intact while compacting large blobs."
                ),
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop,
                        "max_bytes": {
                            "type": "integer",
                            "default": DEFAULT_MAX_VIEW_BYTES,
                            "minimum": MIN_VIEW_BYTES,
                            "description": "Strict UTF-8 byte ceiling (default 32768).",
                        },
                        "format": {
                            "type": "string",
                            "enum": ["markdown", "json"],
                            "default": "markdown",
                            "description": "Output format: 'markdown' (default) or 'json'.",
                        },
                    },
                    "required": list(room_req),
                    "additionalProperties": False,
                },
            },
            {
                "name": "willow_post",
                "description": (
                    "Append an immutable event to a Willow room. Defaults to kind='bot_reply' "
                    "(requires a 1-240 char single-line summary or inline <summary>...</summary>). "
                    "When kind='human' and summary is omitted, a single-line summary is auto-derived."
                ),
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop,
                        "author": {
                            "type": "string",
                            "description": "Author identifier (bot or human name).",
                        },
                        "text": {
                            "type": "string",
                            "description": "Event body text (may end with <summary>...</summary>).",
                        },
                        "kind": {
                            "type": "string",
                            "enum": sorted(VALID_KINDS),
                            "default": "bot_reply",
                            "description": "Event kind (default 'bot_reply').",
                        },
                        "summary": {
                            "type": "string",
                            "description": "Single-line trimmed summary (1-240 chars). Required for bot_reply/system unless provided inline.",
                        },
                        "model": {
                            "type": "string",
                            "description": "Optional model identifier for bot replies.",
                        },
                        "reply_to": {
                            "type": "string",
                            "description": "Optional 24-hex parent event_id in causal before(u).",
                        },
                    },
                    "required": [*room_req, "author", "text"],
                    "additionalProperties": False,
                },
            },
            {
                "name": "willow_show",
                "description": (
                    "Fetch full verbatim text or complete JSON of any room event or "
                    "compacted blob by full 24-hex event_id or unambiguous >= 4-char hex prefix."
                ),
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop,
                        "event_id": {
                            "type": "string",
                            "description": "Full 24-hex event_id or unambiguous >= 4-char hex prefix.",
                        },
                        "format": {
                            "type": "string",
                            "enum": ["text", "json"],
                            "default": "text",
                            "description": "Output format: 'text' (default) or 'json'.",
                        },
                    },
                    "required": [*room_req, "event_id"],
                    "additionalProperties": False,
                },
            },
            {
                "name": "willow_sync",
                "description": (
                    "Synchronize a Willow room using its saved room.json remote (omit "
                    "remote_kind and target) or an explicit git, ssh, http, or dir remote."
                ),
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop,
                        "remote_kind": {
                            "type": "string",
                            "enum": sorted(VALID_TRANSPORTS),
                            "description": "Explicit transport: git, ssh, http, or dir.",
                        },
                        "target": {
                            "type": "string",
                            "description": "Remote URL, SSH target, or directory path.",
                        },
                        "branch": {
                            "type": "string",
                            "description": "Git branch name (default 'main').",
                        },
                        "auth_token": {
                            "type": "string",
                            "description": "Optional Bearer token for HTTP relay sync.",
                        },
                        "save": {
                            "type": "boolean",
                            "default": True,
                            "description": "Persist explicit remote to room.json (default true).",
                        },
                    },
                    "required": list(room_req),
                    "additionalProperties": False,
                },
            },
        ]

    def _resolve_room_dir(self, args: Mapping[str, Any]) -> tuple[str, Path]:
        raw_room = args.get("room")
        if raw_room is None or (isinstance(raw_room, str) and not raw_room.strip()):
            if self.default_room is None:
                raise RoomError(
                    "missing required 'room' argument",
                    code="missing_room",
                    hint="Pass 'room' in tool arguments or launch with 'daisugi willow mcp --room <name>'.",
                )
            room_name = self.default_room
        elif isinstance(raw_room, str):
            room_name = validate_room_name(raw_room.strip())
        else:
            raise RoomError("'room' must be a string", code="invalid_room_name")
        return room_name, room_dir(room_name, root=self.root)

    def _tool_willow_view(self, args: Mapping[str, Any]) -> dict[str, Any]:
        _, rdir = self._resolve_room_dir(args)
        raw_max = args.get("max_bytes", DEFAULT_MAX_VIEW_BYTES)
        if raw_max is None:
            max_bytes = DEFAULT_MAX_VIEW_BYTES
        elif isinstance(raw_max, bool) or not isinstance(raw_max, int):
            raise RoomError(
                f"max_bytes must be an integer >= {MIN_VIEW_BYTES}",
                code="invalid_max_bytes",
            )
        else:
            max_bytes = raw_max

        fmt = args.get("format", "markdown")
        if fmt is None:
            fmt = "markdown"
        if not isinstance(fmt, str) or fmt not in ("markdown", "md", "json"):
            raise RoomError(
                f"unsupported format {fmt!r}: expected 'markdown' or 'json'",
                code="invalid_format",
            )

        room = load_room(rdir)
        if fmt == "json":
            return _tool_ok(canonical_json(room.render_view(max_bytes=max_bytes)))
        return _tool_ok(room.render_markdown(max_bytes=max_bytes))

    def _tool_willow_post(self, args: Mapping[str, Any]) -> dict[str, Any]:
        _, rdir = self._resolve_room_dir(args)
        author = _req_str(args, "author", allow_empty=False)
        text = _req_str(args, "text", allow_empty=True)
        kind = _opt_str(args, "kind")
        if kind is None:
            kind = "bot_reply"
        summary = _opt_str(args, "summary")
        model = _opt_str(args, "model")
        reply_to = _opt_str(args, "reply_to")

        ev = post_event(
            rdir,
            author=author,
            text=text,
            summary=summary,
            kind=kind,
            reply_to=reply_to,
            model=model,
        )
        room = load_room(rdir)
        result = {
            "ok": True,
            "room_id": ev.room_id,
            "event_id": ev.event_id,
            "author": ev.author,
            "kind": ev.kind,
            "summary": ev.payload.get("summary", ""),
            "digest": room.digest(),
            "heads": room.heads(),
        }
        return _tool_ok(canonical_json(result))

    def _tool_willow_show(self, args: Mapping[str, Any]) -> dict[str, Any]:
        _, rdir = self._resolve_room_dir(args)
        event_id = _req_str(args, "event_id", allow_empty=False)
        fmt = args.get("format", "text")
        if fmt is None:
            fmt = "text"
        if not isinstance(fmt, str) or fmt not in ("text", "json"):
            raise RoomError(
                f"unsupported format {fmt!r}: expected 'text' or 'json'",
                code="invalid_format",
            )

        room = load_room(rdir)
        ev = room.get_event(event_id)
        if fmt == "json":
            return _tool_ok(canonical_json(ev.to_dict()))
        return _tool_ok(str(ev.payload.get("text", "")))

    def _tool_willow_sync(self, args: Mapping[str, Any]) -> dict[str, Any]:
        _, rdir = self._resolve_room_dir(args)
        remote_kind = _opt_str(args, "remote_kind")
        target = _opt_str(args, "target")
        branch = _opt_str(args, "branch")
        auth_token = _opt_str(args, "auth_token")
        raw_save = args.get("save", True)
        if raw_save is None:
            save = True
        elif not isinstance(raw_save, bool):
            raise RoomError("'save' must be a boolean", code="invalid_save")
        else:
            save = raw_save

        if (remote_kind is None) != (target is None):
            raise RoomError(
                "provide both 'remote_kind' and 'target', or omit both to use the saved remote",
                code="invalid_remote",
                hint="Omit remote_kind and target for flagless sync, or pass both explicitly.",
            )

        if remote_kind is None:
            saved = read_room_remote(rdir)
            if saved is None:
                raise RoomError(
                    "no saved remote in room.json",
                    code="no_saved_remote",
                    hint="Provide remote_kind ('git'|'ssh'|'http'|'dir') and target, or join/sync the room first.",
                )
            if auth_token is not None and saved.get("transport") == "http":
                saved = dict(saved, auth_token=auth_token)
            res = sync_with_remote(rdir, saved)
        else:
            assert target is not None
            if remote_kind not in VALID_TRANSPORTS:
                raise RoomError(
                    f"invalid remote_kind {remote_kind!r}: expected one of {sorted(VALID_TRANSPORTS)}",
                    code="invalid_transport",
                )
            if remote_kind == "git":
                eff_branch = branch or "main"
                res = sync_git(rdir, target, branch=eff_branch)
                if save:
                    save_room_remote(rdir, "git", target, branch=eff_branch)
            elif remote_kind == "ssh":
                res = sync_ssh(rdir, target)
                if save:
                    save_room_remote(rdir, "ssh", target)
            elif remote_kind == "dir":
                res = sync_dir(rdir, target)
                if save:
                    save_room_remote(rdir, "dir", target)
            else:
                res = sync_http(rdir, target, token=auth_token)
                if save:
                    save_room_remote(rdir, "http", target, auth_token=auth_token)

        return _tool_ok(canonical_json({"ok": True, **res.to_dict()}))

    def call_tool(self, name: str, arguments: Mapping[str, Any]) -> dict[str, Any] | None:
        """Dispatch a tool call. Returns ``None`` if ``name`` is unknown."""
        handlers = {
            "willow_view": self._tool_willow_view,
            "willow_post": self._tool_willow_post,
            "willow_show": self._tool_willow_show,
            "willow_sync": self._tool_willow_sync,
        }
        handler = handlers.get(name)
        if handler is None:
            return None
        try:
            return handler(arguments)
        except RoomError as exc:
            return _tool_error_from_exc(exc)

    def handle_message(self, msg: Any) -> dict[str, Any] | None:
        """Process one decoded JSON-RPC 2.0 message and return a response or ``None``."""
        if not isinstance(msg, dict):
            return _jsonrpc_error(None, JSONRPC_INVALID_REQUEST, "Invalid Request: expected object")

        is_notification = "id" not in msg
        req_id = msg.get("id")
        method = msg.get("method")

        if msg.get("jsonrpc") != "2.0" or not isinstance(method, str) or not method:
            if is_notification:
                return None
            return _jsonrpc_error(req_id, JSONRPC_INVALID_REQUEST, "Invalid Request")

        if method in ("notifications/initialized", "notifications/cancelled") or (
            is_notification and method.startswith("notifications/")
        ):
            return None

        if method == "initialize":
            params = msg.get("params")
            client_proto = params.get("protocolVersion") if isinstance(params, dict) else None
            proto = (
                client_proto
                if isinstance(client_proto, str) and client_proto in SUPPORTED_PROTOCOL_VERSIONS
                else DEFAULT_PROTOCOL_VERSION
            )
            return _jsonrpc_result(
                req_id,
                {
                    "protocolVersion": proto,
                    "capabilities": {"tools": {}},
                    "serverInfo": {
                        "name": SERVER_NAME,
                        "version": SERVER_VERSION,
                    },
                    "instructions": SERVER_INSTRUCTIONS,
                },
            )

        if method == "ping":
            return _jsonrpc_result(req_id, {})

        if method == "tools/list":
            return _jsonrpc_result(req_id, {"tools": self.tool_definitions()})

        if method == "tools/call":
            params = msg.get("params")
            if not isinstance(params, dict):
                return _jsonrpc_error(
                    req_id, JSONRPC_INVALID_PARAMS, "Invalid params: expected object"
                )
            name = params.get("name")
            if not isinstance(name, str) or not name:
                return _jsonrpc_error(
                    req_id,
                    JSONRPC_INVALID_PARAMS,
                    "Invalid params: 'name' must be a non-empty string",
                )
            arguments = params.get("arguments")
            if arguments is None:
                arguments = {}
            if not isinstance(arguments, dict):
                return _jsonrpc_error(
                    req_id,
                    JSONRPC_INVALID_PARAMS,
                    "Invalid params: 'arguments' must be an object",
                )
            result = self.call_tool(name, arguments)
            if result is None:
                return _jsonrpc_error(req_id, JSONRPC_INVALID_PARAMS, f"Unknown tool: {name}")
            return _jsonrpc_result(req_id, result)

        if is_notification:
            return None
        return _jsonrpc_error(req_id, JSONRPC_METHOD_NOT_FOUND, f"Method not found: {method}")

    def serve(
        self,
        stdin: TextIO | None = None,
        stdout: TextIO | None = None,
        stderr: TextIO | None = None,
    ) -> None:
        """Serve newline-delimited JSON-RPC 2.0 MCP requests over stdio until EOF."""
        in_stream = sys.stdin if stdin is None else stdin
        out_stream = sys.stdout if stdout is None else stdout
        err_stream = sys.stderr if stderr is None else stderr

        def _write(obj: dict[str, Any]) -> None:
            out_stream.write(json.dumps(obj, ensure_ascii=False, separators=(",", ":")) + "\n")
            out_stream.flush()

        try:
            for raw_line in in_stream:
                line = raw_line.strip()
                if not line:
                    continue
                try:
                    decoded = json.loads(line)
                except json.JSONDecodeError as exc:
                    _write(_jsonrpc_error(None, JSONRPC_PARSE_ERROR, f"Parse error: {exc}"))
                    continue
                try:
                    response = self.handle_message(decoded)
                except Exception as exc:  # pragma: no cover - defensive boundary
                    err_stream.write(f"willow mcp internal error: {exc}\n")
                    err_stream.flush()
                    if isinstance(decoded, dict) and "id" in decoded:
                        _write(
                            _jsonrpc_error(
                                decoded["id"],
                                JSONRPC_INTERNAL_ERROR,
                                f"Internal error: {exc}",
                            )
                        )
                    continue
                if response is not None:
                    _write(response)
        except KeyboardInterrupt:
            return


def serve_stdio(
    *,
    default_room: str | None = None,
    root: Path | str | None = None,
    stdin: TextIO | None = None,
    stdout: TextIO | None = None,
    stderr: TextIO | None = None,
) -> None:
    """Create and run a ``WillowMcpServer`` over stdio."""
    server = WillowMcpServer(default_room=default_room, root=root)
    server.serve(stdin=stdin, stdout=stdout, stderr=stderr)
