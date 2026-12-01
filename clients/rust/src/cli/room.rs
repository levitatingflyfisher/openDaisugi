//! `daisugi willow init|post|sync|serve|view|show|status|log|invite|join|mcp`
//! (with hidden compatibility alias `daisugi room`):
//! CLI wiring for Willow BFT hash-graph CRDT rooms (`crate::room`).

use std::path::PathBuf;

use serde_json::{json, Map, Value};

use super::{exit, parse_args, Env, Opt, Res};
use crate::room::{
    self, canonical_json, RoomError, RoomHttpServer, BLOB_INLINE_THRESHOLD_BYTES,
    DEFAULT_HTTP_BIND, DEFAULT_HTTP_TIMEOUT_SECS, DEFAULT_MAX_PUSH_RETRIES,
    DEFAULT_MAX_VIEW_BYTES, PANDO_MISSING_NOTICE,
};

const WILLOW_HELP: &str = "Usage: daisugi willow [OPTIONS] COMMAND [ARGS]...

  Willow BFT hash-graph CRDT rooms for multi-human and multi-model sync.

Commands:
  init    Create a local Willow CRDT room directory (idempotent).
  post    Append an immutable content-addressed event to a Willow room.
  sync    Sync a Willow room over Git, SSH, a shared directory, or HTTP.
  serve   Run a zero-dependency in-memory persistent HTTP JSON relay for one Willow room.
  view    Render a bounded room view (default <= 32 KiB) for humans or models.
  show    Print the complete verbatim text (or full JSON) of any room event/blob.
  status  Show Willow room digest, heads, event counts, and rejections.
  log     Print room events in deterministic causal order.
  invite  Build a copy-pasteable willow:// invite URI and 1-line join command.
  join    Join a Willow room from an invite URI, save its default remote, and sync.
  mcp     Run an opt-in stdio JSON-RPC 2.0 MCP server exposing 4 Willow room tools.
";

const ROOT_OPT: Opt = Opt::val(&["--root"], "PATH", "Rooms directory. Default: <data_dir>/rooms.");
const JSON_OPT: Opt = Opt::flag(&["--json"], "Machine-readable JSON output.");

impl Env {
    pub(super) fn room_cmd(&mut self, args: &[String]) -> Res {
        if args.is_empty() || args[0] == "--help" {
            self.out(WILLOW_HELP);
            return Ok(());
        }
        let rest = &args[1..];
        match args[0].as_str() {
            "init" => self.room_init(rest),
            "post" => self.room_post(rest),
            "sync" => self.room_sync(rest),
            "serve" => self.room_serve(rest),
            "view" => self.room_view(rest),
            "show" => self.room_show(rest),
            "status" => self.room_status(rest),
            "log" => self.room_log(rest),
            "invite" => self.room_invite(rest),
            "join" => self.room_join(rest),
            "mcp" => self.room_mcp(rest),
            other => {
                self.errf(&format!(
                    "Usage: daisugi willow [OPTIONS] COMMAND [ARGS]...\nTry 'daisugi willow --help' for help.\n\nError: No such command '{other}'.\n"
                ));
                exit(2)
            }
        }
    }

    fn resolve_room_dir(&self, name: &str, root: Option<&str>) -> Result<PathBuf, RoomError> {
        let root_path = root.map(PathBuf::from);
        room::room_dir(
            name,
            root_path.as_deref(),
            Some(&self.env),
            Some(&self.home),
        )
    }

    fn echo_room_error(&mut self, err: &RoomError, json_output: bool) {
        if json_output {
            self.errf(&format!("{}\n", canonical_json(&err.to_error_value())));
            return;
        }
        self.errf(&format!("error: {}\n", err.message()));
        if let Some(h) = err.hint() {
            self.errf(&format!("hint: {h}\n"));
        }
    }

    fn detect_pando_and_notice(&mut self) -> room::PandoStatus {
        let pando = room::detect_pando_status(None, Some(&self.env), Some(&self.home));
        if !pando.pando_detected {
            self.errf(&format!("{PANDO_MISSING_NOTICE}\n"));
        }
        pando
    }

    fn room_init(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow init";
        let opts = [ROOT_OPT, JSON_OPT];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Create a local Willow CRDT room directory (idempotent).",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let json_output = p.flag("--json");
        let root_path = p.has("--root").then(|| PathBuf::from(p.str("--root", "")));
        let rdir = match room::init_room_with_env(
            &name,
            root_path.as_deref(),
            Some(&self.env),
            Some(&self.home),
            None,
        ) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let r = match room::load_room(&rdir) {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let pando = self.detect_pando_and_notice();
        let digest = r.digest();
        let heads = r.heads();
        let info = json!({
            "room_id": r.room_id,
            "path": rdir.to_string_lossy(),
            "digest": digest,
            "events": r.delivered.len(),
            "summaries": r.summaries.len(),
            "heads": heads,
            "pando_detected": pando.pando_detected,
            "pando_stores": pando.pando_stores,
        });
        if json_output {
            self.out(&format!("{}\n", canonical_json(&info)));
            return Ok(());
        }
        self.out(&format!("room: {}\n", r.room_id));
        self.out(&format!("path: {}\n", rdir.display()));
        self.out(&format!("digest: {digest}\n"));
        Ok(())
    }

    fn room_post(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow post";
        let opts = [
            Opt::val(&["--author"], "TEXT", "Author identifier (human or bot id)."),
            Opt::val(
                &["--summary"],
                "TEXT",
                "One-line summary (1-240 chars). Auto-derived for human posts if omitted; required for bot_reply and system posts (or inline via <summary>...</summary>).",
            ),
            Opt::val(&["--kind"], "TEXT", "Event kind: human | bot_reply | system | lease."),
            Opt::val(
                &["--reply-to"],
                "TEXT",
                "Parent event_id this message replies to (checked in before(u)).",
            ),
            Opt::val(&["--model"], "TEXT", "Optional model identifier for bot replies."),
            ROOT_OPT,
            JSON_OPT,
        ];
        let p = match parse_args(args, &opts, 2) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME TEXT", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME TEXT",
                "Append an immutable content-addressed event to a Willow room.",
                &opts,
            );
        }
        if p.args.is_empty() {
            return self.usage_args(CMD, "NAME TEXT", "Missing argument 'NAME'.");
        }
        if p.args.len() < 2 {
            return self.usage_args(CMD, "NAME TEXT", "Missing argument 'TEXT'.");
        }
        if !p.has("--author") {
            return self.usage_args(CMD, "NAME TEXT", "Missing option '--author'.");
        }
        let json_output = p.flag("--json");
        let name = &p.args[0];
        let text = &p.args[1];
        let author = p.str("--author", "");
        let summary = p.has("--summary").then(|| p.str("--summary", ""));
        let kind = p.str("--kind", "human");
        let reply_to = p.has("--reply-to").then(|| p.str("--reply-to", ""));
        let model = p.has("--model").then(|| p.str("--model", ""));
        let root_str = p.has("--root").then(|| p.str("--root", ""));

        let rdir = match self.resolve_room_dir(name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let ev = match room::post_event(
            &rdir,
            &author,
            text,
            summary.as_deref(),
            &kind,
            reply_to.as_deref(),
            model.as_deref(),
            None,
        ) {
            Ok(ev) => ev,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        if json_output {
            self.out(&format!("{}\n", canonical_json(&ev.to_value())));
            return Ok(());
        }
        self.out(&format!("{}  {}  {}\n", ev.event_id, ev.author, ev.kind));
        Ok(())
    }

    fn room_sync(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow sync";
        let opts = [
            Opt::val(&["--git"], "TEXT", "Sync via a Git remote URL or bare repo path."),
            Opt::val(
                &["--ssh"],
                "TEXT",
                "Sync via SSH rsync target ([user@]host:/remote/path).",
            ),
            Opt::val(&["--dir"], "PATH", "Sync via a shared local or mounted directory."),
            Opt::val(
                &["--http"],
                "TEXT",
                "Sync via a self-hosted `daisugi willow serve` HTTP URL.",
            ),
            Opt::val(&["--branch"], "TEXT", "Git branch name for --git sync."),
            Opt::val(
                &["--auth-token", "--token"],
                "TEXT",
                "Optional Bearer auth secret for --http sync.",
            ),
            Opt::pair(
                &["--save"],
                "--no-save",
                "Save the explicit transport as this room's default remote in room.json.",
            ),
            ROOT_OPT,
            JSON_OPT,
        ];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Sync a Willow room over Git, SSH, a shared directory, or HTTP.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let json_output = p.flag("--json");

        let git_remote = p.has("--git").then(|| p.str("--git", ""));
        let ssh_target = p.has("--ssh").then(|| p.str("--ssh", ""));
        let dir_path = p.has("--dir").then(|| p.str("--dir", ""));
        let http_url = p.has("--http").then(|| p.str("--http", ""));
        let chosen = [
            git_remote.is_some(),
            ssh_target.is_some(),
            dir_path.is_some(),
            http_url.is_some(),
        ]
        .into_iter()
        .filter(|b| *b)
        .count();
        if chosen > 1 {
            self.errf("error: pass at most one transport: --git, --ssh, --dir, or --http\n");
            return exit(2);
        }

        let branch = p.str("--branch", "main");
        let auth_token = p.has("--auth-token").then(|| p.str("--auth-token", ""));
        let save = if p.flag_set("--save") {
            p.flag("--save")
        } else {
            true
        };
        let root_str = p.has("--root").then(|| p.str("--root", ""));

        let rdir = match self.resolve_room_dir(&name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(1);
            }
        };

        let res = if chosen == 0 {
            let saved_opt = match room::read_room_remote(&rdir) {
                Ok(s) => s,
                Err(e) => {
                    self.echo_room_error(&e, json_output);
                    return exit(1);
                }
            };
            let Some(mut saved) = saved_opt else {
                self.errf(
                    "error: no saved remote in room.json; pass one of --git, --ssh, --dir, or --http\n",
                );
                return exit(2);
            };
            if let Some(ref tok) = auth_token {
                if saved.transport == "http" {
                    saved.auth_token = if tok.is_empty() {
                        None
                    } else {
                        Some(tok.clone())
                    };
                }
            }
            room::sync_with_remote(&rdir, &saved, DEFAULT_HTTP_TIMEOUT_SECS)
        } else if let Some(remote) = git_remote {
            room::sync_git(&rdir, &remote, &branch, DEFAULT_MAX_PUSH_RETRIES).and_then(|r| {
                if save {
                    room::save_room_remote(&rdir, "git", &remote, Some(&branch), None)?;
                }
                Ok(r)
            })
        } else if let Some(target) = ssh_target {
            room::sync_ssh(&rdir, &target).and_then(|r| {
                if save {
                    room::save_room_remote(&rdir, "ssh", &target, None, None)?;
                }
                Ok(r)
            })
        } else if let Some(dp) = dir_path {
            room::sync_dir(&rdir, &PathBuf::from(&dp)).and_then(|r| {
                if save {
                    room::save_room_remote(&rdir, "dir", &dp, None, None)?;
                }
                Ok(r)
            })
        } else {
            let url = http_url.unwrap_or_default();
            room::sync_http(
                &rdir,
                &url,
                auth_token.as_deref(),
                DEFAULT_HTTP_TIMEOUT_SECS,
            )
            .and_then(|r| {
                if save {
                    room::save_room_remote(&rdir, "http", &url, None, auth_token.as_deref())?;
                }
                Ok(r)
            })
        };

        let res = match res {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(1);
            }
        };

        if json_output {
            self.out(&format!("{}\n", canonical_json(&res.to_value())));
            return Ok(());
        }
        let short_digest = &res.digest[..res.digest.len().min(16)];
        self.out(&format!(
            "room: {} ({}) pulled={}e/{}s pushed={}e/{}s rejected={}e/{}s digest={}\n",
            res.room_id,
            res.transport,
            res.pulled_events,
            res.pulled_summaries,
            res.pushed_events,
            res.pushed_summaries,
            res.rejected_events,
            res.rejected_summaries,
            short_digest,
        ));
        Ok(())
    }

    fn room_serve(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow serve";
        let opts = [
            Opt::val(
                &["--bind"],
                "TEXT",
                "Bind address as host:port (default 127.0.0.1:8097).",
            ),
            Opt::val(
                &["--auth-token", "--token"],
                "TEXT",
                "Optional Bearer auth secret required on /manifest, /sync, /status, /view, and /events.",
            ),
            ROOT_OPT,
        ];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Run a zero-dependency in-memory persistent HTTP JSON relay for one Willow room.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let bind = p.str("--bind", DEFAULT_HTTP_BIND);
        let token = p.has("--auth-token").then(|| p.str("--auth-token", ""));
        let root_str = p.has("--root").then(|| p.str("--root", ""));

        let rdir = match self.resolve_room_dir(&name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, false);
                return exit(2);
            }
        };
        let server = match RoomHttpServer::bind(&rdir, &bind, token.as_deref()) {
            Ok(s) => s,
            Err(e) => {
                self.echo_room_error(&e, false);
                return exit(2);
            }
        };
        self.out(&format!(
            "serving room {} on {}\n",
            server.room_id(),
            server.url()
        ));
        self.flush();
        server.serve_forever();
        Ok(())
    }

    fn room_view(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow view";
        let opts = [
            Opt::val(&["--format"], "TEXT", "Output format: md | json."),
            Opt::val(
                &["--max-bytes"],
                "INTEGER",
                "Strict UTF-8 byte ceiling for rendered view.",
            ),
            ROOT_OPT,
            Opt::flag(&["--json"], "Alias for --format json."),
        ];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Render a bounded room view (default <= 32 KiB) for humans or models.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let selected = if p.flag("--json") {
            "json".to_string()
        } else {
            p.str("--format", "md")
        };
        if selected != "md" && selected != "json" {
            self.errf(&format!(
                "error: --format must be 'md' or 'json', got {selected:?}\n"
            ));
            return exit(2);
        }
        let max_bytes: usize = if p.has("--max-bytes") {
            match p.str("--max-bytes", "").parse::<usize>() {
                Ok(n) => n,
                Err(_) => {
                    self.errf("error: --max-bytes must be a non-negative integer\n");
                    return exit(2);
                }
            }
        } else {
            DEFAULT_MAX_VIEW_BYTES
        };
        let root_str = p.has("--root").then(|| p.str("--root", ""));
        let is_json = selected == "json";
        let rdir = match self.resolve_room_dir(&name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, is_json);
                return exit(2);
            }
        };
        let r = match room::load_room(&rdir) {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, is_json);
                return exit(2);
            }
        };
        if is_json {
            match r.render_view(max_bytes) {
                Ok(v) => self.out(&canonical_json(&v)),
                Err(e) => {
                    self.echo_room_error(&e, true);
                    return exit(2);
                }
            }
        } else {
            match r.render_markdown(max_bytes) {
                Ok(md) => self.out(&md),
                Err(e) => {
                    self.echo_room_error(&e, false);
                    return exit(2);
                }
            }
        }
        Ok(())
    }

    fn room_show(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow show";
        let opts = [ROOT_OPT, Opt::flag(&["--json"], "Print complete event JSON record.")];
        let p = match parse_args(args, &opts, 2) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME EVENT_ID", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME EVENT_ID",
                "Print the complete verbatim text (or full JSON) of any room event/blob.",
                &opts,
            );
        }
        if p.args.is_empty() {
            return self.usage_args(CMD, "NAME EVENT_ID", "Missing argument 'NAME'.");
        }
        if p.args.len() < 2 {
            return self.usage_args(CMD, "NAME EVENT_ID", "Missing argument 'EVENT_ID'.");
        }
        let json_output = p.flag("--json");
        let name = &p.args[0];
        let event_id = &p.args[1];
        let root_str = p.has("--root").then(|| p.str("--root", ""));
        let rdir = match self.resolve_room_dir(name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let r = match room::load_room(&rdir) {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let ev = match r.get_event(event_id) {
            Ok(ev) => ev,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        if json_output {
            self.out(&format!("{}\n", canonical_json(&ev.to_value())));
            return Ok(());
        }
        let text = ev
            .payload
            .get("text")
            .and_then(|v| match v {
                Value::String(s) => Some(s.clone()),
                Value::Null => Some(String::new()),
                other => Some(other.to_string()),
            })
            .unwrap_or_default();
        self.out(&text);
        if !text.ends_with('\n') {
            self.out("\n");
        }
        Ok(())
    }

    fn room_status(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow status";
        let opts = [ROOT_OPT, JSON_OPT];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Show Willow room digest, heads, event counts, and rejections.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let json_output = p.flag("--json");
        let root_str = p.has("--root").then(|| p.str("--root", ""));
        let rdir = match self.resolve_room_dir(&name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let r = match room::load_room(&rdir) {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        // A refused remote is no reason to keep the room shut.
        let (saved_remote, remote_error) = match room::read_room_remote(&rdir) {
            Ok(s) => (s, None),
            Err(e) => (None, Some(e.message().to_string())),
        };
        let pando = self.detect_pando_and_notice();
        let digest = r.digest();
        let heads = r.heads();
        let rejected = r.rejected.len() + r.rejected_summaries.len();
        let mut info = Map::new();
        info.insert("room_id".into(), Value::String(r.room_id.clone()));
        info.insert(
            "path".into(),
            Value::String(rdir.to_string_lossy().into_owned()),
        );
        info.insert("digest".into(), Value::String(digest.clone()));
        info.insert("events".into(), json!(r.delivered.len()));
        info.insert("summaries".into(), json!(r.summaries.len()));
        info.insert("heads".into(), json!(heads));
        info.insert("quarantined".into(), json!(r.quarantine.len()));
        info.insert("rejected".into(), json!(rejected));
        info.insert("pando_detected".into(), Value::Bool(pando.pando_detected));
        info.insert("pando_stores".into(), json!(pando.pando_stores));
        if let Some(ref rem) = saved_remote {
            info.insert("remote".into(), rem.to_safe_value());
        }
        if let Some(ref msg) = remote_error {
            info.insert("remote_error".into(), Value::String(msg.clone()));
        }
        if json_output {
            self.out(&format!("{}\n", canonical_json(&Value::Object(info))));
            return Ok(());
        }
        self.out(&format!("room: {}\n", r.room_id));
        self.out(&format!("path: {}\n", rdir.display()));
        self.out(&format!("digest: {digest}\n"));
        self.out(&format!("events: {}\n", r.delivered.len()));
        self.out(&format!("summaries: {}\n", r.summaries.len()));
        let heads_text = if heads.is_empty() {
            "(none)".to_string()
        } else {
            heads.join(", ")
        };
        self.out(&format!("heads: {heads_text}\n"));
        self.out(&format!("quarantined: {}\n", r.quarantine.len()));
        self.out(&format!("rejected: {rejected}\n"));
        if let Some(ref rem) = saved_remote {
            self.out(&format!("remote: {} {}\n", rem.transport, room::hide_url_secrets(&rem.target)));
        }
        if let Some(ref msg) = remote_error {
            self.out(&format!("remote: {msg}\n"));
        }
        Ok(())
    }

    fn room_log(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow log";
        let opts = [
            Opt::val(
                &["--limit"],
                "INTEGER",
                "Show the newest N causal events (0 for all).",
            ),
            ROOT_OPT,
            JSON_OPT,
        ];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Print room events in deterministic causal order.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let json_output = p.flag("--json");
        let limit: i64 = if p.has("--limit") {
            match p.str("--limit", "").parse::<i64>() {
                Ok(n) => n,
                Err(_) => {
                    self.errf("error: --limit must be an integer\n");
                    return exit(2);
                }
            }
        } else {
            20
        };
        if limit < 0 {
            self.errf("error: --limit must be >= 0\n");
            return exit(2);
        }
        let root_str = p.has("--root").then(|| p.str("--root", ""));
        let rdir = match self.resolve_room_dir(&name, root_str.as_deref()) {
            Ok(d) => d,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let r = match room::load_room(&rdir) {
            Ok(r) => r,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let mut events = r.ordered_events();
        if limit > 0 && events.len() > limit as usize {
            let start = events.len() - limit as usize;
            events = events.split_off(start);
        }
        if json_output {
            let arr = Value::Array(events.iter().map(|ev| ev.to_value()).collect());
            self.out(&format!("{}\n", canonical_json(&arr)));
            return Ok(());
        }
        for ev in events {
            let text_raw = ev
                .payload
                .get("text")
                .and_then(|v| match v {
                    Value::String(s) => Some(s.clone()),
                    Value::Null => Some(String::new()),
                    other => Some(other.to_string()),
                })
                .unwrap_or_default();
            let summary = ev
                .payload
                .get("summary")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .trim();
            let text_bytes = text_raw.len();
            let display = if text_bytes > BLOB_INLINE_THRESHOLD_BYTES && !summary.is_empty() {
                format!("{summary} [blob: {text_bytes} bytes]")
            } else {
                let single = text_raw.lines().collect::<Vec<_>>().join(" ");
                if !single.is_empty() {
                    single
                } else {
                    summary.to_string()
                }
            };
            let mut extra = String::new();
            if let Some(m) = ev.payload.get("model").and_then(|v| v.as_str()) {
                if !m.is_empty() {
                    extra.push_str(&format!(" model={m}"));
                }
            }
            if let Some(rt) = ev.payload.get("reply_to").and_then(|v| v.as_str()) {
                if !rt.is_empty() {
                    let short: String = rt.chars().take(8).collect();
                    extra.push_str(&format!(" reply_to={short}"));
                }
            }
            self.out(&format!(
                "{}  {}  {}{extra}  {display}\n",
                &ev.event_id[..8],
                ev.author,
                ev.kind,
            ));
        }
        Ok(())
    }

    fn room_invite(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow invite";
        let opts = [
            Opt::val(&["--git"], "TEXT", "Git remote URL or bare repo path."),
            Opt::val(
                &["--ssh"],
                "TEXT",
                "SSH rsync target ([user@]host:/remote/path).",
            ),
            Opt::val(&["--dir"], "PATH", "Shared local or mounted directory."),
            Opt::val(
                &["--http"],
                "TEXT",
                "Self-hosted `daisugi willow serve` HTTP URL.",
            ),
            Opt::val(&["--branch"], "TEXT", "Git branch name for --git invite."),
            Opt::val(
                &["--auth-token", "--token"],
                "TEXT",
                "Optional Bearer auth secret for --http invite.",
            ),
            Opt::flag(&["--show-token"], "Include the room's saved token."),
            ROOT_OPT,
            JSON_OPT,
        ];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "NAME", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " NAME",
                "Build a copy-pasteable willow:// invite URI and 1-line join command.",
                &opts,
            );
        }
        let Some(name) = p.args.first().cloned() else {
            return self.usage_args(CMD, "NAME", "Missing argument 'NAME'.");
        };
        let json_output = p.flag("--json");

        let git_remote = p.has("--git").then(|| p.str("--git", ""));
        let ssh_target = p.has("--ssh").then(|| p.str("--ssh", ""));
        let dir_path = p.has("--dir").then(|| p.str("--dir", ""));
        let http_url = p.has("--http").then(|| p.str("--http", ""));
        let chosen = [
            git_remote.is_some(),
            ssh_target.is_some(),
            dir_path.is_some(),
            http_url.is_some(),
        ]
        .into_iter()
        .filter(|b| *b)
        .count();
        if chosen > 1 {
            self.errf("error: pass at most one transport: --git, --ssh, --dir, or --http\n");
            return exit(2);
        }

        let branch = p.str("--branch", "main");
        let auth_token = p.has("--auth-token").then(|| p.str("--auth-token", ""));
        let root_str = p.has("--root").then(|| p.str("--root", ""));

        let rid = match room::validate_room_name(&name) {
            Ok(r) => r.to_string(),
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };

        let mut token_left_out = false;
        let (transport, target, eff_branch, eff_token): (
            String,
            String,
            Option<String>,
            Option<String>,
        ) = if chosen == 0 {
            let rdir = match self.resolve_room_dir(&rid, root_str.as_deref()) {
                Ok(d) => d,
                Err(e) => {
                    self.echo_room_error(&e, json_output);
                    return exit(2);
                }
            };
            let saved = match room::read_room_remote(&rdir) {
                Ok(Some(s)) => s,
                Ok(None) => {
                    self.errf(
                        "error: no saved remote in room.json; pass one of --git, --ssh, --dir, or --http\n",
                    );
                    return exit(2);
                }
                Err(e) => {
                    self.echo_room_error(&e, json_output);
                    return exit(2);
                }
            };
            let tok = if auth_token.is_some() || p.flag("--show-token") {
                auth_token.or(saved.auth_token)
            } else {
                token_left_out = saved.auth_token.is_some();
                None
            };
            (saved.transport, saved.target, saved.branch, tok)
        } else if let Some(remote) = git_remote {
            ("git".to_string(), remote, Some(branch), None)
        } else if let Some(target) = ssh_target {
            ("ssh".to_string(), target, None, None)
        } else if let Some(dp) = dir_path {
            ("dir".to_string(), dp, None, None)
        } else {
            (
                "http".to_string(),
                http_url.unwrap_or_default(),
                None,
                auth_token,
            )
        };

        let uri = match room::build_invite_uri(
            &rid,
            &transport,
            &target,
            eff_branch.as_deref(),
            eff_token.as_deref(),
        ) {
            Ok(u) => u,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };

        let command = format!("daisugi willow join \"{uri}\"");
        let mut info = Map::new();
        info.insert("room_id".into(), Value::String(rid));
        info.insert("transport".into(), Value::String(transport.clone()));
        let public_target = room::hide_url_secrets(&target);
        let login_left_out = public_target != target;
        info.insert("target".into(), Value::String(public_target));
        info.insert("uri".into(), Value::String(uri.clone()));
        info.insert("command".into(), Value::String(command.clone()));
        if transport == "git" {
            if let Some(ref b) = eff_branch {
                info.insert("branch".into(), Value::String(b.clone()));
            }
        }
        let mut left_out = Vec::new();
        if token_left_out {
            left_out.push(Value::String("token".into()));
            self.errf(&format!("{}\n", room::INVITE_TOKEN_NOTE));
        }
        if login_left_out {
            left_out.push(Value::String("login".into()));
            self.errf(&format!("{}\n", room::INVITE_LOGIN_NOTE));
        }
        if !left_out.is_empty() {
            info.insert("left_out".into(), Value::Array(left_out));
        }
        if json_output {
            self.out(&format!("{}\n", canonical_json(&Value::Object(info))));
            return Ok(());
        }
        self.out(&format!("uri: {uri}\n"));
        self.out(&format!("join: {command}\n"));
        Ok(())
    }

    fn room_join(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow join";
        let opts = [ROOT_OPT, JSON_OPT];
        let p = match parse_args(args, &opts, 1) {
            Ok(p) => p,
            Err(m) => return self.usage_args(CMD, "URI", &m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                " URI",
                "Join a Willow room from an invite URI, save its default remote, and sync.",
                &opts,
            );
        }
        let Some(uri) = p.args.first().cloned() else {
            return self.usage_args(CMD, "URI", "Missing argument 'URI'.");
        };
        let json_output = p.flag("--json");
        let root_path = p.has("--root").then(|| PathBuf::from(p.str("--root", "")));
        let (rdir, res, room) = match room::join_room_with_env(
            &uri,
            root_path.as_deref(),
            Some(&self.env),
            Some(&self.home),
            DEFAULT_HTTP_TIMEOUT_SECS,
        ) {
            Ok(t) => t,
            Err(e) => {
                self.echo_room_error(&e, json_output);
                return exit(2);
            }
        };
        let pando = self.detect_pando_and_notice();
        let latest = room.latest_summary();
        let digest = room.digest();
        let heads = room.heads();
        let rejected = room.rejected.len() + room.rejected_summaries.len();
        let info = json!({
            "room_id": room.room_id,
            "path": rdir.to_string_lossy(),
            "sync": res.to_value(),
            "status": {
                "digest": digest,
                "events": room.delivered.len(),
                "summaries": room.summaries.len(),
                "heads": heads,
                "quarantined": room.quarantine.len(),
                "rejected": rejected,
            },
            "latest_summary": latest,
            "pando_detected": pando.pando_detected,
            "pando_stores": pando.pando_stores,
        });
        if json_output {
            self.out(&format!("{}\n", canonical_json(&info)));
            return Ok(());
        }
        self.out(&format!("joined: {} ({})\n", room.room_id, res.transport));
        self.out(&format!("path: {}\n", rdir.display()));
        self.out(&format!(
            "synced: pulled={}e/{}s pushed={}e/{}s\n",
            res.pulled_events, res.pulled_summaries, res.pushed_events, res.pushed_summaries
        ));
        self.out(&format!("digest: {digest}\n"));
        self.out(&format!(
            "events: {}  summaries: {}\n",
            room.delivered.len(),
            room.summaries.len()
        ));
        if let Some(ref sum) = latest {
            self.out(&format!("latest: {sum}\n"));
        }
        Ok(())
    }

    fn room_mcp(&mut self, args: &[String]) -> Res {
        const CMD: &str = "willow mcp";
        let opts = [
            Opt::val(
                &["--room"],
                "TEXT",
                "Optional default room name so MCP tool calls can omit 'room'.",
            ),
            ROOT_OPT,
        ];
        let p = match parse_args(args, &opts, 0) {
            Ok(p) => p,
            Err(m) => return self.usage(CMD, m),
        };
        if p.help {
            return self.cmd_help(
                CMD,
                "",
                "Run an opt-in stdio JSON-RPC 2.0 MCP server exposing 4 Willow room tools.",
                &opts,
            );
        }
        let default_room = p.has("--room").then(|| p.str("--room", ""));
        let root_path = p.has("--root").then(|| PathBuf::from(p.str("--root", "")));
        if let Err(e) = crate::room_mcp::serve_stdio(
            default_room.as_deref(),
            root_path.as_deref(),
            Some(&self.env),
            Some(&self.home),
        ) {
            self.echo_room_error(&e, false);
            return exit(2);
        }
        Ok(())
    }
}
