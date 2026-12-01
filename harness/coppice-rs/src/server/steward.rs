//! floor.talk and floor.steward: the owner's words on their way to the
//! floor's steward. With no steward running, a talk starts one first: the
//! default harness, in the steward's own directory, labelled steward. A
//! new steward gets its page, then the words, in order, one thread at a
//! time.

use std::collections::VecDeque;
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

use serde_json::json;

use super::ready::PASTE_GAP;
use super::{Client, Server};
use crate::config;
use crate::gojson;
use crate::proto::{self, Request, Response};
use crate::state::{self, Event};

/// The label of the floor's steward.
pub const DEFAULT_STEWARD_LABEL: &str = "steward";
/// How long the talk queue waits on the steward before it posts a note.
pub const DEFAULT_STEWARD_WAIT: Duration = Duration::from_secs(30);
/// How often the talk queue looks at the steward's state.
const TALK_POLL: Duration = Duration::from_millis(100);
/// How long a warden idle must stand before the talk queue takes it over a
/// process working fact (CP-R-57).
const WARDEN_IDLE_SETTLE: f64 = 3.0;

impl Server {
    /// Whether the pane's last hook fact is an idle that is WARDEN_IDLE_SETTLE
    /// old on the server clock and the merged state is only the process
    /// source saying working (CP-R-57). The hooks are the harness's own word
    /// that it waits at its prompt; a screen that redraws does not outrank
    /// them.
    pub(super) fn warden_idle_stands(&self, lp: &super::panes::LivePane, ev: &Event) -> bool {
        let since = lp
            .warden_idle_since
            .load(std::sync::atomic::Ordering::SeqCst);
        since != 0
            && ev.state == state::STATE_WORKING
            && ev.source == state::SRC_PROCESS
            && self.clock_seconds() - since as f64 / 1e9 >= WARDEN_IDLE_SETTLE
    }
}

/// The note for worker reports that were cleared because the steward ended
/// before it took them.
pub(super) fn lost_reports_note(label: &str, n: usize) -> String {
    let (plural, were) = if n > 1 { ("s", "were") } else { ("", "was") };
    format!("{label} ended, so {n} worker report{plural} {were} not typed to it. The workers' logs are still there: status and zoom show them.")
}

/// How many sentences may wait for the steward.
const MAX_TALK_QUEUE: usize = 32;
/// The data dir file that names the pane the server started as steward.
const STEWARD_FILE: &str = "steward.json";

/// The page that makes a pane the steward of the floor.
pub const STEWARD_PAGE: &str = include_str!("../../../coppice/skills/steward/SKILL.md");

/// The line before the page when it is pasted into the floor's steward.
const FLOOR_HEADER: &str =
    "You are the steward of this floor. The operator talks to you from the floor, \
and each sentence they say comes to you as a prompt. Your working directory is your own \
scratch space under the state directory, outside the floor's own files and outside every \
project. Here is your page.";

/// What a steward gets when the page cannot go in as one paste.
const FLOOR_LINE: &str =
    "Run: coppice skill steward. Follow it. You are the steward of this floor. Say ready.";

/// Why the talk thread stopped.
#[derive(Debug, PartialEq)]
enum TalkErr {
    /// The steward's process ended or its record went away.
    Gone,
    /// The server closes.
    Stopped,
}

/// The owner's words on their way to the steward, under one lock.
#[derive(Default)]
pub struct TalkQueue {
    /// The steward the words go to, or "".
    pane: String,
    /// True once pane has its page.
    paged: bool,
    pub(super) lines: VecDeque<String>,
    /// Workers' lines for the pane steward. They wait behind the owner's
    /// words and have a small queue of their own.
    pub(super) reports: VecDeque<String>,
    /// True after the note for a run of dropped reports, until the reports
    /// are all typed or cleared.
    pub(super) drop_noted: bool,
    running: bool,
    /// The pane the server started as steward, and whether the data dir
    /// was read for it.
    steward: String,
    loaded: bool,
}

/// text as one line of printable words.
pub(super) fn talk_text(text: &str) -> String {
    let mapped: String = text
        .chars()
        .filter_map(|r| match r {
            '\t' | '\n' | '\r' | '\u{b}' | '\u{c}' => Some(' '),
            r if (r as u32) < 0x20 || r as u32 == 0x7f => None,
            r => Some(r),
        })
        .collect();
    mapped.split_whitespace().collect::<Vec<_>>().join(" ")
}

/// The text pasted into a new steward: the header line, then the page.
pub(super) fn steward_page() -> String {
    format!("{FLOOR_HEADER}\n\n{STEWARD_PAGE}")
}

pub fn register(s: &Arc<Server>) {
    let _ = s.handle("floor.talk", Arc::new(|s, c, r| s.handle_floor_talk(c, r)));
    let _ = s.handle(
        "floor.steward",
        Arc::new(|s, c, r| s.handle_floor_steward(c, r)),
    );
}

impl Server {
    pub fn talk_lock(&self) -> std::sync::MutexGuard<'_, TalkQueue> {
        self.talk.lock().unwrap_or_else(|e| e.into_inner())
    }

    /// The pane the server started as steward, read once from the data
    /// dir, or "". The caller holds the talk lock.
    pub fn tracked_steward(&self, t: &mut TalkQueue) -> String {
        if !t.loaded {
            t.loaded = true;
            let v = std::fs::read(self.cfg.data_dir.join(STEWARD_FILE))
                .ok()
                .and_then(|b| serde_json::from_slice::<serde_json::Value>(&b).ok());
            if let Some(serde_json::Value::Object(m)) = v {
                if let Some(serde_json::Value::String(p)) = m.get("pane") {
                    t.steward = p.clone();
                }
            }
        }
        t.steward.clone()
    }

    /// Records id as the floor's steward, in memory and in the data dir.
    pub(super) fn set_steward_pane(&self, t: &mut TalkQueue, id: &str) {
        t.steward = id.to_string();
        t.loaded = true;
        let body = gojson::marshal(&gojson::map(vec![("pane", json!(id))]));
        let path = self.cfg.data_dir.join(STEWARD_FILE);
        let tmp = self.cfg.data_dir.join(format!("{STEWARD_FILE}.tmp"));
        let mut ok = true;
        let ran = self.write_data(|| {
            use std::os::unix::fs::OpenOptionsExt;
            ok = std::fs::OpenOptions::new()
                .write(true)
                .create(true)
                .truncate(true)
                .mode(0o600)
                .open(&tmp)
                .and_then(|mut f| std::io::Write::write_all(&mut f, body.as_bytes()))
                .and_then(|_| std::fs::rename(&tmp, &path))
                .is_ok();
        });
        if ran && !ok {
            self.note(
                &format!(
                    "cannot write {}. The steward is known until the server stops.",
                    path.display()
                ),
                id,
            );
        }
    }

    /// Makes new_id the floor's steward when it resumes the tracked
    /// steward's ended record old, so the next talk goes to it and no
    /// second steward starts. A fresh start gets its page now. The caller
    /// holds the talk lock.
    pub(super) fn follow_steward_locked(
        self: &Arc<Server>,
        t: &mut TalkQueue,
        old: &str,
        new_id: &str,
        resumed: bool,
    ) {
        if old.is_empty() || !t.loaded || t.steward != old {
            return;
        }
        self.set_steward_pane(t, new_id);
        t.pane = new_id.to_string();
        t.paged = resumed;
        self.open_standing_note(new_id);
        if !resumed {
            self.run_talk_locked(t);
        }
    }

    /// Whether pane id is a live pane, and whether it is an ended one.
    pub fn steward_state(&self, id: &str) -> (bool, bool) {
        if id.is_empty() {
            return (false, false);
        }
        match self.tree.pane(id) {
            Some(p) => (!p.closed, p.closed),
            None => (false, false),
        }
    }

    fn handle_floor_talk(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let raw = r.s("text");
        let text = talk_text(&raw);
        if text.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "floor.talk needs text: the words for the steward.",
            );
        }
        if self.is_closed() {
            return proto::err_resp(
                &r.id,
                proto::ERR_SERVER_CLOSED,
                "this server has closed. It cannot take words for the steward.",
            );
        }
        if let Some(bad) = act_error(r) {
            return bad;
        }
        let mut t = self.talk_lock();
        if t.lines.len() >= MAX_TALK_QUEUE {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "the steward has {} sentences waiting already. Look at its window, then talk again.",
                    t.lines.len()
                ),
            );
        }
        let mut id = self.tracked_steward(&mut t);
        let (live, ended) = self.steward_state(&id);
        let (mut started, mut note) = (false, String::new());
        if !live {
            id = match self.start_steward(&mut t, &r.id, "") {
                Ok(id) => id,
                Err(resp) => return resp,
            };
            started = true;
            if ended {
                note = "The steward had ended. A new one starts, and your words go to it.".into();
            }
        } else {
            if id != t.pane {
                t.pane = id.clone();
                t.paged = true;
            }
            self.open_standing_note(&id);
            if self
                .effective_current(&id)
                .is_some_and(|ev| ev.state == state::STATE_BLOCKED)
            {
                note = "The steward waits on a question. Answer it in its window, and your words go after.".into();
            }
        }
        // The owner's words go to the chat file before they are typed, so
        // they show while the steward starts and outlive a steward that ends.
        self.write_chat("user", &id, &text);
        t.lines.push_back(text);
        let queued = t.lines.len();
        self.run_talk_locked(&mut t);
        if !note.is_empty() {
            self.note(&note, &id);
        }
        let mut out = vec![
            ("pane", json!(id)),
            ("label", json!(self.label_of(&id))),
            ("started", json!(started)),
            ("queued", json!(queued)),
        ];
        if !note.is_empty() {
            out.push(("note", json!(note)));
        }
        proto::ok_resp(&r.id, gojson::map(out))
    }

    fn handle_floor_steward(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        if self.is_closed() {
            return proto::err_resp(
                &r.id,
                proto::ERR_SERVER_CLOSED,
                "this server has closed. It cannot start a steward.",
            );
        }
        let harness = r.s("harness");
        let mut t = self.talk_lock();
        let id = self.tracked_steward(&mut t);
        if !id.is_empty() && self.steward_state(&id).0 {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "the steward {} ({id}) runs already. Close it first, or talk to it.",
                    self.label_of(&id)
                ),
            );
        }
        let id = match self.start_steward(&mut t, &r.id, &harness) {
            Ok(id) => id,
            Err(resp) => return resp,
        };
        self.run_talk_locked(&mut t);
        proto::ok_resp(
            &r.id,
            gojson::map(vec![
                ("pane", json!(id)),
                ("label", json!(self.label_of(&id))),
                ("started", json!(true)),
            ]),
        )
    }

    /// Starts the talk thread unless it runs. The caller holds the lock.
    fn run_talk_locked(self: &Arc<Server>, t: &mut TalkQueue) {
        if !t.running {
            t.running = true;
            let s = self.clone();
            thread::spawn(move || s.run_talk());
        }
    }

    /// Resolves the steward harness: explicit override -> [steward] harness ->
    /// server StewardConfig.harness -> top-level default -> first configured harness.
    fn steward_harness_name(&self, override_h: &str) -> Option<String> {
        let o = override_h.trim();
        if !o.is_empty() {
            return Some(o.to_string());
        }
        if let Ok(Some(c)) = config::load() {
            let sh = c.steward.harness.trim();
            if !sh.is_empty() {
                return Some(sh.to_string());
            }
            let cfg_h = self.cfg.steward.harness.trim();
            if !cfg_h.is_empty() {
                return Some(cfg_h.to_string());
            }
            if let Some(h) = c.steward_harness("") {
                return Some(h);
            }
        }
        let cfg_h = self.cfg.steward.harness.trim();
        if !cfg_h.is_empty() {
            return Some(cfg_h.to_string());
        }
        None
    }

    /// Starts the floor's steward with harness, or the configured steward or
    /// default harness, records it, and points the queue at it.
    fn start_steward(
        self: &Arc<Server>,
        t: &mut TalkQueue,
        req_id: &str,
        harness: &str,
    ) -> Result<String, Response> {
        let Some(harness) = self.steward_harness_name(harness) else {
            return Err(proto::err_resp(
                req_id,
                proto::ERR_BAD_REQUEST,
                &format!(
                    "no default harness in {}, so no steward can start. Run coppice open HARNESS once to set one.",
                    config::path().display()
                ),
            ));
        };
        let dir = self.steward_dir();
        let mut made = Ok(());
        if !self.write_data(|| {
            use std::os::unix::fs::DirBuilderExt;
            made = std::fs::DirBuilder::new()
                .recursive(true)
                .mode(0o700)
                .create(&dir);
        }) {
            return Err(proto::err_resp(
                req_id,
                proto::ERR_SERVER_CLOSED,
                "this server has closed. It cannot start a steward.",
            ));
        }
        if let Err(e) = made {
            return Err(proto::err_resp(
                req_id,
                proto::ERR_INTERNAL,
                &format!(
                    "cannot make the steward's directory {dir}: {}",
                    crate::sys::go_path_err("mkdir", std::path::Path::new(&dir), &e)
                ),
            ));
        }
        let (mount_args, mount_env, mounted, mount_note) = self.steward_mount(&harness);
        self.tools_mounted
            .store(mounted, std::sync::atomic::Ordering::SeqCst);
        let mut create = vec![
            ("id", json!(req_id)),
            ("cmd", json!("pane.create")),
            ("kind", json!("pty")),
            ("harness", json!(harness)),
            ("cwd", json!(dir)),
            ("label", json!(DEFAULT_STEWARD_LABEL)),
        ];
        if !mount_args.is_empty() {
            create.push(("args", json!(mount_args)));
        }
        if !mount_env.is_empty() {
            create.push(("env", json!(mount_env)));
        }
        let line = gojson::marshal(&gojson::map(create));
        let (req, _, _) = proto::decode_line(&line);
        let mut resp = self.pane_create(None, &req);
        if !resp.ok {
            resp.id = req_id.to_string();
            return Err(resp);
        }
        let id = resp
            .result
            .as_ref()
            .and_then(|v| v.get("pane"))
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        if !self.tracked_steward(t).is_empty() {
            self.write_chat("note", &id, super::messages::NEW_STEWARD_NOTE);
        }
        self.set_steward_pane(t, &id);
        t.pane = id.clone();
        t.paged = false;
        if !mount_note.is_empty() {
            self.note(&mount_note, &id);
        }
        Ok(id)
    }

    /// Types the queued words into the steward, one at a time, until the
    /// queue is empty. A new steward first gets its page.
    fn run_talk(self: Arc<Server>) {
        loop {
            let (id, paged) = {
                let mut t = self.talk_lock();
                if t.lines.is_empty() && t.reports.is_empty() && (t.paged || t.pane.is_empty()) {
                    t.running = false;
                    return;
                }
                (t.pane.clone(), t.paged)
            };
            let err;
            if !paged {
                match self.page_steward(&id) {
                    Ok(()) => {
                        let mut t = self.talk_lock();
                        if t.pane == id {
                            t.paged = true;
                        }
                        continue;
                    }
                    Err(e) => err = e,
                }
            } else {
                let q = format!(
                    "{} waits on a question. Answer it in its window, and your words go after.",
                    self.label_of(&id)
                );
                match self.settle(&id, |ev| ev.state != state::STATE_BLOCKED, false, &q) {
                    Ok(()) => {
                        let line = {
                            let mut t = self.talk_lock();
                            if t.pane != id || (t.lines.is_empty() && t.reports.is_empty()) {
                                continue;
                            }
                            match t.lines.pop_front() {
                                Some(l) => l,
                                None => {
                                    let r = t.reports.pop_front().unwrap_or_default();
                                    if t.reports.is_empty() {
                                        t.drop_noted = false;
                                    }
                                    r
                                }
                            }
                        };
                        if self.type_into(&id, &line).is_ok() {
                            self.mark_input(&id, true);
                            continue;
                        }
                        err = TalkErr::Gone;
                    }
                    Err(e) => err = e,
                }
            }
            let lost = {
                let mut t = self.talk_lock();
                if err == TalkErr::Stopped {
                    t.running = false;
                    return;
                }
                if t.pane != id {
                    continue;
                }
                let lost = (t.lines.len(), t.reports.len());
                t.pane.clear();
                t.paged = false;
                t.lines.clear();
                t.reports.clear();
                t.drop_noted = false;
                t.running = false;
                lost
            };
            let (lost, lost_reports) = lost;
            let label = self.label_of(&id);
            if lost_reports > 0 {
                // The reports are cleared with the steward; its workers'
                // logs are not, so say so.
                self.note(&lost_reports_note(&label, lost_reports), &id);
            }
            if !paged {
                self.note(&format!("{label} ended before it was ready, so your words were not sent. Its last screen is in Recent. Talk again to start a new one."), &id);
            } else if lost > 0 {
                self.note(
                    &format!("{label} ended, so your last words were not sent. Talk again to start a new one."),
                    &id,
                );
            }
            return;
        }
    }

    /// Gives a new steward its page once it drew its screen and went
    /// idle, then waits for the turn the page starts to end.
    fn page_steward(&self, id: &str) -> Result<(), TalkErr> {
        let not_ready = format!(
            "{} is not ready yet. If it asks something, answer it in its window. Your words wait.",
            self.label_of(id)
        );
        let idle = |ev: &Event| ev.state == state::STATE_IDLE;
        self.settle(id, idle, true, &not_ready)?;
        // The page starts a turn. A turn can start and end between two
        // polls (a hook says working, then idle, a millisecond apart), so a
        // waiter that sees every state from before the page went catches
        // its start. The start can still come from no source at all, so the
        // wait for it is bounded (CP-R-51).
        let (started, w) = self.watch_state(id, state::STATE_WORKING);
        let res = (|| {
            if self.send_page(id).is_err() {
                return Err(TalkErr::Gone);
            }
            let end = Instant::now() + DEFAULT_STEWARD_WAIT;
            while Instant::now() < end {
                if self
                    .effective_current(id)
                    .is_some_and(|ev| ev.state != state::STATE_IDLE)
                    || started.try_recv().is_ok()
                {
                    break;
                }
                self.talk_sleep(id)?;
            }
            Ok(())
        })();
        self.unwatch(&w);
        res?;
        self.settle(id, idle, false, &not_ready)
    }

    /// Types the page into pane id: one paste when its program has
    /// bracketed paste on, else the line that has it print the page.
    fn send_page(&self, id: &str) -> Result<(), String> {
        let Some(lp) = self.live(id) else {
            return Err("the steward ended".into());
        };
        self.mark_input(id, true);
        if let Some(a) = &lp.adapter {
            return a.prompt(&self.steward_page_text());
        }
        if !lp.grid.paste_mode() {
            return lp.write(format!("{FLOOR_LINE}\r").as_bytes());
        }
        lp.write(format!("\x1b[200~{}\x1b[201~", self.steward_page_text()).as_bytes())?;
        thread::sleep(PASTE_GAP);
        lp.write(b"\r")
    }

    /// settle with an idle test and no note, for tests.
    #[cfg(test)]
    pub(super) fn settle_for_test(&self, id: &str, fresh: bool) -> bool {
        self.settle(id, |e| e.state == state::STATE_IDLE, fresh, "").is_ok()
    }

    /// Waits until pane id's state passes ok. With fresh, the state must
    /// also be newer than the first thing the pane drew. It posts note once
    /// when the wait passes the steward wait.
    fn settle(
        &self,
        id: &str,
        ok: impl Fn(&Event) -> bool,
        fresh: bool,
        note: &str,
    ) -> Result<(), TalkErr> {
        let start = Instant::now();
        let mut noted = false;
        loop {
            let lp = self.live(id);
            match (&lp, self.tree.pane(id)) {
                (Some(_), Some(rec)) if !rec.closed => {}
                _ => return Err(TalkErr::Gone),
            }
            let ev = self.effective_current(id);
            let mut newer = !fresh;
            let mut warden_newer = !fresh;
            if fresh {
                if let (Some(lp), Some(ev)) = (&lp, &ev) {
                    if let Some(first) = lp.grid.first_write() {
                        newer = ev.ts * 1e9 >= first as f64;
                        // A fact older than the first draw says nothing,
                        // but a pane that drew and then kept quiet for
                        // PROCESS_QUIET is ready all the same. A hook idle
                        // older than the first draw keeps the process idle
                        // fact from being sent (CP-R-56 holds the burst),
                        // so the queue reads the quiet itself.
                        if let (false, Some(last)) = (newer, lp.grid.last_write()) {
                            if self.clock_seconds() - last as f64 / 1e9 >= super::panes::PROCESS_QUIET {
                                newer = true;
                            }
                        }
                        // The hook idle must also postdate the first draw.
                        warden_newer = lp
                            .warden_idle_since
                            .load(std::sync::atomic::Ordering::SeqCst)
                            >= first as i64;
                    }
                }
            }
            if let Some(ev) = &ev {
                if newer && ok(ev) {
                    return Ok(());
                }
                if let Some(lp) = &lp {
                    if warden_newer && self.warden_idle_stands(lp, ev) {
                        let mut idle = ev.clone();
                        idle.state = state::STATE_IDLE.into();
                        if ok(&idle) {
                            return Ok(());
                        }
                    }
                }
            }
            if !noted && start.elapsed() > DEFAULT_STEWARD_WAIT {
                noted = true;
                self.note(note, id);
            }
            self.talk_sleep(id)?;
        }
    }

    /// Queues a worker's report for the pane steward id, behind the owner's
    /// words, and starts the talk thread. True when the oldest report was
    /// dropped to make room. The caller holds the talk lock.
    pub(super) fn queue_report_locked(
        self: &Arc<Server>,
        t: &mut TalkQueue,
        id: &str,
        text: &str,
    ) -> bool {
        if id != t.pane {
            t.pane = id.to_string();
            t.paged = true;
        }
        let mut dropped = false;
        if t.reports.len() >= super::steward_standing::MAX_REPORTS {
            t.reports.pop_front();
            // One note for a run of drops; the run ends when the queue
            // empties.
            dropped = !t.drop_noted;
            t.drop_noted = true;
        }
        t.reports.push_back(text.to_string());
        self.run_talk_locked(t);
        dropped
    }

    /// Waits one poll. It fails when the server closes or the steward
    /// ended.
    fn talk_sleep(&self, id: &str) -> Result<(), TalkErr> {
        if self.talk_stop.wait(Some(TALK_POLL)) {
            return Err(TalkErr::Stopped);
        }
        match self.tree.pane(id) {
            Some(rec) if !rec.closed => Ok(()),
            _ => Err(TalkErr::Gone),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn talk_is_one_line_of_printable_words() {
        assert_eq!(
            talk_text("  hello\tsteward\u{7}\n now "),
            "hello steward now"
        );
        assert_eq!(talk_text("\u{1b}[31m"), "[31m");
        assert_eq!(talk_text(" \n\t "), "");
    }

    /// Waits until file holds want, or fails after limit.
    fn wait_file(file: &std::path::Path, want: &str, limit: Duration) {
        let end = Instant::now() + limit;
        loop {
            let got = std::fs::read_to_string(file).unwrap_or_default();
            if got.contains(want) {
                return;
            }
            let tail: String = got
                .chars()
                .rev()
                .take(200)
                .collect::<Vec<_>>()
                .into_iter()
                .rev()
                .collect();
            assert!(
                Instant::now() < end,
                "{want:?} not in {file:?} within {limit:?}; it ends {tail:?}"
            );
            thread::sleep(Duration::from_millis(20));
        }
    }

    /// A page's turn that starts and ends between two polls of the talk
    /// queue still counts as the turn: the words go after it at once, not
    /// after the steward wait (30 s). A hook that says working and then
    /// idle within a millisecond did this in chat/read.jsonl. CP-R-51; the
    /// Go twin is TestAPageTurnShorterThanAPollStillLetsTheWordsGo.
    #[test]
    fn a_page_turn_shorter_than_a_poll_still_lets_the_words_go() {
        let dir = crate::testhome::guard(std::env::temp_dir().join(format!("coppice-rs-talk-{}", std::process::id())));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let s = Server::new(super::super::Config {
            socket_path: dir.join("s.sock"),
            data_dir: dir.clone(),
            start_dir: dir.clone(),
            voice: Default::default(),
            steward: Default::default(),
        });
        let input = dir.join("in");
        let script = format!(
            "stty -echo; printf '\\033[?2004h'; echo ready; \
             while IFS= read -r l; do printf '%s\\n' \"$l\" >> '{}'; done",
            input.display()
        );
        let line = gojson::marshal(&gojson::map(vec![
            ("id", json!("c")),
            ("cmd", json!("pane.create")),
            ("kind", json!("pty")),
            ("cwd", json!(dir.to_string_lossy())),
            ("cmd_argv", json!(["sh", "-c", script])),
        ]));
        let (req, _, _) = proto::decode_line(&line);
        let resp = s.pane_create(None, &req);
        assert!(resp.ok, "pane.create failed");
        let id = resp
            .result
            .as_ref()
            .and_then(|v| v["pane"].as_str())
            .unwrap()
            .to_string();
        {
            let mut t = s.talk_lock();
            t.pane = id.clone();
            t.paged = false;
            t.lines.push_back("WORD-QUICK".into());
            s.run_talk_locked(&mut t);
        }
        // The page goes once the process source reads the pane quiet (5 s
        // after "ready"); the end of its paste comes with its Enter.
        wait_file(&input, "\x1b[201~", Duration::from_secs(20));
        for st in [state::STATE_WORKING, state::STATE_IDLE] {
            s.apply_state(
                &id,
                Event {
                    v: 1,
                    ts: Server::now_seconds(),
                    session_id: id.clone(),
                    pane: Some(id.clone()),
                    state: st.into(),
                    source: state::SRC_WARDEN.into(),
                    ..Default::default()
                },
            );
        }
        wait_file(&input, "WORD-QUICK", Duration::from_secs(10));
        s.close();
        let _ = std::fs::remove_dir_all(&dir);
    }

    /// Closes the server (and so every pane child) on every exit path, a
    /// panic included.
    struct CloseOnDrop(Arc<Server>, std::path::PathBuf);

    impl Drop for CloseOnDrop {
        fn drop(&mut self) {
            self.0.close();
            let _ = std::fs::remove_dir_all(&self.1);
        }
    }

    fn warden(s: &Server, id: &str, st: &str) {
        s.apply_state(
            id,
            Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.into(),
                pane: Some(id.into()),
                state: st.into(),
                source: state::SRC_WARDEN.into(),
                ..Default::default()
            },
        );
    }

    /// A steward with a warden idle, quiet for 6 s, that redraws a few bytes
    /// still gets its words (CP-R-56). The redraw used to read as working
    /// from the process source, and the queue waited for an idle that only
    /// a hook or 5 more quiet seconds would bring. The Go twin is
    /// TestAShortRedrawOfAnIdleStewardDoesNotHoldTheWords.
    #[test]
    fn a_short_redraw_of_an_idle_steward_does_not_hold_the_words() {
        let dir = crate::testhome::guard(std::env::temp_dir().join(format!("coppice-rs-redraw-talk-{}", std::process::id())));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let s = Server::new(super::super::Config {
            socket_path: dir.join("s.sock"),
            data_dir: dir.clone(),
            start_dir: dir.clone(),
            voice: Default::default(),
            steward: Default::default(),
        });
        let _guard = CloseOnDrop(s.clone(), dir.clone());
        let input = dir.join("in");
        let script = format!(
            "stty -echo; printf '\\033[?2004h'; echo ready; \
             while IFS= read -r l; do printf '%s\\n' \"$l\" >> '{}'; done",
            input.display()
        );
        // The process source reads the pane as quiet from the start.
        s.clock_skew
            .store(10_000_000_000, std::sync::atomic::Ordering::SeqCst);
        let line = gojson::marshal(&gojson::map(vec![
            ("id", json!("c")),
            ("cmd", json!("pane.create")),
            ("kind", json!("pty")),
            ("cwd", json!(dir.to_string_lossy())),
            ("cmd_argv", json!(["sh", "-c", script])),
        ]));
        let (req, _, _) = proto::decode_line(&line);
        let resp = s.pane_create(None, &req);
        assert!(resp.ok, "pane.create failed");
        let id = resp
            .result
            .as_ref()
            .and_then(|v| v["pane"].as_str())
            .unwrap()
            .to_string();
        let lp = s.live(&id).unwrap();
        {
            let mut t = s.talk_lock();
            t.pane = id.clone();
            t.paged = false;
            t.lines.push_back("WORD-REDRAW".into());
            s.run_talk_locked(&mut t);
        }
        let end = Instant::now() + Duration::from_secs(10);
        while lp.grid.last_write().is_none() {
            assert!(Instant::now() < end, "pane never drew");
            thread::sleep(Duration::from_millis(20));
        }
        warden(&s, &id, state::STATE_IDLE);
        wait_file(&input, "\x1b[201~", Duration::from_secs(10));
        warden(&s, &id, state::STATE_WORKING);
        warden(&s, &id, state::STATE_IDLE);
        // The page's turn ended. The redraw lands before the queue's next
        // poll.
        // The grid marks a burst by its writes: the output was 6 s ago.
        lp.grid
            .stamp_write_for_test(crate::pane::now_nanos() - 6_000_000_000);
        lp.grid.write(b"12:01").unwrap();
        s.clock_skew.store(0, std::sync::atomic::Ordering::SeqCst);
        s.process_tick(&id, &lp);
        wait_file(&input, "WORD-REDRAW", Duration::from_secs(3));
    }

    /// A steward whose page landed, whose Stop hook then said idle, and
    /// whose screen redraws every 500 ms for 30 s, still gets its words
    /// within 12 s of that idle (CP-R-57). The Go twin is
    /// TestAStatusLineThatNeverRestsDoesNotHoldTheWords.
    #[test]
    fn a_status_line_that_never_rests_does_not_hold_the_words() {
        let dir =
            crate::testhome::guard(std::env::temp_dir().join(format!("coppice-rs-status-talk-{}", std::process::id())));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let s = Server::new(super::super::Config {
            socket_path: dir.join("s.sock"),
            data_dir: dir.clone(),
            start_dir: dir.clone(),
            voice: Default::default(),
            steward: Default::default(),
        });
        let _guard = CloseOnDrop(s.clone(), dir.clone());
        let input = dir.join("in");
        let script = format!(
            "stty -echo; printf '\\033[?2004h'; echo ready; \
             (sleep 12; i=0; while [ $i -lt 60 ]; do sleep 0.5; printf t; i=$((i+1)); done) & \
             while IFS= read -r l; do printf '%s\\n' \"$l\" >> '{}'; done",
            input.display()
        );
        let line = gojson::marshal(&gojson::map(vec![
            ("id", json!("c")),
            ("cmd", json!("pane.create")),
            ("kind", json!("pty")),
            ("cwd", json!(dir.to_string_lossy())),
            ("cmd_argv", json!(["sh", "-c", script])),
        ]));
        let (req, _, _) = proto::decode_line(&line);
        let resp = s.pane_create(None, &req);
        assert!(resp.ok, "pane.create failed");
        let id = resp
            .result
            .as_ref()
            .and_then(|v| v["pane"].as_str())
            .unwrap()
            .to_string();
        {
            let mut t = s.talk_lock();
            t.pane = id.clone();
            t.paged = false;
            t.lines.push_back("WORD-STATUS".into());
            s.run_talk_locked(&mut t);
        }
        // The page goes in once the screen is quiet (about 5 s). Its turn
        // ends: the Stop hook says idle the way the real hook does, as
        // source headless (hook.py). From 12 s the screen redraws every
        // 500 ms for 30 s; the process source flips to working, the hook
        // idle stands, and the words must not wait for the redraw to end.
        wait_file(&input, "\x1b[201~", Duration::from_secs(15));
        s.apply_state(
            &id,
            Event {
                v: 1,
                ts: Server::now_seconds(),
                session_id: id.clone(),
                pane: Some(id.clone()),
                state: state::STATE_IDLE.into(),
                source: state::SRC_HEADLESS.into(),
                detail: "session stop".into(),
                ..Default::default()
            },
        );
        wait_file(&input, "WORD-STATUS", Duration::from_secs(20));
    }

    /// The steward's own page is input that submits a line: it clears a
    /// stale stamp (CP-R-57). The Go twin is TestTheStewardsPageClearsAStaleStamp.
    #[test]
    fn the_stewards_page_clears_a_stale_stamp() {
        let dir = crate::testhome::guard(std::env::temp_dir().join(format!("coppice-rs-page-stamp-{}", std::process::id())));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let s = Server::new(super::super::Config {
            socket_path: dir.join("s.sock"),
            data_dir: dir.clone(),
            start_dir: dir.clone(),
            voice: Default::default(),
            steward: Default::default(),
        });
        let _guard = CloseOnDrop(s.clone(), dir.clone());
        let line = gojson::marshal(&gojson::map(vec![
            ("id", json!("c")),
            ("cmd", json!("pane.create")),
            ("kind", json!("pty")),
            ("cwd", json!(dir.to_string_lossy())),
            ("cmd_argv", json!(["sh", "-c", "cat >/dev/null"])),
        ]));
        let (req, _, _) = proto::decode_line(&line);
        let resp = s.pane_create(None, &req);
        let id = resp.result.as_ref().and_then(|v| v["pane"].as_str()).unwrap().to_string();
        let ev = |st: &str, src: &str| Event {
            v: 1,
            ts: Server::now_seconds(),
            session_id: id.clone(),
            pane: Some(id.clone()),
            state: st.into(),
            source: src.into(),
            ..Default::default()
        };
        s.apply_state(&id, ev(state::STATE_IDLE, state::SRC_HEADLESS));
        s.clock_skew
            .store(10_000_000_000, std::sync::atomic::Ordering::SeqCst);
        let lp = s.live(&id).unwrap();
        let working = ev(state::STATE_WORKING, state::SRC_PROCESS);
        assert!(s.warden_idle_stands(&lp, &working), "a 10 s stamp must stand first");
        s.send_page(&id).unwrap();
        assert!(!s.warden_idle_stands(&lp, &working), "a stale stamp stands after the page");
    }
}

/// Whether a client act id is empty (none) or 1 to 64 of letters, digits
/// and . : - _ .
/// The refusal for a bad `act` of floor.talk, or None. An act that is
/// present and is neither a string nor null is an error to the sender, not
/// "no act" (FM-R-65).
pub fn act_error(r: &Request) -> Option<Response> {
    if (r.params.contains_key("act") && r.str("act").is_none()) || !valid_act(&r.s("act")) {
        return Some(proto::err_resp(
            &r.id,
            proto::ERR_BAD_REQUEST,
            "act must be 1 to 64 letters, digits, dots, colons, dashes or underscores: an id the sender makes for this sentence.",
        ));
    }
    None
}

pub fn valid_act(act: &str) -> bool {
    act.len() <= 64
        && act
            .bytes()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'.' | b':' | b'-' | b'_'))
}
