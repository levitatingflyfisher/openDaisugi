//! The 2-state Calm TUI keymap, one table that also prints the footer;
//! the decoder that turns bytes into keystrokes; and mouse reports.

use std::time::Duration;

use super::model::{Model, Row};
use super::speak::{parse_kitty_csi, KittyKey};

/// One global binding in the 2-state Calm TUI keymap.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
#[allow(dead_code)]
pub enum Action {
    Palette,
    Sidebar,
    New,
    Approvals,
    ApproveOnce,
    Deny,
    RawTerminal,
    Detach,
    Redraw,
    QuickSwitch,
    Interrupt,
    Up,
    None,
}

/// One key in the 1-line scaffolding footer.
#[derive(Clone, Debug)]
#[allow(dead_code)]
pub struct Binding {
    pub keys: &'static str,
    pub action: Action,
    pub help: &'static str,
}

/// Primary Conversation Focus bindings shown in the 1-line scaffolding footer.
#[allow(dead_code)]
pub fn table() -> Vec<Binding> {
    let b = |keys, action, help| Binding { keys, action, help };
    vec![
        b("^K", Action::Palette, "switch/cmd"),
        b("^B", Action::Sidebar, "list"),
        b("^N", Action::New, "new"),
        b("^G", Action::Approvals, "approvals"),
        b("^T", Action::RawTerminal, "raw terminal"),
        b("^Q", Action::Detach, "detach"),
    ]
}

/// Canonical 1-line footer string for Conversation Focus.
#[allow(dead_code)]
pub fn keys_text() -> String {
    join_keys(&table())
}

/// Prints bindings with generous spacing matching the 1-line scaffolding footer.
#[allow(dead_code)]
pub fn join_keys(t: &[Binding]) -> String {
    t.iter()
        .map(|b| format!("{} {}", b.keys, b.help))
        .collect::<Vec<_>>()
        .join("   ")
}

/// One decoded keystroke.
#[derive(Clone, Debug, PartialEq)]
pub enum Key {
    Byte(u8),
    Up,
    Down,
    Esc,
    ShiftTab,
    Mouse(Click),
    /// A CSI u report.
    Kitty(KittyKey),
    /// The terminal's answer to the device query CSI c.
    Device,
    Left,
    Right,
    /// alt-1..9 quick conversation switch.
    AltNum(u8),
}

/// Maps a decoded keystroke in Conversation Focus to a global Action.
/// Printable characters always return Action::None so they go directly into
/// the active conversation composer (zero single-letter rail traps).
pub fn bind(k: &Key) -> Action {
    match k {
        Key::Esc => Action::Up,
        Key::AltNum(_) => Action::QuickSwitch,
        Key::ShiftTab => Action::Approvals,
        Key::Byte(b) => match *b {
            0x0b => Action::Palette,     // ctrl-k
            0x02 => Action::Sidebar,     // ctrl-b
            0x0e => Action::New,         // ctrl-n
            0x07 => Action::Approvals,   // ctrl-g
            0x19 => Action::ApproveOnce, // ctrl-y
            0x14 => Action::RawTerminal, // ctrl-t
            0x11 => Action::Detach,      // ctrl-q
            0x0c => Action::Redraw,      // ctrl-l
            0x03 => Action::Interrupt,   // ctrl-c
            _ => Action::None,
        },
        _ => Action::None,
    }
}

/// True for a live agent row a warden hook reports a mode for.
#[allow(dead_code)]
pub fn mode_settable(r: &Row) -> bool {
    r.parent.is_empty() && (r.mode == "enforcing" || r.marker == "watching")
}

/// One mouse report in SGR 1006 form.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Click {
    pub button: i64,
    pub x: i64,
    pub y: i64,
    pub release: bool,
}

pub const SGR_MOUSE_PREFIX: &[u8] = b"\x1b[<";

/// Parses one SGR 1006 mouse report.
pub fn parse_sgr(b: &[u8]) -> Option<Click> {
    if !b.starts_with(SGR_MOUSE_PREFIX) || b.len() < SGR_MOUSE_PREFIX.len() + 1 {
        return None;
    }
    let fin = b[b.len() - 1];
    if fin != b'M' && fin != b'm' {
        return None;
    }
    let body = &b[SGR_MOUSE_PREFIX.len()..b.len() - 1];
    let parts: Vec<&[u8]> = body.split(|c| *c == b';').collect();
    if parts.len() != 3 {
        return None;
    }
    let mut nums = [0i64; 3];
    for (i, p) in parts.iter().enumerate() {
        let n = go_atoi(p)?;
        if n < 0 {
            return None;
        }
        nums[i] = n;
    }
    Some(Click {
        button: nums[0],
        x: nums[1],
        y: nums[2],
        release: fin == b'm',
    })
}

/// Go's strconv.Atoi on bytes: an optional sign, then decimal digits,
/// within 64 bits.
pub fn go_atoi(p: &[u8]) -> Option<i64> {
    let s = std::str::from_utf8(p).ok()?;
    let digits = s.strip_prefix(['+', '-']).unwrap_or(s);
    if digits.is_empty() || !digits.bytes().all(|c| c.is_ascii_digit()) {
        return None;
    }
    s.parse::<i64>().ok()
}

/// The cursor-order index of the roster row drawn on screen row y.
pub fn hit_row(m: &Model, y: i64) -> Option<i64> {
    if y < 1 || y > m.row_at.len() as i64 || m.row_at[(y - 1) as usize] < 0 {
        return None;
    }
    Some(m.row_at[(y - 1) as usize])
}

/// The shown slot drawn under screen column x.
pub fn hit_tile(m: &Model, x: i64) -> Option<i64> {
    if x < 1 || x > m.tile_at.len() as i64 || m.tile_at[(x - 1) as usize] < 0 {
        return None;
    }
    Some(m.tile_at[(x - 1) as usize])
}

/// Whether the tiles are drawn on screen row y.
pub fn on_tiles(m: &Model, y: i64) -> bool {
    y >= 1 && y <= m.tile_y.len() as i64 && m.tile_y[(y - 1) as usize]
}

/// How long a bare ESC waits for the rest of a sequence.
pub const ESC_WAIT: Duration = Duration::from_millis(50);
/// The most bytes a mouse report may take.
pub const MOUSE_SEQ_MAX: usize = 32;

/// The next key byte within a wait: Some(Some(b)) for a byte,
/// Some(None) when the keys closed, None when no byte came in time.
pub trait GetByte {
    fn get(&mut self, wait: Duration) -> Option<Option<u8>>;
}

/// Turns the byte b and, for ESC, what follows it into keystrokes. closed
/// is true when the keys closed during the wait.
pub fn read_key_from(get: &mut dyn GetByte, b: u8) -> (Vec<Key>, bool) {
    if b != 0x1b {
        return (vec![Key::Byte(b)], false);
    }
    let c = match get.get(ESC_WAIT) {
        None => return (vec![Key::Esc], false),
        Some(None) => return (vec![Key::Esc], true),
        Some(Some(c)) => c,
    };
    if (b'1'..=b'9').contains(&c) {
        return (vec![Key::AltNum(c)], false);
    }
    if c != b'[' && c != b'O' {
        return (vec![Key::Esc, Key::Byte(c)], false);
    }
    let mut seq = vec![0x1b, c];
    loop {
        let d = match get.get(ESC_WAIT) {
            None => return (vec![], false),
            Some(None) => return (vec![], true),
            Some(Some(d)) => d,
        };
        seq.push(d);
        if seq.len() == 3 && d == b'<' {
            continue;
        }
        if seq.len() >= 3 && &seq[..3] == SGR_MOUSE_PREFIX {
            if seq.len() > MOUSE_SEQ_MAX {
                return (vec![], false);
            }
            if d == b'M' || d == b'm' {
                if let Some(click) = parse_sgr(&seq) {
                    return (vec![Key::Mouse(click)], false);
                }
                return (vec![], false);
            }
            continue;
        }
        if (b'@'..=b'~').contains(&d) {
            match d {
                b'A' => return (vec![Key::Up], false),
                b'B' => return (vec![Key::Down], false),
                b'C' => return (vec![Key::Right], false),
                b'D' => return (vec![Key::Left], false),
                b'Z' => return (vec![Key::ShiftTab], false),
                b'u' => {
                    if let Some(k) = parse_kitty_csi(&seq) {
                        return (vec![Key::Kitty(k)], false);
                    }
                }
                b'c' if seq.len() >= 3 && seq[2] == b'?' => return (vec![Key::Device], false),
                _ => {}
            }
            return (vec![], false);
        }
    }
}

#[cfg(test)]
pub mod tests {
    use super::*;
    use std::collections::VecDeque;

    /// The bytes of a string, then nothing: a getter for tests.
    pub struct Feed(pub VecDeque<u8>);

    impl GetByte for Feed {
        fn get(&mut self, _wait: Duration) -> Option<Option<u8>> {
            self.0.pop_front().map(Some)
        }
    }

    pub fn feed(s: &[u8]) -> Feed {
        Feed(s.iter().copied().collect())
    }

    fn bind_seq(seq: &[u8]) -> Action {
        let mut f = feed(&seq[1..]);
        let (ks, closed) = read_key_from(&mut f, seq[0]);
        assert!(!closed, "{seq:?} closed the keys");
        let mut got = Action::None;
        for k in &ks {
            let a = bind(k);
            if a != Action::None {
                got = a;
            }
        }
        got
    }

    #[test]
    fn calm_tui_keys_map_and_printable_characters_go_to_composer() {
        let cases: &[(&[u8], Action)] = &[
            (b"\x0b", Action::Palette),
            (b"\x02", Action::Sidebar),
            (b"\x0e", Action::New),
            (b"\x07", Action::Approvals),
            (b"\x19", Action::ApproveOnce),
            (b"\x14", Action::RawTerminal),
            (b"\x11", Action::Detach),
            (b"\x0c", Action::Redraw),
            (b"\x03", Action::Interrupt),
            (b"\x1b[Z", Action::Approvals),
            (b"\x1b1", Action::QuickSwitch),
            (b"\x1b9", Action::QuickSwitch),
        ];
        for (seq, want) in cases {
            assert_eq!(bind_seq(seq), *want, "{seq:?}");
        }
        for b in b"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 /?!" {
            assert_eq!(
                bind_seq(&[*b]),
                Action::None,
                "{:?} must go to composer",
                *b as char
            );
        }
        for seq in [&b"\x1b[A"[..], b"\x1b[B", b"\x1b[<0;3;4M"] {
            assert_eq!(bind_seq(seq), Action::None, "{seq:?}");
        }
    }

    #[test]
    fn lone_esc_is_up_after_the_wait() {
        assert_eq!(bind_seq(b"\x1b"), Action::Up);
    }

    #[test]
    fn footer_comes_from_the_table() {
        let f = keys_text();
        for b in table() {
            assert!(f.contains(&format!("{} {}", b.keys, b.help)));
        }
        assert_eq!(table().len(), 6);
        assert!(f.contains("^K switch/cmd") && f.contains("^Q detach"));
    }

    #[test]
    fn every_binding_in_the_table_has_an_action() {
        let mut seen = std::collections::HashSet::new();
        for b in table() {
            assert!(b.action != Action::None && !b.keys.is_empty() && !b.help.is_empty());
            assert!(seen.insert(b.action), "action {:?} bound twice", b.action);
        }
    }
}
