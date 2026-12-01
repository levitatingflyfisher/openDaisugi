//! Unit tests for the December Calm TUI: model, rendering, double-buffered
//! diffing, palette, inline approvals, slash commands, rail tree, recent,
//! facts, chat, journal, mouse, and stackline.

use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::mpsc;

use serde_json::{json, Value};

use crate::attach::{Frame, Screen};
use crate::textwidth;
use crate::tiles::{Layout, Tiles};

use super::chat::{chat_lines, decode_chat, last_reply, ChatMsg};
use super::facts::{decode_facts, facts_line, warden_hint_shown};
use super::keys::{hit_row, hit_tile, on_tiles, parse_sgr, table, Click, Key};
use super::model::{
    group, line_for, loop_done, model_done, move_line, normal_tier, restart_line, route_done,
    started_line, stop_question, Model, Obj, Row, BLOCKED_BY_WARDEN, BLOCKED_OWN_QUESTION,
    TIER_UNDOABLE, TRUST_LINE,
};
use super::palette::{fuzzy_score, open_palette, PaletteMode};
use super::prompt::{
    parse_slash_command, read_floor_state, write_floor_state, FLOOR_FILE, LAYOUT_NEEDS_MESSAGE,
};
use super::render::{
    age_text, footer_lines, render, sidebar_visible, strip_sgr, SIDEBAR_COLS, SGR_AMBER,
    SGR_AMBER_BADGE, SGR_BLUE, SGR_FAINT, SGR_GREEN, SGR_RESET,
};
use super::run::{floor_note, FrameWriter, Floor, Options, SYNC_BEGIN, SYNC_END};
use super::stackline::stack_text;
use super::tree::{decode_tasks, render_tree};

fn o(v: Value) -> Obj {
    v.as_object().cloned().expect("json object")
}

fn list(v: Value) -> Vec<Obj> {
    v.as_array()
        .expect("json array")
        .iter()
        .map(|x| o(x.clone()))
        .collect()
}

fn row(id: &str, state: &str) -> Row {
    Row {
        id: id.into(),
        state: state.into(),
        ..Default::default()
    }
}

fn scratch(tag: &str) -> PathBuf {
    let base = std::env::var("TMPDIR").unwrap_or_else(|_| "/tmp".into());
    static NEXT: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
    let n = NEXT.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    let d = PathBuf::from(base).join(format!("cop-tuitest-{tag}-{}-{n}", std::process::id()));
    std::fs::create_dir_all(&d).unwrap();
    d
}

fn test_floor(m: Model, cols: i64) -> Floor<'static> {
    let (a, _b) = std::os::unix::net::UnixStream::pair().unwrap();
    let (_ktx, krx) = mpsc::channel::<Option<u8>>();
    let krx: &'static mpsc::Receiver<Option<u8>> = Box::leak(Box::new(krx));
    let (_ltx, lrx) = mpsc::channel();
    let (atx, arx) = mpsc::channel();
    Floor {
        o: Options {
            socket: PathBuf::new(),
            size: Box::new(move || (cols, 24)),
            cwd: String::new(),
            default: "claude".into(),
            data_dir: String::new(),
            leave: 0x1d,
            views: vec![],
            web_url: String::new(),
            talk: 0,
            out: Box::new(Vec::<u8>::new()),
            tty: false,
        },
        m,
        fw: FrameWriter::new(),
        keys: krx,
        lines: lrx,
        conn: a,
        detaching: Default::default(),
        sizes: HashMap::new(),
        sizing: Default::default(),
        kr: None,
        hold_at: None,
        text_q: Vec::new(),
        text_busy: false,
        async_tx: atx,
        async_rx: arx,
        refresh_tx: None,
        ended_due: false,
        ended_read: None,
        replay: Default::default(),
        pause_until: None,
        pause_at: None,
        dirty: false,
        sp: Default::default(),
        rec: None,
        rec_for: String::new(),
        rec_to: None,
        checking: false,
        watching: false,
        keys_to_talk: None,
        await_device: false,
        hearing: 0,
        utf8_pending: Vec::new(),
        act: Default::default(),
    }
}

fn plain(lines: &[String]) -> String {
    lines
        .iter()
        .map(|l| strip_sgr(l))
        .collect::<Vec<_>>()
        .join("\n")
}

// --- Model tests ---

#[test]
fn rows_group_by_whether_you_are_needed() {
    let rows = vec![
        row("a", "working"),
        Row {
            id: "b".into(),
            state: "blocked".into(),
            age: 120.0,
            ..Default::default()
        },
        row("c", "done"),
        Row {
            id: "d".into(),
            state: "blocked".into(),
            age: 30.0,
            ..Default::default()
        },
    ];
    let secs = group(&rows);
    assert_eq!(secs[0].title, "NEEDS YOU");
    assert_eq!(secs[0].rows[0].id, "b");
    assert_eq!(secs[0].rows[1].id, "d");
    assert_eq!(secs[1].title, "WORKING");
    assert_eq!(secs[2].title, "DONE");
}

#[test]
fn group_always_returns_three_sections_in_order() {
    let secs = group(&[]);
    assert_eq!(secs.len(), 3);
    let want = ["NEEDS YOU", "WORKING", "DONE"];
    for (i, s) in secs.iter().enumerate() {
        assert_eq!(s.title, want[i]);
        assert!(s.rows.is_empty());
    }
}

#[test]
fn idle_and_unknown_rows_are_working_and_equal_ages_sort_by_id() {
    let secs = group(&[row("b", "idle"), row("a", "unknown")]);
    assert_eq!(secs[1].rows.len(), 2);
    assert_eq!(secs[1].rows[0].id, "a");
    assert_eq!(secs[1].rows[1].id, "b");
}

#[test]
fn need_you_follows_the_list_and_closed_row_is_dropped() {
    let mut m = Model::default();
    m.apply(
        &list(json!([
            {"id": "a", "state": "done", "closed": true},
            {"id": "b", "state": "blocked", "closed": false},
            {"id": "c", "state": "working"}
        ])),
        0.0,
    );
    assert_eq!(m.rows.len(), 2);
    assert_eq!(m.rows[0].id, "b");
    assert_eq!(m.need_you, 1);
}

#[test]
fn apply_copies_list_fields_and_ask_prefix() {
    let mut m = Model::default();
    m.apply(
        &list(json!([
            {
                "id": "a", "label": "gear-refactor", "cwd": "/work/warden",
                "harness": "claude", "state": "blocked", "source": "warden",
                "detail": "ignored", "ts": 100.0,
                "ask": {"id": "k1", "tool": "git", "summary": "push --force", "tier": "undoable"}
            },
            {
                "id": "b", "state": "idle", "source": null
            }
        ])),
        160.0,
    );
    let a = &m.rows[0];
    assert_eq!(a.label, "gear-refactor");
    assert_eq!(a.worktree, "/work/warden");
    assert_eq!(a.harness, "claude");
    assert_eq!(a.source, "warden");
    assert_eq!(a.line, "git: push --force");
    assert_eq!(a.age, 60.0);
    assert!(a.ask.is_some());
    assert_eq!(m.rows[1].source, "");
}

#[test]
fn apply_clears_inline_approval_when_conversation_leaves() {
    let mut m = Model::default();
    m.apply(
        &list(json!([
            {"id": "a", "state": "blocked", "ask": {"id": "k1", "tool": "bash", "summary": "rm -rf"}},
            {"id": "b", "state": "working"}
        ])),
        0.0,
    );
    m.select_conversation("a");
    assert_eq!(m.inline_approval.as_ref().unwrap().pane, "a");
    m.apply(&list(json!([{"id": "b", "state": "working"}])), 0.0);
    assert!(m.inline_approval.is_none());
}

#[test]
fn event_on_known_pane_updates_state_and_inline_approval() {
    let mut m = Model::default();
    m.apply(&list(json!([{"id": "a", "state": "working", "ts": 10.0}])), 70.0);
    m.select_conversation("a");
    m.event(&o(json!({
        "event": "state", "pane": "a", "state": "blocked", "source": "warden",
        "detail": "", "ask": {"id": "k1", "tool": "Bash", "summary": "ls"}
    })));
    assert_eq!(m.rows[0].state, "blocked");
    assert_eq!(m.rows[0].line, "Bash: ls");
    assert_eq!(m.need_you, 1);
    assert!(m.inline_approval.is_some());
    m.event(&o(json!({"event": "state", "pane": "zzz", "state": "done"})));
    assert_eq!(m.rows.len(), 1);
}

#[test]
fn next_need_cycles_through_asks_then_working() {
    let mut m = Model {
        rows: vec![
            row("w", "working"),
            Row {
                id: "b1".into(),
                state: "blocked".into(),
                age: 60.0,
                ..Default::default()
            },
            Row {
                id: "b2".into(),
                state: "blocked".into(),
                age: 10.0,
                ..Default::default()
            },
        ],
        ..Default::default()
    };
    m.cursor = m.index_of("w", 0);
    m.next_need();
    assert_eq!(m.selected().unwrap().id, "b1");
    m.next_need();
    assert_eq!(m.selected().unwrap().id, "b2");
    m.next_need();
    assert_eq!(m.selected().unwrap().id, "b1");
}

#[test]
fn blocked_with_no_ask_says_who_found_it() {
    let mut m = Model::default();
    m.apply(
        &list(json!([
            {"id": "a", "state": "blocked", "source": "warden"},
            {"id": "b", "state": "blocked", "source": "rules", "detail": "rule=coppice_first_run_trust matched"},
            {"id": "c", "state": "blocked", "source": "rules", "detail": "other"}
        ])),
        0.0,
    );
    assert_eq!(m.rows[0].line, BLOCKED_BY_WARDEN);
    assert_eq!(m.rows[1].line, TRUST_LINE);
    assert!(m.rows[1].trust);
    assert_eq!(m.rows[2].line, BLOCKED_OWN_QUESTION);
}

// --- Idle 0-byte & double-buffered diff tests ---

#[test]
fn idle_tui_emits_zero_bytes_over_60_simulated_seconds() {
    let mut fw = FrameWriter::new();
    let mut m = Model {
        default: "claude".into(),
        tiles: Some(Tiles::new(Layout::One, 1)),
        rows: vec![
            Row {
                id: "c1".into(),
                label: "api-refactor".into(),
                harness: "claude".into(),
                state: "working".into(),
                age: 0.0,
                ..Default::default()
            },
            Row {
                id: "c2".into(),
                label: "docs-pass".into(),
                harness: "sprig".into(),
                state: "idle".into(),
                age: 0.0,
                ..Default::default()
            },
            Row {
                id: "c3".into(),
                label: "unit-tests".into(),
                harness: "opencode".into(),
                state: "done".into(),
                age: 0.0,
                ..Default::default()
            },
        ],
        ..Default::default()
    };
    m.select_conversation("c1");

    let lines = render(&mut m, 120, 30);
    assert!(lines[0].contains(" · all clear"), "{}", lines[0]);
    let first = fw.frame(lines, 120, m.cursor_x, m.cursor_y, m.cursor_hidden);
    assert!(first.is_some());

    for sec in 1..60 {
        for r in &mut m.rows {
            r.age = sec as f64;
        }
        let next = render(&mut m, 120, 30);
        let diff = fw.frame(next, 120, m.cursor_x, m.cursor_y, m.cursor_hidden);
        assert!(
            diff.is_none(),
            "idle TUI emitted bytes at sec {sec}: {diff:?}"
        );
    }
}

#[test]
fn single_row_diff_uses_sync_output_and_zero_leading_clear() {
    let mut fw = FrameWriter::new();
    let base = vec![
        "coppice · api · claude · working · all clear".to_string(),
        "  row-1 unchanged content here".to_string(),
        "  row-2 unchanged content here".to_string(),
        "  row-3 conversation output: initial long line".to_string(),
        "  row-4 unchanged footer line".to_string(),
    ];
    assert!(fw.frame(base.clone(), 80, 2, 3, false).is_some());

    let mut shorter = base.clone();
    shorter[3] = "  row-3 short".to_string();
    let diff = fw.frame(shorter.clone(), 80, 2, 3, false).expect("diff");
    assert!(diff.starts_with(SYNC_BEGIN) && diff.ends_with(SYNC_END));
    assert!(!diff.contains("\x1b[2J"));
    assert!(!diff.contains("\x1b[4;1H\x1b[K"));
    assert!(diff.contains("\x1b[4;1H  row-3 short\x1b[K"));

    let mut longer = shorter;
    longer[3] = "  row-3 now much longer than before".to_string();
    let diff_long = fw.frame(longer, 80, 2, 3, false).expect("diff");
    assert!(!diff_long.contains("\x1b[K"));
    assert!(diff_long.contains("\x1b[4;1H  row-3 now much longer than before"));
}

#[test]
fn age_text_coarse_buckets() {
    let cases = [
        (0.0, "now"),
        (12.0, "now"),
        (59.9, "now"),
        (60.0, "1m"),
        (299.0, "1m"),
        (300.0, "5m"),
        (899.0, "5m"),
        (900.0, "15m"),
        (3599.0, "15m"),
        (3600.0, "1h+"),
        (99999.0, "1h+"),
    ];
    for (age, want) in cases {
        assert_eq!(age_text(age), want, "age={age}");
    }
}

// --- Render tests ---

#[test]
fn render_fits_screen_and_ends_with_one_line_footer() {
    let mut m = Model {
        tiles: Some(Tiles::new(Layout::One, 1)),
        rows: vec![Row {
            id: "a".into(),
            label: "gear-refactor".into(),
            harness: "claude".into(),
            state: "blocked".into(),
            line: "bash: git push --force".into(),
            ..Default::default()
        }],
        need_you: 1,
        ..Default::default()
    };
    m.select_conversation("a");
    let lines = render(&mut m, 80, 12);
    assert_eq!(lines.len(), 12);
    assert!(lines[0].contains("1 needs you"), "{}", lines[0]);
    assert!(strip_sgr(&lines[11]).contains("^Q detach"), "{}", lines[11]);
    for l in &lines {
        assert_eq!(textwidth::width(&strip_sgr(l)), 80, "{l:?}");
    }
}

#[test]
fn every_line_is_exactly_cols_wide_with_wide_glyphs_and_tiny_screens() {
    let mut m = Model {
        tiles: Some(Tiles::new(Layout::One, 1)),
        rows: vec![
            Row {
                id: "a".into(),
                label: "日本語".repeat(20),
                harness: "claude".into(),
                state: "blocked".into(),
                line: "字".repeat(40),
                ..Default::default()
            },
            Row {
                id: "b".into(),
                label: "docs".into(),
                harness: "pi".into(),
                state: "working".into(),
                ..Default::default()
            },
        ],
        need_you: 1,
        message: "hello".into(),
        ..Default::default()
    };
    m.select_conversation("a");
    m.set_draft("a", "check status".into(), 12);
    for cols in [40, 60, 100, 120, 160] {
        let lines = render(&mut m, cols, 14);
        assert_eq!(lines.len(), 14);
        for l in &lines {
            assert_eq!(textwidth::width(&strip_sgr(l)), cols as usize, "{l:?}");
        }
        assert_eq!(footer_lines(&m, cols).len(), 1);
    }
    assert_eq!(render(&mut m, 80, 1).len(), 1);
    assert_eq!(render(&mut m, 80, 0).len(), 0);
}

#[test]
fn states_are_colored_and_reset_and_control_runes_are_stripped() {
    let mut m = Model {
        rows: vec![
            Row {
                id: "a".into(),
                label: "evil\x1b]52;c;aGk=\x07".into(),
                state: "blocked".into(),
                ..Default::default()
            },
            row("b", "working"),
            row("c", "done"),
            row("d", "idle"),
        ],
        ..Default::default()
    };
    m.select_conversation("a");
    let lines = render(&mut m, 120, 14);
    let out = lines.join("\n");
    for code in [SGR_AMBER, SGR_BLUE, SGR_GREEN, SGR_FAINT] {
        assert!(out.contains(code), "missing {code:?}");
    }
    for l in &lines {
        if let Some(idx) = l.rfind("\x1b[") {
            assert!(l[idx..].starts_with(SGR_RESET), "unclosed SGR: {l:?}");
        }
        assert!(!strip_sgr(l).contains('\x1b') && !l.contains('\x07'));
    }
}

#[test]
fn floor_note_joins_fence_and_sandbox_notices() {
    assert_eq!(floor_note(&o(json!({}))), "");
    assert_eq!(floor_note(&o(json!({"unconfined": "A."}))), "A.");
    assert_eq!(floor_note(&o(json!({"unsandboxed": "B."}))), "B.");
    assert_eq!(
        floor_note(&o(json!({"unconfined": "A.", "unsandboxed": "B."}))),
        "A. B."
    );
}

// --- 2-state Calm TUI behavior tests ---

#[test]
fn calm_tui_sidebar_approval_drafts_palette_raw_and_smart_ctrl_c() {
    let mut m = Model {
        default: "claude".into(),
        tiles: Some(Tiles::new(Layout::One, 1)),
        rows: vec![
            Row {
                id: "c1".into(),
                label: "backend".into(),
                harness: "claude".into(),
                state: "blocked".into(),
                line: "bash: git push --force".into(),
                ask: Some(o(json!({
                    "id": "ask-1", "tool": "bash", "summary": "git push --force",
                    "scope": "repo", "reason": "destructive push", "tier": TIER_UNDOABLE
                }))),
                ..Default::default()
            },
            Row {
                id: "c2".into(),
                label: "frontend".into(),
                harness: "sprig".into(),
                state: "idle".into(),
                ..Default::default()
            },
        ],
        need_you: 1,
        ..Default::default()
    };
    m.select_conversation("c1");

    render(&mut m, 120, 24);
    assert_eq!(m.rail_w, SIDEBAR_COLS);
    assert!(sidebar_visible(&m, 120));
    render(&mut m, 100, 24);
    assert_eq!(m.rail_w, 0);
    assert!(!sidebar_visible(&m, 100));

    let mut f = test_floor(m, 100);

    // ctrl-b toggles sidebar open at 100 cols.
    assert!(!f.handle(Key::Byte(0x02)).unwrap());
    render(&mut f.m, 100, 24);
    assert_eq!(f.m.rail_w, SIDEBAR_COLS);

    // Inline approval card: plain Enter NEVER approves.
    let lines = render(&mut f.m, 120, 24);
    let joined = plain(&lines);
    assert!(joined.contains("APPROVAL NEEDED") && joined.contains("^Y allow once"));
    assert!(!f.handle(Key::Byte(b'\r')).unwrap());
    assert!(f.m.inline_approval.is_some());
    assert!(f.m.message.contains("Enter never approves"));

    // Per-conversation drafts preserved across alt-2 and alt-1.
    f.headless_insert("c1", "check tests");
    assert!(!f.handle(Key::AltNum(b'2')).unwrap());
    assert_eq!(f.m.active_conversation(), "c2");
    assert_eq!(f.m.draft("c2").0, "");
    assert!(!f.handle(Key::AltNum(b'1')).unwrap());
    assert_eq!(f.m.draft("c1").0, "check tests");

    // ctrl-k opens Palette, fuzzy filters, Esc always closes.
    assert!(!f.handle(Key::Byte(0x0b)).unwrap());
    assert!(f.m.palette.is_some());
    for ch in "front".bytes() {
        assert!(!f.handle(Key::Byte(ch)).unwrap());
    }
    let sel = f.m.palette.as_ref().unwrap().selected().unwrap();
    assert_eq!(sel.id, "c2");
    assert!(!f.handle(Key::Esc).unwrap());
    assert!(f.m.palette.is_none());

    // Opt-in Raw Terminal (ctrl-t) shows amber footer badge; exit_raw_terminal returns.
    assert!(!f.handle(Key::Byte(0x14)).unwrap());
    assert!(f.m.raw_pty);
    let raw_lines = render(&mut f.m, 120, 24);
    let last = raw_lines.last().unwrap();
    assert!(last.contains(SGR_AMBER_BADGE));
    assert!(strip_sgr(last).contains("RAW TERMINAL   ctrl-] return to coppice"));
    f.exit_raw_terminal();
    assert!(!f.m.raw_pty);

    // Smart ctrl-c: clears draft -> arms detach -> detaches.
    f.m.select_conversation("c2");
    f.headless_insert("c2", "unsent");
    assert!(!f.handle(Key::Byte(0x03)).unwrap());
    assert_eq!(f.m.draft("c2").0, "");
    assert!(!f.handle(Key::Byte(0x03)).unwrap());
    assert!(f.m.detach_armed);
    assert!(f.handle(Key::Byte(0x03)).unwrap());
}

#[test]
fn select_initial_focuses_needs_you_without_raw_terminal_lock() {
    let m = Model {
        rows: vec![
            Row {
                id: "w".into(),
                label: "work".into(),
                state: "working".into(),
                age: 1.0,
                ..Default::default()
            },
            Row {
                id: "b".into(),
                label: "blocked".into(),
                state: "blocked".into(),
                age: 2.0,
                ..Default::default()
            },
            Row {
                id: "i".into(),
                label: "idle".into(),
                state: "idle".into(),
                age: 3.0,
                ..Default::default()
            },
        ],
        tiles: Some(Tiles::new(Layout::One, 1)),
        ..Default::default()
    };
    let mut f = test_floor(m, 140);
    f.select_initial();
    assert_eq!(f.m.active_id, "b");
    assert!(!f.m.raw_pty);
    assert_eq!(f.m.tiles.as_ref().unwrap().shown(1), vec!["b"]);
}

#[test]
fn cursor_sits_in_composer_by_default_and_in_screen_during_raw_pty() {
    let mut m = Model {
        rows: vec![row("a", "working")],
        tiles: Some(Tiles::new(Layout::One, 1)),
        ..Default::default()
    };
    m.select_conversation("a");
    render(&mut m, 140, 30);
    assert_eq!(m.cursor_y, 28);

    m.raw_pty = true;
    m.typing = "a".into();
    let mut sc = Screen::new(10, 5);
    sc.apply(&Frame {
        cols: 10,
        rows: 5,
        cursor: [3, 2],
        rows_changed: vec![],
    });
    m.screens.insert("a".into(), sc);
    render(&mut m, 140, 30);
    assert_eq!(m.cursor_x, m.tile_x[0] + 3);
    assert_eq!(m.cursor_y, m.header_y + 1 + 2);
}

// --- Slash commands & floor.json ---

#[test]
fn parse_slash_command_only_matches_leading_slash() {
    assert_eq!(
        parse_slash_command("/split"),
        Some(("split".into(), vec![]))
    );
    assert_eq!(
        parse_slash_command("  /rename my api  "),
        Some(("rename".into(), vec!["my".into(), "api".into()]))
    );
    for line in ["claude", "list", "close docs", "open claude", "swap 1 2", "tree", ""] {
        assert!(parse_slash_command(line).is_none(), "{line:?}");
    }
}

#[test]
fn default_floor_state_is_one_unlocked_and_split_persists() {
    let dir = scratch("floorstate");
    let d = dir.display().to_string();
    assert_eq!(read_floor_state(&d), (Layout::One, false));
    std::fs::write(dir.join(FLOOR_FILE), "not json").unwrap();
    assert_eq!(read_floor_state(&d), (Layout::One, false));
    std::fs::write(dir.join(FLOOR_FILE), r#"{"layout":"grid","locked":true}"#).unwrap();
    assert_eq!(read_floor_state(&d), (Layout::One, true));
    assert_eq!(read_floor_state(""), (Layout::One, false));

    write_floor_state(&d, Layout::Focus, false).unwrap();
    assert_eq!(read_floor_state(&d), (Layout::Focus, false));

    let m = Model {
        rows: vec![row("a", "working"), row("b", "working")],
        tiles: Some(Tiles::new(Layout::One, 1)),
        ..Default::default()
    };
    let mut f = test_floor(m, 200);
    f.o.data_dir = d.clone();
    f.set_layout(&["grid".into()]).unwrap();
    assert_eq!(f.m.message, LAYOUT_NEEDS_MESSAGE);
    f.set_layout(&["focus".into()]).unwrap();
    assert_eq!(f.m.tiles.as_ref().unwrap().layout, Layout::Focus);
    assert_eq!(read_floor_state(&d), (Layout::Focus, false));
    let _ = std::fs::remove_dir_all(&dir);
}

// --- Palette, mouse, chat, facts, stackline, tree, helpers ---

#[test]
fn palette_fuzzy_score_and_overlay_render() {
    assert!(fuzzy_score("api", "api-refactor").unwrap() > fuzzy_score("api", "x-api").unwrap());
    assert!(fuzzy_score("xyz", "backend").is_none());

    let mut m = Model {
        rows: vec![Row {
            id: "c1".into(),
            label: "api".into(),
            harness: "claude".into(),
            state: "working".into(),
            ..Default::default()
        }],
        ..Default::default()
    };
    m.select_conversation("c1");
    let mut p = open_palette(&mut m);
    assert_eq!(p.mode, PaletteMode::Main);
    assert!(!p.filtered.is_empty());
    p.query = "split".into();
    p.refilter();
    assert_eq!(p.selected().unwrap().id, "split");
    m.palette = Some(p);
    let lines = render(&mut m, 100, 24);
    assert!(plain(&lines).contains("Switch conversation or run command"));
    for l in &lines {
        assert_eq!(textwidth::width(&strip_sgr(l)), 100);
    }
}

#[test]
fn mouse_parse_sgr_and_hit_helpers() {
    let c = parse_sgr(b"\x1b[<0;12;5M").unwrap();
    assert_eq!(
        c,
        Click {
            button: 0,
            x: 12,
            y: 5,
            release: false
        }
    );
    assert!(parse_sgr(b"\x1b[<0;12;5m").unwrap().release);
    assert!(parse_sgr(b"bad").is_none());

    let mut m = Model {
        rows: vec![row("a", "working")],
        tiles: Some(Tiles::new(Layout::One, 1)),
        ..Default::default()
    };
    m.select_conversation("a");
    render(&mut m, 120, 20);
    assert!(hit_row(&m, 1).is_none());
    assert!(on_tiles(&m, 2));
    assert_eq!(hit_tile(&m, 40), Some(0));
}

#[test]
fn chat_facts_stackline_and_helper_formatters() {
    let msgs = decode_chat(&o(json!({
        "messages": [
            {"id": "1", "role": "owner", "text": "hi"},
            {"id": "2", "role": "agent", "text": "hello"},
            {"id": "3", "role": "work", "tool": "Read"}
        ]
    })));
    assert_eq!(last_reply(&msgs), "2");
    let mut m = Model {
        chat: msgs,
        ..Default::default()
    };
    let rendered = chat_lines(&m, 40, 10);
    assert!(plain(&rendered).contains("steward hello"));
    m.chat = vec![ChatMsg::default()];
    assert!(!chat_lines(&m, 40, 10).is_empty());

    let fa = decode_facts(&o(json!({
        "daisugi": {"enforcing": 0, "watching": 0, "off": 0, "installed": false},
        "steward": {"pane": "w1:p1", "state": "idle"}
    })))
    .unwrap();
    assert!(warden_hint_shown(&Some(fa.clone())));
    m.facts = Some(fa);
    assert!(!facts_line(&m).is_empty());

    let st = stack_text(&o(json!({
        "stack": {"loop": "claude", "model": "sonnet", "route": "direct"},
        "tokens": {"in": 1200, "out": 300}
    })));
    assert!(st.contains("sonnet"));

    let tasks = decode_tasks(&list(json!([
        {"id": "t1", "label": "ship", "worktree": "/tmp/a"}
    ])));
    assert!(!render_tree(&tasks, &[], 60).is_empty());

    assert_eq!(normal_tier("undoable"), TIER_UNDOABLE);
    assert_eq!(normal_tier("anything"), "permanent");
    assert_eq!(line_for("d", None), "d");
    assert!(restart_line(1).contains("1 agent"));
    assert!(started_line(&o(json!({"label": "a", "cwd": "/tmp"})), "").contains("Started a"));
    assert!(stop_question("x").contains("Stop x?"));
    assert!(model_done("a", "m", "queued").contains("next idle prompt"));
    assert!(route_done("a", "direct").contains("direct"));
    assert!(loop_done("a", "codex", "queued").contains("codex"));
    assert!(move_line(&o(json!({"tokens": 1200.0})), "codex").contains("1.2k"));
    assert_eq!(table().len(), 6);
}
