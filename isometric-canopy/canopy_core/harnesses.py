"""
Canopy v8.5 Pluggable Stateless Harness Registry & Turn Runner.

Zero hardcoded single harness! Supports:
  - Built-in stateless CLI adapters:
      * agy      (Antigravity / Neon: `agy --print --mode auto`)
      * claude   (Claude Code:        `claude -p --output-format text`)
      * codex    (OpenAI Codex:       `codex exec`)
      * pi       (Pi coding agent:    `pi -p`)
      * omp      (Oh-My-Pi:           `omp -p`)
      * opencode (OpenCode:           `opencode run`)
  - Custom harness definitions loaded read-only from `~/.config/canopy/harnesses.json`
    (argv list templates, `shell=False` strictly enforced).
  - `warden_mode: "enforce" | "audit" | "off"` (default `"enforce"`). A turn that
    asks for `enforce` and cannot have it does not run.
  - Context assembly combining live Pando R2 frozen view (capped to ~24 KiB) +
    optional last 4 turns from Canopy chat history.
  - Full `--dry-run` support for zero-token test verification.
"""

from __future__ import annotations

import concurrent.futures
import json
import os
import re
import shutil
import subprocess
import tempfile
import threading
import time
from pathlib import Path
from typing import Any, Callable

from .hygiene import (
    parse_json_safe,
    run_cmd,
    scrub_markdown,
    scrub_stream_delta,
    scrub_text,
    utc_now_iso,
)
from .pando_tree import pando_tree, validate_branch, validate_store

DEFAULT_WARDEN_MODE = "enforce"
VALID_WARDEN_MODES = ("off", "audit", "enforce")  # weakest first
DEFAULT_PANDO_VIEW_CAP_BYTES = 24 * 1024  # ~24 KiB crisp stateless context
DEFAULT_TURN_TIMEOUT_SEC = 600.0
# agy is switched off in every canopy turn, as the binary's pando.AgyHeld: no
# recorded turn proves that agy denies its outward tools. It goes when one does.
AGY_HELD = True
AGY_HELD_REASON = "agy is switched off: no recorded turn proves that agy denies its outward tools"

AUTO_PREFERENCE_ORDER = (
    "sprig-gemini",
    "sprig",
    "claude",
    "codex",
    "pi",
    "omp",
    "opencode",
    "sprig-openai",
    "sprig-anthropic",
)
_VERIFY_CACHE_TTL_SEC = 600.0
_VERIFY_CACHE_LOCK = threading.Lock()
_VERIFY_CACHE: dict[str, tuple[float, dict[str, Any]]] = {}
_VERIFY_INFLIGHT: set[str] = set()

_HARNESS_ID_RE = re.compile(r"^[a-z0-9][a-z0-9._-]{0,31}$")
_MODEL_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,95}$")

BUILTIN_HARNESSES: dict[str, dict[str, Any]] = {
    "agy": {
        "id": "agy",
        "label": "Antigravity (agy)",
        "binary": "agy",
        "argv": ["agy", "--mode", "auto", "--print={prompt}"],
        "stream_argv": [
            "agy",
            "--mode",
            "auto",
            "--output-format",
            "stream-json",
            "--print={prompt}",
        ],
        "stream_mode": "agy_ndjson",
        "model_flag": "--model",
        "prompt_mode": "template",
        "supports_settings": True,
        "source": "builtin",
    },
    "claude": {
        "id": "claude",
        "label": "Claude Code (claude)",
        "binary": "claude",
        "argv": ["claude", "-p", "--output-format", "text"],
        "stream_argv": ["claude", "-p", "--output-format", "stream-json", "--verbose"],
        "stream_mode": "claude_ndjson",
        "model_flag": "--model",
        "prompt_mode": "dashdash_arg",
        "supports_settings": True,
        "source": "builtin",
    },
    "codex": {
        "id": "codex",
        "label": "OpenAI Codex (codex)",
        "binary": "codex",
        "argv": ["codex", "exec", "--skip-git-repo-check"],
        "stream_mode": "raw_lines",
        "model_flag": "--model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "source": "builtin",
    },
    "pi": {
        "id": "pi",
        "label": "Pi Coding Agent (pi)",
        "binary": "pi",
        "argv": ["pi", "-p"],
        "stream_mode": "raw_lines",
        "model_flag": "--model",
        "prompt_mode": "dashdash_arg",
        "supports_settings": False,
        "source": "builtin",
    },
    "omp": {
        "id": "omp",
        "label": "Oh-My-Pi (omp)",
        "binary": "omp",
        "argv": ["omp", "-p"],
        "stream_mode": "raw_lines",
        "model_flag": "--model",
        "prompt_mode": "dashdash_arg",
        "supports_settings": False,
        "source": "builtin",
    },
    "opencode": {
        "id": "opencode",
        "label": "OpenCode (opencode)",
        "binary": "opencode",
        "argv": ["opencode", "run"],
        "stream_mode": "raw_lines",
        "model_flag": "--model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "source": "builtin",
    },
    "sprig-gemini": {
        "id": "sprig-gemini",
        "label": "Sprig Native (Gemini)",
        "binary": "sprig",
        "argv": ["sprig", "--wire", "gemini", "--model", "gemini-4-neon"],
        "stream_mode": "raw_lines",
        "model_flag": "--model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "supports_sprig_warden": True,
        "source": "builtin",
    },
    "sprig": {
        "id": "sprig",
        "label": "Sprig Stateless (auto / API)",
        "binary": "sprig",
        "argv": ["sprig", "-route", "auto"],
        "stream_mode": "raw_lines",
        "model_flag": "-model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "supports_sprig_warden": True,
        "source": "builtin",
    },
    "sprig-anthropic": {
        "id": "sprig-anthropic",
        "label": "Sprig API (Anthropic)",
        "binary": "sprig",
        "argv": ["sprig", "-wire", "anthropic"],
        "stream_mode": "raw_lines",
        "model_flag": "-model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "supports_sprig_warden": True,
        "source": "builtin",
    },
    "sprig-openai": {
        "id": "sprig-openai",
        "label": "Sprig API (OpenAI / Local)",
        "binary": "sprig",
        "argv": ["sprig", "-wire", "openai"],
        "stream_mode": "raw_lines",
        "model_flag": "-model",
        "prompt_mode": "arg",
        "supports_settings": False,
        "supports_sprig_warden": True,
        "source": "builtin",
    },
}


class AgyStreamParser:
    """
    Incremental NDJSON parser for `agy --output-format stream-json`.
    Ignores non-JSON warning lines, streams `agent_response` `text_delta` immediately,
    reports non-response step updates via `on_status`, and captures authoritative `result.response`.
    """

    def __init__(self) -> None:
        self.deltas: list[str] = []
        self.final_response: str | None = None
        self.result_status: str = ""
        self.num_turns: int | None = None
        self.usage: dict[str, Any] = {}
        self.parsed_events: int = 0
        self.ignored_lines: int = 0
        self.last_status: str = ""

    def feed_line(
        self,
        raw_line: str,
        *,
        on_delta: Callable[[str], None] | None = None,
        on_status: Callable[[str], None] | None = None,
    ) -> dict[str, Any] | None:
        line = (raw_line or "").strip()
        if not line or not line.startswith("{"):
            if line:
                self.ignored_lines += 1
            return None
        obj, err = parse_json_safe(line)
        if err is not None or not isinstance(obj, dict):
            self.ignored_lines += 1
            return None

        self.parsed_events += 1
        event = str(obj.get("event") or "").strip()

        if event == "step_update":
            su = obj.get("step_update") if isinstance(obj.get("step_update"), dict) else {}
            step_type = str(su.get("step_type") or "").strip()
            text_delta = su.get("text_delta")
            if step_type == "agent_response":
                if isinstance(text_delta, str) and text_delta:
                    clean_delta = scrub_stream_delta(text_delta)
                    if clean_delta:
                        self.deltas.append(clean_delta)
                        if on_delta is not None:
                            on_delta(clean_delta)
            elif step_type:
                status_msg = f"Running {step_type}..."
                if status_msg != self.last_status:
                    self.last_status = status_msg
                    if on_status is not None:
                        on_status(status_msg)
            return obj

        if event == "result":
            res_obj = obj.get("result") if isinstance(obj.get("result"), dict) else {}
            self.result_status = str(res_obj.get("status") or "").strip()
            resp = res_obj.get("response")
            if isinstance(resp, str) and resp.strip():
                self.final_response = scrub_markdown(resp)
            if isinstance(res_obj.get("num_turns"), int):
                self.num_turns = res_obj["num_turns"]
            if isinstance(res_obj.get("usage"), dict):
                self.usage = dict(res_obj["usage"])
            return obj

        return obj

    def final_text(self) -> str:
        if self.final_response is not None and self.final_response.strip():
            return self.final_response
        return scrub_markdown("".join(self.deltas))


class ClaudeStreamParser:
    """
    Incremental NDJSON parser for `claude -p --output-format stream-json --verbose`.
    Extracts streaming deltas from `content_block_delta` / `stream_event` / `assistant`
    and authoritative final text from `result`.
    """

    def __init__(self) -> None:
        self.deltas: list[str] = []
        self.final_response: str | None = None
        self.parsed_events: int = 0
        self.ignored_lines: int = 0
        self._accumulated: str = ""
        self.last_status: str = ""

    def _emit_delta(self, text: str, on_delta: Callable[[str], None] | None) -> None:
        if not text:
            return
        clean = scrub_stream_delta(text)
        if not clean:
            return
        self.deltas.append(clean)
        self._accumulated += clean
        if on_delta is not None:
            on_delta(clean)

    def feed_line(
        self,
        raw_line: str,
        *,
        on_delta: Callable[[str], None] | None = None,
        on_status: Callable[[str], None] | None = None,
    ) -> dict[str, Any] | None:
        line = (raw_line or "").strip()
        if not line or not line.startswith("{"):
            if line:
                self.ignored_lines += 1
            return None
        obj, err = parse_json_safe(line)
        if err is not None or not isinstance(obj, dict):
            self.ignored_lines += 1
            return None

        self.parsed_events += 1
        ev_type = str(obj.get("type") or "").strip()

        if ev_type == "stream_event":
            inner = obj.get("event") if isinstance(obj.get("event"), dict) else {}
            if inner.get("type") == "content_block_delta":
                delta = inner.get("delta") if isinstance(inner.get("delta"), dict) else {}
                if delta.get("type") == "text_delta" and isinstance(delta.get("text"), str):
                    self._emit_delta(delta["text"], on_delta)
            elif inner.get("type") == "content_block_start":
                cb = (
                    inner.get("content_block")
                    if isinstance(inner.get("content_block"), dict)
                    else {}
                )
                if cb.get("type") == "tool_use":
                    name = str(cb.get("name") or "tool")
                    st = f"Running {name}..."
                    if st != self.last_status:
                        self.last_status = st
                        if on_status is not None:
                            on_status(st)
            return obj

        if ev_type == "content_block_delta":
            delta = obj.get("delta") if isinstance(obj.get("delta"), dict) else {}
            if isinstance(delta.get("text"), str):
                self._emit_delta(delta["text"], on_delta)
            return obj

        if ev_type == "assistant":
            msg = obj.get("message") if isinstance(obj.get("message"), dict) else {}
            blocks = msg.get("content") if isinstance(msg.get("content"), list) else []
            for blk in blocks:
                if not isinstance(blk, dict):
                    continue
                btype = str(blk.get("type") or "")
                if btype == "text" and isinstance(blk.get("text"), str):
                    txt = scrub_stream_delta(blk["text"])
                    if txt and txt != self._accumulated:
                        if txt.startswith(self._accumulated):
                            diff = txt[len(self._accumulated) :]
                            if diff:
                                self._emit_delta(diff, on_delta)
                        else:
                            self._emit_delta(txt, on_delta)
                elif btype == "tool_use":
                    name = str(blk.get("name") or "tool")
                    st = f"Running {name}..."
                    if st != self.last_status:
                        self.last_status = st
                        if on_status is not None:
                            on_status(st)
            return obj

        if ev_type == "result":
            res_txt = obj.get("result")
            if isinstance(res_txt, str) and res_txt.strip():
                self.final_response = scrub_markdown(res_txt)
            return obj

        return obj

    def final_text(self) -> str:
        if self.final_response is not None and self.final_response.strip():
            return self.final_response
        return scrub_markdown("".join(self.deltas))


def normalize_warden_mode(raw: str | None) -> str:
    val = str(raw or DEFAULT_WARDEN_MODE).strip().lower()
    return val if val in VALID_WARDEN_MODES else DEFAULT_WARDEN_MODE


def request_warden_mode(body: dict[str, Any], configured: str) -> str:
    """The mode for one request: what it asks for in "warden" or "warden_mode",
    but never weaker than the mode the daemon was started with."""
    floor = normalize_warden_mode(configured)
    raw = body.get("warden") if "warden" in body else body.get("warden_mode")
    if raw is None or raw == "":
        return floor
    asked = (
        ("enforce" if raw else "off") if isinstance(raw, bool) else normalize_warden_mode(str(raw))
    )
    return max(floor, asked, key=VALID_WARDEN_MODES.index)


def _which_binary(name: str, *, env: dict[str, str] | None = None) -> str | None:
    if not name or "\x00" in name:
        return None
    if "/" in name:
        p = Path(name).expanduser()
        return str(p) if p.is_file() and os.access(p, os.X_OK) else None
    path_val = env.get("PATH") if env is not None else os.environ.get("PATH")
    found = shutil.which(name, path=path_val)
    if found:
        return found
    for prefix in (Path.home() / ".local" / "bin", Path("/usr/local/bin")):
        cand = prefix / name
        if cand.is_file() and os.access(cand, os.X_OK):
            return str(cand)
    return None


def load_custom_harnesses(*, home_dir: Path | str | None = None) -> dict[str, dict[str, Any]]:
    """
    Load optional custom harness definitions from `~/.config/canopy/harnesses.json`.
    Every entry MUST specify `argv` as a non-empty list of strings (`shell=False` always).
    """
    base_home = Path(home_dir).expanduser() if home_dir is not None else Path.home()
    cfg_path = base_home / ".config" / "canopy" / "harnesses.json"
    if not cfg_path.is_file():
        return {}
    try:
        raw = json.loads(cfg_path.read_text(encoding="utf-8", errors="replace"))
    except (OSError, json.JSONDecodeError, ValueError):
        return {}
    if not isinstance(raw, dict):
        return {}
    entries = raw.get("harnesses") if isinstance(raw.get("harnesses"), dict) else raw

    custom: dict[str, dict[str, Any]] = {}
    for raw_id, spec in entries.items():
        if not isinstance(raw_id, str) or not isinstance(spec, dict):
            continue
        hid = raw_id.strip().lower()
        if hid in ("auto", "steward") or not _HARNESS_ID_RE.fullmatch(hid):
            continue
        argv = spec.get("argv")
        if (
            not isinstance(argv, list)
            or not argv
            or not all(isinstance(tok, str) and tok and "\x00" not in tok for tok in argv)
        ):
            continue
        pmode = str(spec.get("prompt_mode") or "arg").strip().lower()
        if pmode not in ("arg", "dashdash_arg", "template"):
            pmode = "arg"
        if any("{prompt}" in tok for tok in argv):
            pmode = "template"
        mflag = spec.get("model_flag")
        model_flag = str(mflag).strip() if isinstance(mflag, str) and mflag.strip() else ""
        default_model = str(spec.get("model") or "").strip()
        if default_model and not _MODEL_RE.fullmatch(default_model):
            default_model = ""
        custom[hid] = {
            "id": hid,
            "label": str(spec.get("label") or f"Custom ({hid})")[:64],
            "binary": argv[0],
            "argv": list(argv),
            "model_flag": model_flag,
            "default_model": default_model,
            "prompt_mode": pmode,
            "supports_settings": bool(spec.get("supports_settings", False)),
            "source": str(cfg_path),
        }
    return custom


def get_harness_registry(*, home_dir: Path | str | None = None) -> dict[str, dict[str, Any]]:
    """Return merged built-in + user-configured harness adapter registry."""
    reg: dict[str, dict[str, Any]] = {k: dict(v) for k, v in BUILTIN_HARNESSES.items()}
    custom = load_custom_harnesses(home_dir=home_dir)
    reg.update(custom)
    return reg


def starts_agy(binary: str | None) -> bool:
    """Whether a harness binary is agy, under any adapter id."""
    return Path(str(binary or "")).name == "agy"


def resolve_harness(
    requested: str | None = "auto",
    *,
    home_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> tuple[str | None, dict[str, Any] | None, str | None]:
    """
    Resolve a harness name (`"auto"` -> the first installed, never `agy`)
    to `(harness_id, adapter_spec, binary_path)`.
    Returns `("steward", None, daisugi_path)` when `requested == "steward"`.
    """
    req = str(requested or "auto").strip().lower()
    if req == "steward":
        return "steward", None, _which_binary("daisugi", env=env)

    reg = get_harness_registry(home_dir=home_dir)

    if req and req != "auto":
        spec = reg.get(req)
        if spec is None:
            return None, None, None
        return req, spec, _which_binary(spec["binary"], env=env)

    # Auto selection: built-ins in order, then any custom harness. Nothing lands on agy by default.
    ordered_ids: list[str] = list(AUTO_PREFERENCE_ORDER)
    for hid in sorted(reg.keys()):
        if hid not in ordered_ids:
            ordered_ids.append(hid)

    for hid in ordered_ids:
        spec = reg.get(hid)
        if not spec or starts_agy(spec["binary"]):
            continue
        bin_path = _which_binary(spec["binary"], env=env)
        if bin_path:
            return hid, spec, bin_path

    # None installed on PATH; still return first preference so callers see honest unavailable state.
    first_id = ordered_ids[0]
    return first_id, reg[first_id], None


def _extract_contract_tokens(argv: list[str], prompt_sentinel: str) -> tuple[str | None, list[str]]:
    """
    Extract optional subcommand and all emitted CLI flags from an argv built by `build_harness_argv`.
    Handles both `--flag value` and `--flag=value` forms.
    """
    subcommand: str | None = None
    flags: list[str] = []
    for idx, tok in enumerate(argv[1:], start=1):
        if tok == "--":
            break
        if tok == prompt_sentinel:
            continue
        if tok.startswith("-"):
            flag_name = tok.split("=", 1)[0]
            if flag_name not in flags:
                flags.append(flag_name)
        elif idx == 1 and re.fullmatch(r"[a-z][a-z0-9_-]{0,31}", tok):
            subcommand = tok
    return subcommand, flags


def _flag_present_in_help(help_text: str, flag: str) -> bool:
    if not help_text or not flag:
        return False
    pattern = rf"(?<![A-Za-z0-9-]){re.escape(flag)}(?![A-Za-z0-9-])"
    if re.search(pattern, help_text):
        return True
    if flag.startswith("--") and len(flag) > 3:
        go_flag = flag[1:]
        go_pat = rf"(?<![A-Za-z0-9-]){re.escape(go_flag)}(?![A-Za-z0-9-])"
        return bool(re.search(go_pat, help_text))
    return False


def _probe_binary_help(
    binary_path: str,
    *,
    subcommand: str | None = None,
    env: dict[str, str] | None = None,
    timeout: float = 30.0,
) -> tuple[bool, str, str]:
    """Run `<binary> [--help]` (and optional `<binary> <subcommand> --help`) with isolated temp XDG dirs."""
    with tempfile.TemporaryDirectory(prefix="canopy-hverify-") as xdg_tmp:
        probe_env = dict(env if env is not None else os.environ)
        probe_env["XDG_CONFIG_HOME"] = xdg_tmp
        probe_env["XDG_CACHE_HOME"] = xdg_tmp
        probe_env["XDG_DATA_HOME"] = xdg_tmp
        probe_env["NO_COLOR"] = "1"
        top_res = run_cmd([binary_path, "--help"], timeout=timeout, env=probe_env)
        top_text = (top_res["stdout"] or "") + "\n" + (top_res["stderr"] or "")
        if not subcommand:
            return bool(top_text.strip()), top_text, ""
        sub_res = run_cmd([binary_path, subcommand, "--help"], timeout=timeout, env=probe_env)
        sub_text = (sub_res["stdout"] or "") + "\n" + (sub_res["stderr"] or "")
        return bool(top_text.strip() and sub_text.strip()), top_text, sub_text


def verify_single_harness(
    hid: str,
    spec: dict[str, Any],
    *,
    env: dict[str, str] | None = None,
    timeout: float = 30.0,
) -> dict[str, Any]:
    """
    Verify one harness's real binary `--help` against every flag emitted by `build_harness_argv`.
    Specifically enforces that `agy` emits `--print=<prompt>` as an attached value.
    """
    bin_path = _which_binary(spec["binary"], env=env)
    if not bin_path:
        return {
            "id": hid,
            "binary": spec["binary"],
            "installed": False,
            "path": "",
            "flag_contract_ok": None,
            "checked_flags": [],
            "missing_flags": [],
            "subcommand": None,
            "subcommand_ok": None,
            "print_attached_value_ok": None,
            "notes": ["binary not installed on PATH"],
        }

    sentinel = "__CANOPY_FLAG_VERIFY_PROMPT__"
    sample_model = "probe-model" if spec.get("model_flag") else None
    argv, _ = build_harness_argv(
        spec,
        sentinel,
        binary_path=bin_path,
        model=sample_model,
        warden_mode="off",
        env=env,
        stream=False,
    )
    subcommand, flags = _extract_contract_tokens(argv, sentinel)
    stream_argv: list[str] = []
    if spec.get("stream_argv"):
        stream_argv, _ = build_harness_argv(
            spec,
            sentinel,
            binary_path=bin_path,
            model=sample_model,
            warden_mode="off",
            env=env,
            stream=True,
        )
        _, stream_flags = _extract_contract_tokens(stream_argv, sentinel)
        for sfl in stream_flags:
            if sfl not in flags:
                flags.append(sfl)
    if spec.get("supports_settings") and "--settings" not in flags:
        flags.append("--settings")

    help_ok, top_help, sub_help = _probe_binary_help(
        bin_path, subcommand=subcommand, env=env, timeout=timeout
    )
    combined_help = (top_help + "\n" + sub_help).strip()
    notes: list[str] = []

    sub_ok: bool | None = None
    if subcommand:
        sub_ok = bool(
            re.search(rf"(?<![A-Za-z0-9_-]){re.escape(subcommand)}(?![A-Za-z0-9_-])", top_help)
        ) and bool(sub_help.strip())
        if not sub_ok:
            notes.append(f"subcommand '{subcommand}' not confirmed in --help")

    missing_flags: list[str] = []
    for fl in flags:
        if not _flag_present_in_help(combined_help, fl):
            missing_flags.append(fl)

    print_attached_ok: bool | None = None
    if hid == "agy":
        # agy uses Go flag parsing where `--print` consumes the attached prompt value (`--print=<prompt>`).
        has_attached = any(tok == f"--print={sentinel}" for tok in argv)
        bare_print_present = any(tok == "--print" for tok in argv)
        stream_attached = (not stream_argv) or (
            any(tok == f"--print={sentinel}" for tok in stream_argv)
            and not any(tok == "--print" for tok in stream_argv)
        )
        help_mentions_print = _flag_present_in_help(combined_help, "--print")
        print_attached_ok = bool(
            has_attached and not bare_print_present and stream_attached and help_mentions_print
        )
        if not print_attached_ok:
            notes.append("agy must pass --print=<prompt> as an attached value")

    contract_ok = bool(
        help_ok and not missing_flags and (sub_ok is not False) and (print_attached_ok is not False)
    )
    if not help_ok:
        notes.append("--help returned empty output")

    return {
        "id": hid,
        "binary": spec["binary"],
        "installed": True,
        "path": bin_path,
        "flag_contract_ok": contract_ok,
        "checked_flags": flags,
        "missing_flags": missing_flags,
        "subcommand": subcommand,
        "subcommand_ok": sub_ok,
        "print_attached_value_ok": print_attached_ok,
        "notes": notes,
    }


def _harness_verify_cache_key(
    reg: dict[str, dict[str, Any]],
    ordered_ids: list[str],
    *,
    env: dict[str, str] | None = None,
) -> str:
    return json.dumps(
        [
            (
                hid,
                _which_binary(reg[hid]["binary"], env=env) or "",
                reg[hid]["argv"],
                reg[hid].get("model_flag"),
            )
            for hid in ordered_ids
        ],
        sort_keys=True,
    )


def _static_flag_contract_ok(hid: str, spec: dict[str, Any], bin_path: str | None) -> bool | None:
    if not bin_path:
        return None
    sentinel = "__CANOPY_FLAG_VERIFY_PROMPT__"
    argv, _ = build_harness_argv(spec, sentinel, binary_path=bin_path, warden_mode="off")
    if hid == "agy":
        return any(tok == f"--print={sentinel}" for tok in argv) and not any(
            tok == "--print" for tok in argv
        )
    return bool(argv)


def verify_installed_harnesses(
    *,
    home_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
    use_cache: bool = True,
    timeout: float = 30.0,
) -> dict[str, Any]:
    """
    Inspect `--help` of every installed harness (`agy`, `claude`, `codex`, `pi`, `omp`, `opencode`,
    plus any custom harness) and verify every flag emitted by `build_harness_argv` exists in the
    real binary's `--help` output.
    """
    reg = get_harness_registry(home_dir=home_dir)
    ordered_ids: list[str] = list(AUTO_PREFERENCE_ORDER)
    for hid in sorted(reg.keys()):
        if hid not in ordered_ids:
            ordered_ids.append(hid)

    cache_key = _harness_verify_cache_key(reg, ordered_ids, env=env)
    now = time.monotonic()
    if use_cache:
        with _VERIFY_CACHE_LOCK:
            cached = _VERIFY_CACHE.get(cache_key)
            if cached and (now - cached[0]) < _VERIFY_CACHE_TTL_SEC:
                return cached[1]

    results: dict[str, dict[str, Any]] = {}
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
        futs = {
            pool.submit(verify_single_harness, hid, reg[hid], env=env, timeout=timeout): hid
            for hid in ordered_ids
        }
        for fut, hid in futs.items():
            try:
                results[hid] = fut.result()
            except Exception as exc:
                results[hid] = {
                    "id": hid,
                    "binary": reg[hid]["binary"],
                    "installed": bool(_which_binary(reg[hid]["binary"], env=env)),
                    "path": _which_binary(reg[hid]["binary"], env=env) or "",
                    "flag_contract_ok": False,
                    "checked_flags": [],
                    "missing_flags": [],
                    "subcommand": None,
                    "subcommand_ok": None,
                    "print_attached_value_ok": None,
                    "notes": [f"probe exception: {exc}"],
                }

    ordered_results = {hid: results[hid] for hid in ordered_ids}
    installed_rows = [r for r in ordered_results.values() if r["installed"]]
    passed_count = sum(1 for r in installed_rows if r["flag_contract_ok"] is True)
    failed_count = sum(1 for r in installed_rows if r["flag_contract_ok"] is not True)

    payload = {
        "ok": failed_count == 0,
        "checked_count": len(installed_rows),
        "passed_count": passed_count,
        "failed_count": failed_count,
        "harnesses": ordered_results,
        "timestamp": utc_now_iso(),
    }
    with _VERIFY_CACHE_LOCK:
        _VERIFY_CACHE[cache_key] = (time.monotonic(), payload)
    return payload


def _get_cached_or_trigger_verify(
    reg: dict[str, dict[str, Any]],
    ordered_ids: list[str],
    *,
    home_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any] | None:
    cache_key = _harness_verify_cache_key(reg, ordered_ids, env=env)
    now = time.monotonic()
    with _VERIFY_CACHE_LOCK:
        cached = _VERIFY_CACHE.get(cache_key)
        if cached and (now - cached[0]) < _VERIFY_CACHE_TTL_SEC:
            return cached[1]
        if cache_key in _VERIFY_INFLIGHT:
            return cached[1] if cached else None
        _VERIFY_INFLIGHT.add(cache_key)

    def _bg() -> None:
        try:
            verify_installed_harnesses(home_dir=home_dir, env=env, use_cache=False)
        finally:
            with _VERIFY_CACHE_LOCK:
                _VERIFY_INFLIGHT.discard(cache_key)

    threading.Thread(target=_bg, name="canopy-harness-verify", daemon=True).start()
    return cached[1] if cached else None


def list_harnesses(
    *,
    home_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
    default_harness: str = "auto",
    warden_mode: str = DEFAULT_WARDEN_MODE,
    include_flag_contract: bool = True,
    wait_for_verify: bool = False,
) -> dict[str, Any]:
    """Build `/api/harnesses` inventory payload."""
    reg = get_harness_registry(home_dir=home_dir)
    resolved_id, _spec, _bin = resolve_harness(default_harness, home_dir=home_dir, env=env)

    ordered_ids: list[str] = list(AUTO_PREFERENCE_ORDER)
    for hid in sorted(reg.keys()):
        if hid not in ordered_ids:
            ordered_ids.append(hid)

    contract_report: dict[str, Any] | None = None
    if include_flag_contract:
        if wait_for_verify:
            contract_report = verify_installed_harnesses(home_dir=home_dir, env=env, use_cache=True)
        else:
            contract_report = _get_cached_or_trigger_verify(
                reg, ordered_ids, home_dir=home_dir, env=env
            )
    contract_map = (contract_report or {}).get("harnesses", {})

    items: list[dict[str, Any]] = []
    installed_ids: list[str] = []
    static_all_ok = True
    for hid in ordered_ids:
        spec = reg[hid]
        bin_path = _which_binary(spec["binary"], env=env)
        is_inst = bool(bin_path)
        if is_inst:
            installed_ids.append(hid)
        cinfo = contract_map.get(hid, {}) if isinstance(contract_map, dict) else {}
        if contract_report is not None:
            fc_ok = cinfo.get("flag_contract_ok") if is_inst else None
        else:
            fc_ok = _static_flag_contract_ok(hid, spec, bin_path)
            if is_inst and fc_ok is False:
                static_all_ok = False
        items.append(
            {
                "id": hid,
                "label": spec["label"],
                "binary": spec["binary"],
                "installed": is_inst,
                "available": is_inst,
                "path": bin_path or "",
                "argv_preview": list(spec["argv"]),
                "source": spec.get("source", "builtin"),
                "is_default": hid == resolved_id,
                "flag_contract_ok": fc_ok,
                "checked_flags": cinfo.get("checked_flags", []) if is_inst else [],
                "missing_flags": cinfo.get("missing_flags", []) if is_inst else [],
            }
        )

    daisugi_bin = _which_binary("daisugi", env=env)
    items.append(
        {
            "id": "steward",
            "label": "Pure Steward Queue (daisugi)",
            "binary": "daisugi",
            "installed": bool(daisugi_bin),
            "available": bool(daisugi_bin),
            "path": daisugi_bin or "",
            "argv_preview": ["daisugi", "steward", "send"],
            "source": "builtin",
            "is_default": resolved_id == "steward",
            "flag_contract_ok": bool(daisugi_bin) if daisugi_bin else None,
        }
    )

    return {
        "ok": True,
        "default_harness": str(default_harness or "auto").strip().lower() or "auto",
        "resolved_default": resolved_id or "steward",
        "warden_mode": normalize_warden_mode(warden_mode),
        "default_warden": normalize_warden_mode(warden_mode),
        "installed_count": len(installed_ids),
        "installed_ids": installed_ids,
        "flag_contract_ok": bool(contract_report["ok"])
        if contract_report is not None
        else static_all_ok,
        "flag_contract_source": "binary-help" if contract_report is not None else "static-warming",
        "flag_contract_summary": {
            "checked": contract_report["checked_count"],
            "passed": contract_report["passed_count"],
            "failed": contract_report["failed_count"],
        }
        if contract_report is not None
        else None,
        "harnesses": items,
        "timestamp": utc_now_iso(),
    }


def summarize_harnesses(
    *,
    home_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
    default_harness: str = "auto",
    warden_mode: str = DEFAULT_WARDEN_MODE,
) -> dict[str, Any]:
    """Compact harnesses summary for `/api/health` and `/api/world`."""
    full = list_harnesses(
        home_dir=home_dir,
        env=env,
        default_harness=default_harness,
        warden_mode=warden_mode,
        include_flag_contract=False,
    )
    return {
        "default": full["default_harness"],
        "resolved": full["resolved_default"],
        "warden_mode": full["warden_mode"],
        "installed": full["installed_ids"],
        "count": full["installed_count"],
    }


def build_harness_argv(
    spec: dict[str, Any],
    prompt: str,
    *,
    binary_path: str | None = None,
    model: str | None = None,
    warden_mode: str = DEFAULT_WARDEN_MODE,
    env: dict[str, str] | None = None,
    stream: bool = False,
) -> tuple[list[str], dict[str, Any]]:
    """
    Construct the exact argv list for one stateless turn (`shell=False` ALWAYS).
    Optional `--model` is added ONLY when explicitly configured by the user.
    Warden settings are injected ONLY when `warden_mode == "enforce"`.
    When `stream=True` and `spec` defines `stream_argv`, selects the streaming CLI flags.
    """
    if stream and isinstance(spec.get("stream_argv"), list) and spec["stream_argv"]:
        base_argv = list(spec["stream_argv"])
    else:
        base_argv = list(spec["argv"])
    if binary_path:
        base_argv[0] = binary_path

    chosen_model = str(model or spec.get("default_model") or "").strip()
    if chosen_model and not _MODEL_RE.fullmatch(chosen_model):
        chosen_model = ""

    wmode = normalize_warden_mode(warden_mode)
    warden_meta: dict[str, Any] = {"mode": wmode, "enforced": False}

    extra_flags: list[str] = []
    if chosen_model and spec.get("model_flag"):
        extra_flags.extend([str(spec["model_flag"]), chosen_model])

    if spec.get("supports_sprig_warden"):
        extra_flags.append(f"-warden={wmode}")
        warden_meta["enforced"] = wmode == "enforce"
        if spec.get("id") == "sprig-openai":
            src_env = env if env is not None else os.environ
            oai_url = str(
                src_env.get("OPENAI_BASE_URL") or src_env.get("SPRIG_LOCAL_BASE_URL") or ""
            ).strip()
            if oai_url:
                extra_flags.extend(["-base-url", oai_url])

    if wmode == "enforce" and spec.get("supports_settings"):
        daisugi_bin = _which_binary("daisugi", env=env)
        if daisugi_bin:
            sres = run_cmd(
                [daisugi_bin, "warden", "settings", "--mode", "enforce"], timeout=3.0, env=env
            )
            if sres["ok"] and sres["stdout"].strip():
                extra_flags.extend(["--settings", sres["stdout"].strip()])
                warden_meta["enforced"] = True
            else:
                warden_meta["note"] = "daisugi gave no warden settings"
        else:
            warden_meta["note"] = "daisugi binary not installed; cannot generate warden settings"

    pmode = spec.get("prompt_mode", "arg")
    if pmode == "template":
        final_argv: list[str] = []
        replaced = False
        for i, tok in enumerate(base_argv):
            if i == 1 and extra_flags:
                final_argv.extend(extra_flags)
            if "{prompt}" in tok:
                final_argv.append(tok.replace("{prompt}", prompt))
                replaced = True
            else:
                final_argv.append(tok)
        if not replaced:
            final_argv.append(prompt)
    elif pmode == "dashdash_arg":
        final_argv = base_argv + extra_flags + ["--", prompt]
    else:
        final_argv = base_argv + extra_flags + [prompt]

    return final_argv, warden_meta


def fetch_pando_view(
    *,
    store: str = "work",
    branch: str = "root",
    max_bytes: int = DEFAULT_PANDO_VIEW_CAP_BYTES,
    home_dir: Path | str | None = None,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> tuple[str, dict[str, Any]]:
    """
    Fetch the live Pando frozen view (`daisugi pando --store <store> [--branch <branch>] view`),
    capped to `max_bytes` (~24 KiB). Falls back seamlessly to read-only `pando_tree.py`
    frontier rendering if `daisugi` CLI is absent or fails.
    """
    clean_store = validate_store(store) or "work"
    clean_branch = validate_branch(branch) or "root"
    view_text = ""
    source = "none"

    daisugi_bin = _which_binary("daisugi", env=env)
    if daisugi_bin:
        cmd = [daisugi_bin, "pando", "--store", clean_store]
        if data_dir is not None:
            cmd.extend(["--data-dir", str(data_dir)])
        elif home_dir is not None:
            cmd.extend(["--data-dir", str(Path(home_dir).expanduser() / ".opendaisugi")])
        if clean_branch != "root":
            cmd.extend(["--branch", clean_branch])
        cmd.append("view")
        res = run_cmd(cmd, timeout=5.0, env=env)
        if res["ok"] and res["stdout"].strip():
            view_text = res["stdout"].strip()
            source = "daisugi-cli"

    if not view_text:
        tree_data = pando_tree(
            branch=clean_branch,
            store=clean_store,
            home_dir=home_dir,
            data_dir=data_dir,
        )
        if tree_data.get("ok"):
            lines = [
                f"{n['start']}+{n['span']}\t{n['text']}"
                for n in tree_data.get("frontier", [])
                if n.get("text")
            ]
            if lines:
                view_text = "\n".join(lines)
                source = "pando-tree-readonly"

    truncated = False
    raw = view_text.encode("utf-8", errors="replace")
    if len(raw) > max_bytes:
        # Keep the newest (tail) lines of the frozen view so recent memory is preserved.
        tail = raw[-max_bytes:].decode("utf-8", errors="ignore")
        nl = tail.find("\n")
        if 0 <= nl < 256:
            tail = tail[nl + 1 :]
        view_text = "[...earlier Pando view lines trimmed to fit 24 KiB budget...]\n" + tail
        truncated = True

    return view_text, {
        "store": clean_store,
        "branch": clean_branch,
        "source": source,
        "bytes": len(view_text.encode("utf-8", errors="replace")),
        "truncated": truncated,
    }


def _load_recent_chat_turns(
    *,
    recent_turns: list[dict[str, Any]] | None = None,
    state_dir: Path | str | None = None,
    limit: int = 4,
) -> list[dict[str, Any]]:
    if recent_turns is not None:
        return list(recent_turns[-limit:])
    if state_dir is None:
        return []
    hist_path = Path(state_dir).expanduser() / "chat_history.jsonl"
    if not hist_path.is_file():
        return []
    turns: list[dict[str, Any]] = []
    try:
        for line in hist_path.read_text(encoding="utf-8", errors="replace").splitlines()[
            -limit * 2 :
        ]:
            obj, _ = parse_json_safe(line)
            if isinstance(obj, dict) and (obj.get("user_text") or obj.get("reply_text")):
                turns.append(obj)
    except OSError:
        return []
    return turns[-limit:]


def assemble_stateless_prompt(
    message: str,
    *,
    pando_view: str = "",
    recent_turns: list[dict[str, Any]] | None = None,
    target_type: str = "steward",
    repo_id: str = "",
    repo_name: str = "",
    repo_path: str = "",
    branch: str = "root",
    lead_id: str = "",
    lead_name: str = "",
    lead_rules: str = "",
) -> str:
    """Assemble a crisp, self-contained stateless prompt with static lead rules + Pando view + recent turns."""
    sections: list[str] = [
        "You are answering one fresh stateless Canopy turn. Be direct, concrete, and concise."
    ]
    ctx_bits = [f"target={target_type}", f"branch={branch}"]
    if lead_id or lead_name:
        ctx_bits.append(f"lead={lead_name or lead_id}")
    if repo_name or repo_id:
        ctx_bits.append(f"repo={repo_name or repo_id}")
    if repo_path:
        ctx_bits.append(f"path={repo_path}")
    sections.append("Context: " + " | ".join(ctx_bits))

    if lead_rules.strip():
        heading = (
            f"## Stateless Lead Rules ({lead_name or lead_id})"
            if (lead_name or lead_id)
            else "## Stateless Lead Rules"
        )
        sections.append(heading + "\n" + lead_rules.strip())

    if pando_view.strip():
        sections.append("## Pando Memory View\n" + pando_view.strip())

    if recent_turns:
        hist_lines: list[str] = []
        for t in recent_turns[-4:]:
            u = str(t.get("user_text") or "").strip()
            a = str(t.get("reply_text") or "").strip()
            if u:
                hist_lines.append(f"User: {u[:400]}")
            if a:
                hist_lines.append(f"Assistant: {a[:500]}")
        if hist_lines:
            sections.append("## Recent Canopy Turns\n" + "\n".join(hist_lines))

    sections.append("## User Request\n" + message.strip())
    return "\n\n".join(sections)


def _log_turn_to_pando(
    *,
    message: str,
    reply_text: str,
    harness_id: str,
    store: str = "work",
    branch: str = "root",
    home_dir: Path | str | None = None,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any]:
    """Append a concise note to Pando R2 via `daisugi pando append --kind note` (`shell=False`)."""
    daisugi_bin = _which_binary("daisugi", env=env)
    if not daisugi_bin:
        return {"logged": False, "reason": "daisugi binary unavailable"}

    clean_store = validate_store(store) or "work"
    clean_branch = validate_branch(branch) or "root"
    u_short = " ".join(message.split())[:240]
    a_short = " ".join(reply_text.split())[:360]
    note = f"[canopy:{harness_id}] Q: {u_short} | A: {a_short}"

    cmd = [daisugi_bin, "pando", "--store", clean_store]
    if data_dir is not None:
        cmd.extend(["--data-dir", str(data_dir)])
    elif home_dir is not None:
        cmd.extend(["--data-dir", str(Path(home_dir).expanduser() / ".opendaisugi")])
    if clean_branch != "root":
        cmd.extend(["--branch", clean_branch])
    cmd.extend(["append", "--kind", "note", note])

    res = run_cmd(cmd, timeout=6.0, env=env)
    return {
        "logged": bool(res["ok"]),
        "returncode": res["returncode"],
        "store": clean_store,
        "branch": clean_branch,
        "stderr": res["stderr"].strip()[:200] if not res["ok"] else "",
    }


def run_stateless_turn(
    message: str,
    *,
    harness: str = "auto",
    model: str | None = None,
    warden_mode: str = DEFAULT_WARDEN_MODE,
    store: str = "work",
    branch: str = "root",
    target_type: str = "steward",
    repo_id: str = "",
    repo_name: str = "",
    repo_path: str = "",
    lead_id: str = "",
    lead_name: str = "",
    lead_rules: str = "",
    recent_turns: list[dict[str, Any]] | None = None,
    state_dir: Path | str | None = None,
    include_pando_view: bool = True,
    pando_view_cap_bytes: int = DEFAULT_PANDO_VIEW_CAP_BYTES,
    log_to_pando: bool = False,
    dry_run: bool = False,
    timeout: float = DEFAULT_TURN_TIMEOUT_SEC,
    home_dir: Path | str | None = None,
    data_dir: Path | str | None = None,
    env: dict[str, str] | None = None,
    cancel_event: threading.Event | None = None,
    on_proc: Callable[[subprocess.Popen[str]], None] | None = None,
    on_delta: Callable[[str], None] | None = None,
    on_status: Callable[[str], None] | None = None,
    stream: bool | None = None,
) -> tuple[bool, str, dict[str, Any]]:
    """
    Execute 1 fresh stateless turn via the selected pluggable harness (`shell=False`).
    When `dry_run=True`, performs zero harness execution and zero Pando writes.
    When `on_delta`/`on_status` or `stream=True` is set, streams output in real time.
    """
    clean_branch = validate_branch(branch)
    if clean_branch is None:
        return False, "Invalid Pando branch name.", {"error": "invalid_branch", "shell_exec": False}
    clean_store = validate_store(store)
    if clean_store is None:
        return False, "Invalid Pando store name.", {"error": "invalid_store", "shell_exec": False}

    wmode = normalize_warden_mode(warden_mode)
    resolved_id, spec, bin_path = resolve_harness(harness, home_dir=home_dir, env=env)
    if resolved_id is None or spec is None:
        return (
            False,
            f"Unknown harness '{harness}'.",
            {
                "error": "unknown_harness",
                "requested_harness": harness,
                "warden_mode": wmode,
                "shell_exec": False,
            },
        )

    use_stream = (
        bool(stream) if stream is not None else bool(on_delta is not None or on_status is not None)
    )

    pando_view_text = ""
    view_meta: dict[str, Any] = {
        "store": clean_store,
        "branch": clean_branch,
        "source": "disabled",
        "bytes": 0,
        "truncated": False,
    }
    if include_pando_view:
        pando_view_text, view_meta = fetch_pando_view(
            store=clean_store,
            branch=clean_branch,
            max_bytes=pando_view_cap_bytes,
            home_dir=home_dir,
            data_dir=data_dir,
            env=env,
        )

    turns = _load_recent_chat_turns(recent_turns=recent_turns, state_dir=state_dir, limit=4)
    full_prompt = assemble_stateless_prompt(
        message,
        pando_view=pando_view_text,
        recent_turns=turns,
        target_type=target_type,
        repo_id=repo_id,
        repo_name=repo_name,
        repo_path=repo_path,
        branch=clean_branch,
        lead_id=lead_id,
        lead_name=lead_name,
        lead_rules=lead_rules,
    )

    argv, warden_meta = build_harness_argv(
        spec,
        full_prompt,
        binary_path=bin_path or spec["binary"],
        model=model,
        warden_mode=wmode,
        env=env,
        stream=(use_stream and not dry_run),
    )
    redacted_argv = [
        "<prompt>" if tok == full_prompt else tok.replace(full_prompt, "<prompt>") for tok in argv
    ]

    receipt: dict[str, Any] = {
        "requested_harness": str(harness or "auto").strip().lower() or "auto",
        "resolved_harness": resolved_id,
        "binary": bin_path or spec["binary"],
        "installed": bool(bin_path),
        "warden_mode": wmode,
        "warden": warden_meta,
        "lead_id": lead_id,
        "lead_name": lead_name,
        "lead_rules_bytes": len(lead_rules.encode("utf-8", errors="replace")) if lead_rules else 0,
        "workspace": repo_path,
        "branch": clean_branch,
        "store": clean_store,
        "pando_view": view_meta,
        "history_turns_included": len(turns),
        "context_bytes": len(full_prompt.encode("utf-8", errors="replace")),
        "command": redacted_argv,
        "shell_exec": False,
        "dry_run": bool(dry_run),
        "streaming": bool(use_stream and not dry_run),
        "would_log_pando": bool(log_to_pando),
    }

    if dry_run:
        summary = (
            f"[dry-run] harness={resolved_id} (installed={bool(bin_path)}) "
            f"warden={wmode} branch={clean_branch} context={receipt['context_bytes']}B "
            f"argv={' '.join(redacted_argv)}"
        )
        receipt["prompt_preview"] = full_prompt[:400]
        return True, scrub_text(summary), receipt

    if AGY_HELD and (starts_agy(spec["binary"]) or starts_agy(bin_path)):
        receipt["error"] = "harness_held"
        return False, AGY_HELD_REASON, receipt

    if not bin_path:
        err = f"Harness '{resolved_id}' binary ('{spec['binary']}') is not installed on PATH."
        receipt["error"] = "binary_unavailable"
        return False, err, receipt

    if wmode == "enforce" and not warden_meta["enforced"]:
        receipt["error"] = "warden_not_enforced"
        why = warden_meta.get("note") or f"canopy cannot put '{resolved_id}' under the warden"
        return (
            False,
            (
                f"The turn did not run: the warden must enforce, and {why}. "
                "Use sprig or claude, or start the daemon with --warden audit."
            ),
            receipt,
        )

    run_env = dict(env if env is not None else os.environ)
    run_env.update(
        {
            "CANOPY_HARNESS": resolved_id,
            "CANOPY_WARDEN_MODE": wmode,
            "CANOPY_CHAT_BRANCH": clean_branch,
            "CANOPY_CHAT_TARGET": target_type,
        }
    )

    stream_mode = str(spec.get("stream_mode") or "raw_lines") if use_stream else "none"
    agy_parser: AgyStreamParser | None = None
    claude_parser: ClaudeStreamParser | None = None
    stdout_line_cb: Callable[[str], None] | None = None

    if use_stream:
        if on_status is not None:
            on_status(f"Streaming via {resolved_id}...")
        if stream_mode == "agy_ndjson":
            agy_parser = AgyStreamParser()

            def _on_agy_line(line: str) -> None:
                assert agy_parser is not None
                agy_parser.feed_line(line, on_delta=on_delta, on_status=on_status)

            stdout_line_cb = _on_agy_line
        elif stream_mode == "claude_ndjson":
            claude_parser = ClaudeStreamParser()

            def _on_claude_line(line: str) -> None:
                assert claude_parser is not None
                claude_parser.feed_line(line, on_delta=on_delta, on_status=on_status)

            stdout_line_cb = _on_claude_line
        else:

            def _on_raw_line(line: str) -> None:
                clean = scrub_stream_delta(line)
                if clean and on_delta is not None:
                    on_delta(clean)

            stdout_line_cb = _on_raw_line

    cwd = repo_path or None
    res = run_cmd(
        argv,
        timeout=timeout,
        cwd=cwd,
        env=run_env,
        cancel_event=cancel_event,
        on_proc=on_proc,
        on_stdout_line=stdout_line_cb,
    )
    receipt.update(
        {
            "returncode": res["returncode"],
            "elapsed_ms": res["elapsed_ms"],
            "timed_out": res["timed_out"],
            "cancelled": bool(res.get("cancelled", False)),
            "stream_mode": stream_mode,
        }
    )

    if not res["ok"]:
        parsed_err = ""
        if claude_parser is not None:
            parsed_err = claude_parser.final_text()
        elif agy_parser is not None:
            parsed_err = agy_parser.final_text()
        err_msg = (
            parsed_err
            or res.get("error")
            or res["stderr"]
            or res["stdout"]
            or f"{resolved_id} exited {res['returncode']}"
        ).strip()
        return False, scrub_text(err_msg[:400]), receipt

    if agy_parser is not None:
        receipt["stream_events"] = agy_parser.parsed_events
        receipt["stream_ignored_lines"] = agy_parser.ignored_lines
        if agy_parser.num_turns is not None:
            receipt["num_turns"] = agy_parser.num_turns
        if agy_parser.usage:
            receipt["usage"] = agy_parser.usage
        parsed_reply = agy_parser.final_text()
        if parsed_reply:
            reply = parsed_reply
        else:
            reply = scrub_markdown(res["stdout"]) or f"{resolved_id} completed with no output."
    elif claude_parser is not None:
        receipt["stream_events"] = claude_parser.parsed_events
        receipt["stream_ignored_lines"] = claude_parser.ignored_lines
        parsed_reply = claude_parser.final_text()
        if parsed_reply:
            reply = parsed_reply
        else:
            reply = scrub_markdown(res["stdout"]) or f"{resolved_id} completed with no output."
    else:
        reply = scrub_markdown(res["stdout"]) or f"{resolved_id} completed with no output."

    if log_to_pando:
        receipt["pando_log"] = _log_turn_to_pando(
            message=message,
            reply_text=reply,
            harness_id=resolved_id,
            store=clean_store,
            branch=clean_branch,
            home_dir=home_dir,
            data_dir=data_dir,
            env=env,
        )
    return True, reply, receipt
