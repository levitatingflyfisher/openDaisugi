//! A refused command, proposed to the owner:
//! ask.py's command_place, command_id, propose_command, take_approval and
//! approve_command, warden._standing_once and warden._no_envelope. A
//! standing rule's refusal writes proposals/<id>.json; the owner's tap on
//! the phone writes approvals/<id>.json (coppice, in its own process); the
//! warden honors it once, for the same id, session and text.

use super::decide::{Decision, APPROVED};
use super::envelope::{parse_envelope, Envelope};
use super::frames::frame;
use super::py::text::encode_utf8_strict;
use super::pyjson::{dumps, Object, Value};
use super::statefile::{self, Miss};
use super::statewrite;
use super::{catch, now_float, Runner, R};

const PROPOSALS: &str = "proposals";
const APPROVALS: &str = "approvals";
const COMMAND_KIND: &str = "command";
const COMMAND_TTL_S: f64 = 86400.0;

/// `ask.command_place`: the folder a line runs in, for its id.
/// A line whose first step is cd to an absolute path, then &&, runs there
/// whatever folder it starts from. Any other line, or a path with anything
/// the shell would expand, keeps cwd.
pub fn command_place(cwd: &str, line: &str) -> String {
    let keep = || cwd.to_string();
    let rest = line.trim_start_matches([' ', '\t']);
    let Some(after) = rest.strip_prefix("cd") else {
        return keep();
    };
    if !after.starts_with([' ', '\t']) {
        return keep();
    }
    let rest = after.trim_start_matches([' ', '\t']);
    let (path, rest) = if let Some(q) = rest.chars().next().filter(|c| *c == '\'' || *c == '"') {
        let Some(end) = rest[1..].find(q) else {
            return keep();
        };
        let (path, rest) = (&rest[1..1 + end], &rest[2 + end..]);
        if q == '"' && path.contains(['$', '`', '\\', '!']) {
            return keep();
        }
        (path, rest)
    } else {
        let Some(end) = rest.find([' ', '\t', ';', '&', '|', '<', '>', '(', ')']) else {
            return keep();
        };
        let (path, rest) = (&rest[..end], &rest[end..]);
        if path.contains(['$', '`', '\\', '\'', '"', '*', '?', '[', ']', '{', '}', '~', '!']) {
            return keep();
        }
        (path, rest)
    };
    if !path.starts_with('/') {
        return keep();
    }
    let rest = rest.trim_start_matches([' ', '\t']);
    if !rest.starts_with("&&") || rest.starts_with("&&&") {
        return keep();
    }
    path.to_string()
}

/// `ask.command_id`: the proposal id of one call, or None when the call has
/// no text to approve or a part is not text. kind is "shell" for every
/// command tool and the tool's name otherwise; the place is
/// command_place(cwd, detail). So an approval matches what the owner saw,
/// whatever tool or starting folder runs the line again.
pub fn command_id(kind: &Value, cwd: &Value, session: &Value, detail: &Value) -> Option<String> {
    let or_empty = |v: &Value| if v.truthy() { v.clone() } else { Value::Str(String::new()) };
    let parts = [kind.clone(), or_empty(cwd), or_empty(session), detail.clone()];
    if !detail.truthy() {
        return None;
    }
    let mut ps: Vec<String> = Vec::with_capacity(4);
    for p in &parts {
        match p {
            Value::Str(s) => ps.push(s.clone()),
            _ => return None,
        }
    }
    ps[1] = command_place(&ps[1], &ps[3]);
    let raw = encode_utf8_strict(&ps.join("\0")).ok()?;
    Some(format!("cmd-{}", &super::sha256::hexdigest(&raw)[..16]))
}

fn is_command_id(pid: &str) -> bool {
    pid.len() == 20
        && pid.starts_with("cmd-")
        && pid[4..].bytes().all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

/// A number that is no bool, as `isinstance(x, (int, float)) and not
/// isinstance(x, bool)` reads it, as a float.
fn number(v: &Value) -> Option<f64> {
    match v {
        Value::Int(t) => Some(t.parse::<f64>().unwrap_or(if t.starts_with('-') { f64::NEG_INFINITY } else { f64::INFINITY })),
        Value::Float(f) => Some(*f),
        _ => None,
    }
}

fn is_str(v: &Value, want: &str) -> bool {
    matches!(v, Value::Str(s) if s == want)
}

/// `ask.approve_command`: the owner's approval of one proposed call. None
/// once it is written, else the sentence that says why not. Only the
/// coppice server calls this, for the phone's card; it is here for the
/// tests that stand in for the phone.
pub fn approve_command(root: &str, pid: &str, by: &str) -> std::io::Result<Option<String>> {
    if !is_command_id(pid) {
        let shown = super::pyjson::repr(pid).unwrap_or_else(|| format!("'{pid}'"));
        return Ok(Some(format!("{shown} is not a command proposal id (cmd- and 16 hex digits)")));
    }
    let root = super::paths::path_str(root);
    let name = format!("{pid}.json");
    let body = match statefile::probe(&root, &[PROPOSALS], &name, None) {
        Err(Miss::Refused(_)) => return Ok(Some("the warden refuses its proposals folder".into())),
        Err(Miss::Missing) => None,
        Ok(fd) => super::ask::load(fd).ok().and_then(|(b, _)| b),
    };
    let Some(body) = body else {
        return Ok(Some(format!("no proposal {pid}. Run: daisugi warden proposals")));
    };
    if !is_str(body.value("kind"), COMMAND_KIND) || !is_str(body.value("id"), pid) {
        return Ok(Some(format!("{pid} is not a command proposal")));
    }
    let now = now_float();
    if !number(body.value("expiresAt")).is_some_and(|e| e > now) {
        return Ok(Some(format!("proposal {pid} has expired. Run the command again to propose it again.")));
    }
    let mut out = body.clone();
    out.set("approvedAt", now);
    out.set("approvedBy", by);
    statewrite::write_file(&root, &[APPROVALS], &name, &dumps(&Value::Obj(out), true), true)?;
    match statewrite::unlink_file(&root, &[PROPOSALS], &name) {
        Err(e) if statewrite::write_refused(&e).is_none() => Err(e),
        _ => Ok(None),
    }
}

/// `warden._NO_ENVELOPE_TEXT`: an envelope that permits nothing, what a
/// session with no envelope is judged against for the standing rules.
const NO_ENVELOPE_TEXT: &str =
    r#"{"id": "no-envelope", "generated_by": "warden", "task": "no envelope registered", "permissions": {}}"#;

/// `warden._no_envelope`, or None when it does not validate (a test pins
/// that it does).
pub fn no_envelope() -> Option<Envelope> {
    parse_envelope(NO_ENVELOPE_TEXT).ok()
}

impl Runner {
    /// `warden._standing_once`: a standing rule refused this call. When the
    /// owner approved this exact call, the approval is used up and the call
    /// is decided again without the standing rules. Else the call is
    /// written as a proposal, and the refusal names its id for the owner's
    /// tap on the phone.
    pub fn standing_once(&self, p: &Object, d: Decision, env: &Envelope) -> R<Decision> {
        let _f = frame();
        let truthy_or_empty = |v: &Value| if v.truthy() { v.clone() } else { Value::Str(String::new()) };
        let cwd = truthy_or_empty(p.value("cwd"));
        let session = truthy_or_empty(p.value("session_id"));
        let tool = d.tool_name.clone().map(Value::Str).unwrap_or(Value::Null);
        let kind = if d.step_type.as_deref() == Some("shell") { Value::Str("shell".into()) } else { tool };
        let Some(pid) = command_id(&kind, &cwd, &session, &Value::Str(d.detail.clone())) else {
            return Ok(d);
        };
        let (Value::Str(cwd), Value::Str(session)) = (cwd, session) else {
            return Ok(d);
        };
        let tool_name = d.tool_name.clone().unwrap_or_default();
        let step = || -> R<Option<Decision>> {
            if self.take_approval(&pid, &session, &d.detail)? {
                APPROVED.with(|a| a.set(true));
                let again = self.evaluate_call(p, env);
                APPROVED.with(|a| a.set(false));
                let mut again = again?;
                again.reason = format!("approved once by the owner ({pid}): {}", again.reason);
                return Ok(Some(again));
            }
            self.propose_command(&pid, &tool_name, &cwd, &session, &d.detail, &d.reason)?;
            Ok(None)
        };
        match catch(step())? {
            // The refusal stands as it was.
            Err(_) => Ok(d),
            Ok(Some(again)) => Ok(again),
            Ok(None) => {
                let mut out = d;
                // Approvals come only from the owner's phone tap.
                out.reason = format!("{} The owner can allow this one call with a tap on the phone: {pid}", out.reason);
                Ok(out)
            }
        }
    }

    /// `ask.propose_command`. A refused proposals/ takes none.
    fn propose_command(&self, pid: &str, tool: &str, cwd: &str, session: &str, detail: &str, rule: &str) -> R<()> {
        let now = now_float();
        let pane = match self.env.get("COPPICE_PANE") {
            Some(v) if !v.is_empty() => Value::Str(v.clone()),
            _ => Value::Null,
        };
        let body = Object::new()
            .with("id", pid)
            .with("kind", COMMAND_KIND)
            .with("scope", "once")
            .with("toolName", tool)
            .with("cwd", cwd)
            .with("sessionId", session)
            .with("pane", pane)
            .with("detail", detail)
            .with("rule", rule)
            .with("createdAt", now)
            .with("expiresAt", now + COMMAND_TTL_S);
        self.ask_write(PROPOSALS, &format!("{pid}.json"), &body).map(|_| ())
    }

    /// `ask.take_approval`: true when the owner approved this one call. The
    /// approval is removed as it is read, valid or not, so it is honored at
    /// most once. The id holds the kind and the place; the card's tool and
    /// folder are what the first call had.
    fn take_approval(&self, pid: &str, session: &str, detail: &str) -> R<bool> {
        let name = format!("{pid}.json");
        let (body, _) = self.ask_read(&[APPROVALS], &name)?;
        let Some(body) = body else {
            return Ok(false);
        };
        self.ask_drop(APPROVALS, &name)?;
        let t = now_float();
        Ok(is_str(body.value("id"), pid)
            && is_str(body.value("kind"), COMMAND_KIND)
            && is_str(body.value("sessionId"), session)
            && is_str(body.value("detail"), detail)
            && number(body.value("expiresAt")).is_some_and(|e| e > t))
    }
}
