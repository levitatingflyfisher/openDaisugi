//! How the Calm TUI renders: the top bar, optional 24-col Conversation List
//! sidebar, single active conversation viewport (or opt-in 2-pane split),
//! inline Approval card, composer line, 1-line scaffolding footer, and centered
//! ctrl-k Palette overlay.

use std::collections::HashMap;

use crate::textwidth;
use crate::tiles::Layout;

use super::facts::{facts_line, warden_hint_shown, FACTS_MIN_COLS, WARDEN_HINT};
use super::model::{canonical_state, dir_base, ApprovalCard, ItemKind, Model, Row, Size};
use super::palette::{render_palette_overlay, PaletteMode};
use super::railtree::group_line;
use super::recent::recent_line;

pub const SGR_AMBER: &str = "\x1b[33m";
pub const SGR_AMBER_BADGE: &str = "\x1b[1;30;43m";
pub const SGR_BLUE: &str = "\x1b[34m";
pub const SGR_GREEN: &str = "\x1b[32m";
pub const SGR_RED: &str = "\x1b[31m";
pub const SGR_FAINT: &str = "\x1b[2m";
pub const SGR_REVERSE: &str = "\x1b[7m";
pub const SGR_ACCENT: &str = "\x1b[1;36m";
pub const SGR_RESET: &str = "\x1b[0m";

/// Leads the composer line and marks the active row.
pub const PROMPT_MARK: &str = "› ";

pub const DIVIDER: &str = "│";
pub const ACCENT_DIVIDER: &str = "┃";

/// Ends live conversation headers for mouse stop.
pub const CLOSE_MARK: &str = "×";

/// Responsive sidebar layout constants: 24-column Conversation List shown
/// automatically when cols >= 110 (toggleable anywhere with ctrl-b).
pub const SIDEBAR_COLS: i64 = 24;
pub const SIDEBAR_MIN_COLS: i64 = 110;
pub const MIN_SPLIT_PANE: i64 = 40;
pub const MAX_INDENT: usize = 4;

/// Placeholder shown in the composer when the draft is empty.
pub const COMPOSER_PLACEHOLDER: &str =
    "Message active conversation and press Enter...  (^K switch/cmd)";
#[allow(dead_code)]
pub const HEADLESS_PLACEHOLDER: &str = COMPOSER_PLACEHOLDER;
#[allow(dead_code)]
pub const HEADLESS_MARK: &str = "> ";

/// s at exactly w cells.
pub fn pad(s: &str, w: i64) -> String {
    if w <= 0 {
        return String::new();
    }
    let mut out = textwidth::truncate(s, w);
    let n = w - textwidth::width(&out) as i64;
    if n > 0 {
        out.push_str(&" ".repeat(n as usize));
    }
    out
}

fn width(s: &str) -> i64 {
    textwidth::width(s) as i64
}

/// Reports whether the 24-column Conversation List sidebar is drawn.
pub fn sidebar_visible(m: &Model, cols: i64) -> bool {
    if cols < SIDEBAR_COLS + 20 {
        return false;
    }
    if m.sidebar_set {
        return m.sidebar_open;
    }
    cols >= SIDEBAR_MIN_COLS
}

/// How many conversation viewports fit under the default single-viewport layout.
pub fn window_count(cols: i64) -> i64 {
    if cols < 20 {
        return 0;
    }
    1
}

/// Active number of conversation viewports for m at cols.
pub fn viewport_count(m: &Model, cols: i64) -> i64 {
    if cols < 20 {
        return 0;
    }
    let Some(ts) = &m.tiles else {
        return 1;
    };
    if ts.layout == Layout::One {
        return 1;
    }
    let mut avail = cols;
    if sidebar_visible(m, cols) {
        avail -= SIDEBAR_COLS + 1;
    }
    let mut n = avail / (MIN_SPLIT_PANE + 1);
    if n < 1 {
        return 1;
    }
    if n > 2 && ts.layout == Layout::Focus {
        n = 2;
    }
    n
}

/// Distributes columns between optional sidebar (0 or 24 cols) and n viewports.
pub fn split_widths(m: &Model, cols: i64, n: i64) -> (i64, Vec<i64>) {
    let rail = if sidebar_visible(m, cols) {
        SIDEBAR_COLS
    } else {
        0
    };
    let n = n.max(1);
    let mut dividers = n - 1;
    if rail > 0 {
        dividers += 1;
    }
    let avail = (cols - rail - dividers).max(0);
    let each = avail / n;
    let mut widths = vec![each; n as usize];
    widths[n as usize - 1] += avail - each * n;
    (rail, widths)
}

/// Permanent, honest 1-line scaffolding footer for the current explicit state.
pub fn footer_text(m: &Model) -> String {
    if m.raw_pty {
        return "RAW TERMINAL   ctrl-] return to coppice".into();
    }
    if let Some(p) = &m.palette {
        if p.mode == PaletteMode::Rename || p.mode == PaletteMode::Swap {
            return "Enter confirm   Esc close".into();
        }
        return "↑↓ select   Enter run   Esc close".into();
    }
    if !m.confirm.is_empty() || m.clear_all {
        return "Enter confirm   Esc cancel".into();
    }
    if m.inline_approval.is_some() {
        return "^Y allow once   ^N deny   ^K details/cmd   ^Q detach".into();
    }
    if m.journal.is_some() {
        return "↑↓ scroll   Esc close journal   ^K switch/cmd   ^Q detach".into();
    }
    let approvals = if m.need_you > 0 {
        format!("^G approvals ({})", m.need_you)
    } else {
        "^G approvals".to_string()
    };
    format!("^K switch/cmd   ^B list   ^N new   {approvals}   ^T raw terminal   ^Q detach")
}

/// Always emits a single honest 1-line scaffolding footer.
pub fn footer_lines(m: &Model, cols: i64) -> Vec<String> {
    let text = footer_text(m);
    let padded = pad(&textwidth::truncate(&text, cols), cols);
    if m.raw_pty {
        return vec![format!("{SGR_AMBER_BADGE}{padded}{SGR_RESET}")];
    }
    if m.inline_approval.is_some() {
        return vec![format!("{SGR_AMBER}{padded}{SGR_RESET}")];
    }
    vec![format!("{SGR_FAINT}{padded}{SGR_RESET}")]
}

/// Wraps text at spaces into at most max lines of at most cols cells.
pub fn wrap_words(text: &str, cols: i64, max: usize) -> Vec<String> {
    let mut lines = Vec::new();
    let mut cur = String::new();
    for w in text.split_whitespace() {
        if cur.is_empty() {
            cur = w.to_string();
        } else if lines.len() + 1 < max && width(&format!("{cur} {w}")) > cols {
            lines.push(std::mem::take(&mut cur));
            cur = w.to_string();
        } else {
            cur.push(' ');
            cur.push_str(w);
        }
    }
    if !cur.is_empty() {
        lines.push(cur);
    }
    lines
}

fn sgr_at(b: &[u8], i: usize) -> Option<usize> {
    if b[i] != 0x1b || i + 1 >= b.len() || b[i + 1] != b'[' {
        return None;
    }
    let mut j = i + 2;
    while j < b.len() && (b[j] == b';' || b[j].is_ascii_digit()) {
        j += 1;
    }
    if j < b.len() && b[j] == b'm' {
        return Some(j + 1);
    }
    None
}

/// Cuts a colored line to exactly w cells while preserving SGR sequences.
pub fn cut_sgr(s: &str, w: i64) -> String {
    if w <= 0 {
        return String::new();
    }
    let b = s.as_bytes();
    let mut pieces: Vec<(String, char)> = Vec::new();
    let mut plain = String::new();
    let mut pending = String::new();
    let mut i = 0;
    while i < b.len() {
        if let Some(end) = sgr_at(b, i) {
            pending.push_str(&s[i..end]);
            i = end;
            continue;
        }
        let r = s[i..].chars().next().unwrap_or('\u{FFFD}');
        pieces.push((std::mem::take(&mut pending), r));
        plain.push(r);
        i += r.len_utf8();
    }
    let kept = textwidth::truncate(&plain, w);
    let (mut n, mut tail) = (pieces.len(), "");
    if kept != plain {
        tail = textwidth::ELLIPSIS;
        n = kept.strip_suffix(tail).unwrap_or(&kept).chars().count();
    }
    let mut out = String::new();
    for (codes, r) in &pieces[..n] {
        out.push_str(codes);
        out.push(*r);
    }
    out.push_str(tail);
    out.push_str(SGR_RESET);
    let padn = w - width(&kept);
    if padn > 0 {
        out.push_str(&" ".repeat(padn as usize));
    }
    out
}

/// Encodes operator state only: amber = needs you, red = failed,
/// muted blue = working, green = done, faint = idle.
pub fn state_color(state: &str) -> &'static str {
    match state {
        "blocked" | super::chat::REPLY_MARK => SGR_AMBER,
        "failed" => SGR_RED,
        "working" => SGR_BLUE,
        "done" => SGR_GREEN,
        _ => SGR_FAINT,
    }
}

/// Removes every SGR sequence (ESC [ ... m) from s.
pub fn strip_sgr(s: &str) -> String {
    if !s.contains("\x1b[") {
        return s.to_string();
    }
    let b = s.as_bytes();
    let mut out = Vec::new();
    let mut i = 0;
    while i < b.len() {
        if let Some(end) = sgr_at(b, i) {
            i = end;
            continue;
        }
        out.push(b[i]);
        i += 1;
    }
    String::from_utf8(out).unwrap_or_default()
}

/// Quantizes age into coarse buckets so idle conversation rows never churn
/// on every poll tick: now (<1m), 1m (<5m), 5m (<15m), 15m (<1h), 1h+.
pub fn age_text(age: f64) -> String {
    if age < 60.0 {
        "now".into()
    } else if age < 5.0 * 60.0 {
        "1m".into()
    } else if age < 15.0 * 60.0 {
        "5m".into()
    } else if age < 60.0 * 60.0 {
        "15m".into()
    } else {
        "1h+".into()
    }
}

/// Line 0: canonical title · agent · state + approvals summary.
#[allow(dead_code)]
pub fn bar(m: &mut Model) -> String {
    bar_line(m, 0)
}

/// Renders the top status bar using canonical operator vocabulary.
pub fn bar_line(m: &mut Model, cols: i64) -> String {
    let mut head = String::from("coppice");
    for id in &m.path {
        head.push_str(" › ");
        head.push_str(&textwidth::printable(&m.task_label(id), 0));
    }
    let active = m.active_conversation();
    if !active.is_empty() {
        if let Some(r) = m.row(&active) {
            let mut parts = vec![textwidth::printable(&rail_name(&r), 0)];
            let h = textwidth::printable(&r.harness, 0);
            if !h.is_empty() {
                parts.push(h);
            }
            parts.push(canonical_state(&r.state).to_string());
            head.push_str(" · ");
            head.push_str(&parts.join(" · "));
        }
    }
    let suffix = match m.need_you {
        0 => " · all clear".to_string(),
        1 => " · 1 needs you".to_string(),
        n => format!(" · {n} need you"),
    };
    if cols > 0 && width(&format!("{head}{suffix}")) > cols {
        let room = cols - width(&suffix);
        if room > 4 {
            head = textwidth::truncate(&head, room);
        }
    }
    format!("{head}{suffix}")
}

#[allow(dead_code)]
pub fn changed_text(files: &[String]) -> String {
    if files.is_empty() {
        return String::new();
    }
    let out: Vec<String> = files
        .iter()
        .map(|f| textwidth::printable(f, 0))
        .collect();
    format!("workspace config changed: {}", out.join(", "))
}

#[allow(dead_code)]
pub fn looking_text(names: &[String]) -> String {
    if names.is_empty() {
        return String::new();
    }
    let shown: Vec<String> = names
        .iter()
        .map(|n| textwidth::printable(n, 0))
        .collect();
    format!("· {} looking", shown.join(", "))
}

fn no_rows(n: usize) -> Vec<i64> {
    vec![-1; n]
}

fn fit(mut lines: Vec<String>, height: usize) -> Vec<String> {
    if lines.len() > height {
        lines.truncate(height);
    }
    lines
}

fn fit_at(mut at: Vec<i64>, height: usize) -> Vec<i64> {
    if at.len() > height {
        at.truncate(height);
    }
    at
}

/// A conversation's title (label, or id when unlabeled).
pub fn rail_name(r: &Row) -> String {
    let mut label = textwidth::printable(&r.label, 0);
    if label.is_empty() {
        label = r.id.clone();
        if !r.parent.is_empty() && !r.child.is_empty() {
            label = r.child.clone();
        }
    }
    label
}

/// Renders one conversation row inside the 24-col Conversation List.
pub fn sidebar_row_line(r: &Row, active: bool, cursor: bool, cols: i64) -> String {
    let mark = if active { "›" } else { " " };
    let dot = match r.state.as_str() {
        "blocked" => "!",
        "working" => "●",
        "done" => "✓",
        "failed" => "×",
        _ => "○",
    };
    let age = age_text(r.age);
    let mut name = rail_name(r);
    if !r.parent.is_empty() {
        name = format!(" {name}");
    }
    let prefix = format!("{mark} {dot} ");
    let mut suffix = format!(" {age}");
    let mut avail = cols - width(&prefix) - width(&suffix);
    if avail < 3 {
        avail = (cols - width(&prefix)).max(1);
        suffix.clear();
    }
    let line = pad(
        &format!(
            "{prefix}{}{suffix}",
            pad(&textwidth::truncate(&name, avail), avail)
        ),
        cols,
    );
    let mut color = state_color(&r.state).to_string();
    if active || cursor {
        color.push_str(SGR_REVERSE);
    }
    format!("{color}{line}{SGR_RESET}")
}

/// Renders the 24-column Conversation List sidebar.
pub fn sidebar_body(m: &mut Model, cols: i64, height: i64) -> (Vec<String>, Vec<i64>) {
    if height <= 0 {
        return (vec![], vec![]);
    }
    let h = height as usize;
    let items = m.items();
    m.norm(&items);
    let active_id = m.active_conversation();

    let mut lines = vec![format!(
        "{SGR_FAINT}{}{SGR_RESET}",
        pad(&textwidth::truncate(" CONVERSATIONS", cols), cols)
    )];
    let mut at = vec![-1i64];

    if m.visible().is_empty() {
        lines.push(format!(
            "{SGR_FAINT}{}{SGR_RESET}",
            pad(&textwidth::truncate(" No active threads", cols), cols)
        ));
        at.push(-1);
    }

    let mut cursor_at: i64 = -1;
    for (i, it) in items.iter().enumerate() {
        if it.kind == ItemKind::Fold {
            lines.push(pad("", cols));
            at.push(-1);
        }
        if i as i64 == m.cursor {
            cursor_at = lines.len() as i64;
        }
        match it.kind {
            ItemKind::Group => {
                lines.push(group_line(m, &it.group, false, false, cols));
            }
            ItemKind::Row => {
                let r = &it.row;
                lines.push(sidebar_row_line(
                    r,
                    r.id == active_id,
                    i as i64 == m.cursor,
                    cols,
                ));
            }
            _ => {
                lines.push(recent_line(m, it, i as i64 == m.cursor, false, cols));
            }
        }
        at.push(i as i64);
    }
    if cursor_at >= height {
        let shift = (cursor_at - height + 1) as usize;
        lines.drain(..shift);
        at.drain(..shift);
        cursor_at = height - 1;
    }
    m.body_cur = cursor_at;
    while lines.len() < h {
        lines.push(pad("", cols));
        at.push(-1);
    }
    (fit(lines, h), fit_at(at, h))
}

impl Model {
    pub fn default_harness(&self) -> &str {
        if self.default.is_empty() {
            "claude"
        } else {
            &self.default
        }
    }

    pub fn stack_lines(&self, id: &str) -> i64 {
        match self.row(id) {
            Some(r) if !r.stack.is_empty() => 1,
            _ => 0,
        }
    }
}

fn drop_cells(s: &str, n: i64) -> (&str, i64) {
    let mut w = 0i64;
    for (i, r) in s.char_indices() {
        if w >= n {
            return (&s[i..], w);
        }
        let mut buf = [0u8; 4];
        w += textwidth::width(r.encode_utf8(&mut buf)) as i64;
    }
    ("", w)
}

pub fn headless_visible(line: &str, cur: usize, w: i64) -> (String, i64) {
    if w <= 0 {
        return (String::new(), 0);
    }
    let cur = if cur > line.len() { line.len() } else { cur };
    let full = format!("{PROMPT_MARK}{line}");
    let cursor_w = width(&format!("{PROMPT_MARK}{}", &line[..cur]));
    let want = (cursor_w - (w - 1)).max(0);
    let (shown, dropped) = drop_cells(&full, want);
    (pad(&textwidth::truncate(shown, w), w), cursor_w - dropped)
}

/// Renders the inline Approval card directly above the composer.
pub fn approval_card_lines(a: &ApprovalCard, cols: i64) -> Vec<String> {
    if cols < 16 {
        return vec![];
    }
    let inner = cols - 2;
    let title = if a.trust {
        " TRUST WORKSPACE "
    } else {
        " APPROVAL NEEDED "
    };
    let dashes = (inner - width(title)).max(0) as usize;
    let mut action_line = textwidth::printable(&a.summary, 0);
    if action_line.is_empty() {
        action_line = "Agent requested permission".into();
    }
    let mut meta: Vec<String> = Vec::new();
    if !a.scope.is_empty() {
        meta.push(format!("scope: {}", a.scope));
    }
    if !a.reason.is_empty() {
        meta.push(a.reason.clone());
    }
    let meta_text = if meta.is_empty() {
        "Press ^Y to allow once or ^N to deny (Enter never approves)".to_string()
    } else {
        meta.join(" · ")
    };

    vec![
        format!(
            "{SGR_AMBER}┌{}{}┐{SGR_RESET}",
            textwidth::truncate(title, inner),
            "─".repeat(dashes)
        ),
        format!(
            "{SGR_AMBER}│{SGR_RESET}{}{SGR_AMBER}│{SGR_RESET}",
            pad(&textwidth::truncate(&format!(" {action_line}"), inner), inner)
        ),
        format!(
            "{SGR_AMBER}│{SGR_RESET}{SGR_FAINT}{}{SGR_RESET}{SGR_AMBER}│{SGR_RESET}",
            pad(&textwidth::truncate(&format!(" {meta_text}"), inner), inner)
        ),
        format!(
            "{SGR_AMBER}└{}┘{SGR_RESET}",
            "─".repeat(inner as usize)
        ),
    ]
}

/// Renders one conversation viewport of w x h cells.
pub fn viewport_lines(
    m: &mut Model,
    id: &str,
    i: usize,
    w: i64,
    h: i64,
    show_split_num: bool,
) -> Vec<String> {
    if h <= 0 {
        return vec![];
    }
    let hu = h as usize;
    if id.is_empty() {
        let mut lines = vec![format!(
            "{SGR_FAINT}{}{SGR_RESET}",
            pad(
                &textwidth::truncate(
                    &format!(
                        "No active conversation. Press ^N to start {}, or ^K for commands.",
                        m.default_harness()
                    ),
                    w
                ),
                w
            )
        )];
        while lines.len() < hu {
            lines.push(pad("", w));
        }
        return lines;
    }

    let mut color = SGR_FAINT;
    let mut title = id.to_string();
    let row = m.row(id);
    if let Some(r) = &row {
        color = state_color(&r.state);
        let mut parts = vec![rail_name(r)];
        if !r.harness.is_empty() {
            parts.push(textwidth::printable(&r.harness, 0));
        }
        parts.push(canonical_state(&r.state).to_string());
        if !r.worktree.is_empty() {
            parts.push(dir_base(&r.worktree));
        }
        title = parts.join(" · ");
    }
    let prefix = if show_split_num {
        format!("{} ", i + 1)
    } else {
        String::new()
    };
    let active = id == m.active_conversation();
    if active && m.raw_pty {
        color = SGR_AMBER_BADGE;
    } else if active {
        color = SGR_ACCENT;
    }

    let end = if w > 8 {
        format!(" {CLOSE_MARK}")
    } else {
        String::new()
    };
    let room = (w - width(&end)).max(1);
    let mut lines = vec![format!(
        "{color}{}{end}{SGR_RESET}",
        pad(&textwidth::truncate(&format!("{prefix}{title}"), room), room)
    )];

    if let Some(r) = &row {
        if !r.stack.is_empty() && lines.len() < hu {
            lines.push(format!(
                "{SGR_FAINT}{}{SGR_RESET}",
                pad(&textwidth::truncate(&format!("  {}", r.stack), w), w)
            ));
        }
    }
    if m.chat_window(id) {
        m.chat_seen = super::chat::last_reply(&m.chat);
        let remain = h - lines.len() as i64;
        lines.extend(super::chat::chat_lines(m, w, remain));
    } else if let Some(sc) = m.screens.get(id) {
        for l in sc.lines() {
            if lines.len() >= hu {
                break;
            }
            lines.push(cut_sgr(&l, w));
        }
    } else if let Some(r) = &row {
        if !r.line.is_empty() && lines.len() < hu {
            lines.push(pad(
                &textwidth::truncate(&format!("  {}", textwidth::printable(&r.line, 0)), w),
                w,
            ));
        }
    }
    while lines.len() < hu {
        lines.push(pad("", w));
    }
    lines.truncate(hu);
    lines
}

/// Lays out the Calm TUI as exactly rows lines of exactly cols cells.
pub fn render(m: &mut Model, cols: i64, rows: i64) -> Vec<String> {
    m.row_at.clear();
    m.tile_at.clear();
    m.tile_y.clear();
    m.tile_sizes = HashMap::new();
    m.tile_x.clear();
    m.tile_w.clear();
    m.header_y = -1;
    m.ended_y = -1;
    m.shown = 0;
    m.rail_w = 0;
    m.cursor_x = 0;
    m.cursor_y = 0;
    m.cursor_hidden = false;
    m.win_rows = 0;
    if rows <= 0 || cols <= 0 {
        return vec![];
    }

    m.sync_inline_approval();

    let mut head = vec![pad(&bar_line(m, cols), cols)];
    if m.facts.is_some() && cols >= FACTS_MIN_COLS {
        head.push(format!(
            "{SGR_FAINT}{}{SGR_RESET}",
            pad(&textwidth::truncate(&facts_line(m), cols), cols)
        ));
    }
    if warden_hint_shown(&m.facts) && cols >= super::facts::hint_min_cols() {
        head.push(pad(WARDEN_HINT, cols));
    }

    let mut tail: Vec<String> = Vec::new();
    if let Some(a) = &m.inline_approval {
        if !m.raw_pty {
            tail.extend(approval_card_lines(a, cols));
        }
    }
    for n in &m.notes {
        let n = textwidth::printable(n, 0);
        tail.push(format!(
            "{SGR_FAINT}{}{SGR_RESET}",
            pad(&textwidth::truncate(&format!("  {n}"), cols), cols)
        ));
    }
    if !m.paused.is_empty() {
        tail.push(format!(
            "{SGR_AMBER}{}{SGR_RESET}",
            pad(&textwidth::truncate(&textwidth::printable(&m.paused, 0), cols), cols)
        ));
    }
    for l in wrap_words(&textwidth::printable(&m.voice, 0), cols, 2) {
        tail.push(format!(
            "{SGR_AMBER}{}{SGR_RESET}",
            pad(&textwidth::truncate(&l, cols), cols)
        ));
    }
    let mut ended_at: i64 = -1;
    if !m.ended_line.is_empty() {
        let color = if m.ended_sticky { SGR_AMBER } else { "" };
        ended_at = tail.len() as i64;
        tail.push(format!(
            "{color}{}{SGR_RESET}",
            pad(
                &textwidth::truncate(&textwidth::printable(&m.ended_line, 0), cols),
                cols
            )
        ));
    }
    if !m.unconfined.is_empty() {
        tail.push(format!(
            "{SGR_AMBER}{}{SGR_RESET}",
            pad(
                &textwidth::truncate(&textwidth::printable(&m.unconfined, 0), cols),
                cols
            )
        ));
    }
    if !m.message.is_empty() {
        tail.push(pad(
            &textwidth::truncate(&textwidth::printable(&m.message, 0), cols),
            cols,
        ));
    }

    // Composer line sits directly above the 1-line footer (except in Raw Terminal).
    let mut composer_line_idx: i64 = -1;
    let mut composer_prompt = String::new();
    if !m.raw_pty {
        composer_line_idx = tail.len() as i64;
        if !m.confirm.is_empty() || m.clear_all {
            composer_prompt = format!("{PROMPT_MARK}{}", m.prompt_line());
            tail.push(format!(
                "{SGR_AMBER}{}{SGR_RESET}",
                pad(&textwidth::truncate(&composer_prompt, cols), cols)
            ));
        } else {
            let active = m.active_conversation();
            let (draft, cur) = m.draft(&active);
            if draft.is_empty() {
                tail.push(format!(
                    "{SGR_FAINT}{}{SGR_RESET}",
                    pad(
                        &textwidth::truncate(
                            &format!("{PROMPT_MARK}{COMPOSER_PLACEHOLDER}"),
                            cols
                        ),
                        cols
                    )
                ));
                composer_prompt = PROMPT_MARK.to_string();
            } else {
                let (shown, _) = headless_visible(&draft, cur, cols);
                tail.push(shown);
                composer_prompt = format!("{PROMPT_MARK}{draft}");
            }
        }
    }

    // Permanent 1-line scaffolding footer is always the last line.
    tail.extend(footer_lines(m, cols));

    let body_h = (rows - head.len() as i64 - tail.len() as i64).max(0);

    let n_panes = viewport_count(m, cols);
    let mut shown_ids: Vec<String> = Vec::new();
    if n_panes > 0 {
        if let Some(ts) = &m.tiles {
            shown_ids = ts.shown(n_panes);
        }
    }
    if shown_ids.is_empty() {
        let active = m.active_conversation();
        if !active.is_empty() {
            shown_ids.push(active);
        }
    }
    if n_panes > 0 && shown_ids.len() > n_panes as usize {
        shown_ids.truncate(n_panes as usize);
    }
    m.shown = shown_ids.len() as i64;

    let (rail_w, widths) = split_widths(m, cols, (shown_ids.len() as i64).max(1));
    m.rail_w = rail_w;
    let mut tile_at = no_rows(cols as usize);
    let mut x = rail_w;
    if rail_w > 0 {
        x += 1;
    }
    for (i, &w) in widths.iter().enumerate() {
        if i > 0 {
            x += 1;
        }
        m.tile_x.push(x);
        m.tile_w.push(w);
        for k in 0..w {
            if x + k < cols && i < shown_ids.len() {
                tile_at[(x + k) as usize] = i as i64;
            }
        }
        x += w;
    }

    let (left, mut at) = if rail_w > 0 {
        sidebar_body(m, rail_w, body_h)
    } else {
        (vec![], no_rows(body_h as usize))
    };

    let mut pane_lines: Vec<Vec<String>> = Vec::with_capacity(widths.len());
    let show_split_num = widths.len() > 1;
    for (i, &w) in widths.iter().enumerate() {
        let id = shown_ids.get(i).cloned().unwrap_or_default();
        pane_lines.push(viewport_lines(m, &id, i, w, body_h, show_split_num));
        let inner_h = body_h - 1 - m.stack_lines(&id);
        if !id.is_empty() && w > 0 && inner_h > 0 {
            m.tile_sizes.insert(
                id,
                Size {
                    cols: w,
                    rows: inner_h,
                },
            );
        }
    }

    let journal = if m.journal.is_some() {
        let jw = if rail_w > 0 {
            (cols - rail_w - 1).max(0)
        } else {
            cols
        };
        tile_at = no_rows(cols as usize);
        Some(super::journal::journal_lines(m, jw, body_h))
    } else {
        None
    };

    let mut mid: Vec<String> = Vec::with_capacity(body_h as usize);
    for y in 0..body_h as usize {
        let mut b = String::new();
        if rail_w > 0 {
            b.push_str(&left[y]);
            if m.raw_pty {
                b.push_str(&format!("{SGR_AMBER}{ACCENT_DIVIDER}{SGR_RESET}"));
            } else {
                b.push_str(&format!("{SGR_FAINT}{DIVIDER}{SGR_RESET}"));
            }
        }
        if let Some(j) = &journal {
            b.push_str(&j[y]);
        } else {
            for (i, pl) in pane_lines.iter().enumerate() {
                if i > 0 {
                    b.push_str(&format!("{SGR_FAINT}{DIVIDER}{SGR_RESET}"));
                }
                b.push_str(&pl[y]);
            }
        }
        mid.push(b);
    }

    let head_len = head.len();
    let mut lines: Vec<String> = Vec::with_capacity(rows as usize);
    lines.extend(head);
    lines.extend(mid);
    let mut full_at = no_rows(head_len);
    full_at.append(&mut at);
    let mut on_tiles = vec![false; lines.len()];
    for slot in on_tiles.iter_mut().skip(head_len) {
        *slot = journal.is_none();
    }
    let want_before_tail = (rows as usize).saturating_sub(tail.len());
    while lines.len() < want_before_tail {
        lines.push(pad("", cols));
        full_at.push(-1);
        on_tiles.push(false);
    }
    let tail_top = lines.len() as i64;
    lines.extend(tail);
    let extra = lines.len().saturating_sub(full_at.len());
    full_at.extend(no_rows(extra));
    let extra_t = lines.len().saturating_sub(on_tiles.len());
    on_tiles.extend(vec![false; extra_t]);

    let mut drop: i64 = 0;
    if lines.len() as i64 > rows {
        drop = lines.len() as i64 - rows;
        let d = drop as usize;
        lines.drain(..d);
        full_at.drain(..d);
        on_tiles.drain(..d);
    }
    m.row_at = full_at;
    m.tile_at = tile_at;
    m.tile_y = on_tiles;
    let body_top = head_len as i64 - drop;
    if body_h > 0 {
        m.header_y = body_top;
        m.win_rows = body_h - 1;
    }
    if ended_at >= 0 {
        m.ended_y = tail_top + ended_at - drop;
    }

    place_cursor(
        m,
        cols,
        rows,
        body_top,
        body_h,
        tail_top - drop,
        composer_line_idx,
        &composer_prompt,
    );

    if let Some(p) = &m.palette {
        lines = render_palette_overlay(lines, p, cols, rows);
    }
    lines
}

#[allow(clippy::too_many_arguments)]
fn place_cursor(
    m: &mut Model,
    cols: i64,
    rows: i64,
    body_top: i64,
    body_h: i64,
    tail_top: i64,
    composer_line_idx: i64,
    composer_prompt: &str,
) {
    let mut x = 0i64;
    let mut y = rows - 2;
    if m.palette.is_some() {
        m.cursor_hidden = true;
    } else if m.raw_pty && !m.tile_x.is_empty() {
        let active = m.active_conversation();
        let mut slot = 0usize;
        if let Some(ts) = &m.tiles {
            for (i, id) in ts.shown(m.tile_x.len() as i64).into_iter().enumerate() {
                if id == active {
                    slot = i;
                    break;
                }
            }
        }
        let [mut cx, mut cy] = m
            .screens
            .get(&active)
            .map(|sc| sc.cursor())
            .unwrap_or([0, 0]);
        let top = 1 + m.stack_lines(&active);
        if cx < 0 || cy < 0 || cx >= m.tile_w[slot] || cy >= body_h - top {
            m.cursor_hidden = true;
        }
        cx = cx.max(0).min((m.tile_w[slot] - 1).max(0));
        cy = cy.max(0).min((body_h - top - 1).max(0));
        x = m.tile_x[slot] + cx;
        y = body_top + top + cy;
    } else if composer_line_idx >= 0 {
        y = tail_top + composer_line_idx;
        if !m.confirm.is_empty() || m.clear_all {
            x = width(composer_prompt);
        } else {
            let active = m.active_conversation();
            let (draft, cur) = m.draft(&active);
            if draft.is_empty() {
                x = width(PROMPT_MARK);
            } else {
                let (_, cx) = headless_visible(&draft, cur, cols);
                x = cx;
            }
        }
    }
    m.cursor_x = x.max(0).min((cols - 1).max(0));
    m.cursor_y = y.max(0).min((rows - 1).max(0));
}
