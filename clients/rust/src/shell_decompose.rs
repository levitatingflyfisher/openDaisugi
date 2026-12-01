//! Port of `opendaisugi/shell_decompose.py`: fail-closed compound-shell
//! decomposition with tree-sitter-bash, the oracle's own parser, at the
//! version the oracle pins.
//!
//! The port follows the oracle step for step: the parse-error check, the
//! G-4 repair of fused newlines (rewrite to `;`, re-parse, recurse), the
//! walk that collects heads, commands and redirect targets, and every
//! refusal with the oracle's own reason text (Python's `repr`).
//!
//! The walks here are loops, not recursion, so no input can overflow the
//! stack. The oracle's walks are recursive Python functions, and Python
//! raises RecursionError once a call would put more than 1000 frames on
//! the stack. `decompose_py` counts the frames each of the oracle's walks
//! would use and raises that error where the oracle would. The caller
//! passes the frames already on the stack at its call, which differ by
//! call site.

use crate::warden::py::text::{encode_utf8_strict, repr};
use crate::warden::py::PyErr;
use std::collections::{BTreeSet, HashSet};
use tree_sitter::{Node, Parser, Tree};

const WRITE_REDIRECT_OPS: &[&str] = &[">", ">>", "&>", "&>>", ">|", ">&"];
const READ_REDIRECT_OPS: &[&str] = &["<", "<&"];
const FD_CLOSE_OPS: &[&str] = &[">&-", "<&-"];

/// Python's recursion limit.
pub const RECURSION_LIMIT: i64 = 1000;

#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Decomposition {
    pub ok: bool,
    pub heads: Vec<String>,
    pub commands: Vec<String>,
    pub reads: Vec<String>,
    pub writes: Vec<String>,
    pub reason: String,
}

pub struct ShellParser {
    parser: Parser,
}

impl Default for ShellParser {
    fn default() -> Self {
        Self::new()
    }
}

/// Node kinds whose spans may legitimately contain a raw newline; a newline
/// anywhere else inside a `command` node is a statement terminator the GLR
/// parser fused into one node (G-4).
const MULTILINE_LEGAL: &[&str] = &[
    "string",
    "raw_string",
    "ansi_c_string",
    "translated_string",
    "command_substitution",
    "process_substitution",
    "arithmetic_expansion",
    "heredoc_body",
    "heredoc_redirect",
];

/// Splitting at every bare newline strictly reduces the newline count, so a
/// fragment can never re-fuse; this bound only trips on a logic bug.
const MAX_FUSION_SPLIT_DEPTH: i64 = 64;

const FUSION_REASON: &str = "ambiguous shell (bare newline inside command — parser statement fusion)";

fn reject(reason: impl Into<String>) -> Decomposition {
    Decomposition { ok: false, reason: reason.into(), ..Default::default() }
}

/// `node.text.decode("utf-8", "replace")`.
fn text(node: &Node, src: &[u8]) -> String {
    String::from_utf8_lossy(&src[node.start_byte()..node.end_byte()]).into_owned()
}

fn children<'t>(node: &Node<'t>) -> Vec<Node<'t>> {
    let mut c = node.walk();
    node.children(&mut c).collect()
}

/// Every node of the tree with its depth (the root is 0), in pre-order.
fn preorder<'t>(root: Node<'t>) -> Vec<(Node<'t>, i64)> {
    let mut out = Vec::new();
    let mut c = root.walk();
    let mut depth = 0i64;
    loop {
        out.push((c.node(), depth));
        if c.goto_first_child() {
            depth += 1;
            continue;
        }
        loop {
            if c.goto_next_sibling() {
                break;
            }
            if !c.goto_parent() {
                return out;
            }
            depth -= 1;
        }
    }
}

/// `_literal_text`.
fn literal_text(node: &Node, src: &[u8]) -> Option<String> {
    match node.kind() {
        "word" => Some(text(node, src)),
        "raw_string" => {
            let t: Vec<char> = text(node, src).chars().collect();
            // Python's [1:-1] on the decoded text.
            if t.len() >= 2 {
                Some(t[1..t.len() - 1].iter().collect())
            } else {
                Some(String::new())
            }
        }
        "string" => {
            let parts: Vec<Node> = children(node).into_iter().filter(|c| c.kind() != "\"").collect();
            if parts.iter().all(|c| c.kind() == "string_content") {
                Some(parts.iter().map(|c| text(c, src)).collect::<String>())
            } else {
                None
            }
        }
        _ => None,
    }
}

enum RedirectClass {
    Read(String),
    Write(String),
    Passthrough,
    Reject(String),
}

/// `_classify_file_redirect`.
fn classify_file_redirect(node: &Node, src: &[u8]) -> RedirectClass {
    let mut operator: Option<&'static str> = None;
    let mut destination: Option<Node> = None;
    for child in children(node) {
        if child.kind() == "file_descriptor" {
            continue;
        }
        if operator.is_none() {
            operator = Some(child.kind());
            continue;
        }
        if destination.is_some() {
            return RedirectClass::Reject(format!(
                "ambiguous shell (a redirect with more than one target {})",
                repr(&text(node, src))
            ));
        }
        destination = Some(child);
    }
    if operator.is_some_and(|o| FD_CLOSE_OPS.contains(&o)) && destination.is_none() {
        return RedirectClass::Passthrough;
    }
    let (operator, destination) = match (operator, destination) {
        (Some(o), Some(d)) => (o, d),
        _ => return RedirectClass::Reject(format!("unrecognized shell redirection ({})", repr(&text(node, src)))),
    };
    if destination.kind() == "number" {
        if operator == ">&" || operator == "<&" {
            return RedirectClass::Passthrough;
        }
        return RedirectClass::Reject(format!("unrecognized shell redirection ({})", repr(&text(node, src))));
    }
    let path = match literal_text(&destination, src) {
        Some(p) => p,
        None => {
            return RedirectClass::Reject(format!(
                "non-literal redirect target ({})",
                repr(&text(&destination, src))
            ))
        }
    };
    if WRITE_REDIRECT_OPS.contains(&operator) {
        return RedirectClass::Write(path);
    }
    if READ_REDIRECT_OPS.contains(&operator) {
        return RedirectClass::Read(path);
    }
    RedirectClass::Reject(format!("unrecognized shell redirection operator ({})", repr(operator)))
}

/// `_bare_newline_offsets` of one `command` node, and the most frames its
/// helpers put on the stack above the frame of `_bare_newline_offsets`
/// itself: `collect` one frame per level below the command, down to and
/// including each multiline-legal node, and the `any(...)` generator.
fn bare_newline_offsets(node: Node, src: &[u8]) -> (Vec<usize>, i64) {
    let mut protected: Vec<(usize, usize)> = Vec::new();
    // collect(node) runs one frame above _bare_newline_offsets.
    let mut deepest = 1i64;
    let mut stack: Vec<(Node, i64)> = vec![(node, 1)];
    while let Some((m, f)) = stack.pop() {
        deepest = deepest.max(f);
        if MULTILINE_LEGAL.contains(&m.kind()) {
            protected.push((m.start_byte(), m.end_byte()));
            continue;
        }
        let kids = children(&m);
        for k in kids.into_iter().rev() {
            stack.push((k, f + 1));
        }
    }
    // Python appends protected spans in pre-order; only membership matters.
    let mut offsets = Vec::new();
    for i in node.start_byte()..node.end_byte() {
        let b = src[i];
        if b != b'\n' && b != b'\r' {
            continue;
        }
        // The any(...) generator runs one frame above.
        deepest = deepest.max(1);
        if protected.iter().any(|&(a, z)| a <= i && i < z) {
            continue;
        }
        if i > 0 && src[i - 1] == b'\\' {
            continue;
        }
        offsets.push(i);
    }
    (offsets, deepest)
}

/// `_rewrite_fused_newlines`.
fn rewrite_fused_newlines(src: &[u8], offsets: &[usize], comment_ends: &HashSet<usize>) -> Vec<u8> {
    let cut: HashSet<usize> = offsets.iter().copied().collect();
    let mut out: Vec<u8> = Vec::with_capacity(src.len());
    for (i, &b) in src.iter().enumerate() {
        if cut.contains(&i) && !comment_ends.contains(&i) {
            let prev = out.iter().rev().find(|&&c| c != 0x20 && c != 0x09).copied();
            out.push(match prev {
                Some(b';') | Some(b'&') | Some(b'|') => 0x20,
                _ => b';',
            });
        } else {
            out.push(b);
        }
    }
    out
}

impl ShellParser {
    pub fn new() -> Self {
        let language = tree_sitter_bash::LANGUAGE;
        let mut parser = Parser::new();
        parser.set_language(&language.into()).expect("failed to load bash grammar");
        ShellParser { parser }
    }

    fn parse(&mut self, src: &[u8]) -> Option<Tree> {
        self.parser.parse(src, None)
    }

    /// `decompose_command` with no stack bound, for the conformance client.
    pub fn decompose(&mut self, command: &str) -> Decomposition {
        match self.decompose_py(command, None) {
            Ok(d) => d,
            Err(e) => reject(e.msg),
        }
    }

    /// `decompose_command(command)` as the oracle runs it with `frames`
    /// Python frames on the stack at the call (the caller's included), or
    /// with no stack bound when `frames` is None. Raises what the oracle
    /// raises: UnicodeEncodeError for a lone surrogate, RecursionError for
    /// a tree deeper than the stack allows.
    pub fn decompose_py(&mut self, command: &str, frames: Option<i64>) -> Result<Decomposition, PyErr> {
        let src = encode_utf8_strict(command)?;
        self.decompose_bytes(src, frames, 0)
    }

    fn decompose_bytes(&mut self, src: Vec<u8>, frames: Option<i64>, pass: i64) -> Result<Decomposition, PyErr> {
        let tree = match self.parse(&src) {
            Some(t) => t,
            None => return Ok(reject("malformed shell (parse error)")),
        };
        let root = tree.root_node();
        if root.has_error() {
            return Ok(reject("malformed shell (parse error)"));
        }
        // _all_fused_newline_offsets: walk(node) runs at
        // frames + 4 + pass + depth (decompose_command, _decompose for each
        // pass, _all_fused_newline_offsets, walk from the root).
        let nodes = preorder(root);
        let mut fused: BTreeSet<usize> = BTreeSet::new();
        let mut deepest = 0i64;
        for (n, d) in &nodes {
            let at = 4 + pass + d;
            deepest = deepest.max(at);
            if n.kind() == "command" {
                let (offs, extra) = bare_newline_offsets(*n, &src);
                // _bare_newline_offsets runs one frame above walk.
                deepest = deepest.max(at + 1 + extra);
                fused.extend(offs);
            }
        }
        if let Some(f) = frames {
            if f + deepest > RECURSION_LIMIT {
                return Err(PyErr::recursion());
            }
        }
        if !fused.is_empty() {
            if pass >= MAX_FUSION_SPLIT_DEPTH {
                return Err(PyErr::new(
                    "AssertionError",
                    "fusion-repair recursion exceeded; a rewrite re-fused, which should be impossible (each pass \
                     replaces newlines with ';')",
                ));
            }
            let comment_ends: HashSet<usize> =
                nodes.iter().filter(|(n, _)| n.kind() == "comment").map(|(n, _)| n.end_byte()).collect();
            let offsets: Vec<usize> = fused.into_iter().collect();
            let rewritten = rewrite_fused_newlines(&src, &offsets, &comment_ends);
            if rewritten == src {
                return Ok(reject(FUSION_REASON));
            }
            let clean = self.parse(&rewritten).is_some_and(|t| !t.root_node().has_error());
            if !clean {
                return Ok(reject(FUSION_REASON));
            }
            // _decompose(rewritten.decode("utf-8", "replace"), _depth + 1)
            let next = String::from_utf8_lossy(&rewritten).into_owned().into_bytes();
            return self.decompose_bytes(next, frames, pass + 1);
        }
        Ok(visit_all(root, &src))
    }

    /// Probes whether the grammar is usable (`shell_decompose.parser_available`).
    pub fn available(&mut self) -> bool {
        self.decompose("a && b").ok
    }
}

/// `visit(root)` of `_decompose`, as a loop: a pre-order walk that stops at
/// the first refusal, classifies each file redirect without walking below
/// it, and records each literal command head before walking its children.
fn visit_all(root: Node, src: &[u8]) -> Decomposition {
    let mut heads = Vec::new();
    let mut commands = Vec::new();
    let mut reads = Vec::new();
    let mut writes = Vec::new();
    let mut stack: Vec<Node> = vec![root];
    while let Some(node) = stack.pop() {
        if node.is_missing() {
            return reject("malformed shell (missing token)");
        }
        match node.kind() {
            "file_redirect" => {
                match classify_file_redirect(&node, src) {
                    RedirectClass::Reject(r) => return reject(r),
                    RedirectClass::Read(p) => reads.push(p),
                    RedirectClass::Write(p) => writes.push(p),
                    RedirectClass::Passthrough => {}
                }
                continue;
            }
            "command" => {
                let name = match node.child_by_field_name("name") {
                    Some(n) => n,
                    None => return reject("command with no resolvable head"),
                };
                let kinds: Vec<&str> = children(&name).iter().map(|c| c.kind()).collect();
                if kinds != ["word"] {
                    return reject(format!("non-literal command head ({})", repr(&text(&name, src))));
                }
                heads.push(text(&name, src));
                commands.push(text(&node, src));
            }
            _ => {}
        }
        for k in children(&node).into_iter().rev() {
            stack.push(k);
        }
    }
    if heads.is_empty() {
        return reject("no command heads found");
    }
    Decomposition { ok: true, heads, commands, reads, writes, reason: String::new() }
}

// ---- The line reader: `shell_decompose.read_line` ----------
//
// Each simple command of a line with its own words, for the warden's rules
// that ask which commands run with which words. A heredoc body, a redirect
// and a quoted word are data; the commands inside a substitution come back
// as commands; a for loop over literal words is read once per word; a
// NAME=value statement at the top of the line binds NAME for what follows.
// The walk keeps its own stack, as the oracle's does, so no frame is
// counted.

/// `shell_decompose.Word`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Word {
    pub text: String,
    pub literal: bool,
}

/// `shell_decompose.SimpleCommand`. `head` is None when it is not literal.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SimpleCommand {
    pub head: Option<String>,
    pub words: Vec<Word>,
    pub text: String,
}

impl SimpleCommand {
    /// `SimpleCommand.argv`: the head ("" when not literal) and the words.
    pub fn argv(&self) -> Vec<String> {
        let mut out = vec![self.head.clone().unwrap_or_default()];
        out.extend(self.words.iter().map(|w| w.text.clone()));
        out
    }

    /// True when the head and every word are literal.
    pub fn literal(&self) -> bool {
        self.head.is_some() && self.words.iter().all(|w| w.literal)
    }
}

/// `shell_decompose.Line`.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct Line {
    pub ok: bool,
    pub commands: Vec<SimpleCommand>,
    pub reason: String,
    /// True when the line is one chain of plain commands joined by && and
    /// nothing else runs: a failed cd ends the line (O28).
    pub and_chain: bool,
}

fn line_reject(reason: &str) -> Line {
    Line { ok: false, commands: vec![], reason: reason.to_string(), and_chain: false }
}

/// `shell_decompose._and_chain`: the program is one statement, a list of
/// plain commands joined only by &&, and those are all the commands the
/// line runs.
fn and_chain(root: &Node, n_commands: usize) -> bool {
    let top = children(root);
    if top.len() != 1 {
        return false;
    }
    let mut leaves = 0;
    let mut stack = vec![top[0]];
    while let Some(n) = stack.pop() {
        if n.kind() == "command" {
            leaves += 1;
            continue;
        }
        let kids = children(&n);
        if n.kind() != "list" || kids.len() != 3 || kids[1].kind() != "&&" {
            return false;
        }
        stack.push(kids[0]);
        stack.push(kids[2]);
    }
    leaves == n_commands
}

const NOT_WORDS: &[&str] = &["file_redirect", "heredoc_redirect", "herestring_redirect", "variable_assignment"];
const DECL_KEYWORDS: &[&str] = &["export", "readonly", "declare", "typeset"];
const SCOPED_NODES: &[&str] = &["subshell", "pipeline", "command_substitution", "process_substitution"];
const MAX_LOOP_VALUES: usize = 64;

type Env = std::rc::Rc<std::cell::RefCell<std::collections::HashMap<String, String>>>;

fn new_env(from: &std::collections::HashMap<String, String>) -> Env {
    std::rc::Rc::new(std::cell::RefCell::new(from.clone()))
}

fn unescape_word(t: &str) -> String {
    static RE: std::sync::OnceLock<regex::Regex> = std::sync::OnceLock::new();
    let re = RE.get_or_init(|| regex::Regex::new(r"(?s)\\(.)").unwrap());
    re.replace_all(&t.replace("\\\n", ""), "${1}").into_owned()
}

/// `_var_name`.
fn var_name(node: &Node, src: &[u8]) -> Option<String> {
    let kids: Vec<Node> = children(node).into_iter().filter(|c| !matches!(c.kind(), "$" | "${" | "}")).collect();
    if kids.len() == 1 && kids[0].kind() == "variable_name" {
        Some(text(&kids[0], src))
    } else {
        None
    }
}

/// `_word_text`.
fn word_text(node: &Node, src: &[u8], env: &std::collections::HashMap<String, String>) -> Option<String> {
    word_text_opts(node, src, env, true, true)
}

fn word_text_opts(
    node: &Node,
    src: &[u8],
    env: &std::collections::HashMap<String, String>,
    tilde: bool,
    allow_bare_tilde: bool,
) -> Option<String> {
    match node.kind() {
        "word" => {
            let raw = text(node, src);
            let unescaped = unescape_word(&raw);
            if tilde {
                if let Some(home) = env.get("HOME") {
                    if allow_bare_tilde && raw == "~" {
                        return Some(home.clone());
                    }
                    if raw.starts_with("~/") {
                        return Some(format!("{home}{}", &unescaped[1..]));
                    }
                }
            }
            Some(unescaped)
        }
        "number" => Some(text(node, src)),
        "raw_string" => {
            let t: Vec<char> = text(node, src).chars().collect();
            Some(if t.len() >= 2 { t[1..t.len() - 1].iter().collect() } else { String::new() })
        }
        "simple_expansion" | "expansion" => var_name(node, src).and_then(|n| env.get(&n).cloned()),
        "string" => {
            let mut out = String::new();
            for c in children(node) {
                match c.kind() {
                    "\"" => continue,
                    "string_content" => out.push_str(&text(&c, src)),
                    "simple_expansion" | "expansion" => {
                        out.push_str(&word_text_opts(&c, src, env, false, false)?)
                    }
                    _ => return None,
                }
            }
            Some(out)
        }
        "concatenation" => {
            let kids = children(node);
            let mut out = String::new();
            for (idx, c) in kids.iter().enumerate() {
                let v = word_text_opts(
                    c,
                    src,
                    env,
                    tilde && idx == 0,
                    allow_bare_tilde && idx == 0 && kids.len() == 1,
                )?;
                out.push_str(&v);
            }
            Some(out)
        }
        _ => None,
    }
}

/// `_top_level`.
fn top_level(node: &Node) -> bool {
    let mut p = node.parent();
    while let Some(n) = p {
        if n.kind() != "list" {
            break;
        }
        p = n.parent();
    }
    p.is_some_and(|n| n.kind() == "program")
}

/// `_plain_declaration`.
fn plain_declaration(node: &Node, src: &[u8]) -> bool {
    if node.kind() != "declaration_command" || !top_level(node) {
        return false;
    }
    let kids = children(node);
    if kids.is_empty() || !DECL_KEYWORDS.contains(&kids[0].kind()) {
        return false;
    }
    for c in &kids[1..] {
        if c.kind() == "word" {
            let s = text(c, src);
            if s.starts_with('-') || s.starts_with('+') {
                return false;
            }
        }
    }
    true
}

/// `_binds`.
fn binds(node: &Node, src: &[u8]) -> bool {
    if top_level(node) {
        return true;
    }
    node.parent().is_some_and(|p| plain_declaration(&p, src))
}

/// `_fused_offsets`.
fn fused_offsets(root: Node, src: &[u8]) -> Vec<usize> {
    let mut set = BTreeSet::new();
    for (n, _) in preorder(root) {
        if n.kind() == "command" {
            set.extend(bare_newline_offsets(n, src).0);
        }
    }
    set.into_iter().collect()
}

/// `_loop_parts`: the variable, the values (None when there is no `in`) and
/// the body of a for loop.
fn loop_parts<'t>(node: &Node<'t>) -> (Option<Node<'t>>, Option<Vec<Node<'t>>>, Option<Node<'t>>) {
    let kids = children(node);
    let var = kids.iter().find(|c| c.kind() == "variable_name").copied();
    let body = kids.iter().find(|c| c.kind() == "do_group").copied();
    let start = kids.iter().position(|c| c.kind() == "in");
    match (start, body) {
        (Some(st), Some(b)) => {
            let end = kids.iter().position(|c| *c == b).unwrap_or(kids.len());
            let values = kids[st + 1..end].iter().filter(|c| !matches!(c.kind(), ";" | "\n" | "&")).copied().collect();
            (var, Some(values), body)
        }
        _ => (var, None, body),
    }
}

enum Item<'t> {
    Node(Node<'t>, Env),
    Bind(Env, String, Option<String>),
}

impl ShellParser {
    /// `shell_decompose.read_line`. Raises what the oracle raises
    /// (UnicodeEncodeError for a lone surrogate).
    pub fn read_line(&mut self, command: &str) -> Result<Line, PyErr> {
        let first = self.read_line_once(command)?;
        if !command.contains("\\\n") {
            return Ok(first);
        }
        let joined = self.read_line_once(&command.replace("\\\n", ""))?;
        if !joined.ok || !first.ok {
            return Ok(joined);
        }
        let seen: HashSet<String> = first.commands.iter().map(|c| c.text.clone()).collect();
        let and_chain = first.and_chain && joined.and_chain;
        let mut commands = first.commands;
        commands.extend(joined.commands.into_iter().filter(|c| !seen.contains(&c.text)));
        Ok(Line { ok: true, commands, reason: String::new(), and_chain })
    }

    /// `_read_line`.
    fn read_line_once(&mut self, command: &str) -> Result<Line, PyErr> {
        let mut src = encode_utf8_strict(command)?;
        let mut settled = None;
        for _ in 0..MAX_FUSION_SPLIT_DEPTH {
            let tree = match self.parse(&src) {
                Some(t) => t,
                None => return Ok(line_reject("malformed shell (parse error)")),
            };
            if tree.root_node().has_error() {
                return Ok(line_reject("malformed shell (parse error)"));
            }
            let fused = fused_offsets(tree.root_node(), &src);
            if fused.is_empty() {
                settled = Some(tree);
                break;
            }
            let ends: HashSet<usize> = preorder(tree.root_node())
                .iter()
                .filter(|(n, _)| n.kind() == "comment")
                .map(|(n, _)| n.end_byte())
                .collect();
            let rewritten = rewrite_fused_newlines(&src, &fused, &ends);
            let clean = self.parse(&rewritten).is_some_and(|t| !t.root_node().has_error());
            if rewritten == src || !clean {
                return Ok(line_reject(FUSION_REASON));
            }
            src = rewritten;
        }
        let tree = match settled {
            Some(t) => t,
            None => return Ok(line_reject("ambiguous shell (fusion repair did not settle)")),
        };
        let src = &src[..];
        let mut out: Vec<SimpleCommand> = Vec::new();
        let mut stack: Vec<Item> = vec![Item::Node(tree.root_node(), new_env(&Default::default()))];
        while let Some(item) = stack.pop() {
            let (node, env) = match item {
                Item::Bind(env, name, value) => {
                    match value {
                        None => {
                            env.borrow_mut().remove(&name);
                        }
                        Some(v) => {
                            env.borrow_mut().insert(name, v);
                        }
                    }
                    continue;
                }
                Item::Node(n, e) => (n, e),
            };
            if node.is_missing() {
                return Ok(line_reject("malformed shell (missing token)"));
            }
            let kids = children(&node);
            let mut todo: Vec<Item> = Vec::new();
            if node.kind() == "for_statement" {
                let (var, values, body) = loop_parts(&node);
                let snapshot = env.borrow().clone();
                let values = values.unwrap_or_default();
                let texts: Vec<Option<String>> = values.iter().map(|v| word_text(v, src, &snapshot)).collect();
                let unroll = var.is_some()
                    && body.is_some()
                    && !values.is_empty()
                    && values.len() <= MAX_LOOP_VALUES
                    && texts.iter().all(|t| t.as_ref().is_some_and(|t| !t.contains(['*', '?', '['])));
                if unroll {
                    let (var, body) = (var.unwrap(), body.unwrap());
                    for v in &values {
                        todo.push(Item::Node(*v, env.clone()));
                    }
                    for t in texts {
                        let mut e = snapshot.clone();
                        e.insert(text(&var, src), t.unwrap());
                        todo.push(Item::Node(body, new_env(&e)));
                    }
                } else {
                    let mut inner = snapshot.clone();
                    if let Some(v) = var {
                        inner.remove(&text(&v, src));
                    }
                    let inner = new_env(&inner);
                    for c in &kids {
                        todo.push(Item::Node(*c, inner.clone()));
                    }
                }
            } else if node.kind() == "declaration_command" {
                for c in &kids {
                    todo.push(Item::Node(*c, env.clone()));
                }
                if !plain_declaration(&node, src) {
                    for c in &kids {
                        if c.kind() == "variable_name" {
                            todo.push(Item::Bind(env.clone(), text(c, src), None));
                        } else if c.kind() == "variable_assignment" {
                            let ckids = children(c);
                            if ckids.first().is_some_and(|k| k.kind() == "variable_name") {
                                todo.push(Item::Bind(env.clone(), text(&ckids[0], src), None));
                            }
                        }
                    }
                }
            } else if node.kind() == "unset_command" {
                for c in &kids {
                    todo.push(Item::Node(*c, env.clone()));
                }
                for c in &kids {
                    if c.kind() == "variable_name" {
                        todo.push(Item::Bind(env.clone(), text(c, src), None));
                    }
                }
            } else if SCOPED_NODES.contains(&node.kind()) {
                let inner = new_env(&env.borrow());
                for c in &kids {
                    todo.push(Item::Node(*c, inner.clone()));
                }
            } else if node.kind() == "variable_assignment" {
                for c in &kids {
                    todo.push(Item::Node(*c, env.clone()));
                }
                if kids.first().is_some_and(|k| k.kind() == "variable_name") {
                    let vname = text(&kids[0], src);
                    if binds(&node, src) {
                        let value = if kids.len() > 2 {
                            word_text(&kids[2], src, &env.borrow())
                        } else {
                            Some(String::new())
                        };
                        todo.push(Item::Bind(env.clone(), vname, value));
                    } else if node.parent().is_none_or(|p| p.kind() != "command") {
                        todo.push(Item::Bind(env.clone(), vname, None));
                    }
                }
            } else {
                if node.kind() == "command" {
                    let snapshot = env.borrow().clone();
                    let name = node.child_by_field_name("name");
                    let head = name.and_then(|n| {
                        let nk = children(&n);
                        if nk.len() == 1 {
                            word_text(&nk[0], src, &snapshot)
                        } else {
                            None
                        }
                    });
                    let mut words = Vec::new();
                    let mut seen_name = false;
                    for c in &kids {
                        if name.is_some_and(|n| n == *c) {
                            seen_name = true;
                            continue;
                        }
                        if !seen_name || NOT_WORDS.contains(&c.kind()) {
                            continue;
                        }
                        match word_text(c, src, &snapshot) {
                            Some(v) => words.push(Word { text: v, literal: true }),
                            None => words.push(Word { text: text(c, src), literal: false }),
                        }
                    }
                    out.push(SimpleCommand { head, words, text: text(&node, src) });
                }
                for c in &kids {
                    todo.push(Item::Node(*c, env.clone()));
                }
            }
            while let Some(t) = todo.pop() {
                stack.push(t);
            }
        }
        let and_chain = and_chain(&tree.root_node(), out.len());
        Ok(Line { ok: true, commands: out, reason: String::new(), and_chain })
    }
}

// --- the data a line writes ------------------------
//
// `shell_decompose.dataless`: the line with the data it writes cut out, so
// the warden's standing rules judge what the line touches, not the words it
// writes. A heredoc body fed to cat or tee, the arguments of echo and
// printf, and a single-quoted sed script of plain s commands are cut, only
// where the command's output goes to fd 1 or 2 or a plain file, through no
// pipe, substitution or other redirect, and the cut part holds no
// substitution. A line the parser cannot read, or one that holds a
// function, a process substitution, exec, eval, source, ., coproc, alias, a
// backslash-newline or a fused newline, comes back whole.

const BODY_SINKS: &[&str] = &["cat", "tee"];
const ARG_SINKS: &[&str] = &["echo", "printf"];
const PLAIN_OUT_OPS: &[&str] = &[">", ">>", ">|", "&>", "&>>"];
const HEREDOC_PARTS: &[&str] = &["<<", "<<-", "heredoc_start", "heredoc_body", "heredoc_end"];
const CODE_NODES: &[&str] = &["command_substitution", "process_substitution"];
const NO_DATA_HEADS: &[&str] = &["exec", "eval", "source", ".", "coproc", "alias"];
const ARG_TYPES: &[&str] = &[
    "word",
    "string",
    "raw_string",
    "concatenation",
    "ansi_c_string",
    "number",
    "simple_expansion",
    "expansion",
    "translated_string",
];

/// `_has_code`: a command or process substitution, or any arithmetic,
/// which expands a variable's value and so can reach a $(...) in it. Only a
/// plain $name or ${name} stays data (the security review).
fn has_code(node: Node) -> bool {
    preorder(node).iter().any(|(n, _)| {
        let k = n.kind();
        if CODE_NODES.contains(&k) || k == "arithmetic_expansion" {
            return true;
        }
        k == "expansion" && children(n).iter().map(|c| c.kind()).collect::<Vec<_>>() != ["${", "variable_name", "}"]
    })
}

/// `_sed_scripts`: each operand of -e or --expression, or, with none, the
/// first operand that is not an option. A file operand is never a script,
/// however it is spelled (the security review).
fn sed_scripts<'t>(args: &[Node<'t>], src: &[u8]) -> Vec<Node<'t>> {
    let (mut out, mut first, mut i, mut opts) = (Vec::new(), None, 0usize, true);
    while i < args.len() {
        let a = args[i];
        let word = (a.kind() == "word").then(|| text(&a, src));
        let w = word.as_deref();
        if opts && w == Some("--") {
            opts = false;
        } else if opts && matches!(w, Some("-e" | "--expression")) {
            if i + 1 < args.len() {
                out.push(args[i + 1]);
            }
            i += 1;
        } else if opts && matches!(w, Some("-l" | "--line-length")) {
            i += 1;
        } else if opts && w.is_some_and(|w| w.starts_with('-') && w != "-") {
        } else if first.is_none() {
            first = Some(a);
        }
        i += 1;
    }
    if !out.is_empty() {
        return out;
    }
    first.into_iter().collect()
}

/// `_plain_redirect`: a redirect that sends output to fd 1 or 2 or to a
/// plain file, or a plain heredoc.
fn plain_redirect(node: Node, src: &[u8]) -> bool {
    match node.kind() {
        "heredoc_redirect" => {
            return children(&node).into_iter().all(|c| HEREDOC_PARTS.contains(&c.kind()) || plain_redirect(c, src));
        }
        "file_redirect" => {}
        _ => return false,
    }
    let kids: Vec<Node> = children(&node).into_iter().filter(|c| c.kind() != "file_descriptor").collect();
    if kids.len() != 2 {
        return false;
    }
    let (op, dest) = (kids[0].kind(), kids[1]);
    let t = text(&dest, src);
    if op == ">&" {
        return matches!(dest.kind(), "number" | "word") && (t == "1" || t == "2");
    }
    if !PLAIN_OUT_OPS.contains(&op) || dest.kind() != "word" {
        return false;
    }
    t == "/dev/null" || !(t.starts_with("/dev/") || t.starts_with("/proc/"))
}

/// `_data_place`: a command's output goes nowhere that runs it.
fn data_place(cmd: Node, src: &[u8]) -> bool {
    let mut node = Some(cmd);
    while let Some(n) = node {
        match n.kind() {
            "pipeline" | "command_substitution" | "process_substitution" => return false,
            "redirected_statement" => {
                for c in children(&n) {
                    if matches!(c.kind(), "file_redirect" | "heredoc_redirect" | "herestring_redirect")
                        && !plain_redirect(c, src)
                    {
                        return false;
                    }
                }
            }
            _ => {}
        }
        node = n.parent();
    }
    true
}

/// `_sed_reads_a_script_file`: -f or --file.
fn sed_reads_a_script_file(word: &str) -> bool {
    if let Some(rest) = word.strip_prefix("--") {
        return rest == "file" || rest.starts_with("file=");
    }
    word.strip_prefix('-').is_some_and(|r| r.contains('f'))
}

/// `_sed_data`: a script of only s commands with plain flags (g, p, i, I,
/// m, M, a number), apart by ; or blanks. On code points, as
/// the oracle reads it.
fn sed_data(script: &str) -> bool {
    let s: Vec<char> = script.chars().collect();
    let (n, mut i, mut seen) = (s.len(), 0usize, false);
    loop {
        while i < n && " \t;".contains(s[i]) {
            i += 1;
        }
        if i >= n {
            return seen;
        }
        if s[i] != 's' || i + 1 >= n {
            return false;
        }
        let d = s[i + 1];
        if !d.is_ascii() || d.is_ascii_alphanumeric() || "\\\n \t".contains(d) {
            return false;
        }
        i += 2;
        for _ in 0..2 {
            while i < n && s[i] != d {
                if s[i] == '\n' {
                    return false;
                }
                i += if s[i] == '\\' { 2 } else { 1 };
            }
            if i >= n {
                return false;
            }
            i += 1;
        }
        while i < n && "gpiImM0123456789".contains(s[i]) {
            i += 1;
        }
        if i < n && !" \t;".contains(s[i]) {
            return false;
        }
        seen = true;
    }
}

/// `_redirect_owner`: the redirected_statement whose redirects bash binds
/// to cmd. The grammar puts the redirect of `a && b <<EOF` on the whole
/// list, while bash binds it to b, the last command. So a
/// command that ends an && list is taken up through the list; any other
/// place in a list has no redirect of its own.
fn redirect_owner(cmd: Node) -> Option<Node> {
    let (mut node, mut stmt) = (cmd, cmd.parent());
    while let Some(s) = stmt.filter(|s| s.kind() == "list") {
        let kids = children(&s);
        if kids.len() != 3
            || kids[1].kind() != "&&"
            || kids[2].end_byte() != node.end_byte()
            || kids[2].start_byte() != node.start_byte()
        {
            return None;
        }
        node = s;
        stmt = s.parent();
    }
    stmt.filter(|s| s.kind() == "redirected_statement")
}

// grep's patterns as data (cmd-2cee24265d08179f): `_grep_patterns`,
// `_terminal_redirect` and `_print_place`.

const GREP_HEADS: &[&str] = &["grep", "egrep", "fgrep"];
const GREP_SHORT_FLAGS: &str = "EFGPiyvwxcLloqsbHhnTZzaIrRUV0123456789";
const GREP_SHORT_VALUE: &str = "efmABCdD";
const GREP_LONG_VALUE: &[&str] = &[
    "--regexp",
    "--file",
    "--max-count",
    "--after-context",
    "--before-context",
    "--context",
    "--directories",
    "--devices",
    "--include",
    "--exclude",
    "--exclude-dir",
    "--exclude-from",
    "--label",
    "--binary-files",
    "--group-separator",
];
const GREP_LONG_FLAGS: &[&str] = &[
    "--recursive",
    "--dereference-recursive",
    "--line-number",
    "--ignore-case",
    "--no-ignore-case",
    "--invert-match",
    "--word-regexp",
    "--line-regexp",
    "--count",
    "--files-with-matches",
    "--files-without-match",
    "--only-matching",
    "--quiet",
    "--silent",
    "--no-messages",
    "--byte-offset",
    "--with-filename",
    "--no-filename",
    "--initial-tab",
    "--null",
    "--null-data",
    "--text",
    "--extended-regexp",
    "--fixed-strings",
    "--basic-regexp",
    "--perl-regexp",
    "--color",
    "--colour",
    "--no-group-separator",
    "--line-buffered",
    "--binary",
];
const ONE_WORD: &[&str] = &["word", "number", "raw_string", "string", "ansi_c_string"];
const UNQUOTED_EXPANSIONS: &[&str] = &["simple_expansion", "expansion", "command_substitution"];
const PRINT_FILTERS: &[&str] = &["grep", "egrep", "fgrep", "head", "tail", "wc", "cut", "tr"];
const REDIRECT_TYPES: &[&str] = &["file_redirect", "heredoc_redirect", "herestring_redirect"];

/// `_grep_patterns`: each operand of -e or --regexp, or, with neither and
/// no -f, the first operand that is not an option. Any word bash may change
/// before grep sees it gives no pattern.
fn grep_patterns<'t>(args: &[Node<'t>], src: &[u8]) -> Vec<Node<'t>> {
    let (mut pats, mut operands) = (Vec::new(), Vec::new());
    let (mut has_e, mut has_f, mut opts) = (false, false, true);
    let mut i = 0usize;
    while i < args.len() {
        let a = args[i];
        let word = text(&a, src);
        if UNQUOTED_EXPANSIONS.contains(&a.kind())
            || (a.kind() == "concatenation" && children(&a).iter().any(|c| UNQUOTED_EXPANSIONS.contains(&c.kind())))
        {
            return Vec::new();
        }
        if a.kind() != "word" && a.kind() != "number" {
            if opts && word.trim_start_matches(['\'', '"', '$']).starts_with('-') {
                return Vec::new();
            }
            operands.push(a);
            i += 1;
            continue;
        }
        if word.starts_with('\\') || word.contains('{') {
            return Vec::new();
        }
        if opts && word == "--" {
            opts = false;
        } else if opts && word.starts_with("--") {
            let (opt, eq) = match word.split_once('=') {
                Some((o, _)) => (o, true),
                None => (word.as_str(), false),
            };
            if opt == "--regexp" || opt == "--file" {
                has_e = has_e || opt == "--regexp";
                has_f = has_f || opt == "--file";
                if !eq {
                    if i + 1 >= args.len() {
                        return Vec::new();
                    }
                    if opt == "--regexp" {
                        pats.push(args[i + 1]);
                    }
                    i += 1;
                }
            } else if GREP_LONG_VALUE.contains(&opt) {
                if !eq {
                    i += 1;
                }
            } else if GREP_LONG_FLAGS.contains(&opt) {
                if eq && opt != "--color" && opt != "--colour" {
                    return Vec::new();
                }
            } else {
                return Vec::new();
            }
        } else if opts && word.starts_with('-') && word != "-" {
            let cs: Vec<char> = word.chars().collect();
            for j in 1..cs.len() {
                let ch = cs[j];
                if GREP_SHORT_FLAGS.contains(ch) {
                    continue;
                }
                if !GREP_SHORT_VALUE.contains(ch) {
                    return Vec::new();
                }
                has_e = has_e || ch == 'e';
                has_f = has_f || ch == 'f';
                if j + 1 == cs.len() {
                    if i + 1 >= args.len() {
                        return Vec::new();
                    }
                    if ch == 'e' {
                        pats.push(args[i + 1]);
                    }
                    i += 1;
                }
                break;
            }
        } else {
            operands.push(a);
        }
        i += 1;
    }
    if !has_e && !has_f && !operands.is_empty() {
        pats.push(operands[0]);
    }
    pats.into_iter()
        .filter(|p| {
            ONE_WORD.contains(&p.kind()) && !(p.kind() == "word" && text(p, src).contains(['*', '?', '[']))
        })
        .collect()
}

/// `_terminal_redirect`: a read, fd 2 joined to 1 (or 1 to 2), or output
/// to /dev/null.
fn terminal_redirect(node: Node, src: &[u8]) -> bool {
    if node.kind() != "file_redirect" {
        return false;
    }
    let kids: Vec<Node> = children(&node).into_iter().filter(|c| c.kind() != "file_descriptor").collect();
    if kids.len() != 2 {
        return false;
    }
    let (op, t) = (kids[0].kind(), text(&kids[1], src));
    match op {
        "<" => true,
        ">&" => t == "1" || t == "2",
        _ => t == "/dev/null",
    }
}

/// `_print_place`: a command's output reaches only the terminal, through a
/// pipe of plain filters at most.
fn print_place(cmd: Node, src: &[u8]) -> bool {
    let mut node = Some(cmd);
    while let Some(n) = node {
        match n.kind() {
            "command_substitution" | "process_substitution" => return false,
            "redirected_statement" => {
                for c in children(&n) {
                    if REDIRECT_TYPES.contains(&c.kind()) && !terminal_redirect(c, src) {
                        return false;
                    }
                }
            }
            "pipeline" => {
                for c in children(&n) {
                    if matches!(c.kind(), "|" | "|&") {
                        continue;
                    }
                    let mut inner = Some(c);
                    if c.kind() == "redirected_statement" {
                        for r in children(&c) {
                            if REDIRECT_TYPES.contains(&r.kind()) && !terminal_redirect(r, src) {
                                return false;
                            }
                        }
                        inner = c.child_by_field_name("body");
                    }
                    let Some(inner) = inner.filter(|x| x.kind() == "command") else {
                        return false;
                    };
                    let Some(name) = inner.child_by_field_name("name") else {
                        return false;
                    };
                    let nk = children(&name);
                    if nk.len() != 1 || nk[0].kind() != "word" {
                        return false;
                    }
                    if !PRINT_FILTERS.contains(&text(&name, src).as_str()) {
                        return false;
                    }
                }
            }
            _ => {}
        }
        node = n.parent();
    }
    true
}

impl ShellParser {
    /// `shell_decompose.dataless`. See the notes above.
    pub fn dataless(&mut self, command: &str) -> String {
        if command.contains("\\\n") {
            return command.to_string();
        }
        // A lone surrogate: the rules that read the line refuse it whole.
        let Ok(src) = encode_utf8_strict(command) else {
            return command.to_string();
        };
        let Some(tree) = self.parse(&src) else {
            return command.to_string();
        };
        let root = tree.root_node();
        if root.has_error() || !fused_offsets(root, &src).is_empty() {
            return command.to_string();
        }
        let nodes: Vec<Node> = preorder(root).into_iter().map(|(n, _)| n).collect();
        for n in &nodes {
            if n.is_missing() || matches!(n.kind(), "function_definition" | "process_substitution") {
                return command.to_string();
            }
            if n.kind() == "command" {
                if let Some(name) = n.child_by_field_name("name") {
                    if NO_DATA_HEADS.contains(&text(&name, &src).as_str()) {
                        return command.to_string();
                    }
                }
            }
        }
        let mut cuts: Vec<(usize, usize, &[u8])> = Vec::new();
        for n in &nodes {
            if n.kind() != "command" {
                continue;
            }
            let Some(name) = n.child_by_field_name("name") else {
                continue;
            };
            let nk = children(&name);
            if nk.len() != 1 || nk[0].kind() != "word" {
                continue;
            }
            let head = text(&name, &src);
            let args = || -> Vec<Node> {
                children(n).into_iter().filter(|c| *c != name && ARG_TYPES.contains(&c.kind())).collect()
            };
            if head == "sed" {
                // A script of plain s commands writes data; it never runs.
                if !data_place(*n, &src) {
                    continue;
                }
                let args = args();
                if args.iter().any(|a| a.kind() == "word" && sed_reads_a_script_file(&text(a, &src))) {
                    continue;
                }
                for a in &sed_scripts(&args, &src) {
                    let t = text(a, &src);
                    if a.kind() == "raw_string" {
                        let inner: String = {
                            let cs: Vec<char> = t.chars().collect();
                            if cs.len() >= 2 { cs[1..cs.len() - 1].iter().collect() } else { String::new() }
                        };
                        if sed_data(&inner) {
                            cuts.push((a.start_byte(), a.end_byte(), b"''"));
                        }
                    }
                }
                continue;
            }
            if GREP_HEADS.contains(&head.as_str()) {
                // A pattern is matched, never run and never stored: grep
                // keeps it in its argv alone (cmd-2cee24265d08179f). grep
                // prints lines that hold its text, so only output that
                // reaches the terminal through plain filters lets it be cut.
                if command.contains("POSIXLY_CORRECT") || !print_place(*n, &src) {
                    continue;
                }
                for a in &grep_patterns(&args(), &src) {
                    if !has_code(*a) {
                        cuts.push((a.start_byte(), a.end_byte(), b"''"));
                    }
                }
                continue;
            }
            let (body, arg) = (BODY_SINKS.contains(&head.as_str()), ARG_SINKS.contains(&head.as_str()));
            if !body && !arg {
                continue;
            }
            if !data_place(*n, &src) {
                continue;
            }
            if arg {
                let args = args();
                if head == "printf" && args.iter().any(|a| text(a, &src).starts_with("-v")) {
                    continue;
                }
                for a in &args {
                    if !has_code(*a) {
                        cuts.push((a.start_byte(), a.end_byte(), b"''"));
                    }
                }
                continue;
            }
            let Some(stmt) = redirect_owner(*n) else {
                continue;
            };
            for r in children(&stmt) {
                if r.kind() != "heredoc_redirect" || !plain_redirect(r, &src) {
                    continue;
                }
                for b in children(&r) {
                    if b.kind() == "heredoc_body" && !has_code(b) {
                        cuts.push((b.start_byte(), b.end_byte(), b""));
                    }
                }
            }
        }
        if cuts.is_empty() {
            return command.to_string();
        }
        // sorted(cuts, reverse=True).
        cuts.sort_by(|a, b| b.cmp(a));
        let mut out = src;
        for (start, end, put) in cuts {
            let mut next = out[..start].to_vec();
            next.extend_from_slice(put);
            next.extend_from_slice(&out[end..]);
            out = next;
        }
        String::from_utf8_lossy(&out).into_owned()
    }
}

#[cfg(test)]
mod dataless_tests {
    use super::*;

    fn dl(line: &str) -> String {
        ShellParser::new().dataless(line)
    }

    /// A grep pattern is data when grep's output reaches only the terminal
    /// (cmd-2cee24265d08179f). The rows are GREP_CUT, GREP_KEPT and
    /// GREP_PRINTS of tests/test_dataless_chain.py; the Go twin is
    /// dataless_grep_test.go.
    #[test]
    fn only_a_grep_pattern_is_cut() {
        let rows: &[(&str, &str, usize)] = &[
            ("the first operand", "grep -rn MARKER src", 0),
            ("a quoted pattern, piped on", "grep -rln 'MARKER' --include=*.go src | head", 0),
            ("after options with values", "grep -m 5 -A 2 --include '*.go' MARKER src", 0),
            ("options after the pattern", "grep MARKER src -rn", 0),
            ("-e and --regexp", "grep -e MARKER --regexp MARKER src", 0),
            ("an -e in a cluster", "grep -rne MARKER src", 0),
            ("egrep", "egrep 'a|MARKER' f", 0),
            ("a context count", "grep -5 MARKER f", 0),
            ("after --", "grep -- MARKER f", 0),
            ("a file operand after -e", "grep -e x MARKER", 1),
            ("a pattern file", "grep -f MARKER f", 1),
            ("a pattern file in a cluster", "grep -rf MARKER f", 1),
            ("--file", "grep --file MARKER f", 1),
            ("a file operand after the pattern", "grep x MARKER", 1),
            ("a pattern attached to -e", "grep -eMARKER f", 1),
            ("--regexp= attached", "grep --regexp=MARKER f", 1),
            ("code in the pattern", "grep \"$(MARKER)\" f", 1),
            ("an unknown short option", "grep -J MARKER f", 1),
            ("an unknown long option", "grep --frobnicate MARKER f", 1),
            ("a quoted option", "grep '-f' MARKER f", 1),
            ("POSIXLY_CORRECT stops option permutation", "POSIXLY_CORRECT=1 grep x -e MARKER f", 1),
            ("rg is not grep", "rg MARKER src", 1),
            ("an unquoted expansion may be an option", "grep $o -e x MARKER", 1),
            ("an unquoted expansion as the pattern", "grep -e $p MARKER", 1),
            ("a brace", "grep {-f,MARKER} f", 1),
            ("a backslash before an option", "grep \\-f MARKER f", 1),
            ("a pattern a glob may split", "grep -e MARKER* f", 1),
            ("piped into xargs", "grep -rho MARKER src | head -1 | xargs rm", 1),
            ("piped into sort", "grep -rn MARKER src | sort", 1),
            ("into a file", "grep -rn MARKER src > out.txt", 1),
            ("into a file through a filter", "grep -rn MARKER src | head > out.txt", 1),
            ("in a substitution", "rm \"$(grep -o MARKER f)\"", 1),
            ("stderr into a file", "grep -rn MARKER src 2> err.txt", 1),
            ("stderr dropped, filtered", "grep -rn MARKER src 2>/dev/null | grep -v _test | head -5", 0),
            ("stderr joined", "grep -rn MARKER src 2>&1 | tail -3", 0),
            ("a count", "grep -c MARKER f | wc -l", 0),
        ];
        for (name, line, left) in rows {
            assert_eq!(dl(line).matches("MARKER").count(), *left, "{name}: {:?}", dl(line));
        }
    }

    fn hd(head: &str, tail: &str) -> String {
        format!("{head} <<'EOF'\nMARKER\nEOF{tail}")
    }

    /// A heredoc at the end of an && chain kept its body. The
    /// Go twin is dataless_chain_test.go, the oracle's
    /// tests/test_dataless_chain.py.
    #[test]
    fn a_heredoc_at_the_end_of_an_and_chain_is_cut() {
        let cut = [
            ("alone", hd("cat > t.txt", "")),
            ("end of a chain", hd("cd /w && cat > t.txt", "")),
            ("end of a longer chain", hd("cd /w && grep -n x a.go && cat > t.txt", "")),
            ("end of a chain, more lines after", hd("cd /w && cat > t.txt", "\ncd .. && go test ./w")),
            ("tee at the end of a chain", hd("cd /w && tee t.txt > /dev/null", "")),
        ];
        let kept = [
            ("a shell reads it", hd("cd /w && bash", "")),
            ("a shell reads it, alone", hd("sh", "")),
            ("piped to a shell", hd("cd /w && cat", " | sh")),
            ("the heredoc is not on the last command", "cd /w && cat > t.txt <<EOF && ls\nMARKER\nEOF".to_string()),
            ("an || chain", hd("cd /w || cat > t.txt", "")),
            ("code in an open heredoc", "cd /w && cat > t.txt <<EOF\n$(MARKER)\nEOF".to_string()),
        ];
        for (name, line) in &cut {
            assert!(!dl(line).contains("MARKER"), "{name}: the body was kept: {:?}", dl(line));
        }
        for (name, line) in &kept {
            assert!(dl(line).contains("MARKER"), "{name}: the body was cut: {:?}", dl(line));
        }
    }

    /// A sed script of plain s commands writes data; any other script keeps
    /// the line whole.
    #[test]
    fn a_plain_sed_script_only_is_cut() {
        let cut = [
            ("in place", "sed -i 's/a/MARKER/g' f"),
            ("with -e and another delimiter", "sed -i -e 's|a|MARKER|' f"),
            ("two s commands, at the end of a chain", "cd /w && sed -i 's/x/MARKER/; s/y/z/2' f"),
            ("an escaped delimiter", "sed -i 's/a\\/b/MARKER/I' f"),
        ];
        let kept = [
            ("the e flag runs the result", "sed -i 's/a/MARKER/e' f"),
            ("the w flag writes a file", "sed -i 's/a/MARKER/w out' f"),
            ("an e command", "sed 'e MARKER' f"),
            ("piped to a shell", "sed 's/a/MARKER/' f | sh"),
            ("a double-quoted script", "sed -i \"s/a/MARKER/\" f"),
            ("a script file", "sed -f MARKER.sed f"),
            ("not an s command", "sed -i '1i MARKER' f"),
        ];
        for (name, line) in cut {
            assert!(!dl(line).contains("MARKER"), "{name}: the script was kept: {:?}", dl(line));
        }
        for (name, line) in kept {
            assert!(dl(line).contains("MARKER"), "{name}: the script was cut: {:?}", dl(line));
        }
    }

    /// The security review of 7994ceec: with x='a[$(cmd)]' each form runs cmd, so in
    /// an unquoted heredoc body or a double-quoted echo word only a plain $x
    /// or ${x} stays data (dataless_chain_test.go).
    #[test]
    fn data_that_expands_arithmetic_is_kept() {
        let set = "x='a[$(MARKER)]' && ";
        for (name, form) in [
            ("arithmetic", "$((x))"),
            ("old arithmetic", "$[x]"),
            ("a subscript", "${a[x]}"),
            ("a substring offset", "${s:x}"),
            ("a substring length", "${s:0:x}"),
            ("an array slice", "${a[@]:x}"),
            ("indirection", "${!x}"),
        ] {
            let got = dl(&format!("{set}cat > t.txt <<EOF\n{form} MARKER\nEOF"));
            assert_eq!(got.matches("MARKER").count(), 2, "heredoc, {name}: {got:?}");
            let got = dl(&format!("{set}echo \"{form} MARKER\" > t.txt"));
            assert_eq!(got.matches("MARKER").count(), 2, "echo, {name}: {got:?}");
        }
        for form in ["$x", "${x}"] {
            let got = dl(&format!("cat > t.txt <<EOF\n{form} MARKER\nEOF"));
            assert!(!got.contains("MARKER"), "heredoc, plain {form} was kept: {got:?}");
            let got = dl(&format!("echo \"{form} MARKER\" > t.txt"));
            assert!(!got.contains("MARKER"), "echo, plain {form} was kept: {got:?}");
        }
    }

    #[test]
    fn only_the_sed_script_is_cut() {
        for (name, line, left) in [
            ("a file operand like a script", "sed -i 's/a/b/' 's.x.MARKER.'", 1),
            ("the script after -e, a file after it", "sed -i -e 's/a/MARKER/' 's.x.y.MARKER.'", 1),
            ("two -e scripts", "sed -e 's/a/MARKER/' -e 's/c/MARKER/' f", 0),
            ("-l takes a number before the script", "sed -n -l 5 's/a/MARKER/' f", 0),
            ("after --, the first operand is the script", "sed -- 's/a/MARKER/' 's.x.MARKER.'", 1),
        ] {
            let got = dl(line);
            assert_eq!(got.matches("MARKER").count(), left, "{name}: {got:?}");
        }
    }

    #[test]
    fn a_sed_script_with_a_non_ascii_delimiter_is_kept() {
        let line = "sed -i 's\u{a7}a\u{a7}MARKER\u{a7}' f";
        assert!(dl(line).contains("MARKER"), "cut: {:?}", dl(line));
    }
}

#[cfg(test)]
mod read_line_tests {
    use super::*;

    /// The shared vectors the Python oracle wrote (clients/read_line_cases.py).
    #[test]
    fn read_line_matches_the_oracle() {
        let path = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../fixtures/shell/read_line.jsonl");
        let body = std::fs::read_to_string(path).unwrap();
        let mut p = ShellParser::new();
        let mut n = 0;
        for line in body.lines() {
            let row: serde_json::Value = serde_json::from_str(line).unwrap();
            let command = row["command"].as_str().unwrap();
            let got = p.read_line(command).unwrap();
            assert_eq!(got.ok, row["ok"].as_bool().unwrap(), "{command:?}");
            assert_eq!(got.reason, row["reason"].as_str().unwrap(), "{command:?}");
            assert_eq!(got.and_chain, row["and_chain"].as_bool().unwrap(), "{command:?}");
            let want = row["commands"].as_array().unwrap();
            assert_eq!(got.commands.len(), want.len(), "{command:?}");
            for (g, w) in got.commands.iter().zip(want) {
                assert_eq!(g.head.as_deref(), w["head"].as_str(), "{command:?}");
                assert_eq!(g.text, w["text"].as_str().unwrap(), "{command:?}");
                let ws: Vec<(String, bool)> = w["words"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .map(|x| (x[0].as_str().unwrap().to_string(), x[1].as_bool().unwrap()))
                    .collect();
                let gs: Vec<(String, bool)> = g.words.iter().map(|x| (x.text.clone(), x.literal)).collect();
                assert_eq!(gs, ws, "{command:?}");
            }
            n += 1;
        }
        assert!(n >= 40, "read {n} vectors");
    }
}

/// The tree height below the root of a command's parse, for callers that
/// size their own recursion (the frames `walk` needs are 4 more than this
/// at the first pass).
pub fn tree_height(parser: &mut ShellParser, command: &str) -> Option<i64> {
    let src = command.as_bytes();
    let tree = parser.parse(src)?;
    Some(preorder(tree.root_node()).iter().map(|(_, d)| *d).max().unwrap_or(0))
}

/// Environment variables that let an attacker smuggle arbitrary command
/// execution, library preloading, or interpreter startup hooks through
/// otherwise allowlisted binaries (git, less, python3, node, perl, ruby,
/// shells, dynamic linker).
pub const DANGEROUS_ENV_VARS: &[&str] = &[
    "GIT_CONFIG_PARAMETERS",
    "GIT_CONFIG_COUNT",
    "GIT_CONFIG_GLOBAL",
    "GIT_CONFIG_SYSTEM",
    "GIT_SSH_COMMAND",
    "GIT_SSH",
    "GIT_EXEC_PATH",
    "GIT_ASKPASS",
    "GIT_TEMPLATE_DIR",
    "GIT_EXTERNAL_DIFF",
    "GIT_PAGER",
    "GIT_EDITOR",
    "LESSOPEN",
    "LESSCLOSE",
    "LESSKEY",
    "PAGER",
    "MANPAGER",
    "EDITOR",
    "VISUAL",
    "LD_PRELOAD",
    "LD_LIBRARY_PATH",
    "LD_AUDIT",
    "DYLD_INSERT_LIBRARIES",
    "PYTHONPATH",
    "PYTHONSTARTUP",
    "PYTHONUSERBASE",
    "NODE_OPTIONS",
    "PERL5OPT",
    "PERL5LIB",
    "RUBYOPT",
    "RUBYLIB",
    "BASH_ENV",
    "ENV",
    "ZDOTDIR",
    "CDPATH",
    "IFS",
    "PROMPT_COMMAND",
];

pub const DANGEROUS_ENV_PREFIXES: &[&str] = &[
    "GIT_CONFIG_KEY_",
    "GIT_CONFIG_VALUE_",
    "BASH_FUNC_",
];

/// Pager disable idioms (empty string or plain `cat` with no arguments) do not
/// execute arbitrary commands.
const INERT_PAGER_VARS: &[&str] = &["GIT_PAGER", "PAGER", "MANPAGER"];
const INERT_PAGER_VALUES: &[&str] = &["", "cat"];
const ENV_VALUE_OPTS: &[&str] = &["-u", "--unset", "-C", "--chdir", "-a", "--argv0"];
const ENV_SPLIT_OPTS: &[&str] = &["-S", "--split-string"];

/// True when `name` is a known execution-smuggling environment variable.
pub fn is_dangerous_env_var(name: &str) -> bool {
    DANGEROUS_ENV_VARS.contains(&name)
        || DANGEROUS_ENV_PREFIXES.iter().any(|p| name.starts_with(p))
}

fn is_smuggling_binding(name: &str, value: Option<&str>) -> bool {
    if !is_dangerous_env_var(name) {
        return false;
    }
    if INERT_PAGER_VARS.contains(&name)
        && value.is_some_and(|v| INERT_PAGER_VALUES.contains(&v))
    {
        return false;
    }
    true
}

fn record_env(found: &mut Vec<String>, name: &str) {
    if !found.iter().any(|x| x == name) {
        found.push(name.to_string());
    }
}

fn assign_literal_value(node: &Node, src: &[u8]) -> Option<String> {
    match node.child_by_field_name("value") {
        None => Some(String::new()),
        Some(val_node) => literal_text(&val_node, src),
    }
}

fn split_shlex_or_ws(s: &str) -> Vec<String> {
    crate::interpreter_parse::shlex_split(s)
        .unwrap_or_else(|_| s.split_whitespace().map(str::to_string).collect())
}

/// Scan arguments passed to `env` for dangerous `NAME=value` bindings.
fn scan_env_tokens(tokens: &[String], found: &mut Vec<String>) {
    let mut i = 0;
    let n = tokens.len();
    while i < n {
        let tok = tokens[i].as_str();
        if tok == "--" {
            break;
        }
        if ENV_VALUE_OPTS.contains(&tok) {
            i += 2;
            continue;
        }
        if ENV_SPLIT_OPTS.contains(&tok) {
            if i + 1 < n {
                let inner = split_shlex_or_ws(&tokens[i + 1]);
                scan_env_tokens(&inner, found);
            }
            i += 2;
            continue;
        }
        if let Some(payload) = tok.strip_prefix("--split-string=") {
            let inner = split_shlex_or_ws(payload);
            scan_env_tokens(&inner, found);
            i += 1;
            continue;
        }
        if let Some(payload) = tok.strip_prefix("-S") {
            if !payload.is_empty() {
                let inner = split_shlex_or_ws(payload);
                scan_env_tokens(&inner, found);
                i += 1;
                continue;
            }
        }
        if tok.starts_with('-') {
            i += 1;
            continue;
        }
        if let Some((k, v)) = tok.split_once('=') {
            if is_smuggling_binding(k, Some(v)) {
                record_env(found, k);
            }
            i += 1;
            continue;
        }
        break;
    }
}

/// Token-based fallback when tree-sitter cannot parse a shell line.
fn fallback_dangerous_env(command: &str) -> Vec<String> {
    let tokens = split_shlex_or_ws(command);
    let mut found: Vec<String> = Vec::new();
    let mut at_head = true;
    let mut in_decl = false;
    let mut i = 0;
    let n = tokens.len();
    while i < n {
        let tok = tokens[i].as_str();
        if matches!(tok, ";" | "&&" | "||" | "|" | "(" | ")") {
            at_head = true;
            in_decl = false;
            i += 1;
            continue;
        }
        if at_head && matches!(tok, "export" | "declare" | "typeset" | "local" | "readonly") {
            in_decl = true;
            at_head = false;
            i += 1;
            continue;
        }
        if at_head && tok.rsplit('/').next() == Some("env") {
            scan_env_tokens(&tokens[i + 1..], &mut found);
            at_head = false;
            i += 1;
            continue;
        }
        if (at_head || in_decl) && tok.starts_with('-') {
            i += 1;
            continue;
        }
        if (at_head || in_decl) && !tok.starts_with('-') {
            if let Some((k, v)) = tok.split_once('=') {
                if is_smuggling_binding(k, Some(v)) {
                    record_env(&mut found, k);
                }
                i += 1;
                continue;
            }
        }
        at_head = false;
        in_decl = false;
        i += 1;
    }
    found
}

impl ShellParser {
    /// Return every dangerous environment variable assigned in `command`.
    ///
    /// Detects inline prefix assignments (`VAR=val cmd`), standalone or
    /// subshell assignments (`VAR=val; cmd`, `(VAR=val; cmd)`), declaration
    /// commands (`export`, `declare`, `typeset`, `local`, `readonly`),
    /// and `env` invocations (including `env -S`). Plain command arguments
    /// such as `grep LD_PRELOAD src/` are ignored.
    pub fn find_dangerous_env_assignments(&mut self, command: &str) -> Vec<String> {
        if command.is_empty() || !command.contains('=') {
            return Vec::new();
        }
        let src = command.as_bytes();
        let tree = match self.parse(src) {
            Some(t) => t,
            None => return fallback_dangerous_env(command),
        };
        let root = tree.root_node();
        if root.has_error() {
            return fallback_dangerous_env(command);
        }

        let mut found: Vec<String> = Vec::new();
        for (node, _) in preorder(root) {
            match node.kind() {
                "variable_assignment" => {
                    if let Some(name_node) = node.child_by_field_name("name") {
                        let var_name = text(&name_node, src);
                        let val = assign_literal_value(&node, src);
                        if is_smuggling_binding(&var_name, val.as_deref()) {
                            record_env(&mut found, &var_name);
                        }
                    }
                }
                "declaration_command" => {
                    for child in children(&node) {
                        if child.kind() == "variable_assignment" {
                            continue;
                        }
                        if let Some(lit) = literal_text(&child, src) {
                            if !lit.starts_with('-') {
                                if let Some((k, v)) = lit.split_once('=') {
                                    if is_smuggling_binding(k, Some(v)) {
                                        record_env(&mut found, k);
                                    }
                                }
                            }
                        } else if !DECL_KEYWORDS.contains(&child.kind()) {
                            let raw = text(&child, src);
                            if !raw.starts_with('-') {
                                if let Some((k, _)) = raw.split_once('=') {
                                    let k = k.trim_matches(|c| c == '\'' || c == '"');
                                    if is_dangerous_env_var(k) {
                                        record_env(&mut found, k);
                                    }
                                }
                            }
                        }
                    }
                }
                "command" => {
                    if let Some(name_node) = node.child_by_field_name("name") {
                        let head_raw = text(&name_node, src);
                        if head_raw.rsplit('/').next() == Some("env") {
                            let mut env_args: Vec<String> = Vec::new();
                            for child in children(&node) {
                                if child.id() == name_node.id()
                                    || NOT_WORDS.contains(&child.kind())
                                {
                                    continue;
                                }
                                if let Some(lit) = literal_text(&child, src) {
                                    env_args.push(lit);
                                } else {
                                    let raw = text(&child, src);
                                    if !raw.starts_with('-') {
                                        if let Some((k, _)) = raw.split_once('=') {
                                            let k = k.trim_matches(|c| c == '\'' || c == '"');
                                            if is_dangerous_env_var(k) {
                                                record_env(&mut found, k);
                                            }
                                        }
                                    }
                                    env_args.push(raw);
                                }
                            }
                            scan_env_tokens(&env_args, &mut found);
                        }
                    }
                }
                _ => {}
            }
        }
        found
    }
}

/// Convenience wrapper for one-off dangerous env-var checks.
pub fn find_dangerous_env_assignments(command: &str) -> Vec<String> {
    if command.is_empty() || !command.contains('=') {
        return Vec::new();
    }
    ShellParser::new().find_dangerous_env_assignments(command)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_redirect_with_more_than_one_target_is_refused() {
        let mut p = ShellParser::new();
        for c in ["ls | FOO=1 </work/i rm x", "rm </dev/null -rf /work", "cat <a b", "echo hi >out more"] {
            let d = p.decompose(c);
            assert!(!d.ok, "{c:?} should be refused");
            assert!(d.reason.starts_with("ambiguous shell (a redirect with more than one target"), "{}", d.reason);
        }
        for c in ["<x cat y", "FOO=1 </x rm y z", "echo hi > out", "ls 2>&1 >/w/o"] {
            assert!(p.decompose(c).ok, "{c:?} should be accepted");
        }
        assert_eq!(p.decompose("cat <a b").reason, "ambiguous shell (a redirect with more than one target '<a b')");
        assert_eq!(p.decompose("$X a").reason, "non-literal command head ('$X')");
        assert_eq!(p.decompose("ls > \"$O\"").reason, "non-literal redirect target ('\"$O\"')");
    }

    #[test]
    fn fusion_across_newline_is_split_into_all_heads() {
        let mut p = ShellParser::new();
        let d = p.decompose("a1 | b1 | c1\nd1 | e1 > f.txt");
        assert!(d.ok, "{}", d.reason);
        assert_eq!(d.heads, vec!["a1", "b1", "c1", "d1", "e1"]);
        assert_eq!(d.writes, vec!["f.txt"]);
    }

    #[test]
    fn multiline_script_recovers_every_head_not_just_the_survivors() {
        let mut p = ShellParser::new();
        let d = p.decompose("echo one && grep p f | grep q | head\necho two | ls");
        assert!(d.ok, "{}", d.reason);
        for h in ["echo", "grep", "head", "ls"] {
            assert!(d.heads.iter().any(|x| x == h), "missing head {h:?} in {:?}", d.heads);
        }
    }

    #[test]
    fn quoted_newline_continuation_heredoc_and_substitution() {
        let mut p = ShellParser::new();
        assert_eq!(p.decompose("echo \"line one\nline two\"").heads, vec!["echo"]);
        assert_eq!(p.decompose("echo foo \\\nbar").heads, vec!["echo"]);
        assert_eq!(p.decompose("cat <<EOF\nhello\nworld\nEOF").heads, vec!["cat"]);
        assert!(p.decompose("x=$(echo a\necho b)").heads.iter().any(|x| x == "echo"));
        let d = p.decompose("ok1 | ok2 | ok3\n$MYSTERY arg");
        assert!(!d.ok && d.reason.contains("non-literal"), "{}", d.reason);
    }

    #[test]
    fn rewrite_does_not_create_double_semicolon() {
        let none = HashSet::new();
        assert_eq!(rewrite_fused_newlines(b"a;\nb", &[2], &none), b"a; b");
        assert_eq!(rewrite_fused_newlines(b"a\n\nb", &[1, 2], &none), b"a; b");
        assert_eq!(rewrite_fused_newlines(b"a\nb", &[1], &none), b"a;b");
    }

    #[test]
    fn fusion_across_a_comment_does_not_hide_the_post_comment_head() {
        let mut p = ShellParser::new();
        let d = p.decompose("grep a b | grep c | head\n# restore\nsed y | tail\ncmd z > out");
        assert!(d.ok, "{}", d.reason);
        for h in ["grep", "head", "sed", "tail", "cmd"] {
            assert!(d.heads.iter().any(|x| x == h), "{h} hidden by comment");
        }
        assert!(d.writes.iter().any(|w| w == "out"));
    }

    #[test]
    fn deep_trees_raise_where_python_would_and_never_overflow() {
        let mut p = ShellParser::new();
        let deep = vec!["a"; 20_000].join(" && ");
        assert_eq!(p.decompose_py(&deep, Some(10)).unwrap_err().kind, "RecursionError");
        assert!(p.decompose_py(&deep, None).unwrap().ok);
        let shallow = vec!["a"; 100].join(" && ");
        assert!(p.decompose_py(&shallow, Some(10)).unwrap().ok);
    }

    #[test]
    fn a_lone_surrogate_raises_as_the_utf8_codec_does() {
        let mut p = ShellParser::new();
        let s = format!("ls {}", crate::warden::py::text::surrogate_char(0xd800));
        let e = p.decompose_py(&s, Some(10)).unwrap_err();
        assert_eq!(e.kind, "UnicodeEncodeError");
    }
}
