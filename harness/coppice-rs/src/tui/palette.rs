//! The centered ctrl-k fuzzy Palette / Switcher overlay.

use std::path::PathBuf;

use crate::textwidth;
use crate::tiles::Layout;

use super::model::{canonical_state, clamp, Model};
use super::render::{age_text, pad, rail_name, PROMPT_MARK, SGR_ACCENT, SGR_FAINT, SGR_RESET, SGR_REVERSE};

/// Identifies which sub-prompt is open inside the ctrl-k Palette.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum PaletteMode {
    #[default]
    Main,
    Rename,
    Swap,
    Approvals,
    Rooms,
}

/// One selectable entry inside the ctrl-k Palette / Switcher.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PaletteItem {
    /// "conversation" | "recent" | "action" | "approval" | "room"
    pub kind: String,
    /// pane id, action id, or room name
    pub id: String,
    pub title: String,
    pub detail: String,
    pub badge: String,
}

/// State of the centered ctrl-k fuzzy Palette / Switcher.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PaletteView {
    pub mode: PaletteMode,
    pub query: String,
    pub input: String,
    pub target_id: String,
    pub cursor: i64,
    pub all: Vec<PaletteItem>,
    pub filtered: Vec<PaletteItem>,
}

/// Builds a fresh PaletteView populated with all live conversations,
/// recent conversations, and core operator actions.
pub fn open_palette(m: &mut Model) -> PaletteView {
    let mut p = PaletteView {
        mode: PaletteMode::Main,
        ..Default::default()
    };
    p.all = build_palette_items(m);
    p.refilter();
    p
}

fn build_palette_items(m: &mut Model) -> Vec<PaletteItem> {
    let mut items = Vec::new();
    let active_id = m.active_conversation();
    for r in &m.rows {
        if !r.parent.is_empty() {
            continue;
        }
        let title = rail_name(r);
        let detail = [
            r.harness.as_str(),
            canonical_state(&r.state),
            age_text(r.age).as_str(),
        ]
        .join(" · ")
        .trim()
        .to_string();
        let badge = if r.needs_you() {
            "needs you".to_string()
        } else if r.id == active_id {
            "active".to_string()
        } else {
            String::new()
        };
        items.push(PaletteItem {
            kind: "conversation".into(),
            id: r.id.clone(),
            title,
            detail,
            badge,
        });
    }

    let split_detail = if m
        .tiles
        .as_ref()
        .is_some_and(|ts| ts.layout != Layout::One)
    {
        "Return to 1 conversation full viewport"
    } else {
        "Show 2 conversations side by side"
    };
    let approval_badge = if m.need_you > 0 {
        approval_count_badge(m.need_you).trim().to_string()
    } else {
        String::new()
    };

    let actions = [
        ("new", "New conversation", "Start a fresh agent conversation", ""),
        ("rename", "Rename", "Rename the active conversation", ""),
        (
            "approvals",
            "Approvals",
            "Review pending permission requests",
            approval_badge.as_str(),
        ),
        ("rooms", "Rooms", "List local shared rooms", ""),
        ("split", "Split view", split_detail, ""),
        ("journal", "Journal", "Toggle session activity journal", ""),
        (
            "swap",
            "Switch model/route",
            "Change model, route, or harness",
            "",
        ),
        (
            "raw",
            "Raw terminal",
            "Forward raw keystrokes to active PTY (ctrl-t)",
            "",
        ),
    ];
    for (id, title, detail, badge) in actions {
        items.push(PaletteItem {
            kind: "action".into(),
            id: id.into(),
            title: title.into(),
            detail: detail.into(),
            badge: badge.into(),
        });
    }

    for r in m.recent() {
        let title = format!("Resume: {}", m.label_of_ended(&r));
        let detail = format!("{} · ended", r.harness).trim().to_string();
        items.push(PaletteItem {
            kind: "recent".into(),
            id: r.id,
            title,
            detail,
            badge: String::new(),
        });
    }
    items
}

pub fn approval_count_badge(n: i64) -> String {
    if n <= 0 {
        return String::new();
    }
    if n == 1 {
        return "1 pending".into();
    }
    format!("{n} pending")
}

/// Computes a case-insensitive subsequence match score between query and target.
/// Higher scores rank better; returns None when query is not a subsequence.
pub fn fuzzy_score(query: &str, target: &str) -> Option<i64> {
    let q = query.trim().to_lowercase();
    if q.is_empty() {
        return Some(1);
    }
    let t = target.to_lowercase();
    if let Some(idx) = t.find(&q) {
        let mut score = 100 - idx as i64;
        if idx == 0 {
            score += 50;
        }
        return Some(score);
    }
    let qr: Vec<char> = q.chars().collect();
    let tr: Vec<char> = t.chars().collect();
    let mut qi = 0usize;
    let mut score = 0i64;
    let mut consec = 0i64;
    for (ti, &r) in tr.iter().enumerate() {
        if qi < qr.len() && r == qr[qi] {
            score += 10 + consec * 5;
            if ti == 0 || (!tr[ti - 1].is_alphabetic() && !tr[ti - 1].is_numeric()) {
                score += 15;
            }
            consec += 1;
            qi += 1;
        } else {
            consec = 0;
        }
    }
    if qi < qr.len() {
        return None;
    }
    Some(score)
}

impl PaletteView {
    pub fn refilter(&mut self) {
        let mut matches: Vec<(PaletteItem, i64, usize)> = Vec::new();
        for (i, it) in self.all.iter().enumerate() {
            let hay = format!("{} {} {}", it.title, it.detail, it.id);
            if let Some(sc) = fuzzy_score(&self.query, &hay) {
                matches.push((it.clone(), sc, i));
            }
        }
        if !self.query.trim().is_empty() {
            matches.sort_by(|a, b| b.1.cmp(&a.1).then_with(|| a.2.cmp(&b.2)));
        }
        self.filtered = matches.into_iter().map(|(it, _, _)| it).collect();
        self.cursor = clamp(self.cursor, self.filtered.len() as i64);
    }

    pub fn move_by(&mut self, delta: i64) {
        if self.filtered.is_empty() {
            return;
        }
        self.cursor = clamp(self.cursor + delta, self.filtered.len() as i64);
    }

    pub fn selected(&self) -> Option<PaletteItem> {
        if self.filtered.is_empty() || self.cursor < 0 || self.cursor >= self.filtered.len() as i64
        {
            return None;
        }
        Some(self.filtered[self.cursor as usize].clone())
    }
}

pub fn list_local_room_names() -> Vec<String> {
    let mut rooms_root = std::env::var("OPENDAISUGI_ROOMS_DIR")
        .unwrap_or_default()
        .trim()
        .to_string();
    if rooms_root.is_empty() {
        let home = std::env::var("HOME").unwrap_or_default();
        if let Ok(xdg) = std::env::var("DAISUGI_DATA_DIR") {
            let xdg = xdg.trim();
            if !xdg.is_empty() {
                rooms_root = PathBuf::from(xdg).join("rooms").display().to_string();
            }
        }
        if rooms_root.is_empty() {
            if let Ok(oh) = std::env::var("OPENDAISUGI_HOME") {
                let oh = oh.trim();
                if !oh.is_empty() {
                    rooms_root = PathBuf::from(oh).join("rooms").display().to_string();
                }
            }
        }
        if rooms_root.is_empty() && !home.is_empty() {
            rooms_root = PathBuf::from(home)
                .join(".opendaisugi")
                .join("rooms")
                .display()
                .to_string();
        }
    }
    if rooms_root.is_empty() {
        return Vec::new();
    }
    let Ok(entries) = std::fs::read_dir(&rooms_root) else {
        return Vec::new();
    };
    let mut names = Vec::new();
    for e in entries.flatten() {
        if e.file_type().map(|t| t.is_dir()).unwrap_or(false) {
            let name = e.file_name().to_string_lossy().into_owned();
            if PathBuf::from(&rooms_root).join(&name).join("room.json").is_file() {
                names.push(name);
            }
        }
    }
    names.sort();
    names
}

/// Composites the centered bordered Palette box over base screen lines,
/// keeping every output line strictly cols cells wide.
pub fn render_palette_overlay(
    base: Vec<String>,
    p: &PaletteView,
    cols: i64,
    rows: i64,
) -> Vec<String> {
    if cols < 24 || rows < 6 || base.is_empty() {
        return base;
    }
    let mut out = base;
    let mut box_w = (cols - 8).max(36).min(68);
    if box_w > cols - 2 {
        box_w = cols - 2;
    }
    let inner_w = box_w - 2;
    if inner_w < 10 {
        return out;
    }

    let mut box_lines: Vec<String> = Vec::new();
    let title = match p.mode {
        PaletteMode::Main => " Switch conversation or run command ",
        PaletteMode::Rename => " Rename conversation ",
        PaletteMode::Swap => " Switch model / route ",
        PaletteMode::Approvals => " Pending approvals ",
        PaletteMode::Rooms => " Shared rooms ",
    };
    let title_cut = textwidth::truncate(title, inner_w);
    let dashes = (inner_w - textwidth::width(&title_cut) as i64).max(0) as usize;
    box_lines.push(format!(
        "{SGR_ACCENT}┌{title_cut}{}┐{SGR_RESET}",
        "─".repeat(dashes)
    ));

    if p.mode == PaletteMode::Rename || p.mode == PaletteMode::Swap {
        let prompt_label = if p.mode == PaletteMode::Swap {
            "model NAME | route direct|router: "
        } else {
            "New title: "
        };
        let line = pad(
            &textwidth::truncate(&format!(" {prompt_label}{}_", p.input), inner_w),
            inner_w,
        );
        box_lines.push(format!("{SGR_ACCENT}│{SGR_RESET}{line}{SGR_ACCENT}│{SGR_RESET}"));
        let hint = pad(
            &textwidth::truncate(" Enter confirm · Esc cancel", inner_w),
            inner_w,
        );
        box_lines.push(format!(
            "{SGR_ACCENT}│{SGR_RESET}{SGR_FAINT}{hint}{SGR_RESET}{SGR_ACCENT}│{SGR_RESET}"
        ));
    } else {
        let search = if p.query.is_empty() {
            " › Type to filter conversations or commands...".to_string()
        } else {
            format!(" › {}", p.query)
        };
        box_lines.push(format!(
            "{SGR_ACCENT}│{SGR_RESET}{}{SGR_ACCENT}│{SGR_RESET}",
            pad(&textwidth::truncate(&search, inner_w), inner_w)
        ));
        box_lines.push(format!(
            "{SGR_ACCENT}├{}┤{SGR_RESET}",
            "─".repeat(inner_w as usize)
        ));

        let max_visible = (rows - 8).max(3).min(10) as usize;
        let mut start = 0usize;
        if p.cursor >= max_visible as i64 {
            start = (p.cursor as usize) - max_visible + 1;
        }
        if p.filtered.is_empty() {
            let empty = pad(&textwidth::truncate("  No matches", inner_w), inner_w);
            box_lines.push(format!(
                "{SGR_ACCENT}│{SGR_RESET}{SGR_FAINT}{empty}{SGR_RESET}{SGR_ACCENT}│{SGR_RESET}"
            ));
        } else {
            let end = p.filtered.len().min(start + max_visible);
            for i in start..end {
                let it = &p.filtered[i];
                let mark = if i as i64 == p.cursor {
                    PROMPT_MARK
                } else {
                    "  "
                };
                let mut right = if !it.badge.is_empty() {
                    format!(" [{}]", it.badge)
                } else {
                    String::new()
                };
                let mut left = format!("{mark}{}", it.title);
                if !it.detail.is_empty() {
                    left.push_str("  ");
                    left.push_str(&it.detail);
                }
                let mut avail = inner_w - textwidth::width(&right) as i64;
                if avail < 6 {
                    avail = inner_w;
                    right.clear();
                }
                let mut row_text = format!(
                    "{}{right}",
                    pad(&textwidth::truncate(&left, avail), avail)
                );
                row_text = pad(&textwidth::truncate(&row_text, inner_w), inner_w);
                if i as i64 == p.cursor {
                    box_lines.push(format!(
                        "{SGR_ACCENT}│{SGR_RESET}{SGR_REVERSE}{row_text}{SGR_RESET}{SGR_ACCENT}│{SGR_RESET}"
                    ));
                } else {
                    box_lines.push(format!(
                        "{SGR_ACCENT}│{SGR_RESET}{row_text}{SGR_ACCENT}│{SGR_RESET}"
                    ));
                }
            }
        }
    }
    box_lines.push(format!(
        "{SGR_ACCENT}└{}┘{SGR_RESET}",
        "─".repeat(inner_w as usize)
    ));

    let top = ((rows - box_lines.len() as i64) / 2).max(1) as usize;
    let left_pad = ((cols - box_w) / 2).max(0) as usize;
    let right_pad = (cols - left_pad as i64 - box_w).max(0) as usize;
    let lp = " ".repeat(left_pad);
    let rp = " ".repeat(right_pad);
    for (i, line) in box_lines.into_iter().enumerate() {
        let y = top + i;
        if y + 1 < out.len() {
            out[y] = format!("{lp}{line}{rp}");
        }
    }
    out
}
