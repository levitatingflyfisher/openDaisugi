//! hook-usage.jsonl: each hook call adds one line, the view it gave, the
//! messages it saved, or the miss and its cause. Counts only, never store
//! text. The twin of Go's pando hookusage.go.

use std::io::Write;
use std::path::Path;
use std::time::SystemTime;

use serde_json::Value;

use super::chat::{date_text, parse_date, ERR_LOCKED};
use super::fsutil::{self, json_str};

/// The file in the store dir where each hook call adds one line.
pub const HOOK_USAGE_NAME: &str = "hook-usage.jsonl";

/// One line of hook-usage.jsonl.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct HookUsage {
    pub at: String,
    pub event: String,
    /// The size of the view a SessionStart gave the agent.
    pub view_bytes: i64,
    /// How many new messages a save logged. A save that found nothing new
    /// still counts as a save, with saved 0.
    pub saved: i64,
    /// Why the hook gave no view or saved nothing: "locked" (the store was
    /// held past the wait), "error", or "" for none.
    pub miss: String,
}

impl HookUsage {
    /// The line as Go's json.Marshal writes the struct: at, event,
    /// view_bytes (left out when 0), saved, miss (left out when "").
    pub fn to_json(&self) -> String {
        let mut s = format!("{{\"at\":{},\"event\":{}", json_str(&self.at), json_str(&self.event));
        if self.view_bytes != 0 {
            s.push_str(&format!(",\"view_bytes\":{}", self.view_bytes));
        }
        s.push_str(&format!(",\"saved\":{}", self.saved));
        if !self.miss.is_empty() {
            s.push_str(&format!(",\"miss\":{}", json_str(&self.miss)));
        }
        s.push('}');
        s
    }

    /// Reads a line as Go's json.Unmarshal into the struct does: null is the
    /// empty line, a key matches its field in any case, a null value leaves
    /// the field, and a value of the wrong type spoils the line (None).
    fn from_json(b: &str) -> Option<HookUsage> {
        let v: Value = serde_json::from_str(b).ok()?;
        let mut u = HookUsage::default();
        let m = match v {
            Value::Null => return Some(u),
            Value::Object(m) => m,
            _ => return None,
        };
        for (k, x) in &m {
            if x.is_null() {
                continue;
            }
            let k = k.to_ascii_lowercase();
            match k.as_str() {
                "at" => u.at = x.as_str()?.to_string(),
                "event" => u.event = x.as_str()?.to_string(),
                "miss" => u.miss = x.as_str()?.to_string(),
                "view_bytes" => u.view_bytes = x.as_i64()?,
                "saved" => u.saved = x.as_i64()?,
                _ => {}
            }
        }
        Some(u)
    }
}

/// Sums hook-usage lines.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct HookUsageSummary {
    pub views: i64,
    pub view_bytes: i64,
    pub saves: i64,
    pub saved: i64,
    pub misses: i64,
    pub miss_locked: i64,
}

impl HookUsageSummary {
    /// The mean view size of the views given, 0 when none.
    pub fn avg_view_bytes(&self) -> i64 {
        if self.views == 0 {
            return 0;
        }
        self.view_bytes / self.views
    }
}

/// Adds up lines.
pub fn summarize_hook_usage(lines: &[HookUsage]) -> HookUsageSummary {
    let mut s = HookUsageSummary::default();
    for u in lines {
        if !u.miss.is_empty() {
            s.misses += 1;
            if u.miss == "locked" {
                s.miss_locked += 1;
            }
        } else if u.event == "SessionStart" {
            if u.view_bytes > 0 {
                s.views += 1;
                s.view_bytes += u.view_bytes;
            }
        } else {
            s.saves += 1;
            s.saved += u.saved;
        }
    }
    s
}

/// Reads the lines of the store at dir dated at or after since (None reads
/// all). A torn line is skipped; a missing file is no line.
pub fn read_hook_usage(dir: &Path, since: Option<SystemTime>) -> Result<Vec<HookUsage>, String> {
    let p = dir.join(HOOK_USAGE_NAME);
    let b = match std::fs::read(&p) {
        Ok(b) => b,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(fsutil::path_err("open", &p, &e)),
    };
    let mut out = Vec::new();
    for l in b.split(|&c| c == b'\n') {
        let l = l.strip_suffix(b"\r").unwrap_or(l);
        let Ok(l) = std::str::from_utf8(l) else { continue };
        let Some(u) = HookUsage::from_json(l) else { continue };
        if let Some(since) = since {
            match parse_date(&u.at) {
                Some(t) if t >= since => {}
                _ => continue,
            }
        }
        out.push(u);
    }
    Ok(out)
}

/// Appends one line. One short write with O_APPEND, so lines from hooks that
/// run at once do not interleave. A failure is ignored: the count must never
/// fail the chat.
pub fn record_hook_usage(dir: &Path, mut u: HookUsage) {
    use std::os::unix::fs::OpenOptionsExt;
    if u.at.is_empty() {
        u.at = date_text(SystemTime::now());
    }
    if fsutil::ensure_dir_plain(dir).is_err() {
        return;
    }
    let Ok(mut f) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .mode(fsutil::FILE_MODE)
        .open(dir.join(HOOK_USAGE_NAME))
    else {
        return;
    };
    let _ = f.write_all(format!("{}\n", u.to_json()).as_bytes());
}

/// Names the cause of a hook's miss.
pub fn miss_of(err: &str) -> String {
    if err == ERR_LOCKED {
        "locked".into()
    } else {
        "error".into()
    }
}
