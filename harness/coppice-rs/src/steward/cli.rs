//! `coppice steward`: read the steward's chat. It never takes the chat's
//! lock and writes nothing but import.json (import). The twin of Go's internal/steward cli.go.

use std::io::Write;
use std::path::{Path, PathBuf};

use super::chat::{flat, Chat, Message};
use super::order::parse_name;

/// The help for coppice steward.
pub const USAGE: &str = concat!("coppice steward: read the steward's Pando R2 log. Only import changes anything.

  coppice steward log [--day YYYY-MM-DD] [--json]   the messages, one per line
  coppice steward view                              the view of the store
  coppice steward zoom ID+N [--offset B] [--size B] open a node; N=1 is the message;
                                                    a long node comes in pages
  coppice steward date ID                           when message ID was logged
  coppice steward import [--from claude|codex|all] [--since DATE] [--tools]
                         [--dry-run | --pause | --resume | --status [--json]]
                                                    bring old Claude Code and Codex chats
                                                    into the steward, only if you ask;
                                                    --dry-run counts them and changes nothing;
                                                    it queues them, and daisugi pando follow
                                                    logs the queue

  --data-dir DIR   the steward dir itself. Without it, coppice --data-dir X
                   reads X/", super::steward_dir!(), " (for coppice's default data dir, the
                   steward dir beside it, as below); with neither, $OPENDAISUGI_HOME/", super::steward_dir!(), ",
                   else $XDG_DATA_HOME/opendaisugi/", super::steward_dir!(), " when it is set
                   (an old ~/.opendaisugi/coppice that holds data keeps
                   ~/.opendaisugi/", super::steward_dir!(), "), else ~/.opendaisugi/", super::steward_dir!(), ".");

/// Runs coppice steward with the words after "steward". coppice_data_dir
/// is coppice's own --data-dir, or None. It returns the exit code: 0 done,
/// 1 a user error.
pub fn main(
    argv: &[String],
    coppice_data_dir: Option<&Path>,
    out: &mut dyn Write,
    errw: &mut dyn Write,
) -> i32 {
    let (mut dir, mut day, mut as_json) = (String::new(), String::new(), false);
    let mut store = pando::store::DEFAULT_STORE.to_string();
    let mut imp = super::import::ImportFlags::new();
    let mut words: Vec<String> = Vec::new();
    let (mut offset, mut size) = (0i64, 0i64);
    let mut k = 0;
    while k < argv.len() {
        let a = argv[k].as_str();
        match a {
            "--offset" | "--size" => {
                if k + 1 >= argv.len() {
                    let _ = writeln!(errw, "{a} needs a value");
                    return 1;
                }
                match super::order::go_parse_int(&argv[k + 1]).filter(|v| *v >= 0) {
                    Some(v) => {
                        if a == "--offset" {
                            offset = v;
                        } else {
                            size = v;
                        }
                    }
                    None => {
                        let _ = writeln!(
                            errw,
                            "{a} needs a number of bytes, not {}",
                            crate::sys::go_quote(&argv[k + 1])
                        );
                        return 1;
                    }
                }
                k += 1;
            }
            "--store" => {
                if k + 1 >= argv.len() {
                    let _ = writeln!(errw, "{a} needs a value");
                    return 1;
                }
                store = argv[k + 1].clone();
                k += 1;
            }
            "--data-dir" | "--day" => {
                if k + 1 >= argv.len() {
                    let _ = writeln!(errw, "{a} needs a value");
                    return 1;
                }
                if a == "--data-dir" {
                    dir = argv[k + 1].clone();
                } else {
                    day = argv[k + 1].clone();
                }
                k += 1;
            }
            "--json" => as_json = true,
            "--from" | "--since" => {
                if k + 1 >= argv.len() {
                    let _ = writeln!(errw, "{a} needs a value");
                    return 1;
                }
                if a == "--from" {
                    imp.from = argv[k + 1].clone();
                } else {
                    imp.since = argv[k + 1].clone();
                }
                k += 1;
            }
            "--dry-run" | "--pause" | "--resume" | "--status" | "--tools" => imp.set(a),
            "--help" | "-h" => {
                let _ = writeln!(out, "{USAGE}");
                return 0;
            }
            _ => {
                if a.starts_with("--") {
                    let _ = writeln!(errw, "unknown option {}\n{USAGE}", crate::sys::go_quote(a));
                    return 1;
                }
                words.push(a.to_string());
            }
        }
        k += 1;
    }
    if words.is_empty() {
        let _ = writeln!(errw, "{USAGE}");
        return 1;
    }
    // --data-dir names the store's dir itself. Without it the chat is in
    // the store pando/<store> (ADR-0023).
    let mut sdir = PathBuf::from(&dir);
    let (verb, args) = (words[0].as_str(), &words[1..]);
    if sdir.as_os_str().is_empty() {
        let root = match coppice_data_dir.filter(|d| !d.as_os_str().is_empty()) {
            Some(d) => super::store_root(d),
            None => crate::datahome::default(),
        };
        match pando::store::store_dir(&root, &store) {
            Ok(d) => sdir = d,
            Err(e) => {
                let _ = writeln!(errw, "{e}");
                return 1;
            }
        }
    }
    let want = match verb {
        "log" | "view" | "import" => 0,
        "zoom" | "date" => 1,
        _ => {
            let _ = writeln!(
                errw,
                "unknown steward command {}\n{USAGE}",
                crate::sys::go_quote(verb)
            );
            return 1;
        }
    };
    if args.len() != want {
        let _ = writeln!(errw, "steward {verb} takes {want} argument(s)\n{USAGE}");
        return 1;
    }
    if verb == "import" {
        // The sessions of coppice's own are never imported (FM-R-78).
        let cd = coppice_data_dir.unwrap_or(Path::new(""));
        imp.skip = vec![
            cd.to_string_lossy().into_owned(),
            super::log_dir(cd).to_string_lossy().into_owned(),
        ];
        return super::import::run_import(&sdir, &imp, as_json, out, errw);
    }
    let c = match Chat::open_read_only(&sdir) {
        Ok(c) => c,
        Err(e) => {
            let _ = writeln!(errw, "no steward chat at {}: {e}", sdir.display());
            return 1;
        }
    };
    if !c.notice().is_empty() {
        let _ = writeln!(errw, "note: {}", c.notice());
    }
    match verb {
        "log" => {
            let msgs: Vec<Message> = if !day.is_empty() {
                match c.day(&day) {
                    Ok(m) => m,
                    Err(e) => {
                        let _ = writeln!(errw, "{e}");
                        return 1;
                    }
                }
            } else {
                let mut all = Vec::new();
                for i in 0..c.count() {
                    match c.message(i) {
                        Ok(m) => all.push(m),
                        Err(e) => {
                            let _ = writeln!(errw, "{e}");
                            return 1;
                        }
                    }
                }
                all
            };
            for m in msgs {
                if as_json {
                    let _ = out.write_all(m.encode().as_bytes());
                    continue;
                }
                let _ = writeln!(out, "{} {} {}|{}", m.i, m.date, m.kind, flat(&m.text));
            }
        }
        "view" => {
            let _ = write!(out, "{}", c.render());
        }
        "zoom" => {
            let mut s = args[0].clone();
            if !s.contains('+') {
                s.push_str("+1");
            }
            let node = match parse_name(&s) {
                Ok(n) => n,
                Err(e) => {
                    let _ = writeln!(errw, "{e}.{}", c.root_hint());
                    return 1;
                }
            };
            match c.zoom_page(node.first(), node.count(), offset, size) {
                Ok(text) => {
                    let _ = write!(out, "{text}");
                    if !text.ends_with('\n') {
                        let _ = writeln!(out);
                    }
                }
                Err(e) => {
                    let _ = writeln!(errw, "{e}");
                    return 1;
                }
            }
        }
        "date" => {
            let Some(i) = super::order::go_parse_int(&args[0]) else {
                let _ = writeln!(
                    errw,
                    "date needs a message id, not {}",
                    crate::sys::go_quote(&args[0])
                );
                return 1;
            };
            match c.date(i) {
                Ok(d) => {
                    let _ = writeln!(out, "{d}");
                }
                Err(e) => {
                    let _ = writeln!(errw, "{e}");
                    return 1;
                }
            }
        }
        _ => {}
    }
    0
}
