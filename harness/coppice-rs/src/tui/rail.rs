//! Input handling in Conversation Focus and the ctrl-k Palette / Switcher:
//! composer drafting, slash commands, inline approvals, raw terminal mode,
//! mouse clicks, and confirmations.

use std::io::Write;

use serde_json::{json, Value};

use crate::textwidth;
use crate::tiles::Layout;

use super::keys::{bind, hit_row, hit_tile, on_tiles, Action, Click, Key};
use super::model::{
    loop_done, mode_done, model_done, move_line, num, restart_line, route_done, s, started_line,
    ItemKind, Row, SWAP_HINT,
};
use super::palette::{list_local_room_names, open_palette, PaletteItem, PaletteMode, PaletteView};
use super::prompt::parse_slash_command;
use super::render::{rail_name, sidebar_visible, viewport_count};
use super::run::{call, decode_rune, params, Floor, FloorErr};

impl Floor<'_> {
    /// Applies one decoded keystroke in Conversation Focus or Palette mode.
    /// Ok(true) when the operator detached (ctrl-q or second ctrl-c).
    pub fn handle(&mut self, k: Key) -> Result<bool, FloorErr> {
        // Confirm prompt takes priority over everything except ctrl-q.
        if !self.m.confirm.is_empty() || self.m.clear_all {
            if let Key::Mouse(c) = k {
                if c.release || (c.button & 32) != 0 {
                    return Ok(false);
                }
            }
            if k == Key::Byte(0x11) {
                self.announce_detach();
                return Ok(true);
            }
            self.answer_confirm(k)?;
            return Ok(false);
        }

        // State 2: Palette / Switcher overlay (ctrl-k). Esc ALWAYS closes.
        if self.m.palette.is_some() {
            if k == Key::Byte(0x11) {
                self.announce_detach();
                return Ok(true);
            }
            self.palette_key(k)?;
            return Ok(false);
        }

        // Global control bindings in State 1 (Conversation Focus).
        let act = bind(&k);
        if act != Action::Interrupt {
            self.m.detach_armed = false;
        }

        match act {
            Action::Detach => {
                self.announce_detach();
                return Ok(true);
            }
            Action::Interrupt => return self.handle_ctrl_c(),
            Action::Palette => {
                self.m.message.clear();
                self.m.palette = Some(open_palette(&mut self.m));
                return Ok(false);
            }
            Action::Sidebar => {
                let cols = self.cols();
                self.m.sidebar_open = !sidebar_visible(&self.m, cols);
                self.m.sidebar_set = true;
                return Ok(false);
            }
            Action::Redraw => {
                self.fw.clear = true;
                return Ok(false);
            }
            Action::Approvals => {
                self.m.message.clear();
                self.m.next_need();
                if let Some(r) = self.m.selected() {
                    if r.parent.is_empty() {
                        self.m.select_conversation(&r.id);
                    }
                }
                return Ok(false);
            }
            Action::RawTerminal => {
                self.enter_raw_terminal()?;
                return Ok(false);
            }
            Action::QuickSwitch => {
                if let Key::AltNum(c) = k {
                    self.quick_switch((c - b'0') as usize)?;
                }
                return Ok(false);
            }
            Action::ApproveOnce => {
                if self.m.inline_approval.is_some() {
                    self.answer_inline_approval(true)?;
                }
                return Ok(false);
            }
            Action::New => {
                if self.m.inline_approval.is_some() {
                    self.answer_inline_approval(false)?;
                } else {
                    self.new_near()?;
                }
                return Ok(false);
            }
            Action::Up => {
                self.up();
                return Ok(false);
            }
            Action::Deny | Action::None => {}
        }

        // Journal scrolling when journal view is open.
        if self.m.journal.is_some() {
            self.journal_key(&k);
            return Ok(false);
        }

        match k {
            Key::Up => {
                self.m.move_by(-1);
                if let Some(r) = self.m.selected() {
                    if r.parent.is_empty() {
                        self.m.select_conversation(&r.id);
                    }
                }
            }
            Key::Down => {
                self.m.move_by(1);
                if let Some(r) = self.m.selected() {
                    if r.parent.is_empty() {
                        self.m.select_conversation(&r.id);
                    }
                }
            }
            Key::Left => self.draft_move(-1),
            Key::Right => self.draft_move(1),
            Key::Mouse(c) => self.click(c)?,
            Key::Byte(b) => match b {
                0x15 => {
                    // ctrl-u clears draft
                    let id = self.m.active_conversation();
                    self.m.set_draft(&id, String::new(), 0);
                }
                0x17 => {
                    // ctrl-w asks to stop focused conversation
                    self.stop_key()?;
                }
                0x7f | 0x08 => self.draft_backspace(),
                b'\r' | b'\n' => {
                    if self.more_waiting() {
                        self.draft_insert(" ");
                        return Ok(false);
                    }
                    self.submit_composer()?;
                }
                0x20..0x7f => {
                    self.draft_insert(&(b as char).to_string());
                }
                0x80..=0xff => {
                    self.feed_draft_rune(b);
                }
                _ => {}
            },
            _ => {}
        }
        Ok(false)
    }

    /// Predictable smart ctrl-c:
    /// 1. If active conversation has a non-empty draft -> clear draft.
    /// 2. Else if active conversation is working -> interrupt active turn.
    /// 3. Else first press arms detach; second press detaches cleanly.
    fn handle_ctrl_c(&mut self) -> Result<bool, FloorErr> {
        let id = self.m.active_conversation();
        let (draft, _) = self.m.draft(&id);
        if !draft.is_empty() {
            self.m.set_draft(&id, String::new(), 0);
            self.m.detach_armed = false;
            self.m.message = "Draft cleared.".into();
            return Ok(false);
        }
        if !id.is_empty() {
            if let Some(r) = self.m.row(&id) {
                if r.state == "working" {
                    self.m.detach_armed = false;
                    if let Err(e) = call(
                        &self.o.socket,
                        "pane.send_text",
                        params(vec![
                            ("pane", json!(id)),
                            ("text", json!("\x03")),
                            ("enter", json!(false)),
                        ]),
                    ) {
                        self.fail(e)?;
                        return Ok(false);
                    }
                    self.m.message = "Interrupted active turn.".into();
                    return Ok(false);
                }
            }
        }
        if !self.m.detach_armed {
            self.m.detach_armed = true;
            self.m.message = "Press ctrl-c again to detach (or ctrl-q)".into();
            return Ok(false);
        }
        self.announce_detach();
        Ok(true)
    }

    /// Prints how many conversations remain running on coppice-server.
    pub fn announce_detach(&self) {
        let n = self.m.rows.iter().filter(|r| r.parent.is_empty()).count();
        if n == 0 || !self.o.tty {
            return;
        }
        let mut stderr = std::io::stderr();
        if n == 1 {
            let _ = writeln!(stderr, "1 conversation still running");
        } else {
            let _ = writeln!(stderr, "{n} conversations still running");
        }
    }

    /// Enters opt-in Raw Terminal mode (ctrl-t) for the active PTY conversation.
    pub fn enter_raw_terminal(&mut self) -> Result<(), FloorErr> {
        let id = self.m.active_conversation();
        if id.is_empty() {
            self.m.message = "No active conversation. Press ^N to start one.".into();
            return Ok(());
        }
        if self.m.is_headless(&id) {
            self.m.message = format!(
                "{} takes whole messages; type directly in the composer.",
                self.m.label_of(&id)
            );
            return Ok(());
        }
        self.m.select_conversation(&id);
        self.m.raw_pty = true;
        self.m.message.clear();
        self.set_typing(&id);
        Ok(())
    }

    /// Returns from opt-in Raw Terminal mode to Conversation Focus.
    pub fn exit_raw_terminal(&mut self) {
        self.m.raw_pty = false;
        self.set_typing("");
    }

    /// Switches directly to the n-th live conversation (alt-1..9).
    fn quick_switch(&mut self, n: usize) -> Result<(), FloorErr> {
        if n < 1 {
            return Ok(());
        }
        let target = self
            .m
            .rows
            .iter()
            .filter(|r| r.parent.is_empty())
            .nth(n - 1)
            .map(|r| r.id.clone());
        if let Some(id) = target {
            self.m.select_conversation(&id);
        }
        Ok(())
    }

    /// Handles ctrl-y (allow once) and ctrl-n (deny) for the inline Approval
    /// card. Plain Enter NEVER calls this function.
    fn answer_inline_approval(&mut self, allow: bool) -> Result<(), FloorErr> {
        let Some(a) = self.m.inline_approval.clone() else {
            return Ok(());
        };
        if a.trust {
            if let Err(e) = call(
                &self.o.socket,
                "pane.trust",
                params(vec![("pane", json!(a.pane)), ("trust", json!(allow))]),
            ) {
                return self.fail(e);
            }
            self.m.inline_approval = None;
            self.m.message = if allow {
                "Trusted workspace.".into()
            } else {
                "Declined workspace trust.".into()
            };
            return self.refresh();
        }
        if a.ask_id.is_empty() {
            self.m.message = "No actionable approval id on this conversation.".into();
            return Ok(());
        }
        if !allow {
            if let Err(e) = call(
                &self.o.socket,
                "agent.deny",
                params(vec![("pane", json!(a.pane)), ("ask", json!(a.ask_id))]),
            ) {
                return self.fail(e);
            }
            self.m.inline_approval = None;
            self.m.message = "Denied.".into();
            return self.refresh();
        }
        let mut p = vec![("pane", json!(a.pane)), ("ask", json!(a.ask_id))];
        if a.permanent() {
            p.push(("confirm", json!(a.name())));
        }
        if let Err(e) = call(&self.o.socket, "agent.allow", params(p)) {
            return self.fail(e);
        }
        self.m.inline_approval = None;
        self.m.message = "Allowed once.".into();
        self.refresh()
    }

    /// Handles Enter in Conversation Focus.
    /// Critical safety invariant: plain Enter NEVER approves a pending approval!
    fn submit_composer(&mut self) -> Result<(), FloorErr> {
        self.m.message.clear();
        let mut id = self.m.active_conversation();
        let (draft, _) = self.m.draft(&id);
        let trimmed = draft.trim();

        if trimmed.is_empty() {
            if self.m.inline_approval.is_some() {
                self.m.message =
                    "Use ^Y to allow once or ^N to deny (Enter never approves).".into();
                return Ok(());
            }
            if id.is_empty() {
                return self.new_near();
            }
            return Ok(());
        }

        // Explicit /command prefix (bare words are never parsed as plumbing).
        if let Some((cmd, args)) = parse_slash_command(trimmed) {
            self.m.set_draft(&id, String::new(), 0);
            return self.run_slash_command(&cmd, &args);
        }

        if id.is_empty() {
            let def = self.o.default.clone();
            let new_id = match self.create_harness_pane(&def, &[]) {
                Ok(x) => x,
                Err(e) => return self.fail(e),
            };
            self.refresh()?;
            self.m.select_conversation(&new_id);
            id = new_id;
        }

        if self.m.chat_window(&id) {
            let act = self.act_for(&draft);
            if let Err(e) = call(
                &self.o.socket,
                "floor.talk",
                params(vec![("text", json!(draft)), ("act", json!(act))]),
            ) {
                return self.fail(e);
            }
            self.act_done();
            self.m.set_draft(&id, String::new(), 0);
            self.read_chat();
            return Ok(());
        }
        if self.m.is_headless(&id) {
            if let Err(e) = call(
                &self.o.socket,
                "agent.prompt",
                params(vec![("pane", json!(id)), ("text", json!(draft))]),
            ) {
                return self.fail(e);
            }
            self.m.set_draft(&id, String::new(), 0);
            return Ok(());
        }
        if let Err(e) = call(
            &self.o.socket,
            "pane.send_text",
            params(vec![
                ("pane", json!(id)),
                ("text", json!(draft)),
                ("enter", json!(true)),
            ]),
        ) {
            return self.fail(e);
        }
        self.m.set_draft(&id, String::new(), 0);
        Ok(())
    }

    /// Executes explicit /command lines from the composer.
    fn run_slash_command(&mut self, cmd: &str, args: &[String]) -> Result<(), FloorErr> {
        match cmd {
            "new" | "open" => {
                if !args.is_empty() {
                    if let Err(e) = self.create_harness_pane(&args[0], &args[1..]) {
                        return self.fail(e);
                    }
                    return self.refresh();
                }
                self.new_near()
            }
            "split" => self.toggle_split_view(),
            "one" => self.set_layout(&["one".to_string()]),
            "layout" => self.set_layout(args),
            "journal" => {
                if self.m.journal.is_some() {
                    self.m.journal = None;
                } else {
                    self.open_journal();
                }
                Ok(())
            }
            "rooms" => {
                let mut p = open_palette(&mut self.m);
                self.open_palette_rooms(&mut p);
                self.m.palette = Some(p);
                Ok(())
            }
            "raw" => self.enter_raw_terminal(),
            "rename" => {
                let id = self.m.active_conversation();
                if id.is_empty() {
                    self.m.message = "No active conversation to rename.".into();
                    return Ok(());
                }
                let label = args.join(" ").trim().to_string();
                if label.is_empty() {
                    let mut p = open_palette(&mut self.m);
                    p.mode = PaletteMode::Rename;
                    p.target_id = id.clone();
                    p.input = textwidth::printable(&self.m.label_of(&id), 0);
                    self.m.palette = Some(p);
                    return Ok(());
                }
                if let Err(e) = call(
                    &self.o.socket,
                    "pane.rename",
                    params(vec![("pane", json!(id)), ("label", json!(label))]),
                ) {
                    return self.fail(e);
                }
                self.refresh()
            }
            "close" | "stop" => self.stop_key(),
            "list" => self.refresh(),
            _ => {
                self.m.message = format!("Unknown command /{cmd}. Press ^K for commands.");
                Ok(())
            }
        }
    }

    fn toggle_split_view(&mut self) -> Result<(), FloorErr> {
        let Some(ts) = &self.m.tiles else {
            return Ok(());
        };
        if ts.layout == Layout::One {
            self.set_layout(&["focus".to_string()])
        } else {
            self.set_layout(&["one".to_string()])
        }
    }

    /// Handles input while the ctrl-k Palette / Switcher overlay is open.
    /// Esc ALWAYS closes the palette.
    fn palette_key(&mut self, k: Key) -> Result<(), FloorErr> {
        if k == Key::Esc || k == Key::Byte(0x0b) {
            self.m.palette = None;
            return Ok(());
        }

        let mode = match &self.m.palette {
            Some(p) => p.mode,
            None => return Ok(()),
        };

        if mode == PaletteMode::Rename || mode == PaletteMode::Swap {
            if k == Key::Byte(b'\r') || k == Key::Byte(b'\n') {
                let p = self.m.palette.take().expect("palette");
                let val = p.input.trim().to_string();
                let target = p.target_id;
                if mode == PaletteMode::Rename {
                    if val.is_empty() {
                        self.m.message = "Title cannot be empty.".into();
                        return Ok(());
                    }
                    if let Err(e) = call(
                        &self.o.socket,
                        "pane.rename",
                        params(vec![("pane", json!(target)), ("label", json!(val))]),
                    ) {
                        return self.fail(e);
                    }
                    return self.refresh();
                }
                return self.apply_swap_input(&target, &val);
            }
            if let Some(p) = &mut self.m.palette {
                edit_line(&mut p.input, &k);
            }
            return Ok(());
        }

        match k {
            Key::Up => {
                if let Some(p) = &mut self.m.palette {
                    p.move_by(-1);
                }
            }
            Key::Down => {
                if let Some(p) = &mut self.m.palette {
                    p.move_by(1);
                }
            }
            Key::Byte(b'\r') | Key::Byte(b'\n') => {
                let selected = self.m.palette.as_ref().and_then(|p| p.selected());
                let Some(it) = selected else {
                    self.m.palette = None;
                    return Ok(());
                };
                return self.exec_palette_item(it);
            }
            _ => {
                if let Some(p) = &mut self.m.palette {
                    if edit_line(&mut p.query, &k) {
                        p.refilter();
                    }
                }
            }
        }
        Ok(())
    }

    fn exec_palette_item(&mut self, it: PaletteItem) -> Result<(), FloorErr> {
        match it.kind.as_str() {
            "conversation" | "approval" => {
                self.m.palette = None;
                self.m.select_conversation(&it.id);
                return Ok(());
            }
            "recent" => {
                self.m.palette = None;
                let recents = self.m.recent();
                for r in recents {
                    if r.id == it.id {
                        let (id, resumed) = match self.resume(&r) {
                            Ok(v) => v,
                            Err(e) => return self.fail(e),
                        };
                        let name = self.m.label_of_ended(&r);
                        self.m.message = if resumed {
                            format!("{name} resumed.")
                        } else {
                            format!("{name} started fresh.")
                        };
                        self.refresh()?;
                        self.m.select_conversation(&id);
                        return Ok(());
                    }
                }
                return Ok(());
            }
            "room" => {
                self.m.palette = None;
                self.m.message = format!(
                    "Room {} · run 'sprig room {} --watch' to stream",
                    it.id, it.id
                );
                return Ok(());
            }
            "action" => match it.id.as_str() {
                "new" => {
                    self.m.palette = None;
                    return self.new_near();
                }
                "rename" => {
                    let id = self.m.active_conversation();
                    if id.is_empty() {
                        self.m.palette = None;
                        self.m.message = "No active conversation to rename.".into();
                        return Ok(());
                    }
                    let label = textwidth::printable(&self.m.label_of(&id), 0);
                    if let Some(p) = &mut self.m.palette {
                        p.mode = PaletteMode::Rename;
                        p.target_id = id;
                        p.input = label;
                    }
                    return Ok(());
                }
                "swap" => {
                    let id = self.m.active_conversation();
                    if id.is_empty() {
                        self.m.palette = None;
                        self.m.message = "No active conversation.".into();
                        return Ok(());
                    }
                    if let Some(p) = &mut self.m.palette {
                        p.mode = PaletteMode::Swap;
                        p.target_id = id;
                        p.input.clear();
                    }
                    return Ok(());
                }
                "approvals" => {
                    let items: Vec<PaletteItem> = self
                        .m
                        .rows
                        .iter()
                        .filter(|r| r.needs_you())
                        .map(|r| PaletteItem {
                            kind: "approval".into(),
                            id: r.id.clone(),
                            title: rail_name(r),
                            detail: textwidth::printable(&r.line, 0),
                            badge: "needs you".into(),
                        })
                        .collect();
                    if items.is_empty() {
                        self.m.palette = None;
                        self.m.message = "All clear - no pending approvals.".into();
                        return Ok(());
                    }
                    if let Some(p) = &mut self.m.palette {
                        p.mode = PaletteMode::Approvals;
                        p.query.clear();
                        p.all = items;
                        p.refilter();
                    }
                    return Ok(());
                }
                "rooms" => {
                    if let Some(mut p) = self.m.palette.take() {
                        self.open_palette_rooms(&mut p);
                        self.m.palette = Some(p);
                    }
                    return Ok(());
                }
                "split" => {
                    self.m.palette = None;
                    return self.toggle_split_view();
                }
                "journal" => {
                    self.m.palette = None;
                    if self.m.journal.is_some() {
                        self.m.journal = None;
                    } else {
                        self.open_journal();
                    }
                    return Ok(());
                }
                "raw" => {
                    self.m.palette = None;
                    return self.enter_raw_terminal();
                }
                _ => {}
            },
            _ => {}
        }
        self.m.palette = None;
        Ok(())
    }

    fn open_palette_rooms(&self, p: &mut PaletteView) {
        let items: Vec<PaletteItem> = list_local_room_names()
            .into_iter()
            .map(|n| PaletteItem {
                kind: "room".into(),
                id: n.clone(),
                title: n,
                detail: "Willow shared room".into(),
                badge: String::new(),
            })
            .collect();
        p.mode = PaletteMode::Rooms;
        p.query.clear();
        p.all = items;
        p.refilter();
    }

    fn apply_swap_input(&mut self, id: &str, raw: &str) -> Result<(), FloorErr> {
        let words: Vec<&str> = raw.split_whitespace().collect();
        if words.len() != 2 || !matches!(words[0], "model" | "route" | "loop") {
            self.m.message = SWAP_HINT.into();
            return Ok(());
        }
        if words[0] == "loop" {
            let res = match call(
                &self.o.socket,
                "agent.move",
                params(vec![
                    ("pane", json!(id)),
                    ("harness", json!(words[1])),
                    ("preview", json!(true)),
                ]),
            ) {
                Ok(r) => r,
                Err(e) => return self.fail(e),
            };
            self.m.confirm = id.to_string();
            self.m.confirm_loop = words[1].to_string();
            self.m.confirm_line = move_line(&res, words[1]);
            return Ok(());
        }
        if words[0] == "route" {
            if words[1] != "direct" && words[1] != "router" {
                self.m.message = SWAP_HINT.into();
                return Ok(());
            }
            self.m.confirm = id.to_string();
            self.m.confirm_route = words[1].to_string();
            return Ok(());
        }
        let res = match call(
            &self.o.socket,
            "agent.set_model",
            params(vec![("pane", json!(id)), ("model", json!(words[1]))]),
        ) {
            Ok(r) => r,
            Err(e) => return self.fail(e),
        };
        let label = self.m.label_of(id);
        self.m.message = model_done(&label, words[1], &s(&res, "when"));
        self.refresh()
    }

    /// Inserts text into conversation id's composer draft.
    pub fn headless_insert(&mut self, id: &str, text: &str) {
        let (line, cur) = self.m.draft(id);
        let cur = cur.min(line.len());
        let new = format!("{}{text}{}", &line[..cur], &line[cur..]);
        self.m.set_draft(id, new, cur + text.len());
    }

    fn draft_insert(&mut self, text: &str) {
        let id = self.m.active_conversation();
        self.headless_insert(&id, text);
    }

    fn feed_draft_rune(&mut self, b: u8) {
        self.utf8_pending.push(b);
        if !crate::attach::full_rune(&self.utf8_pending) {
            return;
        }
        match decode_rune(&self.utf8_pending) {
            None => {
                self.utf8_pending.remove(0);
            }
            Some(size) => {
                let text = String::from_utf8_lossy(&self.utf8_pending[..size]).into_owned();
                self.draft_insert(&text);
                self.utf8_pending.drain(..size);
            }
        }
    }

    fn draft_backspace(&mut self) {
        let id = self.m.active_conversation();
        let (line, cur) = self.m.draft(&id);
        if cur == 0 {
            return;
        }
        let size = line[..cur]
            .chars()
            .next_back()
            .map(char::len_utf8)
            .unwrap_or(1);
        let new = format!("{}{}", &line[..cur - size], &line[cur..]);
        self.m.set_draft(&id, new, cur - size);
    }

    fn draft_move(&mut self, dir: i64) {
        let id = self.m.active_conversation();
        let (line, cur) = self.m.draft(&id);
        if dir < 0 && cur > 0 {
            let size = line[..cur]
                .chars()
                .next_back()
                .map(char::len_utf8)
                .unwrap_or(1);
            self.m.set_draft(&id, line, cur - size);
        } else if dir > 0 && cur < line.len() {
            let size = line[cur..].chars().next().map(char::len_utf8).unwrap_or(1);
            self.m.set_draft(&id, line, cur + size);
        }
    }

    /// Asks confirmation to stop the focused conversation.
    fn stop_key(&mut self) -> Result<(), FloorErr> {
        let id = self.m.active_conversation();
        if id.is_empty() {
            return Ok(());
        }
        self.m.confirm = id;
        self.m.confirm_mode = false;
        Ok(())
    }

    /// Handles the confirmation prompt (Enter confirms, Esc cancels).
    fn answer_confirm(&mut self, k: Key) -> Result<(), FloorErr> {
        let id = std::mem::take(&mut self.m.confirm);
        let all = std::mem::take(&mut self.m.clear_all);
        let mode = std::mem::take(&mut self.m.confirm_mode);
        let route = std::mem::take(&mut self.m.confirm_route);
        let loop_ = std::mem::take(&mut self.m.confirm_loop);
        self.m.confirm_line.clear();
        if k != Key::Byte(b'\r') && k != Key::Byte(b'\n') {
            return Ok(());
        }
        if !loop_.is_empty() {
            let label = self.m.label_of(&id);
            let res = match call(
                &self.o.socket,
                "agent.move",
                params(vec![("pane", json!(id)), ("harness", json!(loop_))]),
            ) {
                Ok(r) => r,
                Err(e) => return self.fail(e),
            };
            self.m.message = loop_done(&label, &loop_, &s(&res, "when"));
            return self.refresh();
        }
        if !route.is_empty() {
            let label = self.m.label_of(&id);
            if let Err(e) = call(
                &self.o.socket,
                "agent.set_route",
                params(vec![("pane", json!(id)), ("route", json!(route))]),
            ) {
                return self.fail(e);
            }
            self.m.message = route_done(&label, &route);
            return self.refresh();
        }
        if all {
            return self.clear_all();
        }
        if mode {
            return self.set_mode(&id, "watching");
        }
        if let Err(e) = call(&self.o.socket, "pane.close", params(vec![("pane", json!(id))])) {
            return self.fail(e);
        }
        self.m.message = format!("{} stopped.", self.m.label_of(&id));
        self.refresh()
    }

    fn set_mode(&mut self, id: &str, mode: &str) -> Result<(), FloorErr> {
        if let Err(e) = call(
            &self.o.socket,
            "agent.set_mode",
            params(vec![("pane", json!(id)), ("mode", json!(mode))]),
        ) {
            return self.fail(e);
        }
        let label = self.m.label_of(id);
        self.m.message = mode_done(&label, mode);
        self.refresh()
    }

    #[allow(dead_code)]
    fn forget(&mut self, id: &str) -> Result<(), FloorErr> {
        self.ended_due = true;
        if let Err(e) = call(&self.o.socket, "pane.forget", params(vec![("pane", json!(id))])) {
            return self.fail(e);
        }
        self.refresh()
    }

    fn clear_all(&mut self) -> Result<(), FloorErr> {
        self.ended_due = true;
        let mut tally = Batch::default();
        for r in self.m.recent() {
            let res = call(&self.o.socket, "pane.forget", params(vec![("pane", json!(r.id))]));
            tally.add(res.map(|_| ()))?;
        }
        self.m.message = tally.say("Forgot", "ended conversations.");
        self.refresh()
    }

    fn resume(&mut self, r: &Row) -> Result<(String, bool), FloorErr> {
        let (cols, rows) = self.new_size();
        self.ended_due = true;
        let res = call(
            &self.o.socket,
            "pane.resume",
            params(vec![
                ("pane", json!(r.id)),
                ("cols", json!(cols)),
                ("rows", json!(rows)),
            ]),
        )?;
        let id = s(&res, "pane");
        let resumed = res.get("resumed").and_then(Value::as_bool).unwrap_or(false);
        Ok((id, resumed))
    }

    /// Creates a new conversation near the active conversation's workspace.
    pub fn new_near(&mut self) -> Result<(), FloorErr> {
        let (cols, rows) = self.new_size();
        let mut p = vec![
            ("kind", json!("pty")),
            ("cols", json!(cols)),
            ("rows", json!(rows)),
        ];
        let active = self.m.active_conversation();
        if !active.is_empty() {
            p.push(("near", json!(active)));
        }
        let res = match call(&self.o.socket, "pane.create", params(p)) {
            Ok(r) => r,
            Err(e) => return self.fail(e),
        };
        let id = s(&res, "pane");
        self.refresh()?;
        if !id.is_empty() {
            self.m.select_conversation(&id);
        }
        self.m.message = started_line(&res, "");
        Ok(())
    }

    pub fn resume_all_ended(&mut self) -> Result<(), FloorErr> {
        let mut tally = Batch::default();
        for r in self.m.recent() {
            let res = self.resume(&r);
            tally.add(res.map(|_| ()))?;
        }
        self.m.message = tally.say("Started", "conversations again.");
        self.refresh()
    }

    pub fn say_restart(&mut self) {
        let Ok(res) = call(&self.o.socket, "server.status", None) else {
            return;
        };
        let mut back = 0i64;
        if let Some(rs) = res.get("restore").and_then(Value::as_object) {
            if let Some(v) = num(rs, "resumable") {
                back = v as i64;
            }
        }
        if back > 0 && self.m.message.is_empty() {
            self.m.restarted = back;
            self.m.message = restart_line(back);
        }
    }

    /// Handles mouse clicks on the sidebar Conversation List or viewport header.
    pub fn click(&mut self, c: Click) -> Result<(), FloorErr> {
        if c.release || c.button >= 64 {
            return Ok(());
        }
        let cols = self.cols();
        if c.button == 0 && self.m.ended_y >= 0 && c.y - 1 == self.m.ended_y {
            self.m.clear_ended();
            if !self.m.recent_open {
                self.m.toggle_recent();
            }
            return Ok(());
        }
        if c.button == 0 && self.m.tiles.is_some() && on_tiles(&self.m, c.y) {
            if let Some(slot) = hit_tile(&self.m, c.x) {
                let slot_u = slot as usize;
                let n = viewport_count(&self.m, cols);
                let shown = self.m.tiles.as_ref().expect("tiles").shown(n);
                if slot_u < shown.len() && !shown[slot_u].is_empty() {
                    let id = shown[slot_u].clone();
                    if c.y - 1 == self.m.header_y
                        && slot_u < self.m.tile_x.len()
                        && c.x - 1 >= self.m.tile_x[slot_u] + self.m.tile_w[slot_u] - 2
                    {
                        self.m.confirm = id;
                        self.m.confirm_mode = false;
                        return Ok(());
                    }
                    if let Some(ts) = &mut self.m.tiles {
                        ts.focus = slot;
                    }
                    self.m.select_conversation(&id);
                    return Ok(());
                }
            }
        }
        let Some(i) = hit_row(&self.m, c.y) else {
            return Ok(());
        };
        self.m.cursor = i;
        self.m.landed();
        let Some(it) = self.m.selected_item() else {
            return Ok(());
        };
        if it.kind == ItemKind::Row && it.row.parent.is_empty() {
            self.m.select_conversation(&it.row.id);
            return Ok(());
        }
        if it.kind == ItemKind::Fold {
            self.m.toggle_recent();
        } else if it.kind == ItemKind::Group {
            self.m.toggle_group(&it.group.key);
        }
        Ok(())
    }

    /// Handles Esc in Conversation Focus: closes Journal, pops task scope, or
    /// clears a non-empty draft.
    pub fn up(&mut self) {
        if self.m.journal.is_some() {
            self.m.journal = None;
        } else if !self.m.path.is_empty() {
            self.m.pop();
        } else {
            let id = self.m.active_conversation();
            if !id.is_empty() {
                let (d, _) = self.m.draft(&id);
                if !d.is_empty() {
                    self.m.set_draft(&id, String::new(), 0);
                }
            }
        }
    }

    #[allow(dead_code)]
    pub fn type_in_tile(&mut self, id: &str) -> bool {
        if id.is_empty() || !self.m.has(id) {
            return false;
        }
        self.m.select_conversation(id);
        true
    }

    #[allow(dead_code)]
    pub fn show_new(&mut self, id: &str) {
        if !id.is_empty() {
            self.m.select_conversation(id);
        }
    }

    #[allow(dead_code)]
    pub fn put_in_slot(&mut self, id: &str, i: usize) {
        let Some(ts) = &mut self.m.tiles else { return };
        while ts.slots.len() <= i {
            ts.slots.push(String::new());
        }
        if let Some(from) = ts.slot_of(id) {
            ts.slots[from] = ts.slots[i].clone();
        }
        ts.slots[i] = id.to_string();
        ts.focus = i as i64;
    }
}

/// Applies one key to a single-line text input (used inside Palette).
pub fn edit_line(line: &mut String, k: &Key) -> bool {
    let Key::Byte(b) = *k else {
        return false;
    };
    match b {
        0x7f | 0x08 => {
            line.pop();
            true
        }
        0x15 => {
            line.clear();
            true
        }
        0x20..0x7f => {
            line.push(b as char);
            true
        }
        _ => false,
    }
}

#[derive(Default)]
struct Batch {
    done: usize,
    failed: usize,
    first: String,
}

impl Batch {
    fn add(&mut self, res: Result<(), FloorErr>) -> Result<(), FloorErr> {
        match res {
            Ok(()) => {
                self.done += 1;
                Ok(())
            }
            Err(e @ FloorErr::Gone(_)) => Err(e),
            Err(FloorErr::Other(m)) => {
                self.failed += 1;
                if self.first.is_empty() {
                    self.first = m;
                }
                Ok(())
            }
        }
    }

    fn say(&self, verb: &str, tail: &str) -> String {
        let mut msg = format!("{verb} {} {tail}", self.done);
        if self.failed > 0 {
            msg.push_str(&format!(" {} failed: {}", self.failed, self.first));
        }
        msg
    }
}
