//! Rule-built summary node headers: time span, speakers, chat, and named ids/dates.
//! The twin of Go's clients/go/pando/header.go.

use std::collections::HashSet;
use std::sync::OnceLock;

use regex::Regex;

use super::chat::{flat, parse_date, unix_secs, Message};
use crate::civil;

/// Caps the ids and dates a header lists.
pub const HEADER_REFS: usize = 8;
const HEADER_CHATS: usize = 2;
const HEADER_SPEAKERS: usize = 4;

fn cmd_id_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"\bcmd-[0-9a-f]{4,}\b").expect("fixed"))
}

fn board_id_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"\bboard-\d{4}\b").expect("fixed"))
}

fn hex_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"(^|[^\w-])([0-9a-f]{7,40})\b").expect("fixed"))
}

fn iso_date_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"\b\d{4}-\d{2}-\d{2}\b").expect("fixed"))
}

fn day_mon_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"(?i)\b(\d{1,2}) (jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*")
            .expect("fixed")
    })
}

/// Header of a run of messages, oldest first.
pub fn header_from(msgs: &[Message]) -> String {
    let mut parts: Vec<String> = Vec::new();
    let span = span_of(msgs);
    if !span.is_empty() {
        parts.push(span);
    }
    let mut who: Vec<String> = Vec::new();
    let mut chats: Vec<String> = Vec::new();
    let mut refs: Vec<String> = Vec::new();
    let mut seen: HashSet<String> = HashSet::new();
    for m in msgs {
        let w = if m.who.is_empty() {
            m.kind.as_str()
        } else {
            m.who.as_str()
        };
        if !w.is_empty() && seen.insert(format!("w\x00{w}")) {
            who.push(w.to_string());
        }
        let ch = short_chat(&m.chat);
        if !ch.is_empty() && seen.insert(format!("c\x00{ch}")) {
            chats.push(ch);
        }
        for r in refs_of(&m.text) {
            if seen.insert(format!("r\x00{r}")) {
                refs.push(r);
            }
        }
    }
    if !who.is_empty() {
        parts.push(cap_list(&who, HEADER_SPEAKERS, ", "));
    }
    if !chats.is_empty() {
        parts.push(format!("chat {}", cap_list(&chats, HEADER_CHATS, ", ")));
    }
    if !refs.is_empty() {
        parts.push(cap_list(&refs, HEADER_REFS, " "));
    }
    if parts.is_empty() {
        return String::new();
    }
    format!("[{}]", flat(&parts.join(" \u{00b7} ")))
}

fn cap_list(items: &[String], n: usize, sep: &str) -> String {
    if items.len() <= n {
        items.join(sep)
    } else {
        format!("{} +{} more", items[..n].join(sep), items.len() - n)
    }
}

fn short_chat(ch: &str) -> String {
    let ch = ch.trim();
    if ch.len() > 8 {
        ch[..8].to_string()
    } else {
        ch.to_string()
    }
}

/// Time of first and last message, in UTC and short:
/// "11-12 21:00", "11-12 21:00\u{2013}22:14", or "11-12 23:50\u{2013}11-13 00:10".
pub fn span_of(msgs: &[Message]) -> String {
    let mut first: Option<i64> = None;
    let mut last: Option<i64> = None;
    for m in msgs {
        let Some(t) = parse_date(&m.date) else {
            continue;
        };
        let s = unix_secs(t);
        first = Some(match first {
            None => s,
            Some(f) if s < f => s,
            Some(f) => f,
        });
        last = Some(match last {
            None => s,
            Some(l) if s > l => s,
            Some(l) => l,
        });
    }
    let (Some(fs), Some(ls)) = (first, last) else {
        return String::new();
    };
    let (fy, fmo, fd, fh, fmi, _) = civil(fs);
    let (ly, lmo, ld, lh, lmi, _) = civil(ls);
    let a = format!("{fmo:02}-{fd:02} {fh:02}:{fmi:02}");
    if fmo == lmo && fd == ld && fh == lh && fmi == lmi {
        return a;
    }
    if fy == ly && fmo == lmo && fd == ld {
        return format!("{a}\u{2013}{lh:02}:{lmi:02}");
    }
    format!("{a}\u{2013}{lmo:02}-{ld:02} {lh:02}:{lmi:02}")
}

/// Ids and dates a text names, each as written, in the order they appear.
pub fn refs_of(text: &str) -> Vec<String> {
    let mut hits: Vec<(usize, String)> = Vec::new();
    for re in [cmd_id_re(), board_id_re(), iso_date_re(), day_mon_re()] {
        for m in re.find_iter(text) {
            hits.push((m.start(), m.as_str().to_string()));
        }
    }
    for cap in hex_re().captures_iter(text) {
        let Some(m) = cap.get(2) else { continue };
        let h = m.as_str();
        let b = m.end();
        if b < text.len() && text.as_bytes()[b] == b'-' {
            continue; // head of a dashed id (UUID), not a commit
        }
        let has_digit = h.bytes().any(|c| c.is_ascii_digit());
        let has_alpha = h.bytes().any(|c| matches!(c, b'a'..=b'f'));
        if has_digit && has_alpha {
            hits.push((m.start(), h.to_string()));
        }
    }
    hits.sort_by_key(|(at, _)| *at);
    hits.into_iter().map(|(_, s)| s).collect()
}
