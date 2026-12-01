//! Floor timers (`timer.add`, `timer.list`, `timer.remove`), matching Go's
//! `internal/server/timers.go`.

use std::os::unix::fs::OpenOptionsExt;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::{SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::gojson;
use crate::proto::{self, Request, Response};

use super::{Client, Server};

const TIMERS_FILE: &str = "timers.json";
const MAX_TIMERS: usize = 64;
const MAX_TIMER_TEXT: usize = 2000;
pub const TIMER_REFUSAL: &str = "only the operator or a pane sets or removes a timer.";

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Timer {
    pub id: String,
    pub label: String,
    pub text: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub at: String,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub every_s: i64,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub once: bool,
    pub next: i64,
}

fn is_zero(v: &i64) -> bool {
    *v == 0
}

#[derive(Default)]
pub struct TimerState {
    pub timers: Vec<Timer>,
    pub seq: i64,
}

fn parse_at(at: &str) -> Option<(u32, u32)> {
    let (hh, mm) = at.split_once(':')?;
    if hh.len() != 2 || mm.len() != 2 {
        return None;
    }
    let h: u32 = hh.parse().ok()?;
    let m: u32 = mm.parse().ok()?;
    if h > 23 || m > 59 {
        return None;
    }
    Some((h, m))
}

fn parse_go_duration_secs(s: &str) -> Option<i64> {
    if s.is_empty() || s.starts_with('-') {
        return None;
    }
    let bytes = s.as_bytes();
    let mut i = 0;
    let mut total_ns: f64 = 0.0;
    while i < bytes.len() {
        let start = i;
        while i < bytes.len() && (bytes[i].is_ascii_digit() || bytes[i] == b'.') {
            i += 1;
        }
        if i == start {
            return None;
        }
        let val: f64 = s[start..i].parse().ok()?;
        let ustart = i;
        while i < bytes.len() && !bytes[i].is_ascii_digit() && bytes[i] != b'.' {
            i += 1;
        }
        let mult: f64 = match &s[ustart..i] {
            "ns" => 1.0,
            "us" | "µs" | "μs" => 1e3,
            "ms" => 1e6,
            "s" => 1e9,
            "m" => 60e9,
            "h" => 3600e9,
            _ => return None,
        };
        total_ns += val * mult;
    }
    if total_ns < 1e9 {
        return None;
    }
    Some((total_ns / 1e9) as i64)
}

fn format_local_hm(unix_s: i64) -> String {
    let mut tm: libc::tm = unsafe { std::mem::zeroed() };
    let t = unix_s as libc::time_t;
    unsafe {
        libc::localtime_r(&t, &mut tm);
    }
    format!(
        "{:04}-{:02}-{:02} {:02}:{:02}",
        tm.tm_year + 1900,
        tm.tm_mon + 1,
        tm.tm_mday,
        tm.tm_hour,
        tm.tm_min
    )
}

fn next_at_local(h: u32, m: u32, now_s: i64) -> i64 {
    let mut tm: libc::tm = unsafe { std::mem::zeroed() };
    let t = now_s as libc::time_t;
    unsafe {
        libc::localtime_r(&t, &mut tm);
    }
    tm.tm_hour = h as libc::c_int;
    tm.tm_min = m as libc::c_int;
    tm.tm_sec = 0;
    tm.tm_isdst = -1;
    let mut cand = unsafe { libc::mktime(&mut tm) } as i64;
    if cand <= now_s {
        tm.tm_mday += 1;
        tm.tm_isdst = -1;
        cand = unsafe { libc::mktime(&mut tm) } as i64;
    }
    cand
}

fn fmt_every(secs: i64) -> String {
    let h = secs / 3600;
    let m = (secs % 3600) / 60;
    let s = secs % 60;
    if h > 0 {
        format!("{h}h{m}m{s}s")
    } else if m > 0 {
        format!("{m}m{s}s")
    } else {
        format!("{s}s")
    }
}

fn may_not_set_timers(c: &Arc<Client>) -> bool {
    let ro = c.role();
    if !ro.plugin.is_empty() {
        return true;
    }
    let st = c.st.lock().unwrap_or_else(|e| e.into_inner());
    st.name_from == "token" && !st.name.is_empty()
}

fn now_unix() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

impl Server {
    pub(super) fn register_timer_commands(self: &Arc<Server>) {
        let _ = self.handle("timer.add", Arc::new(|s, c, r| s.handle_timer_add(c, r)));
        let _ = self.handle("timer.list", Arc::new(|s, c, r| s.handle_timer_list(c, r)));
        let _ = self.handle(
            "timer.remove",
            Arc::new(|s, c, r| s.handle_timer_remove(c, r)),
        );
    }

    fn save_timers_locked(&self, ts: &[Timer]) -> Result<(), String> {
        if self.cfg.data_dir.as_os_str().is_empty() {
            return Ok(());
        }
        let path: PathBuf = self.cfg.data_dir.join(TIMERS_FILE);
        let body = serde_json::to_vec_pretty(ts).map_err(|e| e.to_string())?;
        let tmp = PathBuf::from(format!("{}.tmp", path.display()));
        std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .mode(0o600)
            .open(&tmp)
            .and_then(|mut f| std::io::Write::write_all(&mut f, &body))
            .and_then(|_| std::fs::rename(&tmp, &path))
            .map_err(|e| e.to_string())
    }

    fn handle_timer_add(&self, c: &Arc<Client>, r: &Request) -> Response {
        if may_not_set_timers(c) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, TIMER_REFUSAL);
        }
        let label = r.s("label").trim().to_string();
        let text = r.s("text").trim().to_string();
        if label.is_empty() || text.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "timer add needs --label and a text. Example: coppice timer add --label Steward --at 04:30 check the daily brief",
            );
        }
        if text.len() > MAX_TIMER_TEXT {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "the text is {} bytes. A timer's text may be {MAX_TIMER_TEXT} bytes at most.",
                    text.len()
                ),
            );
        }
        let at = r.s("at");
        let every = r.s("every");
        let in_v = r.s("in");
        let set = [!at.is_empty(), !every.is_empty(), !in_v.is_empty()]
            .into_iter()
            .filter(|b| *b)
            .count();
        if set != 1 {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "timer add takes one of --at HH:MM (every day), --every DURATION or --in DURATION.",
            );
        }
        let now_s = now_unix();
        let mut t = Timer {
            id: String::new(),
            label,
            text,
            at: String::new(),
            every_s: 0,
            once: false,
            next: 0,
        };
        if !at.is_empty() {
            let Some((h, m)) = parse_at(&at) else {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    &format!(
                        "--at takes a time of day as HH:MM, such as 04:30, not {}.",
                        crate::sys::go_quote(&at)
                    ),
                );
            };
            t.at = at;
            t.next = next_at_local(h, m, now_s);
        } else {
            let (word, flag) = if !in_v.is_empty() {
                (in_v.as_str(), "--in")
            } else {
                (every.as_str(), "--every")
            };
            let Some(secs) = parse_go_duration_secs(word) else {
                return proto::err_resp(
                    &r.id,
                    proto::ERR_BAD_REQUEST,
                    &format!(
                        "{flag} takes a duration of a second or more, such as 30m or 2h, not {}.",
                        crate::sys::go_quote(word)
                    ),
                );
            };
            if !in_v.is_empty() {
                t.once = true;
            } else {
                t.every_s = secs;
            }
            t.next = now_s + secs;
        }
        let mut st = self.timers.lock().unwrap_or_else(|e| e.into_inner());
        if st.timers.len() >= MAX_TIMERS {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "there are {} timers already. Remove one first: coppice timer list",
                    st.timers.len()
                ),
            );
        }
        st.seq += 1;
        while st.timers.iter().any(|x| x.id == format!("t{}", st.seq)) {
            st.seq += 1;
        }
        t.id = format!("t{}", st.seq);
        st.timers.push(t.clone());
        if let Err(err) = self.save_timers_locked(&st.timers) {
            st.timers.pop();
            return proto::err_resp(
                &r.id,
                proto::ERR_INTERNAL,
                &format!("the timer was not saved: {err}"),
            );
        }
        proto::ok_resp(
            &r.id,
            gojson::map(vec![
                ("id", json!(t.id)),
                ("label", json!(t.label)),
                ("next", json!(t.next)),
                ("next_at", json!(format_local_hm(t.next))),
            ]),
        )
    }

    fn handle_timer_list(&self, _c: &Arc<Client>, r: &Request) -> Response {
        let mut ts = self
            .timers
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .timers
            .clone();
        ts.sort_by_key(|t| t.next);
        let rows: Vec<Value> = ts
            .into_iter()
            .map(|t| {
                let when = if !t.at.is_empty() {
                    format!("every day at {}", t.at)
                } else if t.every_s > 0 {
                    format!("every {}", fmt_every(t.every_s))
                } else {
                    "once".to_string()
                };
                gojson::map(vec![
                    ("id", json!(t.id)),
                    ("label", json!(t.label)),
                    ("text", json!(t.text)),
                    ("when", json!(when)),
                    ("next", json!(t.next)),
                    ("next_at", json!(format_local_hm(t.next))),
                ])
            })
            .collect();
        proto::ok_resp(&r.id, gojson::map(vec![("timers", Value::Array(rows))]))
    }

    fn handle_timer_remove(&self, c: &Arc<Client>, r: &Request) -> Response {
        if may_not_set_timers(c) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, TIMER_REFUSAL);
        }
        let id = r.s("id");
        let mut st = self.timers.lock().unwrap_or_else(|e| e.into_inner());
        let Some(pos) = st.timers.iter().position(|t| t.id == id) else {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "no timer {}. Run: coppice timer list",
                    crate::sys::go_quote(&id)
                ),
            );
        };
        st.timers.remove(pos);
        let _ = self.save_timers_locked(&st.timers);
        proto::ok_resp(
            &r.id,
            gojson::map(vec![("id", json!(id)), ("removed", json!(true))]),
        )
    }
}
