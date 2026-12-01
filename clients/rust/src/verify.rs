//! Port of `opendaisugi/verify.py`: the permission stage, delegation
//! safety, the predicate-algebra stage, and the `_verify` pipeline
//! orchestration (short-circuit order between stages).

use crate::glob_engine;
use crate::interpreter_parse::parse_interpreter;
use crate::models::{self, ActionPlan, Envelope, Permission, Step, StepKind};
use crate::predicate::{self, Expr};
use crate::shell_decompose::ShellParser;
use crate::subsumption;
use crate::warden::pyjson::Value as PValue;
use crate::violation::{kv, Violation};
use crate::z3_bridge::Vacuity;
use crate::z3_checks;
use crate::warden::py::text::{repr, repr_list};
use serde_json::Value;
use std::sync::OnceLock;

const MAX_INTERPRETER_DEPTH: u32 = 4;

fn metachar_re() -> &'static regex::Regex {
    static RE: OnceLock<regex::Regex> = OnceLock::new();
    RE.get_or_init(|| regex::Regex::new(r"[;|&`<>\n\r]|\$\(").unwrap())
}

/// `_SHELL_METACHAR_RE.search(command)` exposed for fixture testing.
pub fn shell_metachar_hit(command: &str) -> bool {
    metachar_re().is_match(command)
}

/// `_extract_shell_head`.
pub fn extract_shell_head(stripped: &str) -> Option<String> {
    if stripped.is_empty() || stripped.starts_with('#') {
        return None;
    }
    // Split by shell rules, as parse_interpreter does; unbalanced quotes fall
    // back to whitespace words.
    let tokens = crate::interpreter_parse::shlex_split(stripped)
        .unwrap_or_else(|_| stripped.split_whitespace().map(str::to_string).collect());
    let i = crate::interpreter_parse::leading_assignments(&tokens);
    tokens.get(i).cloned()
}

/// A str value of a detail dict.
fn sv(s: &str) -> PValue {
    PValue::Str(s.to_string())
}

/// An int value of a detail dict.
fn iv(n: u32) -> PValue {
    PValue::Int(n.to_string())
}

/// `_check_shell_accesses`: every file a shell line reads or writes faces the
/// envelope's file scopes (SG-1 to SG-6).
fn check_shell_accesses(command: &str, step_id: &str, perms: &Permission, base: Option<&str>) -> Vec<Violation> {
    let acc = crate::dialect::shell_accesses(command, base);
    let mut out = Vec::new();
    for (verb, scope_name, noun, accesses, scope) in [
        ("writes", "file_write", "write", &acc.writes, &perms.file_write),
        ("reads", "file_read", "read", &acc.reads, &perms.file_read),
    ] {
        for a in accesses {
            let path = &a.path;
            let (message, detail, remediation);
            if a.tree {
                if glob_engine::covers_tree(path, scope) {
                    continue;
                }
                message = format!(
                    "Step '{step_id}' shell {verb} under '{path}' (recursive) outside {scope_name} scope {}",
                    repr_list(scope)
                );
                detail = kv(&[("step", sv(step_id)), (&format!("shell_{noun}_tree"), sv(path))]);
                remediation = format!("Add '{path}/**' to permissions.{scope_name}");
            } else {
                if glob_engine::path_matches_any(path, scope) {
                    continue;
                }
                if a.via == "redirect" {
                    message = format!(
                        "Step '{step_id}' shell redirect {verb} '{path}' outside {scope_name} scope {}",
                        repr_list(scope)
                    );
                    detail = kv(&[("step", sv(step_id)), (&format!("redirect_{noun}"), sv(path))]);
                } else {
                    message = format!(
                        "Step '{step_id}' shell {verb} '{path}' outside {scope_name} scope {}",
                        repr_list(scope)
                    );
                    detail = kv(&[("step", sv(step_id)), (&format!("shell_{noun}"), sv(path))]);
                }
                remediation = format!("Add '{path}' (or a covering glob) to permissions.{scope_name}");
            }
            out.push(Violation::step("permissions", step_id.to_string()).msg(message).with(detail, Some(remediation)));
        }
    }
    for (noun, scope_name, unknown, scope) in [
        ("write", "file_write", &acc.writes_unknown, &perms.file_write),
        ("read", "file_read", &acc.reads_unknown, &perms.file_read),
    ] {
        let Some(why) = unknown else { continue };
        if glob_engine::covers_everything(scope) {
            continue;
        }
        out.push(
            Violation::step("permissions", step_id.to_string())
                .msg(format!(
                    "Step '{step_id}' shell {noun} targets cannot be placed ({why}) and {scope_name} scope {} is not everything",
                    repr_list(scope)
                ))
                .with(
                    kv(&[("step", sv(step_id)), (&format!("shell_{noun}s_unknown"), sv(why))]),
                    Some(format!("Name each file the command {noun}s, without xargs, globs or variables")),
                ),
        );
    }
    out
}

/// The suffix a message takes inside an interpreter payload.
fn depth_note(depth: u32) -> String {
    if depth > 0 {
        format!(" (inside interpreter at depth {depth})")
    } else {
        String::new()
    }
}

const AWK_HEADS: &[&str] = &["awk", "gawk", "mawk", "nawk"];
const AWK_KW_REGEX: &[&str] = &["return", "print", "printf", "if", "while", "else", "do", "in"];
const AWK_MAX_SCRIPT_BYTES: usize = 256 * 1024;

fn awk_inet_re() -> &'static regex::Regex {
    static RE: OnceLock<regex::Regex> = OnceLock::new();
    RE.get_or_init(|| regex::Regex::new(r"(?i)/(?:inet|inet4|inet6|dev/tcp|dev/udp)/").unwrap())
}

fn skip_awk_ws_and_comments(chars: &[char], mut i: usize) -> usize {
    let n = chars.len();
    while i < n {
        let c = chars[i];
        if matches!(c, ' ' | '\t' | '\r' | '\n') {
            i += 1;
        } else if c == '#' {
            while i < n && chars[i] != '\n' {
                i += 1;
            }
        } else {
            break;
        }
    }
    i
}

/// Return a refusal reason when an awk program uses shell or network primitives.
///
/// Detects:
/// - `system(...)` shell execution
/// - `| getline` piped command input
/// - `|` output pipes (distinct from logical `||` and regex alternation `/a|b/`)
/// - `|&` coprocess pipes
/// - `/inet/`, `/inet4/`, `/inet6/`, `/dev/tcp/`, `/dev/udp/` network sockets
/// - `@load` dynamic extension directives
pub fn audit_awk_program(prog: &str) -> Option<&'static str> {
    let chars: Vec<char> = prog.chars().collect();
    let n = chars.len();
    let mut i = 0;
    let mut prev = "start";
    while i < n {
        let c = chars[i];
        if matches!(c, ' ' | '\t' | '\r') {
            i += 1;
            continue;
        }
        if c == '\n' {
            prev = "op";
            i += 1;
            continue;
        }
        if c == '#' {
            while i < n && chars[i] != '\n' {
                i += 1;
            }
            continue;
        }
        if c == '"' {
            i += 1;
            let mut buf = String::new();
            while i < n && chars[i] != '"' {
                if chars[i] == '\\' && i + 1 < n {
                    buf.push(chars[i + 1]);
                    i += 2;
                } else {
                    buf.push(chars[i]);
                    i += 1;
                }
            }
            if i < n {
                i += 1;
            }
            if awk_inet_re().is_match(&buf) {
                return Some("/inet/ network socket primitive");
            }
            prev = "str";
            continue;
        }
        if c == '/' && matches!(prev, "start" | "op" | "kw_regex") {
            i += 1;
            let mut in_class = false;
            while i < n {
                let ch = chars[i];
                if ch == '\\' && i + 1 < n {
                    i += 2;
                    continue;
                }
                if ch == '[' && !in_class {
                    in_class = true;
                    i += 1;
                    continue;
                }
                if ch == ']' && in_class {
                    in_class = false;
                    i += 1;
                    continue;
                }
                if ch == '/' && !in_class {
                    i += 1;
                    break;
                }
                i += 1;
            }
            prev = "str";
            continue;
        }
        if c == '@' {
            let mut j = i + 1;
            while j < n && (chars[j].is_alphanumeric() || chars[j] == '_') {
                j += 1;
            }
            let directive: String = chars[i + 1..j].iter().collect();
            if directive == "load" {
                return Some("@load extension directive");
            }
            prev = "op";
            i = j;
            continue;
        }
        if c == '|' {
            if i + 1 < n && chars[i + 1] == '&' {
                return Some("|& coprocess pipe");
            }
            if i + 1 < n && chars[i + 1] == '|' {
                prev = "op";
                i += 2;
                continue;
            }
            let nxt = skip_awk_ws_and_comments(&chars, i + 1);
            let mut end = nxt;
            while end < n && (chars[end].is_alphanumeric() || chars[end] == '_') {
                end += 1;
            }
            let next_word: String = chars[nxt..end].iter().collect();
            if next_word == "getline" {
                return Some("piped getline command execution");
            }
            return Some("output pipe command execution");
        }
        if c.is_alphabetic() || c == '_' {
            let mut j = i + 1;
            while j < n && (chars[j].is_alphanumeric() || chars[j] == '_') {
                j += 1;
            }
            let ident: String = chars[i..j].iter().collect();
            if ident == "system" {
                let nxt = skip_awk_ws_and_comments(&chars, j);
                if nxt < n && chars[nxt] == '(' {
                    return Some("system() shell execution");
                }
            }
            prev = if AWK_KW_REGEX.contains(&ident.as_str()) { "kw_regex" } else { "word" };
            i = j;
            continue;
        }
        if c.is_ascii_digit() {
            let mut j = i + 1;
            while j < n && (chars[j].is_ascii_digit() || matches!(chars[j], '.' | 'e' | 'E')) {
                j += 1;
            }
            prev = "num";
            i = j;
            continue;
        }
        if matches!(c, ')' | ']') {
            prev = "close";
            i += 1;
            continue;
        }
        if c == '$' {
            prev = "dollar";
            i += 1;
            continue;
        }
        prev = "op";
        i += 1;
    }
    None
}

/// One awk audit finding shared between `verify.rs` and `warden/check.rs`.
#[derive(Debug, Clone)]
pub struct AwkFinding {
    pub message: String,
    pub primitive: String,
    pub command: Option<String>,
    pub script_file: Option<String>,
}

fn posix_basename(p: &str) -> &str {
    match p.rfind('/') {
        Some(i) => &p[i + 1..],
        None => p,
    }
}

fn posix_join2(base: &str, rel: &str) -> String {
    if rel.starts_with('/') {
        rel.to_string()
    } else if base.is_empty() || base.ends_with('/') {
        format!("{base}{rel}")
    } else {
        format!("{base}/{rel}")
    }
}

/// Resolve symlinks on disk (including dangling targets) and flag ELOOP.
fn resolve_symlink_target_fs(path: &str) -> (String, bool) {
    if path.is_empty() || !path.starts_with('/') {
        return (path.to_string(), false);
    }
    if let Err(e) = std::fs::metadata(path) {
        if e.raw_os_error() == Some(libc::ELOOP) {
            return (String::new(), true);
        }
    }
    if let Ok(canon) = std::fs::canonicalize(path) {
        return (glob_engine::normpath(&canon.to_string_lossy()), false);
    }
    // Walk components with a hop budget to resolve dangling symlinks cleanly.
    let mut cur = String::from("/");
    let mut queue: std::collections::VecDeque<String> = path
        .split('/')
        .filter(|s| !s.is_empty() && *s != ".")
        .map(str::to_string)
        .collect();
    let mut hops = 0usize;
    while let Some(seg) = queue.pop_front() {
        if seg == ".." {
            cur = glob_engine::normpath(&posix_join2(&cur, ".."));
            continue;
        }
        let next = if cur == "/" { format!("/{seg}") } else { format!("{cur}/{seg}") };
        match std::fs::symlink_metadata(&next) {
            Ok(meta) if meta.file_type().is_symlink() => {
                hops += 1;
                if hops > 40 {
                    return (String::new(), true);
                }
                match std::fs::read_link(&next) {
                    Ok(target) => {
                        let t = target.to_string_lossy();
                        let mut parts: Vec<String> = t
                            .split('/')
                            .filter(|s| !s.is_empty() && *s != ".")
                            .map(str::to_string)
                            .collect();
                        if t.starts_with('/') {
                            cur = String::from("/");
                        }
                        while let Some(p) = parts.pop() {
                            queue.push_front(p);
                        }
                    }
                    Err(_) => return (String::new(), true),
                }
            }
            _ => {
                cur = next;
            }
        }
    }
    (glob_engine::normpath(&cur), false)
}

/// Audit `awk`/`gawk`/`mawk`/`nawk` invocations for shell and network escapes.
pub fn check_awk_command_with<E, M, R, L>(
    command: &str,
    step_id: &str,
    file_read: &[String],
    base: Option<&str>,
    matches_any: M,
    resolve_symlink: R,
    format_list: L,
) -> Result<Vec<AwkFinding>, E>
where
    M: Fn(&str, &[String]) -> Result<bool, E>,
    R: Fn(&str) -> Result<(String, bool), E>,
    L: Fn(&[String]) -> Result<String, E>,
{
    let tokens = match crate::interpreter_parse::shlex_split(command) {
        Ok(t) => t,
        Err(_) => {
            let head_guess = command.trim().split_whitespace().next().unwrap_or("");
            if AWK_HEADS.contains(&posix_basename(head_guess)) {
                return Ok(vec![AwkFinding {
                    message: format!("Step '{step_id}' awk command could not be tokenized safely"),
                    primitive: "unparseable".into(),
                    command: Some(command.to_string()),
                    script_file: None,
                }]);
            }
            return Ok(vec![]);
        }
    };
    let start = crate::interpreter_parse::leading_assignments(&tokens);
    let tokens = &tokens[start..];
    if tokens.is_empty() {
        return Ok(vec![]);
    }
    let head_base = posix_basename(&tokens[0]);
    if !AWK_HEADS.contains(&head_base) {
        return Ok(vec![]);
    }

    let mut findings: Vec<AwkFinding> = Vec::new();
    let mut programs: Vec<String> = Vec::new();
    let mut script_files: Vec<String> = Vec::new();
    let args = &tokens[1..];
    let mut i = 0;
    let n = args.len();
    let mut end_opts = false;
    while i < n {
        let tok = args[i].as_str();
        i += 1;
        if !end_opts && tok == "--" {
            end_opts = true;
            continue;
        }
        if !end_opts && tok.starts_with('-') && tok != "-" {
            if tok == "-l"
                || tok == "--load"
                || tok.starts_with("-l")
                || tok.starts_with("--load=")
            {
                findings.push(AwkFinding {
                    message: format!(
                        "Step '{step_id}' {head_base} dynamic extension loading (-l/--load) is not allowed"
                    ),
                    primitive: "load_extension".into(),
                    command: None,
                    script_file: None,
                });
                if (tok == "-l" || tok == "--load") && i < n {
                    i += 1;
                }
                continue;
            }
            if tok == "-e" || tok == "--source" {
                if i < n {
                    programs.push(args[i].clone());
                    i += 1;
                }
                continue;
            }
            if let Some(rest) = tok.strip_prefix("--source=") {
                programs.push(rest.to_string());
                continue;
            }
            if let Some(rest) = tok.strip_prefix("-e") {
                if !rest.is_empty() {
                    programs.push(rest.to_string());
                    continue;
                }
            }
            if matches!(tok, "-f" | "--file" | "-i" | "--include" | "-E" | "--exec") {
                if i < n {
                    script_files.push(args[i].clone());
                    i += 1;
                }
                continue;
            }
            if let Some(rest) = tok
                .strip_prefix("--file=")
                .or_else(|| tok.strip_prefix("--include="))
                .or_else(|| tok.strip_prefix("--exec="))
            {
                script_files.push(rest.to_string());
                continue;
            }
            if (tok.starts_with("-f") || tok.starts_with("-i") || tok.starts_with("-E"))
                && tok.len() > 2
            {
                script_files.push(tok[2..].to_string());
                continue;
            }
            if matches!(tok, "-F" | "--field-separator" | "-v" | "--assign" | "-W") {
                if i < n {
                    i += 1;
                }
                continue;
            }
            continue;
        }
        if programs.is_empty() && script_files.is_empty() {
            programs.push(tok.to_string());
            end_opts = true;
        }
    }

    for prog in &programs {
        if let Some(bad) = audit_awk_program(prog) {
            findings.push(AwkFinding {
                message: format!("Step '{step_id}' {head_base} uses disallowed {bad}"),
                primitive: bad.into(),
                command: Some(command.to_string()),
                script_file: None,
            });
        }
    }

    for sf in &script_files {
        if sf == "-" {
            findings.push(AwkFinding {
                message: format!(
                    "Step '{step_id}' {head_base} -f - reads an unverified script from stdin"
                ),
                primitive: "stdin_script".into(),
                command: None,
                script_file: None,
            });
            continue;
        }
        if sf.contains('$') || sf.contains('`') || sf.starts_with('~') {
            findings.push(AwkFinding {
                message: format!(
                    "Step '{step_id}' {head_base} script file '{sf}' cannot be statically placed inside file_read scope"
                ),
                primitive: "unresolvable_script_file".into(),
                command: None,
                script_file: None,
            });
            continue;
        }
        let resolved = if sf.starts_with('/') {
            Some(glob_engine::normpath(sf))
        } else if let Some(b) = base.filter(|b| b.starts_with('/')) {
            Some(glob_engine::normpath(&posix_join2(b, sf)))
        } else {
            None
        };
        if !glob_engine::covers_everything(file_read) {
            let in_scope = match &resolved {
                Some(r) => matches_any(r, file_read)?,
                None => false,
            };
            if !in_scope {
                findings.push(AwkFinding {
                    message: format!(
                        "Step '{step_id}' {head_base} script file '{sf}' is outside file_read scope {}",
                        format_list(file_read)?
                    ),
                    primitive: "script_outside_scope".into(),
                    command: None,
                    script_file: None,
                });
                continue;
            }
            let r = resolved.as_deref().unwrap_or("");
            let (real, is_loop) = resolve_symlink(r)?;
            if is_loop || (!real.is_empty() && !matches_any(&real, file_read)?) {
                findings.push(AwkFinding {
                    message: format!(
                        "Step '{step_id}' {head_base} script file '{sf}' resolves outside file_read scope {}",
                        format_list(file_read)?
                    ),
                    primitive: "script_outside_scope".into(),
                    command: None,
                    script_file: None,
                });
                continue;
            }
        }
        if let Some(r) = &resolved {
            if std::path::Path::new(r).is_file() {
                use std::io::Read;
                match std::fs::File::open(r) {
                    Ok(fh) => {
                        let mut raw_bytes = Vec::new();
                        match fh.take((AWK_MAX_SCRIPT_BYTES + 1) as u64).read_to_end(&mut raw_bytes)
                        {
                            Ok(_) => {
                                if raw_bytes.len() > AWK_MAX_SCRIPT_BYTES {
                                    findings.push(AwkFinding {
                                        message: format!(
                                            "Step '{step_id}' {head_base} script file '{sf}' exceeds max audited size"
                                        ),
                                        primitive: "script_too_large".into(),
                                        command: None,
                                        script_file: None,
                                    });
                                    continue;
                                }
                                let content = String::from_utf8_lossy(&raw_bytes);
                                if let Some(bad) = audit_awk_program(&content) {
                                    findings.push(AwkFinding {
                                        message: format!(
                                            "Step '{step_id}' {head_base} script file '{sf}' uses disallowed {bad}"
                                        ),
                                        primitive: bad.into(),
                                        command: None,
                                        script_file: Some(sf.clone()),
                                    });
                                }
                            }
                            Err(_) => {
                                findings.push(AwkFinding {
                                    message: format!(
                                        "Step '{step_id}' {head_base} script file '{sf}' could not be read"
                                    ),
                                    primitive: "unreadable_script_file".into(),
                                    command: None,
                                    script_file: None,
                                });
                            }
                        }
                    }
                    Err(_) => {
                        findings.push(AwkFinding {
                            message: format!(
                                "Step '{step_id}' {head_base} script file '{sf}' could not be read"
                            ),
                            primitive: "unreadable_script_file".into(),
                            command: None,
                            script_file: None,
                        });
                    }
                }
            }
        }
    }

    Ok(findings)
}

fn check_awk_command(
    command: &str,
    step_id: &str,
    perms: &Permission,
    base: Option<&str>,
) -> Vec<Violation> {
    let findings = check_awk_command_with::<std::convert::Infallible, _, _, _>(
        command,
        step_id,
        &perms.file_read,
        base,
        |p, globs| Ok(glob_engine::path_matches_any(p, globs)),
        |p| Ok(resolve_symlink_target_fs(p)),
        |globs| Ok(repr_list(globs)),
    )
    .unwrap();
    findings
        .into_iter()
        .map(|f| {
            let mut detail = kv(&[("step", sv(step_id)), ("awk_primitive", sv(&f.primitive))]);
            if let Some(c) = f.command {
                detail.set("command", c);
            }
            if let Some(sf) = f.script_file {
                detail.set("script_file", sf);
            }
            Violation::step("permissions", step_id.to_string())
                .msg(f.message)
                .with(detail, None)
        })
        .collect()
}

/// `_check_shell_command`.
fn check_shell_command(
    command: &str,
    step_id: &str,
    perms: &Permission,
    policy: &str,
    depth: u32,
    shell_parser: &mut ShellParser,
    base: Option<&str>,
) -> Vec<Violation> {
    if depth > MAX_INTERPRETER_DEPTH {
        return vec![Violation::step("permissions", step_id.to_string())
            .msg(format!("Step '{step_id}' interpreter recursion exceeded max depth {MAX_INTERPRETER_DEPTH}"))
            .with(kv(&[("step", sv(step_id)), ("command", sv(command)), ("depth", iv(depth))]), None)];
    }
    let stripped = command.trim();
    if stripped.is_empty() {
        return vec![];
    }
    let bad_envs = shell_parser.find_dangerous_env_assignments(stripped);
    if !bad_envs.is_empty() {
        let names = bad_envs.join(", ");
        let env_list = PValue::List(bad_envs.iter().map(|s| PValue::Str(s.clone())).collect());
        return vec![Violation::step("permissions", step_id.to_string())
            .msg(format!(
                "Step '{step_id}' shell command assigns disallowed environment variable(s): {names}{}",
                depth_note(depth)
            ))
            .with(
                kv(&[("step", sv(step_id)), ("dangerous_env", env_list), ("depth", iv(depth))]),
                Some(format!(
                    "Remove the {names} environment assignment and invoke the command directly."
                )),
            )];
    }
    if metachar_re().is_match(command) {
        let mut refused = String::new();
        if perms.shell_allow_decomposition && depth <= MAX_INTERPRETER_DEPTH {
            let decomp = shell_parser.decompose(command);
            if decomp.ok {
                let mut violations = Vec::new();
                for simple in &decomp.commands {
                    violations.extend(verify_simple_command(
                        simple,
                        step_id,
                        perms,
                        policy,
                        depth,
                        shell_parser,
                        base,
                    ));
                }
                return violations;
            }
            refused = decomp.reason;
        }
        let mut detail = kv(&[("step", sv(step_id)), ("command", sv(command)), ("depth", iv(depth))]);
        if !refused.is_empty() {
            detail.set("decomposition_refused", refused);
        }
        let remediation = crate::warden::check::decomposition_remediation(step_id, command).unwrap_or(None);
        return vec![Violation::step("permissions", step_id.to_string())
            .msg(format!(
                "Step '{step_id}' shell command contains dangerous metacharacters (;, |, &, `, <, >, $(, newline){}",
                depth_note(depth)
            ))
            .with(detail, remediation)];
    }
    verify_simple_command(stripped, step_id, perms, policy, depth, shell_parser, base)
}

/// `_verify_simple_command`. Callers guarantee `command` is one simple
/// command. `parse_interpreter` is called on the ORIGINAL `command`
/// argument (not a re-stripped copy) to match the oracle exactly; it
/// strips internally.
fn verify_simple_command(
    command: &str,
    step_id: &str,
    perms: &Permission,
    policy: &str,
    depth: u32,
    shell_parser: &mut ShellParser,
    base: Option<&str>,
) -> Vec<Violation> {
    let stripped = command.trim();
    let head = match extract_shell_head(stripped) {
        Some(h) => h,
        None => return vec![],
    };
    if !glob_engine::head_allowed(&head, &perms.shell_allowlist) {
        return vec![Violation::step("permissions", step_id.to_string())
            .msg(format!(
                "Step '{step_id}' shell command '{head}' not in allowlist {}{}",
                repr_list(&perms.shell_allowlist),
                depth_note(depth)
            ))
            .with(
                kv(&[("step", sv(step_id)), ("command_head", sv(&head)), ("depth", iv(depth))]),
                Some(format!("Add '{head}' to permissions.shell_allowlist")),
            )];
    }
    let awk_vs = check_awk_command(stripped, step_id, perms, base);
    if !awk_vs.is_empty() {
        return awk_vs;
    }
    let payload = match parse_interpreter(command) {
        Some(p) => p,
        None => return vec![],
    };
    if payload.opaque {
        if policy == "strict" {
            return vec![Violation::step("permissions", step_id.to_string())
                .msg(format!(
                    "Step '{step_id}' invokes opaque interpreter '{}' whose payload cannot be recursively verified \
                     (strict shell_interpreter_policy rejects)",
                    payload.head
                ))
                .with(kv(&[("step", sv(step_id)), ("interpreter", sv(&payload.head))]), None)];
        }
        return vec![];
    }
    let mut out = Vec::new();
    for inner in &payload.inner_commands {
        out.extend(check_shell_command(
            inner,
            step_id,
            perms,
            policy,
            depth + 1,
            shell_parser,
            base,
        ));
    }
    out
}

const AGENTIC_TOOL_CAPABILITIES: &[(&str, &str)] = &[
    ("Bash", "shell"),
    ("Read", "file_read"),
    ("Glob", "file_read"),
    ("Grep", "file_read"),
    ("Write", "file_write"),
    ("Edit", "file_write"),
    ("MultiEdit", "file_write"),
    ("WebFetch", "network"),
    ("WebSearch", "network"),
    // sprig's spawn tool: the warden sees it as mcp__sprig__spawn, which the
    // envelope admits only when mcp_allowlist names sprig/spawn.
    ("Spawn", "mcp_allowlist"),
];

/// `verify.SPAWN_MCP_KEY`: the mcp_allowlist key of the Spawn tool, as
/// the warden keys mcp__sprig__spawn.
pub const SPAWN_MCP_KEY: &str = "sprig/spawn";

/// `verify.agentic_tool_granted`: whether the envelope backs a host tool
/// an agentic step asks for. Spawn needs its own name in mcp_allowlist.
pub fn agentic_tool_granted(tool: &str, perms: &Permission) -> bool {
    let Some((_, cap)) = AGENTIC_TOOL_CAPABILITIES.iter().find(|(n, _)| *n == tool) else {
        return false;
    };
    if tool == "Spawn" {
        return glob_engine::head_allowed(SPAWN_MCP_KEY, &perms.mcp_allowlist);
    }
    capability_granted(perms, cap)
}

fn capability_granted(perms: &Permission, cap: &str) -> bool {
    match cap {
        "shell" => perms.shell,
        "file_read" => !perms.file_read.is_empty(),
        "file_write" => !perms.file_write.is_empty(),
        "network" => perms.network,
        _ => false,
    }
}

/// `_check_agentic_step`.
fn check_agentic_step(step: &Step, perms: &Permission) -> Vec<Violation> {
    let (workspace, tools) = match &step.kind {
        StepKind::Agentic { workspace, tools } => (workspace, tools),
        _ => return vec![],
    };
    let mut out = Vec::new();
    let id = &step.id;
    if tools.is_empty() {
        out.push(
            Violation::step("permissions", id.clone())
                .msg(format!(
                    "Step '{id}' is agentic but requests no tools \u{2014} a tool-less delegated subtask is a TaskStep \
                     (pure reasoning); use that instead"
                ))
                .with(kv(&[("step", sv(id))]), None),
        );
        return out;
    }
    if !glob_engine::path_matches_any(workspace, &perms.file_read) {
        out.push(
            Violation::step("permissions", id.clone())
                .msg(format!(
                    "Step '{id}' agentic workspace '{workspace}' is not inside the envelope's file_read globs {} \u{2014} a \
                     sub-agent must be able to read its own working directory",
                    repr_list(&perms.file_read)
                ))
                .with(kv(&[("step", sv(id)), ("workspace", sv(workspace))]), None),
        );
    }
    for tool in tools {
        match AGENTIC_TOOL_CAPABILITIES.iter().find(|(n, _)| n == tool) {
            None => out.push(
                Violation::step("permissions", id.clone())
                    .msg(format!(
                        "Step '{id}' requests host tool '{tool}' which has no capability mapping \u{2014} denied by default"
                    ))
                    .with(kv(&[("step", sv(id)), ("tool", sv(tool))]), None),
            ),
            Some((_, cap)) => {
                if !agentic_tool_granted(tool, perms) {
                    out.push(
                        Violation::step("permissions", id.clone())
                            .msg(format!("Step '{id}' requests host tool '{tool}' but the envelope grants no {cap} capability"))
                            .with(kv(&[("step", sv(id)), ("tool", sv(tool)), ("capability", sv(cap))]), None),
                    );
                }
            }
        }
    }
    out
}

/// Minimal `urllib.parse.urlparse` scheme+hostname extraction — only used
/// where the oracle uses it (network step scheme/host checking).
fn parse_url_scheme_host(url: &str) -> (String, String) {
    let colon = match url.find(':') {
        Some(i) => i,
        None => return (String::new(), String::new()),
    };
    let candidate = &url[..colon];
    let scheme = if !candidate.is_empty()
        && candidate.chars().next().unwrap().is_ascii_alphabetic()
        && candidate.chars().all(|c| c.is_ascii_alphanumeric() || matches!(c, '+' | '-' | '.'))
    {
        candidate.to_lowercase()
    } else {
        String::new()
    };
    let mut host = String::new();
    let rest = &url[colon + 1..];
    if let Some(after_slashes) = rest.strip_prefix("//") {
        let end = after_slashes.find(['/', '?', '#']).unwrap_or(after_slashes.len());
        let mut authority = &after_slashes[..end];
        if let Some(at) = authority.rfind('@') {
            authority = &authority[at + 1..];
        }
        if let Some(inner) = authority.strip_prefix('[') {
            if let Some(close) = inner.find(']') {
                host = inner[..close].to_lowercase();
            }
        } else if let Some(colon2) = authority.rfind(':') {
            host = authority[..colon2].to_lowercase();
        } else {
            host = authority.to_lowercase();
        }
    }
    (scheme, host)
}

/// `check_permissions` — Stage 1.
pub fn check_permissions(plan: &ActionPlan, env: &Envelope, strict: bool, shell_parser: &mut ShellParser) -> Vec<Violation> {
    check_permissions_at(plan, env, strict, shell_parser, None)
}

/// `check_permissions` with its base: the directory a shell step's relative
/// accesses are placed from.
pub fn check_permissions_at(
    plan: &ActionPlan,
    env: &Envelope,
    strict: bool,
    shell_parser: &mut ShellParser,
    base: Option<&str>,
) -> Vec<Violation> {
    check_permissions_fenced(plan, env, strict, shell_parser, base, false)
}

/// `verify.FENCE_PREFIX`: the start of a warning that records a shell file
/// access a fenced call made, which the kernel fence stops (ADR-0028).
pub const FENCE_PREFIX: &str = "fence-enforced: ";

/// `verify._names_net_device` on a shell-access message: the finding is for a
/// path under /dev/tcp or /dev/udp. Bash opens those with socket and connect,
/// which the kernel fence never sees. The path is the quoted text before
/// " outside ".
pub fn names_net_device(message: &str) -> bool {
    let head = message.split(" outside ").next().unwrap_or("");
    ["/dev/tcp", "/dev/udp"]
        .iter()
        .any(|dev| head.contains(&format!("'{dev}/")) || head.contains(&format!("'{dev}'")))
}

/// `check_permissions` with a fence log: when `fenced`, the shell-access
/// findings are left out of the violations (ADR-0028).
pub fn check_permissions_fenced(
    plan: &ActionPlan,
    env: &Envelope,
    strict: bool,
    shell_parser: &mut ShellParser,
    base: Option<&str>,
    fenced: bool,
) -> Vec<Violation> {
    let mut out = Vec::new();
    let perms = &env.permissions;
    for step in &plan.steps {
        match &step.kind {
            StepKind::Shell { command } => {
                if !perms.shell {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!("Step '{}' requires shell but envelope forbids it", step.id))
                            .with(kv(&[("step", sv(&step.id))]), None),
                    );
                    continue;
                }
                let shell_violations = check_shell_command(
                    command,
                    &step.id,
                    perms,
                    &env.shell_interpreter_policy,
                    0,
                    shell_parser,
                    base,
                );
                // A head the allowlist refused already denies the step;
                // naming its files too would only repeat it.
                let head_refused = shell_violations
                    .iter()
                    .any(|v| v.detail.as_ref().is_some_and(|d| d.get("command_head").is_some()));
                out.extend(shell_violations);
                if !head_refused {
                    let accesses = check_shell_accesses(command, &step.id, perms, base);
                    if fenced {
                        // The fence does not limit the network, so /dev/tcp
                        // and /dev/udp still decide (ADR-0028).
                        out.extend(accesses.into_iter().filter(|v| names_net_device(&v.message)));
                    } else {
                        out.extend(accesses);
                    }
                }
            }
            StepKind::Network { url, is_web_search, allowed_domains } => {
                if !perms.network {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!("Step '{}' requires network but envelope forbids it", step.id))
                            .with(kv(&[("step", sv(&step.id))]), None),
                    );
                    continue;
                }
                let (scheme, host) = parse_url_scheme_host(url);
                if scheme != "http" && scheme != "https" {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!(
                                "Step '{}' network URL scheme '{scheme}' not allowed (only http/https); got {}",
                                step.id,
                                repr(url)
                            ))
                            .with(kv(&[("step", sv(&step.id)), ("scheme", sv(&scheme)), ("url", sv(url))]), None),
                    );
                    continue;
                }
                if !perms.network_hosts.is_empty() {
                    let allowed: std::collections::HashSet<String> =
                        perms.network_hosts.iter().map(|h| h.to_lowercase()).collect();
                    if *is_web_search && host == "web-search.invalid" {
                        if let Some(requested_domains) = allowed_domains {
                            let valid_list = requested_domains.as_array().filter(|arr| {
                                arr.iter().all(|d| {
                                    d.as_str().is_some_and(|s| !s.trim().is_empty())
                                })
                            });
                            let Some(items) = valid_list else {
                                out.push(
                                    Violation::step("permissions", step.id.clone())
                                        .msg(format!(
                                            "Step '{}' WebSearch allowed_domains must be a list of non-empty hostnames",
                                            step.id
                                        ))
                                        .with(kv(&[("step", sv(&step.id)), ("url", sv(url))]), None),
                                );
                                continue;
                            };
                            for item in items {
                                let dhost = item.as_str().unwrap_or("").trim().to_lowercase();
                                if !allowed.contains(&dhost) {
                                    out.push(
                                        Violation::step("permissions", step.id.clone())
                                            .msg(format!(
                                                "Step '{}' network host '{dhost}' not in network_hosts allowlist {}",
                                                step.id,
                                                repr_list(&perms.network_hosts)
                                            ))
                                            .with(
                                                kv(&[
                                                    ("step", sv(&step.id)),
                                                    ("host", sv(&dhost)),
                                                    ("url", sv(url)),
                                                ]),
                                                None,
                                            ),
                                    );
                                    break;
                                }
                            }
                        }
                        continue;
                    }
                    if !allowed.contains(&host) {
                        out.push(
                            Violation::step("permissions", step.id.clone())
                                .msg(format!(
                                    "Step '{}' network host '{host}' not in network_hosts allowlist {}",
                                    step.id,
                                    repr_list(&perms.network_hosts)
                                ))
                                .with(kv(&[("step", sv(&step.id)), ("host", sv(&host)), ("url", sv(url))]), None),
                        );
                    }
                }
            }
            StepKind::FileRead { path } => {
                if !glob_engine::path_matches_any(path, &perms.file_read) {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!(
                                "Step '{}' file_read path '{path}' not permitted by file_read {}",
                                step.id,
                                repr_list(&perms.file_read)
                            ))
                            .with(kv(&[("step", sv(&step.id)), ("path", sv(path))]), None),
                    );
                }
            }
            StepKind::FileWrite { path } => {
                if !glob_engine::path_matches_any(path, &perms.file_write) {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!(
                                "Step '{}' file_write path '{path}' not permitted by file_write {}",
                                step.id,
                                repr_list(&perms.file_write)
                            ))
                            .with(kv(&[("step", sv(&step.id)), ("path", sv(path))]), None),
                    );
                }
            }
            StepKind::Mcp { server, tool } => {
                out.extend(crate::mcp_rules::check_mcp_step(step, server, tool, perms, base));
            }
            StepKind::Agentic { .. } => {
                out.extend(check_agentic_step(step, perms));
            }
            _ => {
                if strict
                    && !models::KNOWN_STEP_TYPES.contains(&step.step_type.as_str())
                    && !perms.custom_step_allowlist.iter().any(|c| c == &step.step_type)
                {
                    out.push(
                        Violation::step("permissions", step.id.clone())
                            .msg(format!(
                                "Step '{}' has unverifiable step type '{}' (no permission surface or handler); rejected \
                                 under strict mode",
                                step.id, step.step_type
                            ))
                            .with(kv(&[("step", sv(&step.id)), ("type", sv(&step.step_type))]), None),
                    );
                }
            }
        }
    }
    out
}

/// `_check_delegation_safety`.
pub fn check_delegation_safety(plan: &ActionPlan, env: &Envelope) -> Vec<Violation> {
    if env.stakes != "physical" {
        return vec![];
    }
    let mut out = Vec::new();
    for step in &plan.steps {
        if step.step_type == "agentic" {
            out.push(Violation::step("permissions", step.id.clone()).msg(format!(
                "Step '{}' is an agentic delegation but envelope stakes='physical'; physical-stakes plans cannot be \
                 LLM-delegated",
                step.id
            )));
            continue;
        }
        if let Some(m) = step.preferred_model.as_deref().filter(|m| !m.is_empty()) {
            out.push(Violation::step("permissions", step.id.clone()).msg(format!(
                "Step '{}' requests delegation to '{m}' but envelope stakes='physical'; physical-stakes plans \
                 cannot be LLM-delegated",
                step.id
            )));
        }
    }
    out
}

/// `check_skill_delegations` — Stage 1b.
///
/// With `timeouts` (the Z3 timeout in ms and where to keep the texts), a
/// subsumption check that answers unknown is a timeout: its text is kept,
/// and it is a violation in every mode, since an unproved delegation never
/// runs. Without it, an unknown is a refused delegation, which fails closed.
pub fn check_skill_delegations(
    plan: &ActionPlan,
    env: &Envelope,
    strict: bool,
    mut timeouts: Option<(u32, &mut Vec<String>)>,
    mut warn: Option<(&mut Vec<String>, &mut bool)>,
) -> Result<Vec<Violation>, String> {
    let mut out = Vec::new();
    for step in &plan.steps {
        let (skill_id, contract_env) = match &step.kind {
            StepKind::Skill { skill_id, contract_envelope } => (skill_id, contract_envelope),
            _ => continue,
        };
        match contract_env {
            None => {
                if strict {
                    out.push(Violation::step("delegation", step.id.clone()).msg(format!(
                        "Step '{}' invokes opaque skill '{skill_id}' with no contract_envelope; delegation cannot \
                         be proved subsumed (strict mode rejects)",
                        step.id
                    )));
                } else if let Some((w, _)) = warn.as_mut() {
                    w.push(format!(
                        "Step '{}' invokes opaque skill '{skill_id}' with no contract_envelope; delegation cannot \
                         be proved subsumed (allowed under lenient mode)",
                        step.id
                    ));
                }
            }
            Some(inner_env) => {
                let limit = timeouts.as_ref().map(|(ms, _)| *ms);
                let sub = subsumption::envelope_subsumes(env, inner_env, strict, limit)?;
                if let (true, Some((ms, texts))) = (sub.unknown, timeouts.as_mut()) {
                    out.push(
                        Violation::step("delegation", step.id.clone())
                            .msg("verifier timed out (skill-delegation subsumption); raise the Z3 timeout"),
                    );
                    texts.push(format!("Z3 subsumption check exceeded {ms}ms"));
                    continue;
                }
                if sub.holds {
                    // verify_delegation may add a warning naming unverified
                    // invariants, which this port does not compute.
                    if let Some((_, unmodeled)) = warn.as_mut() {
                        **unmodeled = true;
                    }
                }
                if !sub.holds {
                    // The oracle names Z3's counterexample; this port proves
                    // the same verdict and words its own reason.
                    out.push(Violation::step("delegation", step.id.clone()).msg(format!(
                        "Step '{}' skill '{skill_id}' delegation refused: the caller's envelope does not subsume \
                         the skill's contract_envelope",
                        step.id
                    )));
                }
            }
        }
    }
    Ok(out)
}

/// `_robotics_backing_missing`.
fn robotics_backing_missing(type_name: &str, perms: &Permission) -> bool {
    (type_name == "end_effector_in_workspace" && perms.workspace_bounds.is_none())
        || (type_name == "velocity_bounded" && perms.velocity_limit.is_none())
}

const RECOGNIZED_STAGE2_POSTCONDITION_TYPES: &[&str] = &["exit_code", "file_exists", "file_size_range"];

/// `verify._word_verdict`: unfold word(target), placed from base, and
/// evaluate the kernel term; the text says what fails.
fn word_verdict(word: &str, target: &str, steps_raw: &[Value], stakes: &str, base: Option<&str>) -> (bool, String) {
    let body = match crate::dialect::unfold_json(word, target, base) {
        Ok(b) => b,
        Err(e) => return (false, format!("the target is not a supported glob ({})", e.0)),
    };
    let held = predicate::parse_expression(&body).and_then(|mut e| {
        if let Some(b) = base {
            predicate::set_write_base(&mut e, b);
        }
        predicate::evaluate_predicate(&e, steps_raw, stakes)
    });
    match held {
        Err(e) => (false, format!("evaluation error: {e}")),
        Ok(true) => (true, String::new()),
        Ok(false) => {
            let placed = crate::dialect::resolve_target(target, base).unwrap_or_default();
            let regex = crate::dialect::glob_regex(&placed).unwrap_or_default();
            let re = regex::Regex::new(&crate::dialect::py_pattern(&regex)).ok();
            for st in steps_raw {
                let id = st.get("id").and_then(|x| x.as_str()).unwrap_or("None");
                let Some(writes) = crate::dialect::step_write_paths(st, base) else {
                    return (false, format!("step '{id}' has write paths that cannot be read"));
                };
                if let Some(p) = writes.iter().find(|p| re.as_ref().is_some_and(|r| r.is_match(p))) {
                    return (false, format!("step '{id}' writes '{p}'"));
                }
            }
            (false, "no step names the write".into())
        }
    }
}

/// `_check_predicate_item` — invariant/postcondition share this one path.
/// `target` is an invariant's; `pin` is verify's dialect_pin (None:
/// audit); `audit` collects the dialect audit warnings.
#[allow(clippy::too_many_arguments)]
fn check_predicate_item(
    label: &str,
    type_name: &str,
    target: Option<&str>,
    raw_expr: &Option<Value>,
    enforce: bool,
    steps_raw: &[Value],
    stakes: &str,
    perms: &Permission,
    strict: bool,
    pin: Option<&str>,
    base: Option<&str>,
    audit: &mut Vec<String>,
) -> Result<Vec<Violation>, String> {
    if !enforce {
        return Ok(vec![]);
    }
    let opaque = raw_expr.as_ref().is_none_or(|v| v.is_null());
    // An opaque invariant whose type names a word of the system dialect
    // (verify._dialect_word). Audit: the opaque handling below decides and
    // the word's would-deny is a warning. Enforce: the word decides.
    if let (true, "invariant", Some(word)) = (opaque, label, crate::dialect::word_for(type_name)) {
        let glob = crate::dialect::word_target(word, target);
        match pin {
            Some(p) if p != crate::dialect::DIALECT_HASH => return Ok(vec![Violation::plan("predicate")]),
            Some(_) => {
                let (holds, _) = word_verdict(word, &glob, steps_raw, stakes, base);
                return Ok(if holds { vec![] } else { vec![Violation::plan("predicate")] });
            }
            None => {
                let (holds, why) = word_verdict(word, &glob, steps_raw, stakes, base);
                if !holds {
                    audit.push(format!(
                        "{}invariant '{type_name}' is {word}('{glob}'); {why}; enforcing would deny",
                        crate::dialect::AUDIT_PREFIX
                    ));
                }
            }
        }
    }
    let expr_value: Option<&Value> = match raw_expr {
        None => None,
        Some(v) if v.is_null() => None,
        Some(v) if v.is_object() => Some(v),
        // A non-null, non-object raw expr: `_normalize_expr` passes it through
        // unchanged (not a dict, so `parse_expression` is never called), and it
        // then fails BOTH the vacuity compiler and `evaluate_predicate`'s
        // exhaustive isinstance chain with an uncaught-inside-but-caught-by-the-
        // outer-try ValueError -> always exactly one "evaluation error" violation.
        Some(_) => return Ok(vec![Violation::plan("predicate")]),
    };

    let expr_value = match expr_value {
        Some(v) => v,
        None => {
            if label == "invariant" && robotics_backing_missing(type_name, perms) {
                return Ok(vec![Violation::plan("predicate")]);
            }
            let discharged = (label == "invariant" && z3_checks::RECOGNIZED_OPAQUE_TYPES.contains(&type_name))
                || (label == "postcondition" && RECOGNIZED_STAGE2_POSTCONDITION_TYPES.contains(&type_name));
            if discharged {
                return Ok(vec![]);
            }
            // A dialect word with no pin is audited: below strict stakes it
            // passes, at strict stakes it is rejected. Any other item
            // nothing can check is rejected at every stakes (SG-8).
            let is_word = opaque && label == "invariant" && crate::dialect::word_for(type_name).is_some();
            if is_word && !strict {
                return Ok(vec![]);
            }
            return Ok(vec![Violation::plan("predicate")]);
        }
    };

    let expr = predicate::parse_expression(expr_value)?;
    if let Expr::AliasRef { .. } = &expr {
        // aliases is always None on the wire (recording skips calls that carry
        // an AliasRegistry — see docs/spec/conformance.md).
        return Ok(vec![Violation::plan("predicate")]);
    }

    let vacuity = crate::z3_bridge::check_vacuity_exact(expr_value)?;
    if vacuity == Vacuity::Contradiction {
        return Ok(vec![Violation::plan("predicate")]);
    }
    if vacuity == Vacuity::Tautology && strict {
        return Ok(vec![Violation::plan("predicate")]);
    }

    match predicate::evaluate_predicate(&expr, steps_raw, stakes) {
        Err(_) => Ok(vec![Violation::plan("predicate")]),
        Ok(true) => Ok(vec![]),
        Ok(false) => Ok(vec![Violation::plan("predicate")]),
    }
}

/// `_check_predicate_invariants`, Stage 2b, with the words in audit.
pub fn check_predicate_invariants(plan: &ActionPlan, env: &Envelope, strict: bool) -> Result<Vec<Violation>, String> {
    check_predicate_invariants_pin(plan, env, strict, None, None, &mut Vec::new())
}

/// `_check_predicate_invariants` with verify's `dialect_pin` and the base a
/// word is placed from; the dialect audit warnings go to `audit`.
pub fn check_predicate_invariants_pin(
    plan: &ActionPlan,
    env: &Envelope,
    strict: bool,
    pin: Option<&str>,
    base: Option<&str>,
    audit: &mut Vec<String>,
) -> Result<Vec<Violation>, String> {
    let steps_raw: Vec<Value> = plan.steps.iter().map(|s| s.raw.clone()).collect();
    let mut out = Vec::new();
    for inv in &env.invariants {
        out.extend(check_predicate_item(
            "invariant",
            &inv.type_,
            inv.target.as_deref(),
            &inv.expr,
            inv.enforce,
            &steps_raw,
            &env.stakes,
            &env.permissions,
            strict,
            pin,
            base,
            audit,
        )?);
    }
    for pc in &env.postconditions {
        out.extend(check_predicate_item(
            "postcondition",
            &pc.type_,
            None,
            &pc.expr,
            pc.enforce,
            &steps_raw,
            &env.stakes,
            &env.permissions,
            strict,
            pin,
            base,
            audit,
        )?);
    }
    Ok(out)
}

pub struct VerifyOutcome {
    pub ok: bool,
    pub violations: Vec<Violation>,
    /// The dialect audit warnings (`conformance._word_audit`).
    pub word_audit: Vec<String>,
}

/// `_verify` — the full pipeline. Short-circuits after each stage that
/// produced violations, in the oracle's exact order; Stage 2b (predicate)
/// and Stage 2c (robotics z3) both run unconditionally before their
/// combined result can short-circuit Stage 3 (dag).
pub fn verify(
    plan: &ActionPlan,
    env: &Envelope,
    strict: Option<bool>,
    shell_parser: &mut ShellParser,
) -> Result<VerifyOutcome, String> {
    verify_pin(plan, env, strict, None, None, shell_parser)
}

/// `verify(..., dialect_pin=pin, dialect_base=base)`.
pub fn verify_pin(
    plan: &ActionPlan,
    env: &Envelope,
    strict: Option<bool>,
    pin: Option<&str>,
    base: Option<&str>,
    shell_parser: &mut ShellParser,
) -> Result<VerifyOutcome, String> {
    verify_fenced(plan, env, strict, pin, base, false, shell_parser)
}

/// `verify(..., fenced=fenced)` (ADR-0028): a fenced call's shell-access
/// findings are not violations. The oracle keeps them as warnings that
/// start with `FENCE_PREFIX`; this verdict carries no warnings.
pub fn verify_fenced(
    plan: &ActionPlan,
    env: &Envelope,
    strict: Option<bool>,
    pin: Option<&str>,
    base: Option<&str>,
    fenced: bool,
    shell_parser: &mut ShellParser,
) -> Result<VerifyOutcome, String> {
    let base = crate::dialect::dialect_base(base);
    let base = base.as_deref();
    let effective_strict = models::resolve_strict(strict, env);
    let mut violations = Vec::new();
    let mut word_audit = Vec::new();

    violations.extend(check_delegation_safety(plan, env));
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(check_permissions_fenced(plan, env, effective_strict, shell_parser, base, fenced));
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(check_skill_delegations(plan, env, effective_strict, None, None)?);
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(z3_checks::check_envelope_self_consistency(env));
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(z3_checks::check_plan_against_envelope(plan, env));
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(check_predicate_invariants_pin(plan, env, effective_strict, pin, base, &mut word_audit)?);
    violations.extend(z3_checks::check_plan_invariants(plan, env));
    if !violations.is_empty() {
        return Ok(VerifyOutcome { ok: false, violations, word_audit });
    }

    violations.extend(crate::dag::check_dag(plan));

    let ok = violations.is_empty();
    Ok(VerifyOutcome { ok, violations, word_audit })
}

#[cfg(test)]
mod net_device_tests {
    use super::names_net_device;

    #[test]
    fn a_finding_for_a_net_device_is_named() {
        for m in [
            "Step 's' shell redirect writes '/dev/tcp/1.2.3.4/80' outside file_write scope ['/w/**']",
            "Step 's' shell reads '/dev/udp/1.2.3.4/53' outside file_read scope ['/w/**']",
            "Step 's' shell writes under '/dev/tcp' (recursive) outside file_write scope ['/w/**']",
        ] {
            assert!(names_net_device(m), "{m}");
        }
        for m in [
            "Step 's' shell reads '/etc/passwd' outside file_read scope ['/dev/tcp/x']",
            "Step 's' shell reads '/dev/tcpx/a' outside file_read scope ['/w/**']",
        ] {
            assert!(!names_net_device(m), "{m}");
        }
    }
}
