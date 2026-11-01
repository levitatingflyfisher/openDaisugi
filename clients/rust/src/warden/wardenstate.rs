//! warden_state_rule.py: no agent writes the warden's own state (the warden
//! root, and each data dir's router, journal, tree, router, weave and
//! envelope cache). Each function opens the frames of the oracle's, so a
//! decomposition near the recursion limit raises here where it raises
//! there.

use super::envelope::Envelope;
use super::frames::frame;
use super::paths::{basename, isabs, join2, normpath, path_parent, path_str};
use super::predicate::Stage;
use super::pyjson::{Object, Value};
use super::record::{py_strings, Record};
use super::rules::fixed_floor_guard;
use super::{catch, Runner, R};
use crate::interpreter_parse::shlex_split;

/// `warden_state_rule.STATE_PARTS`.
const STATE_PARTS: &[&str] = &["warden", "router", "journal", "tree", "router", "weave", "envelope_cache.db"];

/// `warden_state_rule.READ_ONLY`.
const READ_ONLY: &[&str] = &[
    ":", "[", "b2sum", "basename", "cat", "cd", "cmp", "comm", "cut", "df", "diff", "dirname", "du", "echo",
    "egrep", "false", "fgrep", "find", "grep", "head", "hexdump", "jq", "ls", "md5sum", "nl", "od", "paste",
    "popd", "printf", "pushd", "pwd", "readlink", "realpath", "sha1sum", "sha256sum", "sha512sum", "stat",
    "strings", "tail", "test", "tr", "true", "wc",
];

/// `warden_state_rule.FIND_ACTIONS`.
const FIND_ACTIONS: &[&str] =
    &["-delete", "-exec", "-execdir", "-fls", "-fprint", "-fprint0", "-fprintf", "-ok", "-okdir"];

/// `warden_state_rule._BOUNDARY`.
const BOUNDARY: &[u8] = b"/ \t\n\r'\"`;&|()<>:,";

/// `warden_state_rule.refusal`.
pub fn warden_state_refusal(dir: &str) -> String {
    format!("the warden's own state is under {dir}; only the operator writes there.")
}

/// `warden_state_rule.WARDEN_READ_REFUSAL`.
pub const WARDEN_READ_REFUSAL: &str = "this is the warden's own folder. Only the operator reads it.";

/// One protected path as written and its spellings.
struct Entry {
    name: String,
    forms: Vec<String>,
}

fn push_new(out: &mut Vec<String>, s: String) {
    if !out.contains(&s) {
        out.push(s);
    }
}

fn under(p: &str, top: &str) -> bool {
    p == top || p.starts_with(&format!("{}/", top.trim_end_matches('/')))
}

/// `warden_state_rule._names_text`.
fn names_text(text: &str, top: &str) -> bool {
    let _f = frame();
    let mut start = 0;
    while let Some(k) = text[start..].find(top) {
        let i = start + k;
        let j = i + top.len();
        if j == text.len() || BOUNDARY.contains(&text.as_bytes()[j]) {
            return true;
        }
        start = i + 1;
        while !text.is_char_boundary(start) {
            start += 1;
        }
    }
    false
}

/// `warden_state_rule._link_sources`.
fn link_sources(words: &[String]) -> Vec<String> {
    let _f = frame();
    let head = basename(&words[0]);
    let args = &words[1..];
    if head == "cp" {
        let mut linked = false;
        for w in args {
            if w == "--" {
                break;
            }
            if w == "--link" || w == "--symbolic-link" {
                linked = true;
            } else if w.starts_with('-') && !w.starts_with("--") && (w.contains('l') || w.contains('s')) {
                linked = true;
            }
        }
        if !linked {
            return vec![];
        }
    } else if head != "ln" {
        return vec![];
    }
    let mut out = Vec::new();
    let mut flags = true;
    for w in args {
        if flags && w == "--" {
            flags = false;
        } else if flags && w.starts_with('-') && w != "-" {
            continue;
        } else {
            out.push(w.clone());
        }
    }
    out
}

fn is_env_assign(tok: &str) -> bool {
    let b = tok.as_bytes();
    if b.is_empty() || !(b[0].is_ascii_alphabetic() || b[0] == b'_') {
        return false;
    }
    for &c in &b[1..] {
        if c == b'=' {
            return true;
        }
        if !(c.is_ascii_alphanumeric() || c == b'_') {
            return false;
        }
    }
    false
}

impl Runner {
    /// `warden_state_rule.data_dirs`.
    fn state_data_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut dirs = Vec::new();
        if basename(&self.root) == "warden" {
            dirs.push(path_parent(&self.root));
        }
        dirs.extend(self.guarded_data_dirs()?);
        let mut out = Vec::new();
        for d in dirs {
            push_new(&mut out, normpath(&self.expanduser(&d)?));
        }
        Ok(out)
    }

    /// `warden_state_rule.protected_dirs`.
    fn protected_dirs(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut out = vec![normpath(&self.expanduser(&self.root)?)];
        for d in self.state_data_dirs()? {
            for part in STATE_PARTS {
                push_new(&mut out, format!("{d}/{part}"));
            }
        }
        Ok(out)
    }

    /// `warden_state_rule._named_roots`.
    fn state_named_roots(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut out = self.state_data_dirs()?;
        let warden = normpath(&self.expanduser(&self.root)?);
        if basename(&warden) != "warden" {
            push_new(&mut out, warden);
        }
        Ok(out)
    }

    /// `warden_state_rule._entries`.
    fn state_entries(&self, paths: Vec<String>) -> R<Vec<Entry>> {
        let _f = frame();
        let mut out = Vec::with_capacity(paths.len());
        for p in paths {
            let forms = self.state_spell(&p)?;
            out.push(Entry { name: p, forms });
        }
        Ok(out)
    }

    /// `warden_state_rule._spell`.
    fn state_spell(&self, p: &str) -> R<Vec<String>> {
        let _f = frame();
        let mut out = vec![p.to_string()];
        push_new(&mut out, self.realpath(p)?);
        Ok(out)
    }

    /// `warden_state_rule._placed`.
    pub(super) fn state_placed(&self, raw: &str, cwd: &str) -> R<Vec<String>> {
        let _f = frame();
        let word = self.expand_home(raw)?;
        let mut out = Vec::new();
        let typed = normpath(&self.expanduser(&word)?);
        if isabs(&typed) {
            out.push(typed);
        }
        let base = if cwd.is_empty() { self.getwd()? } else { cwd.to_string() };
        if let Some(resolved) = self.resolve_path(&word, Some(&base))? {
            push_new(&mut out, resolved);
        }
        push_new(&mut out, normpath(&join2(&base, &self.expanduser(&word)?)));
        Ok(out)
    }

    /// `warden_state_rule._hit_of`.
    fn state_hit_of(&self, spellings: &[String], entries: &[Entry], above: bool) -> Option<String> {
        let _f = frame();
        for e in entries {
            for f in &e.forms {
                for s in spellings {
                    if under(s, f) || (above && under(f, s)) {
                        return Some(e.name.clone());
                    }
                }
            }
        }
        None
    }

    /// `warden_state_rule._names`.
    fn state_names(&self, command: &str, cwd: &str, forms: &[String]) -> R<bool> {
        let _f = frame();
        let g = fixed_floor_guard(forms.iter().map(|f| path_str(f)).collect());
        let expanded = self.expand_home(command)?;
        for f in forms {
            if names_text(&expanded, f) {
                return Ok(true);
            }
        }
        if !cwd.is_empty() && self.path_in_floor(".", cwd, &g)? {
            return Ok(true);
        }
        Ok(self.shell_hit(command, cwd, &g)?.0)
    }

    /// `warden_state_rule._shell_scan`.
    pub(super) fn state_shell_scan(&self, command: &str) -> R<(bool, Vec<String>)> {
        let _f = frame();
        let d = self.decompose(command)?;
        if !d.ok {
            return Ok((false, vec![]));
        }
        let mut links = Vec::new();
        for text in &d.commands {
            let words = match shlex_split(text) {
                Ok(w) => w,
                Err(_) => return Ok((false, vec![])),
            };
            let mut i = 0;
            while i < words.len() && is_env_assign(&words[i]) {
                i += 1;
            }
            if i == words.len() {
                continue;
            }
            let head = basename(&words[i]);
            if crate::dialect_gen::WRITERS.iter().any(|(n, _)| *n == head) {
                links.extend(link_sources(&words[i..]));
                continue;
            }
            if !READ_ONLY.contains(&head) {
                return Ok((false, vec![]));
            }
            if head == "find" && words[i + 1..].iter().any(|w| FIND_ACTIONS.contains(&w.as_str())) {
                return Ok((false, vec![]));
            }
        }
        Ok((true, links))
    }

    /// `warden_state_rule._shell`.
    fn state_shell(
        &self,
        command: &str,
        cwd: &str,
        entries: &[Entry],
        named: &[Entry],
        env: &Envelope,
    ) -> R<Option<String>> {
        let _f = frame();
        let mut hit_root = None;
        for n in named {
            if self.state_names(command, cwd, &n.forms)? {
                hit_root = Some(n.name.clone());
                break;
            }
        }
        let Some(hit_root) = hit_root else { return Ok(None) };
        // Whether the line names a data dir is asked of the whole line, data
        // included: text the line writes can come back on the same line
        // (xargs -a f, $(cat f)) as a path it writes to. Where it writes is
        // placed from the line with its data cut out (security O45).
        let cut = self.dataless(command);
        let command = cut.as_str();
        let step = Object::new().with("type", "shell").with("command", command);
        let stage = Stage::new(self, env, Value::Null, false);
        let Some(writes) = stage.step_write_paths(&step)? else { return Ok(Some(hit_root)) };
        let (known, links) = self.state_shell_scan(command)?;
        if !known {
            return Ok(Some(hit_root));
        }
        for w in writes.iter().chain(links.iter()) {
            if !isabs(&self.expanduser(w)?) && cwd.is_empty() {
                return Ok(Some(hit_root));
            }
            let placed = self.state_placed(w, cwd)?;
            if let Some(got) = self.state_hit_of(&placed, entries, true) {
                return Ok(Some(got));
            }
        }
        Ok(None)
    }

    fn warden_state_body(&self, cwd: &str, rec: Option<&Record>, env: &Envelope) -> R<Option<String>> {
        let Some(rec) = rec else { return Ok(None) };
        match rec.step_type.as_str() {
            "file_write" => {
                let entries = self.state_entries(self.protected_dirs()?)?;
                let placed = self.state_placed(&rec.path, cwd)?;
                Ok(self.state_hit_of(&placed, &entries, true))
            }
            "shell" => {
                let entries = self.state_entries(self.protected_dirs()?)?;
                let named = self.state_entries(self.state_named_roots()?)?;
                self.state_shell(&rec.command, cwd, &entries, &named, env)
            }
            "mcp" => {
                let entries = self.state_entries(self.protected_dirs()?)?;
                if !cwd.is_empty() {
                    let placed = self.state_placed(".", cwd)?;
                    if let Some(got) = self.state_hit_of(&placed, &entries, false) {
                        return Ok(Some(got));
                    }
                }
                let base = if cwd.is_empty() { "/" } else { cwd };
                let mut strings = Vec::new();
                py_strings(&rec.arguments_value(), 0, &mut strings);
                for v in &strings {
                    let placed = self.state_placed(v, base)?;
                    if let Some(got) = self.state_hit_of(&placed, &entries, false) {
                        return Ok(Some(got));
                    }
                }
                Ok(None)
            }
            _ => Ok(None),
        }
    }

    /// `warden_state_rule.warden_state_hit`: the protected path a tool call
    /// writes, as written, or None. Any error is a hit on the warden root.
    pub fn warden_state_hit(&self, cwd: &str, rec: Option<&Record>, env: &Envelope) -> R<Option<String>> {
        let _f = frame();
        match catch(self.warden_state_body(cwd, rec, env))? {
            Ok(v) => Ok(v),
            Err(_) => self.first_protected(),
        }
    }

    /// `warden_state_rule._warden_read_forms`: the warden root in force and
    /// the warden dir under each data home, each as written and as the OS
    /// resolves it.
    fn warden_read_forms(&self) -> R<Vec<String>> {
        let _f = frame();
        let mut tops = vec![normpath(&self.expanduser(&path_str(&self.root))?)];
        for d in self.guarded_under("warden")? {
            push_new(&mut tops, normpath(&d));
        }
        let mut out = Vec::new();
        for t in tops {
            for s in self.state_spell(&t)? {
                push_new(&mut out, s);
            }
        }
        Ok(out)
    }

    /// `warden_state_rule.warden_read_hit`: a call reads the warden's own
    /// folder: a file-read tool's path under it, a shell word or redirect
    /// the line touches placed under it, or a shell line run from inside
    /// it. The caller passes the line with its data cut out. Any error is a
    /// hit.
    pub fn warden_read_hit(&self, cwd: &str, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        match catch(self.warden_read_body(cwd, rec))? {
            Ok(h) => Ok(h),
            Err(_) => Ok(true),
        }
    }

    fn warden_read_body(&self, cwd: &str, rec: Option<&Record>) -> R<bool> {
        let Some(rec) = rec else {
            return Ok(false);
        };
        let forms = self.warden_read_forms()?;
        match rec.step_type.as_str() {
            "file_read" => {
                let entries: Vec<Entry> = forms.iter().map(|f| Entry { name: f.clone(), forms: vec![f.clone()] }).collect();
                let placed = self.state_placed(&rec.path, cwd)?;
                Ok(self.state_hit_of(&placed, &entries, false).is_some())
            }
            "shell" => {
                let g = fixed_floor_guard(forms.iter().map(|f| path_str(f)).collect());
                if !cwd.is_empty() && self.path_in_floor(".", cwd, &g)? {
                    return Ok(true);
                }
                Ok(self.shell_hit(&rec.command, cwd, &g)?.0)
            }
            _ => Ok(false),
        }
    }

    /// `warden_state_rule._first_protected`.
    fn first_protected(&self) -> R<Option<String>> {
        let _f = frame();
        Ok(Some(match catch(self.protected_dirs())? {
            Ok(v) => v[0].clone(),
            Err(_) => self.root.clone(),
        }))
    }
}
