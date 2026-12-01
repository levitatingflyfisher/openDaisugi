//! Willow BFT hash-graph CRDT rooms for multi-human and multi-model sync.
//!
//! Each event and summary is stored as one immutable content-addressed JSON
//! file under `<rooms_root>/<room_id>/`:
//!
//!   <rooms_root>/<room_id>/
//!       room.json
//!       events/<event_id>.json
//!       summaries/<summary_id>.json
//!
//! Canonical hashing rule (shared byte-for-byte with Python and Go clients):
//!   canonical_json(obj) = compact UTF-8 JSON with keys sorted lexicographically
//!                         by Unicode code point, no spaces, no ASCII escaping
//!   id = sha256(canonical_json(fields).as_bytes()).hexdigest()[..24]
//!
//! Every ingested event is verified for:
//! 1. Content hash integrity (recomputed SHA-256 matches `event_id` and filename).
//! 2. Required single-line summary tail (1..240 chars) for human, bot_reply, and system events.
//! 3. Causal delivery (events with missing parents stay quarantined until parents arrive).
//! 4. Kleppmann `before(u)` validity (`reply_to` and lease `prompt_id` must appear
//!    in the transitive parent cone of `u`).

use std::cmp::Reverse;
use std::collections::{BTreeMap, BTreeSet, BinaryHeap, HashMap, HashSet};
use std::fmt;
use std::fs;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::net::{SocketAddr, TcpListener, TcpStream, ToSocketAddrs};
use std::path::{Component, Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, OnceLock, RwLock};
use std::thread::{self, JoinHandle};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use regex::Regex;
use serde_json::{json, Map, Value};

use crate::datahome;
use crate::warden::sha256;

pub const ROOM_VERSION: u64 = 1;
pub const DEFAULT_MAX_VIEW_BYTES: usize = 32_768;
pub const MIN_VIEW_BYTES: usize = 256;
pub const MAX_HTTP_BODY_BYTES: usize = 16 * 1024 * 1024;
pub const BLOB_INLINE_THRESHOLD_BYTES: usize = 1_024;
pub const MAX_SUMMARY_CHARS: usize = 240;
pub const MAX_HTTP_HEADER_BYTES: usize = 65_536;
pub const DEFAULT_HTTP_BIND: &str = "127.0.0.1:8097";
pub const DEFAULT_HTTP_TIMEOUT_SECS: u64 = 15;
pub const DEFAULT_MAX_PUSH_RETRIES: usize = 4;

pub const VALID_KINDS: &[&str] = &["bot_reply", "human", "lease", "system"];
pub const SUMMARY_REQUIRED_KINDS: &[&str] = &["bot_reply", "human", "system"];
pub const VALID_TRANSPORTS: &[&str] = &["dir", "git", "http", "ssh"];

pub const SUMMARY_HINT: &str = "Include --summary '...' or end the message with <summary>one-line summary</summary> (1-240 chars).";
pub const PANDO_MISSING_NOTICE: &str = "note: no local pando store found (willow works standalone; run 'daisugi pando --help' to enable personal memory recall).";
pub const HUMAN_SUMMARY_FALLBACK: &str = "Human prompt";

static TMP_COUNTER: AtomicU64 = AtomicU64::new(1);

/// What `willow invite` says when it leaves the room's token out.
pub const INVITE_TOKEN_NOTE: &str = "note: the room's token is left out of this invite, so joining with it may fail. Add --show-token to include it.";
/// What `willow invite` says when it leaves a login out of the remote's address.
pub const INVITE_LOGIN_NOTE: &str = "note: the login in the remote's address is left out of this invite. Whoever joins needs their own.";

/// `text` with the secrets cut out of every URL in it. An http URL loses
/// everything before its `@`, because a token is often the user name there. Any
/// other URL loses only the password.
pub fn hide_url_secrets(text: &str) -> String {
    static HTTP: OnceLock<Regex> = OnceLock::new();
    static PASSWORD: OnceLock<Regex> = OnceLock::new();
    let http = HTTP
        .get_or_init(|| Regex::new(r"(?i)(https?://)[^\r\n/?#]*@").expect("a fixed pattern"));
    let password = PASSWORD.get_or_init(|| {
        Regex::new(r"(://[^\r\n/?#:@]*):[^\r\n/?#]*@").expect("a fixed pattern")
    });
    password
        .replace_all(&http.replace_all(text, "${1}"), "${1}@")
        .into_owned()
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RoomError {
    pub message: String,
    pub code: String,
    pub hint: Option<String>,
    pub tamper: bool,
}

impl RoomError {
    // git and http errors quote the remote's URL, so a message never keeps its
    // secrets.
    pub fn err(msg: impl Into<String>) -> Self {
        Self {
            message: hide_url_secrets(&msg.into()),
            code: "room_error".to_string(),
            hint: None,
            tamper: false,
        }
    }

    pub fn with_code(msg: impl Into<String>, code: impl Into<String>) -> Self {
        Self {
            message: hide_url_secrets(&msg.into()),
            code: code.into(),
            hint: None,
            tamper: false,
        }
    }

    pub fn with_code_hint(
        msg: impl Into<String>,
        code: impl Into<String>,
        hint: impl Into<String>,
    ) -> Self {
        Self {
            message: hide_url_secrets(&msg.into()),
            code: code.into(),
            hint: Some(hint.into()),
            tamper: false,
        }
    }

    pub fn tamper(msg: impl Into<String>) -> Self {
        Self {
            message: msg.into(),
            code: "room_error".to_string(),
            hint: None,
            tamper: true,
        }
    }

    pub fn tamper_with_code(
        msg: impl Into<String>,
        code: impl Into<String>,
        hint: Option<String>,
    ) -> Self {
        Self {
            message: msg.into(),
            code: code.into(),
            hint,
            tamper: true,
        }
    }

    pub fn into_tamper(mut self) -> Self {
        self.tamper = true;
        self
    }

    pub fn is_tamper(&self) -> bool {
        self.tamper
    }

    pub fn message(&self) -> &str {
        &self.message
    }

    pub fn code(&self) -> &str {
        &self.code
    }

    pub fn hint(&self) -> Option<&str> {
        self.hint.as_deref()
    }

    pub fn to_error_value(&self) -> Value {
        let mut obj = Map::new();
        obj.insert("code".into(), Value::String(self.code.clone()));
        obj.insert("error".into(), Value::String(self.message.clone()));
        if let Some(ref h) = self.hint {
            if !h.is_empty() {
                obj.insert("hint".into(), Value::String(h.clone()));
            }
        }
        obj.insert("ok".into(), Value::Bool(false));
        canonicalize_value(&Value::Object(obj))
    }
}

impl fmt::Display for RoomError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message)
    }
}

impl std::error::Error for RoomError {}

/// Recursively sort every JSON object's keys in Unicode code point order.
/// Because `serde_json` is built with `preserve_order`, explicit recursive
/// sorting guarantees identical output to Python `json.dumps(..., sort_keys=True)`.
pub fn canonicalize_value(val: &Value) -> Value {
    match val {
        Value::Object(map) => {
            let mut entries: Vec<(&String, &Value)> = map.iter().collect();
            entries.sort_by(|(a, _), (b, _)| a.cmp(b));
            let mut out = Map::with_capacity(entries.len());
            for (k, v) in entries {
                out.insert(k.clone(), canonicalize_value(v));
            }
            Value::Object(out)
        }
        Value::Array(arr) => Value::Array(arr.iter().map(canonicalize_value).collect()),
        other => other.clone(),
    }
}

/// Serialize `val` in canonical cross-language JSON form:
/// sorted keys, compact `,` and `:` separators, raw UTF-8 (no `\uXXXX` escaping,
/// no HTML escaping of `<`, `>`, `&`).
pub fn canonical_json(val: &Value) -> String {
    serde_json::to_string(&canonicalize_value(val))
        .expect("canonical JSON serialization of serde_json::Value cannot fail")
}

/// Return full 64-char lowercase SHA-256 hex digest of UTF-8 `text`.
pub fn sha256_hex(text: &str) -> String {
    sha256::hexdigest(text.as_bytes())
}

/// Return 24-char lowercase SHA-256 hex prefix of UTF-8 `text`.
pub fn sha256_hex24(text: &str) -> String {
    sha256_hex(text)[..24].to_string()
}

/// Validate a room identifier against `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`
/// and fail closed against path traversal.
pub fn validate_room_name(name: &str) -> Result<&str, RoomError> {
    let bytes = name.as_bytes();
    if bytes.is_empty() || bytes.len() > 64 {
        return Err(RoomError::with_code(
            format!(
                "invalid room name {name:?}: must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{{0,63}}$"
            ),
            "invalid_room_name",
        ));
    }
    if !bytes[0].is_ascii_alphanumeric() {
        return Err(RoomError::with_code(
            format!(
                "invalid room name {name:?}: must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{{0,63}}$"
            ),
            "invalid_room_name",
        ));
    }
    for &b in &bytes[1..] {
        if !(b.is_ascii_alphanumeric() || b == b'.' || b == b'_' || b == b'-') {
            return Err(RoomError::with_code(
                format!(
                    "invalid room name {name:?}: must match ^[a-zA-Z0-9][a-zA-Z0-9._-]{{0,63}}$"
                ),
                "invalid_room_name",
            ));
        }
    }
    if name.contains('/') || name.contains('\\') || name.contains("..") {
        return Err(RoomError::with_code(
            format!(
                "invalid room name {name:?}: path separators and '..' are not allowed"
            ),
            "invalid_room_name",
        ));
    }
    Ok(name)
}

/// Validate a 24-character lowercase hexadecimal identifier.
pub fn validate_hex24<'a>(value: &'a str, label: &str) -> Result<&'a str, RoomError> {
    let bytes = value.as_bytes();
    if bytes.len() != 24 || !bytes.iter().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f')) {
        return Err(RoomError::with_code(
            format!("invalid {label} {value:?}: expected 24 lowercase hex chars"),
            "invalid_hash",
        ));
    }
    Ok(value)
}

fn is_hex_prefix(value: &str) -> bool {
    let bytes = value.as_bytes();
    bytes.len() >= 4
        && bytes.len() <= 24
        && bytes.iter().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

fn join_splitlines_trimmed(s: &str) -> String {
    let mut parts = Vec::new();
    let mut start = 0usize;
    let bytes = s.as_bytes();
    let mut i = 0usize;
    while i < bytes.len() {
        if bytes[i] == b'\r' {
            parts.push(&s[start..i]);
            if i + 1 < bytes.len() && bytes[i + 1] == b'\n' {
                i += 2;
            } else {
                i += 1;
            }
            start = i;
        } else if bytes[i] == b'\n' {
            parts.push(&s[start..i]);
            i += 1;
            start = i;
        } else {
            i += 1;
        }
    }
    if start < bytes.len() {
        parts.push(&s[start..]);
    }
    parts.join(" ").trim().to_string()
}

fn inline_summary_tag_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"(?is)<summary>(.*?)</summary>\s*$").expect("valid inline summary regex")
    })
}

fn trailing_summary_line_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"(?i)(?:\r?\n)[ \t]*Summary:[ \t]*([^\r\n]*)[ \t]*$")
            .expect("valid trailing summary regex")
    })
}

fn md_prefix_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| {
        Regex::new(r"^(?:#{1,6}\s+|[-*+]\s+|>\s+)+").expect("valid markdown prefix regex")
    })
}

fn md_rule_only_re() -> &'static Regex {
    static RE: OnceLock<Regex> = OnceLock::new();
    RE.get_or_init(|| Regex::new(r"^[-*_`~=#]{3,}$").expect("valid markdown rule regex"))
}

fn is_py_line_break(c: char) -> bool {
    matches!(
        c,
        '\n' | '\r'
            | '\x0b'
            | '\x0c'
            | '\x1c'
            | '\x1d'
            | '\x1e'
            | '\u{0085}'
            | '\u{2028}'
            | '\u{2029}'
    )
}

fn py_splitlines(s: &str) -> Vec<&str> {
    let mut out = Vec::new();
    let mut start = 0usize;
    let mut chars = s.char_indices().peekable();
    while let Some((idx, ch)) = chars.next() {
        if is_py_line_break(ch) {
            out.push(&s[start..idx]);
            if ch == '\r' {
                if let Some(&(next_idx, '\n')) = chars.peek() {
                    chars.next();
                    start = next_idx + '\n'.len_utf8();
                    continue;
                }
            }
            start = idx + ch.len_utf8();
        }
    }
    if start < s.len() {
        out.push(&s[start..]);
    }
    out
}

fn is_py_whitespace(c: char) -> bool {
    c.is_whitespace() || matches!(c, '\x1c' | '\x1d' | '\x1e' | '\x1f')
}

fn rstrip_py_chars(slice: &[char]) -> &[char] {
    let mut end = slice.len();
    while end > 0 && is_py_whitespace(slice[end - 1]) {
        end -= 1;
    }
    &slice[..end]
}

/// Synthesize a clean 1..240 char single-line summary from human prompt text.
///
/// Picks the first non-empty meaningful line (skipping blank lines, fenced code
/// delimiters, and horizontal rules), strips leading markdown heading, bullet,
/// or quote markers, collapses whitespace to single spaces, and truncates
/// cleanly at a word boundary with `...` when exceeding `MAX_SUMMARY_CHARS`.
/// Falls back to `"Human prompt"` when `text` has no usable characters.
pub fn derive_human_summary(text: &str) -> String {
    let mut chosen = String::new();
    for raw_line in py_splitlines(text) {
        let collapsed = raw_line
            .split(is_py_whitespace)
            .filter(|tok| !tok.is_empty())
            .collect::<Vec<_>>()
            .join(" ");
        if collapsed.is_empty() {
            continue;
        }
        if collapsed.starts_with("```")
            || collapsed.starts_with("~~~")
            || md_rule_only_re().is_match(&collapsed)
        {
            continue;
        }
        let stripped = md_prefix_re().replace(&collapsed, "");
        let cleaned = stripped.trim_matches(is_py_whitespace);
        if !cleaned.is_empty() {
            chosen = cleaned.to_string();
            break;
        }
    }

    if chosen.is_empty() {
        return HUMAN_SUMMARY_FALLBACK.to_string();
    }

    let chars: Vec<char> = chosen.chars().collect();
    if chars.len() <= MAX_SUMMARY_CHARS {
        return chosen;
    }

    let limit = MAX_SUMMARY_CHARS - 3;
    let prefix = &chars[..limit];
    let cut_slice = if is_py_whitespace(chars[limit]) {
        rstrip_py_chars(prefix)
    } else if let Some(space_idx) = prefix.iter().rposition(|&c| c == ' ') {
        if space_idx >= 20 {
            rstrip_py_chars(&prefix[..space_idx])
        } else {
            rstrip_py_chars(prefix)
        }
    } else {
        rstrip_py_chars(prefix)
    };
    let final_slice = if cut_slice.is_empty() {
        prefix
    } else {
        cut_slice
    };
    let mut out: String = final_slice.iter().collect();
    out.push_str("...");
    out
}

/// Validate an event `payload["summary"]` JSON value (1..240 chars, single-line trimmed).
pub fn validate_summary_value(
    summary: Option<&Value>,
    required: bool,
) -> Result<Option<String>, RoomError> {
    let val = match summary {
        None | Some(Value::Null) => {
            if required {
                return Err(RoomError::with_code_hint(
                    "missing required event summary",
                    "missing_summary",
                    SUMMARY_HINT,
                ));
            }
            return Ok(None);
        }
        Some(v) => v,
    };
    let Some(s) = val.as_str() else {
        return Err(RoomError::with_code_hint(
            "event summary must be a string",
            "invalid_summary",
            SUMMARY_HINT,
        ));
    };
    validate_summary_str(s).map(Some)
}

fn validate_summary_str(summary: &str) -> Result<String, RoomError> {
    if summary.contains('\n') || summary.contains('\r') {
        return Err(RoomError::with_code_hint(
            "event summary must be a single line",
            "invalid_summary",
            SUMMARY_HINT,
        ));
    }
    let trimmed = summary.trim();
    if trimmed.is_empty() {
        return Err(RoomError::with_code_hint(
            "event summary must be non-empty",
            "missing_summary",
            SUMMARY_HINT,
        ));
    }
    if summary != trimmed {
        return Err(RoomError::with_code_hint(
            "event summary must be trimmed without leading or trailing whitespace",
            "invalid_summary",
            SUMMARY_HINT,
        ));
    }
    let char_len = trimmed.chars().count();
    if char_len > MAX_SUMMARY_CHARS {
        return Err(RoomError::with_code_hint(
            format!("event summary exceeds {MAX_SUMMARY_CHARS} chars ({char_len} chars)"),
            "summary_too_long",
            SUMMARY_HINT,
        ));
    }
    Ok(trimmed.to_string())
}

/// Extract and validate `(clean_text, clean_summary)` for a posted event.
///
/// Accepts either an explicit `summary` argument or an inline tail inside
/// `text` using `<summary>...</summary>` or a trailing `Summary: ...` line.
/// Fails closed if missing, empty, multi-line (for explicit `summary`), or over 240 chars.
pub fn extract_summary_and_text(
    text: &str,
    summary: Option<&str>,
) -> Result<(String, String), RoomError> {
    extract_summary_and_text_with_auto(text, summary, false)
}

/// Extract and validate `(clean_text, clean_summary)` with optional auto-summary
/// fallback (used for `human` posts when no explicit or inline summary is given).
pub fn extract_summary_and_text_with_auto(
    text: &str,
    summary: Option<&str>,
    allow_auto_summary: bool,
) -> Result<(String, String), RoomError> {
    if let Some(s) = summary {
        if s.contains('\n') || s.contains('\r') {
            return Err(RoomError::with_code_hint(
                "event summary must be a single line",
                "invalid_summary",
                SUMMARY_HINT,
            ));
        }
        let validated = validate_summary_str(s.trim())?;
        return Ok((text.to_string(), validated));
    }

    if let Some(caps) = inline_summary_tag_re().captures(text) {
        let m = caps.get(0).expect("full match");
        let inner = caps.get(1).map(|c| c.as_str()).unwrap_or("");
        let clean_sum = join_splitlines_trimmed(inner);
        let validated = validate_summary_str(&clean_sum)?;
        let clean_text = text[..m.start()].trim_end().to_string();
        return Ok((clean_text, validated));
    }

    if let Some(caps) = trailing_summary_line_re().captures(text) {
        let m = caps.get(0).expect("full match");
        let inner = caps.get(1).map(|c| c.as_str()).unwrap_or("");
        let clean_sum = inner.trim();
        let validated = validate_summary_str(clean_sum)?;
        let clean_text = text[..m.start()].trim_end().to_string();
        return Ok((clean_text, validated));
    }

    if allow_auto_summary {
        return Ok((text.to_string(), derive_human_summary(text)));
    }

    Err(RoomError::with_code_hint(
        "missing required event summary",
        "missing_summary",
        SUMMARY_HINT,
    ))
}

const BAD_ADDRESS: &str = "refusing the remote's address, because a secret in it could be printed. Percent-encode any /, ?, # or @ in a user name or password, and any ?, # or @ in a path (write @ as %40). The port is a number, there is no query string, and an ssh address holds no password. Give a relay token with --auth-token.";

/// Refuse an address whose secret `hide_url_secrets` could not find. Every remote
/// passes here before it is saved, used or printed, so the refusal never quotes it.
fn check_remote_address(target: &str) -> Result<(), RoomError> {
    static SCHEME: OnceLock<Regex> = OnceLock::new();
    static AUTHORITY: OnceLock<Regex> = OnceLock::new();
    let scheme_re =
        SCHEME.get_or_init(|| Regex::new(r"^[A-Za-z][A-Za-z0-9+.-]*$").expect("a fixed pattern"));
    let authority_re = AUTHORITY.get_or_init(|| {
        Regex::new(concat!(
            r"^(?:[^@ \t]*@)?",
            r"(?:\[[0-9A-Fa-f:.]+(?:%25[A-Za-z0-9._~-]+)?\]|[^@:\[\] \t]+)",
            r"(?::[0-9]{1,5})?$"
        ))
        .expect("a fixed pattern")
    });
    let ok = if let Some((scheme, rest)) = target.split_once("://") {
        let (authority, path) = rest.split_once('/').unwrap_or((rest, ""));
        let local = scheme.eq_ignore_ascii_case("file") && authority.is_empty();
        scheme_re.is_match(scheme)
            && !rest.contains(['?', '#'])
            && (local || (authority_re.is_match(authority) && !path.contains('@')))
    } else {
        // user:password@host:/path reads as host "user" and a path.
        let (host, path) = target.split_once(':').unwrap_or((target, ""));
        host.contains('/') || path.starts_with('/') || !path.contains('@')
    };
    if ok {
        Ok(())
    } else {
        Err(RoomError::with_code(BAD_ADDRESS, "invalid_remote"))
    }
}

/// Validate a Git remote URL or local bare repository path.
pub fn validate_git_url(repo_url_or_path: &str) -> Result<String, RoomError> {
    let trimmed = repo_url_or_path.trim();
    if trimmed.is_empty() {
        return Err(RoomError::with_code(
            "git remote must be a non-empty URL or path",
            "invalid_remote",
        ));
    }
    if trimmed.starts_with('-') {
        return Err(RoomError::with_code(
            "refusing git remote: leading '-' is not allowed",
            "invalid_remote",
        ));
    }
    let low = trimmed.to_ascii_lowercase();
    if low.starts_with("ext::") || low.starts_with("fd::") {
        return Err(RoomError::with_code(
            "refusing git remote: ext:: and fd:: transports are not allowed",
            "invalid_remote",
        ));
    }
    if trimmed.contains('\n') || trimmed.contains('\r') || trimmed.contains('\0') {
        return Err(RoomError::with_code(
            "refusing git remote with control characters",
            "invalid_remote",
        ));
    }
    check_remote_address(trimmed)?;
    let candidate = Path::new(trimmed);
    if candidate.exists() {
        return Ok(resolve_path(candidate).to_string_lossy().into_owned());
    }
    Ok(trimmed.to_string())
}

/// Validate a Git branch name against `^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`.
pub fn validate_branch(branch: &str) -> Result<&str, RoomError> {
    let bytes = branch.as_bytes();
    let valid_chars = !bytes.is_empty()
        && bytes.len() <= 128
        && bytes[0].is_ascii_alphanumeric()
        && bytes[1..]
            .iter()
            .all(|&b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'/' | b'-'));
    if !valid_chars
        || branch.contains("..")
        || branch.ends_with(".lock")
        || branch.ends_with('/')
        || branch.contains("//")
    {
        return Err(RoomError::with_code(
            format!("invalid git branch name {branch:?}"),
            "invalid_branch",
        ));
    }
    Ok(branch)
}

fn current_home() -> String {
    std::env::var("HOME").unwrap_or_else(|_| "/".to_string())
}

fn current_env_map() -> HashMap<String, String> {
    std::env::vars().collect()
}

/// Resolve the active openDaisugi data directory.
/// Honors explicit `data_dir`, then `OPENDAISUGI_HOME`, then `DAISUGI_DATA_DIR`,
/// then `datahome::dir()`.
pub fn resolve_data_dir(
    data_dir: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
) -> PathBuf {
    if let Some(d) = data_dir {
        return d.to_path_buf();
    }
    let owned_env;
    let environ = match env {
        Some(m) => m,
        None => {
            owned_env = current_env_map();
            &owned_env
        }
    };
    let owned_home;
    let home_str = match home {
        Some(h) => h,
        None => {
            owned_home = current_home();
            &owned_home
        }
    };
    let get = |k: &str| environ.get(k).cloned();
    let base = if datahome::usable(get("OPENDAISUGI_HOME"), home_str).is_some() {
        datahome::dir(get, home_str, datahome::exists)
    } else if let Some(custom) = datahome::usable(get("DAISUGI_DATA_DIR"), home_str) {
        custom
    } else {
        datahome::dir(get, home_str, datahome::exists)
    };
    PathBuf::from(base)
}

/// Result of checking for local Pando stores under `<data_dir>/pando/`.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct PandoStatus {
    pub pando_detected: bool,
    pub pando_stores: usize,
}

/// Check whether any local Pando store exists under `<data_dir>/pando/`.
pub fn detect_pando_status(
    data_dir: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
) -> PandoStatus {
    let base = resolve_data_dir(data_dir, env, home);
    let pando_root = base.join("pando");
    let mut count = 0usize;
    let is_real_dir = fs::symlink_metadata(&pando_root)
        .map(|m| m.is_dir() && !m.file_type().is_symlink())
        .unwrap_or(false);
    if is_real_dir {
        if let Ok(rd) = fs::read_dir(&pando_root) {
            for entry in rd.flatten() {
                let ft = match entry.file_type() {
                    Ok(ft) => ft,
                    Err(_) => continue,
                };
                if ft.is_symlink() || !ft.is_dir() {
                    continue;
                }
                let name = entry.file_name();
                if let Some(s) = name.to_str() {
                    if !s.starts_with('.') {
                        count += 1;
                    }
                }
            }
        }
    }
    PandoStatus {
        pando_detected: count > 0,
        pando_stores: count,
    }
}

/// Resolve the default rooms root directory:
/// honors explicit `root`, then `OPENDAISUGI_HOME`, then `DAISUGI_DATA_DIR`,
/// then `datahome::dir()`.
pub fn default_rooms_root(
    root: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
) -> PathBuf {
    if let Some(r) = root {
        return r.to_path_buf();
    }
    resolve_data_dir(None, env, home).join("rooms")
}

/// Resolve a path like Python's `Path.resolve()` even when leaf segments do not exist yet.
fn resolve_path(p: &Path) -> PathBuf {
    let abs = if p.is_absolute() {
        p.to_path_buf()
    } else {
        std::env::current_dir()
            .unwrap_or_else(|_| PathBuf::from("/"))
            .join(p)
    };
    let mut normalized = PathBuf::new();
    for comp in abs.components() {
        match comp {
            Component::Prefix(pre) => normalized.push(pre.as_os_str()),
            Component::RootDir => normalized.push(comp.as_os_str()),
            Component::CurDir => {}
            Component::ParentDir => {
                normalized.pop();
            }
            Component::Normal(part) => normalized.push(part),
        }
    }
    // Canonicalize the deepest existing ancestor so symlinks match Python Path.resolve().
    let mut cur = normalized.as_path();
    let mut tail: Vec<&std::ffi::OsStr> = Vec::new();
    loop {
        if let Ok(canon) = fs::canonicalize(cur) {
            let mut out = canon;
            for part in tail.into_iter().rev() {
                out.push(part);
            }
            return out;
        }
        match (cur.parent(), cur.file_name()) {
            (Some(parent), Some(name)) => {
                tail.push(name);
                cur = parent;
            }
            _ => return normalized,
        }
    }
}

/// Resolve and containment-check the directory for room `name`.
pub fn room_dir(
    name: &str,
    root: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
) -> Result<PathBuf, RoomError> {
    let valid = validate_room_name(name)?;
    let base = resolve_path(&default_rooms_root(root, env, home));
    let target = resolve_path(&base.join(valid));
    if target.parent() != Some(base.as_path()) {
        return Err(RoomError::err(format!(
            "room path escaped root directory: {name:?}"
        )));
    }
    Ok(target)
}

/// Compute the deterministic 24-hex SHA-256 event identifier.
pub fn compute_event_id(
    room_id: &str,
    author: &str,
    kind: &str,
    payload: &Map<String, Value>,
    parents: &[String],
    hlc_ms: u64,
) -> String {
    let unique_parents: BTreeSet<&str> = parents.iter().map(|s| s.as_str()).collect();
    let parents_val: Vec<Value> = unique_parents
        .into_iter()
        .map(|s| Value::String(s.to_string()))
        .collect();
    let mut obj = Map::new();
    obj.insert("author".into(), Value::String(author.to_string()));
    obj.insert("hlc_ms".into(), Value::Number(hlc_ms.into()));
    obj.insert("kind".into(), Value::String(kind.to_string()));
    obj.insert("parents".into(), Value::Array(parents_val));
    obj.insert("payload".into(), Value::Object(payload.clone()));
    obj.insert("room_id".into(), Value::String(room_id.to_string()));
    sha256_hex24(&canonical_json(&Value::Object(obj)))
}

/// Compute the deterministic 24-hex SHA-256 summary identifier.
pub fn compute_summary_id(
    room_id: &str,
    span_hashes: &[String],
    level: u64,
    model_id: &str,
    summary_text: &str,
    hlc_ms: u64,
    author: &str,
) -> String {
    let unique_span: BTreeSet<&str> = span_hashes.iter().map(|s| s.as_str()).collect();
    let span_val: Vec<Value> = unique_span
        .into_iter()
        .map(|s| Value::String(s.to_string()))
        .collect();
    let mut obj = Map::new();
    obj.insert("author".into(), Value::String(author.to_string()));
    obj.insert("hlc_ms".into(), Value::Number(hlc_ms.into()));
    obj.insert("level".into(), Value::Number(level.into()));
    obj.insert("model_id".into(), Value::String(model_id.to_string()));
    obj.insert("room_id".into(), Value::String(room_id.to_string()));
    obj.insert("span_hashes".into(), Value::Array(span_val));
    obj.insert("summary_text".into(), Value::String(summary_text.to_string()));
    sha256_hex24(&canonical_json(&Value::Object(obj)))
}

fn value_as_nonneg_u64(v: &Value, label: &str) -> Result<u64, RoomError> {
    match v {
        Value::Number(n) => {
            if let Some(u) = n.as_u64() {
                Ok(u)
            } else {
                Err(RoomError::err(format!(
                    "invalid {label} {v}: expected non-negative integer"
                )))
            }
        }
        _ => Err(RoomError::err(format!(
            "invalid {label} {v}: expected non-negative integer"
        ))),
    }
}

fn is_truthy_json(v: &Value) -> bool {
    match v {
        Value::Null => false,
        Value::Bool(b) => *b,
        Value::Number(n) => {
            if let Some(u) = n.as_u64() {
                u != 0
            } else if let Some(i) = n.as_i64() {
                i != 0
            } else if let Some(f) = n.as_f64() {
                f != 0.0
            } else {
                true
            }
        }
        Value::String(s) => !s.is_empty(),
        Value::Array(a) => !a.is_empty(),
        Value::Object(m) => !m.is_empty(),
    }
}

/// Immutable content-addressed event in a Willow hash-graph room.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RoomEvent {
    pub event_id: String,
    pub room_id: String,
    pub author: String,
    pub kind: String,
    pub payload: Map<String, Value>,
    pub parents: Vec<String>,
    pub hlc_ms: u64,
}

impl RoomEvent {
    pub fn new(
        room_id: impl Into<String>,
        author: impl Into<String>,
        kind: impl Into<String>,
        payload: Map<String, Value>,
        parents: Vec<String>,
        hlc_ms: u64,
    ) -> Result<Self, RoomError> {
        let room_id = room_id.into();
        let author = author.into();
        let kind = kind.into();
        validate_room_name(&room_id)?;
        if author.trim().is_empty() {
            return Err(RoomError::with_code_hint(
                "event author must be a non-empty string",
                "invalid_author",
                "Provide a non-empty author string (for example 'alice' or 'bot-claude').",
            ));
        }
        if !VALID_KINDS.contains(&kind.as_str()) {
            return Err(RoomError::with_code_hint(
                format!(
                    "invalid event kind {kind:?}: expected one of {:?}",
                    VALID_KINDS
                ),
                "invalid_kind",
                format!("Use one of: {}.", VALID_KINDS.join(", ")),
            ));
        }
        validate_summary_value(
            payload.get("summary"),
            SUMMARY_REQUIRED_KINDS.contains(&kind.as_str()),
        )?;
        let mut clean_parents_set = BTreeSet::new();
        for p in &parents {
            validate_hex24(p, "parent")?;
            clean_parents_set.insert(p.clone());
        }
        let clean_parents: Vec<String> = clean_parents_set.into_iter().collect();
        let canon_payload = match canonicalize_value(&Value::Object(payload)) {
            Value::Object(m) => m,
            _ => unreachable!(),
        };
        let event_id = compute_event_id(
            &room_id,
            &author,
            &kind,
            &canon_payload,
            &clean_parents,
            hlc_ms,
        );
        Ok(Self {
            event_id,
            room_id,
            author,
            kind,
            payload: canon_payload,
            parents: clean_parents,
            hlc_ms,
        })
    }

    pub fn to_value(&self) -> Value {
        let mut obj = Map::new();
        obj.insert("author".into(), Value::String(self.author.clone()));
        obj.insert("event_id".into(), Value::String(self.event_id.clone()));
        obj.insert("hlc_ms".into(), Value::Number(self.hlc_ms.into()));
        obj.insert("kind".into(), Value::String(self.kind.clone()));
        obj.insert(
            "parents".into(),
            Value::Array(self.parents.iter().cloned().map(Value::String).collect()),
        );
        obj.insert("payload".into(), Value::Object(self.payload.clone()));
        obj.insert("room_id".into(), Value::String(self.room_id.clone()));
        canonicalize_value(&Value::Object(obj))
    }

    pub fn from_value(
        data: &Value,
        expected_room_id: Option<&str>,
        expected_event_id: Option<&str>,
    ) -> Result<Self, RoomError> {
        let map = data.as_object().ok_or_else(|| {
            RoomError::tamper_with_code("event record must be a JSON object", "invalid_json", None)
        })?;
        for key in [
            "event_id", "room_id", "author", "kind", "payload", "parents", "hlc_ms",
        ] {
            if !map.contains_key(key) {
                return Err(RoomError::tamper_with_code(
                    format!("event record missing required field {key:?}"),
                    "missing_field",
                    None,
                ));
            }
        }
        let raw_parents = map["parents"].as_array().ok_or_else(|| {
            RoomError::tamper_with_code(
                "event parents must be a list of strings",
                "invalid_parents",
                None,
            )
        })?;
        let mut parents = Vec::with_capacity(raw_parents.len());
        for p in raw_parents {
            let s = p.as_str().ok_or_else(|| {
                RoomError::tamper_with_code(
                    "event parents must be a list of strings",
                    "invalid_parents",
                    None,
                )
            })?;
            parents.push(s.to_string());
        }
        let claimed_id = map["event_id"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("event_id must be a string", "invalid_event_id", None)
        })?;
        let room_id = map["room_id"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("room_id must be a string", "invalid_room_name", None)
        })?;
        if let Some(exp_rid) = expected_room_id {
            if room_id != exp_rid {
                return Err(RoomError::tamper_with_code(
                    format!("event room mismatch: expected {exp_rid:?}, got {room_id:?}"),
                    "room_mismatch",
                    None,
                ));
            }
        }
        let author = map["author"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("event author must be a non-empty string", "invalid_author", None)
        })?;
        let kind = map["kind"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("kind must be a string", "invalid_kind", None)
        })?;
        let payload = map["payload"]
            .as_object()
            .ok_or_else(|| {
                RoomError::tamper_with_code(
                    "event payload must be a JSON object",
                    "invalid_payload",
                    None,
                )
            })?
            .clone();
        let hlc_ms = value_as_nonneg_u64(&map["hlc_ms"], "hlc_ms")
            .map_err(|e| RoomError::tamper_with_code(e.message, "invalid_integer", e.hint))?;

        let ev = Self::new(room_id, author, kind, payload, parents, hlc_ms)
            .map_err(|e| e.into_tamper())?;

        if ev.event_id != claimed_id {
            return Err(RoomError::tamper_with_code(
                format!(
                    "event hash mismatch: claimed {claimed_id:?}, computed {:?}",
                    ev.event_id
                ),
                "hash_mismatch",
                Some(
                    "Recompute event_id from canonical JSON over (room_id, author, kind, payload, parents, hlc_ms)."
                        .to_string(),
                ),
            ));
        }
        if let Some(exp_eid) = expected_event_id {
            if ev.event_id != exp_eid {
                return Err(RoomError::tamper_with_code(
                    format!(
                        "event filename mismatch: expected {exp_eid:?}, got {:?}",
                        ev.event_id
                    ),
                    "filename_mismatch",
                    None,
                ));
            }
        }
        Ok(ev)
    }
}

/// Immutable content-addressed summary node in a monotonic G-Set.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SummaryNode {
    pub summary_id: String,
    pub room_id: String,
    pub span_hashes: Vec<String>,
    pub level: u64,
    pub model_id: String,
    pub summary_text: String,
    pub hlc_ms: u64,
    pub author: String,
}

impl SummaryNode {
    pub fn new(
        room_id: impl Into<String>,
        span_hashes: Vec<String>,
        level: u64,
        model_id: impl Into<String>,
        summary_text: impl Into<String>,
        hlc_ms: u64,
        author: impl Into<String>,
    ) -> Result<Self, RoomError> {
        let room_id = room_id.into();
        let model_id = model_id.into();
        let summary_text = summary_text.into();
        let author = author.into();
        validate_room_name(&room_id)?;
        if span_hashes.is_empty() {
            return Err(RoomError::err("summary span_hashes must be non-empty"));
        }
        let mut clean_span_set = BTreeSet::new();
        for h in &span_hashes {
            validate_hex24(h, "span hash")?;
            clean_span_set.insert(h.clone());
        }
        let clean_span: Vec<String> = clean_span_set.into_iter().collect();
        if model_id.trim().is_empty() {
            return Err(RoomError::err("summary model_id must be a non-empty string"));
        }
        if author.trim().is_empty() {
            return Err(RoomError::err("summary author must be a non-empty string"));
        }
        let summary_id = compute_summary_id(
            &room_id,
            &clean_span,
            level,
            &model_id,
            &summary_text,
            hlc_ms,
            &author,
        );
        Ok(Self {
            summary_id,
            room_id,
            span_hashes: clean_span,
            level,
            model_id,
            summary_text,
            hlc_ms,
            author,
        })
    }

    pub fn span_key(&self) -> String {
        let span_val = Value::Array(self.span_hashes.iter().cloned().map(Value::String).collect());
        format!("L{}:{}", self.level, sha256_hex24(&canonical_json(&span_val)))
    }

    pub fn to_value(&self) -> Value {
        let mut obj = Map::new();
        obj.insert("author".into(), Value::String(self.author.clone()));
        obj.insert("hlc_ms".into(), Value::Number(self.hlc_ms.into()));
        obj.insert("level".into(), Value::Number(self.level.into()));
        obj.insert("model_id".into(), Value::String(self.model_id.clone()));
        obj.insert("room_id".into(), Value::String(self.room_id.clone()));
        obj.insert(
            "span_hashes".into(),
            Value::Array(self.span_hashes.iter().cloned().map(Value::String).collect()),
        );
        obj.insert("summary_id".into(), Value::String(self.summary_id.clone()));
        obj.insert(
            "summary_text".into(),
            Value::String(self.summary_text.clone()),
        );
        canonicalize_value(&Value::Object(obj))
    }

    pub fn from_value(
        data: &Value,
        expected_room_id: Option<&str>,
        expected_summary_id: Option<&str>,
    ) -> Result<Self, RoomError> {
        let map = data
            .as_object()
            .ok_or_else(|| RoomError::tamper("summary record must be a JSON object"))?;
        for key in [
            "summary_id",
            "room_id",
            "span_hashes",
            "level",
            "model_id",
            "summary_text",
            "hlc_ms",
            "author",
        ] {
            if !map.contains_key(key) {
                return Err(RoomError::tamper(format!(
                    "summary record missing required field {key:?}"
                )));
            }
        }
        let raw_span = map["span_hashes"]
            .as_array()
            .ok_or_else(|| RoomError::tamper("summary span_hashes must be a list of strings"))?;
        let mut span = Vec::with_capacity(raw_span.len());
        for h in raw_span {
            let s = h.as_str().ok_or_else(|| {
                RoomError::tamper("summary span_hashes must be a list of strings")
            })?;
            span.push(s.to_string());
        }
        let claimed_id = map["summary_id"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("summary_id must be a string", "invalid_summary", None)
        })?;
        let room_id = map["room_id"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("room_id must be a string", "invalid_room_name", None)
        })?;
        if let Some(exp_rid) = expected_room_id {
            if room_id != exp_rid {
                return Err(RoomError::tamper_with_code(
                    format!("summary room mismatch: expected {exp_rid:?}, got {room_id:?}"),
                    "room_mismatch",
                    None,
                ));
            }
        }
        let level = value_as_nonneg_u64(&map["level"], "level")
            .map_err(|e| RoomError::tamper_with_code(e.message, "invalid_integer", e.hint))?;
        let model_id = map["model_id"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("summary model_id must be a string", "invalid_summary", None)
        })?;
        let summary_text = map["summary_text"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("summary_text must be a string", "invalid_summary", None)
        })?;
        let hlc_ms = value_as_nonneg_u64(&map["hlc_ms"], "hlc_ms")
            .map_err(|e| RoomError::tamper_with_code(e.message, "invalid_integer", e.hint))?;
        let author = map["author"].as_str().ok_or_else(|| {
            RoomError::tamper_with_code("summary author must be a string", "invalid_author", None)
        })?;

        let node = Self::new(room_id, span, level, model_id, summary_text, hlc_ms, author)
            .map_err(|e| e.into_tamper())?;

        if node.summary_id != claimed_id {
            return Err(RoomError::tamper_with_code(
                format!(
                    "summary hash mismatch: claimed {claimed_id:?}, computed {:?}",
                    node.summary_id
                ),
                "hash_mismatch",
                None,
            ));
        }
        if let Some(exp_sid) = expected_summary_id {
            if node.summary_id != exp_sid {
                return Err(RoomError::tamper_with_code(
                    format!(
                        "summary filename mismatch: expected {exp_sid:?}, got {:?}",
                        node.summary_id
                    ),
                    "filename_mismatch",
                    None,
                ));
            }
        }
        Ok(node)
    }
}

fn blob_pointer(room_id: &str, event_id: &str, text_bytes: usize) -> String {
    format!(
        "[blob: {text_bytes} bytes; run 'daisugi willow show {room_id} {event_id}' for full text]"
    )
}

fn event_text_string(ev: &RoomEvent) -> String {
    ev.payload
        .get("text")
        .map(json_scalar_display)
        .unwrap_or_default()
}

fn compact_event_entry(room_id: &str, ev: &RoomEvent) -> (Value, usize) {
    let text = event_text_string(ev);
    let text_bytes = text.len();
    let mut compact_payload = ev.payload.clone();
    compact_payload.insert(
        "text".into(),
        Value::String(blob_pointer(room_id, &ev.event_id, text_bytes)),
    );
    compact_payload.insert("blob_bytes".into(), Value::Number((text_bytes as u64).into()));
    compact_payload.insert("compacted".into(), Value::Bool(true));

    let mut entry = match ev.to_value() {
        Value::Object(m) => m,
        _ => unreachable!(),
    };
    entry.insert("payload".into(), Value::Object(compact_payload));
    (canonicalize_value(&Value::Object(entry)), text_bytes)
}

/// In-memory BFT hash-graph CRDT replica for a single Willow room.
#[derive(Debug, Clone)]
pub struct WillowRoom {
    pub room_id: String,
    pub delivered: BTreeMap<String, RoomEvent>,
    pub quarantine: BTreeMap<String, RoomEvent>,
    pub rejected: BTreeMap<String, String>,
    pub summaries: BTreeMap<String, SummaryNode>,
    pub rejected_summaries: BTreeMap<String, String>,
}

impl WillowRoom {
    pub fn new(room_id: impl Into<String>) -> Result<Self, RoomError> {
        let rid = room_id.into();
        validate_room_name(&rid)?;
        Ok(Self {
            room_id: rid,
            delivered: BTreeMap::new(),
            quarantine: BTreeMap::new(),
            rejected: BTreeMap::new(),
            summaries: BTreeMap::new(),
            rejected_summaries: BTreeMap::new(),
        })
    }

    fn before(&self, ev: &RoomEvent) -> HashSet<String> {
        let mut seen = HashSet::new();
        let mut stack: Vec<String> = ev.parents.clone();
        while let Some(parent_id) = stack.pop() {
            if !seen.insert(parent_id.clone()) {
                continue;
            }
            if let Some(parent_ev) = self.delivered.get(&parent_id) {
                for p in &parent_ev.parents {
                    stack.push(p.clone());
                }
            }
        }
        seen
    }

    fn validate_before(&self, ev: &RoomEvent) -> Result<(), String> {
        let reply_to = ev.payload.get("reply_to");
        let before_set = self.before(ev);
        if let Some(val) = reply_to {
            if !val.is_null() {
                let Some(s) = val.as_str().filter(|s| !s.is_empty()) else {
                    return Err("reply_to must be a non-empty event_id string".to_string());
                };
                if !before_set.contains(s) {
                    return Err(format!("reply_to {s:?} not in causal before(u)"));
                }
            }
        }
        if ev.kind == "lease" {
            let prompt_val = match ev.payload.get("prompt_id") {
                Some(v) if is_truthy_json(v) => Some(v),
                _ => reply_to,
            };
            match prompt_val.and_then(|v| v.as_str()) {
                Some(pid) if before_set.contains(pid) => {}
                other => {
                    return Err(format!(
                        "lease prompt_id {other:?} not in causal before(u)"
                    ));
                }
            }
        }
        Ok(())
    }

    /// Ingest one verified `RoomEvent` (idempotent, order-independent).
    pub fn ingest_event(&mut self, ev: RoomEvent) -> bool {
        if self.delivered.contains_key(&ev.event_id) || self.rejected.contains_key(&ev.event_id) {
            return false;
        }
        if ev.room_id != self.room_id {
            self.rejected.insert(
                ev.event_id.clone(),
                format!(
                    "room mismatch: expected {:?}, got {:?}",
                    self.room_id, ev.room_id
                ),
            );
            return false;
        }
        let recomputed = compute_event_id(
            &ev.room_id,
            &ev.author,
            &ev.kind,
            &ev.payload,
            &ev.parents,
            ev.hlc_ms,
        );
        if recomputed != ev.event_id {
            self.rejected.insert(
                ev.event_id.clone(),
                format!("event hash mismatch: recomputed {recomputed:?}"),
            );
            return false;
        }
        for parent in &ev.parents {
            if self.rejected.contains_key(parent) {
                self.rejected.insert(
                    ev.event_id.clone(),
                    format!("parent {parent:?} was rejected"),
                );
                return false;
            }
        }
        if !ev.parents.iter().all(|p| self.delivered.contains_key(p)) {
            self.quarantine.insert(ev.event_id.clone(), ev);
            return false;
        }

        if let Err(reason) = self.validate_before(&ev) {
            let eid = ev.event_id.clone();
            self.rejected.insert(eid.clone(), reason);
            self.reject_dependents(&eid);
            return false;
        }

        let eid = ev.event_id.clone();
        self.delivered.insert(eid.clone(), ev);
        self.quarantine.remove(&eid);
        self.drain_quarantine();
        true
    }

    fn reject_dependents(&mut self, rejected_id: &str) {
        let mut changed = true;
        let mut rejected_set: HashSet<String> = HashSet::new();
        rejected_set.insert(rejected_id.to_string());
        while changed {
            changed = false;
            let keys: Vec<String> = self.quarantine.keys().cloned().collect();
            for qid in keys {
                let has_rejected_parent = self
                    .quarantine
                    .get(&qid)
                    .map(|qev| qev.parents.iter().any(|p| rejected_set.contains(p)))
                    .unwrap_or(false);
                if has_rejected_parent {
                    self.quarantine.remove(&qid);
                    self.rejected.insert(
                        qid.clone(),
                        format!("parent {rejected_id:?} was rejected"),
                    );
                    rejected_set.insert(qid);
                    changed = true;
                }
            }
        }
    }

    fn drain_quarantine(&mut self) {
        let mut progressed = true;
        while progressed {
            progressed = false;
            let ready: Vec<String> = self
                .quarantine
                .iter()
                .filter(|(_, qev)| qev.parents.iter().all(|p| self.delivered.contains_key(p)))
                .map(|(eid, _)| eid.clone())
                .collect();
            for eid in ready {
                if let Some(qev) = self.quarantine.remove(&eid) {
                    if self.ingest_event(qev) {
                        progressed = true;
                    }
                }
            }
        }
    }

    /// Parse, hash-verify, and ingest a raw JSON event value.
    pub fn ingest_raw_event(
        &mut self,
        raw: &Value,
        expected_event_id: Option<&str>,
    ) -> (bool, String) {
        let fallback_id = expected_event_id
            .map(str::to_string)
            .or_else(|| {
                raw.as_object()
                    .and_then(|m| m.get("event_id"))
                    .and_then(|v| v.as_str())
                    .map(str::to_string)
            })
            .unwrap_or_else(|| "invalid".to_string());

        let ev = match RoomEvent::from_value(raw, Some(&self.room_id), expected_event_id) {
            Ok(ev) => ev,
            Err(exc) => {
                let msg = exc.to_string();
                let key = if self.delivered.contains_key(&fallback_id) {
                    format!("tampered:{fallback_id}")
                } else {
                    fallback_id
                };
                self.rejected.insert(key, msg.clone());
                return (false, msg);
            }
        };
        if self.delivered.contains_key(&ev.event_id) {
            return (false, "duplicate".to_string());
        }
        let eid = ev.event_id.clone();
        let accepted = self.ingest_event(ev);
        if accepted {
            return (true, "delivered".to_string());
        }
        if self.quarantine.contains_key(&eid) {
            return (false, "quarantined".to_string());
        }
        let reason = self
            .rejected
            .get(&eid)
            .cloned()
            .unwrap_or_else(|| "rejected".to_string());
        (false, reason)
    }

    /// Ingest one verified `SummaryNode` into the monotonic G-Set.
    pub fn ingest_summary(&mut self, node: SummaryNode) -> bool {
        if self.summaries.contains_key(&node.summary_id) {
            return false;
        }
        if node.room_id != self.room_id {
            self.rejected_summaries.insert(
                node.summary_id.clone(),
                format!(
                    "room mismatch: expected {:?}, got {:?}",
                    self.room_id, node.room_id
                ),
            );
            return false;
        }
        let recomputed = compute_summary_id(
            &node.room_id,
            &node.span_hashes,
            node.level,
            &node.model_id,
            &node.summary_text,
            node.hlc_ms,
            &node.author,
        );
        if recomputed != node.summary_id {
            self.rejected_summaries.insert(
                node.summary_id.clone(),
                format!("summary hash mismatch: recomputed {recomputed:?}"),
            );
            return false;
        }
        self.summaries.insert(node.summary_id.clone(), node);
        true
    }

    /// Parse, hash-verify, and ingest a raw JSON summary value.
    pub fn ingest_raw_summary(
        &mut self,
        raw: &Value,
        expected_summary_id: Option<&str>,
    ) -> (bool, String) {
        let fallback_id = expected_summary_id
            .map(str::to_string)
            .or_else(|| {
                raw.as_object()
                    .and_then(|m| m.get("summary_id"))
                    .and_then(|v| v.as_str())
                    .map(str::to_string)
            })
            .unwrap_or_else(|| "invalid".to_string());

        let node = match SummaryNode::from_value(raw, Some(&self.room_id), expected_summary_id) {
            Ok(n) => n,
            Err(exc) => {
                let msg = exc.to_string();
                let key = if self.summaries.contains_key(&fallback_id) {
                    format!("tampered:{fallback_id}")
                } else {
                    fallback_id
                };
                self.rejected_summaries.insert(key, msg.clone());
                return (false, msg);
            }
        };
        if self.summaries.contains_key(&node.summary_id) {
            return (false, "duplicate".to_string());
        }
        let sid = node.summary_id.clone();
        let accepted = self.ingest_summary(node);
        if accepted {
            (true, "delivered".to_string())
        } else {
            let reason = self
                .rejected_summaries
                .get(&sid)
                .cloned()
                .unwrap_or_else(|| "rejected".to_string());
            (false, reason)
        }
    }

    /// Return a delivered event by exact 24-hex id or unambiguous hex prefix (>= 4 chars).
    pub fn get_event(&self, event_id_or_prefix: &str) -> Result<&RoomEvent, RoomError> {
        let key = event_id_or_prefix.trim().to_ascii_lowercase();
        if let Some(ev) = self.delivered.get(&key) {
            return Ok(ev);
        }
        if is_hex_prefix(&key) {
            let matches: Vec<&RoomEvent> = self
                .delivered
                .iter()
                .filter(|(eid, _)| eid.starts_with(&key))
                .map(|(_, ev)| ev)
                .collect();
            if matches.len() == 1 {
                return Ok(matches[0]);
            }
            if matches.len() > 1 {
                return Err(RoomError::with_code(
                    format!(
                        "ambiguous event_id prefix {key:?}: matches {} events",
                        matches.len()
                    ),
                    "ambiguous_event_id",
                ));
            }
        }
        Err(RoomError::with_code(
            format!(
                "event {event_id_or_prefix:?} not found in room {:?}",
                self.room_id
            ),
            "event_not_found",
        ))
    }

    /// Sorted event IDs that have no delivered children.
    pub fn heads(&self) -> Vec<String> {
        let mut cited: HashSet<&str> = HashSet::new();
        for ev in self.delivered.values() {
            for p in &ev.parents {
                cited.insert(p.as_str());
            }
        }
        self.delivered
            .keys()
            .filter(|eid| !cited.contains(eid.as_str()))
            .cloned()
            .collect()
    }

    /// Deterministic winning summary per `span_key`.
    pub fn canonical_summaries(&self) -> Vec<SummaryNode> {
        let mut best: HashMap<String, &SummaryNode> = HashMap::new();
        for node in self.summaries.values() {
            let key = node.span_key();
            let replace = match best.get(&key) {
                None => true,
                Some(cur) => (node.hlc_ms, &node.summary_id) > (cur.hlc_ms, &cur.summary_id),
            };
            if replace {
                best.insert(key, node);
            }
        }
        let mut out: Vec<SummaryNode> = best.into_values().cloned().collect();
        out.sort_by(|a, b| {
            (a.level, a.hlc_ms, &a.summary_id).cmp(&(b.level, b.hlc_ms, &b.summary_id))
        });
        out
    }

    /// Return the newest canonical summary text or newest event summary.
    pub fn latest_summary(&self) -> Option<String> {
        let canon = self.canonical_summaries();
        if let Some(last) = canon.last() {
            return Some(last.summary_text.clone());
        }
        let ordered = self.ordered_events();
        for ev in ordered.iter().rev() {
            if let Some(s) = ev.payload.get("summary").and_then(|v| v.as_str()) {
                let trimmed = s.trim();
                if !trimmed.is_empty() {
                    return Some(trimmed.to_string());
                }
            }
        }
        None
    }

    /// Order-independent SHA-256 over all delivered events and summaries.
    pub fn digest(&self) -> String {
        let events: Vec<Value> = self
            .delivered
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let summaries: Vec<Value> = self
            .summaries
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let mut obj = Map::new();
        obj.insert("events".into(), Value::Array(events));
        obj.insert("room_id".into(), Value::String(self.room_id.clone()));
        obj.insert("summaries".into(), Value::Array(summaries));
        sha256_hex(&canonical_json(&Value::Object(obj)))
    }

    /// Lightweight room manifest (< 1 KB typical) for delta sync.
    pub fn manifest(&self) -> Value {
        let event_ids: Vec<Value> = self
            .delivered
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let summary_ids: Vec<Value> = self
            .summaries
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let heads: Vec<Value> = self.heads().into_iter().map(Value::String).collect();
        let mut obj = Map::new();
        obj.insert("digest".into(), Value::String(self.digest()));
        obj.insert("event_ids".into(), Value::Array(event_ids));
        obj.insert("heads".into(), Value::Array(heads));
        obj.insert("room_id".into(), Value::String(self.room_id.clone()));
        obj.insert("summary_ids".into(), Value::Array(summary_ids));
        canonicalize_value(&Value::Object(obj))
    }

    /// Deterministic causal topological order (tie-broken by `hlc_ms`, `event_id`).
    pub fn ordered_events(&self) -> Vec<RoomEvent> {
        let mut in_degree: HashMap<&str, usize> = HashMap::with_capacity(self.delivered.len());
        let mut children: HashMap<&str, Vec<&str>> = HashMap::with_capacity(self.delivered.len());
        for eid in self.delivered.keys() {
            children.insert(eid.as_str(), Vec::new());
        }
        for (eid, ev) in &self.delivered {
            let mut deg = 0usize;
            for parent in &ev.parents {
                if let Some(list) = children.get_mut(parent.as_str()) {
                    deg += 1;
                    list.push(eid.as_str());
                }
            }
            in_degree.insert(eid.as_str(), deg);
        }

        let mut heap: BinaryHeap<Reverse<(u64, &str)>> = BinaryHeap::new();
        for (&eid, &deg) in &in_degree {
            if deg == 0 {
                heap.push(Reverse((self.delivered[eid].hlc_ms, eid)));
            }
        }

        let mut out = Vec::with_capacity(self.delivered.len());
        while let Some(Reverse((_, eid))) = heap.pop() {
            out.push(self.delivered[eid].clone());
            if let Some(kids) = children.get(eid) {
                for &child_id in kids {
                    if let Some(d) = in_degree.get_mut(child_id) {
                        *d -= 1;
                        if *d == 0 {
                            heap.push(Reverse((self.delivered[child_id].hlc_ms, child_id)));
                        }
                    }
                }
            }
        }
        out
    }

    /// Deterministically elect one responder for `prompt_event_id`.
    pub fn elect_responder(
        &self,
        prompt_event_id: &str,
        candidates: &[&str],
        epoch: u64,
    ) -> Option<String> {
        if !self.delivered.contains_key(prompt_event_id) {
            return None;
        }
        let clean_candidates: BTreeSet<&str> = candidates
            .iter()
            .map(|c| c.trim())
            .filter(|c| !c.is_empty())
            .collect();
        if !clean_candidates.is_empty() {
            return clean_candidates
                .into_iter()
                .min_by(|&a, &b| {
                    let pa = sha256_hex(&format!("{}:{}:{}:{}", self.room_id, prompt_event_id, epoch, a));
                    let pb = sha256_hex(&format!("{}:{}:{}:{}", self.room_id, prompt_event_id, epoch, b));
                    (pa, a).cmp(&(pb, b))
                })
                .map(str::to_string);
        }

        let mut claims: Vec<(u64, String, String, String)> = Vec::new();
        for ev in self.delivered.values() {
            if ev.kind != "lease" {
                continue;
            }
            let target = match ev.payload.get("prompt_id") {
                Some(v) if is_truthy_json(v) => v.as_str(),
                _ => ev.payload.get("reply_to").and_then(|v| v.as_str()),
            };
            if target != Some(prompt_event_id) {
                continue;
            }
            let ev_epoch = match ev.payload.get("epoch") {
                None => 0u64,
                Some(Value::Number(n)) => match n.as_u64() {
                    Some(u) => u,
                    None => continue,
                },
                Some(_) => continue,
            };
            let prio = sha256_hex(&format!(
                "{}:{}:{}:{}",
                self.room_id, prompt_event_id, ev_epoch, ev.author
            ));
            claims.push((ev_epoch, prio, ev.event_id.clone(), ev.author.clone()));
        }
        if claims.is_empty() {
            return None;
        }
        let max_epoch = claims.iter().map(|c| c.0).max()?;
        claims
            .into_iter()
            .filter(|c| c.0 == max_epoch)
            .min_by(|a, b| (&a.1, &a.2).cmp(&(&b.1, &b.2)))
            .map(|c| c.3)
    }

    pub fn max_hlc_ms(&self) -> u64 {
        let mut top = 0u64;
        for ev in self.delivered.values() {
            if ev.hlc_ms > top {
                top = ev.hlc_ms;
            }
        }
        for node in self.summaries.values() {
            if node.hlc_ms > top {
                top = node.hlc_ms;
            }
        }
        top
    }

    /// Render a deterministic room view strictly `<= max_bytes` UTF-8 JSON.
    pub fn render_view(&self, max_bytes: usize) -> Result<Value, RoomError> {
        if max_bytes < MIN_VIEW_BYTES {
            return Err(RoomError::err(format!(
                "max_bytes must be >= {MIN_VIEW_BYTES}, got {max_bytes}"
            )));
        }

        let encoded_len = |obj: &Map<String, Value>| -> usize {
            canonical_json(&Value::Object(obj.clone())).len()
        };

        let heads_all: Vec<Value> = self.heads().into_iter().map(Value::String).collect();
        let mut view = Map::new();
        view.insert("digest".into(), Value::String(self.digest()));
        view.insert(
            "event_count".into(),
            Value::Number((self.delivered.len() as u64).into()),
        );
        view.insert("events".into(), Value::Array(Vec::new()));
        view.insert("heads".into(), Value::Array(heads_all));
        view.insert("room_id".into(), Value::String(self.room_id.clone()));
        view.insert("summaries".into(), Value::Array(Vec::new()));
        view.insert(
            "summary_count".into(),
            Value::Number((self.summaries.len() as u64).into()),
        );
        view.insert("truncated".into(), Value::Bool(false));

        // Trim heads list if a large concurrent fan-out alone exceeds budget.
        while encoded_len(&view) > max_bytes {
            let popped = match view.get_mut("heads").and_then(|v| v.as_array_mut()) {
                Some(arr) if !arr.is_empty() => {
                    arr.pop();
                    true
                }
                _ => false,
            };
            if !popped {
                break;
            }
            view.insert("truncated".into(), Value::Bool(true));
        }

        // Reserve up to 40% of remaining budget for canonical summaries.
        let base_len = encoded_len(&view);
        let summary_budget = ((max_bytes.saturating_sub(base_len)) as f64 * 0.4) as usize;
        let summary_limit = base_len + summary_budget;
        let canon_summaries = self.canonical_summaries();
        let mut kept_summaries: Vec<Value> = Vec::new();
        for node in canon_summaries.iter().rev() {
            let entry = json!({
                "author": node.author,
                "hlc_ms": node.hlc_ms,
                "level": node.level,
                "model_id": node.model_id,
                "summary_id": node.summary_id,
                "summary_text": node.summary_text,
            });
            let mut trial_summaries = Vec::with_capacity(kept_summaries.len() + 1);
            trial_summaries.push(entry.clone());
            trial_summaries.extend(kept_summaries.iter().cloned());
            let mut candidate = view.clone();
            candidate.insert("summaries".into(), Value::Array(trial_summaries));
            if encoded_len(&candidate) <= summary_limit {
                kept_summaries.insert(0, entry);
            } else {
                view.insert("truncated".into(), Value::Bool(true));
                break;
            }
        }
        view.insert("summaries".into(), Value::Array(kept_summaries.clone()));

        // Pack events with smart blob compaction (threshold 1,024 UTF-8 bytes, 75% budget cutoff).
        let ordered = self.ordered_events();
        let all_inline_sized = ordered
            .iter()
            .all(|ev| event_text_string(ev).len() <= BLOB_INLINE_THRESHOLD_BYTES);
        if all_inline_sized {
            let full_all: Vec<Value> = ordered.iter().map(|ev| ev.to_value()).collect();
            let mut candidate = view.clone();
            candidate.insert("events".into(), Value::Array(full_all.clone()));
            if encoded_len(&candidate) <= max_bytes {
                view.insert("events".into(), Value::Array(full_all));
                if kept_summaries.len() < canon_summaries.len() {
                    view.insert("truncated".into(), Value::Bool(true));
                    while encoded_len(&view) > max_bytes {
                        let removed = match view.get_mut("events").and_then(|v| v.as_array_mut()) {
                            Some(arr) if !arr.is_empty() => {
                                arr.remove(0);
                                true
                            }
                            _ => false,
                        };
                        if !removed {
                            break;
                        }
                    }
                }
                return Ok(canonicalize_value(&Value::Object(view)));
            }
        }

        let base_used = encoded_len(&view);
        let full_limit = base_used + ((max_bytes.saturating_sub(base_used)) as f64 * 0.75) as usize;
        let mut kept_events: Vec<Value> = Vec::new();
        let mut compact_mode = false;
        let total_events = ordered.len();
        for (idx, ev) in ordered.iter().rev().enumerate() {
            let (compact_entry, text_bytes) = compact_event_entry(&self.room_id, ev);
            let has_older = idx + 1 < total_events;
            let force_compact = compact_mode || text_bytes > BLOB_INLINE_THRESHOLD_BYTES;

            if !force_compact {
                let full_entry = ev.to_value();
                let mut trial_events = Vec::with_capacity(kept_events.len() + 1);
                trial_events.push(full_entry.clone());
                trial_events.extend(kept_events.iter().cloned());
                let mut candidate = view.clone();
                candidate.insert("events".into(), Value::Array(trial_events));
                let cand_len = encoded_len(&candidate);
                if cand_len <= max_bytes && (idx == 0 || !has_older || cand_len <= full_limit) {
                    kept_events.insert(0, full_entry);
                    continue;
                }
                compact_mode = true;
            }

            let mut trial_compact = Vec::with_capacity(kept_events.len() + 1);
            trial_compact.push(compact_entry.clone());
            trial_compact.extend(kept_events.iter().cloned());
            let mut candidate_compact = view.clone();
            candidate_compact.insert("truncated".into(), Value::Bool(true));
            candidate_compact.insert("events".into(), Value::Array(trial_compact));
            if encoded_len(&candidate_compact) <= max_bytes {
                kept_events.insert(0, compact_entry);
                view.insert("truncated".into(), Value::Bool(true));
                continue;
            }

            if idx == 0 {
                if let Some(clipped) = clip_event_to_fit(&view, &compact_entry, max_bytes) {
                    kept_events.insert(0, clipped);
                }
            }
            view.insert("truncated".into(), Value::Bool(true));
            break;
        }

        view.insert("events".into(), Value::Array(kept_events.clone()));
        if kept_events.len() < ordered.len() || kept_summaries.len() < canon_summaries.len() {
            view.insert("truncated".into(), Value::Bool(true));
        }
        while encoded_len(&view) > max_bytes {
            let removed = match view.get_mut("events").and_then(|v| v.as_array_mut()) {
                Some(arr) if !arr.is_empty() => {
                    arr.remove(0);
                    true
                }
                _ => false,
            };
            if !removed {
                break;
            }
            view.insert("truncated".into(), Value::Bool(true));
        }
        while encoded_len(&view) > max_bytes {
            let removed = match view.get_mut("summaries").and_then(|v| v.as_array_mut()) {
                Some(arr) if !arr.is_empty() => {
                    arr.remove(0);
                    true
                }
                _ => false,
            };
            if !removed {
                break;
            }
            view.insert("truncated".into(), Value::Bool(true));
        }

        Ok(canonicalize_value(&Value::Object(view)))
    }

    /// Render a bounded markdown view strictly `<= max_bytes` UTF-8 bytes.
    pub fn render_markdown(&self, max_bytes: usize) -> Result<String, RoomError> {
        if max_bytes < MIN_VIEW_BYTES {
            return Err(RoomError::err(format!(
                "max_bytes must be >= {MIN_VIEW_BYTES}, got {max_bytes}"
            )));
        }

        let heads_list = self.heads();
        let mut heads_preview = heads_list
            .iter()
            .take(8)
            .map(|h| &h[..h.len().min(8)])
            .collect::<Vec<_>>()
            .join(", ");
        if heads_list.len() > 8 {
            heads_preview.push_str(&format!(", +{} more", heads_list.len() - 8));
        }
        let heads_display = if heads_preview.is_empty() {
            "none".to_string()
        } else {
            heads_preview
        };
        let header = format!(
            "# Willow Room: {}\n- Digest: `{}`\n- Events: {} | Summaries: {} | Heads: {}\n",
            self.room_id,
            self.digest(),
            self.delivered.len(),
            self.summaries.len(),
            heads_display
        );

        let ordered = self.ordered_events();
        let canon_summaries = self.canonical_summaries();
        let summary_lines: Vec<String> = canon_summaries
            .iter()
            .map(|n| {
                format!(
                    "- [L{} | {} | {}] {}",
                    n.level,
                    n.model_id,
                    n.author,
                    single_line(&n.summary_text)
                )
            })
            .collect();
        let omitted_note =
            format!("_(older events omitted to stay within {max_bytes} bytes)_\n");

        let assemble = |s_lines: &[String], e_lines: &[String], truncated: bool| -> String {
            let mut out = String::from(&header);
            if !s_lines.is_empty() {
                out.push_str("\n## Summaries\n");
                out.push_str(&s_lines.join("\n"));
                out.push('\n');
            }
            if !e_lines.is_empty() || truncated {
                out.push_str("\n## Recent Events\n");
                if truncated {
                    out.push_str(&omitted_note);
                }
                if !e_lines.is_empty() {
                    out.push_str(&e_lines.join("\n"));
                    out.push('\n');
                }
            }
            out
        };

        let mut kept_summaries: Vec<String> = Vec::new();
        let summary_cap = header.len().max((max_bytes as f64 * 0.4) as usize);
        let mut truncated = false;
        for line in summary_lines.iter().rev() {
            let mut trial_s = Vec::with_capacity(kept_summaries.len() + 1);
            trial_s.push(line.clone());
            trial_s.extend(kept_summaries.iter().cloned());
            if assemble(&trial_s, &[], false).len() <= summary_cap {
                kept_summaries.insert(0, line.clone());
            } else {
                truncated = true;
                break;
            }
        }

        let total_events = ordered.len();
        let all_inline_sized = ordered
            .iter()
            .all(|ev| event_text_string(ev).len() <= BLOB_INLINE_THRESHOLD_BYTES);
        if all_inline_sized {
            let all_lines: Vec<String> = ordered
                .iter()
                .map(|ev| format_event_md_line(&self.room_id, ev, false))
                .collect();
            let full_doc = assemble(&kept_summaries, &all_lines, truncated);
            if full_doc.len() <= max_bytes {
                return Ok(full_doc);
            }
        }

        let base_md_len = assemble(&kept_summaries, &[], true).len();
        let full_md_limit =
            base_md_len + ((max_bytes.saturating_sub(base_md_len)) as f64 * 0.75) as usize;
        let mut kept_events: Vec<String> = Vec::new();
        let mut compact_mode = false;
        for (idx, ev) in ordered.iter().rev().enumerate() {
            let text_bytes = event_text_string(ev).len();
            let has_more = idx + 1 < total_events;
            let force_compact = compact_mode || text_bytes > BLOB_INLINE_THRESHOLD_BYTES;

            if !force_compact {
                let full_line = format_event_md_line(&self.room_id, ev, false);
                let mut trial_e = Vec::with_capacity(kept_events.len() + 1);
                trial_e.push(full_line.clone());
                trial_e.extend(kept_events.iter().cloned());
                let trial_len = assemble(&kept_summaries, &trial_e, truncated || has_more).len();
                if trial_len <= max_bytes && (idx == 0 || !has_more || trial_len <= full_md_limit) {
                    kept_events.insert(0, full_line);
                    continue;
                }
                compact_mode = true;
            }

            let compact_line = format_event_md_line(&self.room_id, ev, true);
            let mut trial_c = Vec::with_capacity(kept_events.len() + 1);
            trial_c.push(compact_line.clone());
            trial_c.extend(kept_events.iter().cloned());
            if assemble(&kept_summaries, &trial_c, truncated || has_more).len() <= max_bytes {
                kept_events.insert(0, compact_line);
                continue;
            }

            if idx == 0 {
                let base_len = assemble(&kept_summaries, &[], true).len();
                let avail = max_bytes.saturating_sub(base_len).saturating_sub(8);
                if avail > 24 {
                    kept_events.insert(0, format!("{}...", utf8_truncate(&compact_line, avail)));
                }
            }
            truncated = true;
            break;
        }

        let mut result = assemble(
            &kept_summaries,
            &kept_events,
            truncated || kept_events.len() < total_events,
        );
        if result.len() > max_bytes {
            result = utf8_truncate(&result, max_bytes);
        }
        Ok(result)
    }
}

fn single_line(text: &str) -> String {
    join_splitlines_trimmed(text)
}

fn format_event_md_line(room_id: &str, ev: &RoomEvent, compact: bool) -> String {
    let mut meta_parts = vec![ev.kind.clone()];
    if let Some(model) = ev.payload.get("model").filter(|v| is_truthy_json(v)) {
        meta_parts.push(format!("model={}", json_scalar_display(model)));
    }
    if let Some(reply_to) = ev.payload.get("reply_to").filter(|v| is_truthy_json(v)) {
        let s = json_scalar_display(reply_to);
        let short: String = s.chars().take(8).collect();
        meta_parts.push(format!("reply_to={short}"));
    }
    let raw_text = event_text_string(ev);
    let text_bytes = raw_text.len();
    let summary = ev
        .payload
        .get("summary")
        .map(json_scalar_display)
        .unwrap_or_default()
        .trim()
        .to_string();
    let body = if compact {
        let pointer = blob_pointer(room_id, &ev.event_id, text_bytes);
        if !summary.is_empty() {
            format!("{summary} {pointer}")
        } else {
            pointer
        }
    } else {
        let text = single_line(&raw_text);
        if !summary.is_empty() && summary != text {
            if !text.is_empty() {
                format!("{text} | summary: {summary}")
            } else {
                summary
            }
        } else if !text.is_empty() {
            text
        } else {
            summary
        }
    };
    format!(
        "- [{}] {} ({}): {}",
        &ev.event_id[..8],
        ev.author,
        meta_parts.join(" "),
        body
    )
}

fn json_scalar_display(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        Value::Null => String::new(),
        other => other.to_string(),
    }
}

fn utf8_truncate(text: &str, max_bytes: usize) -> String {
    if text.len() <= max_bytes {
        return text.to_string();
    }
    if max_bytes == 0 {
        return String::new();
    }
    let mut end = max_bytes;
    while end > 0 && !text.is_char_boundary(end) {
        end -= 1;
    }
    text[..end].to_string()
}

fn clip_event_to_fit(
    base_view: &Map<String, Value>,
    entry: &Value,
    max_bytes: usize,
) -> Option<Value> {
    let text = entry
        .get("payload")
        .and_then(|p| p.get("text"))
        .and_then(|t| t.as_str())?;
    let chars: Vec<char> = text.chars().collect();
    let mut lo: usize = 0;
    let mut hi: usize = chars.len();
    let mut best: Option<Value> = None;
    while lo <= hi {
        let mid = lo + (hi - lo) / 2;
        let mut trimmed_text: String = chars[..mid].iter().collect();
        trimmed_text.push_str("...");
        let mut cand_entry = entry.as_object()?.clone();
        let mut trimmed_payload = cand_entry.get("payload")?.as_object()?.clone();
        trimmed_payload.insert("text".into(), Value::String(trimmed_text));
        cand_entry.insert("payload".into(), Value::Object(trimmed_payload));

        let mut cand_view = base_view.clone();
        cand_view.insert("truncated".into(), Value::Bool(true));
        cand_view.insert(
            "events".into(),
            Value::Array(vec![Value::Object(cand_entry.clone())]),
        );
        if canonical_json(&Value::Object(cand_view)).len() <= max_bytes {
            best = Some(Value::Object(cand_entry));
            lo = mid + 1;
        } else if mid == 0 {
            break;
        } else {
            hi = mid - 1;
        }
    }
    best
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

fn make_private_dirs(path: &Path) -> Result<(), RoomError> {
    fs::create_dir_all(path)
        .map_err(|e| RoomError::err(format!("failed to create {}: {e}", path.display())))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o700));
    }
    Ok(())
}

fn atomic_write_json(path: &Path, val: &Value) -> Result<(), RoomError> {
    atomic_write_json_mode(path, val, None)
}

fn atomic_write_json_mode(path: &Path, val: &Value, mode: Option<u32>) -> Result<(), RoomError> {
    let parent = path
        .parent()
        .ok_or_else(|| RoomError::err(format!("path has no parent: {}", path.display())))?;
    fs::create_dir_all(parent)
        .map_err(|e| RoomError::err(format!("failed to create {}: {e}", parent.display())))?;
    let content = format!("{}\n", canonical_json(val));
    let seq = TMP_COUNTER.fetch_add(1, Ordering::Relaxed);
    let tmp_path = parent.join(format!(".tmp-{}-{seq}.json", std::process::id()));
    let write_res = (|| -> io::Result<()> {
        let mut f = {
            #[cfg(unix)]
            {
                use std::os::unix::fs::OpenOptionsExt;
                let mut opts = fs::OpenOptions::new();
                opts.write(true).create_new(true);
                if let Some(m) = mode {
                    opts.mode(m);
                }
                opts.open(&tmp_path)?
            }
            #[cfg(not(unix))]
            {
                let _ = mode;
                fs::File::create(&tmp_path)?
            }
        };
        #[cfg(unix)]
        if let Some(m) = mode {
            use std::os::unix::fs::PermissionsExt;
            f.set_permissions(fs::Permissions::from_mode(m))?;
        }
        f.write_all(content.as_bytes())?;
        f.flush()?;
        drop(f);
        fs::rename(&tmp_path, path)?;
        Ok(())
    })();
    if let Err(e) = write_res {
        let _ = fs::remove_file(&tmp_path);
        return Err(RoomError::err(format!(
            "failed to write {}: {e}",
            path.display()
        )));
    }
    Ok(())
}

/// Validated saved remote configuration persisted in `room.json`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RemoteConfig {
    pub transport: String,
    pub target: String,
    pub branch: Option<String>,
    pub auth_token: Option<String>,
}

impl RemoteConfig {
    pub fn to_value(&self) -> Value {
        let mut obj = Map::new();
        obj.insert("transport".into(), Value::String(self.transport.clone()));
        obj.insert("target".into(), Value::String(self.target.clone()));
        if let Some(ref b) = self.branch {
            obj.insert("branch".into(), Value::String(b.clone()));
        }
        if let Some(ref tok) = self.auth_token {
            obj.insert("auth_token".into(), Value::String(tok.clone()));
        }
        canonicalize_value(&Value::Object(obj))
    }

    pub fn to_safe_value(&self) -> Value {
        let mut obj = Map::new();
        obj.insert("transport".into(), Value::String(self.transport.clone()));
        obj.insert("target".into(), Value::String(hide_url_secrets(&self.target)));
        if let Some(ref b) = self.branch {
            obj.insert("branch".into(), Value::String(b.clone()));
        }
        if self.auth_token.is_some() {
            obj.insert("auth_token_configured".into(), Value::Bool(true));
        }
        canonicalize_value(&Value::Object(obj))
    }
}

/// Parsed `willow://<transport>/<room_id>?...` invite URI.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct InviteConfig {
    pub room_id: String,
    pub remote: RemoteConfig,
}

/// Validate and normalize an HTTP/HTTPS base URL.
pub fn validate_http_url(base_url: &str) -> Result<String, RoomError> {
    let trimmed = base_url.trim();
    if trimmed.is_empty() {
        return Err(RoomError::with_code(
            "HTTP URL must be non-empty",
            "invalid_remote",
        ));
    }
    if trimmed.contains('\n') || trimmed.contains('\r') || trimmed.contains('\0') {
        return Err(RoomError::with_code(
            "HTTP URL must not contain control characters",
            "invalid_remote",
        ));
    }
    check_remote_address(trimmed)?;
    let authority = trimmed.split('/').nth(2).unwrap_or("");
    if let Some((login, _)) = authority.rsplit_once('@') {
        if !login.is_ascii() || login.contains(['[', ']']) {
            return Err(RoomError::with_code(BAD_ADDRESS, "invalid_remote"));
        }
    }
    let _ = parse_http_url(trimmed)?;
    Ok(trimmed.trim_end_matches('/').to_string())
}

/// Validate and normalize a room remote configuration.
pub fn validate_remote_config(
    transport: &str,
    target: &str,
    branch: Option<&str>,
    auth_token: Option<&str>,
) -> Result<RemoteConfig, RoomError> {
    if !VALID_TRANSPORTS.contains(&transport) {
        return Err(RoomError::with_code(
            format!(
                "invalid transport {transport:?}: expected one of {:?}",
                VALID_TRANSPORTS
            ),
            "invalid_transport",
        ));
    }
    if target.trim().is_empty() {
        return Err(RoomError::with_code(
            "remote target must be a non-empty string",
            "invalid_remote",
        ));
    }
    if target.contains('\n') || target.contains('\r') || target.contains('\0') {
        return Err(RoomError::with_code(
            "remote target must not contain control characters",
            "invalid_remote",
        ));
    }
    match transport {
        "git" => {
            let norm_target = validate_git_url(target)?;
            let norm_branch = validate_branch(branch.filter(|b| !b.is_empty()).unwrap_or("main"))?;
            Ok(RemoteConfig {
                transport: "git".to_string(),
                target: norm_target,
                branch: Some(norm_branch.to_string()),
                auth_token: None,
            })
        }
        "ssh" => {
            parse_ssh_target(target)?;
            Ok(RemoteConfig {
                transport: "ssh".to_string(),
                target: target.trim().to_string(),
                branch: None,
                auth_token: None,
            })
        }
        "http" => {
            let norm_target = validate_http_url(target)?;
            let norm_token = match auth_token {
                Some(tok) if !tok.is_empty() => {
                    if tok.contains('\n') || tok.contains('\r') {
                        return Err(RoomError::with_code(
                            "invalid auth_token",
                            "invalid_auth_token",
                        ));
                    }
                    Some(tok.to_string())
                }
                _ => None,
            };
            Ok(RemoteConfig {
                transport: "http".to_string(),
                target: norm_target,
                branch: None,
                auth_token: norm_token,
            })
        }
        "dir" => {
            let raw_dir = target.trim();
            if raw_dir.starts_with('-') {
                return Err(RoomError::with_code("invalid dir target", "invalid_remote"));
            }
            if raw_dir.contains("://") {
                check_remote_address(raw_dir)?;
            }
            Ok(RemoteConfig {
                transport: "dir".to_string(),
                target: raw_dir.to_string(),
                branch: None,
                auth_token: None,
            })
        }
        _ => unreachable!(),
    }
}

fn percent_encode(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for &b in input.as_bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'.' | b'_' | b'~') {
            out.push(b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

fn hex_val(b: u8) -> Option<u8> {
    match b {
        b'0'..=b'9' => Some(b - b'0'),
        b'a'..=b'f' => Some(b - b'a' + 10),
        b'A'..=b'F' => Some(b - b'A' + 10),
        _ => None,
    }
}

fn percent_decode_query(input: &str) -> String {
    let bytes = input.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0usize;
    while i < bytes.len() {
        if bytes[i] == b'+' {
            out.push(b' ');
            i += 1;
        } else if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let (Some(hi), Some(lo)) = (hex_val(bytes[i + 1]), hex_val(bytes[i + 2])) {
                out.push((hi << 4) | lo);
                i += 3;
                continue;
            }
            out.push(b'%');
            i += 1;
        } else {
            out.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8_lossy(&out).into_owned()
}

/// Build a copy-pasteable `willow://<transport>/<room_id>?...` invite URI.
pub fn build_invite_uri(
    room_id: &str,
    transport: &str,
    target: &str,
    branch: Option<&str>,
    auth_token: Option<&str>,
) -> Result<String, RoomError> {
    let rid = validate_room_name(room_id)?;
    let cfg = validate_remote_config(transport, target, branch, auth_token)?;
    // A login inside the target belongs to the person, not to the room.
    let target = hide_url_secrets(&cfg.target);
    let mut params: Vec<(&str, &str)> = vec![("target", &target)];
    if cfg.transport == "git" {
        if let Some(ref b) = cfg.branch {
            params.push(("branch", b));
        }
    }
    if let Some(ref tok) = cfg.auth_token {
        params.push(("token", tok));
    }
    let query = params
        .into_iter()
        .map(|(k, v)| format!("{}={}", percent_encode(k), percent_encode(v)))
        .collect::<Vec<_>>()
        .join("&");
    Ok(format!("willow://{}/{rid}?{query}", cfg.transport))
}

/// Parse and fail-closed validate a `willow://<transport>/<room_id>?...` URI.
pub fn parse_invite_uri(uri: &str) -> Result<InviteConfig, RoomError> {
    let raw = uri.trim();
    if raw.is_empty() {
        return Err(RoomError::with_code(
            "invite URI must be a non-empty string",
            "invalid_invite_uri",
        ));
    }
    if raw.contains('\n') || raw.contains('\r') || raw.contains('\0') {
        return Err(RoomError::with_code(
            "invite URI must not contain control characters",
            "invalid_invite_uri",
        ));
    }
    let (scheme, after_scheme) = raw.split_once("://").ok_or_else(|| {
        RoomError::with_code(
            "invalid invite URI scheme: expected 'willow://'",
            "invalid_invite_uri",
        )
    })?;
    if !scheme.eq_ignore_ascii_case("willow") {
        return Err(RoomError::with_code(
            format!("invalid invite URI scheme {scheme:?}: expected 'willow://'"),
            "invalid_invite_uri",
        ));
    }
    let no_frag = after_scheme.split('#').next().unwrap_or(after_scheme);
    let (netloc_and_path, query) = match no_frag.split_once('?') {
        Some((p, q)) => (p, q),
        None => (no_frag, ""),
    };
    let (transport, raw_path) = match netloc_and_path.split_once('/') {
        Some((t, p)) => (t, p),
        None => (netloc_and_path, ""),
    };
    if !VALID_TRANSPORTS.contains(&transport) {
        return Err(RoomError::with_code(
            format!(
                "invalid invite transport {transport:?}: expected one of {:?}",
                VALID_TRANSPORTS
            ),
            "invalid_transport",
        ));
    }
    let room_path = raw_path.trim_start_matches('/');
    if room_path.is_empty() || room_path.contains('/') {
        return Err(RoomError::with_code(
            format!(
                "invalid invite URI room path {raw_path:?}: expected willow://<transport>/<room_id>?..."
            ),
            "invalid_invite_uri",
        ));
    }
    let rid = validate_room_name(room_path)?.to_string();

    let mut qs: HashMap<String, String> = HashMap::new();
    for pair in query.split('&') {
        if pair.is_empty() {
            continue;
        }
        let Some((k_raw, v_raw)) = pair.split_once('=') else {
            continue;
        };
        let k = percent_decode_query(k_raw);
        let v = percent_decode_query(v_raw);
        if !v.is_empty() {
            qs.entry(k).or_insert(v);
        }
    }
    let target = qs
        .get("target")
        .filter(|s| !s.trim().is_empty())
        .ok_or_else(|| {
            RoomError::with_code(
                "invite URI missing required 'target' query parameter",
                "invalid_invite_uri",
            )
        })?;
    let branch = qs.get("branch").map(|s| s.as_str());
    let token = qs
        .get("token")
        .or_else(|| qs.get("auth_token"))
        .map(|s| s.as_str());
    let remote = validate_remote_config(transport, target, branch, token)?;
    Ok(InviteConfig {
        room_id: rid,
        remote,
    })
}

/// Create a Willow room directory layout (idempotent).
pub fn init_room(
    name: &str,
    root: Option<&Path>,
    created_ms: Option<u64>,
) -> Result<PathBuf, RoomError> {
    init_room_with_env(name, root, None, None, created_ms)
}

/// Create a Willow room directory layout with explicit environment and home.
pub fn init_room_with_env(
    name: &str,
    root: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
    created_ms: Option<u64>,
) -> Result<PathBuf, RoomError> {
    let valid = validate_room_name(name)?;
    let rdir = room_dir(valid, root, env, home)?;
    make_private_dirs(&rdir)?;
    fs::create_dir_all(rdir.join("events"))
        .map_err(|e| RoomError::err(format!("failed to create events dir: {e}")))?;
    fs::create_dir_all(rdir.join("summaries"))
        .map_err(|e| RoomError::err(format!("failed to create summaries dir: {e}")))?;
    let meta_path = rdir.join("room.json");
    if meta_path.exists() {
        let raw = fs::read_to_string(&meta_path)
            .map_err(|e| RoomError::err(format!("unreadable room.json: {e}")))?;
        let meta: Value = serde_json::from_str(&raw)
            .map_err(|e| RoomError::err(format!("unreadable room.json: {e}")))?;
        let existing_rid = meta.get("room_id").and_then(|v| v.as_str());
        if existing_rid != Some(valid) {
            return Err(RoomError::tamper(format!(
                "existing room.json has room_id={existing_rid:?}, expected {valid:?}"
            )));
        }
        return Ok(rdir);
    }
    let ts = created_ms.unwrap_or_else(now_ms);
    let meta = json!({
        "created_ms": ts,
        "room_id": valid,
        "version": ROOM_VERSION,
    });
    atomic_write_json(&meta_path, &meta)?;
    Ok(rdir)
}

fn read_room_meta(rdir: &Path) -> Result<Map<String, Value>, RoomError> {
    let meta_path = rdir.join("room.json");
    if !meta_path.is_file() {
        return Err(RoomError::with_code(
            format!("no Willow room at {}: missing room.json", rdir.display()),
            "room_not_found",
        ));
    }
    let raw = fs::read_to_string(&meta_path).map_err(|e| {
        RoomError::with_code(
            format!("unreadable room.json at {}: {e}", meta_path.display()),
            "invalid_room_meta",
        )
    })?;
    let meta: Value = serde_json::from_str(&raw).map_err(|e| {
        RoomError::with_code(
            format!("unreadable room.json at {}: {e}", meta_path.display()),
            "invalid_room_meta",
        )
    })?;
    let obj = meta.as_object().ok_or_else(|| {
        RoomError::with_code(
            format!(
                "invalid room.json at {}: expected JSON object",
                meta_path.display()
            ),
            "invalid_room_meta",
        )
    })?;
    let rid = obj
        .get("room_id")
        .and_then(|v| v.as_str())
        .ok_or_else(|| RoomError::with_code("room.json missing string room_id", "invalid_room_meta"))?;
    validate_room_name(rid)?;
    Ok(obj.clone())
}

fn read_room_id(rdir: &Path) -> Result<String, RoomError> {
    let meta = read_room_meta(rdir)?;
    Ok(meta["room_id"].as_str().unwrap_or_default().to_string())
}

/// Read and validate the saved `remote` config from `room.json`, if any.
pub fn read_room_remote(rdir: &Path) -> Result<Option<RemoteConfig>, RoomError> {
    let meta = read_room_meta(rdir)?;
    let Some(raw_remote) = meta.get("remote") else {
        return Ok(None);
    };
    if raw_remote.is_null() {
        return Ok(None);
    }
    let obj = raw_remote
        .as_object()
        .ok_or_else(|| RoomError::with_code("invalid 'remote' field in room.json", "invalid_remote"))?;
    let transport = obj.get("transport").and_then(|v| v.as_str()).unwrap_or("");
    let target = obj.get("target").and_then(|v| v.as_str()).unwrap_or("");
    let branch = obj.get("branch").and_then(|v| v.as_str());
    let auth_token = obj.get("auth_token").and_then(|v| v.as_str());
    validate_remote_config(transport, target, branch, auth_token).map(Some)
}

fn target_has_embedded_credentials(target: &str) -> bool {
    let Some((_, rest)) = target.split_once("://") else {
        return false;
    };
    let authority = rest.split(['/', '?', '#']).next().unwrap_or("");
    authority.contains('@')
}

/// Persist validated default `remote` configuration into `room.json`.
/// When `auth_token` is present or `target` embeds URL credentials, writes `room.json` with strict `0600` mode on Unix.
pub fn save_room_remote(
    rdir: &Path,
    transport: &str,
    target: &str,
    branch: Option<&str>,
    auth_token: Option<&str>,
) -> Result<RemoteConfig, RoomError> {
    let mut meta = read_room_meta(rdir)?;
    let cfg = validate_remote_config(transport, target, branch, auth_token)?;
    meta.insert("remote".into(), cfg.to_value());
    let mode = if cfg.auth_token.is_some() || target_has_embedded_credentials(&cfg.target) {
        Some(0o600)
    } else {
        None
    };
    atomic_write_json_mode(&rdir.join("room.json"), &Value::Object(meta), mode)?;
    Ok(cfg)
}

fn sorted_json_files(dir: &Path) -> Vec<PathBuf> {
    let Ok(rd) = fs::read_dir(dir) else {
        return Vec::new();
    };
    let mut files: Vec<PathBuf> = rd
        .flatten()
        .map(|e| e.path())
        .filter(|p| p.extension().and_then(|e| e.to_str()) == Some("json") && p.is_file())
        .collect();
    files.sort();
    files
}

/// Load and verify a Willow room from disk.
pub fn load_room(rdir: &Path) -> Result<WillowRoom, RoomError> {
    let rid = read_room_id(rdir)?;
    let mut room = WillowRoom::new(&rid)?;

    let events_dir = rdir.join("events");
    if events_dir.is_dir() {
        for file_path in sorted_json_files(&events_dir) {
            let stem = file_path
                .file_stem()
                .and_then(|s| s.to_str())
                .unwrap_or("invalid")
                .to_string();
            let raw = match fs::read_to_string(&file_path)
                .map_err(|e| e.to_string())
                .and_then(|s| serde_json::from_str::<Value>(&s).map_err(|e| e.to_string()))
            {
                Ok(v) => v,
                Err(e) => {
                    room.rejected.insert(stem, format!("invalid JSON: {e}"));
                    continue;
                }
            };
            room.ingest_raw_event(&raw, Some(&stem));
        }
    }

    let summaries_dir = rdir.join("summaries");
    if summaries_dir.is_dir() {
        for file_path in sorted_json_files(&summaries_dir) {
            let stem = file_path
                .file_stem()
                .and_then(|s| s.to_str())
                .unwrap_or("invalid")
                .to_string();
            let raw = match fs::read_to_string(&file_path)
                .map_err(|e| e.to_string())
                .and_then(|s| serde_json::from_str::<Value>(&s).map_err(|e| e.to_string()))
            {
                Ok(v) => v,
                Err(e) => {
                    room.rejected_summaries
                        .insert(stem, format!("invalid JSON: {e}"));
                    continue;
                }
            };
            room.ingest_raw_summary(&raw, Some(&stem));
        }
    }

    Ok(room)
}

/// Write an immutable verified event file if not already on disk.
pub fn persist_event(rdir: &Path, ev: &RoomEvent) -> Result<PathBuf, RoomError> {
    let target = rdir.join("events").join(format!("{}.json", ev.event_id));
    if !target.exists() {
        atomic_write_json(&target, &ev.to_value())?;
    }
    Ok(target)
}

/// Write an immutable verified summary file if not already on disk.
pub fn persist_summary(rdir: &Path, node: &SummaryNode) -> Result<PathBuf, RoomError> {
    let target = rdir
        .join("summaries")
        .join(format!("{}.json", node.summary_id));
    if !target.exists() {
        atomic_write_json(&target, &node.to_value())?;
    }
    Ok(target)
}

/// Append a new causal event to `rdir` citing all current heads.
#[allow(clippy::too_many_arguments)]
pub fn post_event(
    rdir: &Path,
    author: &str,
    text: &str,
    summary: Option<&str>,
    kind: &str,
    reply_to: Option<&str>,
    model: Option<&str>,
    hlc_ms: Option<u64>,
) -> Result<RoomEvent, RoomError> {
    let mut room = load_room(rdir)?;
    if !VALID_KINDS.contains(&kind) {
        return Err(RoomError::with_code_hint(
            format!(
                "invalid event kind {kind:?}: expected one of {:?}",
                VALID_KINDS
            ),
            "invalid_kind",
            format!("Use one of: {}.", VALID_KINDS.join(", ")),
        ));
    }
    if let Some(rt) = reply_to {
        if !room.delivered.contains_key(rt) {
            return Err(RoomError::with_code(
                format!(
                    "reply_to {rt:?} is not a delivered event in room {:?}",
                    room.room_id
                ),
                "invalid_before_u",
            ));
        }
    }

    let mut payload = Map::new();
    if SUMMARY_REQUIRED_KINDS.contains(&kind) {
        let (clean_text, clean_summary) =
            extract_summary_and_text_with_auto(text, summary, kind == "human")?;
        payload.insert("text".into(), Value::String(clean_text));
        payload.insert("summary".into(), Value::String(clean_summary));
    } else {
        payload.insert("text".into(), Value::String(text.to_string()));
        if summary.is_some() {
            let (clean_text, clean_summary) = extract_summary_and_text(text, summary)?;
            payload.insert("text".into(), Value::String(clean_text));
            payload.insert("summary".into(), Value::String(clean_summary));
        } else if let Ok((clean_text, clean_summary)) = extract_summary_and_text(text, None) {
            payload.insert("text".into(), Value::String(clean_text));
            payload.insert("summary".into(), Value::String(clean_summary));
        } else {
            let auto_sum: String = format!("Lease claim by {author}")
                .trim()
                .chars()
                .take(MAX_SUMMARY_CHARS)
                .collect();
            if !auto_sum.is_empty() {
                payload.insert("summary".into(), Value::String(auto_sum));
            }
        }
    }

    if let Some(rt) = reply_to {
        payload.insert("reply_to".into(), Value::String(rt.to_string()));
        if kind == "lease" {
            payload.insert("prompt_id".into(), Value::String(rt.to_string()));
        }
    }
    if let Some(m) = model {
        payload.insert("model".into(), Value::String(m.to_string()));
    }
    let ts = hlc_ms.unwrap_or_else(|| now_ms().max(room.max_hlc_ms() + 1));
    let ev = RoomEvent::new(
        room.room_id.clone(),
        author,
        kind,
        payload,
        room.heads(),
        ts,
    )?;
    if !room.ingest_event(ev.clone()) {
        let reason = room
            .rejected
            .get(&ev.event_id)
            .cloned()
            .unwrap_or_else(|| "event failed causal validation".to_string());
        return Err(RoomError::with_code(reason, "invalid_before_u"));
    }
    persist_event(rdir, &ev)?;
    Ok(ev)
}

/// Append an immutable summary node to `rdir`.
pub fn post_summary(
    rdir: &Path,
    author: &str,
    model_id: &str,
    summary_text: &str,
    span_hashes: &[String],
    level: u64,
    hlc_ms: Option<u64>,
) -> Result<SummaryNode, RoomError> {
    let mut room = load_room(rdir)?;
    let ts = hlc_ms.unwrap_or_else(|| now_ms().max(room.max_hlc_ms() + 1));
    let node = SummaryNode::new(
        room.room_id.clone(),
        span_hashes.to_vec(),
        level,
        model_id,
        summary_text,
        ts,
        author,
    )?;
    room.ingest_summary(node.clone());
    persist_summary(rdir, &node)?;
    Ok(node)
}

/// Counts and converged state returned by any room sync transport.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SyncResult {
    pub room_id: String,
    pub transport: String,
    pub pulled_events: usize,
    pub pushed_events: usize,
    pub pulled_summaries: usize,
    pub pushed_summaries: usize,
    pub rejected_events: usize,
    pub rejected_summaries: usize,
    pub quarantined_events: usize,
    pub digest: String,
    pub heads: Vec<String>,
}

impl SyncResult {
    pub fn to_value(&self) -> Value {
        json!({
            "room_id": self.room_id,
            "transport": self.transport,
            "pulled_events": self.pulled_events,
            "pushed_events": self.pushed_events,
            "pulled_summaries": self.pulled_summaries,
            "pushed_summaries": self.pushed_summaries,
            "rejected_events": self.rejected_events,
            "rejected_summaries": self.rejected_summaries,
            "quarantined_events": self.quarantined_events,
            "digest": self.digest,
            "heads": self.heads,
        })
    }
}

/// Bidirectional sync between two room directories with full BFT validation.
pub fn sync_dir(local_room_dir: &Path, remote_room_dir: &Path) -> Result<SyncResult, RoomError> {
    let mut local_room = load_room(local_room_dir)?;
    let rid = local_room.room_id.clone();

    fs::create_dir_all(remote_room_dir.join("events"))
        .map_err(|e| RoomError::err(format!("failed to create remote events dir: {e}")))?;
    fs::create_dir_all(remote_room_dir.join("summaries"))
        .map_err(|e| RoomError::err(format!("failed to create remote summaries dir: {e}")))?;

    let remote_meta = remote_room_dir.join("room.json");
    if remote_meta.exists() {
        let remote_rid = read_room_id(remote_room_dir)?;
        if remote_rid != rid {
            return Err(RoomError::with_code(
                format!("remote room_id {remote_rid:?} does not match local {rid:?}"),
                "room_mismatch",
            ));
        }
    } else {
        let local_meta = read_room_meta(local_room_dir)?;
        // Never leak local remote/auth_token secrets into a shared directory's room.json.
        let version = local_meta
            .get("version")
            .cloned()
            .unwrap_or_else(|| Value::Number(ROOM_VERSION.into()));
        let created_ms = local_meta
            .get("created_ms")
            .cloned()
            .unwrap_or_else(|| Value::Number(now_ms().into()));
        let public_meta = json!({
            "created_ms": created_ms,
            "room_id": rid,
            "version": version,
        });
        atomic_write_json(&remote_meta, &public_meta)?;
    }

    let before_events: BTreeSet<String> = local_room.delivered.keys().cloned().collect();
    let before_summaries: BTreeSet<String> = local_room.summaries.keys().cloned().collect();
    let before_rej_ev: BTreeSet<String> = local_room.rejected.keys().cloned().collect();
    let before_rej_sum: BTreeSet<String> = local_room.rejected_summaries.keys().cloned().collect();

    // Pull and verify remote events (hash + causal before(u)).
    let remote_events_dir = remote_room_dir.join("events");
    for file_path in sorted_json_files(&remote_events_dir) {
        let stem = file_path
            .file_stem()
            .and_then(|s| s.to_str())
            .unwrap_or("invalid")
            .to_string();
        if local_room.delivered.contains_key(&stem) {
            continue;
        }
        let raw = match fs::read_to_string(&file_path)
            .map_err(|e| e.to_string())
            .and_then(|s| serde_json::from_str::<Value>(&s).map_err(|e| e.to_string()))
        {
            Ok(v) => v,
            Err(e) => {
                local_room.rejected.insert(stem, format!("invalid JSON: {e}"));
                continue;
            }
        };
        local_room.ingest_raw_event(&raw, Some(&stem));
    }

    let mut pulled_events = 0usize;
    let new_eids: Vec<String> = local_room
        .delivered
        .keys()
        .filter(|eid| !before_events.contains(*eid))
        .cloned()
        .collect();
    for eid in new_eids {
        persist_event(local_room_dir, &local_room.delivered[&eid])?;
        pulled_events += 1;
    }

    // Pull and verify remote summaries.
    let remote_summaries_dir = remote_room_dir.join("summaries");
    for file_path in sorted_json_files(&remote_summaries_dir) {
        let stem = file_path
            .file_stem()
            .and_then(|s| s.to_str())
            .unwrap_or("invalid")
            .to_string();
        if local_room.summaries.contains_key(&stem) {
            continue;
        }
        let raw = match fs::read_to_string(&file_path)
            .map_err(|e| e.to_string())
            .and_then(|s| serde_json::from_str::<Value>(&s).map_err(|e| e.to_string()))
        {
            Ok(v) => v,
            Err(e) => {
                local_room
                    .rejected_summaries
                    .insert(stem, format!("invalid JSON: {e}"));
                continue;
            }
        };
        local_room.ingest_raw_summary(&raw, Some(&stem));
    }

    let mut pulled_summaries = 0usize;
    let new_sids: Vec<String> = local_room
        .summaries
        .keys()
        .filter(|sid| !before_summaries.contains(*sid))
        .cloned()
        .collect();
    for sid in new_sids {
        persist_summary(local_room_dir, &local_room.summaries[&sid])?;
        pulled_summaries += 1;
    }

    // Push verified local events and summaries missing on remote.
    let mut pushed_events = 0usize;
    for (eid, ev) in &local_room.delivered {
        let target = remote_events_dir.join(format!("{eid}.json"));
        if !target.exists() {
            atomic_write_json(&target, &ev.to_value())?;
            pushed_events += 1;
        }
    }

    let mut pushed_summaries = 0usize;
    for (sid, node) in &local_room.summaries {
        let target = remote_summaries_dir.join(format!("{sid}.json"));
        if !target.exists() {
            atomic_write_json(&target, &node.to_value())?;
            pushed_summaries += 1;
        }
    }

    let rejected_events = local_room
        .rejected
        .keys()
        .filter(|k| !before_rej_ev.contains(*k))
        .count();
    let rejected_summaries = local_room
        .rejected_summaries
        .keys()
        .filter(|k| !before_rej_sum.contains(*k))
        .count();

    Ok(SyncResult {
        room_id: rid,
        transport: "dir".to_string(),
        pulled_events,
        pushed_events,
        pulled_summaries,
        pushed_summaries,
        rejected_events,
        rejected_summaries,
        quarantined_events: local_room.quarantine.len(),
        digest: local_room.digest(),
        heads: local_room.heads(),
    })
}

fn clean_git_env(ceiling_dir: Option<&Path>) -> HashMap<String, String> {
    let mut env: HashMap<String, String> = std::env::vars()
        .filter(|(k, _)| !k.starts_with("GIT_"))
        .collect();
    env.insert(
        "GIT_ALLOW_PROTOCOL".to_string(),
        "https:http:ssh:git:file".to_string(),
    );
    env.insert("GIT_TERMINAL_PROMPT".to_string(), "0".to_string());
    env.insert(
        "GIT_SSH_COMMAND".to_string(),
        "ssh -o BatchMode=yes".to_string(),
    );
    if let Some(ceiling) = ceiling_dir {
        env.insert(
            "GIT_CEILING_DIRECTORIES".to_string(),
            resolve_path(ceiling).to_string_lossy().into_owned(),
        );
    }
    env
}

struct CmdOut {
    code: i32,
    stdout: String,
    stderr: String,
}

const GIT_LOGIN_HELPER: &str = concat!(
    r#"!f() { test "$1" = get || return 0; "#,
    r#"printf "username=%s\npassword=%s\n" "$WILLOW_GIT_USER" "$WILLOW_GIT_PASSWORD"; }; f"#
);

/// Take the login out of a git address: the clean address, and what to add to
/// git's environment.
///
/// Git repeats its remote's address on the command line of the programs it starts,
/// and any user of the machine can read a command line. The login goes through the
/// environment, and only to the host that the address names.
fn split_git_login(remote: &str) -> Result<(String, Vec<(String, String)>), RoomError> {
    let same = || Ok((remote.to_string(), Vec::new()));
    let Some((scheme, rest)) = remote.split_once("://") else {
        return same();
    };
    let (authority, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
    let Some((login, host)) = authority.rsplit_once('@') else {
        return same();
    };
    let (user, password) = match login.split_once(':') {
        Some((u, p)) => (u, Some(p)),
        None => (login, None),
    };
    if !scheme.eq_ignore_ascii_case("http") && !scheme.eq_ignore_ascii_case("https") {
        // ssh takes no password from an address.
        return Ok((format!("{scheme}://{user}@{host}{path}"), Vec::new()));
    }
    let decode = |s: &str| percent_decode_query(&s.replace('+', "%2B"));
    let (user, password) = (decode(user), password.map(decode));
    if user
        .chars()
        .chain(password.iter().flat_map(|p| p.chars()))
        .any(|c| c.is_ascii_control())
    {
        return Err(RoomError::with_code(BAD_ADDRESS, "invalid_remote"));
    }
    let base = format!("{scheme}://{host}");
    let env = match password {
        None => vec![
            ("GIT_CONFIG_COUNT".to_string(), "1".to_string()),
            (
                "GIT_CONFIG_KEY_0".to_string(),
                format!("credential.{base}.username"),
            ),
            ("GIT_CONFIG_VALUE_0".to_string(), user),
        ],
        Some(password) => vec![
            ("GIT_CONFIG_COUNT".to_string(), "2".to_string()),
            // An empty helper drops the ones from the person's own git settings.
            (
                "GIT_CONFIG_KEY_0".to_string(),
                format!("credential.{base}.helper"),
            ),
            ("GIT_CONFIG_VALUE_0".to_string(), String::new()),
            (
                "GIT_CONFIG_KEY_1".to_string(),
                format!("credential.{base}.helper"),
            ),
            (
                "GIT_CONFIG_VALUE_1".to_string(),
                GIT_LOGIN_HELPER.to_string(),
            ),
            ("WILLOW_GIT_USER".to_string(), user),
            ("WILLOW_GIT_PASSWORD".to_string(), password),
        ],
    };
    Ok((format!("{base}{path}"), env))
}

fn run_git(
    cwd: Option<&Path>,
    args: &[&str],
    ceiling_dir: Option<&Path>,
) -> Result<CmdOut, RoomError> {
    run_git_as(cwd, args, ceiling_dir, &[])
}

fn run_git_as(
    cwd: Option<&Path>,
    args: &[&str],
    ceiling_dir: Option<&Path>,
    login: &[(String, String)],
) -> Result<CmdOut, RoomError> {
    let mut cmd = Command::new("git");
    if let Some(dir) = cwd {
        cmd.arg("-C").arg(dir);
    }
    cmd.args(args);
    cmd.env_clear()
        .envs(clean_git_env(ceiling_dir))
        .envs(login.iter().map(|(k, v)| (k, v)));
    let out = cmd
        .output()
        .map_err(|e| RoomError::err(format!("failed to execute git: {e}")))?;
    Ok(CmdOut {
        code: out.status.code().unwrap_or(-1),
        stdout: String::from_utf8_lossy(&out.stdout).into_owned(),
        stderr: String::from_utf8_lossy(&out.stderr).into_owned(),
    })
}

fn git_identity_args(cache_dir: &Path, ceiling: &Path) -> Result<Vec<String>, RoomError> {
    let name = run_git(Some(cache_dir), &["config", "user.name"], Some(ceiling))?;
    let email = run_git(Some(cache_dir), &["config", "user.email"], Some(ceiling))?;
    let mut args = Vec::new();
    if name.code != 0 || name.stdout.trim().is_empty() {
        args.push("-c".to_string());
        args.push("user.name=openDaisugi Room".to_string());
    }
    if email.code != 0 || email.stdout.trim().is_empty() {
        args.push("-c".to_string());
        args.push("user.email=room@opendaisugi.local".to_string());
    }
    Ok(args)
}

/// Sync a Willow room over any Git remote (GitHub, GitLab, or bare repo).
pub fn sync_git(
    local_room_dir: &Path,
    repo_url_or_path: &str,
    branch: &str,
    max_push_retries: usize,
) -> Result<SyncResult, RoomError> {
    let local_path = resolve_path(local_room_dir);
    let rid = read_room_id(&local_path)?;
    let (remote, login) = split_git_login(&validate_git_url(repo_url_or_path)?)?;
    let br = validate_branch(branch)?;
    let retries = max_push_retries.max(1);

    let cache_dir = local_path.join(".sync-git");
    let ceiling = local_path.as_path();

    if !cache_dir.join(".git").exists() {
        fs::create_dir_all(&cache_dir)
            .map_err(|e| RoomError::err(format!("failed to create .sync-git dir: {e}")))?;
        let cache_str = cache_dir.to_string_lossy().into_owned();
        let clone = run_git_as(
            None,
            &["clone", "--origin", "origin", "--", &remote, &cache_str],
            None,
            &login,
        )?;
        if clone.code != 0 {
            let msg = if !clone.stderr.trim().is_empty() {
                clone.stderr.trim()
            } else {
                clone.stdout.trim()
            };
            return Err(RoomError::err(format!("git clone failed: {msg}")));
        }
    } else {
        let set_url = run_git(
            Some(&cache_dir),
            &["remote", "set-url", "origin", "--", &remote],
            Some(ceiling),
        )?;
        if set_url.code != 0 {
            return Err(RoomError::err(format!(
                "git remote set-url failed: {}",
                set_url.stderr.trim()
            )));
        }
    }

    let clean_worktree_except_git = || -> Result<(), RoomError> {
        let rd = fs::read_dir(&cache_dir)
            .map_err(|e| RoomError::err(format!("read git cache dir: {e}")))?;
        for entry in rd {
            let entry =
                entry.map_err(|e| RoomError::err(format!("read git cache entry: {e}")))?;
            if entry.file_name() == ".git" {
                continue;
            }
            let p = entry.path();
            let ft = entry
                .file_type()
                .map_err(|e| RoomError::err(format!("stat git cache entry: {e}")))?;
            if ft.is_dir() && !ft.is_symlink() {
                fs::remove_dir_all(&p)
                    .map_err(|e| RoomError::err(format!("remove git cache dir: {e}")))?;
            } else {
                fs::remove_file(&p)
                    .map_err(|e| RoomError::err(format!("remove git cache file: {e}")))?;
            }
        }
        Ok(())
    };

    let checkout_remote_or_orphan = || -> Result<bool, RoomError> {
        let fetch = run_git_as(
            Some(&cache_dir),
            &["fetch", "origin", "--", br],
            Some(ceiling),
            &login,
        )?;
        let mut remote_branch_exists = fetch.code == 0;
        if !remote_branch_exists {
            let head_spec = format!("refs/heads/{br}");
            let ls_remote = run_git_as(
                Some(&cache_dir),
                &["ls-remote", "--heads", "origin", &head_spec],
                Some(ceiling),
                &login,
            )?;
            if ls_remote.code != 0 {
                let msg = if !fetch.stderr.trim().is_empty() {
                    fetch.stderr.trim().to_string()
                } else if !fetch.stdout.trim().is_empty() {
                    fetch.stdout.trim().to_string()
                } else if !ls_remote.stderr.trim().is_empty() {
                    ls_remote.stderr.trim().to_string()
                } else {
                    format!("exit status {}", fetch.code)
                };
                return Err(RoomError::err(format!("git fetch failed: {msg}")));
            }
            if !ls_remote.stdout.trim().is_empty() {
                if fetch
                    .stderr
                    .to_ascii_lowercase()
                    .contains("couldn't find remote ref")
                {
                    let retry_fetch = run_git_as(
                        Some(&cache_dir),
                        &["fetch", "origin", "--", br],
                        Some(ceiling),
                        &login,
                    )?;
                    if retry_fetch.code == 0 {
                        remote_branch_exists = true;
                    } else {
                        let msg = if !retry_fetch.stderr.trim().is_empty() {
                            retry_fetch.stderr.trim().to_string()
                        } else if !retry_fetch.stdout.trim().is_empty() {
                            retry_fetch.stdout.trim().to_string()
                        } else {
                            format!("exit status {}", retry_fetch.code)
                        };
                        return Err(RoomError::err(format!("git fetch failed: {msg}")));
                    }
                } else {
                    let msg = if !fetch.stderr.trim().is_empty() {
                        fetch.stderr.trim().to_string()
                    } else if !fetch.stdout.trim().is_empty() {
                        fetch.stdout.trim().to_string()
                    } else {
                        format!("exit status {}", fetch.code)
                    };
                    return Err(RoomError::err(format!("git fetch failed: {msg}")));
                }
            }
        }

        if remote_branch_exists {
            let mut remote_ref = format!("refs/remotes/origin/{br}");
            let has_ref = run_git(
                Some(&cache_dir),
                &["rev-parse", "--verify", &remote_ref],
                Some(ceiling),
            )?;
            if has_ref.code != 0 {
                let has_fh = run_git(
                    Some(&cache_dir),
                    &["rev-parse", "--verify", "FETCH_HEAD"],
                    Some(ceiling),
                )?;
                if has_fh.code != 0 {
                    return Err(RoomError::err(format!(
                        "git fetch succeeded but ref {remote_ref} is missing"
                    )));
                }
                remote_ref = "FETCH_HEAD".to_string();
            }
            let co = run_git(
                Some(&cache_dir),
                &["checkout", "-f", "-B", br, &remote_ref],
                Some(ceiling),
            )?;
            if co.code != 0 {
                let msg = if !co.stderr.trim().is_empty() {
                    co.stderr.trim()
                } else {
                    co.stdout.trim()
                };
                return Err(RoomError::err(format!("git checkout failed: {msg}")));
            }
            return Ok(true);
        }

        let stale_remote_ref = format!("refs/remotes/origin/{br}");
        let stale_head_ref = format!("refs/heads/{br}");
        let _ = run_git(
            Some(&cache_dir),
            &["update-ref", "-d", &stale_remote_ref],
            Some(ceiling),
        )?;
        let _ = run_git(
            Some(&cache_dir),
            &["update-ref", "-d", &stale_head_ref],
            Some(ceiling),
        )?;
        let orphan = run_git(
            Some(&cache_dir),
            &["checkout", "--orphan", br],
            Some(ceiling),
        )?;
        if orphan.code != 0 {
            let msg = if !orphan.stderr.trim().is_empty() {
                orphan.stderr.trim()
            } else {
                orphan.stdout.trim()
            };
            return Err(RoomError::err(format!(
                "git checkout --orphan failed: {msg}"
            )));
        }
        let rm_cached = run_git(
            Some(&cache_dir),
            &["rm", "-rf", "--cached", "--ignore-unmatch", "."],
            Some(ceiling),
        )?;
        if rm_cached.code != 0 {
            let msg = if !rm_cached.stderr.trim().is_empty() {
                rm_cached.stderr.trim()
            } else {
                rm_cached.stdout.trim()
            };
            return Err(RoomError::err(format!("git rm --cached failed: {msg}")));
        }
        clean_worktree_except_git()?;
        Ok(false)
    };

    checkout_remote_or_orphan()?;

    let mut total_pulled_ev = 0usize;
    let mut total_pushed_ev = 0usize;
    let mut total_pulled_sum = 0usize;
    let mut total_pushed_sum = 0usize;
    let mut total_rej_ev = 0usize;
    let mut total_rej_sum = 0usize;
    let mut last_quarantined = 0usize;

    for attempt in 0..retries {
        let git_room_path = cache_dir.join("rooms").join(&rid);
        let res = sync_dir(&local_path, &git_room_path)?;
        total_pulled_ev += res.pulled_events;
        total_pulled_sum += res.pulled_summaries;
        total_rej_ev += res.rejected_events;
        total_rej_sum += res.rejected_summaries;
        last_quarantined = res.quarantined_events;

        let rel_room = format!("rooms/{rid}");
        let add = run_git(Some(&cache_dir), &["add", "--", &rel_room], Some(ceiling))?;
        if add.code != 0 {
            return Err(RoomError::err(format!(
                "git add failed: {}",
                add.stderr.trim()
            )));
        }
        let status = run_git(
            Some(&cache_dir),
            &["status", "--porcelain", "--", &rel_room],
            Some(ceiling),
        )?;
        if status.code != 0 {
            return Err(RoomError::err(format!(
                "git status failed: {}",
                status.stderr.trim()
            )));
        }
        if status.stdout.trim().is_empty() {
            total_pushed_ev = 0;
            total_pushed_sum = 0;
            break;
        }

        let id_args = git_identity_args(&cache_dir, ceiling)?;
        let msg = format!(
            "willow({rid}): sync {} event(s), {} summary(s)",
            res.pushed_events, res.pushed_summaries
        );
        let mut commit_args: Vec<&str> = id_args.iter().map(|s| s.as_str()).collect();
        commit_args.extend(["commit", "-m", &msg]);
        let commit = run_git(Some(&cache_dir), &commit_args, Some(ceiling))?;
        if commit.code != 0 {
            let err_text = if !commit.stderr.trim().is_empty() {
                commit.stderr.trim()
            } else {
                commit.stdout.trim()
            };
            return Err(RoomError::err(format!("git commit failed: {err_text}")));
        }

        let refspec = format!("HEAD:refs/heads/{br}");
        let push = run_git_as(
            Some(&cache_dir),
            &["push", "origin", &refspec],
            Some(ceiling),
            &login,
        )?;
        if push.code == 0 {
            total_pushed_ev = res.pushed_events;
            total_pushed_sum = res.pushed_summaries;
            break;
        }
        if attempt + 1 >= retries {
            let err_text = if !push.stderr.trim().is_empty() {
                push.stderr.trim()
            } else {
                push.stdout.trim()
            };
            return Err(RoomError::err(format!(
                "git push failed after {retries} attempts: {err_text}"
            )));
        }
        checkout_remote_or_orphan()?;
    }

    let final_room = load_room(&local_path)?;
    Ok(SyncResult {
        room_id: rid,
        transport: "git".to_string(),
        pulled_events: total_pulled_ev,
        pushed_events: total_pushed_ev,
        pulled_summaries: total_pulled_sum,
        pushed_summaries: total_pushed_sum,
        rejected_events: total_rej_ev,
        rejected_summaries: total_rej_sum,
        quarantined_events: last_quarantined,
        digest: final_room.digest(),
        heads: final_room.heads(),
    })
}

fn valid_ssh_host(host: &str) -> bool {
    let b = host.as_bytes();
    if b.is_empty() || b.len() > 255 || !b[0].is_ascii_alphanumeric() {
        return false;
    }
    b[1..].iter().all(|&c| {
        c.is_ascii_alphanumeric() || matches!(c, b'.' | b'_' | b'@' | b'+' | b'-')
    })
}

/// Parse and strictly validate an `[user@]host:/remote/path` SSH target.
pub fn parse_ssh_target(ssh_target: &str) -> Result<(String, String), RoomError> {
    if !ssh_target.contains(':') {
        return Err(RoomError::err(
            "invalid SSH target: expected [user@]host:/path",
        ));
    }
    if ssh_target.contains('\n') || ssh_target.contains('\r') || ssh_target.contains('\0') {
        return Err(RoomError::err(
            "invalid SSH target: control characters are not allowed",
        ));
    }
    check_remote_address(ssh_target)?;
    let (host_spec, remote_path) = ssh_target
        .split_once(':')
        .ok_or_else(|| RoomError::err("invalid SSH target"))?;
    if !valid_ssh_host(host_spec) {
        return Err(RoomError::err("invalid SSH host"));
    }
    if remote_path.is_empty() || remote_path.starts_with('-') {
        return Err(RoomError::err("invalid SSH remote path"));
    }
    if remote_path.split('/').any(|part| part == "..") {
        return Err(RoomError::err(
            "invalid SSH remote path: '..' is not allowed",
        ));
    }
    Ok((host_spec.to_string(), remote_path.to_string()))
}

fn shlex_quote(s: &str) -> String {
    if !s.is_empty()
        && s.bytes().all(|b| {
            b.is_ascii_alphanumeric()
                || matches!(b, b'_' | b'@' | b'%' | b'+' | b'=' | b':' | b',' | b'.' | b'/' | b'-')
        })
    {
        return s.to_string();
    }
    format!("'{}'", s.replace('\'', "'\"'\"'"))
}

/// Build safe argv for creating remote room directories over SSH.
pub fn build_ssh_mkdir_cmd(ssh_target: &str, room_id: &str) -> Result<Vec<String>, RoomError> {
    let (host_spec, remote_path) = parse_ssh_target(ssh_target)?;
    let rid = validate_room_name(room_id)?;
    let base = format!("{}/rooms/{rid}", remote_path.trim_end_matches('/'));
    let remote_cmd = format!(
        "mkdir -p -- {} {}",
        shlex_quote(&format!("{base}/events")),
        shlex_quote(&format!("{base}/summaries"))
    );
    Ok(vec![
        "ssh".to_string(),
        "-o".to_string(),
        "BatchMode=yes".to_string(),
        "--".to_string(),
        host_spec,
        remote_cmd,
    ])
}

/// Build safe argv for pulling remote room files into a staging directory.
pub fn build_rsync_pull_cmd(
    ssh_target: &str,
    room_id: &str,
    staging_dir: &Path,
) -> Result<Vec<String>, RoomError> {
    let (host_spec, remote_path) = parse_ssh_target(ssh_target)?;
    let rid = validate_room_name(room_id)?;
    let base = format!("{}/rooms/{rid}", remote_path.trim_end_matches('/'));
    Ok(vec![
        "rsync".to_string(),
        "-az".to_string(),
        "-e".to_string(),
        "ssh -o BatchMode=yes".to_string(),
        "--".to_string(),
        format!("{host_spec}:{base}/"),
        format!("{}/", staging_dir.display()),
    ])
}

/// Build safe argv for pushing verified room files to an SSH remote.
pub fn build_rsync_push_cmd(
    local_room_dir: &Path,
    ssh_target: &str,
    room_id: &str,
) -> Result<Vec<String>, RoomError> {
    let (host_spec, remote_path) = parse_ssh_target(ssh_target)?;
    let rid = validate_room_name(room_id)?;
    let base = format!("{}/rooms/{rid}", remote_path.trim_end_matches('/'));
    Ok(vec![
        "rsync".to_string(),
        "-az".to_string(),
        "-e".to_string(),
        "ssh -o BatchMode=yes".to_string(),
        "--include=room.json".to_string(),
        "--include=events/".to_string(),
        "--include=events/*.json".to_string(),
        "--include=summaries/".to_string(),
        "--include=summaries/*.json".to_string(),
        "--exclude=*".to_string(),
        "--".to_string(),
        format!("{}/", local_room_dir.display()),
        format!("{host_spec}:{base}/"),
    ])
}

struct TempDirGuard(PathBuf);

impl TempDirGuard {
    fn create(prefix: &str) -> Result<Self, RoomError> {
        let seq = TMP_COUNTER.fetch_add(1, Ordering::Relaxed);
        let dir = std::env::temp_dir().join(format!("{prefix}{}-{seq}", std::process::id()));
        fs::create_dir_all(&dir)
            .map_err(|e| RoomError::err(format!("failed to create temp dir: {e}")))?;
        Ok(Self(dir))
    }

    fn path(&self) -> &Path {
        &self.0
    }
}

impl Drop for TempDirGuard {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn run_argv(argv: &[String], label: &str) -> Result<(), RoomError> {
    let out = Command::new(&argv[0])
        .args(&argv[1..])
        .output()
        .map_err(|e| RoomError::err(format!("{label} failed to launch {}: {e}", argv[0])))?;
    if !out.status.success() {
        let stderr = String::from_utf8_lossy(&out.stderr);
        let stdout = String::from_utf8_lossy(&out.stdout);
        let msg = if !stderr.trim().is_empty() {
            stderr.trim()
        } else {
            stdout.trim()
        };
        return Err(RoomError::err(format!("{label} failed: {msg}")));
    }
    Ok(())
}

/// Sync a Willow room over SSH + rsync with full BFT validation on ingest.
pub fn sync_ssh(local_room_dir: &Path, ssh_target: &str) -> Result<SyncResult, RoomError> {
    let local_path = resolve_path(local_room_dir);
    let rid = read_room_id(&local_path)?;
    parse_ssh_target(ssh_target)?;

    let mkdir_cmd = build_ssh_mkdir_cmd(ssh_target, &rid)?;
    run_argv(&mkdir_cmd, "ssh mkdir")?;

    let staging = TempDirGuard::create("daisugi-room-ssh-")?;
    let pull_cmd = build_rsync_pull_cmd(ssh_target, &rid, staging.path())?;
    run_argv(&pull_cmd, "rsync pull")?;

    let res = sync_dir(&local_path, staging.path())?;

    let push_cmd = build_rsync_push_cmd(&local_path, ssh_target, &rid)?;
    run_argv(&push_cmd, "rsync push")?;

    Ok(SyncResult {
        room_id: res.room_id,
        transport: "ssh".to_string(),
        pulled_events: res.pulled_events,
        pushed_events: res.pushed_events,
        pulled_summaries: res.pulled_summaries,
        pushed_summaries: res.pushed_summaries,
        rejected_events: res.rejected_events,
        rejected_summaries: res.rejected_summaries,
        quarantined_events: res.quarantined_events,
        digest: res.digest,
        heads: res.heads,
    })
}

/// Parse `host:port` or `[ipv6]:port` into `(host, port)`.
pub fn parse_bind_address(bind: &str) -> Result<(String, u16), RoomError> {
    let raw = bind.trim();
    if !raw.contains(':') {
        return Err(RoomError::err(format!(
            "invalid bind address {bind:?}: expected host:port"
        )));
    }
    let (host, port_str) = if let Some(rest) = raw.strip_prefix('[') {
        let Some((h, tail)) = rest.split_once("]:") else {
            return Err(RoomError::err(format!(
                "invalid IPv6 bind address {bind:?}"
            )));
        };
        (h, tail)
    } else {
        raw.rsplit_once(':')
            .ok_or_else(|| RoomError::err(format!("invalid bind address {bind:?}")))?
    };
    if host.is_empty() {
        return Err(RoomError::err(format!("invalid bind host in {bind:?}")));
    }
    let port: u16 = port_str
        .parse()
        .map_err(|_| RoomError::err(format!("invalid bind port in {bind:?}")))?;
    Ok((host.to_string(), port))
}

#[derive(Debug, Clone)]
struct ParsedHttpUrl {
    scheme: String,
    host: String,
    port: u16,
    base_path: String,
}

fn parse_http_url(base_url: &str) -> Result<ParsedHttpUrl, RoomError> {
    let trimmed = base_url.trim();
    if trimmed.is_empty() {
        return Err(RoomError::err("HTTP URL must be non-empty"));
    }
    let (scheme, rest) = if let Some(r) = trimmed.strip_prefix("http://") {
        ("http", r)
    } else if let Some(r) = trimmed.strip_prefix("https://") {
        ("https", r)
    } else {
        return Err(RoomError::err(
            "invalid HTTP URL: expected http:// or https:// host:port",
        ));
    };
    let (authority, path_part) = match rest.find('/') {
        Some(idx) => (&rest[..idx], &rest[idx..]),
        None => (rest, ""),
    };
    if authority.is_empty() {
        return Err(RoomError::err(
            "invalid HTTP URL: expected http:// or https:// host:port",
        ));
    }
    let default_port = if scheme == "https" { 443 } else { 80 };
    let (host, port) = if let Some(after_open) = authority.strip_prefix('[') {
        let Some(end) = after_open.find(']') else {
            return Err(RoomError::err("invalid IPv6 URL"));
        };
        let h = &after_open[..end];
        let rem = &after_open[end + 1..];
        let p = if rem.is_empty() {
            default_port
        } else if let Some(pstr) = rem.strip_prefix(':') {
            pstr.parse::<u16>()
                .map_err(|_| RoomError::err("invalid port in URL"))?
        } else {
            return Err(RoomError::err("invalid authority in URL"));
        };
        (h.to_string(), p)
    } else if let Some((h, pstr)) = authority.rsplit_once(':') {
        let p = pstr
            .parse::<u16>()
            .map_err(|_| RoomError::err("invalid port in URL"))?;
        (h.to_string(), p)
    } else {
        (authority.to_string(), default_port)
    };
    if host.is_empty() {
        return Err(RoomError::err("invalid host in URL"));
    }
    let base_path = path_part.trim_end_matches('/').to_string();
    Ok(ParsedHttpUrl {
        scheme: scheme.to_string(),
        host,
        port,
        base_path,
    })
}

/// Raw HTTP response returned by `http_request_raw`.
#[derive(Debug, Clone)]
pub struct HttpResponse {
    pub status: u16,
    pub headers: HashMap<String, String>,
    pub body: Vec<u8>,
}

fn read_chunked_body<R: BufRead>(reader: &mut R, limit: usize) -> Result<Vec<u8>, RoomError> {
    let mut out = Vec::new();
    loop {
        let mut size_line = String::new();
        let n = reader
            .read_line(&mut size_line)
            .map_err(|e| RoomError::err(format!("HTTP chunk read error: {e}")))?;
        if n == 0 {
            return Err(RoomError::err("unexpected EOF in chunked HTTP body"));
        }
        let hex_part = size_line
            .trim()
            .split(';')
            .next()
            .unwrap_or("")
            .trim();
        let chunk_len = usize::from_str_radix(hex_part, 16)
            .map_err(|_| RoomError::err(format!("invalid HTTP chunk size {hex_part:?}")))?;
        if chunk_len == 0 {
            // Drain trailing headers until empty line.
            loop {
                let mut trailer = String::new();
                let tn = reader
                    .read_line(&mut trailer)
                    .map_err(|e| RoomError::err(format!("HTTP trailer read error: {e}")))?;
                if tn == 0 || trailer == "\r\n" || trailer == "\n" {
                    break;
                }
            }
            break;
        }
        if out.len().saturating_add(chunk_len) > limit {
            return Err(RoomError::with_code(
                format!("payload exceeds {limit} byte limit"),
                "payload_too_large",
            ));
        }
        let start = out.len();
        out.resize(start + chunk_len, 0);
        reader
            .read_exact(&mut out[start..])
            .map_err(|e| RoomError::err(format!("HTTP chunk payload error: {e}")))?;
        let mut crlf = [0u8; 2];
        reader
            .read_exact(&mut crlf)
            .map_err(|e| RoomError::err(format!("HTTP chunk terminator error: {e}")))?;
    }
    Ok(out)
}

fn read_http_response_from_reader<R: BufRead>(
    reader: &mut R,
    limit: usize,
) -> Result<HttpResponse, RoomError> {
    let mut status_line = String::new();
    let n = reader
        .read_line(&mut status_line)
        .map_err(|e| RoomError::err(format!("HTTP read status error: {e}")))?;
    if n == 0 {
        return Err(RoomError::err("empty HTTP response"));
    }
    let mut parts = status_line.split_whitespace();
    let _proto = parts
        .next()
        .ok_or_else(|| RoomError::err("malformed HTTP status line"))?;
    let status: u16 = parts
        .next()
        .ok_or_else(|| RoomError::err("missing HTTP status code"))?
        .parse()
        .map_err(|_| RoomError::err("invalid HTTP status code"))?;

    let mut headers = HashMap::new();
    let mut header_bytes = status_line.len();
    loop {
        let mut line = String::new();
        let ln = reader
            .read_line(&mut line)
            .map_err(|e| RoomError::err(format!("HTTP header read error: {e}")))?;
        if ln == 0 || line == "\r\n" || line == "\n" {
            break;
        }
        header_bytes += ln;
        if header_bytes > MAX_HTTP_HEADER_BYTES {
            return Err(RoomError::err("HTTP response headers too large"));
        }
        if let Some((k, v)) = line.split_once(':') {
            headers.insert(k.trim().to_ascii_lowercase(), v.trim().to_string());
        }
    }

    let is_chunked = headers
        .get("transfer-encoding")
        .map(|v| v.to_ascii_lowercase().contains("chunked"))
        .unwrap_or(false);
    let body = if is_chunked {
        read_chunked_body(reader, limit)?
    } else if let Some(cl_str) = headers.get("content-length") {
        let cl: usize = cl_str
            .parse()
            .map_err(|_| RoomError::err(format!("invalid Content-Length {cl_str:?}")))?;
        if cl > limit {
            return Err(RoomError::with_code(
                "HTTP response exceeded 16 MiB size cap",
                "payload_too_large",
            ));
        }
        let mut buf = vec![0u8; cl];
        reader
            .read_exact(&mut buf)
            .map_err(|e| RoomError::err(format!("HTTP body read error: {e}")))?;
        buf
    } else {
        let mut buf = Vec::new();
        let mut limited = reader.take((limit + 1) as u64);
        limited
            .read_to_end(&mut buf)
            .map_err(|e| RoomError::err(format!("HTTP body read error: {e}")))?;
        if buf.len() > limit {
            return Err(RoomError::with_code(
                "HTTP response exceeded 16 MiB size cap",
                "payload_too_large",
            ));
        }
        buf
    };

    Ok(HttpResponse {
        status,
        headers,
        body,
    })
}

fn read_http_response<S: Read>(stream: S, limit: usize) -> Result<HttpResponse, RoomError> {
    let mut reader = BufReader::new(stream);
    read_http_response_from_reader(&mut reader, limit)
}

/// Perform a single HTTP/1.1 request to `base_url` + `path_and_query`.
pub fn http_request_raw(
    base_url: &str,
    path_and_query: &str,
    method: &str,
    body_bytes: Option<&[u8]>,
    token: Option<&str>,
    timeout_secs: u64,
) -> Result<HttpResponse, RoomError> {
    let parsed = parse_http_url(base_url)?;
    let full_path = if path_and_query.starts_with('/') {
        format!("{}{}", parsed.base_path, path_and_query)
    } else {
        format!("{}/{}", parsed.base_path, path_and_query)
    };
    let host_header = if parsed.host.contains(':') {
        format!("[{}]:{}", parsed.host, parsed.port)
    } else if (parsed.scheme == "http" && parsed.port == 80)
        || (parsed.scheme == "https" && parsed.port == 443)
    {
        parsed.host.clone()
    } else {
        format!("{}:{}", parsed.host, parsed.port)
    };

    let mut req = format!(
        "{method} {full_path} HTTP/1.1\r\nHost: {host_header}\r\nAccept: application/json\r\nConnection: close\r\n"
    );
    if let Some(tok) = token {
        if !tok.is_empty() {
            req.push_str(&format!("Authorization: Bearer {tok}\r\n"));
        }
    }
    if let Some(data) = body_bytes {
        req.push_str("Content-Type: application/json; charset=utf-8\r\n");
        req.push_str(&format!("Content-Length: {}\r\n", data.len()));
    }
    req.push_str("\r\n");

    let timeout = Duration::from_secs(timeout_secs.max(1));
    let connect_host = if parsed.host.contains(':') {
        format!("[{}]:{}", parsed.host, parsed.port)
    } else {
        format!("{}:{}", parsed.host, parsed.port)
    };
    let addr = connect_host
        .to_socket_addrs()
        .map_err(|e| RoomError::err(format!("HTTP address resolution failed for {base_url}: {e}")))?
        .next()
        .ok_or_else(|| RoomError::err(format!("no socket addresses for {base_url}")))?;

    let mut tcp = TcpStream::connect_timeout(&addr, timeout)
        .map_err(|e| RoomError::err(format!("HTTP connection error for {base_url}: {e}")))?;
    let _ = tcp.set_nodelay(true);
    let _ = tcp.set_read_timeout(Some(timeout));
    let _ = tcp.set_write_timeout(Some(timeout));

    if parsed.scheme == "https" {
        let cfg = crate::netproxy::tls_config(None)
            .map_err(|e| RoomError::err(format!("TLS config error: {e}")))?;
        let server_name = rustls::pki_types::ServerName::try_from(parsed.host.clone())
            .map_err(|e| RoomError::err(format!("invalid TLS server name: {e}")))?;
        let conn = rustls::ClientConnection::new(cfg, server_name)
            .map_err(|e| RoomError::err(format!("TLS handshake init error: {e}")))?;
        let mut tls = rustls::StreamOwned::new(conn, tcp);
        tls.write_all(req.as_bytes())
            .map_err(|e| RoomError::err(format!("HTTPS write error: {e}")))?;
        if let Some(data) = body_bytes {
            tls.write_all(data)
                .map_err(|e| RoomError::err(format!("HTTPS body write error: {e}")))?;
        }
        tls.flush()
            .map_err(|e| RoomError::err(format!("HTTPS flush error: {e}")))?;
        read_http_response(tls, MAX_HTTP_BODY_BYTES)
    } else {
        tcp.write_all(req.as_bytes())
            .map_err(|e| RoomError::err(format!("HTTP write error: {e}")))?;
        if let Some(data) = body_bytes {
            tcp.write_all(data)
                .map_err(|e| RoomError::err(format!("HTTP body write error: {e}")))?;
        }
        tcp.flush()
            .map_err(|e| RoomError::err(format!("HTTP flush error: {e}")))?;
        read_http_response(tcp, MAX_HTTP_BODY_BYTES)
    }
}

enum PersistentConn {
    Plain(BufReader<TcpStream>),
    Tls(BufReader<rustls::StreamOwned<rustls::ClientConnection, TcpStream>>),
}

struct PersistentJsonClient {
    base_url: String,
    parsed: ParsedHttpUrl,
    host_header: String,
    addr: SocketAddr,
    token: Option<String>,
    timeout: Duration,
    conn: Option<PersistentConn>,
}

impl PersistentJsonClient {
    fn new(base_url: &str, token: Option<&str>, timeout_secs: u64) -> Result<Self, RoomError> {
        let clean_base = validate_http_url(base_url)?;
        let parsed = parse_http_url(&clean_base)?;
        let host_header = if parsed.host.contains(':') {
            format!("[{}]:{}", parsed.host, parsed.port)
        } else if (parsed.scheme == "http" && parsed.port == 80)
            || (parsed.scheme == "https" && parsed.port == 443)
        {
            parsed.host.clone()
        } else {
            format!("{}:{}", parsed.host, parsed.port)
        };
        let connect_host = if parsed.host.contains(':') {
            format!("[{}]:{}", parsed.host, parsed.port)
        } else {
            format!("{}:{}", parsed.host, parsed.port)
        };
        let addr = connect_host
            .to_socket_addrs()
            .map_err(|e| {
                RoomError::err(format!("HTTP address resolution failed for {clean_base}: {e}"))
            })?
            .next()
            .ok_or_else(|| RoomError::err(format!("no socket addresses for {clean_base}")))?;
        Ok(Self {
            base_url: clean_base,
            parsed,
            host_header,
            addr,
            token: token.filter(|t| !t.is_empty()).map(str::to_string),
            timeout: Duration::from_secs(timeout_secs.max(1)),
            conn: None,
        })
    }

    fn connect(&mut self) -> Result<&mut PersistentConn, RoomError> {
        if self.conn.is_none() {
            let tcp = TcpStream::connect_timeout(&self.addr, self.timeout).map_err(|e| {
                RoomError::err(format!("HTTP connection error for {}: {e}", self.base_url))
            })?;
            let _ = tcp.set_nodelay(true);
            let _ = tcp.set_read_timeout(Some(self.timeout));
            let _ = tcp.set_write_timeout(Some(self.timeout));
            if self.parsed.scheme == "https" {
                let cfg = crate::netproxy::tls_config(None)
                    .map_err(|e| RoomError::err(format!("TLS config error: {e}")))?;
                let server_name = rustls::pki_types::ServerName::try_from(self.parsed.host.clone())
                    .map_err(|e| RoomError::err(format!("invalid TLS server name: {e}")))?;
                let c = rustls::ClientConnection::new(cfg, server_name)
                    .map_err(|e| RoomError::err(format!("TLS handshake init error: {e}")))?;
                let tls = rustls::StreamOwned::new(c, tcp);
                self.conn = Some(PersistentConn::Tls(BufReader::new(tls)));
            } else {
                self.conn = Some(PersistentConn::Plain(BufReader::new(tcp)));
            }
        }
        Ok(self.conn.as_mut().expect("connection initialized"))
    }

    fn request_json(
        &mut self,
        path: &str,
        method: &str,
        payload: Option<&Value>,
    ) -> Result<(u16, Value), RoomError> {
        let full_path = if path.starts_with('/') {
            format!("{}{}", self.parsed.base_path, path)
        } else {
            format!("{}/{}", self.parsed.base_path, path)
        };
        let encoded = payload.map(|p| canonical_json(p).into_bytes());
        let mut req = format!(
            "{method} {full_path} HTTP/1.1\r\nHost: {}\r\nAccept: application/json\r\nConnection: keep-alive\r\n",
            self.host_header
        );
        if let Some(ref tok) = self.token {
            req.push_str(&format!("Authorization: Bearer {tok}\r\n"));
        }
        if let Some(ref data) = encoded {
            req.push_str("Content-Type: application/json; charset=utf-8\r\n");
            req.push_str(&format!("Content-Length: {}\r\n", data.len()));
        }
        req.push_str("\r\n");

        let mut last_err = None;
        for attempt in 0..2 {
            let send_and_read = (|| -> Result<HttpResponse, RoomError> {
                let conn = self.connect()?;
                match conn {
                    PersistentConn::Plain(reader) => {
                        reader
                            .get_mut()
                            .write_all(req.as_bytes())
                            .map_err(|e| RoomError::err(format!("HTTP write error: {e}")))?;
                        if let Some(ref data) = encoded {
                            reader
                                .get_mut()
                                .write_all(data)
                                .map_err(|e| RoomError::err(format!("HTTP body write error: {e}")))?;
                        }
                        reader
                            .get_mut()
                            .flush()
                            .map_err(|e| RoomError::err(format!("HTTP flush error: {e}")))?;
                        read_http_response_from_reader(reader, MAX_HTTP_BODY_BYTES)
                    }
                    PersistentConn::Tls(reader) => {
                        reader
                            .get_mut()
                            .write_all(req.as_bytes())
                            .map_err(|e| RoomError::err(format!("HTTPS write error: {e}")))?;
                        if let Some(ref data) = encoded {
                            reader
                                .get_mut()
                                .write_all(data)
                                .map_err(|e| RoomError::err(format!("HTTPS body write error: {e}")))?;
                        }
                        reader
                            .get_mut()
                            .flush()
                            .map_err(|e| RoomError::err(format!("HTTPS flush error: {e}")))?;
                        read_http_response_from_reader(reader, MAX_HTTP_BODY_BYTES)
                    }
                }
            })();

            match send_and_read {
                Ok(resp) => {
                    let close_conn = resp
                        .headers
                        .get("connection")
                        .map(|v| v.to_ascii_lowercase().contains("close"))
                        .unwrap_or(false)
                        || (!resp.headers.contains_key("content-length")
                            && !resp
                                .headers
                                .get("transfer-encoding")
                                .map(|v| v.to_ascii_lowercase().contains("chunked"))
                                .unwrap_or(false));
                    if close_conn {
                        self.conn = None;
                    }
                    let text = String::from_utf8_lossy(&resp.body).trim().to_string();
                    if text.is_empty() {
                        return Ok((resp.status, Value::Object(Map::new())));
                    }
                    match serde_json::from_str::<Value>(&text) {
                        Ok(val) => {
                            if !val.is_object() {
                                return Err(RoomError::err(format!(
                                    "expected JSON object from {}{}",
                                    self.base_url, path
                                )));
                            }
                            return Ok((resp.status, val));
                        }
                        Err(exc) => {
                            if resp.status >= 400 {
                                let preview: String = text.chars().take(4096).collect();
                                return Ok((
                                    resp.status,
                                    json!({"ok": false, "error": preview}),
                                ));
                            }
                            return Err(RoomError::err(format!(
                                "invalid JSON response from {}{}: {exc}",
                                self.base_url, path
                            )));
                        }
                    }
                }
                Err(e) => {
                    self.conn = None;
                    if e.code == "payload_too_large" || attempt == 1 {
                        return Err(e);
                    }
                    last_err = Some(e);
                }
            }
        }
        Err(last_err.unwrap_or_else(|| {
            RoomError::err(format!("HTTP connection error for {}{}", self.base_url, path))
        }))
    }
}

fn http_status_error(url: &str, status: u16, doc: &Value) -> RoomError {
    let msg = doc
        .get("error")
        .and_then(|v| v.as_str())
        .map(str::to_string)
        .unwrap_or_else(|| canonical_json(doc));
    let code = doc
        .get("code")
        .and_then(|v| v.as_str())
        .map(str::to_string)
        .unwrap_or_else(|| format!("http_{status}"));
    let hint = doc
        .get("hint")
        .and_then(|v| v.as_str())
        .map(str::to_string);
    RoomError {
        message: hide_url_secrets(&format!("HTTP {status} from {url}: {msg}")),
        code,
        hint,
        tamper: false,
    }
}

/// Sync a Willow room with a self-hosted `daisugi willow serve` persistent HTTP relay.
///
/// Uses persistent HTTP/1.1 `GET /manifest` + single-RTT `POST /sync` delta exchange
/// so large blobs are never re-uploaded, falling back cleanly to legacy
/// `GET /events` + `POST /events` when talking to older relays.
pub fn sync_http(
    local_room_dir: &Path,
    http_url: &str,
    token: Option<&str>,
    timeout_secs: u64,
) -> Result<SyncResult, RoomError> {
    let local_path = resolve_path(local_room_dir);
    let mut local_room = load_room(&local_path)?;
    let rid = local_room.room_id.clone();
    let base = validate_http_url(http_url)?;

    let before_events: BTreeSet<String> = local_room.delivered.keys().cloned().collect();
    let before_summaries: BTreeSet<String> = local_room.summaries.keys().cloned().collect();
    let before_rej_ev: BTreeSet<String> = local_room.rejected.keys().cloned().collect();
    let before_rej_sum: BTreeSet<String> = local_room.rejected_summaries.keys().cloned().collect();

    let mut client = PersistentJsonClient::new(&base, token, timeout_secs)?;
    let (status, manifest) = client.request_json("/manifest", "GET", None)?;

    if status == 200 {
        let m_obj = manifest
            .as_object()
            .ok_or_else(|| RoomError::err("remote /manifest response must be a JSON object"))?;
        if let Some(remote_rid) = m_obj.get("room_id").and_then(|v| v.as_str()) {
            if remote_rid != rid {
                return Err(RoomError::with_code(
                    format!("remote room_id {remote_rid:?} does not match local {rid:?}"),
                    "room_mismatch",
                ));
            }
        }
        let local_digest = local_room.digest();
        if let Some(remote_digest) = m_obj.get("digest").and_then(|v| v.as_str()) {
            if remote_digest == local_digest {
                return Ok(SyncResult {
                    room_id: rid,
                    transport: "http".to_string(),
                    pulled_events: 0,
                    pushed_events: 0,
                    pulled_summaries: 0,
                    pushed_summaries: 0,
                    rejected_events: 0,
                    rejected_summaries: 0,
                    quarantined_events: local_room.quarantine.len(),
                    digest: local_digest,
                    heads: local_room.heads(),
                });
            }
        }

        let empty_vec = Vec::new();
        let raw_eids = match m_obj.get("event_ids") {
            None => &empty_vec,
            Some(Value::Array(arr)) => arr,
            Some(_) => {
                return Err(RoomError::err(
                    "remote /manifest must contain list fields 'event_ids' and 'summary_ids'",
                ));
            }
        };
        let raw_sids = match m_obj.get("summary_ids") {
            None => &empty_vec,
            Some(Value::Array(arr)) => arr,
            Some(_) => {
                return Err(RoomError::err(
                    "remote /manifest must contain list fields 'event_ids' and 'summary_ids'",
                ));
            }
        };
        let remote_eids: HashSet<String> = raw_eids
            .iter()
            .map(json_scalar_display)
            .collect();
        let remote_sids: HashSet<String> = raw_sids
            .iter()
            .map(json_scalar_display)
            .collect();

        let to_push_events: Vec<Value> = local_room
            .ordered_events()
            .into_iter()
            .filter(|ev| !remote_eids.contains(&ev.event_id))
            .map(|ev| ev.to_value())
            .collect();
        let to_push_summaries: Vec<Value> = local_room
            .summaries
            .iter()
            .filter(|(sid, _)| !remote_sids.contains(*sid))
            .map(|(_, node)| node.to_value())
            .collect();

        let have_events: Vec<Value> = local_room
            .delivered
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let have_summaries: Vec<Value> = local_room
            .summaries
            .keys()
            .cloned()
            .map(Value::String)
            .collect();
        let sync_req = json!({
            "events": to_push_events,
            "have_events": have_events,
            "have_summaries": have_summaries,
            "summaries": to_push_summaries,
        });
        let (sync_status, sync_resp) = client.request_json("/sync", "POST", Some(&sync_req))?;
        if sync_status != 200 {
            return Err(http_status_error(
                &format!("{base}/sync"),
                sync_status,
                &sync_resp,
            ));
        }

        let s_obj = sync_resp
            .as_object()
            .ok_or_else(|| RoomError::err("remote /sync response must be a JSON object"))?;
        let missing_events = match s_obj.get("missing_events") {
            None => &empty_vec,
            Some(Value::Array(arr)) => arr,
            Some(_) => {
                return Err(RoomError::err(
                    "remote /sync response must contain 'missing_events' and 'missing_summaries'",
                ));
            }
        };
        let missing_summaries = match s_obj.get("missing_summaries") {
            None => &empty_vec,
            Some(Value::Array(arr)) => arr,
            Some(_) => {
                return Err(RoomError::err(
                    "remote /sync response must contain 'missing_events' and 'missing_summaries'",
                ));
            }
        };

        for item in missing_events {
            local_room.ingest_raw_event(item, None);
        }
        let mut pulled_events = 0usize;
        let new_eids: Vec<String> = local_room
            .delivered
            .keys()
            .filter(|eid| !before_events.contains(*eid))
            .cloned()
            .collect();
        for eid in new_eids {
            persist_event(&local_path, &local_room.delivered[&eid])?;
            pulled_events += 1;
        }

        for item in missing_summaries {
            local_room.ingest_raw_summary(item, None);
        }
        let mut pulled_summaries = 0usize;
        let new_sids: Vec<String> = local_room
            .summaries
            .keys()
            .filter(|sid| !before_summaries.contains(*sid))
            .cloned()
            .collect();
        for sid in new_sids {
            persist_summary(&local_path, &local_room.summaries[&sid])?;
            pulled_summaries += 1;
        }

        let pushed_events = s_obj
            .get("accepted_events")
            .and_then(|v| v.as_u64())
            .map(|n| n as usize)
            .unwrap_or(to_push_events.len());
        let pushed_summaries = s_obj
            .get("accepted_summaries")
            .and_then(|v| v.as_u64())
            .map(|n| n as usize)
            .unwrap_or(to_push_summaries.len());
        let rejected_events = local_room
            .rejected
            .keys()
            .filter(|k| !before_rej_ev.contains(*k))
            .count();
        let rejected_summaries = local_room
            .rejected_summaries
            .keys()
            .filter(|k| !before_rej_sum.contains(*k))
            .count();

        return Ok(SyncResult {
            room_id: rid,
            transport: "http".to_string(),
            pulled_events,
            pushed_events,
            pulled_summaries,
            pushed_summaries,
            rejected_events,
            rejected_summaries,
            quarantined_events: local_room.quarantine.len(),
            digest: local_room.digest(),
            heads: local_room.heads(),
        });
    }

    if status != 404 {
        return Err(http_status_error(&format!("{base}/manifest"), status, &manifest));
    }

    // Legacy fallback: GET /events + POST /events
    let (ev_status, remote_doc) = client.request_json("/events", "GET", None)?;
    if ev_status != 200 {
        return Err(http_status_error(&format!("{base}/events"), ev_status, &remote_doc));
    }
    let remote_obj = remote_doc
        .as_object()
        .ok_or_else(|| RoomError::err("remote /events response must be a JSON object"))?;
    if let Some(remote_rid) = remote_obj.get("room_id").and_then(|v| v.as_str()) {
        if remote_rid != rid {
            return Err(RoomError::with_code(
                format!("remote room_id {remote_rid:?} does not match local {rid:?}"),
                "room_mismatch",
            ));
        }
    }

    let empty_vec = Vec::new();
    let remote_events_raw = match remote_obj.get("events") {
        None => &empty_vec,
        Some(Value::Array(arr)) => arr,
        Some(_) => {
            return Err(RoomError::err(
                "remote /events must contain list fields 'events' and 'summaries'",
            ));
        }
    };
    let remote_summaries_raw = match remote_obj.get("summaries") {
        None => &empty_vec,
        Some(Value::Array(arr)) => arr,
        Some(_) => {
            return Err(RoomError::err(
                "remote /events must contain list fields 'events' and 'summaries'",
            ));
        }
    };

    let mut remote_event_ids: HashSet<String> = HashSet::new();
    for item in remote_events_raw {
        if let Some(eid) = item
            .as_object()
            .and_then(|m| m.get("event_id"))
            .and_then(|v| v.as_str())
        {
            remote_event_ids.insert(eid.to_string());
        }
        local_room.ingest_raw_event(item, None);
    }

    let mut pulled_events = 0usize;
    let new_eids: Vec<String> = local_room
        .delivered
        .keys()
        .filter(|eid| !before_events.contains(*eid))
        .cloned()
        .collect();
    for eid in new_eids {
        persist_event(&local_path, &local_room.delivered[&eid])?;
        pulled_events += 1;
    }

    let mut remote_summary_ids: HashSet<String> = HashSet::new();
    for item in remote_summaries_raw {
        if let Some(sid) = item
            .as_object()
            .and_then(|m| m.get("summary_id"))
            .and_then(|v| v.as_str())
        {
            remote_summary_ids.insert(sid.to_string());
        }
        local_room.ingest_raw_summary(item, None);
    }

    let mut pulled_summaries = 0usize;
    let new_sids: Vec<String> = local_room
        .summaries
        .keys()
        .filter(|sid| !before_summaries.contains(*sid))
        .cloned()
        .collect();
    for sid in new_sids {
        persist_summary(&local_path, &local_room.summaries[&sid])?;
        pulled_summaries += 1;
    }

    let mut pushed_events = 0usize;
    for ev in local_room.ordered_events() {
        if remote_event_ids.contains(&ev.event_id) {
            continue;
        }
        let (p_status, p_doc) = client.request_json("/events", "POST", Some(&ev.to_value()))?;
        if p_status != 200 {
            return Err(http_status_error(&format!("{base}/events"), p_status, &p_doc));
        }
        pushed_events += 1;
    }

    let mut pushed_summaries = 0usize;
    for (sid, node) in &local_room.summaries {
        if remote_summary_ids.contains(sid) {
            continue;
        }
        let (p_status, p_doc) = client.request_json("/events", "POST", Some(&node.to_value()))?;
        if p_status != 200 {
            return Err(http_status_error(&format!("{base}/events"), p_status, &p_doc));
        }
        pushed_summaries += 1;
    }

    let rejected_events = local_room
        .rejected
        .keys()
        .filter(|k| !before_rej_ev.contains(*k))
        .count();
    let rejected_summaries = local_room
        .rejected_summaries
        .keys()
        .filter(|k| !before_rej_sum.contains(*k))
        .count();

    Ok(SyncResult {
        room_id: rid,
        transport: "http".to_string(),
        pulled_events,
        pushed_events,
        pulled_summaries,
        pushed_summaries,
        rejected_events,
        rejected_summaries,
        quarantined_events: local_room.quarantine.len(),
        digest: local_room.digest(),
        heads: local_room.heads(),
    })
}

/// Dispatch room sync using a validated `RemoteConfig`.
pub fn sync_with_remote(
    local_room_dir: &Path,
    remote: &RemoteConfig,
    timeout_secs: u64,
) -> Result<SyncResult, RoomError> {
    let cfg = validate_remote_config(
        &remote.transport,
        &remote.target,
        remote.branch.as_deref(),
        remote.auth_token.as_deref(),
    )?;
    match cfg.transport.as_str() {
        "git" => sync_git(
            local_room_dir,
            &cfg.target,
            cfg.branch.as_deref().unwrap_or("main"),
            DEFAULT_MAX_PUSH_RETRIES,
        ),
        "ssh" => sync_ssh(local_room_dir, &cfg.target),
        "dir" => sync_dir(local_room_dir, Path::new(&cfg.target)),
        _ => sync_http(
            local_room_dir,
            &cfg.target,
            cfg.auth_token.as_deref(),
            timeout_secs,
        ),
    }
}

/// Initialize a room from a `willow://` invite URI, save its remote, and sync.
pub fn join_room(
    uri: &str,
    root: Option<&Path>,
    timeout_secs: u64,
) -> Result<(PathBuf, SyncResult, WillowRoom), RoomError> {
    join_room_with_env(uri, root, None, None, timeout_secs)
}

/// Initialize a room from a `willow://` invite URI with explicit env/home, save its remote, and sync.
pub fn join_room_with_env(
    uri: &str,
    root: Option<&Path>,
    env: Option<&HashMap<String, String>>,
    home: Option<&str>,
    timeout_secs: u64,
) -> Result<(PathBuf, SyncResult, WillowRoom), RoomError> {
    let parsed = parse_invite_uri(uri)?;
    let rdir = init_room_with_env(&parsed.room_id, root, env, home, None)?;
    let remote_cfg = save_room_remote(
        &rdir,
        &parsed.remote.transport,
        &parsed.remote.target,
        parsed.remote.branch.as_deref(),
        parsed.remote.auth_token.as_deref(),
    )?;
    let res = sync_with_remote(&rdir, &remote_cfg, timeout_secs)?;
    let room = load_room(&rdir)?;
    Ok((rdir, res, room))
}

fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    let ha = sha256::digest(a);
    let hb = sha256::digest(b);
    let mut diff = a.len() ^ b.len();
    for i in 0..32 {
        diff |= usize::from(ha[i] ^ hb[i]);
    }
    std::hint::black_box(diff) == 0
}

struct BatchIngestOutcome {
    new_event_ids: Vec<String>,
    new_summary_ids: Vec<String>,
    new_quarantined_ids: Vec<String>,
    rejected_details: Vec<Value>,
}

/// Validate and ingest incoming HTTP objects without mutating `room` or disk on rejected inputs.
fn ingest_http_batch_atomic(
    room: &mut WillowRoom,
    room_path: &Path,
    events_in: &[Value],
    summaries_in: &[Value],
) -> Result<BatchIngestOutcome, RoomError> {
    let mut rejected_details: Vec<Value> = Vec::new();
    let mut parsed_events: Vec<RoomEvent> = Vec::new();
    let mut parsed_summaries: Vec<SummaryNode> = Vec::new();

    for item in events_in {
        match RoomEvent::from_value(item, Some(&room.room_id), None) {
            Ok(ev) => {
                if !room.delivered.contains_key(&ev.event_id) {
                    parsed_events.push(ev);
                }
            }
            Err(exc) => {
                let mut detail = Map::new();
                detail.insert("code".into(), Value::String(exc.code));
                detail.insert("error".into(), Value::String(exc.message));
                if let Some(h) = exc.hint {
                    detail.insert("hint".into(), Value::String(h));
                }
                rejected_details.push(canonicalize_value(&Value::Object(detail)));
            }
        }
    }

    for item in summaries_in {
        match SummaryNode::from_value(item, Some(&room.room_id), None) {
            Ok(node) => {
                if !room.summaries.contains_key(&node.summary_id) {
                    parsed_summaries.push(node);
                }
            }
            Err(exc) => {
                let mut detail = Map::new();
                detail.insert("code".into(), Value::String(exc.code));
                detail.insert("error".into(), Value::String(exc.message));
                if let Some(h) = exc.hint {
                    detail.insert("hint".into(), Value::String(h));
                }
                rejected_details.push(canonicalize_value(&Value::Object(detail)));
            }
        }
    }

    let mut new_event_ids: Vec<String> = Vec::new();
    let mut new_quarantined_ids: Vec<String> = Vec::new();
    let mut scratch_delivered: BTreeMap<String, RoomEvent> = BTreeMap::new();
    let mut scratch_quarantine: BTreeMap<String, RoomEvent> = BTreeMap::new();

    if !parsed_events.is_empty() {
        let mut scratch = WillowRoom {
            room_id: room.room_id.clone(),
            delivered: room.delivered.clone(),
            quarantine: room.quarantine.clone(),
            rejected: room.rejected.clone(),
            summaries: BTreeMap::new(),
            rejected_summaries: BTreeMap::new(),
        };
        for ev in &parsed_events {
            scratch.ingest_event(ev.clone());
        }
        for ev in &parsed_events {
            if let Some(reason) = scratch.rejected.get(&ev.event_id) {
                if !room.rejected.contains_key(&ev.event_id) {
                    rejected_details.push(json!({
                        "code": "invalid_before_u",
                        "error": reason,
                        "event_id": ev.event_id,
                        "hint": "Ensure reply_to or lease prompt_id appears in causal ancestor parents (before(u)).",
                    }));
                }
            }
        }
        for (eid, ev) in scratch.delivered {
            if !room.delivered.contains_key(&eid) {
                new_event_ids.push(eid.clone());
                scratch_delivered.insert(eid, ev);
            }
        }
        for (qid, qev) in scratch.quarantine {
            if !room.quarantine.contains_key(&qid) {
                new_quarantined_ids.push(qid.clone());
                scratch_quarantine.insert(qid, qev);
            }
        }
        new_event_ids.sort();
        new_quarantined_ids.sort();
    }

    let mut new_summary_ids: Vec<String> = Vec::new();
    let mut seen_new_summaries: BTreeMap<String, SummaryNode> = BTreeMap::new();
    for node in parsed_summaries {
        if !room.summaries.contains_key(&node.summary_id)
            && !seen_new_summaries.contains_key(&node.summary_id)
        {
            new_summary_ids.push(node.summary_id.clone());
            seen_new_summaries.insert(node.summary_id.clone(), node);
        }
    }
    new_summary_ids.sort();

    // Persist valid objects to disk first, then commit atomically to RAM.
    for eid in &new_event_ids {
        persist_event(room_path, &scratch_delivered[eid])?;
    }
    for sid in &new_summary_ids {
        persist_summary(room_path, &seen_new_summaries[sid])?;
    }

    for eid in &new_event_ids {
        if let Some(ev) = scratch_delivered.remove(eid) {
            room.delivered.insert(eid.clone(), ev);
            room.quarantine.remove(eid);
        }
    }
    for qid in &new_quarantined_ids {
        if let Some(qev) = scratch_quarantine.remove(qid) {
            room.quarantine.insert(qid.clone(), qev);
        }
    }
    for sid in &new_summary_ids {
        if let Some(node) = seen_new_summaries.remove(sid) {
            room.summaries.insert(sid.clone(), node);
        }
    }

    Ok(BatchIngestOutcome {
        new_event_ids,
        new_summary_ids,
        new_quarantined_ids,
        rejected_details,
    })
}

struct ServerState {
    room_path: PathBuf,
    room_id: String,
    bearer_token: Option<String>,
    room: Arc<RwLock<WillowRoom>>,
}

/// Zero-dependency in-memory persistent HTTP/1.1 JSON relay for a single Willow room.
pub struct RoomHttpServer {
    listener: TcpListener,
    local_addr: SocketAddr,
    state: Arc<ServerState>,
}

/// Running background handle for `RoomHttpServer` (used in tests and embedded servers).
pub struct RoomHttpHandle {
    local_addr: SocketAddr,
    room_id: String,
    stop: Arc<AtomicBool>,
    join: Option<JoinHandle<()>>,
}

impl RoomHttpHandle {
    pub fn local_addr(&self) -> SocketAddr {
        self.local_addr
    }

    pub fn room_id(&self) -> &str {
        &self.room_id
    }

    pub fn url(&self) -> String {
        match self.local_addr {
            SocketAddr::V4(v4) => format!("http://{}:{}", v4.ip(), v4.port()),
            SocketAddr::V6(v6) => format!("http://[{}]:{}", v6.ip(), v6.port()),
        }
    }

    pub fn shutdown(mut self) {
        self.stop_inner();
    }

    fn stop_inner(&mut self) {
        if !self.stop.swap(true, Ordering::SeqCst) {
            // Wake blocking accept() cleanly.
            let _ = TcpStream::connect(self.local_addr);
        }
        if let Some(h) = self.join.take() {
            let _ = h.join();
        }
    }
}

impl Drop for RoomHttpHandle {
    fn drop(&mut self) {
        self.stop_inner();
    }
}

impl RoomHttpServer {
    pub fn bind(rdir: &Path, bind: &str, token: Option<&str>) -> Result<Self, RoomError> {
        let room_path = resolve_path(rdir);
        let loaded = load_room(&room_path)?;
        let room_id = loaded.room_id.clone();
        let (host, port) = parse_bind_address(bind)?;
        let bind_spec = if host.contains(':') {
            format!("[{host}]:{port}")
        } else {
            format!("{host}:{port}")
        };
        let listener = TcpListener::bind(&bind_spec)
            .map_err(|e| RoomError::err(format!("failed to bind {bind_spec}: {e}")))?;
        let local_addr = listener
            .local_addr()
            .map_err(|e| RoomError::err(format!("failed to inspect local_addr: {e}")))?;
        let state = Arc::new(ServerState {
            room_path,
            room_id,
            bearer_token: token.filter(|t| !t.is_empty()).map(str::to_string),
            room: Arc::new(RwLock::new(loaded)),
        });
        Ok(Self {
            listener,
            local_addr,
            state,
        })
    }

    pub fn local_addr(&self) -> SocketAddr {
        self.local_addr
    }

    pub fn room_id(&self) -> &str {
        &self.state.room_id
    }

    pub fn url(&self) -> String {
        match self.local_addr {
            SocketAddr::V4(v4) => format!("http://{}:{}", v4.ip(), v4.port()),
            SocketAddr::V6(v6) => format!("http://[{}]:{}", v6.ip(), v6.port()),
        }
    }

    /// Block and serve requests until the listener fails or the process exits.
    pub fn serve_forever(self) {
        for incoming in self.listener.incoming() {
            let Ok(stream) = incoming else {
                continue;
            };
            let st = Arc::clone(&self.state);
            let _ = thread::spawn(move || {
                handle_http_connection(stream, &st);
            });
        }
    }

    /// Spawn the accept loop on a background thread and return a stoppable handle.
    pub fn start_background(self) -> RoomHttpHandle {
        let stop = Arc::new(AtomicBool::new(false));
        let stop_flag = Arc::clone(&stop);
        let local_addr = self.local_addr;
        let room_id = self.state.room_id.clone();
        let listener = self.listener;
        let state = self.state;
        let join = thread::spawn(move || {
            for incoming in listener.incoming() {
                if stop_flag.load(Ordering::SeqCst) {
                    break;
                }
                let Ok(stream) = incoming else {
                    if stop_flag.load(Ordering::SeqCst) {
                        break;
                    }
                    continue;
                };
                if stop_flag.load(Ordering::SeqCst) {
                    break;
                }
                let st = Arc::clone(&state);
                let _ = thread::spawn(move || {
                    handle_http_connection(stream, &st);
                });
            }
        });
        RoomHttpHandle {
            local_addr,
            room_id,
            stop,
            join: Some(join),
        }
    }
}

/// Bind and serve the HTTP relay in the foreground.
pub fn serve_http(rdir: &Path, bind: &str, token: Option<&str>) -> Result<(), RoomError> {
    let server = RoomHttpServer::bind(rdir, bind, token)?;
    server.serve_forever();
    Ok(())
}

fn status_reason(code: u16) -> &'static str {
    match code {
        200 => "OK",
        400 => "Bad Request",
        401 => "Unauthorized",
        404 => "Not Found",
        405 => "Method Not Allowed",
        409 => "Conflict",
        413 => "Payload Too Large",
        500 => "Internal Server Error",
        _ => "Error",
    }
}

fn send_http_response(
    stream: &mut TcpStream,
    status: u16,
    content_type: &str,
    body: &[u8],
    keep_alive: bool,
) -> bool {
    let conn_hdr = if keep_alive { "keep-alive" } else { "close" };
    let header = format!(
        "HTTP/1.1 {} {}\r\nContent-Type: {}\r\nContent-Length: {}\r\nConnection: {}\r\n\r\n",
        status,
        status_reason(status),
        content_type,
        body.len(),
        conn_hdr
    );
    if stream.write_all(header.as_bytes()).is_err() {
        return false;
    }
    if stream.write_all(body).is_err() {
        return false;
    }
    stream.flush().is_ok()
}

fn send_json(stream: &mut TcpStream, status: u16, body: &Value, keep_alive: bool) -> bool {
    let raw = format!("{}\n", canonical_json(body));
    send_http_response(
        stream,
        status,
        "application/json; charset=utf-8",
        raw.as_bytes(),
        keep_alive,
    )
}

fn send_error_json(
    stream: &mut TcpStream,
    status: u16,
    error: &str,
    code: &str,
    hint: Option<&str>,
    rejected: Option<&[Value]>,
    keep_alive: bool,
) -> bool {
    let mut body = Map::new();
    body.insert("code".into(), Value::String(code.to_string()));
    body.insert("error".into(), Value::String(error.to_string()));
    if let Some(h) = hint {
        if !h.is_empty() {
            body.insert("hint".into(), Value::String(h.to_string()));
        }
    }
    body.insert("ok".into(), Value::Bool(false));
    if let Some(rej) = rejected {
        body.insert("rejected".into(), Value::Array(rej.to_vec()));
    }
    send_json(stream, status, &Value::Object(body), keep_alive)
}

fn check_auth(headers: &HashMap<String, String>, expected: Option<&str>) -> bool {
    let Some(secret) = expected else {
        return true;
    };
    let Some(auth) = headers.get("authorization") else {
        return false;
    };
    let Some(provided) = auth.strip_prefix("Bearer ") else {
        return false;
    };
    constant_time_eq(provided.as_bytes(), secret.as_bytes())
}

fn parse_query_params(query: &str) -> HashMap<String, String> {
    let mut out = HashMap::new();
    for pair in query.split('&') {
        if pair.is_empty() {
            continue;
        }
        let (k, v) = match pair.split_once('=') {
            Some((k, v)) => (k, v),
            None => (pair, ""),
        };
        out.entry(percent_decode_query(k))
            .or_insert_with(|| percent_decode_query(v));
    }
    out
}

fn handle_http_connection(mut stream: TcpStream, state: &ServerState) {
    let _ = stream.set_nodelay(true);
    let _ = stream.set_read_timeout(Some(Duration::from_secs(30)));
    let _ = stream.set_write_timeout(Some(Duration::from_secs(30)));

    let Ok(read_clone) = stream.try_clone() else {
        return;
    };
    let mut reader = BufReader::new(read_clone);

    loop {
        let mut request_line = String::new();
        match reader.read_line(&mut request_line) {
            Ok(0) | Err(_) => return,
            Ok(_) => {}
        }
        let parts: Vec<&str> = request_line.split_whitespace().collect();
        if parts.len() < 2 {
            let _ = send_error_json(
                &mut stream,
                400,
                "malformed request",
                "bad_request",
                None,
                None,
                false,
            );
            return;
        }
        let method = parts[0];
        let target = parts[1];
        let version = parts.get(2).copied().unwrap_or("HTTP/1.1");

        let mut headers = HashMap::new();
        let mut header_bytes = request_line.len();
        loop {
            let mut line = String::new();
            match reader.read_line(&mut line) {
                Ok(0) | Err(_) => return,
                Ok(n) => {
                    if line == "\r\n" || line == "\n" {
                        break;
                    }
                    header_bytes += n;
                    if header_bytes > MAX_HTTP_HEADER_BYTES {
                        let _ = send_error_json(
                            &mut stream,
                            413,
                            "headers too large",
                            "payload_too_large",
                            None,
                            None,
                            false,
                        );
                        return;
                    }
                    if let Some((k, v)) = line.split_once(':') {
                        headers.insert(k.trim().to_ascii_lowercase(), v.trim().to_string());
                    }
                }
            }
        }

        let conn_hdr = headers
            .get("connection")
            .map(|v| v.to_ascii_lowercase())
            .unwrap_or_default();
        let keep_alive = if version == "HTTP/1.0" {
            conn_hdr.contains("keep-alive")
        } else {
            !conn_hdr.contains("close")
        };

        let (path, query) = match target.split_once('?') {
            Some((p, q)) => (p, q),
            None => (target, ""),
        };

        let ok_write = if method == "GET" {
            handle_http_get(&mut stream, state, &headers, path, query, keep_alive)
        } else if method == "POST" {
            let (wrote, can_continue) =
                handle_http_post(&mut stream, &mut reader, state, &headers, path, keep_alive);
            wrote && can_continue
        } else {
            send_error_json(
                &mut stream,
                405,
                "method not allowed",
                "method_not_allowed",
                None,
                None,
                keep_alive,
            )
        };

        if !keep_alive || !ok_write {
            return;
        }
    }
}

fn handle_http_get(
    stream: &mut TcpStream,
    state: &ServerState,
    headers: &HashMap<String, String>,
    path: &str,
    query: &str,
    keep_alive: bool,
) -> bool {
    if path == "/health" {
        return send_json(
            stream,
            200,
            &json!({"ok": true, "room_id": state.room_id}),
            keep_alive,
        );
    }
    if !check_auth(headers, state.bearer_token.as_deref()) {
        return send_error_json(
            stream,
            401,
            "unauthorized",
            "unauthorized",
            None,
            None,
            keep_alive,
        );
    }

    let room = state.room.read().unwrap_or_else(|e| e.into_inner());
    match path {
        "/manifest" => send_json(stream, 200, &room.manifest(), keep_alive),
        "/status" => send_json(
            stream,
            200,
            &json!({
                "room_id": room.room_id,
                "digest": room.digest(),
                "events": room.delivered.len(),
                "summaries": room.summaries.len(),
                "heads": room.heads(),
                "quarantined": room.quarantine.len(),
                "rejected": room.rejected.len() + room.rejected_summaries.len(),
            }),
            keep_alive,
        ),
        "/view" => {
            let qs = parse_query_params(query);
            let max_bytes = match qs.get("max_bytes") {
                None => DEFAULT_MAX_VIEW_BYTES,
                Some(raw) => match raw.parse::<usize>() {
                    Ok(v) => v,
                    Err(_) => {
                        return send_error_json(
                            stream,
                            400,
                            "invalid max_bytes",
                            "invalid_max_bytes",
                            None,
                            None,
                            keep_alive,
                        );
                    }
                },
            };
            let fmt = qs.get("format").map(|s| s.as_str()).unwrap_or("json");
            match fmt {
                "md" => match room.render_markdown(max_bytes) {
                    Ok(md) => send_http_response(
                        stream,
                        200,
                        "text/markdown; charset=utf-8",
                        md.as_bytes(),
                        keep_alive,
                    ),
                    Err(e) => send_error_json(
                        stream,
                        400,
                        &e.message,
                        &e.code,
                        e.hint.as_deref(),
                        None,
                        keep_alive,
                    ),
                },
                "json" => match room.render_view(max_bytes) {
                    Ok(view) => send_json(stream, 200, &view, keep_alive),
                    Err(e) => send_error_json(
                        stream,
                        400,
                        &e.message,
                        &e.code,
                        e.hint.as_deref(),
                        None,
                        keep_alive,
                    ),
                },
                other => send_error_json(
                    stream,
                    400,
                    &format!("unsupported format {other:?}"),
                    "invalid_format",
                    None,
                    None,
                    keep_alive,
                ),
            }
        }
        "/events" => {
            let mut all_summaries: Vec<&SummaryNode> = room.summaries.values().collect();
            all_summaries.sort_by(|a, b| {
                (a.level, a.hlc_ms, &a.summary_id).cmp(&(b.level, b.hlc_ms, &b.summary_id))
            });
            let events_json: Vec<Value> = room
                .ordered_events()
                .into_iter()
                .map(|e| e.to_value())
                .collect();
            let summaries_json: Vec<Value> =
                all_summaries.into_iter().map(|n| n.to_value()).collect();
            send_json(
                stream,
                200,
                &json!({
                    "room_id": room.room_id,
                    "events": events_json,
                    "summaries": summaries_json,
                }),
                keep_alive,
            )
        }
        _ => {
            if let Some(raw_key) = path.strip_prefix("/events/") {
                let event_key = percent_decode_query(raw_key);
                match room.get_event(&event_key) {
                    Ok(ev) => send_json(stream, 200, &ev.to_value(), keep_alive),
                    Err(e) => {
                        let status = if e.code == "ambiguous_event_id" {
                            409
                        } else {
                            404
                        };
                        send_error_json(
                            stream,
                            status,
                            &e.message,
                            &e.code,
                            e.hint.as_deref(),
                            None,
                            keep_alive,
                        )
                    }
                }
            } else {
                send_error_json(stream, 404, "not found", "not_found", None, None, keep_alive)
            }
        }
    }
}

/// Returns `(write_ok, can_continue_keep_alive)`.
fn handle_http_post<R: BufRead>(
    stream: &mut TcpStream,
    reader: &mut R,
    state: &ServerState,
    headers: &HashMap<String, String>,
    path: &str,
    keep_alive: bool,
) -> (bool, bool) {
    if !check_auth(headers, state.bearer_token.as_deref()) {
        // Close connection if unauthenticated POST may still have unread body bytes.
        let ok = send_error_json(
            stream,
            401,
            "unauthorized",
            "unauthorized",
            None,
            None,
            false,
        );
        return (ok, false);
    }
    if path != "/events" && path != "/sync" {
        let ok = send_error_json(stream, 404, "not found", "not_found", None, None, false);
        return (ok, false);
    }

    let is_chunked = headers
        .get("transfer-encoding")
        .map(|v| v.to_ascii_lowercase().contains("chunked"))
        .unwrap_or(false);
    let raw_bytes = if is_chunked {
        match read_chunked_body(reader, MAX_HTTP_BODY_BYTES) {
            Ok(b) => b,
            Err(e) => {
                let status = if e.code == "payload_too_large" { 413 } else { 400 };
                let ok = send_error_json(stream, status, &e.message, &e.code, None, None, false);
                return (ok, false);
            }
        }
    } else {
        let length_str = headers
            .get("content-length")
            .map(|s| s.as_str())
            .unwrap_or("0");
        let length: i64 = match length_str.parse() {
            Ok(n) => n,
            Err(_) => {
                let ok = send_error_json(
                    stream,
                    400,
                    "invalid Content-Length",
                    "invalid_content_length",
                    None,
                    None,
                    false,
                );
                return (ok, false);
            }
        };
        if length < 0 || (length as usize) > MAX_HTTP_BODY_BYTES {
            let ok = send_error_json(
                stream,
                413,
                &format!("payload exceeds {MAX_HTTP_BODY_BYTES} byte limit"),
                "payload_too_large",
                None,
                None,
                false,
            );
            return (ok, false);
        }
        let mut buf = vec![0u8; length as usize];
        if let Err(e) = reader.read_exact(&mut buf) {
            let ok = send_error_json(
                stream,
                400,
                &format!("failed reading body: {e}"),
                "invalid_json",
                None,
                None,
                false,
            );
            return (ok, false);
        }
        buf
    };

    let body: Value = match std::str::from_utf8(&raw_bytes)
        .map_err(|e| e.to_string())
        .and_then(|s| serde_json::from_str(s).map_err(|e| e.to_string()))
    {
        Ok(v) => v,
        Err(e) => {
            let ok = send_error_json(
                stream,
                400,
                &format!("invalid JSON: {e}"),
                "invalid_json",
                Some("Send valid UTF-8 JSON."),
                None,
                keep_alive,
            );
            return (ok, keep_alive);
        }
    };
    if path == "/sync" {
        let Some(body_obj) = body.as_object() else {
            let ok = send_error_json(
                stream,
                400,
                "body must be a JSON object",
                "invalid_json",
                Some("Wrap payload in a JSON object."),
                None,
                keep_alive,
            );
            return (ok, keep_alive);
        };
        let ok = handle_post_sync(stream, state, body_obj, keep_alive);
        return (ok, keep_alive);
    }
    if !body.is_object() {
        let ok = send_error_json(
            stream,
            400,
            "body must be a JSON object",
            "invalid_json",
            Some("Wrap payload in a JSON object."),
            None,
            keep_alive,
        );
        return (ok, keep_alive);
    }
    let ok = handle_post_events(stream, state, body, keep_alive);
    (ok, keep_alive)
}

fn handle_post_sync(
    stream: &mut TcpStream,
    state: &ServerState,
    body_obj: &Map<String, Value>,
    keep_alive: bool,
) -> bool {
    let empty_vec = Vec::new();
    let get_list = |key: &str| -> Result<&Vec<Value>, String> {
        match body_obj.get(key) {
            None => Ok(&empty_vec),
            Some(Value::Array(arr)) => Ok(arr),
            Some(_) => Err(format!("{key:?} must be a JSON list")),
        }
    };
    let have_events_raw = match get_list("have_events") {
        Ok(v) => v,
        Err(msg) => {
            return send_error_json(
                stream,
                400,
                &msg,
                "invalid_sync_request",
                Some("Provide JSON lists for have_events, have_summaries, events, and summaries."),
                None,
                keep_alive,
            );
        }
    };
    let have_summaries_raw = match get_list("have_summaries") {
        Ok(v) => v,
        Err(msg) => {
            return send_error_json(
                stream,
                400,
                &msg,
                "invalid_sync_request",
                Some("Provide JSON lists for have_events, have_summaries, events, and summaries."),
                None,
                keep_alive,
            );
        }
    };
    let events_in = match get_list("events") {
        Ok(v) => v,
        Err(msg) => {
            return send_error_json(
                stream,
                400,
                &msg,
                "invalid_sync_request",
                Some("Provide JSON lists for have_events, have_summaries, events, and summaries."),
                None,
                keep_alive,
            );
        }
    };
    let summaries_in = match get_list("summaries") {
        Ok(v) => v,
        Err(msg) => {
            return send_error_json(
                stream,
                400,
                &msg,
                "invalid_sync_request",
                Some("Provide JSON lists for have_events, have_summaries, events, and summaries."),
                None,
                keep_alive,
            );
        }
    };

    let mut have_events: HashSet<String> = HashSet::with_capacity(have_events_raw.len());
    for item in have_events_raw {
        let Some(s) = item.as_str() else {
            return send_error_json(
                stream,
                400,
                "have_events and have_summaries must contain only string IDs",
                "invalid_sync_request",
                None,
                None,
                keep_alive,
            );
        };
        have_events.insert(s.to_string());
    }
    let mut have_summaries: HashSet<String> = HashSet::with_capacity(have_summaries_raw.len());
    for item in have_summaries_raw {
        let Some(s) = item.as_str() else {
            return send_error_json(
                stream,
                400,
                "have_events and have_summaries must contain only string IDs",
                "invalid_sync_request",
                None,
                None,
                keep_alive,
            );
        };
        have_summaries.insert(s.to_string());
    }

    let mut room = state.room.write().unwrap_or_else(|e| e.into_inner());
    let outcome = match ingest_http_batch_atomic(&mut room, &state.room_path, events_in, summaries_in)
    {
        Ok(o) => o,
        Err(e) => {
            return send_error_json(
                stream,
                500,
                &e.message,
                &e.code,
                e.hint.as_deref(),
                None,
                keep_alive,
            );
        }
    };

    if !outcome.rejected_details.is_empty()
        && outcome.new_event_ids.is_empty()
        && outcome.new_summary_ids.is_empty()
        && outcome.new_quarantined_ids.is_empty()
    {
        let first = &outcome.rejected_details[0];
        let err_msg = first
            .get("error")
            .and_then(|v| v.as_str())
            .unwrap_or("rejected");
        let code = first
            .get("code")
            .and_then(|v| v.as_str())
            .unwrap_or("rejected");
        let hint = first.get("hint").and_then(|v| v.as_str());
        return send_error_json(
            stream,
            400,
            err_msg,
            code,
            hint,
            Some(&outcome.rejected_details),
            keep_alive,
        );
    }

    for eid in &outcome.new_event_ids {
        have_events.insert(eid.clone());
    }
    for sid in &outcome.new_summary_ids {
        have_summaries.insert(sid.clone());
    }
    let missing_events: Vec<Value> = room
        .ordered_events()
        .into_iter()
        .filter(|ev| !have_events.contains(&ev.event_id))
        .map(|ev| ev.to_value())
        .collect();
    let mut all_summaries: Vec<&SummaryNode> = room.summaries.values().collect();
    all_summaries.sort_by(|a, b| {
        (a.level, a.hlc_ms, &a.summary_id).cmp(&(b.level, b.hlc_ms, &b.summary_id))
    });
    let missing_summaries: Vec<Value> = all_summaries
        .into_iter()
        .filter(|node| !have_summaries.contains(&node.summary_id))
        .map(|node| node.to_value())
        .collect();

    let resp = json!({
        "accepted_events": outcome.new_event_ids.len(),
        "accepted_summaries": outcome.new_summary_ids.len(),
        "digest": room.digest(),
        "heads": room.heads(),
        "missing_events": missing_events,
        "missing_summaries": missing_summaries,
        "ok": true,
        "rejected": outcome.rejected_details,
        "room_id": room.room_id,
    });
    drop(room);
    send_json(stream, 200, &resp, keep_alive)
}

fn handle_post_events(
    stream: &mut TcpStream,
    state: &ServerState,
    body_val: Value,
    keep_alive: bool,
) -> bool {
    let mut events_in: Vec<Value> = Vec::new();
    let mut summaries_in: Vec<Value> = Vec::new();
    let Some(body_obj) = body_val.as_object() else {
        return send_error_json(
            stream,
            400,
            "body must be a JSON object",
            "invalid_json",
            Some("Wrap payload in a JSON object."),
            None,
            keep_alive,
        );
    };
    if body_obj.contains_key("events") || body_obj.contains_key("summaries") {
        if let Some(ev_val) = body_obj.get("events") {
            let Some(arr) = ev_val.as_array() else {
                return send_error_json(
                    stream,
                    400,
                    "'events' must be a list",
                    "invalid_payload",
                    None,
                    None,
                    keep_alive,
                );
            };
            events_in.extend(arr.iter().cloned());
        }
        if let Some(sum_val) = body_obj.get("summaries") {
            let Some(arr) = sum_val.as_array() else {
                return send_error_json(
                    stream,
                    400,
                    "'summaries' must be a list",
                    "invalid_payload",
                    None,
                    None,
                    keep_alive,
                );
            };
            summaries_in.extend(arr.iter().cloned());
        }
    } else if body_obj.contains_key("summary_id") {
        summaries_in.push(body_val);
    } else if body_obj.contains_key("event_id") {
        events_in.push(body_val);
    } else {
        return send_error_json(
            stream,
            400,
            "expected event_id, summary_id, or events/summaries batch",
            "invalid_payload",
            Some("POST a signed RoomEvent JSON object, a SummaryNode, or {'events': [...], 'summaries': [...]}."),
            None,
            keep_alive,
        );
    }

    let mut room = state.room.write().unwrap_or_else(|e| e.into_inner());
    let outcome =
        match ingest_http_batch_atomic(&mut room, &state.room_path, &events_in, &summaries_in) {
            Ok(o) => o,
            Err(e) => {
                return send_error_json(
                    stream,
                    500,
                    &e.message,
                    &e.code,
                    e.hint.as_deref(),
                    None,
                    keep_alive,
                );
            }
        };

    if !outcome.rejected_details.is_empty()
        && outcome.new_event_ids.is_empty()
        && outcome.new_summary_ids.is_empty()
        && outcome.new_quarantined_ids.is_empty()
    {
        let first = &outcome.rejected_details[0];
        let err_msg = first
            .get("error")
            .and_then(|v| v.as_str())
            .unwrap_or("rejected");
        let code = first
            .get("code")
            .and_then(|v| v.as_str())
            .unwrap_or("rejected");
        let hint = first.get("hint").and_then(|v| v.as_str());
        return send_error_json(
            stream,
            400,
            err_msg,
            code,
            hint,
            Some(&outcome.rejected_details),
            keep_alive,
        );
    }

    let resp = json!({
        "accepted_events": outcome.new_event_ids.len(),
        "accepted_summaries": outcome.new_summary_ids.len(),
        "digest": room.digest(),
        "heads": room.heads(),
        "ok": true,
        "rejected": outcome.rejected_details,
    });
    drop(room);
    send_json(stream, 200, &resp, keep_alive)
}

#[cfg(test)]
mod url_secret_tests {
    use super::{
        check_remote_address, hide_url_secrets, split_git_login, RoomError, BAD_ADDRESS,
    };

    // The same pairs as tests/test_room_invite_secrets.py.
    #[test]
    fn a_url_loses_its_secrets() {
        for (text, public) in [
            (
                "https://u:CANARY@h.example/r.git",
                "https://h.example/r.git",
            ),
            (
                "HTTPS://CANARY@h.example:8/r?x=a@b",
                "HTTPS://h.example:8/r?x=a@b",
            ),
            (
                "http://u:CAN@ARY@h/r",
                "http://h/r",
            ),
            (
                "https://u:CAN ARY@h/r",
                "https://h/r",
            ),
            (
                "ssh://git:CANARY@h/r.git",
                "ssh://git@h/r.git",
            ),
            (
                "ssh://git@h:22/r.git",
                "ssh://git@h:22/r.git",
            ),
            (
                "git@h.example:org/r.git",
                "git@h.example:org/r.git",
            ),
            (
                "alice@box:/srv/rooms",
                "alice@box:/srv/rooms",
            ),
            (
                "/srv/a@b/r.git",
                "/srv/a@b/r.git",
            ),
            (
                "https://h.example/@team/r",
                "https://h.example/@team/r",
            ),
            (
                "fatal: 'https://u:CANARY@h/r' and ftp://u:CANARY@k/x failed",
                "fatal: 'https://h/r' and ftp://u@k/x failed",
            ),
        ] {
            assert_eq!(hide_url_secrets(text), public);
            assert_eq!(RoomError::err(text).message(), public);
            assert_eq!(RoomError::with_code(text, "x").message(), public);
        }
    }

    #[test]
    fn an_address_that_could_hide_a_secret_is_refused() {
        for bad in [
            "https://u:CAN/ARY@host/r.git",
            "ssh://u:CAN/ARY@host/r",
            "https://host/r.git?access_token=CANARY",
            "http://host:1/?token=CANARY",
            "http://u:CAN/ARY@host:1",
            "http://u:CAN#ARY@host:1",
            "https://u:CAN?ARY@host/r.git",
            "https://u:12/CANARY@host/r.git",
            "https://CANARY/x@host/r.git",
            "https://u:CAN@ARY@host/r.git",
            "https://host:CANARY/r.git",
            "x y://u:CANARY@host/r.git",
            "u:CANARY@host:org/r.git",
            "u:CANARY@host:/srv",
        ] {
            let err = check_remote_address(bad).expect_err(bad);
            assert_eq!(err.message(), BAD_ADDRESS);
        }
        for good in [
            "https://u:p%2F%40@host:8443/org/r.git",
            "ssh://git@host:22/r.git",
            "https://[fd7a::1]:8/r.git",
            "file:///srv/a@b/r.git",
            "git@h.example:org/r.git",
            "/srv/none/a:b@c/r.git",
            "alice@box:/srv/a@b",
            "http://127.0.0.1:8097/rooms",
        ] {
            assert!(check_remote_address(good).is_ok(), "{good}");
        }
    }

    #[test]
    fn the_login_leaves_the_address() {
        for (remote, clean, login) in [
            ("https://u:p%2F%40+%25@h.example:8/o/r.git", "https://h.example:8/o/r.git", "WILLOW_GIT_USER=u|WILLOW_GIT_PASSWORD=p/@+%"),
            ("HTTPS://u:a:b%zz@[fd7a::1]/r", "HTTPS://[fd7a::1]/r", "WILLOW_GIT_USER=u|WILLOW_GIT_PASSWORD=a:b%zz"),
            ("https://TOKEN:@h/r", "https://h/r", "WILLOW_GIT_USER=TOKEN|WILLOW_GIT_PASSWORD="),
            ("https://me%40x@h/r", "https://h/r", "GIT_CONFIG_VALUE_0=me@x"),
            ("https://h/r", "https://h/r", ""),
            ("ssh://git:CANARY@h:22/r", "ssh://git@h:22/r", ""),
            ("ssh://git@h/r", "ssh://git@h/r", ""),
            ("git@h:o/r", "git@h:o/r", ""),
            ("file:///srv/a@b/r", "file:///srv/a@b/r", ""),
            ("/srv/a:b@c/r", "/srv/a:b@c/r", ""),
        ] {
            let (got, env) = split_git_login(remote).expect(remote);
            assert_eq!(got, clean);
            let env: Vec<String> = env.iter().map(|(k, v)| format!("{k}={v}")).collect();
            let env = env.join("|");
            assert!(env.ends_with(login), "{remote}: {env}");
            assert_eq!(env.is_empty(), login.is_empty(), "{remote}: {env}");
        }
        let err = split_git_login("https://u:CAN%0AARY@h/r").expect_err("a line break");
        assert_eq!(err.message(), BAD_ADDRESS);
    }
}
