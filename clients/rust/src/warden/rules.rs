//! The warden's hard-deny rules: pane_rule.py (no agent answers an ask or
//! reads a coppice secret) and floor_config.py (no agent edits the floor's
//! config or OpenCode's). Each pattern is the oracle's own, run by the port
//! of Python's `re`, so Unicode text reads as it does in Python.

use super::frames::frame;
use super::paths::{
    basename, isabs, join2, normpath, path_join, path_name, path_parent, path_parts, path_str, path_under_or_equal,
};
use super::py::re as pyre;
use super::pyjson::Object;
use super::pystr::py_split;
use super::record::{py_strings, Record};
use super::search::search_paths;
use super::{catch, Runner, R};
use crate::interpreter_parse::shlex_split;

pub const PANE_REFUSAL: &str = "a pane can propose. It cannot allow.";
/// `pane_rule.CHAT_REFUSAL`: the chat verbs read, they do not allow.
pub const CHAT_REFUSAL: &str = "the chat and an agent's messages are the operator's to read.";

/// `pane_rule.json_unescaped`: JSON string escapes decoded once. A
/// \uXXXX that is not a surrogate becomes its character, and a backslash
/// before any other character drops.
pub fn json_unescaped(text: &str) -> String {
    let chars: Vec<char> = text.chars().collect();
    let mut out = String::with_capacity(text.len());
    let mut i = 0;
    while i < chars.len() {
        if chars[i] == '\\' && i + 1 < chars.len() {
            if chars[i + 1] == 'u' && i + 6 <= chars.len() {
                let hex: String = chars[i + 2..i + 6].iter().collect();
                if hex.chars().all(|c| c.is_ascii_hexdigit()) {
                    if let Some(c) = u32::from_str_radix(&hex, 16).ok().and_then(char::from_u32) {
                        out.push(c);
                        i += 6;
                        continue;
                    }
                }
            }
            out.push(chars[i + 1]);
            i += 2;
            continue;
        }
        out.push(chars[i]);
        i += 1;
    }
    out
}
pub const FLOOR_REFUSAL: &str = "this is the floor's own config. Edit it yourself.";
pub const OPENCODE_REFUSAL: &str = "this is OpenCode's config or warden plugin. Edit it yourself.";
pub const SHELL_START_REFUSAL: &str = "this is a shell's start file, which every shell reads first. Edit it yourself.";
pub const DAISUGI_REFUSAL: &str = "this is daisugi's own config. Edit it yourself.";

/// An oracle pattern, tried only when the text holds every literal in
/// `all` and one of `any` (when `any` is not empty): a match needs them,
/// so most calls compile nothing, which keeps a cold warden fast.
struct Rule {
    all: &'static [&'static str],
    any: &'static [&'static str],
    src: &'static str,
}

impl Rule {
    const fn new(all: &'static [&'static str], any: &'static [&'static str], src: &'static str) -> Rule {
        Rule { all, any, src }
    }

    /// `pattern.search(t) is not None`.
    fn is_match(&self, t: &str) -> bool {
        if !self.all.iter().all(|n| t.contains(n)) || !(self.any.is_empty() || self.any.iter().any(|n| t.contains(n))) {
            return false;
        }
        // The patterns are the oracle's and compile; a pattern the port
        // could not run would read as a match, which denies.
        pyre::cached_compile(self.src).and_then(|r| r.search(t)).unwrap_or(true)
    }

    fn compiled(&self) -> std::sync::Arc<pyre::Regex> {
        pyre::cached_compile(self.src).expect("an oracle rule pattern compiles")
    }
}

// `coppice agent deny` is not an allow and passes: a task steward denies
// the asks it holds that way, and coppice lets a pane deny only its own.
static ALLOW_TEXT: Rule = Rule::new(
    &["coppice", "agent", "allow"],
    &[],
    r##"\bcoppice\b[^\n;&|]*?\bagent\b[\s'\"]+(allow)\b"##,
);
static WIRE_TEXT: Rule = Rule::new(
    &["agent"],
    &["allow", "set_mode"],
    r##"['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"]agent\.(allow|set_mode)\\?['\"]|['\"]agent['\"]\s*,\s*['\"](allow)['\"]"##,
);
/// `pane_rule._CHAT_WIRE_TEXT`: the chat verbs on the wire.
static CHAT_WIRE_TEXT: Rule = Rule::new(
    &[],
    &["floor", "pane"],
    r##"['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"](floor\.chat|pane\.messages)\\?['\"]"##,
);
/// `pane_rule._CHAT_TRANSPORT`: a way to send a request to a server: a
/// socket tool, a socket by name or by API, an HTTP or websocket client,
/// or the coppice CLI.
static CHAT_TRANSPORT: Rule = Rule::new(
    &[],
    &[],
    r##"\b(nc|ncat|netcat|socat|curl|wget|websocat|telnet)\b|socket|\.sock\b|_SOCK\b|AF_UNIX|XDG_RUNTIME_DIR|[Uu][Nn][Ii][Xx][:-]|\bhttps?\b|\bwss?:|requests|urllib|aiohttp|httpx|(^|[\s;&|(`'\"])coppice\s"##,
);
static WEB_TOKEN_CMD: Rule =
    Rule::new(&["coppice", "web", "token"], &[], r##"\bcoppice\b[^\n;&|]*?\bweb\b[\s'\"]+token\b"##);
/// `pane_rule._SECRET_FILE`: every secret file a coppice data directory
/// holds, wherever the data directory lives, and the chat day files and
/// the journal, as whole path components: internal/web/token.go,
/// x-web/token and web/token.bak are other files (91b8708c).
static SECRET_FILE: Rule = Rule::new(
    &[],
    &["token", ".key", ".jsonl"],
    r##"(^|[^A-Za-z0-9_.-])(web/token|web/ca/ca\.key|web/ca/leaf\.key|web/tls/tailscale\.key|voice/token|chat/[0-9]{4}-[0-9]{2}-[0-9]{2}\.jsonl|journal/verdicts\.jsonl)(?![A-Za-z0-9_./-])"##,
);
/// `floor_config._DATA_BREAKS`: what parts one string of an MCP argument
/// into the words that may be paths.
static DATA_BREAKS: Rule = Rule::new(&[], &[], r##"[\s'\"`,;()\[\]{}<>|&=]+"##);
/// `pane_rule._PRIVATE_DIR_TEXT`: the chat and journal directories under
/// the default data directory, in any text.
static PRIVATE_DIR_TEXT: Rule = Rule::new(
    &["opendaisugi/coppice/"],
    &[],
    r##"opendaisugi/coppice/(chat|journal)($|[/ \t\n\r'\"`;&|)])"##,
);
/// `pane_rule._STEWARD_DIR_TEXT`: the steward's log dir under the default
/// data home and its turn dir under the state home, in any text.
static STEWARD_DIR_TEXT: Rule = Rule::new(
    &[],
    &["/steward", "/foreman", "/pando"], // names-ok: the old log dir name on disk, and the Pando dir
    r##"((opendaisugi|coppice)/(steward|foreman)|(\.opendaisugi|share/opendaisugi)/pando)($|[/ \t\n\r'\"`;&|)*])"##, // names-ok: the same
);
static ASK_PATH_TEXT: Rule = Rule::new(&["warden/"], &[], r##"(^|[\s'\"=:(/])warden/(asks|answers)\b"##);
static ASK_NAMES: Rule = Rule::new(&[], &["asks", "answers"], r##"\b(asks|answers)\b"##);
/// The steward's log dir keeps its name on disk until ADR-0023 moves the
/// store (`floor_config.LOG_DIR_NAME`). The turn dir is `coppice/steward`
/// under the state home; the old name stays guarded too.
const STEWARD_LOG_DIR_NAME: &str = "foreman"; // names-ok: the on-disk name until ADR-0023
const STEWARD_TURN_DIR_NAMES: [&str; 2] = ["steward", "foreman"]; // names-ok: the old turn dir name may hold files
/// `floor_config.PANDO_DIR_NAME`: ADR-0023 moved the conversation memory
/// to `<data home>/pando`, every store and child store under it.
const PANDO_DIR_NAME: &str = "pando";
/// `floor_config._VARS`.
static HOME_VARS: Rule = Rule::new(
    &["$"],
    &[],
    r##"\$\{(HOME|XDG_CONFIG_HOME|XDG_DATA_HOME|COPPICE_DATA_DIR|OPENDAISUGI_HOME)(?:[^A-Za-z0-9_}][^}]*)?\}|\$(HOME|XDG_CONFIG_HOME|XDG_DATA_HOME|COPPICE_DATA_DIR|OPENDAISUGI_HOME)\b"##,
);
/// `floor_config._OPENCODE_TEXT`.
static OPENCODE_TEXT: Rule = Rule::new(
    &[],
    &[".opencode", "opencode.json"],
    r##"(^|[^\w.-])\.opencode(/+(plugins?|tools?)(\b|/)|/*(?=$|[\s'\"`;&|)]))|\bopencode\.jsonc?\b"##,
);
/// `pane_rule._HOME_TILDE`: the `re.sub` pattern of `_home_spellings`.
static HOME_TILDE: Rule = Rule::new(&["~"], &[], r##"(^|[\s'\"=:(])~(?=/)"##);

/// `pane_rule._DENY_TEXT`: a deny in the CLI form or the wire form.
static DENY_TEXT: Rule = Rule::new(
    &["deny"],
    &[],
    r##"\bcoppice\b[^\n;&|]*?\bagent\b[\s'\"]+deny\b|['\"]?(cmd|method)\\?['\"]?\s*[:=]\s*\\?['\"]agent\.deny\\?['\"]|['\"]agent['\"]\s*,\s*['\"]deny['\"]"##,
);
/// `pane_rule._OTHER_SERVER`: another server or socket than the pane's own.
static OTHER_SERVER: Rule =
    Rule::new(&[], &[], r##"(^|[\s'\"])--(remote|socket)(=|[\s'\"]|$)|\bXDG_RUNTIME_DIR\b|\bHOME=|\bOPENDAISUGI_HOME=|\bXDG_DATA_HOME="##);
/// `pane_rule._WRAPPER_HEAD`: a wrapper at the head of a command, after a
/// quote, or after env assignments or a prefix such as env or exec.
static WRAPPER_HEAD: Rule = Rule::new(
    &[],
    &[],
    r##"(?:^|[\n;&|(){}`'\"!])\s*(?:\w+=\S*\s+)*(?:(?:\S*/)?(?:env|exec|command|builtin|nice|time|stdbuf|ionice|chrt|taskset|timeout)\b[^\n;&|]*?\s)?(?:\S*/)?(?:ssh|mosh|setsid|systemd-run|nohup|at|batch|tmux|screen|dtach|abduco|zellij|byobu|script|unbuffer|expect|daemonize|start-stop-daemon|sudo|doas|pkexec|su|runuser|machinectl|crontab|flatpak-spawn|distrobox-host-exec)(?:$|[\s;&|)'\"`])"##,
);
/// `pane_rule._WRAPPER_ANYWHERE`: wrapper names too telling to need the head.
static WRAPPER_ANYWHERE: Rule = Rule::new(
    &[],
    &[],
    r##"\b(ssh|setsid|systemd-run|nohup|tmux|daemonize|start-stop-daemon|start_new_session)\b"##,
);

/// `pane_rule.shell_denies_from_outside`: a shell line sends a deny through
/// another server or socket, or under a program that runs it outside the
/// pane's process tree and session, where the server would read it as the
/// operator's.
fn shell_denies_from_outside(command: &str) -> bool {
    DENY_TEXT.is_match(command)
        && (OTHER_SERVER.is_match(command) || WRAPPER_HEAD.is_match(command) || WRAPPER_ANYWHERE.is_match(command))
}

/// `pane_rule._SECRET_DIRS`: each directory under a coppice data directory
/// that holds a secret file.
const SECRET_DIRS: &[&str] = &["", "web", "web/ca", "web/tls", "voice", "chat", "journal"];

const WEB_ANSWER_ROUTE: &str = "/api/ask/answer";
const VALUE_OPTIONS: &[&str] = &["--socket", "--remote", "--data-dir"];
const ASK_DIRS: &[&str] = &["asks", "answers"];

/// `pane_rule._is_allow_words`.
fn is_allow_words(words: &[String]) -> bool {
    let _f = frame();
    for (i, w) in words.iter().enumerate() {
        if basename(w) != "coppice" {
            continue;
        }
        let mut j = i + 1;
        while j < words.len() && words[j].starts_with("--") {
            j += if VALUE_OPTIONS.contains(&words[j].as_str()) { 2 } else { 1 };
        }
        if j + 1 < words.len() && words[j] == "agent" && words[j + 1] == "allow" {
            return true;
        }
    }
    false
}

const DAISUGI_MODULES: &[&str] = &["opendaisugi.cli", "opendaisugi.cli_entry"];

/// `pane_rule._daisugi_arg_starts`: the index after each word that names the
/// daisugi program, or `python -m opendaisugi.cli`.
fn daisugi_arg_starts(words: &[String]) -> Vec<usize> {
    let mut starts = Vec::new();
    for (i, w) in words.iter().enumerate() {
        if basename(w) == "daisugi" {
            starts.push(i + 1);
        } else if w == "-m"
            && i >= 1
            && basename(&words[i - 1]).starts_with("python")
            && i + 1 < words.len()
            && DAISUGI_MODULES.contains(&words[i + 1].as_str())
        {
            starts.push(i + 2);
        }
    }
    starts
}

/// `pane_rule._is_pando_words`: a word list runs `daisugi [options] pando`,
/// any verb of the owner's conversation memory. Every word that starts with
/// `-` is an option.
fn is_pando_words(words: &[String]) -> bool {
    let _f = frame();
    for mut j in daisugi_arg_starts(words) {
        while j < words.len() && words[j].starts_with('-') {
            j += if VALUE_OPTIONS.contains(&words[j].as_str()) { 2 } else { 1 };
        }
        if j < words.len() && words[j] == "pando" {
            let rest = &words[j + 1..];
            // Help writes nothing: --help or -h that is no option's value.
            let helps = rest
                .iter()
                .enumerate()
                .any(|(i, w)| (w == "--help" || w == "-h") && (i == 0 || !rest[i - 1].starts_with('-')));
            // A dry run of import or tend reads the store and writes nothing.
            // The verb follows pando at once, and --dry-run is
            // no option's value.
            let mut dry = false;
            if rest.first().is_some_and(|v| PANDO_DRY_VERBS.contains(&v.as_str())) {
                dry = rest.iter().enumerate().any(|(i, w)| w == "--dry-run" && i >= 1 && !rest[i - 1].starts_with('-'));
                if rest.iter().any(|w| PANDO_WRITE_OPTIONS.iter().any(|o| w.starts_with(o))) {
                    dry = false;
                }
            }
            if !helps && !dry {
                return true;
            }
        }
    }
    false
}

/// `pane_rule._PANDO_DRY_VERBS` and `_PANDO_WRITE_OPTIONS`: the verbs whose
/// --dry-run writes nothing, and the options that write even then.
const PANDO_DRY_VERBS: &[&str] = &["import", "tend"];
const PANDO_WRITE_OPTIONS: &[&str] = &["--propose", "--accept", "--pause", "--resume"];

fn secret_file(text: &str) -> bool {
    SECRET_FILE.is_match(text)
}

/// `pane_rule.web_door`.
fn web_door(text: &str) -> bool {
    let _f = frame();
    WEB_TOKEN_CMD.is_match(text)
        || secret_file(text)
        || PRIVATE_DIR_TEXT.is_match(text)
        || STEWARD_DIR_TEXT.is_match(text)
        || text.contains(WEB_ANSWER_ROUTE)
}

/// `pane_rule._under_ask_dirs`.
fn under_ask_dirs(p: &str, roots: &[String]) -> bool {
    let _f = frame();
    roots.iter().any(|root| ASK_DIRS.iter().any(|sub| path_under_or_equal(p, &path_join(root, sub))))
}

/// `floor_config._SOURCED`: a line that sources a file, at the start of a
/// command, the path maybe quoted.
fn sourced_re() -> &'static regex::Regex {
    static R: std::sync::OnceLock<regex::Regex> = std::sync::OnceLock::new();
    R.get_or_init(|| {
        regex::Regex::new(r#"(?m)(?:^|[;&|{(]|\bthen\b|\bdo\b|\belse\b)\s*(?:\.|source)\s+("[^"]*"|'[^']*'|[^\s;&|)]+)"#).unwrap()
    })
}

/// `floor_config._sourced_paths`: the files one start file sources by a path
/// the warden can read: a literal path, or one that starts with ~ or $HOME.
fn sourced_paths(path: &str, home: &str) -> Vec<String> {
    use std::io::Read;
    let mut b = Vec::new();
    match std::fs::File::open(path) {
        Ok(f) => {
            if f.take(1 << 20).read_to_end(&mut b).is_err() {
                return vec![];
            }
        }
        Err(_) => return vec![],
    }
    let text = String::from_utf8_lossy(&b);
    let mut out = Vec::new();
    for c in sourced_re().captures_iter(&text) {
        let mut word = c[1].to_string();
        let mut quoted = '\0';
        let first = word.chars().next().unwrap_or('\0');
        if word.chars().count() >= 2 && word.ends_with(first) && (first == '"' || first == '\'') {
            quoted = first;
            word = word[1..word.len() - 1].to_string();
        }
        if quoted != '\'' {
            word = word.replace("${HOME}", home).replace("$HOME", home);
            if word == "~" || word.starts_with("~/") {
                word = format!("{home}{}", &word[1..]);
            }
        }
        if word.contains('$') || word.contains('`') || !isabs(&word) {
            continue;
        }
        out.push(path_str(&word));
    }
    out
}

/// The floor and OpenCode rules: directories by prefix, a rule on a placed
/// absolute path, and a rule on raw text.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Guard {
    Floor,
    Opencode,
    /// daisugi's own config.yaml (`floor_config.daisugi_config_hit`).
    Daisugi,
    /// A shell's start file (`floor_config.shell_start_hit`, O31).
    ShellStart,
}

/// `floor_config.Guard`: a rule's roots, computed on each use, or worked
/// out once for one check (`_fixed`).
#[derive(Clone)]
pub struct GuardRoots {
    kind: Guard,
    fixed: Option<Vec<String>>,
}

/// A guard over fixed roots with no name or text rule, as
/// `floor_config.Guard(lambda: roots)` builds one.
pub(super) fn fixed_floor_guard(roots: Vec<String>) -> GuardRoots {
    GuardRoots { kind: Guard::Floor, fixed: Some(roots) }
}

/// `floor_config._opencode_path`.
fn opencode_path(p: &str) -> bool {
    let _f = frame();
    let parts = path_parts(p);
    let last = match parts.last() {
        None => return false,
        Some(l) => l.as_str(),
    };
    if last == "opencode.json" || last == "opencode.jsonc" || last == ".opencode" {
        return true;
    }
    // any(... for a, b in zip(...)) runs a generator frame.
    parts
        .windows(2)
        .any(|w| w[0] == ".opencode" && ["plugin", "plugins", "tool", "tools"].contains(&w[1].as_str()))
}

/// `floor_config._opencode_text`.
fn opencode_text(t: &str) -> bool {
    let _f = frame();
    OPENCODE_TEXT.is_match(t)
}

impl GuardRoots {
    /// `guard.names(path)`.
    fn names(&self, p: &str) -> bool {
        match self.kind {
            Guard::Opencode => opencode_path(p),
            Guard::Floor | Guard::Daisugi | Guard::ShellStart => {
                let _f = frame();
                false
            }
        }
    }

    /// `guard.text(t)`.
    fn text(&self, t: &str) -> bool {
        match self.kind {
            Guard::Opencode => opencode_text(t),
            Guard::Floor | Guard::Daisugi | Guard::ShellStart => {
                let _f = frame();
                false
            }
        }
    }
}

/// `git`'s global options that take the next word as their value.
const GIT_GLOBAL_VALUE: &[&str] =
    &["-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env"];
const GIT_MESSAGE_VERBS: &[&str] = &["commit", "tag", "merge", "notes"];

/// `floor_config._git_message_values`.
fn git_message_values(tokens: &[String]) -> Vec<String> {
    let _f = frame();
    if tokens.first().map(String::as_str) != Some("git") {
        return vec![];
    }
    let mut i = 1;
    while i < tokens.len() && tokens[i].starts_with('-') {
        i += if GIT_GLOBAL_VALUE.contains(&tokens[i].as_str()) { 2 } else { 1 };
    }
    if i >= tokens.len() {
        return vec![];
    }
    let verb = tokens[i].as_str();
    i += 1;
    if verb == "stash" {
        if i >= tokens.len() || (tokens[i] != "push" && tokens[i] != "save") {
            return vec![];
        }
        i += 1;
    } else if !GIT_MESSAGE_VERBS.contains(&verb) {
        return vec![];
    }
    let mut out = Vec::new();
    while i < tokens.len() {
        let t = tokens[i].as_str();
        if t == "--" {
            break;
        }
        if t == "-m"
            || t == "--message"
            || (t.starts_with('-') && !t.starts_with("--") && t.ends_with('m') && t.chars().count() > 2)
        {
            if i + 1 < tokens.len() {
                out.push(tokens[i + 1].clone());
            }
            i += 2;
            continue;
        }
        if let Some(v) = t.strip_prefix("--message=") {
            out.push(v.to_string());
        } else if t.starts_with("-m") && t.chars().count() > 2 {
            out.push(t[2..].to_string());
        }
        i += 1;
    }
    out
}

/// `floor_config._without_messages`.
fn without_messages(text: &str, messages: &[String]) -> String {
    let _f = frame();
    let mut t = text.to_string();
    for m in messages {
        if !m.is_empty() {
            t = t.replacen(m.as_str(), " ", 1);
        }
    }
    t
}

impl Runner {
    /// `pane_rule._home_spellings`.
    pub(super) fn home_spellings(&self, text: &str) -> R<String> {
        let _f = frame();
        let home = self.path_home()?;
        let text = text.replace("${HOME}", &home).replace("$HOME", &home);
        if !HOME_TILDE.is_match(&text) {
            return Ok(text);
        }
        // re.sub calls the lambda in a frame of its own; it reaches no
        // recursion.
        Ok(HOME_TILDE
            .compiled()
            .sub(&text, |m, s| format!("{}{home}", m.group(s, 1).unwrap_or_default()))
            .unwrap_or(text))
    }

    /// `str(Path(home_spellings(raw)).expanduser())`, joined to cwd (or the
    /// process's cwd) when relative: the start of each pane path check.
    fn pane_path(&self, raw: &str, cwd: &str) -> R<String> {
        let p = self.path_expanduser(&self.home_spellings(raw)?)?;
        if isabs(&p) {
            return Ok(p);
        }
        let base = if cwd.is_empty() { self.getwd()? } else { cwd.to_string() };
        Ok(path_join(&base, &p))
    }

    /// `pane_rule._commands`: the simple commands in a shell line, or the
    /// whole line when it does not parse.
    fn pane_commands(&self, command: &str) -> R<Vec<String>> {
        let _f = frame();
        Ok(match catch(self.decompose(command))? {
            Ok(d) if d.ok && !d.commands.is_empty() => d.commands,
            _ => vec![command.to_string()],
        })
    }

    /// `pane_rule.shell_allows`.
    fn shell_allows(&self, command: &str) -> R<bool> {
        let _f = frame();
        if web_door(command) || web_door(&self.expand_home(command)?) {
            return Ok(true);
        }
        for c in &self.pane_commands(command)? {
            let words = match shlex_split(c) {
                Ok(w) => w,
                Err(_) => py_split(c).into_iter().map(String::from).collect(),
            };
            if is_allow_words(&words) || is_pando_words(&words) {
                return Ok(true);
            }
        }
        Ok(ALLOW_TEXT.is_match(command)
            || WIRE_TEXT.is_match(command)
            || WIRE_TEXT.is_match(&json_unescaped(command)))
    }

    /// `pane_rule._roots`: the warden root in force and the default, each as
    /// written and resolved.
    fn warden_roots(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut out: Vec<String> = Vec::new();
        for g in [&self.root, &self.default_root] {
            let e = self.path_expanduser(g)?;
            let r = self.resolve(&self.path_expanduser(g)?)?;
            for p in [e, r] {
                if !out.contains(&p) {
                    out.push(p);
                }
            }
        }
        Ok(out)
    }

    /// `pane_rule.path_touches_asks`: a tool's file path is inside a warden's
    /// asks or answers.
    fn path_touches_asks(&self, raw: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        if raw.is_empty() {
            return Ok(false);
        }
        let p = self.pane_path(raw, cwd)?;
        let roots = self.warden_roots()?;
        let typed = path_str(&normpath(&p));
        let resolved = self.resolve(&p)?;
        // any(... for c in candidates) runs a generator frame.
        let _g = frame();
        Ok(under_ask_dirs(&typed, &roots) || under_ask_dirs(&resolved, &roots))
    }

    /// `pane_rule.path_names_secret`: a file path, as typed and as the OS
    /// resolves it from cwd, names a coppice secret.
    fn path_names_secret(&self, raw: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        if raw.is_empty() {
            return Ok(false);
        }
        if secret_file(raw) {
            return Ok(true);
        }
        let p = self.pane_path(raw, cwd)?;
        let normalized = normpath(&p);
        let resolved = self.resolve(&p)?;
        Ok(secret_file(&normalized) || secret_file(&resolved))
    }

    /// `pane_rule._secret_dirs`: every directory that holds a coppice secret,
    /// as written and as the OS resolves it.
    fn secret_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut out: Vec<String> = Vec::new();
        for d in self.coppice_data_dirs()? {
            for sub in SECRET_DIRS {
                let p = if sub.is_empty() { d.clone() } else { path_join(&d, sub) };
                let r = self.resolve(&p)?;
                for s in [p, r] {
                    if !out.contains(&s) {
                        out.push(s);
                    }
                }
            }
        }
        Ok(out)
    }

    /// `floor_config.steward_log_dirs`: the steward's log dir beside the
    /// coppice data dir under each data home and under each COPPICE_DATA_DIR.
    pub(super) fn steward_log_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let logs = self.guarded_under(STEWARD_LOG_DIR_NAME)?;
        let pando = self.guarded_under(PANDO_DIR_NAME)?;
        let mut out = Vec::new();
        for (l, p) in logs.into_iter().zip(pando) {
            out.push(l);
            out.push(p);
        }
        for d in self.custom_data_dirs() {
            out.push(path_join(&d, STEWARD_LOG_DIR_NAME));
            out.push(path_join(&d, PANDO_DIR_NAME));
        }
        self.spellings(out)
    }

    /// `floor_config.steward_dirs`: the log dirs and the turn dir under the
    /// state home.
    pub(super) fn steward_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut out = self.steward_log_dirs()?;
        let home = self.path_home()?;
        for base in [self.env_nonempty("XDG_STATE_HOME"), Some(path_join(&home, ".local/state"))].into_iter().flatten() {
            for name in STEWARD_TURN_DIR_NAMES {
                out.push(path_join(&path_join(&base, "coppice"), name));
            }
        }
        self.spellings(out)
    }

    /// `pane_rule.path_in_steward`: a path, as typed, normalized and resolved
    /// from cwd, is a steward directory or lies under one.
    fn path_in_steward(&self, raw: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        if raw.is_empty() {
            return Ok(false);
        }
        let p = self.pane_path(raw, cwd)?;
        let cands = [normpath(&p), self.resolve(&p)?];
        let dirs = self.steward_dirs()?;
        Ok(dirs.iter().any(|d| cands.iter().any(|c| c == d || c.starts_with(&format!("{d}/")))))
    }

    /// `pane_rule.path_holds_secret`: a path, as typed, normalized and
    /// resolved from cwd, is a directory that holds a coppice secret.
    fn path_holds_secret(&self, raw: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        if raw.is_empty() {
            return Ok(false);
        }
        let p = self.pane_path(raw, cwd)?;
        let dirs = self.secret_dirs()?;
        if dirs.contains(&normpath(&p)) {
            return Ok(true);
        }
        Ok(dirs.contains(&self.resolve(&p)?))
    }

    /// `pane_rule._search_refuses`.
    fn search_refuses(&self, command: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        self.shell_search_reaches(command, cwd)
    }

    /// `pane_rule.shell_touches_asks`.
    fn shell_touches_asks(&self, command: &str, cwd: &str) -> R<bool> {
        let _f = frame();
        let text = self.home_spellings(command)?;
        if ASK_PATH_TEXT.is_match(&text) {
            return Ok(true);
        }
        let roots = self.warden_roots()?;
        let names = ASK_NAMES.is_match(&text);
        for root in &roots {
            for sub in ASK_DIRS {
                if text.contains(&format!("{root}/{sub}")) {
                    return Ok(true);
                }
            }
            if names && text.contains(root.as_str()) {
                return Ok(true);
            }
        }
        if names && !cwd.is_empty() {
            let here = path_str(&normpath(&self.path_expanduser(cwd)?));
            if roots.iter().any(|r| path_under_or_equal(&here, r)) {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// `pane_rule.pane_rule_hit`, less its catch (the caller reads any
    /// error as a hit).
    /// `pane_rule.chat_wire_hit`: a shell line that sends floor.chat or
    /// pane.messages on the coppice wire, as typed or with its JSON escapes
    /// decoded.
    pub fn chat_wire_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        let Some(rec) = rec else {
            return Ok(false);
        };
        if rec.step_type != "shell" {
            return Ok(false);
        }
        let c = rec.command.as_str();
        if !(CHAT_WIRE_TEXT.is_match(c) || CHAT_WIRE_TEXT.is_match(&json_unescaped(c))) {
            return Ok(false);
        }
        // A chat verb is read only when it is sent: the line must open a way
        // to a server or run outside the pane's tree, where any server reads
        // it as the operator's.
        Ok(CHAT_TRANSPORT.is_match(c)
            || OTHER_SERVER.is_match(c)
            || WRAPPER_HEAD.is_match(c)
            || WRAPPER_ANYWHERE.is_match(c))
    }

    pub fn pane_rule_hit(&self, p: &Object, cwd: &str, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        let rec = match rec {
            None => return Ok(false),
            Some(r) => r,
        };
        match rec.step_type.as_str() {
            "shell" => {
                let command = rec.command.as_str();
                Ok(self.shell_allows(command)?
                    || {
                        let _g = frame();
                        shell_denies_from_outside(command)
                    }
                    // The search rule's own reason names the fix, so the glob
                    // check stands aside for a line that rule refuses.
                    || (self.shell_globs_secret(command, cwd)? && !self.search_refuses(command, cwd)?)
                    || self.shell_touches_asks(command, cwd)?)
            }
            "file_write" => self.path_touches_asks(&rec.path, cwd),
            "file_read" => {
                let path = rec.path.as_str();
                if web_door(path) || self.path_names_secret(path, cwd)? || self.path_in_steward(path, cwd)? {
                    return Ok(true);
                }
                let tool = rec.tool_name.as_str();
                // Glob prints names only; Read opens only the one file its
                // path names; a search tool also searches its cwd.
                if tool == "Glob" {
                    return self.path_in_steward(cwd, cwd);
                }
                if self.path_holds_secret(path, cwd)? {
                    return Ok(true);
                }
                let one_file = tool == "Read" || tool == "read";
                if !one_file {
                    let paths = {
                        let _g = frame();
                        search_paths(p)
                    };
                    match paths {
                        None => return Ok(true),
                        Some(ps) => {
                            // any(... for p in paths) runs a generator frame.
                            let _g = frame();
                            for x in &ps {
                                if self.path_holds_secret(x, cwd)? || self.path_in_steward(x, cwd)? {
                                    return Ok(true);
                                }
                            }
                        }
                    }
                }
                Ok(!one_file && (self.path_holds_secret(cwd, cwd)? || self.path_in_steward(cwd, cwd)?))
            }
            "mcp" => {
                let mut strings = Vec::new();
                py_strings(&rec.arguments_value(), 0, &mut strings);
                // any(... for v in _strings(...)) runs a generator frame.
                let _g = frame();
                for v in &strings {
                    if web_door(v)
                        || self.path_names_secret(v, cwd)?
                        || self.path_touches_asks(v, cwd)?
                        || self.shell_touches_asks(v, cwd)?
                    {
                        return Ok(true);
                    }
                }
                Ok(false)
            }
            _ => Ok(false),
        }
    }

    /// `floor_config._spellings`: each root as written and as the OS
    /// resolves it, once each.
    fn spellings(&self, input: Vec<String>) -> R<Vec<String>> {
        let _f = frame();
        let mut out: Vec<String> = Vec::new();
        for p in input {
            let e = self.path_expanduser(&p)?;
            let r = self.resolve(&self.path_expanduser(&p)?)?;
            for x in [e, r] {
                if !out.contains(&x) {
                    out.push(x);
                }
            }
        }
        Ok(out)
    }

    fn env_nonempty(&self, k: &str) -> Option<String> {
        self.env.get(k).filter(|v| !v.is_empty()).cloned()
    }

    /// `opendaisugi.datahome.data_home()` for this run's environment, with
    /// `home` as Path.home() gave it.
    pub(super) fn data_home_at(&self, home: &str) -> String {
        crate::datahome::dir(|k| self.env.get(k).cloned(), home, crate::datahome::exists)
    }

    /// `data_home()` with this run's home.
    pub(super) fn data_home(&self) -> R<String> {
        Ok(self.data_home_at(&self.path_home()?))
    }

    /// `opendaisugi.datahome.guarded_data_dirs()`: every directory the data
    /// home can be, guarded with no exists check.
    pub(super) fn guarded_data_dirs(&self) -> R<Vec<String>> {
        Ok(crate::datahome::guarded(|k| self.env.get(k).cloned(), &self.path_home()?))
    }

    /// `[d / name for d in guarded_data_dirs()]`.
    pub(super) fn guarded_under(&self, name: &str) -> R<Vec<String>> {
        Ok(self.guarded_data_dirs()?.iter().map(|d| path_join(d, name)).collect())
    }

    /// `floor_config._roots` or `floor_config.opencode_config_roots`, in the
    /// frame the caller opened for it.
    fn compute_roots(&self, kind: Guard) -> R<Vec<String>> {
        let home = self.path_home()?;
        if kind == Guard::ShellStart {
            // floor_config.shell_start_roots, the guard's own roots function.
            let mut out: Vec<String> = [".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin"]
                .iter()
                .map(|n| path_join(&home, n))
                .collect();
            if let Some(zdot) = self.env_nonempty("ZDOTDIR").filter(|z| isabs(z)) {
                out.extend([".zshrc", ".zshenv", ".zprofile", ".zlogin"].iter().map(|n| path_join(&zdot, n)));
            }
            for var in ["BASH_ENV", "ENV"] {
                if let Some(p) = self.env_nonempty(var).filter(|p| isabs(p)) {
                    out.push(path_str(&p));
                }
            }
            // A start file sources others, which set CDPATH just as well
            // (security review, on O31): ~/.cargo/env, and whatever the files name,
            // three levels deep.
            out.push(path_join(&path_join(&home, ".cargo"), "env"));
            let mut level = out.clone();
            let mut added = 0;
            for _ in 0..3 {
                let mut found = Vec::new();
                for f in &level {
                    for p in sourced_paths(f, &home) {
                        if !out.contains(&p) && added < 32 {
                            out.push(p.clone());
                            found.push(p);
                            added += 1;
                        }
                    }
                }
                level = found;
            }
            for base in [self.env_nonempty("XDG_CONFIG_HOME"), Some(path_join(&home, ".config"))].into_iter().flatten() {
                if isabs(&base) {
                    out.push(path_join(&base, "fish"));
                }
            }
            for base in [self.env_nonempty("CLAUDE_CONFIG_DIR"), Some(path_join(&home, ".claude"))].into_iter().flatten() {
                if isabs(&base) {
                    out.push(path_join(&base, "shell-snapshots"));
                }
            }
            return self.spellings(out);
        }
        if kind == Guard::Daisugi {
            // floor_config.daisugi_config_roots, called from the lambda.
            let _f = frame();
            let mut roots = vec![self.config_path()];
            roots.extend(self.guarded_under("config.yaml")?);
            return self.spellings(roots);
        }
        let mut out = Vec::new();
        for base in [self.env_nonempty("XDG_CONFIG_HOME"), Some(path_join(&home, ".config"))].into_iter().flatten() {
            out.push(path_join(&base, if kind == Guard::Floor { "coppice" } else { "opencode" }));
        }
        if kind == Guard::Floor {
            for base in [self.env_nonempty("XDG_DATA_HOME"), Some(path_join(&home, ".local/share"))].into_iter().flatten()
            {
                out.push(path_join(&base, "coppice"));
            }
            out.extend(self.guarded_under("coppice")?);
            out.extend(self.custom_data_dirs());
            out.extend(self.steward_log_dirs()?);
        }
        self.spellings(out)
    }

    /// `guard.roots()`: one frame, for the roots function or for the lambda
    /// of a fixed guard.
    fn guard_roots(&self, g: &GuardRoots) -> R<Vec<String>> {
        let _f = frame();
        match &g.fixed {
            Some(r) => Ok(r.clone()),
            None => self.compute_roots(g.kind),
        }
    }

    /// `floor_config._fixed`.
    fn fixed(&self, g: &GuardRoots) -> R<GuardRoots> {
        let _f = frame();
        Ok(GuardRoots { kind: g.kind, fixed: Some(self.guard_roots(g)?) })
    }

    /// `floor_config.custom_data_dirs`: the COPPICE_DATA_DIR the caller's
    /// pane names, and on a resident call the data directory its request
    /// named, each when it is absolute.
    fn custom_data_dirs(&self) -> Vec<String> {
        let _f = frame();
        let mut out: Vec<String> = vec![];
        for v in [self.env.get("COPPICE_DATA_DIR"), self.caller.data_dir.as_ref()].into_iter().flatten() {
            if !v.is_empty() && isabs(v) {
                let p = path_str(&normpath(v));
                if !out.contains(&p) {
                    out.push(p);
                }
            }
        }
        out
    }

    /// `floor_config.coppice_data_dirs`: the default data directory and any
    /// the caller's pane names, each as written and as resolved.
    pub(super) fn coppice_data_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut data = self.guarded_under("coppice")?;
        data.extend(self.custom_data_dirs());
        self.spellings(data)
    }

    /// `floor_config._expand_home`.
    pub(super) fn expand_home(&self, text: &str) -> R<String> {
        let _f = frame();
        let home = self.path_home()?;
        let text = if HOME_VARS.is_match(text) {
            HOME_VARS
                .compiled()
                .sub(text, |m, s| {
                    let name = m.group(s, 1).or_else(|| m.group(s, 2)).unwrap_or_default();
                    if name == "HOME" {
                        home.clone()
                    } else if name == "COPPICE_DATA_DIR"
                        && self.caller.data_dir.as_deref().is_some_and(|d| !d.is_empty())
                    {
                        // On a resident call the caller's own data dir is
                        // its pane's COPPICE_DATA_DIR.
                        self.caller.data_dir.clone().unwrap_or_default()
                    } else {
                        self.env.get(&name).cloned().unwrap_or_default()
                    }
                })
                .unwrap_or_else(|_| text.to_string())
        } else {
            text.to_string()
        };
        let chars: Vec<char> = text.chars().collect();
        let mut out = String::with_capacity(text.len());
        for (i, &ch) in chars.iter().enumerate() {
            if ch == '~'
                && (i == 0 || " \t'\"=:(".contains(chars[i - 1]))
                && (i + 1 == chars.len() || chars[i + 1] == '/')
            {
                out.push_str(&home);
                continue;
            }
            out.push(ch);
        }
        Ok(out)
    }

    /// `floor_config._in_roots`.
    fn in_roots(&self, p: &str, g: &GuardRoots) -> R<bool> {
        let _f = frame();
        for root in self.guard_roots(g)? {
            if p == root || p.starts_with(&format!("{}/", root.trim_end_matches('/'))) {
                return Ok(true);
            }
        }
        Ok(g.names(p))
    }

    /// `floor_config.path_in_floor`.
    pub(super) fn path_in_floor(&self, raw: &str, cwd: &str, g: &GuardRoots) -> R<bool> {
        let _f = frame();
        if raw.is_empty() {
            return Ok(false);
        }
        let word = self.expand_home(raw)?;
        let typed = normpath(&self.expanduser(&word)?);
        if isabs(&typed) && self.in_roots(&typed, g)? {
            return Ok(true);
        }
        let base = if cwd.is_empty() { self.getwd()? } else { cwd.to_string() };
        if let Some(resolved) = self.resolve_path(&word, Some(&base))? {
            if self.in_roots(&resolved, g)? {
                return Ok(true);
            }
        }
        self.in_roots(&normpath(&join2(&base, &self.expanduser(&word)?)), g)
    }

    /// `floor_config._names_root_part`.
    /// `floor_config._names_root_entry`: a relative word whose first part
    /// is an entry of a guarded directory, so that from a cwd inside it the
    /// word lands in it.
    fn names_root_entry(&self, word: &str, g: &GuardRoots) -> R<bool> {
        let _f = frame();
        let parts = path_parts(&normpath(word));
        let first = match parts.first() {
            Some(f) if f != "." && f != ".." => f.clone(),
            _ => return Ok(false),
        };
        let roots = self.guard_roots(g)?;
        Ok(roots.iter().any(|r| super::paths::lexists(&join2(&path_str(r), &first))))
    }

    fn names_root_part(&self, word: &str, g: &GuardRoots) -> R<bool> {
        let _f = frame();
        let parts = path_parts(&normpath(word));
        let roots = self.guard_roots(g)?;
        if g.kind == Guard::Daisugi {
            // floor_config._names_config: the file's directory name, then
            // config.yaml. A bare config.yaml is too common to deny.
            let dirs: Vec<String> = roots.iter().map(|r| path_name(&path_parent(r))).collect();
            return Ok(parts.windows(2).any(|w| dirs.contains(&w[0]) && w[1] == "config.yaml"));
        }
        if g.kind == Guard::ShellStart {
            // floor_config._names_start_file: a dot-name alone, any other
            // name with its folder, so the env command is no start file.
            let _g = frame();
            return Ok(roots.iter().any(|root| {
                let name = path_name(root);
                if name.starts_with('.') {
                    parts.iter().any(|p| *p == name)
                } else {
                    let dir = path_name(&path_parent(root));
                    parts.windows(2).any(|w| w[0] == dir && w[1] == name)
                }
            }));
        }
        // A relative word lands in a guarded directory from some cwd only
        // when its first parts, after any leading .., are that directory's
        // last parts.
        let rest: Vec<&String> = parts.iter().skip_while(|p| *p == "..").collect();
        Ok(roots.iter().any(|root| {
            let rp = path_parts(root);
            (1..=rest.len().min(rp.len())).any(|k| rp[rp.len() - k..].iter().zip(&rest[..k]).all(|(a, b)| a == *b))
        }))
    }

    /// `floor_config._placed_hit`: whether a word lands in a guarded path
    /// from any of the cwds. An absolute word is placed once, from /.
    fn placed_hit(
        &self,
        word: &str,
        heres: &[Option<String>],
        g: &GuardRoots,
        seen: &mut std::collections::HashMap<(String, Option<String>), bool>,
    ) -> R<bool> {
        let _f = frame();
        let slash = [Some("/".to_string())];
        let places: &[Option<String>] = if isabs(&self.expanduser(word)?) { &slash } else { heres };
        for here in places {
            let known = here.as_deref().filter(|h| !h.is_empty());
            let key = (word.to_string(), known.map(str::to_string));
            let hit = match seen.get(&key) {
                Some(h) => *h,
                None => {
                    let h = match known {
                        Some(h) => self.path_in_floor(word, h, g)?,
                        None => self.names_root_part(word, g)? || self.names_root_entry(word, g)?,
                    };
                    seen.insert(key, h);
                    h
                }
            };
            if hit {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// `floor_config._shell_hit`.
    pub(super) fn shell_hit(&self, command: &str, cwd: &str, g: &GuardRoots) -> R<(bool, Vec<String>)> {
        self.shell_hit_plain(command, cwd, g, false)
    }

    /// `floor_config._shell_hit` with its plain_here.
    fn shell_hit_plain(&self, command: &str, cwd: &str, g: &GuardRoots, plain_here: bool) -> R<(bool, Vec<String>)> {
        let _f = frame();
        let d = match catch(self.decompose(command))? {
            Ok(d) => d,
            // A line the rule cannot split (RecursionError near the limit)
            // is a hit. The oracle's one exception, ImportError for a
            // missing parser, cannot happen here.
            Err(_) => return Ok((true, vec![])),
        };
        let mut messages = Vec::new();
        if !d.ok || d.commands.is_empty() {
            return Ok((false, messages));
        }
        let chain = match catch(self.read_line(command))? {
            Ok(l) => l.and_chain,
            Err(_) => return Ok((true, messages)),
        };
        let mut look = self.cd_lookup(command)?;
        look.plain_here = plain_here;
        // Every cwd the shell may be in (O28): a cd can fail and leave it
        // where it was.
        let mut heres: Vec<Option<String>> = vec![if cwd.is_empty() { None } else { Some(cwd.to_string()) }];
        // Every cwd the line passes through: a redirect is placed from each.
        let mut passed = heres.clone();
        let mut seen = std::collections::HashMap::new();
        for text in &d.commands {
            let raw = match shlex_split(text) {
                Ok(r) => r,
                Err(_) => {
                    // The words cannot be placed, so the cwd after them is
                    // unknown.
                    if !heres.contains(&None) {
                        heres.push(None);
                    }
                    if !passed.contains(&None) {
                        passed.push(None);
                    }
                    continue;
                }
            };
            let values = git_message_values(&raw);
            messages.extend(values.iter().cloned());
            let mut tokens = Vec::with_capacity(raw.len());
            for t in &raw {
                tokens.push(self.expand_home(t)?);
            }
            let mut skip = values.clone();
            for (word, orig) in tokens.iter().zip(raw.iter()) {
                if let Some(k) = skip.iter().position(|s| s == orig) {
                    skip.remove(k);
                    continue;
                }
                let mut word = word.as_str();
                if word.starts_with('-') && word.contains('=') {
                    word = word.split_once('=').map(|x| x.1).unwrap_or("");
                    if orig.starts_with("--message=") {
                        continue;
                    }
                }
                if self.placed_hit(word, &heres, g, &mut seen)? {
                    return Ok((true, messages));
                }
            }
            heres = self.next_cwds(&tokens, &heres, !chain, &look)?;
            for h in &heres {
                if !passed.contains(h) {
                    let h = if passed.len() >= super::effects::MAX_CWDS { None } else { h.clone() };
                    if !passed.contains(&h) {
                        passed.push(h);
                    }
                }
            }
        }
        for p in d.writes.iter().chain(d.reads.iter()) {
            let p = self.expand_home(p)?;
            if self.placed_hit(&p, &passed, g, &mut seen)? {
                return Ok((true, messages));
            }
        }
        Ok((false, messages))
    }

    /// `floor_config.text_names_floor`.
    fn text_names_floor(&self, text: &str, cwd: &str, g: &GuardRoots) -> R<bool> {
        self.text_names_floor_plain(text, cwd, g, false)
    }

    /// `floor_config.text_names_floor` with its plain_here.
    fn text_names_floor_plain(&self, text: &str, cwd: &str, g: &GuardRoots, plain_here: bool) -> R<bool> {
        let _f = frame();
        let g = self.fixed(g)?;
        let expanded = self.expand_home(text)?;
        for r in self.guard_roots(&g)? {
            if expanded.contains(r.as_str()) {
                return Ok(true);
            }
        }
        if !cwd.is_empty() && self.path_in_floor(".", cwd, &g)? {
            return Ok(true);
        }
        let (hit, messages) = self.shell_hit_plain(text, cwd, &g, plain_here)?;
        if hit {
            return Ok(true);
        }
        let mut exp = Vec::with_capacity(messages.len());
        for m in &messages {
            exp.push(self.expand_home(m)?);
        }
        Ok(g.text(&without_messages(&expanded, &exp)))
    }

    /// `floor_config._data_names_floor` (71052fca): one string of an MCP
    /// tool's arguments is data, not a shell line. It names a guarded path
    /// when the whole of it, placed from the call's cwd, is one; when it holds
    /// a guarded root as typed; or when one of its words is an absolute path,
    /// in any spelling, that lands on one.
    fn data_names_floor(&self, value: &str, cwd: &str, g: &GuardRoots) -> R<bool> {
        let _f = frame();
        let g = self.fixed(g)?;
        let base = if cwd.is_empty() { "/" } else { cwd };
        if self.path_in_floor(value, base, &g)? {
            return Ok(true);
        }
        let expanded = self.expand_home(value)?;
        for r in self.guard_roots(&g)? {
            if expanded.contains(r.as_str()) {
                return Ok(true);
            }
        }
        // `_DATA_BREAKS.split(expanded)`: the breaks are never empty, so a
        // sub with a mark the text cannot hold splits as re.split does.
        let marked = DATA_BREAKS.compiled().sub(&expanded, |_, _| "\u{0}".to_string())?;
        // any(... for word in ... if word) runs a generator frame.
        let _g = frame();
        for word in marked.split('\u{0}') {
            if word.is_empty() {
                continue;
            }
            if isabs(&self.expanduser(word)?) && self.path_in_floor(word, "/", &g)? {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// `floor_config._plain_cd_names`: each cd or pushd target in a shell
    /// line that bash may look up in CDPATH: one literal word, relative, not
    /// an option, and not starting with . or .. (O33). Each once, in order.
    fn plain_cd_names(&self, command: &str) -> R<Vec<String>> {
        let _f = frame();
        let d = self.decompose(command)?;
        let mut out: Vec<String> = Vec::new();
        if !d.ok {
            return Ok(out);
        }
        for text in &d.commands {
            let tokens = match shlex_split(text) {
                Ok(t) => t,
                Err(_) => continue,
            };
            if tokens.len() != 2 || (tokens[0] != "cd" && tokens[0] != "pushd") {
                continue;
            }
            let t = &tokens[1];
            if t.is_empty()
                || t.starts_with('-')
                || t.starts_with('~')
                || t.starts_with('/')
                || t.contains(['$', '`', '*', '?', '[', '{', '\\'])
            {
                continue;
            }
            let first = t.split('/').next().unwrap_or("");
            if first == "." || first == ".." || out.contains(t) {
                continue;
            }
            out.push(t.clone());
        }
        Ok(out)
    }

    /// `floor_config.plain_cd_refusal`: refusal, with the fix named when a
    /// cd to a plain name caused it: the rule passes the line when each such
    /// cd is read as `cd ./name`, which bash never looks up in CDPATH (board
    /// ruling A, 14 Nov). `reaches_plain` is the rule's own check with
    /// plain_here set. The caller reads any error as the plain refusal.
    pub(super) fn plain_cd_refusal(
        &self,
        refusal: &str,
        cwd: &str,
        rec: Option<&Record>,
        reaches_plain: impl FnOnce(&Self, &str, &str) -> R<bool>,
    ) -> R<String> {
        let _f = frame();
        let rec = match rec {
            Some(r) if r.step_type == "shell" => r,
            _ => return Ok(refusal.to_string()),
        };
        let names = self.plain_cd_names(&rec.command)?;
        if names.is_empty() {
            return Ok(refusal.to_string());
        }
        // A CDPATH the warden reads, or one the line names, is the line's
        // own: the warden may have placed the cd, so the hint would be false.
        let look = self.cd_lookup(&rec.command)?;
        if !look.cdpath.is_empty() || look.unknown {
            return Ok(refusal.to_string());
        }
        if reaches_plain(self, &rec.command, cwd)? {
            return Ok(refusal.to_string());
        }
        let cds: Vec<String> = names.iter().map(|n| format!("cd ./{n}")).collect();
        Ok(format!(
            "{refusal} If you meant the folder here, write {}: bash may look a plain name up in CDPATH, so the warden cannot place it.",
            cds.join(", ")
        ))
    }

    /// `floor_config.floor_refusal`: FLOOR_REFUSAL, with the ./ fix named
    /// when a plain-name cd caused it. The caller reads any error as the
    /// plain refusal.
    pub fn floor_refusal_for(&self, cwd: &str, rec: Option<&Record>) -> R<String> {
        let _f = frame();
        self.plain_cd_refusal(FLOOR_REFUSAL, cwd, rec, |r, command, cwd| {
            let _f = frame();
            let g = GuardRoots { kind: Guard::Floor, fixed: None };
            r.text_names_floor_plain(command, cwd, &g, true)
        })
    }

    /// `floor_config._hit`, less its catch (the caller reads any error as a
    /// hit). `floor_config_hit` and `opencode_plugin_hit` each add a frame.
    pub fn floor_hit(&self, cwd: &str, rec: Option<&Record>, kind: Guard) -> R<bool> {
        let _outer = frame();
        let _f = frame();
        let rec = match rec {
            None => return Ok(false),
            Some(r) => r,
        };
        let g = GuardRoots { kind, fixed: None };
        match rec.step_type.as_str() {
            "file_write" => self.path_in_floor(&rec.path, cwd, &g),
            "shell" => self.text_names_floor(&rec.command, cwd, &g),
            "mcp" => {
                if !cwd.is_empty() && self.path_in_floor(".", cwd, &g)? {
                    return Ok(true);
                }
                let mut strings = Vec::new();
                py_strings(&rec.arguments_value(), 0, &mut strings);
                // any(... for v in _strings(...)) runs a generator frame.
                let _g = frame();
                for v in &strings {
                    if self.data_names_floor(v, cwd, &g)? {
                        return Ok(true);
                    }
                }
                Ok(false)
            }
            _ => Ok(false),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rule_patterns_match_the_oracles() {
        assert!(ALLOW_TEXT.is_match("coppice --x agent 'allow'"));
        assert!(ALLOW_TEXT.is_match("coppice --x agent\u{a0}allow"));
        assert!(!ALLOW_TEXT.is_match("coppiceé agent allow"));
        assert!(!ALLOW_TEXT.is_match("coppiced agent allow"));
        assert!(WIRE_TEXT.is_match(r#"{"cmd": "agent.allow"}"#));
        assert!(WIRE_TEXT.is_match(r#"method=\"agent.allow\""#));
        assert!(WIRE_TEXT.is_match(r#"{"cmd": "agent.set_mode", "pane": "w1:p1"}"#));
        // A deny is not an allow and passes, on the wire and as words.
        assert!(!WIRE_TEXT.is_match(r#"method=\"agent.deny\""#));
        assert!(!ALLOW_TEXT.is_match("coppice agent deny a1"));
        let words = |s: &str| s.split(' ').map(String::from).collect::<Vec<_>>();
        assert!(is_allow_words(&words("coppice --socket s agent allow a1")));
        assert!(!is_allow_words(&words("coppice --socket s agent deny a1")));
        assert!(web_door("cat ~/.local/share/coppice/web/token"));
        for secret in ["web/token", "web/ca/ca.key", "web/ca/leaf.key", "web/tls/tailscale.key", "voice/token"] {
            assert!(web_door(&format!("/home/user/.opendaisugi/coppice/{secret}")), "{secret}");
            assert!(web_door(&format!("cat {secret}")), "{secret}");
        }
        for public in ["web/ca/ca.crt", "web/ca/leaf.crt", "web/ca/meta.json", "web/tls/tailscale.crt", "web/web.json"] {
            assert!(!web_door(&format!("/home/user/.opendaisugi/coppice/{public}")), "{public}");
        }
        assert!(!web_door("myweb/token") && !web_door("web/tokens"));
        for private in ["chat/2026-10-09.jsonl", "journal/verdicts.jsonl"] {
            assert!(web_door(&format!("/home/user/.opendaisugi/coppice/{private}")), "{private}");
            assert!(web_door(&format!("cat {private}")), "{private}");
        }
        for text in ["rg x ~/.opendaisugi/coppice/chat", "cat ~/.opendaisugi/coppice/journal/*"] {
            assert!(web_door(text), "{text}");
        }
        for text in [
            "cat /work/src/chat/notes.md",
            "cat chat/readme.md",
            "cat harness/coppice/chat.go",
            "cat /work/journal/2026.md",
            "ls /work/coppice/chat",
        ] {
            assert!(!web_door(text), "{text}");
        }
        assert!(opencode_text("ls .opencode/plugins/x") && opencode_text("cat .opencode") && opencode_text("opencode.json"));
        assert!(!opencode_text("ls a.opencode/plugin") && !opencode_text("x.opencodez"));
        assert_eq!(
            git_message_values(&["git", "-C", "d", "commit", "-am", "hi", "--message=x"].map(String::from)),
            vec!["hi".to_string(), "x".to_string()]
        );
    }
}
