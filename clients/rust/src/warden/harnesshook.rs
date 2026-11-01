//! `harness_hook_rule`: the invariant that no agent switches off or rewires
//! its harness's hooks (Claude Code settings.json/settings.local.json and
//! managed settings, Codex hooks.json and config.toml).
//!
//! Port of `src/opendaisugi/harness_hook_rule.py` and Go's
//! `clients/go/internal/warden/harnesshook.go`. Runs as a core invariant in
//! both `audit` and `enforce` modes so no agent can disarm its own warden.

use super::envelope::Envelope;
use super::frames::frame;
use super::paths::{basename, isabs, join2, normpath, path_parent};
use super::predicate::Stage;
use super::pyjson::{Object, Value};
use super::record::{py_strings, Record};
use super::{catch, Runner, R};
use std::collections::{BTreeMap, HashSet};
use std::io::Read;

pub const CLAUDE_HOOK_REFUSAL: &str = "this is Claude Code's settings, and the change touches its hooks, disableAllHooks or env. Edit it yourself.";
pub const CODEX_HOOK_REFUSAL: &str = "this is Codex's hook config, or a config key that turns its hooks on or off. Edit it yourself.";

const CLAUDE_MANAGED: &str = "/etc/claude-code";
const CLAUDE_MANAGED_FILE: &str = "/etc/claude-code/managed-settings.json";
const CLAUDE_MANAGED_DIR: &str = "/etc/claude-code/managed-settings.d";
const CODEX_SYSTEM: &str = "/etc/codex";
const HOOK_READ_MAX: usize = 4 * 1024 * 1024;
const CLAUDE_SETTINGS_NAMES: [&str; 2] = ["settings.json", "settings.local.json"];

fn is_claude_settings_name(n: &str) -> bool {
    n == "settings.json" || n == "settings.local.json"
}

fn push_new(out: &mut Vec<String>, s: String) {
    if !out.contains(&s) {
        out.push(s);
    }
}

fn path_parts(p: &str) -> Vec<&str> {
    p.split('/').filter(|s| !s.is_empty()).collect()
}

/// Strict RFC 8259 JSON parser that rejects duplicate object keys and
/// non-standard tokens (NaN, Infinity, trailing commas), matching Python's
/// `json.loads(..., parse_constant=reject, object_pairs_hook=reject_dup)`.
struct StrictJson<'a> {
    b: &'a [u8],
    i: usize,
}

#[derive(Debug, Clone, PartialEq)]
enum SJson {
    Null,
    Bool(bool),
    Num(String),
    Str(String),
    Arr(Vec<SJson>),
    Obj(BTreeMap<String, SJson>),
}

impl<'a> StrictJson<'a> {
    fn parse_strict(s: &'a str) -> Result<SJson, ()> {
        let mut p = StrictJson { b: s.as_bytes(), i: 0 };
        p.skip_ws();
        let v = p.parse_val(0)?;
        p.skip_ws();
        if p.i != p.b.len() {
            return Err(());
        }
        Ok(v)
    }

    fn skip_ws(&mut self) {
        while self.i < self.b.len() && matches!(self.b[self.i], b' ' | b'\t' | b'\r' | b'\n') {
            self.i += 1;
        }
    }

    fn peek(&self) -> Option<u8> {
        self.b.get(self.i).copied()
    }

    fn parse_val(&mut self, depth: usize) -> Result<SJson, ()> {
        if depth > 128 {
            return Err(());
        }
        self.skip_ws();
        match self.peek().ok_or(())? {
            b'{' => self.parse_obj(depth + 1),
            b'[' => self.parse_arr(depth + 1),
            b'"' => Ok(SJson::Str(self.parse_str()?)),
            b't' => {
                if self.b[self.i..].starts_with(b"true") {
                    self.i += 4;
                    Ok(SJson::Bool(true))
                } else {
                    Err(())
                }
            }
            b'f' => {
                if self.b[self.i..].starts_with(b"false") {
                    self.i += 5;
                    Ok(SJson::Bool(false))
                } else {
                    Err(())
                }
            }
            b'n' => {
                if self.b[self.i..].starts_with(b"null") {
                    self.i += 4;
                    Ok(SJson::Null)
                } else {
                    Err(())
                }
            }
            b'-' | b'0'..=b'9' => self.parse_num(),
            _ => Err(()),
        }
    }

    fn parse_obj(&mut self, depth: usize) -> Result<SJson, ()> {
        self.i += 1; // '{'
        self.skip_ws();
        let mut map = BTreeMap::new();
        if self.peek() == Some(b'}') {
            self.i += 1;
            return Ok(SJson::Obj(map));
        }
        loop {
            self.skip_ws();
            if self.peek() != Some(b'"') {
                return Err(());
            }
            let k = self.parse_str()?;
            if map.contains_key(&k) {
                return Err(()); // reject duplicate keys fail-closed
            }
            self.skip_ws();
            if self.peek() != Some(b':') {
                return Err(());
            }
            self.i += 1;
            let v = self.parse_val(depth)?;
            map.insert(k, v);
            self.skip_ws();
            match self.peek() {
                Some(b',') => {
                    self.i += 1;
                }
                Some(b'}') => {
                    self.i += 1;
                    return Ok(SJson::Obj(map));
                }
                _ => return Err(()),
            }
        }
    }

    fn parse_arr(&mut self, depth: usize) -> Result<SJson, ()> {
        self.i += 1; // '['
        self.skip_ws();
        let mut arr = Vec::new();
        if self.peek() == Some(b']') {
            self.i += 1;
            return Ok(SJson::Arr(arr));
        }
        loop {
            arr.push(self.parse_val(depth)?);
            self.skip_ws();
            match self.peek() {
                Some(b',') => self.i += 1,
                Some(b']') => {
                    self.i += 1;
                    return Ok(SJson::Arr(arr));
                }
                _ => return Err(()),
            }
        }
    }

    fn parse_str(&mut self) -> Result<String, ()> {
        // Delegate decoded string extraction to serde_json on the exact slice
        // so surrogate pairs and escapes match RFC 8259 strictly.
        let start = self.i;
        self.i += 1; // opening '"'
        while self.i < self.b.len() {
            match self.b[self.i] {
                b'\\' => {
                    self.i += 2;
                    if self.i > self.b.len() {
                        return Err(());
                    }
                }
                b'"' => {
                    self.i += 1;
                    let slice = std::str::from_utf8(&self.b[start..self.i]).map_err(|_| ())?;
                    return serde_json::from_str::<String>(slice).map_err(|_| ());
                }
                0x00..=0x1f => return Err(()),
                _ => self.i += 1,
            }
        }
        Err(())
    }

    fn parse_num(&mut self) -> Result<SJson, ()> {
        let start = self.i;
        if self.peek() == Some(b'-') {
            self.i += 1;
        }
        match self.peek() {
            Some(b'0') => self.i += 1,
            Some(b'1'..=b'9') => {
                self.i += 1;
                while self.peek().is_some_and(|c| c.is_ascii_digit()) {
                    self.i += 1;
                }
            }
            _ => return Err(()),
        }
        if self.peek() == Some(b'.') {
            self.i += 1;
            if !self.peek().is_some_and(|c| c.is_ascii_digit()) {
                return Err(());
            }
            while self.peek().is_some_and(|c| c.is_ascii_digit()) {
                self.i += 1;
            }
        }
        if matches!(self.peek(), Some(b'e' | b'E')) {
            self.i += 1;
            if matches!(self.peek(), Some(b'+' | b'-')) {
                self.i += 1;
            }
            if !self.peek().is_some_and(|c| c.is_ascii_digit()) {
                return Err(());
            }
            while self.peek().is_some_and(|c| c.is_ascii_digit()) {
                self.i += 1;
            }
        }
        let raw = std::str::from_utf8(&self.b[start..self.i]).map_err(|_| ())?;
        // Normalize via f64/i64 equality? Keep canonical serde_json::Number text
        // so 1 and 1.0 or formatting stay consistent.
        Ok(SJson::Num(raw.to_string()))
    }
}

fn claude_guarded(text: &str, present: bool) -> Result<BTreeMap<String, SJson>, ()> {
    let mut out = BTreeMap::new();
    if !present {
        return Ok(out);
    }
    let SJson::Obj(map) = StrictJson::parse_strict(text)? else {
        return Err(());
    };
    for (k, v) in map {
        if k == "env" || k.to_ascii_lowercase().contains("hook") {
            out.insert(k, v);
        }
    }
    Ok(out)
}

fn read_current(path: &str) -> Result<(String, bool), ()> {
    let mut f = match std::fs::File::open(path) {
        Ok(f) => f,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok((String::new(), false)),
        Err(e) if e.raw_os_error() == Some(libc::ENOTDIR) => return Ok((String::new(), false)),
        Err(_) => return Err(()),
    };
    let mut buf = Vec::new();
    f.by_ref()
        .take((HOOK_READ_MAX + 1) as u64)
        .read_to_end(&mut buf)
        .map_err(|_| ())?;
    if buf.len() > HOOK_READ_MAX {
        return Err(());
    }
    let text = String::from_utf8(buf).map_err(|_| ())?;
    Ok((text, true))
}

fn hook_str<'a>(o: &'a Object, keys: &[&str]) -> Option<&'a str> {
    for k in keys {
        if let Value::Str(s) = o.value(k) {
            return Some(s.as_str());
        }
    }
    None
}

fn hook_bool(o: &Object, keys: &[&str]) -> Option<bool> {
    for k in keys {
        if let Some(v) = o.get(k) {
            return match v {
                Value::Bool(b) => Some(*b),
                _ => None,
            };
        }
    }
    Some(false)
}

fn apply_edit(text: &str, old: &str, repl: &str, every: bool) -> String {
    if old.is_empty() {
        return if text.is_empty() {
            repl.to_string()
        } else {
            text.to_string()
        };
    }
    if every {
        text.replace(old, repl)
    } else {
        text.replacen(old, repl, 1)
    }
}

fn compute_new_text(p: &Object, old: &str) -> Result<String, ()> {
    let Value::Obj(inp) = p.value("tool_input") else {
        return Err(());
    };
    let Value::Str(tool) = p.value("tool_name") else {
        return Err(());
    };
    let mut base = old.to_string();
    match tool.as_str() {
        "Write" | "write" => {
            let c = hook_str(inp, &["content"]).ok_or(())?;
            Ok(c.to_string())
        }
        "Edit" | "edit" => {
            let o = hook_str(inp, &["old_string", "oldString"]).ok_or(())?;
            let n = hook_str(inp, &["new_string", "newString"]).ok_or(())?;
            let every = hook_bool(inp, &["replace_all", "replaceAll"]).ok_or(())?;
            Ok(apply_edit(&base, o, n, every))
        }
        "MultiEdit" => {
            let Value::List(edits) = inp.value("edits") else {
                return Err(());
            };
            for e in edits {
                let Value::Obj(eo) = e else { return Err(()) };
                let o = hook_str(eo, &["old_string"]).ok_or(())?;
                let n = hook_str(eo, &["new_string"]).ok_or(())?;
                let every = hook_bool(eo, &["replace_all"]).ok_or(())?;
                base = apply_edit(&base, o, n, every);
            }
            Ok(base)
        }
        _ => Err(()),
    }
}

fn tool_write_keeps_hooks(p: &Object, path: &str, kind: &str) -> bool {
    if kind == "codex-hooks" || kind == "codex-toml" {
        // Codex hooks.json is always denied; codex-toml fails closed unless parsed.
        return false;
    }
    let Ok((old, present)) = read_current(path) else {
        return false;
    };
    let Ok(next) = compute_new_text(p, &old) else {
        return false;
    };
    let Ok(a) = claude_guarded(&old, present) else {
        return false;
    };
    let Ok(b) = claude_guarded(&next, true) else {
        return false;
    };
    a == b
}

impl Runner {
    fn claude_dirs(&self) -> R<Vec<String>> {
        let mut out = Vec::new();
        if let Some(v) = self.env.get("CLAUDE_CONFIG_DIR") {
            if !v.is_empty() && isabs(v) {
                push_new(&mut out, normpath(v));
            }
        }
        let home = self.expanduser("~")?;
        push_new(&mut out, normpath(&join2(&home, ".claude")));
        Ok(out)
    }

    fn codex_dirs(&self) -> R<Vec<String>> {
        let mut out = Vec::new();
        if let Some(v) = self.env.get("CODEX_HOME") {
            if !v.is_empty() && isabs(v) {
                push_new(&mut out, normpath(v));
            }
        }
        let home = self.expanduser("~")?;
        push_new(&mut out, normpath(&join2(&home, ".codex")));
        push_new(&mut out, CODEX_SYSTEM.to_string());
        Ok(out)
    }

    fn hook_kind_of(&self, path: &str) -> R<Option<&'static str>> {
        let p = normpath(path);
        let parts = path_parts(&p);
        let n = parts.len();
        if n >= 2 && parts[n - 2] == ".claude" && is_claude_settings_name(parts[n - 1]) {
            return Ok(Some("claude"));
        }
        let parent = path_parent(&p);
        let name = basename(&p);
        if self.claude_dirs()?.iter().any(|d| d == &parent) && is_claude_settings_name(name) {
            return Ok(Some("claude"));
        }
        if p == CLAUDE_MANAGED_FILE || p.starts_with(&format!("{CLAUDE_MANAGED_DIR}/")) {
            return Ok(Some("claude"));
        }
        let in_codex =
            (n >= 2 && parts[n - 2] == ".codex") || self.codex_dirs()?.iter().any(|d| d == &parent);
        if in_codex && name == "hooks.json" {
            return Ok(Some("codex-hooks"));
        }
        if in_codex && name.ends_with(".toml") {
            return Ok(Some("codex-toml"));
        }
        Ok(None)
    }

    fn hook_known_files(&self, cwd: &str) -> R<Vec<String>> {
        let mut out = Vec::new();
        for d in self.claude_dirs()? {
            for n in CLAUDE_SETTINGS_NAMES {
                out.push(join2(&d, n));
            }
        }
        out.push(CLAUDE_MANAGED_FILE.to_string());
        out.push(CLAUDE_MANAGED_DIR.to_string());
        for d in self.codex_dirs()? {
            out.push(join2(&d, "hooks.json"));
            out.push(join2(&d, "config.toml"));
        }
        if !cwd.is_empty() && isabs(cwd) {
            for n in CLAUDE_SETTINGS_NAMES {
                out.push(join2(&join2(cwd, ".claude"), n));
            }
            out.push(join2(&join2(cwd, ".codex"), "hooks.json"));
            out.push(join2(&join2(cwd, ".codex"), "config.toml"));
        }
        Ok(out)
    }

    fn hook_kind_any(&self, raw: &str, cwd: &str) -> R<Option<&'static str>> {
        let _f = frame();
        let placed = self.state_placed(raw, cwd)?;
        for s in &placed {
            for form in [s.clone(), self.realpath(s)?] {
                if let Some(k) = self.hook_kind_of(&form)? {
                    return Ok(Some(k));
                }
            }
        }
        let mut real_set: HashSet<String> = HashSet::new();
        for s in &placed {
            real_set.insert(self.realpath(s)?);
        }
        for f in self.hook_known_files(cwd)? {
            if let Some(k) = self.hook_kind_of(&f)? {
                if real_set.contains(&self.realpath(&f)?) {
                    return Ok(Some(k));
                }
            }
        }
        Ok(None)
    }

    fn hook_above(&self, form: &str, cwd: &str) -> R<Option<&'static str>> {
        let top = format!("{}/", form.trim_end_matches('/'));
        let mut claude_all = self.claude_dirs()?;
        claude_all.push(CLAUDE_MANAGED.to_string());
        for d in claude_all {
            for dd in [d.clone(), self.realpath(&d)?] {
                if format!("{dd}/").starts_with(&top) {
                    return Ok(Some("claude"));
                }
            }
        }
        for d in self.codex_dirs()? {
            for dd in [d.clone(), self.realpath(&d)?] {
                if format!("{dd}/").starts_with(&top) {
                    return Ok(Some("codex-hooks"));
                }
            }
        }
        if !cwd.is_empty() && isabs(cwd) {
            if form == normpath(&join2(cwd, ".claude")) {
                return Ok(Some("claude"));
            }
            if form == normpath(&join2(cwd, ".codex")) {
                return Ok(Some("codex-hooks"));
            }
        }
        Ok(None)
    }

    fn hook_text_mentions(&self, text: &str) -> Option<&'static str> {
        let expanded = self.expand_home(text).unwrap_or_else(|_| text.to_string());
        if expanded.contains(".claude/settings.json")
            || expanded.contains(".claude/settings.local.json")
            || expanded.contains(CLAUDE_MANAGED_FILE)
            || expanded.contains(CLAUDE_MANAGED_DIR)
        {
            return Some("claude");
        }
        if expanded.contains(".codex/hooks.json") || expanded.contains(".codex/config.toml") {
            return Some("codex-hooks");
        }
        None
    }

    fn hook_shell_hit(&self, command: &str, cwd: &str, env: &Envelope) -> R<Option<&'static str>> {
        let _f = frame();
        let named = self.hook_text_mentions(command);
        let step = Object::new().with("type", "shell").with("command", command);
        let stage = Stage::new(self, env, Value::Null, false);
        let Some(writes) = stage.step_write_paths(&step)? else {
            return Ok(named);
        };
        let (ok, links) = self.state_shell_scan(command)?;
        if named.is_some() && !ok {
            return Ok(named);
        }
        for w in writes.iter().chain(links.iter()) {
            if !isabs(&self.expanduser(w)?) && cwd.is_empty() {
                if named.is_some() {
                    return Ok(named);
                }
                continue;
            }
            if let Some(k) = self.hook_kind_any(w, cwd)? {
                return Ok(Some(k));
            }
            for s in self.state_placed(w, cwd)? {
                for form in [s.clone(), self.realpath(&s)?] {
                    if let Some(k) = self.hook_above(&form, cwd)? {
                        return Ok(Some(k));
                    }
                }
            }
        }
        Ok(None)
    }

    /// Core invariant: refuses any write, edit, or shell command that modifies
    /// Claude Code or Codex hook configuration. Fails closed on any error.
    pub fn hook_config_hit(
        &self,
        p: &Object,
        cwd: &str,
        rec: Option<&Record>,
        env: &Envelope,
    ) -> R<Option<&'static str>> {
        let _f = frame();
        match catch(self.hook_config_body(p, cwd, rec, env))? {
            Ok(res) => Ok(res),
            Err(_) => Ok(Some(CLAUDE_HOOK_REFUSAL)),
        }
    }

    fn hook_config_body(
        &self,
        p: &Object,
        cwd: &str,
        rec: Option<&Record>,
        env: &Envelope,
    ) -> R<Option<&'static str>> {
        let Some(rec) = rec else { return Ok(None) };
        let mut kind: Option<&'static str> = None;
        match rec.step_type.as_str() {
            "file_write" => {
                kind = self.hook_kind_any(&rec.path, cwd)?;
                if let Some(k) = kind {
                    let placed = if isabs(&rec.path) {
                        rec.path.clone()
                    } else {
                        let base = if cwd.is_empty() { "/" } else { cwd };
                        join2(base, &rec.path)
                    };
                    if tool_write_keeps_hooks(p, &placed, k) {
                        kind = None;
                    }
                }
            }
            "shell" => {
                kind = self.hook_shell_hit(&rec.command, cwd, env)?;
            }
            "mcp" => {
                let mut strings = Vec::new();
                py_strings(&rec.arguments_value(), 0, &mut strings);
                for v in &strings {
                    if let Some(k) = self.hook_text_mentions(v) {
                        kind = Some(k);
                        break;
                    }
                }
            }
            _ => {}
        }
        Ok(match kind {
            None => None,
            Some("claude") => Some(CLAUDE_HOOK_REFUSAL),
            Some(_) => Some(CODEX_HOOK_REFUSAL),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn strict_json_rejects_nan_and_duplicate_keys() {
        assert!(claude_guarded(r#"{"hooks":{},"theme":"dark"}"#, true).is_ok());
        assert!(claude_guarded(r#"{"hooks":NaN}"#, true).is_err());
        assert!(claude_guarded(r#"{"hooks":{},"hooks":{"PreToolUse":[]}}"#, true).is_err());
        assert!(claude_guarded("not json", true).is_err());
    }

    #[test]
    fn claude_settings_edit_keeps_or_refuses_hooks_and_env() {
        let dir = std::env::temp_dir().join(format!("daisugi-hh-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let settings = dir.join(".claude").join("settings.json");
        std::fs::create_dir_all(settings.parent().unwrap()).unwrap();
        std::fs::write(&settings, r#"{"hooks":{"PreToolUse":["w"]},"theme":"light"}"#).unwrap();

        // Benign theme edit preserves hooks -> allowed.
        let ok_edit = Object::new()
            .with("tool_name", "Edit")
            .with(
                "tool_input",
                Object::new()
                    .with("old_string", r#""theme":"light""#)
                    .with("new_string", r#""theme":"dark""#),
            );
        assert!(tool_write_keeps_hooks(&ok_edit, settings.to_str().unwrap(), "claude"));

        // Dropping hooks -> refused.
        let drop_hooks = Object::new()
            .with("tool_name", "Write")
            .with("tool_input", Object::new().with("content", r#"{"theme":"dark"}"#));
        assert!(!tool_write_keeps_hooks(&drop_hooks, settings.to_str().unwrap(), "claude"));

        // Setting disableAllHooks -> refused.
        let disable_hooks = Object::new()
            .with("tool_name", "Write")
            .with(
                "tool_input",
                Object::new().with(
                    "content",
                    r#"{"hooks":{"PreToolUse":["w"]},"disableAllHooks":true}"#,
                ),
            );
        assert!(!tool_write_keeps_hooks(&disable_hooks, settings.to_str().unwrap(), "claude"));

        // Modifying env -> refused.
        let add_env = Object::new()
            .with("tool_name", "Write")
            .with(
                "tool_input",
                Object::new().with(
                    "content",
                    r#"{"hooks":{"PreToolUse":["w"]},"env":{"FOO":"1"}}"#,
                ),
            );
        assert!(!tool_write_keeps_hooks(&add_env, settings.to_str().unwrap(), "claude"));

        // Codex hooks.json -> always refused.
        assert!(!tool_write_keeps_hooks(&ok_edit, settings.to_str().unwrap(), "codex-hooks"));

        let _ = std::fs::remove_dir_all(&dir);
    }
}
