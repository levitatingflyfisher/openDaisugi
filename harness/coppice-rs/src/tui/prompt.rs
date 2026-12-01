//! Slash commands for the composer and floor.json layout state.

use std::io::Write;
use std::path::Path;

use serde_json::Value;

use crate::tiles::{Layout, ERR_LOCKED};

/// The harness names a slash command or palette action may open.
#[allow(dead_code)]
pub const HARNESSES: &[&str] = &["claude", "codex", "pi", "sprig", "opencode"];

/// The label of the pane started as an agent helper.
#[allow(dead_code)]
pub const STEWARD_LABEL: &str = "steward";

/// The line that promotes an agent pane with its skill page.
#[cfg(test)]
#[allow(dead_code)]
pub const PROMOTION_LINE: &str =
    "Run: coppice skill steward. Follow it. You are the steward of this floor. Say ready.";

/// The promotion line for a task-scoped helper pane.
#[allow(dead_code)]
pub fn task_promotion_line(task: &str) -> String {
    format!(
        "Run: coppice skill steward. Follow it. You are the steward of task {task}. Its panes' asks come to you first. Say ready."
    )
}

pub const LOCKED_MESSAGE: &str = "Layout is locked. Run /unlock first.";
#[allow(dead_code)]
pub const SWAP_NEEDS_MESSAGE: &str = "swap needs two slot numbers, as in /swap 1 2";
pub const LAYOUT_NEEDS_MESSAGE: &str = "layout is one, focus, or all";

/// The file under the data dir that keeps the layout and the lock.
pub const FLOOR_FILE: &str = "floor.json";

/// Reads a layout name.
pub fn parse_layout(name: &str) -> Option<Layout> {
    Layout::parse(name)
}

/// Reads the layout and the lock from floor.json under data_dir.
/// The default layout is Layout::One (1 conversation = 1 full viewport).
/// Splits are strictly opt-in via the ctrl-k palette or /split.
pub fn read_floor_state(data_dir: &str) -> (Layout, bool) {
    if data_dir.is_empty() {
        return (Layout::One, false);
    }
    let Ok(b) = std::fs::read(Path::new(data_dir).join(FLOOR_FILE)) else {
        return (Layout::One, false);
    };
    let Ok(v) = serde_json::from_slice::<Value>(&b) else {
        return (Layout::One, false);
    };
    let (mut layout, mut locked) = (String::new(), false);
    match &v {
        Value::Null => {}
        Value::Object(m) => {
            match m.get("layout") {
                None | Some(Value::Null) => {}
                Some(Value::String(x)) => layout = x.clone(),
                Some(_) => return (Layout::One, false),
            }
            match m.get("locked") {
                None | Some(Value::Null) => {}
                Some(Value::Bool(x)) => locked = *x,
                Some(_) => return (Layout::One, false),
            }
        }
        _ => return (Layout::One, false),
    }
    (parse_layout(&layout).unwrap_or(Layout::One), locked)
}

/// Writes the layout and the lock to floor.json under data_dir, through a
/// temp file renamed into place.
pub fn write_floor_state(data_dir: &str, layout: Layout, locked: bool) -> Result<(), String> {
    if data_dir.is_empty() {
        return Ok(());
    }
    let b = format!("{{\"layout\":\"{}\",\"locked\":{locked}}}", layout.name());
    let dir = Path::new(data_dir);
    let (name, mut f) = create_temp(dir)?;
    if let Err(e) = f.write_all(b.as_bytes()) {
        let _ = std::fs::remove_file(&name);
        return Err(e.to_string());
    }
    drop(f);
    if let Err(e) = std::fs::rename(&name, dir.join(FLOOR_FILE)) {
        let _ = std::fs::remove_file(&name);
        return Err(format!(
            "rename {} {}: {}",
            name.display(),
            dir.join(FLOOR_FILE).display(),
            crate::sys::go_errno_text(&e)
        ));
    }
    Ok(())
}

/// Go's os.CreateTemp(dir, "floor.json.*.tmp"): a new file of mode 0600.
fn create_temp(dir: &Path) -> Result<(std::path::PathBuf, std::fs::File), String> {
    use std::os::unix::fs::OpenOptionsExt;
    let mut last = String::new();
    for _ in 0..10000 {
        let n = crate::web::token::random_bytes(4)
            .map(|b| u32::from_le_bytes([b[0], b[1], b[2], b[3]]))
            .unwrap_or(0);
        let name = dir.join(format!("{FLOOR_FILE}.{n}.tmp"));
        match std::fs::OpenOptions::new()
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&name)
        {
            Ok(f) => return Ok((name, f)),
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(e) => {
                last = crate::sys::go_path_err(
                    "createtemp",
                    &dir.join(format!("{FLOOR_FILE}.*.tmp")),
                    &e,
                );
                break;
            }
        }
    }
    Err(last)
}

/// A refusal from the tiles model as the message line.
pub fn tiles_message(err: Result<(), String>) -> String {
    match err {
        Ok(()) => String::new(),
        Err(e) if e == ERR_LOCKED => LOCKED_MESSAGE.into(),
        Err(e) => e,
    }
}

/// Parses an explicit /command line from the composer.
/// Bare words (without a leading '/') are ALWAYS conversation text, never
/// ambiguously parsed as plumbing commands.
pub fn parse_slash_command(line: &str) -> Option<(String, Vec<String>)> {
    let s = line.trim();
    let rest = s.strip_prefix('/')?;
    let mut fields = rest.split_whitespace();
    let cmd = fields.next()?.to_lowercase();
    let args = fields.map(|x| x.to_string()).collect();
    Some((cmd, args))
}
