//! `hook._payload_to_record`: one hook payload as a normalized capture
//! record, with the payload's own values kept as they came, whatever their
//! JSON type, so every later step reads them as Python would.

use super::frames::frame;
use super::paths::{isabs, join2, normpath};
use super::py::PyErr;
use super::pyjson::{py_str_or_empty, py_type_name, Object, Value};
use super::pystr::{py_len, safe_session_id};
use super::{Runner, R};

/// OpenCode's apply_patch under the plugin's MCP-style name. It writes
/// files, so it is never treated as an MCP call.
pub const APPLY_PATCH_TOOL: &str = "mcp__opencode__apply_patch";

/// Codex's name for the same tool: bare, with the patch text in
/// `tool_input.command`. Under the claude-shaped format Codex's hook uses,
/// it is a patch writer too.
pub const CODEX_APPLY_PATCH_TOOL: &str = "apply_patch";

/// `hook.is_patch_call`.
pub fn is_patch_call(name: &str, fmt: &str) -> bool {
    name == APPLY_PATCH_TOOL || (name == CODEX_APPLY_PATCH_TOOL && fmt == "claude")
}

/// `hook.JOIN_KEYS`, in order.
pub const JOIN_KEYS: &[&str] =
    &["tool_use_id", "agent_id", "agent_type", "cwd", "transcript_path", "hook_event_name", "permission_mode", "turn_id", "model"];

/// `hook._classify_tool`; `None` where Python returns None.
pub fn classify_tool(name: &str, fmt: &str) -> Option<&'static str> {
    if name.starts_with("mcp__") {
        return Some("mcp");
    }
    let t = match name {
        // Claude Code's Monitor tool runs a shell command too.
        "Bash" | "shell" | "command" | "Monitor" => Some("shell"),
        // NotebookEdit writes a file, named by notebook_path (the board's review).
        "NotebookEdit" => Some("file_write"),
        "Edit" | "Write" | "MultiEdit" => Some("file_write"),
        "Read" | "Glob" | "Grep" | "search" => Some("file_read"),
        "WebFetch" | "WebSearch" => Some("network"),
        _ => None,
    };
    if t.is_some() {
        return t;
    }
    if fmt == "pi" {
        // pi's unknown names are guessed to be mcp.
        return Some(pi_tool_type(name).unwrap_or("mcp"));
    }
    // hook._HERMES_TOOL_TYPE_MAP and hook._OPENCLAW_TOOL_TYPE_MAP, each
    // consulted only under its own format.
    if fmt == "hermes" {
        return match name {
            "terminal" => Some("shell"),
            "read_file" | "search_files" => Some("file_read"),
            "write_file" | "patch" => Some("file_write"),
            "web_search" | "web_extract" => Some("network"),
            _ => None,
        };
    }
    if fmt == "openclaw" {
        return match name {
            "exec" => Some("shell"),
            "read" => Some("file_read"),
            "write" | "edit" | "apply_patch" => Some("file_write"),
            "web_fetch" | "web_search" => Some("network"),
            _ => None,
        };
    }
    None
}

/// `hook._parse_mcp_tool_name`.
pub fn parse_mcp_tool_name(name: &str) -> Option<(String, String)> {
    let rest = name.strip_prefix("mcp__")?;
    let (server, tool) = rest.split_once("__")?;
    if server.is_empty() || tool.is_empty() {
        return None;
    }
    Some((server.to_string(), tool.to_string()))
}

/// One normalized capture record.
#[derive(Debug, Clone, Default)]
pub struct Record {
    /// The tool name (a str, or `_classify_tool` would have raised).
    pub tool_name: String,
    pub step_type: String,
    /// `str(record.get("command") or "")`, and the same for path and url:
    /// what the rules and the tier read.
    pub command: String,
    pub path: String,
    pub url: String,
    pub is_web_search: bool,
    pub allowed_domains: Option<Value>,
    pub mcp_server: String,
    pub mcp_tool: String,
    pub arguments: Object,
    /// What the host sent as the call's arguments when that was no object
    /// (a list, a string, a number, null); `arguments` is then empty. An
    /// argument rule reads it and denies (`hook._mcp_call_arguments`).
    pub raw_arguments: Option<Value>,
    /// The record as Python builds it, key for key, with the payload's own
    /// values; captured_at is set when it is written.
    pub obj: Object,
}

impl Record {
    /// `record.get(k)`.
    pub fn raw(&self, k: &str) -> &Value {
        self.obj.value(k)
    }

    /// `str(record.get("command") or record.get("path") or "")`, the
    /// detail a hard-deny refusal names.
    pub fn rule_detail(&self) -> String {
        if !self.command.is_empty() {
            self.command.clone()
        } else {
            self.path.clone()
        }
    }

    /// `str(record.get("command") or record.get("path") or record.get("url")
    /// or "")`, the detail a verdict names.
    pub fn detail(&self) -> String {
        if !self.command.is_empty() {
            self.command.clone()
        } else if !self.path.is_empty() {
            self.path.clone()
        } else {
            self.url.clone()
        }
    }
}

/// The payload's tool name: tool_name, else tool, else name, by truthiness.
pub fn tool_name_of(p: &Object) -> Option<&Value> {
    ["tool_name", "tool", "name"].iter().map(|k| p.value(k)).find(|v| v.truthy())
}

/// `payload.get("tool_input") or payload.get("args") or ... or {}`.
/// Whether a tool input holds a non-empty string command.
fn carries_command(inp: &Value) -> bool {
    match inp {
        Value::Obj(o) => ["command", "cmd"]
            .iter()
            .any(|k| matches!(o.value(k), Value::Str(s) if !s.trim().is_empty())),
        _ => false,
    }
}

/// `hook._PI_TOOL_TYPE_MAP`, consulted only under fmt="pi".
const PI_TOOL_TYPE_MAP: &[(&str, &str)] =
    &[("bash", "shell"), ("powershell", "shell"), ("read", "file_read"), ("write", "file_write"), ("edit", "file_write")];

fn pi_tool_type(name: &str) -> Option<&'static str> {
    PI_TOOL_TYPE_MAP.iter().find(|(n, _)| *n == name).map(|(_, t)| *t)
}

/// `hook._known_tool`: whether a tool name is one of the format's own, so
/// its type is known and not a guess: pi's unknown names are guessed to be
/// mcp (the board's review). Membership in the format's table decides, as
/// in Go and the oracle, whatever type the entry maps to: a pi entry mapped
/// to mcp is known, and only a guess is not (security Low point).
fn known_tool(name: &str, fmt: &str) -> bool {
    if name.starts_with("mcp__") || classify_tool(name, "claude").is_some() {
        return true;
    }
    match fmt {
        "pi" => pi_tool_type(name).is_some(),
        // classify_tool gives None for a name not in these tables.
        "hermes" | "openclaw" => classify_tool(name, fmt).is_some(),
        _ => false,
    }
}

pub fn tool_input_of(p: &Object) -> Value {
    for k in ["tool_input", "args", "input"] {
        let v = p.value(k);
        if v.truthy() {
            return v.clone();
        }
    }
    Value::Obj(Object::new())
}

/// `hook.join_keys`: the JOIN_KEYS the payload holds with a truthy value.
pub fn join_of(p: &Object) -> Object {
    let mut out = Object::new();
    for k in JOIN_KEYS {
        let v = p.value(k);
        if v.truthy() {
            out.set(k, v.clone());
        }
    }
    out
}

/// `hook._safe_session_id(raw)`: `str(raw or "")`, sanitized.
pub fn safe_session_value(v: &Value) -> R<String> {
    Ok(safe_session_id(&py_str_or_empty(v)?))
}

/// `inp.get(a) or inp.get(b) or ... or ""` on a dict.
fn first_truthy(inp: &Object, keys: &[&str]) -> Value {
    for k in keys {
        let v = inp.value(k);
        if v.truthy() {
            return v.clone();
        }
    }
    Value::Str(String::new())
}

/// `AttributeError` for `value.attr`, as Python words it.
fn no_attribute(v: &Value, attr: &str) -> PyErr {
    PyErr::attribute(format!("'{}' object has no attribute '{attr}'", py_type_name(v)))
}

/// `len(v)`.
pub fn py_len_of(v: &Value) -> Result<i64, PyErr> {
    match v {
        Value::Str(s) => Ok(py_len(s) as i64),
        Value::List(l) => Ok(l.len() as i64),
        Value::Obj(o) => Ok(o.len() as i64),
        other => Err(PyErr::type_err(format!("object of type '{}' has no len()", py_type_name(other)))),
    }
}

/// The dict a record step reads its fields from, or the AttributeError
/// Python raises on `inp.get`.
fn as_dict<'a>(inp: &'a Value) -> Result<&'a Object, PyErr> {
    match inp {
        Value::Obj(o) => Ok(o),
        other => Err(no_attribute(other, "get")),
    }
}

impl Runner {
    /// `hook._payload_to_record`. `None` where Python returns None.
    pub fn payload_to_record(&self, p: &Object, fmt: &str) -> R<Option<Record>> {
        let _f = frame();
        let name_v = match tool_name_of(p) {
            None => return Ok(None),
            Some(v) => v,
        };
        // _classify_tool calls name.startswith, which only a str has.
        let name = match name_v {
            Value::Str(s) => s.clone(),
            other => return Err(no_attribute(other, "startswith").into()),
        };
        if is_patch_call(&name, fmt) {
            return Ok(None);
        }
        // A tool this list does not know, that carries a shell command, is
        // judged as a shell call, never dropped: a dropped call skips every
        // standing rule (security O34).
        // A patch writer carries its patch text under command; it is not a
        // shell call, and the warden reads its files as a patch.
        let step = if name != "apply_patch" && !known_tool(&name, fmt) && carries_command(&tool_input_of(p)) {
            "shell"
        } else {
            match classify_tool(&name, fmt) {
                Some(s) => s,
                None => return Ok(None),
            }
        };
        let inp = tool_input_of(p);
        let mut rec = Record { tool_name: name.clone(), step_type: step.to_string(), ..Default::default() };
        rec.obj.set("captured_at", Value::Null);
        rec.obj.set("session_id", safe_session_value(p.value("session_id"))?);
        rec.obj.set("tool_name", name.as_str());
        rec.obj.set("step_type", step);
        match step {
            "shell" => {
                let d = as_dict(&inp)?;
                let v = first_truthy(d, &["command", "cmd"]);
                rec.command = py_str_or_empty(&v)?;
                rec.obj.set("command", v);
            }
            "file_read" | "file_write" => {
                let d = as_dict(&inp)?;
                let mut v = first_truthy(d, &["file_path", "path", "filePath", "notebook_path", "pattern"]);
                if fmt == "openclaw" && name == "apply_patch" {
                    // The patch text names its files; the first is the path.
                    let text = first_truthy(d, &["patch", "input"]);
                    v = match super::decide::parse_apply_patch(&text)? {
                        Some(named) if !named.is_empty() => Value::Str(named[0].clone()),
                        _ => Value::Str(String::new()),
                    };
                }
                if let (Value::Str(path), Value::Str(cwd)) = (&v, p.value("cwd")) {
                    if !path.is_empty()
                        && !isabs(path)
                        && !path.starts_with('~')
                        && !path.contains('$')
                        && isabs(cwd)
                    {
                        v = Value::Str(normpath(&join2(cwd, path)));
                    }
                }
                rec.path = py_str_or_empty(&v)?;
                rec.obj.set("path", v);
                if step == "file_write" {
                    let content = first_truthy(d, &["content", "new_string", "newString"]);
                    rec.obj.set("content_len", py_len_of(&content)?);
                }
            }
            "network" => {
                let d = as_dict(&inp)?;
                let mut explicit = d.value("url").clone();
                if !explicit.truthy() {
                    if let Value::List(urls) = d.value("urls") {
                        if let Some(first) = urls.first() {
                            explicit = first.clone();
                        }
                    }
                }
                if explicit.truthy() {
                    rec.url = py_str_or_empty(&explicit)?;
                    rec.obj.set("url", explicit);
                } else if name == "WebSearch" {
                    let query = match d.value("query") {
                        Value::Str(s) => s.trim(),
                        _ => "",
                    };
                    if query.is_empty() {
                        rec.url = String::new();
                        rec.obj.set("url", "");
                    } else if has_explicit_scheme(query) {
                        rec.url = query.to_string();
                        rec.obj.set("url", query);
                    } else {
                        let synthetic =
                            format!("https://web-search.invalid/?q={}", percent_encode_query(query));
                        rec.url = synthetic.clone();
                        rec.is_web_search = true;
                        rec.obj.set("url", synthetic);
                        rec.obj.set("is_web_search", true);
                        if let Some(ad) = d.get("allowed_domains") {
                            if !matches!(ad, Value::Null) {
                                rec.allowed_domains = Some(ad.clone());
                                rec.obj.set("allowed_domains", ad.clone());
                            }
                        }
                    }
                } else {
                    let v = first_truthy(d, &["query"]);
                    rec.url = py_str_or_empty(&v)?;
                    rec.obj.set("url", v);
                }
            }
            _ => {
                if name == APPLY_PATCH_TOOL {
                    return Ok(None);
                }
                let (server, tool) = match parse_mcp_tool_name(&name) {
                    Some(st) => st,
                    None if fmt == "pi" => ("pi".to_string(), name.clone()),
                    None => return Ok(None),
                };
                let (args, raw) = match inp {
                    Value::Obj(o) if !o.keys().is_empty() => (o, None),
                    Value::Obj(o) => {
                        // The or-chain gave {}: an empty value (null, [], "",
                        // 0) that the host did send is still no object.
                        let sent = ["tool_input", "args", "input"]
                            .iter()
                            .find_map(|k| p.get(k).filter(|v| !matches!(v, Value::Obj(_))).cloned());
                        (o, sent)
                    }
                    other => (Object::new(), Some(other)),
                };
                rec.obj.set("mcp_server", server.as_str());
                rec.obj.set("mcp_tool", tool.as_str());
                rec.obj.set("arguments", raw.clone().unwrap_or_else(|| Value::Obj(args.clone())));
                rec.raw_arguments = raw;
                rec.mcp_server = server;
                rec.mcp_tool = tool;
                rec.arguments = args;
            }
        }
        let j = join_of(p);
        for k in j.keys() {
            rec.obj.set(k, j.value(k).clone());
        }
        Ok(Some(rec))
    }
}

impl Record {
    /// `record["arguments"]`: what the host sent, an object or not.
    pub fn arguments_value(&self) -> Value {
        self.raw_arguments.clone().unwrap_or_else(|| Value::Obj(self.arguments.clone()))
    }
}

/// The `_strings` helper of pane_rule and floor_config: every string inside
/// a value, to depth 8.
pub fn py_strings(v: &Value, depth: usize, out: &mut Vec<String>) {
    if depth > 8 {
        return;
    }
    match v {
        Value::Str(s) => out.push(s.clone()),
        Value::Obj(o) => {
            for k in o.keys() {
                py_strings(o.value(k), depth + 1, out);
            }
        }
        Value::List(l) => {
            for e in l {
                py_strings(e, depth + 1, out);
            }
        }
        _ => {}
    }
}

fn has_explicit_scheme(query: &str) -> bool {
    if let Some((prefix, _)) = query.split_once("://") {
        let bytes = prefix.as_bytes();
        if !bytes.is_empty()
            && bytes[0].is_ascii_alphabetic()
            && bytes[1..]
                .iter()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'+' | b'-' | b'.'))
        {
            return true;
        }
    }
    let lower = query.to_ascii_lowercase();
    ["file:", "data:", "javascript:", "ftp:", "gopher:", "mailto:"]
        .iter()
        .any(|p| lower.starts_with(p))
}

fn percent_encode_query(s: &str) -> String {
    const HEX: &[u8; 16] = b"0123456789ABCDEF";
    let mut out = String::with_capacity(s.len());
    for &b in s.as_bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'.' | b'_' | b'~' | b'/') {
            out.push(b as char);
        } else {
            out.push('%');
            out.push(HEX[(b >> 4) as usize] as char);
            out.push(HEX[(b & 0x0f) as usize] as char);
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hermes_and_openclaw_names_classify_under_their_own_format() {
        for (fmt, name, want) in [
            ("hermes", "terminal", Some("shell")),
            ("hermes", "read_file", Some("file_read")),
            ("hermes", "patch", Some("file_write")),
            ("hermes", "web_extract", Some("network")),
            ("hermes", "vision_analyze", None),
            ("claude", "terminal", None),
            ("openclaw", "exec", Some("shell")),
            ("openclaw", "apply_patch", Some("file_write")),
            ("openclaw", "web_fetch", Some("network")),
            ("openclaw", "message", None),
        ] {
            assert_eq!(classify_tool(name, fmt), want, "{fmt} {name}");
        }
    }

    /// Security Low point (the board's review): known_tool reads membership in
    /// the format's table, as Go's knownTool and the oracle's _known_tool
    /// do, never the type an entry maps to. Rust used to count a pi name
    /// classified as mcp as unknown, so a pi table entry mapped to mcp would
    /// have been taken for a guess. Every pi entry is known, whatever its
    /// type; a guessed name is not.
    #[test]
    fn known_tool_is_membership_in_the_formats_table() {
        for (name, _) in PI_TOOL_TYPE_MAP {
            assert!(known_tool(name, "pi"), "pi {name}");
            assert_eq!(classify_tool(name, "pi"), pi_tool_type(name), "pi {name}");
        }
        assert_eq!(classify_tool("todo_write", "pi"), Some("mcp"));
        assert!(!known_tool("todo_write", "pi"), "a guessed pi name is no known tool");
        assert!(known_tool("mcp__srv__x", "pi"));
        assert!(known_tool("Bash", "pi"));
        assert!(known_tool("terminal", "hermes") && !known_tool("terminal", "pi"));
        assert!(known_tool("exec", "openclaw") && !known_tool("vision_analyze", "hermes"));
    }
}
