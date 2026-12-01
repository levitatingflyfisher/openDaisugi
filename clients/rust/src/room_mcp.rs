//! Opt-in zero-new-crate stdio JSON-RPC 2.0 MCP server for Willow rooms.
//!
//! Exposes exactly four focused tools so GUI or desktop clients can keep tool
//! context minimal:
//!
//! 1. `willow_view` -- render a bounded (<= 32 KiB default) markdown or JSON view
//! 2. `willow_post` -- append a room event (defaults to `kind="bot_reply"`,
//!    fail-closed on summary; `kind="human"` auto-derives summary if omitted)
//! 3. `willow_show` -- fetch verbatim full text or JSON of any event/blob
//! 4. `willow_sync` -- sync using saved `room.json` remote or explicit transport
//!
//! MCP owns `stdout` (newline-delimited JSON-RPC 2.0 messages). Diagnostics, if
//! any, must never be written to `stdout`.

use std::collections::HashMap;
use std::io::{self, BufRead, Write};
use std::path::{Path, PathBuf};

use serde_json::{json, Map, Value};

use crate::room::{
    self, canonical_json, RoomError, DEFAULT_HTTP_TIMEOUT_SECS, DEFAULT_MAX_PUSH_RETRIES,
    DEFAULT_MAX_VIEW_BYTES, MIN_VIEW_BYTES, VALID_KINDS, VALID_TRANSPORTS,
};

pub const SERVER_NAME: &str = "daisugi-willow";
pub const SERVER_VERSION: &str = "1.0.0";
pub const DEFAULT_PROTOCOL_VERSION: &str = "2024-11-05";
pub const SUPPORTED_PROTOCOL_VERSIONS: &[&str] = &["2024-11-05", "2025-03-26", "2025-06-18"];

pub const SERVER_INSTRUCTIONS: &str = "Willow BFT CRDT room tools. Use willow_view to read bounded room context, willow_post to append events (bot_reply and system require a 1-240 char single-line summary; human auto-derives one when omitted), willow_show to fetch verbatim event or blob content, and willow_sync to synchronize with the room remote.";

pub const JSONRPC_PARSE_ERROR: i64 = -32700;
pub const JSONRPC_INVALID_REQUEST: i64 = -32600;
pub const JSONRPC_METHOD_NOT_FOUND: i64 = -32601;
pub const JSONRPC_INVALID_PARAMS: i64 = -32602;
pub const JSONRPC_INTERNAL_ERROR: i64 = -32603;

fn jsonrpc_result(req_id: Value, result: Value) -> Value {
    json!({
        "jsonrpc": "2.0",
        "id": req_id,
        "result": result,
    })
}

fn jsonrpc_error(req_id: Value, code: i64, message: &str, data: Option<Value>) -> Value {
    let mut err = Map::new();
    err.insert("code".into(), Value::Number(code.into()));
    err.insert("message".into(), Value::String(message.to_string()));
    if let Some(d) = data {
        err.insert("data".into(), d);
    }
    json!({
        "jsonrpc": "2.0",
        "id": req_id,
        "error": Value::Object(err),
    })
}

fn tool_ok(text: &str) -> Value {
    json!({
        "content": [{"type": "text", "text": text}],
        "isError": false,
    })
}

fn tool_error(message: &str, code: &str, hint: Option<&str>) -> Value {
    let mut payload = Map::new();
    payload.insert("ok".into(), Value::Bool(false));
    payload.insert("code".into(), Value::String(code.to_string()));
    payload.insert("error".into(), Value::String(message.to_string()));
    if let Some(h) = hint {
        if !h.is_empty() {
            payload.insert("hint".into(), Value::String(h.to_string()));
        }
    }
    json!({
        "content": [{"type": "text", "text": canonical_json(&Value::Object(payload))}],
        "isError": true,
    })
}

fn tool_error_from_err(err: &RoomError) -> Value {
    let hint = match (err.code(), err.hint()) {
        ("room_not_found", None) | ("room_not_found", Some("")) => Some(
            "Initialize the room with 'daisugi willow init <room>' or 'daisugi willow join <uri>' first.",
        ),
        (_, h) => h,
    };
    tool_error(err.message(), err.code(), hint)
}

fn opt_str<'a>(args: &'a Map<String, Value>, key: &str) -> Result<Option<&'a str>, RoomError> {
    match args.get(key) {
        None | Some(Value::Null) => Ok(None),
        Some(Value::String(s)) => Ok(Some(s.as_str())),
        Some(_) => Err(RoomError::with_code(
            format!("'{key}' must be a string"),
            format!("invalid_{key}"),
        )),
    }
}

fn req_str<'a>(
    args: &'a Map<String, Value>,
    key: &str,
    allow_empty: bool,
) -> Result<&'a str, RoomError> {
    let val = match args.get(key) {
        None | Some(Value::Null) => {
            return Err(RoomError::with_code(
                format!("missing required argument '{key}'"),
                format!("missing_{key}"),
            ));
        }
        Some(v) => v,
    };
    let Some(s) = val.as_str() else {
        return Err(RoomError::with_code(
            format!("'{key}' must be a string"),
            format!("invalid_{key}"),
        ));
    };
    if !allow_empty && s.trim().is_empty() {
        return Err(RoomError::with_code(
            format!("'{key}' must be a non-empty string"),
            format!("invalid_{key}"),
        ));
    }
    Ok(s)
}

/// Zero-new-crate JSON-RPC 2.0 MCP server exposing 4 focused Willow room tools.
#[derive(Debug, Clone)]
pub struct WillowMcpServer {
    pub default_room: Option<String>,
    pub root: Option<PathBuf>,
    env: Option<HashMap<String, String>>,
    home: Option<String>,
}

impl WillowMcpServer {
    pub fn new(default_room: Option<&str>, root: Option<&Path>) -> Result<Self, RoomError> {
        Self::with_env(default_room, root, None, None)
    }

    pub fn with_env(
        default_room: Option<&str>,
        root: Option<&Path>,
        env: Option<&HashMap<String, String>>,
        home: Option<&str>,
    ) -> Result<Self, RoomError> {
        let validated_room = match default_room {
            Some(name) => Some(room::validate_room_name(name)?.to_string()),
            None => None,
        };
        Ok(Self {
            default_room: validated_room,
            root: root.map(Path::to_path_buf),
            env: env.cloned(),
            home: home.map(str::to_string),
        })
    }

    pub fn tool_definitions(&self) -> Vec<Value> {
        let room_desc = match &self.default_room {
            Some(r) => format!("Room name (optional; defaults to '{r}')."),
            None => "Willow room name.".to_string(),
        };
        let room_prop = json!({
            "type": "string",
            "description": room_desc,
        });
        let room_req: Vec<&str> = if self.default_room.is_some() {
            Vec::new()
        } else {
            vec!["room"]
        };

        let mut post_req = room_req.clone();
        post_req.push("author");
        post_req.push("text");

        let mut show_req = room_req.clone();
        show_req.push("event_id");

        vec![
            json!({
                "name": "willow_view",
                "description": "Render a bounded Willow room view (default <= 32 KiB) in markdown or JSON, keeping event summaries intact while compacting large blobs.",
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop.clone(),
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
                    "required": room_req.clone(),
                    "additionalProperties": false,
                },
            }),
            json!({
                "name": "willow_post",
                "description": "Append an immutable event to a Willow room. Defaults to kind='bot_reply' (requires a 1-240 char single-line summary or inline <summary>...</summary>). When kind='human' and summary is omitted, a single-line summary is auto-derived.",
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop.clone(),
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
                            "enum": VALID_KINDS,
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
                    "required": post_req,
                    "additionalProperties": false,
                },
            }),
            json!({
                "name": "willow_show",
                "description": "Fetch full verbatim text or complete JSON of any room event or compacted blob by full 24-hex event_id or unambiguous >= 4-char hex prefix.",
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop.clone(),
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
                    "required": show_req,
                    "additionalProperties": false,
                },
            }),
            json!({
                "name": "willow_sync",
                "description": "Synchronize a Willow room using its saved room.json remote (omit remote_kind and target) or an explicit git, ssh, http, or dir remote.",
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "room": room_prop,
                        "remote_kind": {
                            "type": "string",
                            "enum": VALID_TRANSPORTS,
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
                            "default": true,
                            "description": "Persist explicit remote to room.json (default true).",
                        },
                    },
                    "required": room_req,
                    "additionalProperties": false,
                },
            }),
        ]
    }

    fn resolve_room_dir(&self, args: &Map<String, Value>) -> Result<(String, PathBuf), RoomError> {
        let room_name = match args.get("room") {
            None | Some(Value::Null) => match &self.default_room {
                Some(r) => r.clone(),
                None => {
                    return Err(RoomError::with_code_hint(
                        "missing required 'room' argument",
                        "missing_room",
                        "Pass 'room' in tool arguments or launch with 'daisugi willow mcp --room <name>'.",
                    ));
                }
            },
            Some(Value::String(s)) if s.trim().is_empty() => match &self.default_room {
                Some(r) => r.clone(),
                None => {
                    return Err(RoomError::with_code_hint(
                        "missing required 'room' argument",
                        "missing_room",
                        "Pass 'room' in tool arguments or launch with 'daisugi willow mcp --room <name>'.",
                    ));
                }
            },
            Some(Value::String(s)) => room::validate_room_name(s.trim())?.to_string(),
            Some(_) => {
                return Err(RoomError::with_code(
                    "'room' must be a string",
                    "invalid_room_name",
                ));
            }
        };
        let rdir = room::room_dir(
            &room_name,
            self.root.as_deref(),
            self.env.as_ref(),
            self.home.as_deref(),
        )?;
        Ok((room_name, rdir))
    }

    fn tool_willow_view(&self, args: &Map<String, Value>) -> Result<Value, RoomError> {
        let (_, rdir) = self.resolve_room_dir(args)?;
        let max_bytes: usize = match args.get("max_bytes") {
            None | Some(Value::Null) => DEFAULT_MAX_VIEW_BYTES,
            Some(Value::Number(n)) => {
                if let Some(u) = n.as_u64() {
                    u as usize
                } else if let Some(i) = n.as_i64() {
                    return Err(RoomError::err(format!(
                        "max_bytes must be >= {MIN_VIEW_BYTES}, got {i}"
                    )));
                } else {
                    return Err(RoomError::with_code(
                        format!("max_bytes must be an integer >= {MIN_VIEW_BYTES}"),
                        "invalid_max_bytes",
                    ));
                }
            }
            Some(_) => {
                return Err(RoomError::with_code(
                    format!("max_bytes must be an integer >= {MIN_VIEW_BYTES}"),
                    "invalid_max_bytes",
                ));
            }
        };

        let fmt = match args.get("format") {
            None | Some(Value::Null) => "markdown",
            Some(Value::String(s)) => s.as_str(),
            Some(other) => {
                return Err(RoomError::with_code(
                    format!("unsupported format {other}: expected 'markdown' or 'json'"),
                    "invalid_format",
                ));
            }
        };
        if !matches!(fmt, "markdown" | "md" | "json") {
            return Err(RoomError::with_code(
                format!("unsupported format {fmt:?}: expected 'markdown' or 'json'"),
                "invalid_format",
            ));
        }

        let r = room::load_room(&rdir)?;
        if fmt == "json" {
            let view = r.render_view(max_bytes)?;
            return Ok(tool_ok(&canonical_json(&view)));
        }
        let md = r.render_markdown(max_bytes)?;
        Ok(tool_ok(&md))
    }

    fn tool_willow_post(&self, args: &Map<String, Value>) -> Result<Value, RoomError> {
        let (_, rdir) = self.resolve_room_dir(args)?;
        let author = req_str(args, "author", false)?;
        let text = req_str(args, "text", true)?;
        let kind = opt_str(args, "kind")?.unwrap_or("bot_reply");
        let summary = opt_str(args, "summary")?;
        let model = opt_str(args, "model")?;
        let reply_to = opt_str(args, "reply_to")?;

        let ev = room::post_event(&rdir, author, text, summary, kind, reply_to, model, None)?;
        let r = room::load_room(&rdir)?;
        let sum_str = ev
            .payload
            .get("summary")
            .and_then(|v| v.as_str())
            .unwrap_or("");
        let result = json!({
            "ok": true,
            "room_id": ev.room_id,
            "event_id": ev.event_id,
            "author": ev.author,
            "kind": ev.kind,
            "summary": sum_str,
            "digest": r.digest(),
            "heads": r.heads(),
        });
        Ok(tool_ok(&canonical_json(&result)))
    }

    fn tool_willow_show(&self, args: &Map<String, Value>) -> Result<Value, RoomError> {
        let (_, rdir) = self.resolve_room_dir(args)?;
        let event_id = req_str(args, "event_id", false)?;
        let fmt = match args.get("format") {
            None | Some(Value::Null) => "text",
            Some(Value::String(s)) => s.as_str(),
            Some(other) => {
                return Err(RoomError::with_code(
                    format!("unsupported format {other}: expected 'text' or 'json'"),
                    "invalid_format",
                ));
            }
        };
        if !matches!(fmt, "text" | "json") {
            return Err(RoomError::with_code(
                format!("unsupported format {fmt:?}: expected 'text' or 'json'"),
                "invalid_format",
            ));
        }

        let r = room::load_room(&rdir)?;
        let ev = r.get_event(event_id)?;
        if fmt == "json" {
            return Ok(tool_ok(&canonical_json(&ev.to_value())));
        }
        let text = ev
            .payload
            .get("text")
            .and_then(|v| match v {
                Value::String(s) => Some(s.clone()),
                Value::Null => Some(String::new()),
                other => Some(other.to_string()),
            })
            .unwrap_or_default();
        Ok(tool_ok(&text))
    }

    fn tool_willow_sync(&self, args: &Map<String, Value>) -> Result<Value, RoomError> {
        let (_, rdir) = self.resolve_room_dir(args)?;
        let remote_kind = opt_str(args, "remote_kind")?;
        let target = opt_str(args, "target")?;
        let branch = opt_str(args, "branch")?;
        let auth_token = opt_str(args, "auth_token")?;
        let save = match args.get("save") {
            None | Some(Value::Null) => true,
            Some(Value::Bool(b)) => *b,
            Some(_) => {
                return Err(RoomError::with_code(
                    "'save' must be a boolean",
                    "invalid_save",
                ));
            }
        };

        if remote_kind.is_some() != target.is_some() {
            return Err(RoomError::with_code_hint(
                "provide both 'remote_kind' and 'target', or omit both to use the saved remote",
                "invalid_remote",
                "Omit remote_kind and target for flagless sync, or pass both explicitly.",
            ));
        }

        let res = if let (Some(rk), Some(tgt)) = (remote_kind, target) {
            if !VALID_TRANSPORTS.contains(&rk) {
                return Err(RoomError::with_code(
                    format!(
                        "invalid remote_kind {rk:?}: expected one of {:?}",
                        VALID_TRANSPORTS
                    ),
                    "invalid_transport",
                ));
            }
            match rk {
                "git" => {
                    let eff_branch = branch.filter(|b| !b.is_empty()).unwrap_or("main");
                    let r = room::sync_git(&rdir, tgt, eff_branch, DEFAULT_MAX_PUSH_RETRIES)?;
                    if save {
                        room::save_room_remote(&rdir, "git", tgt, Some(eff_branch), None)?;
                    }
                    r
                }
                "ssh" => {
                    let r = room::sync_ssh(&rdir, tgt)?;
                    if save {
                        room::save_room_remote(&rdir, "ssh", tgt, None, None)?;
                    }
                    r
                }
                "dir" => {
                    let r = room::sync_dir(&rdir, Path::new(tgt))?;
                    if save {
                        room::save_room_remote(&rdir, "dir", tgt, None, None)?;
                    }
                    r
                }
                "http" => {
                    let r = room::sync_http(&rdir, tgt, auth_token, DEFAULT_HTTP_TIMEOUT_SECS)?;
                    if save {
                        room::save_room_remote(&rdir, "http", tgt, None, auth_token)?;
                    }
                    r
                }
                _ => unreachable!(),
            }
        } else {
            let Some(mut saved) = room::read_room_remote(&rdir)? else {
                return Err(RoomError::with_code_hint(
                    "no saved remote in room.json",
                    "no_saved_remote",
                    "Provide remote_kind ('git'|'ssh'|'http'|'dir') and target, or join/sync the room first.",
                ));
            };
            if let Some(tok) = auth_token {
                if saved.transport == "http" {
                    saved.auth_token = if tok.is_empty() {
                        None
                    } else {
                        Some(tok.to_string())
                    };
                }
            }
            room::sync_with_remote(&rdir, &saved, DEFAULT_HTTP_TIMEOUT_SECS)?
        };

        let mut obj = match res.to_value() {
            Value::Object(m) => m,
            _ => unreachable!(),
        };
        obj.insert("ok".into(), Value::Bool(true));
        Ok(tool_ok(&canonical_json(&Value::Object(obj))))
    }

    /// Dispatch a tool call. Returns `None` if `name` is unknown.
    pub fn call_tool(&self, name: &str, arguments: &Map<String, Value>) -> Option<Value> {
        let res = match name {
            "willow_view" => self.tool_willow_view(arguments),
            "willow_post" => self.tool_willow_post(arguments),
            "willow_show" => self.tool_willow_show(arguments),
            "willow_sync" => self.tool_willow_sync(arguments),
            _ => return None,
        };
        match res {
            Ok(v) => Some(v),
            Err(err) => Some(tool_error_from_err(&err)),
        }
    }

    /// Process one decoded JSON-RPC 2.0 message and return a response or `None`.
    pub fn handle_message(&self, msg: &Value) -> Option<Value> {
        let Some(obj) = msg.as_object() else {
            return Some(jsonrpc_error(
                Value::Null,
                JSONRPC_INVALID_REQUEST,
                "Invalid Request: expected object",
                None,
            ));
        };

        let is_notification = !obj.contains_key("id");
        let req_id = obj.get("id").cloned().unwrap_or(Value::Null);
        let jsonrpc_ok = obj.get("jsonrpc").and_then(|v| v.as_str()) == Some("2.0");
        let method = obj
            .get("method")
            .and_then(|v| v.as_str())
            .filter(|s| !s.is_empty());

        if !jsonrpc_ok || method.is_none() {
            if is_notification {
                return None;
            }
            return Some(jsonrpc_error(
                req_id,
                JSONRPC_INVALID_REQUEST,
                "Invalid Request",
                None,
            ));
        }

        let method = method.unwrap();
        if matches!(
            method,
            "notifications/initialized" | "notifications/cancelled"
        ) || (is_notification && method.starts_with("notifications/"))
        {
            return None;
        }

        match method {
            "initialize" => {
                let client_proto = obj
                    .get("params")
                    .and_then(|v| v.as_object())
                    .and_then(|p| p.get("protocolVersion"))
                    .and_then(|v| v.as_str());
                let proto = match client_proto {
                    Some(p) if SUPPORTED_PROTOCOL_VERSIONS.contains(&p) => p,
                    _ => DEFAULT_PROTOCOL_VERSION,
                };
                Some(jsonrpc_result(
                    req_id,
                    json!({
                        "protocolVersion": proto,
                        "capabilities": {"tools": {}},
                        "serverInfo": {
                            "name": SERVER_NAME,
                            "version": SERVER_VERSION,
                        },
                        "instructions": SERVER_INSTRUCTIONS,
                    }),
                ))
            }
            "ping" => Some(jsonrpc_result(req_id, json!({}))),
            "tools/list" => Some(jsonrpc_result(
                req_id,
                json!({"tools": self.tool_definitions()}),
            )),
            "tools/call" => {
                let Some(params) = obj.get("params").and_then(|v| v.as_object()) else {
                    return Some(jsonrpc_error(
                        req_id,
                        JSONRPC_INVALID_PARAMS,
                        "Invalid params: expected object",
                        None,
                    ));
                };
                let name = params
                    .get("name")
                    .and_then(|v| v.as_str())
                    .filter(|s| !s.is_empty());
                let Some(tool_name) = name else {
                    return Some(jsonrpc_error(
                        req_id,
                        JSONRPC_INVALID_PARAMS,
                        "Invalid params: 'name' must be a non-empty string",
                        None,
                    ));
                };
                let empty_args = Map::new();
                let arguments = match params.get("arguments") {
                    None | Some(Value::Null) => &empty_args,
                    Some(Value::Object(m)) => m,
                    Some(_) => {
                        return Some(jsonrpc_error(
                            req_id,
                            JSONRPC_INVALID_PARAMS,
                            "Invalid params: 'arguments' must be an object",
                            None,
                        ));
                    }
                };
                match self.call_tool(tool_name, arguments) {
                    None => Some(jsonrpc_error(
                        req_id,
                        JSONRPC_INVALID_PARAMS,
                        &format!("Unknown tool: {tool_name}"),
                        None,
                    )),
                    Some(result) => Some(jsonrpc_result(req_id, result)),
                }
            }
            _ => {
                if is_notification {
                    None
                } else {
                    Some(jsonrpc_error(
                        req_id,
                        JSONRPC_METHOD_NOT_FOUND,
                        &format!("Method not found: {method}"),
                        None,
                    ))
                }
            }
        }
    }

    /// Serve newline-delimited JSON-RPC 2.0 MCP requests over reader/writer until EOF.
    pub fn serve<R: BufRead, W: Write>(&self, mut reader: R, mut writer: W) -> io::Result<()> {
        let mut raw_line = String::new();
        loop {
            raw_line.clear();
            let n = reader.read_line(&mut raw_line)?;
            if n == 0 {
                break;
            }
            let line = raw_line.trim();
            if line.is_empty() {
                continue;
            }
            let decoded: Value = match serde_json::from_str(line) {
                Ok(v) => v,
                Err(exc) => {
                    let err_resp = jsonrpc_error(
                        Value::Null,
                        JSONRPC_PARSE_ERROR,
                        &format!("Parse error: {exc}"),
                        None,
                    );
                    if let Err(e) = write_jsonrpc_line(&mut writer, &err_resp) {
                        if e.kind() == io::ErrorKind::BrokenPipe {
                            return Ok(());
                        }
                        return Err(e);
                    }
                    continue;
                }
            };
            if let Some(response) = self.handle_message(&decoded) {
                if let Err(e) = write_jsonrpc_line(&mut writer, &response) {
                    if e.kind() == io::ErrorKind::BrokenPipe {
                        return Ok(());
                    }
                    return Err(e);
                }
            }
        }
        Ok(())
    }
}

fn write_jsonrpc_line<W: Write>(writer: &mut W, obj: &Value) -> io::Result<()> {
    let serialized = serde_json::to_string(obj)
        .map_err(|e| io::Error::new(io::ErrorKind::InvalidData, e))?;
    writer.write_all(serialized.as_bytes())?;
    writer.write_all(b"\n")?;
    writer.flush()
}

/// Create and run a `WillowMcpServer` over process stdio.
pub fn serve_stdio(
    default_room: Option<&str>,
    root: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
) -> Result<(), RoomError> {
    let server = WillowMcpServer::with_env(default_room, root, env, home)?;
    let stdin = io::stdin();
    let stdout = io::stdout();
    let _ = server.serve(stdin.lock(), stdout.lock());
    Ok(())
}
