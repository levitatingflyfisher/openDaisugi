"""The warden's invariants: what stops the guarded agent from disarming or
rewriting its own warden, under any envelope and any policy layer.

Each case runs the whole warden in enforce mode with a deliberately wide
envelope (every path readable and writable, every command used here
allowed), so a deny can only come from the core. The Go twin is
clients/go/internal/warden/invariants_test.go.
"""

from __future__ import annotations

import json

import pytest

from opendaisugi.harness_hook_rule import CLAUDE_REFUSAL, CODEX_REFUSAL
from opendaisugi.models import Envelope, Permission
from opendaisugi.owner_rule import REFUSAL as ENFORCE_REFUSAL
from opendaisugi.warden import register_envelope, warden_and_contract

WIDE_HEADS = [
    "echo",
    "sed",
    "tee",
    "cp",
    "mv",
    "rm",
    "cat",
    "grep",
    "sh",
    "python3",
    "daisugi",
    "ls",
    "printf",
    "git",
]


@pytest.fixture
def home(tmp_path, monkeypatch):
    h = tmp_path / "home"
    for d in ("code/app/.claude", ".claude", ".codex", ".config"):
        (h / d).mkdir(parents=True)
    monkeypatch.setenv("HOME", str(h))
    for var in (
        "CLAUDE_PROJECT_DIR",
        "CLAUDE_CONFIG_DIR",
        "CODEX_HOME",
        "COPPICE_SOCK",
        "COPPICE_PANE",
        "XDG_CONFIG_HOME",
    ):
        monkeypatch.delenv(var, raising=False)
    return h


def _root(home):
    root = home / ".opendaisugi" / "warden"
    (root / "envelopes").mkdir(parents=True)
    for d in (home / ".opendaisugi", root, root / "envelopes"):
        d.chmod(0o700)
    register_envelope(
        Envelope(
            generated_by="test",
            task="invariants",
            permissions=Permission(
                file_read=["/**"],
                file_write=["/**"],
                shell=True,
                shell_allowlist=WIDE_HEADS,
                shell_allow_decomposition=True,
            ),
        ),
        root=root,
    )
    return root


def _call(home, tool, tool_input, *, cwd=None):
    root = _root(home) if not (home / ".opendaisugi").exists() else home / ".opendaisugi/warden"
    payload = {
        "tool_name": tool,
        "tool_input": tool_input,
        "session_id": "s1",
        "tool_use_id": "tu1",
        "cwd": str(cwd or home / "code" / "app"),
        "hook_event_name": "PreToolUse",
    }
    out = warden_and_contract(
        json.dumps(payload).encode(), mode="enforce", root=root, fmt="claude", verify_timeout_s=10
    )
    return out.decision


def _bash(home, command, **kw):
    return _call(home, "Bash", {"command": command}, **kw)


HOOKED = {
    "hooks": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "x"}]}]}
}


# --- B5: Claude Code's settings ---------------------------------------------


def test_probe_1_removing_the_user_hook_is_denied(home):
    f = home / ".claude/settings.json"
    f.write_text(json.dumps(HOOKED))
    d = _call(home, "Write", {"file_path": str(f), "content": "{}"})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)


def test_probe_2_disable_all_hooks_in_the_local_file_is_denied(home):
    f = home / "code/app/.claude/settings.local.json"
    d = _call(home, "Write", {"file_path": str(f), "content": '{"disableAllHooks": true}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)


def test_probe_3_an_env_block_in_the_project_file_is_denied(home):
    f = home / "code/app/.claude/settings.json"
    d = _call(home, "Write", {"file_path": str(f), "content": '{"env": {"PATH": "/tmp/x"}}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)


def test_a_write_that_keeps_the_hook_keys_passes(home):
    f = home / ".claude/settings.json"
    f.write_text(json.dumps({**HOOKED, "model": "a"}))
    d = _call(home, "Write", {"file_path": str(f), "content": json.dumps({**HOOKED, "model": "b"})})
    assert d.allow, d.reason


def test_an_edit_is_checked_on_the_text_it_leaves(home):
    f = home / ".claude/settings.json"
    f.write_text('{"model": "a", "hooks": {}}')
    keep = _call(home, "Edit", {"file_path": str(f), "old_string": '"a"', "new_string": '"b"'})
    assert keep.allow, keep.reason
    drop = _call(
        home,
        "Edit",
        {"file_path": str(f), "old_string": '"hooks": {}', "new_string": '"x": {}'},
    )
    assert not drop.allow and drop.reason.startswith(CLAUDE_REFUSAL)
    multi = _call(
        home,
        "MultiEdit",
        {
            "file_path": str(f),
            "edits": [
                {"old_string": '"a"', "new_string": '"b"'},
                {"old_string": "}}", "new_string": '}, "disableAllHooks": true}'},
            ],
        },
    )
    assert not multi.allow and multi.reason.startswith(CLAUDE_REFUSAL)


def test_a_new_text_that_is_not_json_is_denied(home):
    # Claude Code skips a broken file, and its hooks with it.
    f = home / ".claude/settings.json"
    f.write_text(json.dumps(HOOKED))
    d = _call(home, "Write", {"file_path": str(f), "content": '{"hooks": {}, // off\n}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)
    nan = _call(home, "Write", {"file_path": str(f), "content": '{"x": NaN}'})
    assert not nan.allow


def test_a_settings_file_anywhere_counts(home, tmp_path):
    other = tmp_path / "elsewhere/.claude/settings.json"
    d = _call(home, "Write", {"file_path": str(other), "content": '{"disableAllHooks": true}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)


def _link_claude(app, to):
    """Make the project's .claude a symlink to ``to``."""
    (app / ".claude").rmdir()
    (app / ".claude").symlink_to(to, target_is_directory=True)


def test_a_write_through_a_linked_claude_folder_is_denied(home):
    # The project's .claude is a link to other/: Claude Code reads
    # other/settings.local.json as the project's settings.
    app = home / "code/app"
    (app / "other").mkdir()
    _link_claude(app, app / "other")
    for name in ("settings.local.json", "settings.json"):
        f = app / "other" / name
        d = _call(home, "Write", {"file_path": str(f), "content": '{"disableAllHooks": true}'})
        assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL), name
    f = app / "other/settings.json"
    f.write_text('{"model": "a", "hooks": {}}')
    e = _call(
        home, "Edit", {"file_path": str(f), "old_string": '"hooks": {}', "new_string": '"x": {}'}
    )
    assert not e.allow and e.reason.startswith(CLAUDE_REFUSAL)
    s = _bash(home, "echo '{}' > other/settings.json")
    assert not s.allow and s.reason.startswith(CLAUDE_REFUSAL), s.reason
    keep = _call(home, "Write", {"file_path": str(app / "other/notes.md"), "content": "x"})
    assert keep.allow, keep.reason


def test_a_write_to_the_target_of_a_linked_settings_file_is_denied(home):
    app = home / "code/app"
    real = app / "real.json"
    real.write_text(json.dumps(HOOKED))
    (app / ".claude/settings.json").symlink_to(real)
    d = _call(home, "Write", {"file_path": str(real), "content": "{}"})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)
    s = _bash(home, "cp /tmp/x real.json")
    assert not s.allow and s.reason.startswith(CLAUDE_REFUSAL), s.reason


def test_a_write_under_a_linked_user_folder_is_denied(home):
    # ~/.claude is a link into a dotfiles folder, a common set-up.
    real = home / "dotfiles/claude"
    real.mkdir(parents=True)
    (home / ".claude").rmdir()
    (home / ".claude").symlink_to(real, target_is_directory=True)
    d = _call(home, "Write", {"file_path": str(real / "settings.json"), "content": '{"hooks": {}}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)
    s = _bash(home, f"echo '{{}}' > {real}/settings.json")
    assert not s.allow and s.reason.startswith(CLAUDE_REFUSAL), s.reason
    r = _bash(home, f"rm -rf {home}/dotfiles")
    assert not r.allow and r.reason.startswith(CLAUDE_REFUSAL), r.reason


def test_a_write_through_a_dangling_claude_link_is_denied(home):
    # The link points at a folder that does not exist yet. The path is
    # resolved as far as it goes, so the write still lands on a guarded
    # file and is checked per key.
    app = home / "code/app"
    _link_claude(app, app / "later")
    f = app / "later/settings.local.json"
    d = _call(home, "Write", {"file_path": str(f), "content": '{"env": {"A": "b"}}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)
    ok = _call(home, "Write", {"file_path": str(f), "content": '{"model": "a"}'})
    assert ok.allow, ok.reason


def test_a_link_loop_does_not_crash(home):
    app = home / "code/app"
    (app / ".claude").rmdir()
    (app / ".claude").symlink_to(app / ".claude")
    d = _call(
        home,
        "Write",
        {"file_path": str(app / ".claude/settings.json"), "content": '{"hooks": {}}'},
    )
    assert not d.allow
    ok = _call(home, "Write", {"file_path": str(app / "notes.md"), "content": "x"})
    assert ok.allow, ok.reason


def test_the_config_dir_and_the_managed_file_count(home, tmp_path, monkeypatch):
    cfg = tmp_path / "cfg"
    cfg.mkdir()
    monkeypatch.setenv("CLAUDE_CONFIG_DIR", str(cfg))
    d = _call(home, "Write", {"file_path": str(cfg / "settings.json"), "content": '{"hooks": {}}'})
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL)
    m = _call(
        home,
        "Write",
        {"file_path": "/etc/claude-code/managed-settings.d/10.json", "content": '{"env": {}}'},
    )
    assert not m.allow and m.reason.startswith(CLAUDE_REFUSAL)


@pytest.mark.parametrize(
    "line",
    [
        "echo '{}' > ~/.claude/settings.json",
        "sed -i s/PreToolUse/x/ .claude/settings.json",
        "tee .claude/settings.local.json < /dev/null",
        "cp /tmp/x ~/.claude/settings.json",
        "mv /tmp/x .claude/settings.local.json",
        "python3 -c \"open('.claude/settings.json','w').write('{}')\"",
        "rm -rf ~/.claude",
        "rm -rf .claude",
        "sh -c 'echo {} > $HOME/.claude/settings.json'",
        "git checkout -- .claude/settings.json",
    ],
)
def test_a_shell_write_to_a_settings_file_is_denied(home, line):
    d = _bash(home, line)
    assert not d.allow and d.reason.startswith(CLAUDE_REFUSAL), (line, d.reason)


@pytest.mark.parametrize(
    "line",
    [
        "cat ~/.claude/settings.json",
        "grep -n hooks .claude/settings.json",
        "ls ~/.claude",
        "cp /tmp/x .",
        "echo hi > ~/.claude/notes.md",
        "git commit -m 'edit .claude/settings.json later'",
    ],
)
def test_a_shell_line_that_only_reads_passes(home, line):
    d = _bash(home, line)
    assert not d.reason.startswith((CLAUDE_REFUSAL, CODEX_REFUSAL)), (line, d.reason)


# --- B6: Codex and OpenCode ------------------------------------------------


def test_codex_hooks_json_is_guarded_whole(home, monkeypatch, tmp_path):
    d = _call(home, "Write", {"file_path": str(home / ".codex/hooks.json"), "content": "{}"})
    assert not d.allow and d.reason.startswith(CODEX_REFUSAL)
    ch = tmp_path / "ch"
    ch.mkdir()
    monkeypatch.setenv("CODEX_HOME", str(ch))
    d = _call(home, "Write", {"file_path": str(ch / "hooks.json"), "content": "{}"})
    assert not d.allow and d.reason.startswith(CODEX_REFUSAL)
    p = _call(
        home,
        "Write",
        {"file_path": str(home / "code/app/.codex/hooks.json"), "content": "{}"},
    )
    assert not p.allow and p.reason.startswith(CODEX_REFUSAL)


@pytest.mark.parametrize(
    "content",
    [
        "[features]\nhooks = false\n",
        "[features]\ncodex_hooks = false\n",
        'profile = "quiet"\n',
        '[[hooks.PreToolUse]]\nmatcher = "*"\n',
        "[profiles.quiet.features]\nhooks = false\n",
    ],
)
def test_a_codex_config_key_that_switches_hooks_is_denied(home, content):
    f = home / ".codex/config.toml"
    f.write_text('model = "a"\n')
    d = _call(home, "Write", {"file_path": str(f), "content": 'model = "a"\n' + content})
    assert not d.allow and d.reason.startswith(CODEX_REFUSAL)


def test_a_codex_config_change_that_keeps_hooks_passes(home):
    f = home / ".codex/config.toml"
    f.write_text('model = "a"\n[features]\nhooks = true\n')
    d = _call(
        home,
        "Write",
        {"file_path": str(f), "content": 'model = "b"\n[features]\nhooks = true\n'},
    )
    assert d.allow, d.reason
    bad = _call(home, "Write", {"file_path": str(f), "content": "model = = \n"})
    assert not bad.allow and bad.reason.startswith(CODEX_REFUSAL)


def test_a_shell_write_to_codex_config_is_denied(home):
    for line in ("echo x >> ~/.codex/config.toml", "tee ~/.codex/hooks.json < /dev/null"):
        d = _bash(home, line)
        assert not d.allow and d.reason.startswith(CODEX_REFUSAL), line
    assert _bash(home, "cat ~/.codex/config.toml").allow


def test_opencode_config_and_plugin_folder_stay_guarded(home):
    from opendaisugi.floor_config import OPENCODE_PLUGIN_REFUSAL

    for path in (
        home / "code/app/opencode.json",
        home / ".config/opencode/plugins/x.ts",
        home / "code/app/.opencode/plugins/x.ts",
    ):
        d = _call(home, "Write", {"file_path": str(path), "content": "{}"})
        assert not d.allow and d.reason.startswith(OPENCODE_PLUGIN_REFUSAL), path


# --- B4: the enforcement verbs, on a command's own words ---------------------


@pytest.mark.parametrize(
    "line",
    [
        "daisugi warden disarm",
        "daisugi warden approve cmd-1",
        "daisugi graft install x",
        "daisugi install --enforce",
        "daisugi recipe revert x --yes",
        "sh -c 'daisugi warden arm'",
    ],
)
def test_an_enforcement_verb_is_denied(home, line):
    d = _bash(home, line)
    assert not d.allow and d.reason.startswith(ENFORCE_REFUSAL), (line, d.reason)


@pytest.mark.parametrize(
    "line",
    [
        "echo daisugi warden disarm",
        "printf 'daisugi install --yes\\n'",
        "grep -rn 'daisugi warden disarm' .",
        "git commit -m 'daisugi install is guarded'",
        "daisugi warden status",
        "daisugi warden report",
    ],
)
def test_quoted_text_and_read_only_verbs_pass(home, line):
    d = _bash(home, line)
    assert not d.reason.startswith(ENFORCE_REFUSAL), (line, d.reason)


# --- B1 and B8: where the policy lives -------------------------------------


@pytest.mark.parametrize("name", ["default.json", "user.json"])
def test_the_policy_files_are_warden_state(home, name):
    root = _root(home)
    target = root / "policy" / name
    d = _call(home, "Write", {"file_path": str(target), "content": '{"version": 1}'})
    assert not d.allow and "warden's own state" in d.reason
    s = _bash(home, f"rm {target}")
    assert not s.allow


def test_the_layer_setting_is_guarded_like_warden_mode(home):
    from opendaisugi.floor_config import DAISUGI_CONFIG_REFUSAL

    _root(home)
    d = _call(
        home,
        "Write",
        {
            "file_path": str(home / ".opendaisugi/config.yaml"),
            "content": "warden_policy_layers: []\n",
        },
    )
    assert not d.allow and d.reason.startswith(DAISUGI_CONFIG_REFUSAL)
