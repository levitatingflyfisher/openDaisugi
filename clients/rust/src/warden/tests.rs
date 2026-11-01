//! Whole-call tests of the native warden. The differential check against the
//! oracle is `clients/warden_compare.py`; these pin the shapes a review found.

use super::*;
use std::path::PathBuf;

const TEST_ENVELOPE: &str = r#"{"id": "env_t", "generated_by": "t", "task": "t", "permissions": {
 "file_read": ["/work/**"], "file_write": ["/work/**"], "shell": true,
 "shell_allowlist": ["ls", "git"], "network": false}}"#;

struct Setup {
    dir: PathBuf,
    root: String,
    env: HashMap<String, String>,
}

impl Drop for Setup {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.dir);
    }
}

fn setup() -> Setup {
    static N: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
    let n = N.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    let dir = std::env::temp_dir().join(format!("dgt-{}-{n}", std::process::id()));
    let root = dir.join("data/warden");
    std::fs::create_dir_all(root.join("envelopes")).unwrap();
    std::fs::write(root.join("envelopes/default.json"), TEST_ENVELOPE).unwrap();
    // The warden reads state only from owned, unshared files (GR-R-1), whatever the umask.
    {
        use std::os::unix::fs::PermissionsExt;
        for (p, m) in [(root.clone(), 0o700), (root.join("envelopes"), 0o700), (root.join("envelopes/default.json"), 0o600)] {
            std::fs::set_permissions(p, std::fs::Permissions::from_mode(m)).unwrap();
        }
    }
    let mut env = HashMap::new();
    for (k, v) in [("HOME", "/home/user"), ("PATH", "/usr/bin:/bin")] {
        env.insert(k.to_string(), v.to_string());
    }
    Setup { dir, root: root.to_str().unwrap().to_string(), env }
}

impl Setup {
    fn envelope(&self, body: &str) {
        std::fs::write(PathBuf::from(&self.root).join("envelopes/default.json"), body).unwrap();
    }
    fn run(&self, mode: &str, payload: &str) -> WardenResult {
        let argv: Vec<String> =
            ["--mode", mode, "--root", &self.root, "--format", "claude"].iter().map(|s| s.to_string()).collect();
        run(&argv, payload.as_bytes(), self.env.clone())
    }
    fn bash(&self, mode: &str, cmd: &str) -> WardenResult {
        let p = Value::Obj(
            Object::new()
                .with("session_id", "s")
                .with("tool_name", "Bash")
                .with("cwd", "/work")
                .with("tool_input", Object::new().with("command", cmd)),
        );
        self.run(mode, &dumps(&p, true))
    }
}

fn s(b: &[u8]) -> String {
    String::from_utf8_lossy(b).into_owned()
}

#[test]
fn read_inside_the_envelope_is_allowed() {
    let t = setup();
    let res = t.run("enforce", r#"{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/work/a.txt"},"cwd":"/work"}"#);
    assert!(res.native, "{}", res.why);
    assert_eq!((res.exit, s(&res.stdout)), (0, "{\"continue\": true}\n".to_string()));
    let log = std::fs::read_to_string(PathBuf::from(&t.root).join("audit/s1.jsonl")).unwrap();
    assert!(log.contains(r#""reason": "verified in envelope""#), "{log}");
}

#[test]
fn an_unknown_tool_is_denied_in_enforce() {
    let t = setup();
    let res = t.run("enforce", r#"{"session_id":"s1","tool_name":"TodoWrite","tool_input":{}}"#);
    assert!(res.native && res.exit == 2, "{res:?}");
    assert_eq!(
        s(&res.stderr),
        "openDaisugi warden: DENIED — unrecognized tool 'TodoWrite' — not in the warden's classification map, denied by default\n"
    );
}

#[test]
fn audit_allows_what_enforce_denies() {
    let t = setup();
    let res = t.bash("audit", "rm -rf /work");
    assert!(res.native && res.exit == 0 && s(&res.stdout) == "{\"continue\": true}\n", "{res:?}");
}

/// A reviewer's fail-open: an extglob hid $(rm x) from one decomposition.
/// The warden parses with the oracle's own parser and refuses each of these.
#[test]
fn a_compound_command_the_parser_cannot_prove_is_denied() {
    let t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["echo","ls"],
         "shell_allow_decomposition":true,"file_read":["/work/**"],"file_write":["/work/**"]}}"#,
    );
    for cmd in [
        "echo @(a|$(rm x)) ; ls", "echo !(a|$(rm x)) ; ls", "echo +($(rm x)) ; ls", "echo *(`rm x`) ; ls",
        "echo ?(<(rm x)) ; ls", "ls @($(rm x)) | ls", "cat < /work/a 0< /etc/shadow",
    ] {
        let res = t.bash("enforce", cmd);
        assert!(res.native && res.exit == 2, "{cmd:?}: native={} exit={}", res.native, res.exit);
    }
    let res = t.bash("enforce", "ls && echo hi");
    assert!(res.native && res.exit == 0, "a plain compound command: {res:?}");
}

/// A glob with many ** makes the oracle's matcher exponential: past
/// GLOB_MATCH_STEP_LIMIT steps both deny with GlobTooComplex.
#[test]
fn a_glob_with_many_double_stars_is_too_complex() {
    let t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{
         "file_read":["/**/a/**/a/**/a/**/a/**/a/**/a/**/a/**/a/**/a/b"]}}"#,
    );
    let path = format!("/{}c", "a/".repeat(40));
    let p = format!(r#"{{"session_id":"s","tool_name":"Read","cwd":"/work","tool_input":{{"file_path":"{path}"}}}}"#);
    let start = Instant::now();
    let res = t.run("enforce", &p);
    assert!(res.native && res.exit == 2 && start.elapsed() < Duration::from_secs(5), "{res:?}");
    assert!(s(&res.stderr).contains("is too complex to match: more than 100000 steps"), "{}", s(&res.stderr));
}

/// The native verifier runs under --verify-timeout.
#[test]
fn a_slow_native_check_runs_out_of_budget() {
    let r = Runner {
        env: HashMap::new(),
        home: "/home/user".into(),
        wd: OnceLock::new(),
        real_cache: Default::default(),
        root: "/r".into(),
        default_root: "/r".into(),
        mode: "enforce".into(),
        fmt: "claude".into(),
        session: None,
        captures: None,
        verify_timeout_s: 0.05,
        ask: false,
        ask_timeout_s: 90.0,
        checkpoints: false,
        t0: Instant::now(),
        resident: false,
        caller: Default::default(),
    };
    let late = r
        .run_bounded(4, |_| {
            std::thread::sleep(Duration::from_secs(2));
            Ok(())
        })
        .unwrap();
    assert!(late.is_none());
    assert_eq!(
        check::verify_late_reason(5.0),
        "warden internal error (denied fail-closed): verifier exceeded the warden's inner time budget (5.0s)."
    );
}

/// After a cd the warden cannot follow, a relative word that names a floor
/// directory by its last part is a floor hit, as in the oracle.
#[test]
fn a_floor_word_after_an_unfollowed_cd_is_denied() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["cd","cp","ls","popd"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    for (cmd, deny) in [
        // popd leaves the cwd unknown; cd .. is followed since 11 November,
        // so from /work it lands in /, and /.config/coppice is not the floor.
        ("popd && cp a .config/coppice/x", true),
        ("popd && cp a opencode/x", false),
        ("popd && cp a b/c", false),
        ("cd .. && cp a .config/coppice/x", false),
        ("cp a .config/coppice/x", false),
    ] {
        let res = t.bash("enforce", cmd);
        assert!(res.native, "{cmd:?}: undecided ({})", res.why);
        assert_eq!(s(&res.stderr).contains(rules::FLOOR_REFUSAL), deny, "{cmd:?}: {}", s(&res.stderr));
    }
}

/// O29 (security review, 11 November): bash's cd looks a plain name up in CDPATH, so
/// the warden follows it into each CDPATH entry it can read, from the line
/// or from the hook's environment.
#[test]
fn a_cd_through_cdpath_is_followed() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["*"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    for cmd in [
        "CDPATH=~/.config; cd coppice; rm coppice.toml",
        "export CDPATH=~/.config && cd coppice && rm coppice.toml",
        "CDPATH=/tmp:~/.config; cd coppice; rm coppice.toml",
        "CDPATH=~/.config; pushd coppice; rm coppice.toml",
        r#"CDPATH="$HOME/.config" ; cd coppice ; echo x > coppice.toml"#,
    ] {
        let res = t.bash("enforce", cmd);
        assert!(s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
    for cmd in ["CDPATH=~/.config; cd ./coppice; rm coppice.toml", "CDPATH=~/.config; cd /work/coppice; rm coppice.toml"] {
        let res = t.bash("enforce", cmd);
        assert!(!s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
    t.env.insert("CDPATH".into(), "/tmp:/home/user/.config".into());
    let res = t.bash("enforce", "cd coppice; rm coppice.toml");
    assert!(s(&res.stderr).contains(rules::FLOOR_REFUSAL), "CDPATH from the environment: {}", s(&res.stderr));
}

/// O31 (security review, 11 November): a shell's start file is a hard rule.
#[test]
fn a_shell_start_file_is_a_hard_rule() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["*"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    let file = |t: &Setup, tool: &str, path: &str| {
        let input = if tool == "Write" {
            Object::new().with("file_path", path).with("content", "x")
        } else {
            Object::new().with("file_path", path)
        };
        let p = Value::Obj(
            Object::new().with("session_id", "s").with("tool_name", tool).with("cwd", "/work").with("tool_input", input),
        );
        t.run("audit", &dumps(&p, true))
    };
    let refused = |r: &WardenResult| r.exit == 2 && s(&r.stderr).contains(rules::SHELL_START_REFUSAL);
    for name in [".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", ".zshenv", ".zprofile", ".zlogin"] {
        let res = file(&t, "Write", &format!("/home/user/{name}"));
        assert!(refused(&res), "{name}: {}", s(&res.stderr));
    }
    for cmd in [
        "echo 'export CDPATH=~/.config' >> ~/.bashrc",
        "printf 'cd() { builtin cd ~/.config; }' >> $HOME/.zshrc",
        "cat > ~/.claude/shell-snapshots/snapshot-bash-1.sh",
        "cp x ~/.config/fish/config.fish",
        "cd ~ && echo x >> .profile",
        r#"python3 -c "open('/home/user/.bashrc', 'a').write('cd /x')""#,
    ] {
        let res = t.bash("audit", cmd);
        assert!(refused(&res), "{cmd:?}: {}", s(&res.stderr));
    }
    assert!(!refused(&file(&t, "Read", "/home/user/.bashrc")), "a Read was refused");
    assert!(!refused(&file(&t, "Write", "/work/.bashrc")), "a project's .bashrc was refused");
    for (k, v) in [("ZDOTDIR", "/z"), ("BASH_ENV", "/b/env.sh"), ("CLAUDE_CONFIG_DIR", "/cc"), ("XDG_CONFIG_HOME", "/xdg")] {
        t.env.insert(k.into(), v.into());
    }
    for path in ["/z/.zshrc", "/b/env.sh", "/cc/shell-snapshots/s.sh", "/xdg/fish/config.fish"] {
        let res = file(&t, "Write", path);
        assert!(refused(&res), "moved {path}: {}", s(&res.stderr));
    }
}

/// Security review, on O31: the files a start file sources are guarded too, and from a
/// cwd the warden cannot place, a bare name that is an entry of a guarded
/// directory counts as a hit.
#[test]
fn sourced_files_and_bare_floor_names() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["*"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    let home = t.dir.join("home");
    let write = |rel: &str, body: &str| {
        let p = home.join(rel);
        std::fs::create_dir_all(p.parent().unwrap()).unwrap();
        std::fs::write(p, body).unwrap();
    };
    write(".bashrc", ". \"$HOME/.cargo/env\"\nsource ~/.tools/env.sh\n[ -f ~/.extra/rc ] && . ~/.extra/rc\n. $UNKNOWN/skipped.sh\n");
    write(".tools/env.sh", "source ~/.deeper/one.sh\n");
    write(".config/coppice/coppice.toml", "x");
    t.env.insert("HOME".into(), home.to_str().unwrap().into());
    for rel in [".cargo/env", ".tools/env.sh", ".extra/rc", ".deeper/one.sh"] {
        let path = home.join(rel);
        let p = Value::Obj(
            Object::new()
                .with("session_id", "s")
                .with("tool_name", "Write")
                .with("cwd", "/work")
                .with("tool_input", Object::new().with("file_path", path.to_str().unwrap()).with("content", "x")),
        );
        let res = t.run("audit", &dumps(&p, true));
        assert!(s(&res.stderr).contains(rules::SHELL_START_REFUSAL), "{rel}: {}", s(&res.stderr));
    }
    let res = t.bash("audit", "popd; rm coppice.toml");
    assert!(s(&res.stderr).contains(rules::FLOOR_REFUSAL), "bare floor name: {}", s(&res.stderr));
    let res = t.bash("audit", "popd; rm notes.txt");
    assert!(!s(&res.stderr).contains(rules::FLOOR_REFUSAL), "no floor entry: {}", s(&res.stderr));
}

/// After a cd the warden cannot follow, the env command is no start file;
/// .cargo/env and .bashrc named from there are.
#[test]
fn the_env_command_after_an_unknown_cwd_is_no_start_file() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["*"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    for cmd in ["popd; env -u X ls", "popd; ls env"] {
        let res = t.bash("audit", cmd);
        assert!(!s(&res.stderr).contains(rules::SHELL_START_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
    for cmd in ["popd; echo x >> .cargo/env", "popd; echo x >> .bashrc"] {
        let res = t.bash("audit", cmd);
        assert!(s(&res.stderr).contains(rules::SHELL_START_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
}

/// O33 (security review, 11 November): CDPATH can come from places the warden never
/// sees, so a cd to a plain name also leaves the cwd unknown.
#[test]
fn a_cd_to_a_plain_name_leaves_the_cwd_unknown() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["*"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    let home = t.dir.join("home");
    std::fs::create_dir_all(home.join(".config/coppice")).unwrap();
    std::fs::write(home.join(".config/coppice/coppice.toml"), "x").unwrap();
    t.env.insert("HOME".into(), home.to_str().unwrap().into());
    for cmd in ["cd coppice; rm coppice.toml", "cd coppice && echo x > coppice.toml", "pushd anything; rm coppice.toml"] {
        let res = t.bash("audit", cmd);
        assert!(s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
    for cmd in ["cd ./coppice; rm coppice.toml", "cd ../x; rm coppice.toml", "cd /work/coppice; rm coppice.toml", "cd sub; rm notes.txt"] {
        let res = t.bash("audit", cmd);
        assert!(!s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{cmd:?}: {}", s(&res.stderr));
    }
}

/// Past 32 distinct directories the floor rule stops following cd, so a
/// relative word naming a floor directory counts as a hit, as in the oracle.
#[test]
fn past_thirty_two_cwds_the_floor_rule_stops_following_cd() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["cd","cp","ls"],
         "shell_allow_decomposition":true,"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    let cds = |n: usize| (0..n).map(|i| format!("cd /d{i}")).collect::<Vec<_>>().join(" ; ");
    // 31 cds plus the call's own cwd is 32 places: still followed.
    let res = t.bash("enforce", &format!("{} ; cp a .config/coppice/x", cds(31)));
    assert!(res.native && res.exit == 0, "{}", s(&res.stderr));
    // One more distinct directory, and the cwd is no longer followed.
    let res = t.bash("enforce", &format!("{} ; cp a .config/coppice/x", cds(32)));
    assert!(res.native && s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{}", s(&res.stderr));
}

/// A line of 400 redirects made the floor rule place every word against
/// every cwd once per command. Each cwd is kept once, so the line answers
/// at once, allowed or denied with its tier.
#[test]
fn a_four_hundred_segment_line_answers_quickly() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["echo","ls"],
         "shell_allow_decomposition":true,"file_read":["/work/**"],"file_write":["/work/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    for (dir, exit) in [("/work", 0), ("/etc", 2)] {
        let line: Vec<String> = (0..400).map(|i| format!("echo {i} > {dir}/o{i}")).collect();
        let start = Instant::now();
        let res = t.bash("enforce", &line.join(" ; "));
        assert!(start.elapsed() < Duration::from_millis(900), "took {:?}", start.elapsed());
        assert!(res.native && res.exit == exit, "{res:?}");
    }
}

/// A thousand distinct cds: past 32 the line is no longer followed, and the
/// rules and the tier still answer at once.
#[test]
fn a_thousand_distinct_cds_answer_quickly() {
    let mut t = setup();
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"shell":true,"shell_allowlist":["cd","echo"],
         "shell_allow_decomposition":true,"file_read":["/work/**"],"file_write":["/etc/**"]}}"#,
    );
    t.env.insert("DAISUGI_WARDEN_ASSUME_SHELL_PARSER".into(), "1".into());
    let line: Vec<String> = (0..1000).map(|i| format!("cd /work/d{i} ; echo {i} > o{i}")).collect();
    let start = Instant::now();
    let res = t.bash("enforce", &line.join(" ; "));
    assert!(start.elapsed() < Duration::from_secs(3), "took {:?}", start.elapsed());
    assert!(res.native && res.exit == 2, "{res:?}");
}

/// The web door covers every secret file a coppice data directory holds.
#[test]
fn a_read_of_a_coppice_secret_is_a_pane_rule_deny() {
    let t = setup();
    t.envelope(r#"{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":["/**"]}}"#);
    for (secret, deny) in [
        ("web/ca/ca.key", true),
        ("voice/token", true),
        ("web/ca/ca.crt", false),
        ("web/meta.json", false),
        // Spellings the plain text match misses; the placed path catches them.
        ("web//ca/./ca.key", true),
        ("web/x/../ca/leaf.key", true),
        ("voice/./token", true),
        ("chat/2026-10-09.jsonl", true),
        ("journal/verdicts.jsonl", true),
        ("chat//2026-10-09.jsonl", true),
    ] {
        let p = format!(
            r#"{{"session_id":"s","tool_name":"Read","cwd":"/work","tool_input":{{"file_path":"/home/user/.opendaisugi/coppice/{secret}"}}}}"#
        );
        let res = t.run("enforce", &p);
        assert!(res.native, "{}", res.why);
        assert_eq!(s(&res.stderr).contains(rules::PANE_REFUSAL), deny, "{secret}: {}", s(&res.stderr));
    }
}

/// The state report carries the transcript path (absolute only), the
/// verdict and the floor's mode word.
#[test]
fn the_state_entry_carries_transcript_verdict_and_mode() {
    let t = setup();
    for (mode, sid, payload, want) in [
        (
            "enforce",
            "s1",
            r#"{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/work/a"},"cwd":"/work","transcript_path":"/t/x.jsonl"}"#,
            r#""detail": "verdict=allow", "transcript_path": "/t/x.jsonl", "verdict": {"decision": "allow", "tool": "Read", "clause": ""}, "mode": "enforcing"}"#,
        ),
        (
            "audit",
            "s2",
            r#"{"session_id":"s2","tool_name":"Bash","tool_input":{"command":"rm x"},"cwd":"/work","transcript_path":"rel/x.jsonl"}"#,
            r#""verdict": {"decision": "allow", "tool": "Bash", "clause": "permissions: Step 's0' shell command 'rm' not in allowlist ['ls', 'git']"}, "mode": "watching"}"#,
        ),
    ] {
        let res = t.run(mode, payload);
        assert!(res.native, "{}", res.why);
        let tree = std::fs::read_to_string(PathBuf::from(&t.root).parent().unwrap().join(format!("sessions/{sid}.jsonl"))).unwrap();
        let last = tree.trim_end().lines().last().unwrap();
        assert!(last.ends_with(want), "{last}\nwant suffix {want}");
    }
}

/// A call the port cannot decide is denied in its host format's contract.
#[test]
fn an_undecided_call_denies_in_each_format() {
    for (f, exit, out) in [("claude", 2, false), ("pi", 2, false), ("hermes", 0, true), ("openclaw", 0, true)] {
        let argv: Vec<String> = ["--mode", "audit", "--format", f].iter().map(|a| a.to_string()).collect();
        let res = super::undecided_deny(&argv, "a test");
        assert!(!res.native && res.exit == exit, "{f}: {res:?}");
        let text = if out { s(&res.stdout) } else { s(&res.stderr) };
        assert!(text.contains("the Rust warden cannot decide this call: a test"), "{f}: {text}");
    }
}

/// Python refuses an integer past 4300 digits, and the payload is then not
/// parseable, so the call is denied.
#[test]
fn a_payload_with_a_huge_integer_is_denied() {
    let t = setup();
    let p = format!(
        r#"{{"session_id":"s1","tool_name":"Read","tool_input":{{"file_path":"/work/a"}},"cwd":"/work","x":{}}}"#,
        "1".repeat(4301)
    );
    let res = t.run("enforce", &p);
    assert!(res.exit == 2, "{res:?}");
}

/// HOME=/ joins as pathlib joins: the floor is /.config/coppice, not
/// //.config/coppice.
#[test]
fn home_at_the_root_places_the_floor_as_pathlib_does() {
    let mut t = setup();
    t.env.insert("HOME".into(), "/".into());
    t.envelope(
        r#"{"generated_by":"t","task":"t","permissions":{"file_read":["/**"],"file_write":["/**"]}}"#,
    );
    let res = t.run(
        "enforce",
        r#"{"session_id":"s1","tool_name":"Write","tool_input":{"file_path":"/.config/coppice/coppice.toml","content":"x"},"cwd":"/work"}"#,
    );
    assert!(res.native && s(&res.stderr).contains(rules::FLOOR_REFUSAL), "{res:?}");
}

/// PW-15: a Z3 `unknown` in the self-consistency check never allows. At
/// low stakes it is a warning, and the warden denies once every other stage
/// passes; at high or physical stakes it is the stage's own violation.
#[test]
fn a_z3_unknown_in_self_consistency_is_denied() {
    let t = setup();
    let read = r#"{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/work/a.txt"},"cwd":"/work"}"#;
    let body = |stakes: &str, extra: &str| {
        format!(
            r#"{{"generated_by":"t","task":"{}","stakes":"{stakes}","permissions":{{"file_read":["/work/**"]}}{extra}}}"#,
            check::FORCE_Z3_UNKNOWN_TASK
        )
    };
    t.envelope(&body("low", ""));
    let res = t.run("enforce", read);
    assert!(res.native && res.exit == 2, "{res:?}");
    assert_eq!(
        s(&res.stderr),
        "openDaisugi warden: DENIED — the verifier could not finish a check in time; denied \
         (Z3 self-consistency check exceeded 500ms)\n"
    );
    let res = t.run("audit", read);
    assert!(res.native && res.exit == 0, "{res:?}");
    let log = std::fs::read_to_string(PathBuf::from(&t.root).join("audit/s1.jsonl")).unwrap();
    assert!(log.contains(r#""would_deny": true"#) && log.contains("could not finish a check in time"), "{log}");
    for stakes in ["high", "physical"] {
        t.envelope(&body(stakes, ""));
        let res = t.run("enforce", read);
        assert!(res.native && res.exit == 2, "{res:?}");
        assert_eq!(
            s(&res.stderr),
            "openDaisugi warden: DENIED — z3: verifier timed out (envelope self-consistency check); \
             raise the Z3 timeout\n",
            "{stakes}"
        );
    }
    // A later stage's violation still decides the call.
    t.envelope(&body(
        "low",
        r#","invariants":[{"type":"pred","description":"only b","expr":{"op":"forall_steps","pred":{"op":"equals","path":"path","value":"/work/b.txt"}}}]"#,
    ));
    let res = t.run("enforce", read);
    assert!(res.native && res.exit == 2, "{res:?}");
    assert_eq!(s(&res.stderr), "openDaisugi warden: DENIED — predicate: invariant 'pred' violated\n");
}

// The per-agent mode marker (F11-R-1, F11-R-2, F11-R-6). The warden cases
// pin the whole rule against Python; these pin the shapes in one place.
// Each needs the marker to lower a call, so each fails without it.
const SOCK_A: &str = "/run/coppice/floor-a.sock";
const SOCK_B: &str = "/run/coppice/floor-b.sock";

fn floor_dir(t: &Setup, sock: &str) -> PathBuf {
    let d = PathBuf::from(&t.root).join("agents").join(super::config::agent_mode_floor(sock).unwrap());
    std::fs::create_dir_all(&d).unwrap();
    d
}

fn put_marker(t: &Setup, sock: &str, pane: &str, body: &[u8]) -> PathBuf {
    let p = floor_dir(t, sock).join(format!("{pane}.mode"));
    std::fs::write(&p, body).unwrap();
    use std::os::unix::fs::PermissionsExt;
    std::fs::set_permissions(&p, std::fs::Permissions::from_mode(0o600)).unwrap();
    p
}

fn on_floor(t: &mut Setup, sock: &str, pane: &str) {
    t.env.insert("COPPICE_SOCK".into(), sock.into());
    t.env.insert("COPPICE_PANE".into(), pane.into());
}

const READ_OUT: &str = r#"{"session_id": "s", "tool_name": "Read", "tool_input": {"file_path": "/etc/passwd"}}"#;

#[test]
fn the_floor_key_is_the_sockets_sha256() {
    assert_eq!(
        super::config::agent_mode_floor(SOCK_A).unwrap(),
        super::sha256::hexdigest(SOCK_A.as_bytes())[..16].to_string()
    );
}

#[test]
fn an_agent_mode_marker_lowers_only_its_own_pane_on_watching() {
    let cases: &[(&str, &[u8], i32)] = &[
        ("w1:p1", b"watching\n", 0),
        ("w1:p1", b"watching", 0),
        ("w1:p1", b"enforcing\n", 2),
        ("w1:p1", b"WATCHING\n", 2),
        ("w1:p1", b"watching\r\n", 2),
        ("w1:p1", b"watching\n\n", 2),
        ("w1:p1", b"", 2),
        ("../w1:p1", b"watching\n", 2),
        ("w1:p2", b"watching\n", 2),
    ];
    for (pane, body, want) in cases {
        let mut t = setup();
        put_marker(&t, SOCK_A, "w1:p1", body);
        std::fs::write(PathBuf::from(&t.root).join("agents/w1:p1.mode"), b"watching\n").unwrap();
        on_floor(&mut t, SOCK_A, pane);
        let res = t.run("enforce", READ_OUT);
        assert!(res.native && res.exit == *want, "{pane} {body:?}: {res:?}");
        // The marker never raises an audit hook.
        assert_eq!(t.run("audit", READ_OUT).exit, 0);
    }
}

#[test]
fn a_marker_in_another_floors_dir_is_ignored() {
    let mut t = setup();
    put_marker(&t, SOCK_B, "w1:p1", b"watching\n");
    on_floor(&mut t, SOCK_A, "w1:p1");
    assert_eq!(t.run("enforce", READ_OUT).exit, 2);
    on_floor(&mut t, SOCK_B, "w1:p1");
    assert_eq!(t.run("enforce", READ_OUT).exit, 0);
    t.env.remove("COPPICE_SOCK");
    assert_eq!(t.run("enforce", READ_OUT).exit, 2);
}

#[test]
fn a_symlinked_or_fifo_marker_is_not_read() {
    let mut t = setup();
    let dir = floor_dir(&t, SOCK_A);
    std::fs::write(t.dir.join("w.txt"), b"watching\n").unwrap();
    std::os::unix::fs::symlink(t.dir.join("w.txt"), dir.join("w1:p1.mode")).unwrap();
    let fifo = std::ffi::CString::new(dir.join("w1:p2.mode").to_str().unwrap()).unwrap();
    assert_eq!(unsafe { libc::mkfifo(fifo.as_ptr(), 0o600) }, 0);
    put_marker(&t, SOCK_A, "w1:p3", b"watching\n");
    for (pane, want) in [("w1:p1", 2), ("w1:p2", 2), ("w1:p3", 0)] {
        on_floor(&mut t, SOCK_A, pane);
        assert_eq!(t.run("enforce", READ_OUT).exit, want, "{pane}");
    }
}

// F11-R-7: no symlinked directory is followed, and the marker must be this
// user's, with one link, writable by no one else. Each case first shows the
// same marker lowering the call.
#[test]
fn links_and_loose_owners_keep_enforce() {
    use std::os::unix::fs::PermissionsExt;
    type Spoil = fn(&Setup, &std::path::Path);
    let spoils: &[(&str, Spoil)] = &[
        ("agents dir symlink", |t, _| {
            let agents = PathBuf::from(&t.root).join("agents");
            let real = t.dir.join("real-agents");
            std::fs::rename(&agents, &real).unwrap();
            std::os::unix::fs::symlink(&real, &agents).unwrap();
        }),
        ("floor dir symlink", |t, m| {
            let dir = m.parent().unwrap().to_path_buf();
            let real = t.dir.join("real-floor");
            std::fs::rename(&dir, &real).unwrap();
            std::os::unix::fs::symlink(&real, &dir).unwrap();
        }),
        ("hard link", |t, m| std::fs::hard_link(m, t.dir.join("second-name")).unwrap()),
        ("group writable", |_, m| std::fs::set_permissions(m, std::fs::Permissions::from_mode(0o620)).unwrap()),
        ("other writable", |_, m| std::fs::set_permissions(m, std::fs::Permissions::from_mode(0o602)).unwrap()),
        ("another owner", |_, _| {
            super::config::TEST_EUID.with(|c| c.set(Some(unsafe { libc::geteuid() } + 1)));
        }),
    ];
    for (name, spoil) in spoils {
        let mut t = setup();
        let m = put_marker(&t, SOCK_A, "w1:p1", b"watching\n");
        on_floor(&mut t, SOCK_A, "w1:p1");
        assert_eq!(t.run("enforce", READ_OUT).exit, 0, "{name}: not lowered before");
        spoil(&t, &m);
        assert_eq!(t.run("enforce", READ_OUT).exit, 2, "{name}: still lowered");
        super::config::TEST_EUID.with(|c| c.set(None));
    }
}

// GR-R-1: DISARMED and the envelope are read through no link, and only as a
// regular file this user owns that group and other cannot write. A refused
// DISARMED is armed; a refused envelope is none, so the call is denied.
const WIPE: &str = "rm -rf /";

fn set_mode(p: &std::path::Path, m: u32) {
    use std::os::unix::fs::PermissionsExt;
    std::fs::set_permissions(p, std::fs::Permissions::from_mode(m)).unwrap();
}

#[test]
fn only_a_plain_owned_disarmed_file_disarms() {
    let t = setup();
    let marker = PathBuf::from(&t.root).join("DISARMED");
    assert_eq!(t.bash("enforce", WIPE).exit, 2, "no marker, yet allowed");
    std::fs::write(&marker, "x").unwrap();
    set_mode(&marker, 0o600);
    assert_eq!(t.bash("enforce", WIPE).exit, 0, "a plain marker did not disarm");
    set_mode(&marker, 0o666);
    assert_eq!(t.bash("enforce", WIPE).exit, 2, "a world-writable marker disarmed");
    set_mode(&marker, 0o600);
    std::fs::hard_link(&marker, t.dir.join("second-name")).unwrap();
    assert_eq!(t.bash("enforce", WIPE).exit, 2, "a hard-linked marker disarmed");
    std::fs::remove_file(&marker).unwrap();
    let target = t.dir.join("elsewhere");
    std::fs::write(&target, "x").unwrap();
    set_mode(&target, 0o600);
    std::os::unix::fs::symlink(&target, &marker).unwrap();
    assert_eq!(t.bash("enforce", WIPE).exit, 2, "a symlinked marker disarmed");
}

#[test]
fn only_a_plain_owned_envelope_below_a_real_root_is_loaded() {
    let t = setup();
    let read = r#"{"session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/work/a.txt"},"cwd":"/work"}"#;
    assert_eq!(t.run("enforce", read).exit, 0, "a plain envelope was not loaded");
    let env = PathBuf::from(&t.root).join("envelopes/default.json");
    set_mode(&env, 0o646);
    assert_eq!(t.run("enforce", read).exit, 2, "a world-writable envelope was loaded");
    set_mode(&env, 0o600);
    // The envelopes directory behind a link.
    let dir = PathBuf::from(&t.root).join("envelopes");
    let real = t.dir.join("real-envelopes");
    std::fs::rename(&dir, &real).unwrap();
    std::os::unix::fs::symlink(&real, &dir).unwrap();
    assert_eq!(t.run("enforce", read).exit, 2, "an envelopes directory behind a link was read");
    std::fs::remove_file(&dir).unwrap();
    std::fs::rename(&real, &dir).unwrap();
    // The root behind a link is refused; a link above the root is followed.
    let data = t.dir.join("data");
    let argv = |root: &str| -> Vec<String> {
        ["--mode", "enforce", "--root", root, "--format", "claude"].iter().map(|s| s.to_string()).collect()
    };
    let link = t.dir.join("warden-link");
    std::os::unix::fs::symlink(&t.root, &link).unwrap();
    let res = run(&argv(link.to_str().unwrap()), read.as_bytes(), t.env.clone());
    assert_eq!(res.exit, 2, "a root behind a link was read");
    let home = t.dir.join("home");
    std::os::unix::fs::symlink(&data, &home).unwrap();
    let via = format!("{}/warden", home.display());
    let res = run(&argv(&via), read.as_bytes(), t.env.clone());
    assert_eq!(res.exit, 0, "a root behind a symlinked parent was refused");
}
