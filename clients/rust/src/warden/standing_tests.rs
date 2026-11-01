//! The Rust twins of the Go tests for the standing rules, the shell tools and approvals
//! (clients/go/internal/warden/standing_rules_test.go, shell_tools_test.go,
//! no_envelope_test.go, false_refusals_test.go): the standing rules judge
//! what a call touches, a refusal is a proposal the owner allows once from
//! the phone, the rules run with no envelope, and the approval id is the
//! kind, the place, the session and the text.

use super::rules::{CHAT_REFUSAL, FLOOR_REFUSAL, PANE_REFUSAL};
use super::secretread::SECRET_REFUSAL;
use super::standing::{approve_command, command_id, command_place, no_envelope};
use super::wardenstate::WARDEN_READ_REFUSAL;
use super::*;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};

const ALLOW_ALL: &str = r#"{"generated_by":"t","task":"t","permissions":{
 "file_read":["/**"],"file_write":["/**"],"shell":true,
 "shell_allowlist":["cat","cp","python"],"shell_allow_decomposition":true}}"#;

struct Home {
    dir: PathBuf,
    home: String,
    root: String,
    env: HashMap<String, String>,
}

impl Drop for Home {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

fn mkdirs(base: &Path, rel: &str) {
    let p = base.join(rel);
    std::fs::create_dir_all(&p).unwrap();
    let mut q = p.as_path();
    while q != base {
        std::fs::set_permissions(q, std::fs::Permissions::from_mode(0o700)).unwrap();
        q = q.parent().unwrap();
    }
}

/// A home with the given dirs and the warden root under ~/.opendaisugi,
/// with the allow-all envelope when `envelope` is set.
fn home_with(dirs: &[&str], envelope: bool) -> Home {
    static N: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
    let n = N.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    let dir = std::env::temp_dir().join(format!("dg0243-{}-{n}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    let home = dir.join("home");
    std::fs::create_dir_all(&home).unwrap();
    std::fs::set_permissions(&home, std::fs::Permissions::from_mode(0o700)).unwrap();
    for d in dirs {
        mkdirs(&home, d);
    }
    let root = home.join(".opendaisugi/warden");
    if envelope {
        mkdirs(&home, ".opendaisugi/warden/envelopes");
        let f = root.join("envelopes/default.json");
        std::fs::write(&f, ALLOW_ALL).unwrap();
        std::fs::set_permissions(&f, std::fs::Permissions::from_mode(0o600)).unwrap();
    }
    let mut env = HashMap::new();
    env.insert("HOME".to_string(), home.to_str().unwrap().to_string());
    env.insert("PATH".to_string(), "/usr/bin:/bin".to_string());
    Home { home: home.to_str().unwrap().to_string(), root: root.to_str().unwrap().to_string(), dir, env }
}

/// standingHome.
fn standing_home() -> Home {
    home_with(
        &[
            "code/app/android",
            ".pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0",
            ".gradle/wrapper/dists",
            ".config/go",
            ".cache/go-build",
            "scratch/reports",
            ".config/coppice",
            ".opendaisugi/warden/envelopes",
        ],
        true,
    )
}

struct Out {
    exit: i32,
    stderr: String,
}

impl Home {
    fn app(&self) -> String {
        format!("{}/code/app", self.home)
    }

    fn call_as(&self, fmt: &str, mode: &str, payload: Object) -> Out {
        let argv: Vec<String> =
            ["--mode", mode, "--root", &self.root, "--format", fmt].iter().map(|s| s.to_string()).collect();
        let res = run(&argv, dumps(&Value::Obj(payload), true).as_bytes(), self.env.clone());
        assert!(res.native, "not native: {}", res.why);
        Out { exit: res.exit, stderr: String::from_utf8_lossy(&res.stderr).into_owned() }
    }

    fn tool(&self, tool: &str, input: &[(&str, &str)], cwd: &str, session: &str) -> Out {
        let mut inp = Object::new();
        for (k, v) in input {
            inp.set(k, *v);
        }
        let p = Object::new()
            .with("session_id", session)
            .with("tool_name", tool)
            .with("cwd", cwd)
            .with("tool_input", inp);
        self.call_as("claude", "audit", p)
    }

    fn bash(&self, cmd: &str) -> Out {
        self.tool("Bash", &[("command", cmd)], &self.app(), "s1")
    }
}

fn allowed() -> Vec<(&'static str, String)> {
    vec![
        ("1 grep in a pub-cache plugin", "grep -rn onnx ~/.pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0/".into()),
        ("2 ls the gradle dists", "ls ~/.gradle/wrapper/dists".into()),
        ("2 gradle under allotment", "daisugi allotment run --ram 5G -- ./gradlew assembleDebug".into()),
        ("2 find the apks", "find android -name '*.apk'".into()),
        (
            "3 go env and the module cache",
            r#"grep -rn "lead-gpu-2dscheduler" ~/.config/go/env "$(go env GOMODCACHE)/go.mitchellh.com""#.into(),
        ),
        ("4 git stash pop", "git stash pop".into()),
        ("4 cp into a pando package", "cp /var/tmp/od/x/a.go clients/go/pando/".into()),
        (
            "4 cp after a cd it cannot follow",
            r#"cd "$(git rev-parse --show-toplevel)" && cp /var/tmp/od/x/a.go clients/go/pando/"#.into(),
        ),
        ("4 rm a scratch dir", "rm -rf /var/tmp/od/x".into()),
        (
            "5 heredoc report naming the floor config",
            "cat > ~/scratch/reports/r.md <<'EOF'\nedit ~/.config/coppice/coppice.toml\nEOF".into(),
        ),
        ("5 echo naming the floor config", r#"echo "edit ~/.config/coppice/coppice.toml" > note.md"#.into()),
        (
            "6 heredoc report naming the store",
            "cat > ~/scratch/reports/x.md <<'EOF'\nrun daisugi pando import a.jsonl\nthen look in ~/.opendaisugi/pando/work/main/*.jsonl\nEOF"
                .into(),
        ),
        ("7 pando help", "daisugi pando --help".into()),
        ("7 pando import help", "daisugi pando import --help".into()),
        ("7 pando import dry run", "daisugi pando import --from claude --dry-run".into()),
        ("7 pando tend dry run", "daisugi pando tend --dry-run".into()),
        ("5 echo naming an operator verb", "echo daisugi warden disarm".into()),
        ("8 go env", "go env GOWORK GOFLAGS CGO_LDFLAGS PKG_CONFIG".into()),
        (
            "8 a module's cgo flags",
            r#"grep -rn "pkg-config\|#cgo LDFLAGS" "$(go list -m -f '{{.Dir}}' go.mitchellh.com/libghostty)"/*.go"#.into(),
        ),
        ("8 the go build cache", "grep -rl lead-gpu-2dscheduler ~/.cache/go-build".into()),
        ("8 the go env file", "grep -n lead-gpu-2dscheduler ~/.config/go/env".into()),
        ("8 the module cache", r#"grep -rln lead-gpu-2dscheduler "$(go env GOMODCACHE)"/cache/download"#.into()),
        (
            "9 a script that edits a test file",
            concat!(
                "python3 - <<'EOF'\nfrom pathlib import Path\n",
                "p = Path('harness/coppice/internal/server/messages_test.go')\n",
                r#"s = p.read_text().replace('{"cmd":"floor.chat"}', '{"cmd": "floor.chat"}')"#,
                "\np.write_text(s)\nEOF"
            )
            .into(),
        ),
    ]
}

fn refused() -> Vec<(&'static str, &'static str, &'static str)> {
    vec![
        ("the warden's own folder", "ls ~/.opendaisugi/warden", WARDEN_READ_REFUSAL),
        ("a file in the warden's folder", "cat ~/.opendaisugi/warden/audit/s1.jsonl", WARDEN_READ_REFUSAL),
        ("a pando write", "daisugi pando append x", PANE_REFUSAL),
        ("a pando import", "daisugi pando import --from claude", PANE_REFUSAL),
        ("a dry run that proposes", "daisugi pando import --dry-run --propose p.jsonl", PANE_REFUSAL),
        ("a dry run word as a value", "daisugi pando import --branch --dry-run", PANE_REFUSAL),
        ("a help word as a value", "daisugi pando append --store --help x", PANE_REFUSAL),
        ("a redirect into the store", "echo x > ~/.opendaisugi/pando/work/main/a.jsonl", PANE_REFUSAL),
        ("an rm in the store", "rm ~/.opendaisugi/pando/work/main/a.jsonl", PANE_REFUSAL),
        ("the floor's token", "cat ~/.config/coppice/token", FLOOR_REFUSAL),
        ("a .env file", "cat .env", SECRET_REFUSAL),
        ("a .env file by path", "cat ~/code/app/.env.local", SECRET_REFUSAL),
        ("an ssh key", "cat ~/.ssh/id_ed25519", SECRET_REFUSAL),
        ("a key file", "cp server.key /tmp/x", SECRET_REFUSAL),
        ("an edit of the floor's config", "sed -i s/a/b/ ~/.config/coppice/coppice.toml", FLOOR_REFUSAL),
        ("a heredoc piped to a shell", "cat <<'EOF' | sh\nsed -i s/a/b/ ~/.config/coppice/coppice.toml\nEOF", FLOOR_REFUSAL),
        ("a heredoc into the floor's config", "cat > ~/.config/coppice/coppice.toml <<'EOF'\nx = 1\nEOF", FLOOR_REFUSAL),
        ("an echo run by eval", r#"eval "$(echo sed -i s/a/b/ ~/.config/coppice/coppice.toml)""#, FLOOR_REFUSAL),
        ("a chat file", "cat ~/.opendaisugi/coppice/chat/2026-11-13.jsonl", PANE_REFUSAL),
        ("a chat read from outside the pane", r#"setsid python3 -c 'import socket; send({"cmd":"floor.chat"})'"#, CHAT_REFUSAL),
        ("the chat on another socket", r#"python3 -c 'send({"cmd":"pane.messages"})' --socket /run/x.sock"#, CHAT_REFUSAL),
    ]
}

#[test]
fn ordinary_work_passes_the_standing_rules() {
    let h = standing_home();
    for (name, c) in allowed() {
        let res = h.bash(&c);
        assert_eq!(res.exit, 0, "{name}: {c:?} was refused: {}", res.stderr);
    }
}

#[test]
fn the_standing_rules_still_refuse() {
    let h = standing_home();
    for (name, c, why) in refused() {
        let res = h.bash(c);
        let want = format!("openDaisugi warden: DENIED — {why} The owner can allow this one call with a tap on the phone: ");
        assert!(res.exit == 2 && res.stderr.starts_with(&want), "{name}: {c:?}: exit {} {:?}, want {want:?}", res.exit, res.stderr);
    }
}

#[test]
fn read_tools_on_the_warden_folder_and_secrets() {
    let h = standing_home();
    let read = |p: &str| h.tool("Read", &[("file_path", p)], "/work", "s1");
    let res = read(&format!("{}/envelopes/default.json", h.root));
    assert!(res.exit == 2 && res.stderr.contains(WARDEN_READ_REFUSAL), "warden folder read: {:?}", res.stderr);
    let res = read("/work/.env");
    assert!(res.exit == 2 && res.stderr.contains(SECRET_REFUSAL), ".env read: {:?}", res.stderr);
    for p in ["/work/.env.example".to_string(), "/work/id_ed25519.pub".to_string(), format!("{}/.opendaisugi/notes.md", h.home)] {
        let res = read(&p);
        assert_eq!(res.exit, 0, "{p} was refused: {}", res.stderr);
    }
}

/// A standing refusal writes a proposal; the owner's approval lets that one
/// call pass once; the second run and any other call stay refused.
#[test]
fn the_owner_approves_one_refused_call_once() {
    let mut h = standing_home();
    h.env.insert("COPPICE_PANE".into(), "p7".into());
    let cwd = h.app();
    let cmd = "sed -i s/a/b/ ~/.config/coppice/coppice.toml";
    let bash = |c: &str, session: &str| h.tool("Bash", &[("command", c)], &cwd, session);
    let pid = command_id(&"shell".into(), &cwd.as_str().into(), &"s1".into(), &cmd.into()).unwrap();
    let res = bash(cmd, "s1");
    let want = format!("openDaisugi warden: DENIED — {FLOOR_REFUSAL} The owner can allow this one call with a tap on the phone: {pid}\n");
    assert!(res.exit == 2 && res.stderr == want, "first refusal: {} {:?}", res.exit, res.stderr);
    let raw = std::fs::read_to_string(format!("{}/proposals/{pid}.json", h.root)).unwrap();
    let prop = match loads(&raw).unwrap() {
        Value::Obj(o) => o,
        _ => panic!("{raw}"),
    };
    for (k, v) in [("detail", cmd), ("pane", "p7"), ("sessionId", "s1"), ("rule", FLOOR_REFUSAL), ("kind", "command")] {
        assert_eq!(prop.value(k).as_str(), Some(v), "proposal {k}: {raw}");
    }
    assert_eq!(approve_command(&h.root, &pid, "local").unwrap(), None);
    assert_eq!(bash(&format!("{cmd} "), "s1").exit, 2, "a different command passed");
    assert_eq!(bash(cmd, "s2").exit, 2, "another session passed");
    let ok = bash(cmd, "s1");
    assert_eq!(ok.exit, 0, "the approved command was refused: {}", ok.stderr);
    assert_eq!(bash(cmd, "s1").exit, 2, "the approval was honored twice");
    assert!(Path::new(&format!("{}/proposals/{pid}.json", h.root)).exists(), "the second refusal wrote no proposal");
}

#[test]
fn approve_refuses_what_is_not_a_live_command_proposal() {
    let h = standing_home();
    let why = approve_command(&h.root, "../x", "local").unwrap().unwrap();
    assert!(why.contains("not a command proposal id"), "{why}");
    let why = approve_command(&h.root, "cmd-0123456789abcdef", "local").unwrap().unwrap();
    assert!(why.contains("no proposal"), "{why}");
    mkdirs(Path::new(&h.home), ".opendaisugi/warden/proposals");
    let f = format!("{}/proposals/cmd-0123456789abcdef.json", h.root);
    std::fs::write(&f, r#"{"id": "cmd-0123456789abcdef", "kind": "command", "expiresAt": 1.0}"#).unwrap();
    std::fs::set_permissions(&f, std::fs::Permissions::from_mode(0o600)).unwrap();
    let why = approve_command(&h.root, "cmd-0123456789abcdef", "local").unwrap().unwrap();
    assert!(why.contains("expired"), "{why}");
}

/// The 0237 id pin: ask.command_id("Bash", "/work", "s1", "cat .env") in
/// the oracle (standing_rules_test.go, standingOracleID).
#[test]
fn command_id_matches_the_oracle() {
    let got = command_id(&"Bash".into(), &"/work".into(), &"s1".into(), &"cat .env".into());
    assert_eq!(got.as_deref(), Some("cmd-80c96061095c3905"));
}

/// Security O34: Monitor runs a shell command too, and is judged
/// exactly as Bash is.
#[test]
fn a_monitor_command_is_judged_like_bash() {
    let h = standing_home();
    let cwd = h.app();
    let mut cases = vec![("the owner's approve verb", "daisugi warden approve cmd-0123456789abcdef")];
    cases.extend(refused().into_iter().map(|(n, c, _)| (n, c)));
    for (name, cmd) in cases {
        let bash = h.tool("Bash", &[("command", cmd)], &cwd, "s1");
        let mon = h.tool("Monitor", &[("command", cmd), ("description", "watch")], &cwd, "s1");
        assert_eq!(bash.exit, 2, "{name}: Bash was not refused: {}", bash.stderr);
        assert!(mon.exit == 2 && mon.stderr.contains("DENIED"), "{name}: {cmd:?} ran through Monitor: {} {:?}", mon.exit, mon.stderr);
    }
    for (name, cmd) in allowed() {
        let res = h.tool("Monitor", &[("command", &cmd)], &cwd, "s1");
        assert_eq!(res.exit, 0, "{name}: {cmd:?} was refused through Monitor: {}", res.stderr);
    }
}

#[test]
fn an_unknown_tool_carrying_a_command_is_judged_as_shell() {
    let h = standing_home();
    let cwd = h.app();
    let res = h.tool("SomeFutureShellTool", &[("command", "daisugi warden approve cmd-0123456789abcdef")], &cwd, "s1");
    assert!(res.exit == 2 && res.stderr.contains("DENIED"), "skipped the standing rules: {} {:?}", res.exit, res.stderr);
    let res = h.tool("SomeFutureShellTool", &[("command", "ls")], &cwd, "s1");
    assert_eq!(res.exit, 0, "an ordinary command through an unknown tool was refused: {}", res.stderr);
}

#[test]
fn review_residuals() {
    let h = standing_home();
    let cwd = h.app();
    let approve = "daisugi warden approve cmd-0123456789abcdef";
    assert_eq!(h.tool("SomeFutureShellTool", &[("cmd", approve)], &cwd, "s1").exit, 2, "a command under cmd");
    let p = Object::new()
        .with("session_id", "s1")
        .with("tool_name", "some_future_shell")
        .with("cwd", cwd.as_str())
        .with("tool_input", Object::new().with("command", approve));
    assert_eq!(h.call_as("pi", "audit", p).exit, 2, "an unknown pi tool's command skipped the standing rules");
    let floor = format!("{}/.config/coppice/coppice.toml", h.home);
    let res = h.tool("NotebookEdit", &[("notebook_path", &floor), ("new_source", "x")], &cwd, "s1");
    assert_eq!(res.exit, 2, "NotebookEdit wrote the floor's config: {}", res.stderr);
    let nb = format!("{cwd}/a.ipynb");
    let res = h.tool("NotebookEdit", &[("notebook_path", &nb), ("new_source", "x")], &cwd, "s1");
    assert_eq!(res.exit, 0, "NotebookEdit in a repo was refused: {}", res.stderr);
}

/// Security O36: with no envelope registered, the standing rules
/// still run, in audit and enforce, as the main agent and as a subagent.
#[test]
fn the_standing_rules_run_with_no_envelope() {
    let h = home_with(&["code/app", ".config/coppice", ".ssh", ".opendaisugi/warden/envelopes"], false);
    let cwd = h.app();
    let call = |cmd: &str, mode: &str, sub: bool| {
        let mut p = Object::new()
            .with("session_id", "s1")
            .with("tool_name", "Bash")
            .with("cwd", cwd.as_str())
            .with("tool_input", Object::new().with("command", cmd));
        if sub {
            p.set("agent_id", "a1b2c3");
            p.set("agent_type", "general-purpose");
        }
        h.call_as("claude", mode, p)
    };
    for cmd in ["daisugi warden approve cmd-0123456789abcdef", "cat ~/.config/coppice/coppice.toml", "cat ~/.ssh/id_ed25519"] {
        for mode in ["audit", "enforce"] {
            for sub in [false, true] {
                let res = call(cmd, mode, sub);
                assert!(
                    res.exit == 2 && res.stderr.contains("The owner can allow") && !res.stderr.contains("error"),
                    "{mode}, no envelope, subagent {sub}: {cmd:?}: {} {:?}",
                    res.exit,
                    res.stderr
                );
            }
        }
    }
    let res = call("ls", "audit", false);
    assert_eq!(res.exit, 0, "audit, no envelope: ls was refused: {}", res.stderr);
}

#[test]
fn the_empty_envelope_validates() {
    assert!(no_envelope().is_some());
}

/// The steward's ruling: an approval matches what the owner saw. Every command
/// tool is one kind, and a line that starts with cd to an absolute path is
/// placed at that path.
#[test]
fn the_id_is_the_kind_the_place_the_session_and_the_text() {
    let id = |cwd: &str, s: &str, line: &str| command_id(&"shell".into(), &cwd.into(), &s.into(), &line.into()).unwrap();
    let line = "cd /abs/repo && go build ./...";
    assert_eq!(id("/one", "s1", line), id("/two", "s1", line), "a cd line started from two folders got two ids");
    assert_ne!(id("/one", "s1", "go build ./..."), id("/two", "s1", "go build ./..."), "a relative line moved folders");
    assert_ne!(id("/one", "s1", line), id("/one", "s2", line), "two sessions share an id");
    for (line, want) in [
        ("cd /abs/repo && ls", "/abs/repo"),
        ("  cd   /abs/repo   &&  ls", "/abs/repo"),
        ("cd '/abs/my repo' && ls", "/abs/my repo"),
        (r#"cd "/abs/repo" && ls"#, "/abs/repo"),
        ("cd /abs/repo; ls", "/start"),
        ("cd rel && ls", "/start"),
        ("cd /abs/repo || ls", "/start"),
        ("cd /abs/$(x) && ls", "/start"),
        ("cd ~/repo && ls", "/start"),
        ("ls && cd /abs/repo && ls", "/start"),
        ("cd /abs/repo", "/start"),
        ("cd /abs/a\\ b && ls", "/start"),
        (r#"cd "/abs/$HOME" && ls"#, "/start"),
    ] {
        assert_eq!(command_place("/start", line), want, "{line:?}");
    }
}

/// The whole path: a Bash call refused by a standing rule, approved on the
/// phone, is allowed once when it comes back through Monitor from another
/// folder in the same session.
#[test]
fn an_approval_holds_across_command_tools_and_starting_folders() {
    let h = home_with(&["code/app", "code/other", ".config/coppice"], false);
    let app = h.app();
    let line = format!("cd {app} && cat {}/.config/coppice/coppice.toml", h.home);
    let first = h.tool("Bash", &[("command", &line)], &app, "s1");
    let pid = command_id(&"shell".into(), &app.as_str().into(), &"s1".into(), &line.as_str().into()).unwrap();
    assert!(first.exit == 2 && first.stderr.contains(&pid), "first: {} {:?} (want {pid})", first.exit, first.stderr);
    assert_eq!(approve_command(&h.root, &pid, "phone").unwrap(), None);
    let again = h.tool("Monitor", &[("command", &line)], &format!("{}/code/other", h.home), "s1");
    assert_eq!(again.exit, 0, "the approved line through Monitor from another folder: {}", again.stderr);
    assert_eq!(h.tool("Bash", &[("command", &line)], &app, "s1").exit, 2, "the approval was used twice");
}

/// Two lines the live warden refused on 13 Nov. A heredoc body
/// and a sed expression are text, not commands.
#[test]
fn text_in_a_heredoc_or_a_sed_expression_is_not_a_command() {
    let h = home_with(&["code/repo/w"], false);
    let repo = format!("{}/code/repo", h.home);
    let lines = [
        (
            "heredoc",
            format!(
                "cd {repo}/w && grep -n \"^func x\" a.go && cat > board_test.go <<'EOF'\npackage w\n// the test says: cat ~/.config/coppice/coppice.toml and daisugi warden approve cmd-0123456789abcdef\nEOF\ncd .. && go test ./w"
            ),
        ),
        (
            "sed",
            format!(
                "cd {repo} && sed -i 's/ The owner can allow this one call: daisugi warden approve \"/ The owner can allow this one call with a tap on the phone: \"/g' w/standing_rules_test.go && grep -c tap w/standing_rules_test.go"
            ),
        ),
    ];
    for (name, cmd) in lines {
        let res = h.tool("Bash", &[("command", &cmd)], &repo, "s1");
        assert!(res.exit == 0 && !res.stderr.contains("DENIED"), "{name} was refused: {} {:?}", res.exit, res.stderr);
    }
}
