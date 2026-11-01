//! `router_asgi.make_router_app`: the proxy itself, on a small HTTP/1.1
//! server with a thread for each connection.
//!
//! A request body is routed as the oracle routes it and sent upstream; the
//! answer comes back with the upstream's headers less the hop-by-hop ones.
//! A buffered answer is read whole, then sent; a stream passes through as
//! it arrives, each read written out at once. The upstream call is never
//! tied to the client connection: a client that goes away does not stop
//! the turn, which is read to its end and journaled.

use std::io::{self, Read, Write};
use std::net::{Shutdown, TcpStream};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use super::http::{self, decoded};
use super::model::{self, Choice};
use super::pipeline::{now_ns, prepare_bytes_with, record, stream_flag, Router, Prepared, MODE_MODEL, MODE_RULES};
use super::pyops::{latin1, loads_bytes, Raise};
use super::route::estimate_prefix_tokens;
use super::sniff::{normalize_openai_usage, Sniffer};
use crate::warden::py::text;
use crate::warden::pyjson::{self, Object, Value};

/// The header Switchyard names the served target in.
pub const SELECTED_MODEL_HEADER: &str = "x-model-router-selected-model";
const COUNT_TOKENS_PATH: &str = "/v1/messages/count_tokens";

/// Hop-by-hop and framing headers, never forwarded.
const DROP_REQUEST: &[&str] =
    &["host", "content-length", "connection", "keep-alive", "transfer-encoding", "upgrade", "te", "trailers", "proxy-connection"];
const DROP_RESPONSE: &[&str] = &[
    "content-length",
    "connection",
    "keep-alive",
    "transfer-encoding",
    "upgrade",
    "te",
    "trailers",
    "proxy-connection",
    "content-encoding",
];

pub type Shared = Arc<Mutex<Router>>;

/// `ConfigReloader`: the Anthropic wire's router, rebuilt from config.yaml
/// when the file changes (checked at most every two seconds, on a
/// request), on SIGHUP and on POST /_reload.
pub struct Reloader {
    pub path: String,
    pub rebuild: Box<dyn Fn() -> Option<Router> + Send + Sync>,
    pub min_interval: Duration,
    st: Mutex<ReloadState>,
}

#[derive(Default)]
struct ReloadState {
    built: Option<Shared>,
    mtime: Option<i128>,
    failed_mtime: Option<i128>,
    checked_at: Option<Instant>,
}

impl Reloader {
    pub fn new(path: String, rebuild: Box<dyn Fn() -> Option<Router> + Send + Sync>, min_interval: Duration) -> Reloader {
        Reloader { path, rebuild, min_interval, st: Mutex::new(ReloadState::default()) }
    }

    fn stat_mtime(&self) -> i128 {
        std::fs::metadata(&self.path)
            .and_then(|m| m.modified())
            .ok()
            .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
            .map(|d| d.as_nanos() as i128)
            .unwrap_or(0)
    }

    fn load(&self, st: &mut ReloadState) -> bool {
        let m = self.stat_mtime();
        if st.built.is_some() && (st.mtime == Some(m) || st.failed_mtime == Some(m)) {
            return false;
        }
        match (self.rebuild)() {
            None => {
                st.failed_mtime = Some(m);
                false
            }
            Some(g) => {
                st.built = Some(Arc::new(Mutex::new(g)));
                st.mtime = Some(m);
                st.failed_mtime = None;
                true
            }
        }
    }

    /// `ConfigReloader.current()`.
    pub fn current(&self) -> Option<Shared> {
        let Ok(mut st) = self.st.lock() else { return None };
        let due = st.checked_at.is_none_or(|t| t.elapsed() >= self.min_interval);
        if st.built.is_none() || due {
            st.checked_at = Some(Instant::now());
            self.load(&mut st);
        }
        st.built.clone()
    }

    /// `ConfigReloader.reload()`: true when it rebuilt.
    pub fn reload(&self) -> bool {
        let Ok(mut st) = self.st.lock() else { return false };
        st.checked_at = Some(Instant::now());
        st.mtime = None;
        st.failed_mtime = None;
        self.load(&mut st)
    }
}

/// The router app.
pub struct Server {
    /// Serves the Anthropic wire when the reloader holds nothing.
    pub anthropic: Shared,
    pub reloader: Option<Arc<Reloader>>,
    /// Routes the OpenAI wire; None passes that wire through unrouted and
    /// unmetered.
    pub openai: Option<Shared>,
    pub upstream_base: String,
    pub openai_base: String,
    pub upstream_kind: String,
}

/// `is_openai_wire`.
pub fn is_openai_wire(path: &str) -> bool {
    path.trim_end_matches('/').ends_with("/chat/completions")
}

/// One request as the server read it.
pub struct Request {
    pub method: String,
    pub path: String,
    pub query: String,
    pub headers: Vec<(String, Vec<u8>)>,
    pub body: Vec<u8>,
    pub peer: String,
}

/// What the app writes back.
pub struct Out<'a> {
    s: &'a mut TcpStream,
    /// The client went away: nothing more is written, the turn goes on.
    gone: bool,
    started: bool,
    chunked: bool,
    pub close: bool,
}

fn reason(status: u16) -> &'static str {
    match status {
        200 => "OK",
        201 => "Created",
        204 => "No Content",
        301 => "Moved Permanently",
        302 => "Found",
        304 => "Not Modified",
        307 => "Temporary Redirect",
        400 => "Bad Request",
        401 => "Unauthorized",
        403 => "Forbidden",
        404 => "Not Found",
        405 => "Method Not Allowed",
        413 => "Request Entity Too Large",
        429 => "Too Many Requests",
        500 => "Internal Server Error",
        502 => "Bad Router",
        503 => "Service Unavailable",
        529 => "Site is overloaded",
        _ => "",
    }
}

impl Out<'_> {
    fn raw(&mut self, b: &[u8]) {
        if !self.gone && self.s.write_all(b).is_err() {
            self.gone = true;
        }
    }

    fn head(&mut self, status: u16, headers: &[(String, Vec<u8>)], length: Option<usize>) {
        let mut b = format!("HTTP/1.1 {status} {}\r\n", reason(status)).into_bytes();
        for (k, v) in headers {
            b.extend_from_slice(k.as_bytes());
            b.extend_from_slice(b": ");
            b.extend_from_slice(v);
            b.extend_from_slice(b"\r\n");
        }
        match length {
            Some(n) => b.extend_from_slice(format!("content-length: {n}\r\n").as_bytes()),
            None => b.extend_from_slice(b"transfer-encoding: chunked\r\n"),
        }
        if self.close {
            b.extend_from_slice(b"connection: close\r\n");
        }
        b.extend_from_slice(b"\r\n");
        self.started = true;
        self.chunked = length.is_none();
        self.raw(&b);
    }

    /// A whole answer in one write.
    fn whole(&mut self, status: u16, headers: &[(String, Vec<u8>)], body: &[u8]) {
        let mut b = format!("HTTP/1.1 {status} {}\r\n", reason(status)).into_bytes();
        for (k, v) in headers {
            b.extend_from_slice(k.as_bytes());
            b.extend_from_slice(b": ");
            b.extend_from_slice(v);
            b.extend_from_slice(b"\r\n");
        }
        b.extend_from_slice(format!("content-length: {}\r\n", body.len()).as_bytes());
        if self.close {
            b.extend_from_slice(b"connection: close\r\n");
        }
        b.extend_from_slice(b"\r\n");
        b.extend_from_slice(body);
        self.started = true;
        self.raw(&b);
    }

    fn chunk(&mut self, data: &[u8]) {
        if data.is_empty() {
            return;
        }
        let mut b = format!("{:x}\r\n", data.len()).into_bytes();
        b.extend_from_slice(data);
        b.extend_from_slice(b"\r\n");
        self.raw(&b);
    }

    fn end(&mut self) {
        if self.chunked {
            self.raw(b"0\r\n\r\n");
        }
    }

    /// Drops the connection mid answer, as the server does when the app
    /// raises after the answer started.
    fn abort(&mut self) {
        self.close = true;
        self.gone = true;
        let _ = self.s.shutdown(Shutdown::Both);
    }
}

fn send_json(out: &mut Out, status: u16, payload: &Object) {
    let body = pyjson::dumps(&Value::Obj(payload.clone()), true);
    out.whole(status, &[("content-type".into(), b"application/json".to_vec())], body.as_bytes());
}

fn err_obj(msg: &str) -> Object {
    let mut o = Object::new();
    o.set("error", msg);
    o
}

/// The server's answer when the app raised before the answer started.
fn internal_error(out: &mut Out) {
    out.close = true;
    out.whole(500, &[("content-type".into(), b"text/plain; charset=utf-8".to_vec())], b"Internal Server Error");
}

/// The loopback check the oracle makes on the client's host.
/// `is_loopback_url`: the URL's literal host is on this machine,
/// 127.0.0.0/8, ::1 (or ::ffff:127.x.y.z), or localhost. No name is looked
/// up.
pub fn is_loopback_url(url: &str) -> bool {
    let Some(host) = crate::spawn::host_of(url) else { return false };
    if host == "localhost" {
        return true;
    }
    match host.parse::<std::net::IpAddr>() {
        Ok(std::net::IpAddr::V4(v4)) => v4.is_loopback(),
        Ok(std::net::IpAddr::V6(v6)) => v6.is_loopback() || v6.to_ipv4_mapped().is_some_and(|m| m.is_loopback()),
        Err(_) => false,
    }
}

fn is_loopback(peer: &str) -> bool {
    peer == "127.0.0.1" || peer == "::1" || peer == "localhost"
}

fn forward_headers(r: &Request) -> Vec<(String, Vec<u8>)> {
    let mut h: Vec<(String, Vec<u8>)> = vec![];
    for (k, v) in &r.headers {
        let lk = k.to_ascii_lowercase();
        if DROP_REQUEST.contains(&lk.as_str()) {
            continue;
        }
        h.push((lk, v.clone()));
    }
    // httpx's own defaults, where the client sent none.
    for (k, v) in [("accept", "*/*"), ("accept-encoding", "gzip, deflate"), ("user-agent", "Mozilla/5.0 (X11; Linux x86_64; rv:160.0) Gecko/20100101 Firefox/160.0")] {
        if !h.iter().any(|(n, _)| n == k) {
            h.push((k.into(), v.as_bytes().to_vec()));
        }
    }
    h
}

/// The upstream's headers less the hop-by-hop ones, each name once with
/// its values joined by ", ", as httpx lists them.
fn response_headers(hs: &[(String, Vec<u8>)]) -> Vec<(String, Vec<u8>)> {
    let mut out: Vec<(String, Vec<u8>)> = vec![];
    for (k, v) in hs {
        let lk = k.to_ascii_lowercase();
        if DROP_RESPONSE.contains(&lk.as_str()) {
            continue;
        }
        match out.iter_mut().find(|(n, _)| *n == lk) {
            Some((_, have)) => {
                have.extend_from_slice(b", ");
                have.extend_from_slice(v);
            }
            None => out.push((lk, v.clone())),
        }
    }
    out
}

fn values_of<'a>(hs: &'a [(String, Vec<u8>)], name: &str) -> Vec<&'a [u8]> {
    hs.iter().filter(|(k, _)| k.eq_ignore_ascii_case(name)).map(|(_, v)| v.as_slice()).collect()
}

/// `_served_target`: the header (its values joined) and the body's model
/// must both be present and agree.
fn served_target(header: &[&[u8]], body_model: Option<&str>) -> Option<String> {
    if header.is_empty() {
        return None;
    }
    let model = body_model?;
    let h = latin1(&header.join(&b", "[..]));
    if h.is_empty() || model.is_empty() {
        return None;
    }
    let h = text::strip(&h).to_string();
    (h == text::strip(model)).then_some(h)
}

/// `_extract_buffered_text`.
fn buffered_text(o: &Object) -> String {
    let content = match o.get("content") {
        None => return String::new(),
        Some(Value::List(l)) => l,
        Some(_) => return String::new(),
    };
    let mut b = String::new();
    for block in content {
        let Value::Obj(bo) = block else { continue };
        if !super::pyops::eq_str(bo.get("type"), "text") {
            continue;
        }
        match bo.get("text") {
            None => {}
            Some(Value::Str(t)) => b.push_str(t),
            Some(_) => return String::new(),
        }
    }
    b
}

/// `extract_openai_text`.
fn openai_text(o: &Object) -> String {
    let Some(choices) = o.get("choices").filter(|c| c.truthy()) else { return String::new() };
    let Value::List(c) = choices else { return String::new() };
    let Value::Obj(first) = &c[0] else { return String::new() };
    let empty = Value::Obj(Object::new());
    let msg = first.get("message").filter(|m| m.truthy()).unwrap_or(&empty);
    let Value::Obj(mo) = msg else { return String::new() };
    match mo.get("content") {
        Some(Value::Str(t)) => t.clone(),
        _ => String::new(),
    }
}

fn anthropic_error(msg: &str) -> Object {
    let mut inner = Object::new();
    inner.set("type", "invalid_request_error");
    inner.set("message", msg);
    let mut o = Object::new();
    o.set("type", "error");
    o.set("error", Value::Obj(inner));
    o
}

/// Takes the pane prefix off a path: the floor, the pane and the path
/// without the prefix. A coppice pane's base URL is
/// <router>/pane/<floor>/<pane>, with the floor 16 lower-case hex digits
/// and the pane w<n>:p<n>. A path with no well-formed prefix comes back
/// unchanged with an empty floor and pane.
pub fn split_pane_path(path: &str) -> (String, String, String) {
    fn digits(s: &str) -> bool {
        (1..=9).contains(&s.len()) && s.bytes().all(|c| c.is_ascii_digit())
    }
    let none = || (String::new(), String::new(), path.to_string());
    let Some(rest) = path.strip_prefix("/pane/") else { return none() };
    let Some((floor, rest)) = rest.split_once('/') else { return none() };
    if floor.len() != 16 || !floor.bytes().all(|c| c.is_ascii_digit() || (b'a'..=b'f').contains(&c)) {
        return none();
    }
    let (pane, tail) = match rest.find('/') {
        Some(i) => (&rest[..i], &rest[i..]),
        None => (rest, ""),
    };
    let ok = pane
        .strip_prefix('w')
        .and_then(|r| r.split_once(":p"))
        .is_some_and(|(w, p)| digits(w) && digits(p));
    if !ok {
        return none();
    }
    let tail = if tail.is_empty() { "/" } else { tail };
    (floor.to_string(), pane.to_string(), tail.to_string())
}

impl Server {
    /// The ASGI app for one request.
    pub fn serve(&self, r: &Request, out: &mut Out) {
        let (floor, pane, path) = split_pane_path(&r.path);
        if path == "/_reload" {
            match &self.reloader {
                None => send_json(out, 404, &err_obj("no reloader configured")),
                Some(_) if !r.method.eq_ignore_ascii_case("POST") => send_json(out, 405, &err_obj("reload accepts POST")),
                Some(_) if !is_loopback(&r.peer) => send_json(out, 403, &err_obj("reload is loopback only")),
                Some(rl) => {
                    let mut o = Object::new();
                    o.set("reloaded", rl.reload());
                    send_json(out, 200, &o);
                }
            }
            return;
        }
        if path == "/_caps" {
            if !r.method.eq_ignore_ascii_case("GET") {
                send_json(out, 405, &err_obj("caps accepts GET"));
            } else if !is_loopback(&r.peer) {
                send_json(out, 403, &err_obj("caps is loopback only"));
            } else {
                let mut o = Object::new();
                o.set("pane_prefix", true);
                send_json(out, 200, &o);
            }
            return;
        }
        let openai = is_openai_wire(&path);
        let gw: Option<Shared> = if openai {
            self.openai.clone()
        } else {
            let mut g = Some(self.anthropic.clone());
            if let Some(rl) = &self.reloader {
                if let Some(cur) = rl.current() {
                    g = Some(cur);
                }
            }
            g
        };
        let count_tokens = path.trim_end_matches('/') == COUNT_TOKENS_PATH;
        if !openai && self.upstream_kind != "anthropic" && count_tokens {
            count_tokens_locally(out, &r.body);
            return;
        }
        let base = if openai { &self.openai_base } else { &self.upstream_base };
        let mut url = format!("{}{}", base.trim_end_matches('/'), path);
        if !r.query.is_empty() {
            url.push('?');
            url.push_str(&r.query);
        }
        let headers = forward_headers(r);
        let mut choice: Option<Choice> = None;
        if let Some(g) = &gw {
            let req = match g.lock() {
                Ok(g) if !openai && g.routing_mode == MODE_MODEL && !count_tokens => {
                    loads_bytes(&r.body).ok().and_then(|v| g.pick_request(&v))
                }
                _ => None,
            };
            if let Some((request, cands)) = req {
                let name = model::ask(&url, &headers, &request).map(|t| (model::parse_pick(Some(&t), &cands), true));
                choice = Some(match name {
                    None => Choice { name: String::new(), why: "the router model call failed".into() },
                    Some((None, _)) => {
                        Choice { name: String::new(), why: "the router model named a model that is not allowed".into() }
                    }
                    Some((Some(n), _)) => Choice { name: n, why: String::new() },
                });
            }
        }
        let (outbound, prepared, stream) = match &gw {
            // Prepare from a clone: the embedder and the outcome table must not hold the lock.
            Some(g) => match g.lock().map(|g| g.clone()) {
                Ok(g) => prepare_bytes_with(&g, &r.body, choice.as_ref()),
                Err(_) => (r.body.clone(), None, false),
            },
            None => (r.body.clone(), None, stream_flag(&r.body)),
        };
        let mut prepared = prepared;
        if let Some(p) = prepared.as_mut() {
            if !pane.is_empty() {
                p.pane = pane.clone();
                p.floor = floor.clone();
            }
            if is_loopback_url(&url) {
                p.local_upstream = true;
            }
        }
        let mut rec = prepared.clone();
        if let Some(g) = &gw {
            if count_tokens && g.lock().map(|g| g.routing_mode != MODE_RULES).unwrap_or(true) {
                rec = None;
            }
        }
        let mut attempts: Vec<(&[u8], bool)> = vec![(&outbound, false)];
        if prepared.as_ref().is_some_and(|p| p.decision.downgraded) {
            attempts.push((&r.body, true));
        }
        let n = attempts.len();
        for (i, (body, original)) in attempts.into_iter().enumerate() {
            let last = i == n - 1;
            let resp = match http::post(&url, &headers, body) {
                Ok(resp) => resp,
                Err(_) => {
                    internal_error(out);
                    return;
                }
            };
            if resp.status >= 400 && !last {
                // The answer is dropped with its connection.
                continue;
            }
            if stream {
                self.relay_stream(out, resp, gw.as_ref(), rec.as_ref(), original, openai, &url, &headers);
            } else {
                self.relay_buffered(out, resp, gw.as_ref(), rec.as_ref(), original, openai, &url, &headers);
            }
            return;
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn relay_buffered(&self, out: &mut Out, resp: http::Response, gw: Option<&Shared>, p: Option<&Prepared>, original: bool, openai: bool, url: &str, headers: &[(String, Vec<u8>)]) {
        let (status, hs, mut rd) = decoded(resp);
        let mut content = vec![];
        if rd.read_to_end(&mut content).is_err() {
            internal_error(out);
            return;
        }
        out.whole(status, &response_headers(&hs), &content);
        let mut usage = Value::Obj(Object::new());
        let mut answer = String::new();
        let mut body_model: Option<String> = None;
        let mut refused = false;
        let mut stop = String::new();
        match loads_bytes(&content) {
            // resp.json() raised RecursionError after the answer was sent:
            // the turn is not journaled.
            Err(Raise::TooDeep) => return,
            Ok(Value::Obj(o)) => {
                if openai {
                    usage = Value::Obj(normalize_openai_usage(o.get("usage")));
                    answer = openai_text(&o);
                    if let Some(Value::List(cs)) = o.get("choices") {
                        if let Some(Value::Obj(c0)) = cs.first() {
                            stop = super::sniff::openai_stop(c0.get("finish_reason"));
                        }
                    }
                } else {
                    let u = o.get("usage").cloned().unwrap_or_else(|| Value::Obj(Object::new()));
                    usage = if u.truthy() { u } else { Value::Obj(Object::new()) };
                    answer = buffered_text(&o);
                    if let Some(Value::Str(m)) = o.get("model") {
                        body_model = Some(m.clone());
                    }
                    refused = super::pyops::eq_str(o.get("stop_reason"), "refusal");
                    if let Some(Value::Str(s)) = o.get("stop_reason") {
                        stop = s.clone();
                    }
                }
            }
            _ => {}
        }
        let served = served_target(&values_of(&hs, SELECTED_MODEL_HEADER), body_model.as_deref());
        let rec = self.record(gw, p, &usage, original, &answer, served.as_deref(), status >= 400 || refused);
        self.grade(gw, p, rec, &answer, &stop, url, headers);
    }

    #[allow(clippy::too_many_arguments)]
    fn relay_stream(&self, out: &mut Out, resp: http::Response, gw: Option<&Shared>, p: Option<&Prepared>, original: bool, openai: bool, url: &str, headers: &[(String, Vec<u8>)]) {
        let mut sn = Sniffer::new(openai);
        let (status, hs, mut rd) = decoded(resp);
        out.head(status, &response_headers(&hs), None);
        let mut buf = vec![0u8; 64 * 1024];
        loop {
            match rd.read(&mut buf) {
                Ok(0) => break,
                Ok(n) => {
                    sn.feed(&buf[..n]);
                    if sn.raised {
                        out.abort();
                        return;
                    }
                    // A client that went away gets nothing more; the turn is
                    // still read to its end and journaled.
                    out.chunk(&buf[..n]);
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
                Err(_) => {
                    // The upstream cut the stream after the answer started:
                    // the oracle's app raises and the connection is dropped.
                    out.abort();
                    return;
                }
            }
        }
        out.end();
        let model = if openai { None } else { sn.model.clone() };
        let served = served_target(&values_of(&hs, SELECTED_MODEL_HEADER), model.as_deref());
        let rec = self.record(
            gw,
            p,
            &Value::Obj(sn.usage.clone()),
            original,
            &sn.text,
            served.as_deref(),
            status >= 400 || sn.stop_reason == "refusal",
        );
        self.grade(gw, p, rec, &sn.text, &sn.stop_reason, url, headers);
    }

    #[allow(clippy::too_many_arguments)]
    fn record(&self, gw: Option<&Shared>, p: Option<&Prepared>, usage: &Value, original: bool, answer: &str, served: Option<&str>, failed: bool) -> Option<super::meter::Record> {
        let (Some(gw), Some(p)) = (gw, p) else { return None };
        let g = gw.lock().ok()?.clone();
        record(&g, p, usage, original, answer, served, failed, now_ns())
    }

    /// After the reply is sent: ask the grader model and write its answer to
    /// the outcome table. It never blocks the turn.
    fn grade(&self, gw: Option<&Shared>, p: Option<&Prepared>, rec: Option<super::meter::Record>, answer: &str, stop: &str, url: &str, headers: &[(String, Vec<u8>)]) {
        let (Some(gw), Some(p), Some(rec)) = (gw, p, rec) else { return };
        // Only a finished answer is graded: a tool call step is not one.
        if stop != "end_turn" {
            return;
        }
        let (grader, knn) = match gw.lock() {
            Ok(g) => (g.grader_model.clone(), g.knn.clone()),
            Err(_) => return,
        };
        let Some(knn) = knn else { return };
        if grader.is_empty() || p.conversation.is_empty() || answer.is_empty() {
            return;
        }
        // The governing ask is p.task. The grade goes to the row booked for it: this
        // turn's row, or on a tool loop step the conversation's last booked row (RT-R-13a).
        let new_ask = !crate::warden::py::text::strip(&p.ask).is_empty();
        if rec.turn_id.is_empty() && new_ask {
            return; // a new ask whose booking failed has no row to grade
        }
        let request = model::grader_body(&grader, &p.task, answer);
        let (url, headers, turn_id, conversation) = (url.to_string(), headers.to_vec(), rec.turn_id.clone(), p.conversation.clone());
        std::thread::spawn(move || {
            let turn_id = if turn_id.is_empty() {
                match knn.store.last_in_conversation(&conversation) {
                    Ok(Some(row)) => row.turn_id,
                    _ => return,
                }
            } else {
                turn_id
            };
            let reply = model::ask(&url, &headers, &request);
            if let Some(grade) = model::parse_grade(reply.as_deref()) {
                let _ = knn.store.set_outcome(&turn_id, grade, super::knn::SOURCE_GRADER);
            }
        });
    }
}

fn count_tokens_locally(out: &mut Out, body: &[u8]) {
    let o = match loads_bytes(body) {
        Err(Raise::TooDeep) => return internal_error(out),
        Ok(Value::Obj(o)) => o,
        _ => return send_json(out, 400, &anthropic_error("count_tokens needs a JSON object body")),
    };
    match estimate_prefix_tokens(&Value::Obj(o)) {
        Err(Raise::TooDeep) => internal_error(out),
        Err(_) => send_json(out, 400, &anthropic_error("count_tokens body has a malformed system or messages field")),
        Ok(n) => {
            let mut r = Object::new();
            r.set("input_tokens", n);
            send_json(out, 200, &r);
        }
    }
}

// ---------------------------------------------------------------------------
// The HTTP/1.1 server
// ---------------------------------------------------------------------------

/// The server's life: set when it drains, and how many requests are in
/// flight.
#[derive(Default)]
pub struct Life {
    pub draining: AtomicBool,
    pub busy: AtomicUsize,
    pub open: AtomicUsize,
}

enum ReadErr {
    /// The client closed, or the server drains, before a request began.
    Idle,
    /// A request that is not HTTP this server reads.
    Bad,
}

/// Reads one request; an idle keep-alive connection is closed when the
/// server drains.
fn read_request(s: &mut TcpStream, buf: &mut Vec<u8>, life: &Life, peer: &str) -> Result<Request, ReadErr> {
    let _ = s.set_read_timeout(Some(Duration::from_millis(200)));
    let mut tmp = [0u8; 65536];
    let head_end = loop {
        if let Some(i) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
            break i;
        }
        if buf.len() > 1 << 20 {
            return Err(ReadErr::Bad);
        }
        match s.read(&mut tmp) {
            Ok(0) => return Err(ReadErr::Idle),
            Ok(n) => buf.extend_from_slice(&tmp[..n]),
            Err(e) if matches!(e.kind(), io::ErrorKind::WouldBlock | io::ErrorKind::TimedOut) => {
                if buf.is_empty() && life.draining.load(Ordering::SeqCst) {
                    return Err(ReadErr::Idle);
                }
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(_) => return Err(ReadErr::Idle),
        }
    };
    let _ = s.set_read_timeout(None);
    let head: Vec<u8> = buf.drain(..head_end + 4).collect();
    let head = &head[..head_end];
    let mut lines = head.split(|&c| c == b'\n').map(|l| l.strip_suffix(b"\r").unwrap_or(l));
    let first = String::from_utf8_lossy(lines.next().ok_or(ReadErr::Bad)?).into_owned();
    let mut parts = first.split(' ');
    let method = parts.next().unwrap_or("").to_string();
    let target = parts.next().unwrap_or("").to_string();
    if method.is_empty() || !target.starts_with('/') || !target.bytes().all(|c| (0x21..0x7f).contains(&c)) {
        return Err(ReadErr::Bad);
    }
    // The path as the app sees it: percent-decoded, as uvicorn gives it.
    let (path, query) = match target.split_once('?') {
        Some((p, q)) => (http::unquote(p), q.to_string()),
        None => (http::unquote(&target), String::new()),
    };
    let mut headers = vec![];
    for l in lines {
        let Some(i) = l.iter().position(|&c| c == b':') else { continue };
        let name = String::from_utf8_lossy(&l[..i]).trim().to_string();
        let mut v = &l[i + 1..];
        while v.first().is_some_and(|c| *c == b' ' || *c == b'\t') {
            v = &v[1..];
        }
        while v.last().is_some_and(|c| *c == b' ' || *c == b'\t') {
            v = &v[..v.len() - 1];
        }
        headers.push((name, v.to_vec()));
    }
    let hv = |n: &str| -> Option<String> {
        headers.iter().rev().find(|(k, _)| k.eq_ignore_ascii_case(n)).map(|(_, v)| String::from_utf8_lossy(v).to_ascii_lowercase())
    };
    if hv("expect").as_deref() == Some("100-continue") {
        let _ = s.write_all(b"HTTP/1.1 100 Continue\r\n\r\n");
    }
    let mut body = vec![];
    let fill = |s: &mut TcpStream, buf: &mut Vec<u8>| -> Result<(), ReadErr> {
        let mut tmp = [0u8; 65536];
        match s.read(&mut tmp) {
            Ok(0) => Err(ReadErr::Bad),
            Ok(n) => {
                buf.extend_from_slice(&tmp[..n]);
                Ok(())
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => Ok(()),
            Err(_) => Err(ReadErr::Bad),
        }
    };
    if hv("transfer-encoding").is_some_and(|v| v.contains("chunked")) {
        loop {
            let i = loop {
                if let Some(i) = buf.windows(2).position(|w| w == b"\r\n") {
                    break i;
                }
                fill(s, buf)?;
            };
            let line = String::from_utf8_lossy(&buf[..i]).into_owned();
            buf.drain(..i + 2);
            let n = usize::from_str_radix(line.split(';').next().unwrap_or("").trim(), 16).map_err(|_| ReadErr::Bad)?;
            if n == 0 {
                loop {
                    let j = loop {
                        if let Some(j) = buf.windows(2).position(|w| w == b"\r\n") {
                            break j;
                        }
                        fill(s, buf)?;
                    };
                    buf.drain(..j + 2);
                    if j == 0 {
                        break;
                    }
                }
                break;
            }
            while buf.len() < n + 2 {
                fill(s, buf)?;
            }
            body.extend_from_slice(&buf[..n]);
            buf.drain(..n + 2);
        }
    } else if let Some(n) = hv("content-length") {
        let n: usize = n.trim().parse().map_err(|_| ReadErr::Bad)?;
        while buf.len() < n {
            fill(s, buf)?;
        }
        body = buf.drain(..n).collect();
    }
    Ok(Request { method, path, query, headers, body, peer: peer.to_string() })
}

/// Serves one connection until it closes, the client asks to close, or the
/// server drains.
pub fn handle(app: &Server, mut s: TcpStream, life: &Life) {
    let _ = s.set_nodelay(true);
    let peer = s.peer_addr().map(|a| a.ip().to_string()).unwrap_or_default();
    let mut buf = vec![];
    loop {
        let r = match read_request(&mut s, &mut buf, life, &peer) {
            Ok(r) => r,
            Err(ReadErr::Idle) => break,
            Err(ReadErr::Bad) => {
                let _ = s.write_all(b"HTTP/1.1 400 Bad Request\r\ncontent-length: 0\r\nconnection: close\r\n\r\n");
                break;
            }
        };
        life.busy.fetch_add(1, Ordering::SeqCst);
        let close = r
            .headers
            .iter()
            .any(|(k, v)| k.eq_ignore_ascii_case("connection") && String::from_utf8_lossy(v).to_ascii_lowercase().contains("close"));
        let mut out = Out { s: &mut s, gone: false, started: false, chunked: false, close };
        app.serve(&r, &mut out);
        let done = out.close || out.gone || !out.started;
        life.busy.fetch_sub(1, Ordering::SeqCst);
        if done || life.draining.load(Ordering::SeqCst) {
            break;
        }
    }
    let _ = s.shutdown(Shutdown::Both);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn loopback_urls_are_the_literal_hosts_on_this_machine() {
        for u in ["http://127.0.0.1:11435", "http://127.8.9.10:80/v1", "http://localhost:11434", "http://LocalHost",
            "http://[::1]:8080", "https://[::ffff:127.0.0.1]:1"] {
            assert!(is_loopback_url(u), "{u} is loopback");
        }
        for u in ["https://api.openai.com", "http://10.0.0.1:11434", "http://127.1:11434", "http://localhost.example.com",
            "http://[::2]:1", "not a url", ""] {
            assert!(!is_loopback_url(u), "{u} is not loopback");
        }
    }

    #[test]
    fn split_pane_path_reads_a_well_formed_prefix_only() {
        let floor = "0123456789abcdef";
        let some = |p: &str, rest: &str| (floor.to_string(), p.to_string(), rest.to_string());
        let none = |path: &str| (String::new(), String::new(), path.to_string());
        assert_eq!(split_pane_path(&format!("/pane/{floor}/w1:p2/v1/messages")), some("w1:p2", "/v1/messages"));
        assert_eq!(
            split_pane_path(&format!("/pane/{floor}/w12:p345/v1/chat/completions")),
            some("w12:p345", "/v1/chat/completions")
        );
        assert_eq!(split_pane_path(&format!("/pane/{floor}/w1:p2")), some("w1:p2", "/"));
        for bad in [
            "/v1/messages".to_string(),
            "/pane/0123456789ABCDEF/w1:p2/v1/messages".to_string(),
            "/pane/0123456789abcde/w1:p2/v1/messages".to_string(),
            format!("/pane/{floor}/w1:p2x/v1/messages"),
            format!("/pane/{floor}/w1:p/v1/messages"),
            format!("/pane/{floor}/w1234567890:p1/v1/messages"),
            format!("/x/pane/{floor}/w1:p2/v1/messages"),
        ] {
            assert_eq!(split_pane_path(&bad), none(&bad), "{bad}");
        }
    }

    #[test]
    fn answer_headers_drop_hop_by_hop_and_join_repeats() {
        let hs = vec![
            ("X-A".to_string(), b"1".to_vec()),
            ("Content-Encoding".to_string(), b"gzip".to_vec()),
            ("x-a".to_string(), b"2".to_vec()),
            ("Transfer-Encoding".to_string(), b"chunked".to_vec()),
        ];
        assert_eq!(response_headers(&hs), vec![("x-a".to_string(), b"1, 2".to_vec())]);
    }

    #[test]
    fn a_served_target_needs_the_header_and_the_body_to_agree() {
        assert_eq!(served_target(&[b" llama3 "], Some("llama3")), Some("llama3".into()));
        assert_eq!(served_target(&[b"llama3"], Some("other")), None);
        assert_eq!(served_target(&[], Some("llama3")), None);
        assert_eq!(served_target(&[b"llama3"], None), None);
    }

    #[test]
    fn only_the_exact_loopback_hosts_may_reload() {
        assert!(is_loopback("127.0.0.1") && is_loopback("::1"));
        assert!(!is_loopback("127.0.0.2") && !is_loopback("10.0.0.1"));
    }
}
