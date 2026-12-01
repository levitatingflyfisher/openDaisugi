//! `opendaisugi/llm_client.py` for the HTTP backend: which wire a model
//! name takes, the URL and credential, the exact request bytes, the reply,
//! and the error texts (rulings LLM-2 to LLM-8, LLM-14). The warden's
//! llm_check and the structured call both use it.

use std::sync::OnceLock;

use super::http;
use crate::warden::py::text::{head, repr};
use crate::warden::pyjson::{dumps, loads_py, Value};
use crate::netproxy;

pub const DEFAULT_MAX_TOKENS: i64 = 8192;
pub const DEFAULT_TIMEOUT: f64 = 600.0;
pub const CUT_TEXT: &str = "The output is incomplete due to a max_tokens length limit.";
pub const NO_KEY_TEXT: &str = "no ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN is set";
/// `llm_client.CONFIG_BASE_ENV`. auto-tend sets it beside OPENAI_API_BASE: the
/// address is a config's, so the environment's key follows the rule for a base
/// URL that the call hands over.
pub const CONFIG_BASE_ENV: &str = "OPENDAISUGI_OPENAI_BASE_FROM_CONFIG";
pub const REASK_TEXT: &str = "Correct your JSON ONLY RESPONSE, based on the following errors:\n";

fn key_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| regex::Regex::new(r"(sk-[a-zA-Z0-9_-]{4})[a-zA-Z0-9_-]{8,}([a-zA-Z0-9_-]{4})").expect("key pattern"))
}

fn userinfo_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| regex::Regex::new(r"://[^/@]*@").expect("userinfo pattern"))
}

fn bearer_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| regex::Regex::new(r"(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}").expect("bearer pattern"))
}

fn query_key_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| {
        regex::Regex::new(r#"(?i)\b((?:api[_-]?key|access[_-]?token|key|token)=)[^&\s"']+"#).expect("query key pattern")
    })
}

/// `llm_client.clean`: key-shaped tokens shortened, URL credentials dropped,
/// Bearer tokens and key=/api_key=/token= values hidden.
pub fn clean(s: &str) -> String {
    let s = userinfo_re().replace_all(s, "://");
    let s = bearer_re().replace_all(&s, "${1}...");
    let s = query_key_re().replace_all(&s, "${1}...");
    key_re().replace_all(&s, "${1}...${2}").into_owned()
}

/// Where one call goes: `kind` is `messages` or `chat`. `held` says which key
/// from the environment the call goes without, and why.
#[derive(Debug, Clone)]
pub struct Wire {
    pub kind: &'static str,
    pub model: String,
    pub url: String,
    pub headers: Vec<(&'static str, String)>,
    pub held: String,
}

fn first(get: &dyn Fn(&str) -> Option<String>, names: &[&str]) -> String {
    for n in names {
        if let Some(v) = get(n) {
            if !v.is_empty() {
                return v;
            }
        }
    }
    String::new()
}

fn or(a: &str, b: &str) -> String {
    if a.is_empty() {
        b.to_string()
    } else {
        a.to_string()
    }
}

/// Scheme, host and port of a base URL, read the same way in every port. An
/// address it does not match (a user name, a backslash, a space) is no host
/// that an environment key may go to.
fn base_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| {
        regex::Regex::new(r"^([Hh][Tt][Tt][Pp][Ss]?)://([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?(?:[/?#]|\z)")
            .expect("base pattern")
    })
}

fn loopback_re() -> &'static regex::Regex {
    static R: OnceLock<regex::Regex> = OnceLock::new();
    R.get_or_init(|| regex::Regex::new(r"^(?:localhost|127(?:\.[0-9]{1,3}){3}|\[::1\])\z").expect("loopback pattern"))
}

/// `llm_client._keyless_host`: the host that a key from the environment must
/// not go to, or "". The key goes to its provider's own host over https. It
/// also goes with a base URL from the same environment, over https or to this
/// machine. A base URL from a profile or a config needs a key named beside it.
fn keyless_host(provider: &str, call_base: &str, env_base: &str) -> String {
    let base = or(call_base, env_base);
    if base.is_empty() {
        return String::new();
    }
    let Some(m) = base_re().captures(&base) else {
        return "that address".into();
    };
    let https = m[1].eq_ignore_ascii_case("https");
    let host = m[2].to_ascii_lowercase();
    let port = m.get(3).map_or("", |p| p.as_str());
    let ok = if call_base.is_empty() {
        https || loopback_re().is_match(&host)
    } else {
        https && host == provider && (port.is_empty() || port == ":443")
    };
    if ok {
        String::new()
    } else {
        format!("{host}{port}")
    }
}

/// `llm_client._env_key`: the first key set among `names`, with its value
/// ("" when it must not go to `host`) and the sentence that says so.
fn env_key(get: &dyn Fn(&str) -> Option<String>, host: &str, names: &[&'static str]) -> (&'static str, String, String) {
    for n in names {
        let Some(v) = get(n).filter(|v| !v.is_empty()) else { continue };
        if host.is_empty() {
            return (n, v, String::new());
        }
        return (n, String::new(), format!("{n} is not sent to {host}: set key_env or api_key for that host"));
    }
    ("", String::new(), String::new())
}

fn join(base: &str, suffix: &str) -> String {
    let base = base.trim_end_matches('/');
    if base.ends_with(suffix) {
        base.to_string()
    } else {
        format!("{base}{suffix}")
    }
}

fn ollama_url(base: &str) -> String {
    let base = base.trim_end_matches('/');
    if base.ends_with("/chat/completions") {
        base.to_string()
    } else if base.ends_with("/v1") {
        format!("{base}/chat/completions")
    } else {
        format!("{base}/v1/chat/completions")
    }
}

/// `llm_client.resolve_wire`. The error is the oracle's text.
pub fn resolve(model: &str, base_url: &str, api_key: &str, get: &dyn Fn(&str) -> Option<String>) -> Result<Wire, String> {
    let mut h: Vec<(&'static str, String)> = vec![
        ("accept", "application/json".into()),
        ("accept-encoding", "identity".into()),
        ("content-type", "application/json".into()),
        ("user-agent", "Mozilla/5.0 (X11; Linux x86_64; rv:160.0) Gecko/20100101 Firefox/160.0".into()),
    ];
    if model.starts_with("anthropic/") || model.starts_with("claude") {
        let env_base = first(get, &["ANTHROPIC_API_BASE", "ANTHROPIC_BASE_URL"]);
        let base = or(base_url, &env_base);
        let url = join(&or(&base, "https://api.anthropic.com"), "/v1/messages");
        h.push(("anthropic-version", "2023-06-01".into()));
        let (key_name, key, held) = if api_key.is_empty() {
            let host = keyless_host("api.anthropic.com", base_url, &env_base);
            env_key(get, &host, &["ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"])
        } else {
            ("ANTHROPIC_API_KEY", api_key.to_string(), String::new())
        };
        if key.is_empty() {
            return Err(clean(&or(&held, NO_KEY_TEXT)));
        }
        if key_name == "ANTHROPIC_API_KEY" {
            h.push(("x-api-key", key));
        } else {
            h.push(("authorization", format!("Bearer {key}")));
        }
        let name = model.strip_prefix("anthropic/").unwrap_or(model);
        return Ok(Wire { kind: "messages", model: name.into(), url, headers: h, held: String::new() });
    }
    if let Some(name) = model.strip_prefix("openai/") {
        let env_base = first(get, &["OPENAI_API_BASE", "OPENAI_BASE_URL"]);
        let from_config = !first(get, &[CONFIG_BASE_ENV]).is_empty();
        let base_url = if from_config && base_url.is_empty() { env_base.as_str() } else { base_url };
        let base = or(base_url, &env_base);
        let url = join(&or(&base, "https://api.openai.com/v1"), "/chat/completions");
        let (_, key, held) = if api_key.is_empty() {
            env_key(get, &keyless_host("api.openai.com", base_url, &env_base), &["OPENAI_API_KEY"])
        } else {
            ("", api_key.to_string(), String::new())
        };
        if !key.is_empty() {
            h.push(("authorization", format!("Bearer {key}")));
        }
        return Ok(Wire { kind: "chat", model: name.into(), url, headers: h, held });
    }
    for prefix in ["ollama/", "ollama_chat/"] {
        if let Some(name) = model.strip_prefix(prefix) {
            let base = or(base_url, &first(get, &["OLLAMA_API_BASE"]));
            if !api_key.is_empty() {
                h.push(("authorization", format!("Bearer {api_key}")));
            }
            let url = ollama_url(&or(&base, "http://localhost:11434"));
            return Ok(Wire { kind: "chat", model: name.into(), url, headers: h, held: String::new() });
        }
    }
    Err(clean(&format!("no model wire for {}: name it anthropic/<model>, openai/<model> or ollama/<model>", repr(model))))
}

/// `llm_client.resolve_timeout` with no timeout from the call.
pub fn timeout(get: &dyn Fn(&str) -> Option<String>) -> f64 {
    if let Some(v) = get("OPENDAISUGI_LLM_TIMEOUT") {
        if let Some(t) = crate::warden::argparse::py_float(&v) {
            if t.is_finite() && t > 0.0 {
                return t;
            }
        }
    }
    DEFAULT_TIMEOUT
}

/// The optional keys of a request. `thinking_budget` > 0 is the Messages
/// wire's {"type": "enabled", "budget_tokens": N}, which also raises the
/// default max_tokens by N; `reasoning_effort` is the chat wire's
/// reasoning_effort, left out when empty.
#[derive(Default)]
pub struct Opts {
    pub max_tokens: Option<i64>,
    pub temperature: Option<i64>,
    pub json_object: bool,
    pub thinking_budget: i64,
    pub reasoning_effort: String,
}

fn js(s: &str) -> String {
    dumps(&Value::Str(s.to_string()), true)
}

fn list(msgs: &[&(String, String)]) -> String {
    let items: Vec<String> =
        msgs.iter().map(|(role, content)| format!("{{\"role\":{},\"content\":{}}}", js(role), js(content))).collect();
    format!("[{}]", items.join(","))
}

/// `llm_client.request_body`: compact JSON, every non-ASCII character
/// escaped.
pub fn body(w: &Wire, msgs: &[(String, String)], o: &Opts) -> String {
    let mut b = format!("{{\"model\":{}", js(&w.model));
    if w.kind == "messages" {
        let system: Vec<&str> = msgs.iter().filter(|(r, _)| r == "system").map(|(_, c)| c.as_str()).collect();
        let rest: Vec<&(String, String)> = msgs.iter().filter(|(r, _)| r != "system").collect();
        b.push_str(&format!(",\"max_tokens\":{}", o.max_tokens.unwrap_or(DEFAULT_MAX_TOKENS + o.thinking_budget.max(0))));
        if !system.is_empty() {
            b.push_str(&format!(",\"system\":{}", js(&system.join("\n\n"))));
        }
        b.push_str(&format!(",\"messages\":{}", list(&rest)));
        if let Some(t) = o.temperature {
            b.push_str(&format!(",\"temperature\":{t}"));
        }
        if o.thinking_budget > 0 {
            b.push_str(&format!(",\"thinking\":{{\"type\":\"enabled\",\"budget_tokens\":{}}}", o.thinking_budget));
        }
    } else {
        let all: Vec<&(String, String)> = msgs.iter().collect();
        b.push_str(&format!(",\"messages\":{}", list(&all)));
        if let Some(n) = o.max_tokens {
            b.push_str(&format!(",\"max_tokens\":{n}"));
        }
        if let Some(t) = o.temperature {
            b.push_str(&format!(",\"temperature\":{t}"));
        }
        if o.json_object {
            b.push_str(",\"response_format\":{\"type\":\"json_object\"}");
        }
        if !o.reasoning_effort.is_empty() {
            b.push_str(&format!(",\"reasoning_effort\":{}", js(&o.reasoning_effort)));
        }
    }
    b.push('}');
    b
}

/// `llm_client.Reply`.
pub struct Reply {
    pub text: String,
    pub cut: bool,
    /// The tokens the server reports: input plus output on the Messages
    /// wire, total_tokens on the chat wire; None when it reports none.
    pub tokens: Option<i64>,
    /// `Reply.input_tokens` and `output_tokens`: input_tokens and
    /// output_tokens on the Messages wire, prompt_tokens and
    /// completion_tokens on the chat wire.
    pub input_tokens: Option<i64>,
    pub output_tokens: Option<i64>,
}

/// `llm_client._int`: an int that is not a bool, else None.
fn usage_int(usage: &Value, key: &str) -> Option<i64> {
    match usage {
        Value::Obj(o) => match o.value(key) {
            Value::Int(t) => t.parse::<i64>().ok(),
            _ => None,
        },
        _ => None,
    }
}

fn unreadable(text: &str) -> String {
    clean(&format!("the model reply could not be read: {}", head(&clean(text), 200)))
}

/// `llm_client.read_reply`. The error is the oracle's text.
pub fn read_reply(w: &Wire, status: u16, text: &str) -> Result<Reply, String> {
    if !(200..=299).contains(&status) {
        let why = match status {
            401 | 403 if !w.held.is_empty() => format!(" ({})", w.held),
            _ => String::new(),
        };
        return Err(clean(&format!("the model server answered HTTP {status}{why}: {}", head(&clean(text), 500))));
    }
    let o = match loads_py(text, 900) {
        Ok(Value::Obj(o)) => o,
        _ => return Err(unreadable(text)),
    };
    let s = |v: &Value, want: &str| matches!(v, Value::Str(x) if x == want);
    if w.kind == "messages" {
        let Value::List(blocks) = o.value("content") else {
            return Err(unreadable(text));
        };
        let mut parts = String::new();
        for bl in blocks {
            if let Value::Obj(b) = bl {
                if s(b.value("type"), "text") {
                    if let Value::Str(t) = b.value("text") {
                        parts.push_str(t);
                    }
                }
            }
        }
        let usage = o.value("usage");
        let tokens = match (usage_int(usage, "input_tokens"), usage_int(usage, "output_tokens")) {
            (Some(i), Some(out)) => Some(i.wrapping_add(out)),
            _ => None,
        };
        return Ok(Reply {
            text: parts,
            cut: s(o.value("stop_reason"), "max_tokens"),
            tokens,
            input_tokens: usage_int(usage, "input_tokens"),
            output_tokens: usage_int(usage, "output_tokens"),
        });
    }
    let Value::List(choices) = o.value("choices") else {
        return Err(unreadable(text));
    };
    let Some(Value::Obj(ch)) = choices.first() else {
        return Err(unreadable(text));
    };
    let Value::Obj(msg) = ch.value("message") else {
        return Err(unreadable(text));
    };
    let content = match msg.get("content") {
        None | Some(Value::Null) => String::new(),
        Some(Value::Str(t)) => t.clone(),
        Some(_) => return Err(unreadable(text)),
    };
    let usage = o.value("usage");
    Ok(Reply {
        text: content,
        cut: s(ch.value("finish_reason"), "length"),
        tokens: usage_int(usage, "total_tokens"),
        input_tokens: usage_int(usage, "prompt_tokens"),
        output_tokens: usage_int(usage, "completion_tokens"),
    })
}

/// Why a POST did not come back with a reply.
pub enum PostErr {
    /// The oracle's text.
    Model(String),
    /// A call this binary does not make the oracle's way.
    Unported(String),
}

/// One POST as httpx sends it: the proxies the environment names, no
/// redirect followed. The status and the body decoded as UTF-8 with
/// replacement.
pub fn post(w: &Wire, body: &[u8], timeout: f64, proxies: &netproxy::Httpx) -> Result<(u16, String), PostErr> {
    let headers: Vec<(&str, String)> = w.headers.iter().map(|(k, v)| (*k, v.clone())).collect();
    let m = |s: String| PostErr::Model(clean(&s));
    match http::post(&w.url, &headers, body, timeout, proxies) {
        Ok(a) => match a.encoding {
            Some(e) if !e.eq_ignore_ascii_case("identity") => Err(PostErr::Unported(format!("a reply with content-encoding {e}"))),
            _ => Ok((a.status, a.text)),
        },
        Err(http::Fail::Timeout) => Err(m(format!("the model call to {} timed out", w.url))),
        Err(http::Fail::Proxy(code, reason)) => Err(m(format!("the proxy refused the model call: {code} {reason}"))),
        Err(http::Fail::Fails(t)) => Err(m(format!("the model call could not start: {t}"))),
        // httpx.InvalidURL is not an error post() catches: it reaches the
        // caller as it is.
        Err(http::Fail::Invalid(t)) => Err(m(t)),
        Err(http::Fail::Unported(why)) => Err(PostErr::Unported(why)),
        Err(http::Fail::Other(_) | http::Fail::Refused | http::Fail::Write(_)) => {
            Err(m(format!("could not reach the model server at {}", w.url)))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::HashMap;

    fn env(pairs: &[(&str, &str)]) -> impl Fn(&str) -> Option<String> {
        let m: HashMap<String, String> = pairs.iter().map(|(k, v)| (k.to_string(), v.to_string())).collect();
        move |k: &str| m.get(k).cloned()
    }

    /// The same bytes as tests/test_llm.py::test_request_bodies_are_compact_ascii_json.
    /// The table of tests/test_llm_env_keys.py (ruling LLM-4).
    #[test]
    fn env_key_hosts() {
        let rows = [
            ("", "", ""),
            ("https://api.openai.com/v1", "", ""),
            ("HTTPS://API.OpenAI.com:443", "", ""),
            ("https://gw.example/v1", "", "gw.example"),
            ("https://gw.example:8443/v1", "", "gw.example:8443"),
            ("https://gw.example/v1", "https://gw.example/v1", "gw.example"),
            ("http://127.0.0.1:8080/v1", "", "127.0.0.1:8080"),
            ("http://api.openai.com/v1", "", "api.openai.com"),
            ("https://api.openai.com:8443/v1", "", "api.openai.com:8443"),
            ("https://api.openai.com.evil.example/v1", "", "api.openai.com.evil.example"),
            ("https://evil-api.openai.com/v1", "", "evil-api.openai.com"),
            ("https://api.openai.com./v1", "", "api.openai.com."),
            ("https://api.openai.com@evil.example/v1", "", "that address"),
            ("https://api.openai.com\\@evil.example/v1", "", "that address"),
            (" https://api.openai.com/v1", "", "that address"),
            ("https://api.openai.com\n", "", "that address"),
            ("", "https://gw.example/v1", ""),
            ("", "http://localhost:8080/v1", ""),
            ("", "http://127.0.0.1:8080", ""),
            ("", "http://[::1]:8080/v1", ""),
            ("", "http://gw.example/v1", "gw.example"),
            ("", "http://localhost.evil.example/v1", "localhost.evil.example"),
            ("", "http://127.0.0.1.evil.example/v1", "127.0.0.1.evil.example"),
            ("", "https://me@gw.example/v1", "that address"),
            ("", "gw.example/v1", "that address"),
        ];
        let header = |w: &Wire, n: &str| w.headers.iter().find(|(k, _)| *k == n).map(|(_, v)| v.clone());
        for (wire, prefix, host, name, value) in [
            ("openai", "OPENAI", "api.openai.com", "authorization", "Bearer o-key"),
            ("anthropic", "ANTHROPIC", "api.anthropic.com", "x-api-key", "a-key"),
        ] {
            let swap = |t: &str| t.replace("api.openai.com", host).replace("API.OpenAI.com", &host.to_uppercase());
            for (call, base, held) in rows {
                let (call, base, held) = (swap(call), swap(base), swap(held));
                for suffix in ["_API_BASE", "_BASE_URL"] {
                    let base_name = format!("{prefix}{suffix}");
                    let get = |n: &str| match n {
                        "OPENAI_API_KEY" => Some("o-key".to_string()),
                        "ANTHROPIC_API_KEY" => Some("a-key".to_string()),
                        n if n == base_name => Some(base.clone()),
                        _ => None,
                    };
                    let said = match held.as_str() {
                        "" => String::new(),
                        h => format!("{prefix}_API_KEY is not sent to {h}: set key_env or api_key for that host"),
                    };
                    let model = format!("{wire}/m");
                    match resolve(&model, &call, "", &get) {
                        Err(e) => assert!(wire == "anthropic" && !held.is_empty() && e == said, "{call} {base}: {e}"),
                        Ok(w) => {
                            assert!(wire == "openai" || held.is_empty(), "{call} {base}");
                            assert_eq!(header(&w, name), held.is_empty().then(|| value.to_string()), "{call} {base}");
                            assert_eq!(w.held, said);
                        }
                    }
                    let w = resolve(&model, &call, "named", &get).unwrap();
                    assert!(header(&w, name).unwrap().contains("named") && w.held.is_empty());
                }
            }
        }
        let token = |n: &str| (n == "ANTHROPIC_AUTH_TOKEN").then(|| "t".to_string());
        let e = resolve("claude-x", "https://gw.example", "", &token).unwrap_err();
        assert!(e.starts_with("ANTHROPIC_AUTH_TOKEN is not sent to gw.example: "), "{e}");
        let pinned = |n: &str| match n {
            "OPENAI_API_KEY" => Some("o".to_string()),
            "OPENAI_API_BASE" => Some("https://box.example/v1".to_string()),
            CONFIG_BASE_ENV => Some("1".to_string()),
            _ => None,
        };
        let w = resolve("openai/m", "", "", &pinned).unwrap();
        assert_eq!(header(&w, "authorization"), None);
        assert!(w.held.starts_with("OPENAI_API_KEY is not sent to box.example: "), "{}", w.held);
        let key = |n: &str| (n == "OPENAI_API_KEY").then(|| "o".to_string());
        let w = resolve("openai/m", "https://gw.example/v1", "", &key).unwrap();
        let refused = read_reply(&w, 401, "no").err().unwrap();
        assert_eq!(refused, "the model server answered HTTP 401 (OPENAI_API_KEY is not sent to gw.example: set key_env or api_key for that host): no");
        assert_eq!(read_reply(&w, 500, "no").err().unwrap(), "the model server answered HTTP 500: no");
    }

    #[test]
    fn the_request_bodies() {
        let w = resolve("anthropic/m", "", "", &env(&[("ANTHROPIC_API_KEY", "k")])).unwrap();
        let msgs = vec![("system".to_string(), "S é".to_string()), ("user".to_string(), "U 😀".to_string())];
        assert_eq!(
            body(&w, &msgs, &Opts { max_tokens: Some(200), temperature: Some(0), json_object: false, ..Default::default() }),
            r#"{"model":"m","max_tokens":200,"system":"S \u00e9","messages":[{"role":"user","content":"U \ud83d\ude00"}],"temperature":0}"#
        );
        let c = resolve("ollama/m", "", "", &env(&[])).unwrap();
        assert_eq!(
            body(&c, &msgs, &Opts { max_tokens: None, temperature: None, json_object: true, ..Default::default() }),
            r#"{"model":"m","messages":[{"role":"system","content":"S \u00e9"},{"role":"user","content":"U \ud83d\ude00"}],"response_format":{"type":"json_object"}}"#
        );
    }

    /// The same URLs as tests/test_llm.py::test_urls.
    #[test]
    fn the_urls() {
        for (model, base, url) in [
            ("anthropic/m", "", "https://api.anthropic.com/v1/messages"),
            ("anthropic/m", "http://h:1/", "http://h:1/v1/messages"),
            ("anthropic/m", "http://h:1/v1/messages/", "http://h:1/v1/messages"),
            ("anthropic/m", "http://h:1/V1/MESSAGES", "http://h:1/V1/MESSAGES/v1/messages"),
            ("openai/m", "", "https://api.openai.com/v1/chat/completions"),
            ("openai/m", "http://h:8080/v1", "http://h:8080/v1/chat/completions"),
            ("openai/m", "http://h:8080/v1/chat/completions", "http://h:8080/v1/chat/completions"),
            ("ollama/m", "", "http://localhost:11434/v1/chat/completions"),
            ("ollama/m", "http://h:11434/", "http://h:11434/v1/chat/completions"),
            ("ollama/m", "http://h:11434/v1", "http://h:11434/v1/chat/completions"),
        ] {
            assert_eq!(resolve(model, base, "k", &env(&[])).unwrap().url, url);
        }
        assert_eq!(
            resolve("gpt-4o", "", "", &env(&[])).unwrap_err(),
            "no model wire for 'gpt-4o': name it anthropic/<model>, openai/<model> or ollama/<model>"
        );
        assert_eq!(resolve("anthropic/m", "", "", &env(&[("ANTHROPIC_API_KEY", "")])).unwrap_err(), NO_KEY_TEXT);
    }

    #[test]
    fn clean_and_timeout() {
        assert_eq!(clean("at http://u:secret@h:1/x key sk-abcdefghijklmnopqrstuvwxyz0123"), "at http://h:1/x key sk-abcd...0123");
        for (v, want) in [(" 1.5 ", 1.5), ("0", 600.0), ("-1", 600.0), ("nan", 600.0), ("inf", 600.0), ("x", 600.0)] {
            assert_eq!(timeout(&env(&[("OPENDAISUGI_LLM_TIMEOUT", v)])), want, "{v}");
        }
    }

    /// A key that straddles the 500-character cut of a failed reply is
    /// cleaned before the cut, not after.
    #[test]
    fn a_key_across_the_cut_is_not_leaked() {
        let key = "sk-ABCDMIDDLEPART1234WXYZ";
        let c = resolve("ollama/m", "", "", &env(&[])).unwrap();
        let body = format!("{}{key}tail", "x".repeat(492));
        let e = read_reply(&c, 500, &body).err().unwrap();
        assert!(!e.contains("sk-ABCDM") && !e.contains("MIDDLE"), "{e}");
        let e = read_reply(&c, 200, &format!("{}{key}", "y".repeat(192))).err().unwrap();
        assert!(!e.contains("sk-ABCDM") && !e.contains("MIDDLE"), "{e}");
    }

    #[test]
    fn clean_hides_bearer_and_key_parameters() {
        let got = clean(
            "Authorization: Bearer abcdef0123456789tokenvalue and http://h/v1/models?api_key=SECRETVALUE123&x=1 \
             and ?key=OTHERSECRET99 and token=zzzzzzzz",
        );
        for leak in ["abcdef0123456789tokenvalue", "SECRETVALUE123", "OTHERSECRET99", "zzzzzzzz"] {
            assert!(!got.contains(leak), "{leak} leaked in {got}");
        }
        assert!(got.contains("Bearer ...") && got.contains("x=1"), "{got}");
    }

    #[test]
    fn replies() {
        let c = resolve("ollama/m", "", "", &env(&[])).unwrap();
        let r = read_reply(&c, 200, r#"{"choices":[{"message":{"content":null},"finish_reason":"length"}]}"#).ok().unwrap();
        assert!(r.text.is_empty() && r.cut);
        assert_eq!(read_reply(&c, 404, r#"{"error": "x"}"#).err().unwrap(), r#"the model server answered HTTP 404: {"error": "x"}"#);
        assert_eq!(read_reply(&c, 200, r#"{"choices": []}"#).err().unwrap(), r#"the model reply could not be read: {"choices": []}"#);
    }
}
