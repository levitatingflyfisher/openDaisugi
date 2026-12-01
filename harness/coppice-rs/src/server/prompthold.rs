//! Holding typing verbs when a pane is at a permission prompt, matching Go's
//! `internal/server/prompthold.go` and `heldstore.go`.
//!
//! Only the person (an operator connection attached to the pane, not view only)
//! answers a permission prompt. Any typing verb (`pane.send_text`,
//! `pane.send_keys`, `pane.run`, `agent.prompt`) from anyone else while the
//! pane is at a prompt or already holds messages is queued and delivered once
//! the prompt has cleared for `HOLD_SETTLE`.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::os::unix::fs::OpenOptionsExt;
use std::path::PathBuf;
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

use serde::Serialize;
use serde_json::json;

use crate::detect;
use crate::gojson;
use crate::proto::{self, Request};
use crate::state;

use super::{panes, role, Client, Handler, Server};

/// What a held message's reply says.
pub const HELD_NOTE: &str =
    "held: the pane is at a permission prompt; it will be delivered when the prompt is answered";

const MAX_HELD: usize = 16;
const MAX_HELD_BYTES: usize = 64 << 10;
const HOLD_SETTLE: Duration = Duration::from_secs(1);
const HOLD_POLL: Duration = Duration::from_millis(100);
const HELD_GONE_WAIT: Duration = Duration::from_secs(5);
const HARNESS_ASK_ID: &str = "harness";
const HELD_FILE: &str = "held.json";

struct HeldMsg {
    h: Handler,
    c: Arc<Client>,
    r: Request,
    from: String,
    from_label: String,
    bytes: usize,
    verb: String,
}

struct HeldQueue {
    items: Vec<HeldMsg>,
    bytes: usize,
    running: bool,
    label: String,
}

#[derive(Default)]
pub struct HoldFields {
    held: HashMap<String, HeldQueue>,
}

#[derive(Serialize)]
struct SavedHeld {
    #[serde(skip_serializing_if = "String::is_empty")]
    label: String,
    items: Vec<SavedHeldMsg>,
}

#[derive(Serialize, serde::Deserialize)]
struct SavedHeldMsg {
    verb: String,
    text: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    from: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    from_label: String,
}

#[derive(serde::Deserialize)]
struct LoadedHeld {
    #[serde(default)]
    label: String,
    #[serde(default)]
    items: Vec<SavedHeldMsg>,
}

fn held_text(m: &HeldMsg) -> String {
    match m.verb.as_str() {
        "pane.send_keys" => m
            .r
            .str_slice("keys")
            .unwrap_or_default()
            .join(" "),
        "pane.run" => m.r.s("line"),
        _ => m.r.s("text"),
    }
}

fn saved_of(m: &HeldMsg) -> SavedHeldMsg {
    SavedHeldMsg {
        verb: m.verb.clone(),
        text: held_text(m),
        from: m.from.clone(),
        from_label: m.from_label.clone(),
    }
}

fn held_count(n: usize) -> String {
    if n == 1 {
        "1 held message".to_string()
    } else {
        format!("{n} held messages")
    }
}

fn from_words(items: &[SavedHeldMsg]) -> String {
    let mut seen: HashSet<String> = HashSet::new();
    let mut names: Vec<String> = Vec::new();
    for m in items {
        let name = if !m.from_label.is_empty() {
            m.from_label.clone()
        } else {
            m.from.clone()
        };
        if name.is_empty() || !seen.insert(name.clone()) {
            continue;
        }
        names.push(name);
    }
    if names.is_empty() {
        return String::new();
    }
    names.sort();
    format!(" from {}", names.join(" and "))
}

fn is_person(c: &Arc<Client>, id: &str) -> bool {
    if c.role().no_allow {
        return false;
    }
    c.operator(id) && !c.view_only_on(id)
}

fn pane_of(r: &Request) -> String {
    r.s("pane")
}

fn sender_pane(c: &Arc<Client>) -> String {
    let ro = c.role();
    if ro.pane {
        ro.pane_id
    } else {
        String::new()
    }
}

fn typing_args_error(r: &Request) -> Option<String> {
    match r.cmd.as_str() {
        "pane.send_text" => {
            if r.str("text").is_none() {
                return Some(
                    "pane.send_text needs text. Pass \"\" explicitly to send a bare Enter."
                        .to_string(),
                );
            }
        }
        "agent.prompt" => {
            if r.str("text").is_none() {
                return Some("agent.prompt needs text.".to_string());
            }
        }
        "pane.run" => {
            if r.str("line").is_none() {
                return Some("pane.run needs line. Pass the line to type.".to_string());
            }
        }
        "pane.send_keys" => {
            let Some(keys) = r.str_slice("keys") else {
                return Some(format!(
                    "pane.send_keys needs keys. Known keys: {}",
                    panes::key_names()
                ));
            };
            if keys.is_empty() {
                return Some(format!(
                    "pane.send_keys needs keys. Known keys: {}",
                    panes::key_names()
                ));
            }
            for k in &keys {
                if panes::named_key(k).is_none() && k.chars().count() != 1 {
                    return Some(format!(
                        "key {} is not known. Known keys: {}",
                        crate::sys::go_quote(k),
                        panes::key_names()
                    ));
                }
            }
        }
        _ => {}
    }
    None
}

fn held_size(r: &Request) -> usize {
    let mut n = 0usize;
    for k in ["text", "line", "keys"] {
        if let Some(raw) = r.params.get(k) {
            n += raw.get().len();
        }
    }
    n
}

fn delivery_copy(r: &Request) -> Request {
    let mut params = BTreeMap::new();
    for (k, v) in &r.params {
        if k == "wait" {
            continue;
        }
        params.insert(k.clone(), v.clone());
    }
    Request {
        id: r.id.clone(),
        cmd: r.cmd.clone(),
        params,
        raw_id: r.raw_id.clone(),
    }
}

impl Server {
    /// Whether pane `id` currently shows a permission prompt or open ask.
    pub(super) fn at_permission_prompt(&self, id: &str) -> bool {
        let verdict = self.screen_verdict(id);
        let screen_ok = verdict.is_some();
        if let Some(v) = &verdict {
            if v.matched && v.state == detect::STATE_BLOCKED {
                return true;
            }
        }
        let Some(cur) = self.states.current(id) else {
            return false;
        };
        if cur.state != state::STATE_BLOCKED {
            return false;
        }
        if cur.source == state::SRC_MANIFEST && screen_ok {
            return false;
        }
        if let Some(a) = &cur.ask {
            if a.id != HARNESS_ASK_ID && Server::now_seconds() >= a.deadline {
                return false;
            }
        }
        true
    }

    /// Wraps a typing verb so non-person calls to a pane at a permission prompt
    /// are held until the prompt is answered.
    pub(super) fn holdable(h: Handler) -> Handler {
        Arc::new(move |s: &Arc<Server>, c: &Arc<Client>, r: &Request| {
            let id = pane_of(r);
            if id.is_empty() || is_person(c, &id) {
                return h(s, c, r);
            }
            let Some(rec) = s.tree.pane(&id) else {
                return h(s, c, r);
            };
            if rec.closed || s.live(&id).is_none() {
                return h(s, c, r);
            }
            if c.view_only_on(&id) {
                return role::refuse_view_only(r, &id);
            }
            if let Some(msg) = typing_args_error(r) {
                return proto::err_resp(&r.id, proto::ERR_BAD_REQUEST, &msg);
            }
            let holding = {
                let g = s.prompt_hold.lock().unwrap_or_else(|e| e.into_inner());
                g.held.get(&id).is_some_and(|q| !q.items.is_empty())
            };
            if !holding && !s.at_permission_prompt(&id) {
                return h(s, c, r);
            }
            match s.hold(&id, h.clone(), c.clone(), r) {
                Ok(n) => proto::ok_resp(
                    &r.id,
                    gojson::map(vec![
                        ("sent", json!(0)),
                        ("held", json!(n)),
                        ("note", json!(HELD_NOTE)),
                    ]),
                ),
                Err(err) => proto::err_resp(&r.id, proto::ERR_BAD_REQUEST, &err),
            }
        })
    }

    fn save_held_locked(&self, g: &HoldFields) {
        if self.cfg.data_dir.as_os_str().is_empty() {
            return;
        }
        let mut all: BTreeMap<String, SavedHeld> = BTreeMap::new();
        for (id, q) in &g.held {
            if q.items.is_empty() {
                continue;
            }
            all.insert(
                id.clone(),
                SavedHeld {
                    label: q.label.clone(),
                    items: q.items.iter().map(saved_of).collect(),
                },
            );
        }
        let path: PathBuf = self.cfg.data_dir.join(HELD_FILE);
        if all.is_empty() {
            let _ = std::fs::remove_file(&path);
            return;
        }
        let Ok(body) = serde_json::to_vec(&all) else {
            return;
        };
        let tmp = PathBuf::from(format!("{}.tmp", path.display()));
        let wrote = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .mode(0o600)
            .open(&tmp)
            .and_then(|mut f| std::io::Write::write_all(&mut f, &body));
        if wrote.is_ok() {
            let _ = std::fs::rename(&tmp, &path);
        }
    }

    fn hold(
        self: &Arc<Server>,
        id: &str,
        h: Handler,
        c: Arc<Client>,
        r: &Request,
    ) -> Result<usize, String> {
        let size = held_size(r);
        let label = self.label_of(id);
        let from = sender_pane(&c);
        let from_label = if from.is_empty() {
            String::new()
        } else {
            self.label_of(&from)
        };
        let mut g = self.prompt_hold.lock().unwrap_or_else(|e| e.into_inner());
        let q = g.held.entry(id.to_string()).or_insert_with(|| HeldQueue {
            items: Vec::new(),
            bytes: 0,
            running: false,
            label: String::new(),
        });
        q.label = label.clone();
        if q.items.len() >= MAX_HELD || q.bytes + size > MAX_HELD_BYTES {
            return Err(format!(
                "{label} is at a permission prompt and holds {} messages, {} bytes, already. \
                 It holds {MAX_HELD} messages and {MAX_HELD_BYTES} bytes at most. Send again once the prompt is answered.",
                q.items.len(),
                q.bytes,
            ));
        }
        q.items.push(HeldMsg {
            h,
            c,
            r: delivery_copy(r),
            from,
            from_label,
            bytes: size,
            verb: r.cmd.clone(),
        });
        q.bytes += size;
        let len = q.items.len();
        let spawn = !q.running;
        if spawn {
            q.running = true;
        }
        self.save_held_locked(&g);
        drop(g);
        if spawn {
            let srv = self.clone();
            let pid = id.to_string();
            thread::spawn(move || srv.run_held(&pid));
        }
        Ok(len)
    }

    fn run_held(self: Arc<Server>, id: &str) {
        let mut clear_since: Option<Instant> = None;
        let mut gone_since: Option<Instant> = None;
        let mut sent: usize = 0;
        loop {
            if self.is_closed() {
                return;
            }
            {
                let mut g = self.prompt_hold.lock().unwrap_or_else(|e| e.into_inner());
                let empty = g.held.get(id).is_none_or(|q| q.items.is_empty());
                if empty {
                    let label = g
                        .held
                        .remove(id)
                        .filter(|q| !q.label.is_empty())
                        .map(|q| q.label)
                        .unwrap_or_else(|| id.to_string());
                    drop(g);
                    if sent > 0 {
                        self.note(
                            &format!(
                                "{label}'s prompt was answered, so {} went.",
                                held_count(sent)
                            ),
                            id,
                        );
                    }
                    return;
                }
            }
            let rec = self.tree.pane(id);
            let live = self.live(id).is_some();
            if rec.as_ref().is_none_or(|r| r.closed) {
                self.drop_held(id);
                return;
            }
            if !live {
                match gone_since {
                    None => gone_since = Some(Instant::now()),
                    Some(t) if t.elapsed() >= HELD_GONE_WAIT => {
                        self.drop_held(id);
                        return;
                    }
                    _ => {}
                }
                if self.tick_stop.wait(Some(HOLD_POLL)) {
                    return;
                }
                continue;
            }
            gone_since = None;
            let q_idle = self
                .prompt
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .queue_idle(id);
            if self.at_permission_prompt(id) || !q_idle {
                clear_since = None;
            } else if clear_since.is_none() {
                clear_since = Some(Instant::now());
            } else if clear_since.is_some_and(|t| t.elapsed() >= HOLD_SETTLE) {
                let head = {
                    let mut g = self.prompt_hold.lock().unwrap_or_else(|e| e.into_inner());
                    let popped = g.held.get_mut(id).and_then(|q| {
                        if q.items.is_empty() {
                            None
                        } else {
                            let m = q.items.remove(0);
                            q.bytes = q.bytes.saturating_sub(m.bytes);
                            Some(m)
                        }
                    });
                    self.save_held_locked(&g);
                    popped
                };
                if let Some(head) = head {
                    let resp = (head.h)(&self, &head.c, &head.r);
                    sent += 1;
                    if !resp.ok {
                        if let Some(err) = resp.error {
                            self.tell_held(
                                id,
                                &head,
                                &format!(
                                    "a held {} to {} did not go: {}",
                                    head.verb,
                                    self.label_of(id),
                                    err.1
                                ),
                            );
                        }
                    }
                }
                clear_since = None;
                continue;
            }
            if self.tick_stop.wait(Some(HOLD_POLL)) {
                return;
            }
        }
    }

    pub(super) fn drop_held(&self, id: &str) {
        if self.is_closed() {
            return;
        }
        let q = {
            let mut g = self.prompt_hold.lock().unwrap_or_else(|e| e.into_inner());
            let q = g.held.remove(id);
            self.save_held_locked(&g);
            q
        };
        let Some(q) = q else {
            return;
        };
        if q.items.is_empty() {
            return;
        }
        let label = if q.label.is_empty() {
            id.to_string()
        } else {
            q.label
        };
        let text = format!(
            "{label} ended at its prompt, so {} did not go.",
            held_count(q.items.len())
        );
        self.note(&text, id);
        let mut told: HashSet<String> = HashSet::new();
        let mut clients: HashSet<usize> = HashSet::new();
        for m in &q.items {
            if !m.from.is_empty() && m.from != id && told.insert(m.from.clone()) {
                self.note_to(&text, id, &m.from);
            }
            if !m.c.dead() && clients.insert(Arc::as_ptr(&m.c) as usize) {
                let mut ev = vec![
                    ("event", json!("note")),
                    ("text", json!(text)),
                    ("pane", json!(id)),
                ];
                if !m.from.is_empty() {
                    ev.push(("to", json!(m.from)));
                }
                ev.push(("ts", gojson::float(Server::now_seconds())));
                m.c.emit(gojson::obj(ev));
            }
        }
    }

    fn tell_held(&self, id: &str, m: &HeldMsg, text: &str) {
        if !m.from.is_empty() && m.from != id {
            self.note_to(text, id, &m.from);
        } else {
            self.note(text, id);
        }
        if !m.c.dead() {
            let mut ev = vec![
                ("event", json!("note")),
                ("text", json!(text)),
                ("pane", json!(id)),
            ];
            if !m.from.is_empty() {
                ev.push(("to", json!(m.from)));
            }
            ev.push(("ts", gojson::float(Server::now_seconds())));
            m.c.emit(gojson::obj(ev));
        }
    }

    /// Reads and clears any held.json left by the previous server on restore.
    pub(super) fn load_held(&self) {
        if self.cfg.data_dir.as_os_str().is_empty() {
            return;
        }
        let path = self.cfg.data_dir.join(HELD_FILE);
        let Ok(raw) = std::fs::read(&path) else {
            return;
        };
        let _ = std::fs::remove_file(&path);
        let Ok(all) = serde_json::from_slice::<BTreeMap<String, LoadedHeld>>(&raw) else {
            self.note(
                "coppice: the last server's file of held messages could not be read, so they were not sent.",
                "",
            );
            return;
        };
        for (id, sh) in all {
            let rest: Vec<SavedHeldMsg> = sh
                .items
                .into_iter()
                .filter(|m| m.verb != "agent.prompt")
                .collect();
            if rest.is_empty() {
                continue;
            }
            let label = if sh.label.is_empty() {
                id.clone()
            } else {
                sh.label
            };
            self.note(
                &format!(
                    "The server stopped while {label} was at its prompt, so {}{} did not go. Send again if it still matters.",
                    held_count(rest.len()),
                    from_words(&rest),
                ),
                &id,
            );
        }
    }
}
