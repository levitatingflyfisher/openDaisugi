"""One PreToolUse process per tool call (cut card row 7, budget B9).

When install writes both the capture and the warden component for Claude
Code, the warden hook carries ``--captures-root`` and writes the capture
record itself, so one process runs per tool call, not two. The capture
record a call leaves is the one ``daisugi hook record`` writes."""

from __future__ import annotations

import json
import re
import time

from opendaisugi.config import is_record_hook, warden_hook_args
from opendaisugi.hook import record_call
from opendaisugi.install import ClaudeCodeRuntime, Layer, uninstall
from opendaisugi.warden import DEFAULT_WARDEN_ROOT, run_argv


def _pre(home):
    settings = json.loads((home / ".claude" / "settings.json").read_text())
    return settings["hooks"]["PreToolUse"]


def _commands(entries):
    return [h["command"] for e in entries for h in e["hooks"]]


def test_a_default_install_writes_one_pretooluse_entry(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path)
    pre = _pre(tmp_path)
    assert len(pre) == 1, pre
    (command,) = _commands(pre)
    args = warden_hook_args(command)
    assert args is not None, command
    captures = str(DEFAULT_WARDEN_ROOT.parent / "captures")
    assert args[args.index("--captures-root") + 1] == captures
    assert not any(is_record_hook(c) for c in _commands(pre))


def test_install_is_idempotent_with_the_folded_hook(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path)
    first = (tmp_path / ".claude" / "settings.json").read_text()
    modified = ClaudeCodeRuntime().apply(tmp_path)
    assert tmp_path / ".claude" / "settings.json" not in modified
    assert (tmp_path / ".claude" / "settings.json").read_text() == first


def test_capture_alone_keeps_its_own_record_hook(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path, {Layer.CAPTURE})
    pre = _pre(tmp_path)
    assert len(pre) == 1
    assert is_record_hook(_commands(pre)[0])


def test_the_warden_alone_captures_nothing(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path, {Layer.WARDEN})
    (command,) = _commands(_pre(tmp_path))
    assert "--captures-root" not in warden_hook_args(command)


def test_a_fresh_warden_hook_replaces_a_separate_record_hook(tmp_path):
    """A capture-only install, then the full one: the record hook goes, so a
    call is never captured twice."""
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path, {Layer.CAPTURE})
    ClaudeCodeRuntime().apply(tmp_path)
    pre = _pre(tmp_path)
    assert len(pre) == 1, pre
    assert "--captures-root" in warden_hook_args(_commands(pre)[0])


def test_uninstalling_capture_alone_keeps_the_warden_and_stops_capture(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path)
    uninstall(home=tmp_path, runtimes=[ClaudeCodeRuntime()], layers={Layer.CAPTURE})
    (command,) = _commands(_pre(tmp_path))
    args = warden_hook_args(command)
    assert args is not None
    assert "--captures-root" not in args
    # Uninstalling the warden then leaves no PreToolUse hook at all.
    uninstall(home=tmp_path, runtimes=[ClaudeCodeRuntime()], layers={Layer.WARDEN})
    settings = json.loads((tmp_path / ".claude" / "settings.json").read_text())
    assert not settings.get("hooks", {}).get("PreToolUse")


def test_the_folded_hook_writes_the_record_hook_record_writes(tmp_path, monkeypatch):
    """The same call, through `hook record` and through the warden with
    --captures-root, leaves the same capture line, byte for byte."""
    monkeypatch.setattr(time, "time", lambda: 1_763_000_000.25)
    payload = {
        "session_id": "s1",
        "tool_name": "Read",
        "tool_input": {"file_path": "/work/a.txt"},
        "cwd": "/work",
    }
    alone = tmp_path / "alone"
    record_call(payload, root=alone, fmt="claude")
    folded = tmp_path / "folded"
    root = tmp_path / "warden"
    out = run_argv(
        [
            "--mode",
            "audit",
            "--root",
            str(root),
            "--format",
            "claude",
            "--captures-root",
            str(folded),
        ],
        json.dumps(payload).encode(),
    )
    assert out.exit_code == 0, out.stderr
    assert (folded / "s1.jsonl").read_bytes() == (alone / "s1.jsonl").read_bytes()


def test_an_older_warden_hook_takes_the_capture_on_a_plain_install(tmp_path):
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path, {Layer.WARDEN})
    ClaudeCodeRuntime().apply(tmp_path)
    (command,) = _commands(_pre(tmp_path))
    assert "--captures-root" in warden_hook_args(command)


def test_a_warden_hook_daisugi_did_not_write_keeps_the_separate_capture_hook(tmp_path):
    """A warden hook with a config install would not write (another root) is
    left as it is, so the capture keeps its own hook."""
    (tmp_path / ".claude").mkdir()
    path = tmp_path / ".claude" / "settings.json"
    ClaudeCodeRuntime().apply(tmp_path, {Layer.WARDEN})
    settings = json.loads(path.read_text())
    h = settings["hooks"]["PreToolUse"][0]["hooks"][0]
    h["command"] = re.sub(r" --root \S+", " --root /elsewhere/warden", h["command"], count=1)
    own = h["command"]
    path.write_text(json.dumps(settings, indent=2) + "\n")
    ClaudeCodeRuntime().apply(tmp_path)
    cmds = _commands(_pre(tmp_path))
    assert own in cmds
    assert any(is_record_hook(c) for c in cmds)


_USER_HOOK = {
    "matcher": "Bash",
    "hooks": [{"type": "command", "command": "/usr/local/bin/my-own-guard --strict"}],
}


def _old_pair_with_a_user_hook(home, *, enforce=False):
    """The settings an install from before the fold left: daisugi's separate
    record hook and its warden hook, beside a hook the user wrote."""
    (home / ".claude").mkdir()
    ClaudeCodeRuntime().apply(home, {Layer.CAPTURE})
    ClaudeCodeRuntime().apply(home, {Layer.WARDEN}, enforce=enforce)
    path = home / ".claude" / "settings.json"
    settings = json.loads(path.read_text())
    settings["hooks"]["PreToolUse"].insert(0, _USER_HOOK)
    path.write_text(json.dumps(settings, indent=2) + "\n")
    cmds = _commands(_pre(home))
    assert len(cmds) == 3 and is_record_hook(cmds[1]) and "--captures-root" not in cmds[2]
    return path


def _ours(entries):
    return [e for e in entries if e != _USER_HOOK]


def _backups(path):
    return sorted(path.parent.glob(path.name + ".bak*"))


def test_a_plain_reinstall_folds_an_old_pair_and_keeps_the_users_hook(tmp_path):
    path = _old_pair_with_a_user_hook(tmp_path)
    before = len(_backups(path))
    ClaudeCodeRuntime().apply(tmp_path)
    pre = _pre(tmp_path)
    assert pre[0] == _USER_HOOK
    ours = _ours(pre)
    assert len(ours) == 1, ours
    (command,) = _commands(ours)
    args = warden_hook_args(command)
    captures = str(DEFAULT_WARDEN_ROOT.parent / "captures")
    assert args[args.index("--captures-root") + 1] == captures
    assert args[args.index("--mode") + 1] == "audit"
    # A backup holds the old pair as it was.
    new = _backups(path)[before:]
    assert new
    assert any(
        is_record_hook(c)
        for b in new
        for c in _commands(json.loads(b.read_text())["hooks"]["PreToolUse"])
    )
    # A second run changes nothing.
    first = path.read_text()
    assert path not in ClaudeCodeRuntime().apply(tmp_path)
    assert path.read_text() == first


def test_a_plain_reinstall_folds_an_old_enforce_pair_and_keeps_enforce(tmp_path):
    _old_pair_with_a_user_hook(tmp_path, enforce=True)
    ClaudeCodeRuntime().apply(tmp_path)
    ours = _ours(_pre(tmp_path))
    assert len(ours) == 1, ours
    (command,) = _commands(ours)
    args = warden_hook_args(command)
    assert "--captures-root" in args
    assert args[args.index("--mode") + 1] == "enforce"
    assert command.endswith(" || exit 2")


def test_a_folded_upgrade_uninstalls_cleanly(tmp_path):
    path = _old_pair_with_a_user_hook(tmp_path)
    ClaudeCodeRuntime().apply(tmp_path)
    uninstall(home=tmp_path, runtimes=[ClaudeCodeRuntime()])
    settings = json.loads(path.read_text())
    assert settings["hooks"]["PreToolUse"] == [_USER_HOOK]


def test_a_users_own_record_hook_is_not_folded_away(tmp_path):
    """A record hook daisugi did not write (its own --root) stays."""
    (tmp_path / ".claude").mkdir()
    ClaudeCodeRuntime().apply(tmp_path, {Layer.WARDEN})
    path = tmp_path / ".claude" / "settings.json"
    settings = json.loads(path.read_text())
    mine = {
        "matcher": "Bash",
        "hooks": [{"type": "command", "command": "daisugi hook record --format claude --root /x"}],
    }
    settings["hooks"]["PreToolUse"].insert(0, mine)
    path.write_text(json.dumps(settings, indent=2) + "\n")
    ClaudeCodeRuntime().apply(tmp_path)
    assert mine in _pre(tmp_path)
