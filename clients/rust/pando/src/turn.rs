//! The Turn hook event: the twin of Go's pando turn.go. A harness whose
//! transcript the hook does not read (pi) sends the messages of a turn as
//! they were said. The hook logs each once, into the branch the marker or
//! the folder names, as it logs a Claude chat; a worker's turn is never
//! logged.

use std::time::{Duration, SystemTime};

use super::chat::{Chat, Meta, KIND_STEWARD, KIND_USER};
use super::live::{HookEvent, Live};

/// The hook event name of a turn.
pub const TURN_EVENT: &str = "Turn";

/// One message of a Turn event: "user" or "assistant", its text, and when
/// it was said, in Unix milliseconds (pi's own message time).
#[derive(Clone, Debug, Default, PartialEq)]
pub struct TurnMsg {
    pub role: String,
    pub text: String,
    pub at_ms: i64,
}

impl TurnMsg {
    /// One message as Go's decoder reads it: a field of the wrong type is
    /// left empty, never an error.
    pub(crate) fn from_json(v: &serde_json::Value) -> TurnMsg {
        let s = |k: &str| v.get(k).and_then(|x| x.as_str()).unwrap_or("").to_string();
        TurnMsg { role: s("role"), text: s("text"), at_ms: v.get("at_ms").and_then(|x| x.as_i64()).unwrap_or(0) }
    }
}

/// The most messages one Turn event may carry; an event with more is
/// refused whole.
pub const TURN_MSGS_MAX: usize = 512;
/// The most bytes of one message's text that are kept; a longer text is
/// clipped and ends in "…".
pub const TURN_TEXT_MAX: usize = 64 << 10;

/// A harness or session name an act id can carry: no colon, no space, and
/// not empty (Go's ^[A-Za-z0-9._-]+$).
pub(crate) fn turn_name(s: &str) -> bool {
    !s.is_empty() && s.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
}

/// The harnesses that may send a Turn event: those whose transcript the
/// hook does not read. A harness with a transcript of its own (claude,
/// hermes, codex) is logged from that transcript, so a Turn event in its
/// name is forged and refused.
const TURN_HARNESSES: &[&str] = &["pi"];

/// Whether a Turn event is refused whole, before anything is made for it:
/// a harness off the list, a session id an act id cannot carry, too many
/// messages, or a marker that names one branch while the working dir is in
/// another branch's folder. Any process of the user can send a Turn event,
/// so each is hostile input (security review, 14 Nov 2026). Go's TurnRefused.
pub fn turn_refused(store_dir: &std::path::Path, marker: &str, ev: &HookEvent) -> bool {
    if !TURN_HARNESSES.contains(&ev.harness.as_str()) || !turn_name(&ev.session_id) || ev.messages.len() > TURN_MSGS_MAX {
        return true;
    }
    let m = marker.trim();
    if m.is_empty() {
        return false;
    }
    let f = super::branch::branch_for_cwd(store_dir, &ev.cwd);
    !f.is_empty() && f != m
}

/// The text of a Turn message as it is kept: cleaned, and at most
/// TURN_TEXT_MAX bytes, a clipped text ending in "…". Go's turnText.
fn turn_text(s: &str) -> String {
    let s = super::o42::clean_text(s);
    if s.len() > TURN_TEXT_MAX {
        return format!("{}…", super::fsutil::clip(&s, TURN_TEXT_MAX - '…'.len_utf8()));
    }
    s
}

/// A folder name as a Turn line shows it: cleaned, tab and newline too.
fn clean_name(s: &str) -> String {
    super::o42::clean_text(s).chars().filter(|&c| c != '\t' && c != '\n').collect()
}

/// Go's time.UnixMilli.
fn milli_time(ms: i64) -> SystemTime {
    let d = Duration::from_millis(ms.unsigned_abs());
    let t = if ms >= 0 { SystemTime::UNIX_EPOCH.checked_add(d) } else { SystemTime::UNIX_EPOCH.checked_sub(d) };
    t.unwrap_or(SystemTime::UNIX_EPOCH)
}

impl Chat {
    /// Logs the messages of a Turn event the log does not hold. The act id
    /// is <harness>:<session>:<role>:<at_ms>:<hash>, the hash the first 8
    /// hex digits of the SHA-256 of the kept text, so a harness that ends a
    /// run twice (pi's retries) logs each message once, and a sender that
    /// guesses the id first cannot drop the real message. A message of
    /// another role, or one with no words, is left out. The user's words
    /// are "<harness> user", never the owner's: anyone can send a Turn
    /// event. A reply keeps its own line. It returns how many messages it
    /// added, and the error that stopped it.
    pub fn log_turn(&mut self, ev: &HookEvent) -> (usize, Option<String>) {
        let sid = &ev.session_id;
        if turn_refused(std::path::Path::new(""), "", ev) {
            return (0, None);
        }
        let where_ = if ev.cwd.is_empty() {
            String::new()
        } else {
            format!(" in {}", clean_name(&super::import::go_base(&super::sys::clean(&ev.cwd))))
        };
        let user = format!("{} user", ev.harness);
        let mut n = 0;
        for m in &ev.messages {
            let text = turn_text(&m.text);
            if text.trim().is_empty() {
                continue;
            }
            let (kind, who) = match m.role.as_str() {
                "user" => (KIND_USER, user.as_str()),
                "assistant" => (KIND_STEWARD, ev.harness.as_str()),
                _ => continue,
            };
            let mut meta = Meta {
                src: ev.harness.clone(),
                chat: sid.clone(),
                who: who.into(),
                tag: format!("{} {}{}", ev.harness, m.role, where_),
                ..Default::default()
            };
            if kind == KIND_STEWARD {
                meta.line = super::summaryline::reply_line(&text);
            }
            let hash = super::sha256::hex(text.as_bytes());
            let live = Live {
                kind: kind.into(),
                text: format!("{} {}{}: {}", ev.harness, m.role, where_, text),
                at: Some(milli_time(m.at_ms)),
                act: format!("{}:{}:{}:{}:{}", ev.harness, sid, m.role, m.at_ms, &hash[..8]),
                meta,
            };
            match self.append_live_msg(&live) {
                Ok(true) => n += 1,
                Ok(false) => {}
                Err(e) => return (n, Some(e)),
            }
        }
        (n, None)
    }
}
