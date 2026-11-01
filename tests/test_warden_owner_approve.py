"""The owner's ruling (O35): approvals come only from the
owner's phone tap. The typed `daisugi warden approve` refuses every caller,
a live proposal included, writes no approval and leaves the proposal. The Go
twin is clients/go/internal/cli/ownerapprove_test.go.
"""

from __future__ import annotations

import json
import time

from typer.testing import CliRunner

from opendaisugi.cli import app


def test_the_typed_approve_refuses_every_caller(tmp_path):
    root = tmp_path / "w"
    pid = "cmd-0123456789abcdef"
    (root / "proposals").mkdir(parents=True)
    (root / "proposals" / f"{pid}.json").write_text(
        json.dumps(
            {
                "id": pid,
                "kind": "command",
                "toolName": "Bash",
                "cwd": "/w",
                "sessionId": "s1",
                "detail": "x",
                "rule": "r",
                "expiresAt": time.time() + 3600,
            }
        )
    )
    for arg in (pid, "nope"):
        res = CliRunner().invoke(app, ["warden", "approve", arg, "--root", str(root)])
        assert res.exit_code == 1, res.output
        assert "only from the owner's phone" in res.output
    assert not (root / "approvals" / f"{pid}.json").exists()
    assert (root / "proposals" / f"{pid}.json").exists()


# The steward's ruling: an approval matches what the owner saw. Every
# command tool is one kind, shell; a line that starts with cd to an absolute
# path then && is placed at that path. The Go twin is no_envelope_test.go.


def test_the_id_is_the_kind_the_place_the_session_and_the_text():
    from opendaisugi import ask

    line = "cd /abs/repo && go build ./..."
    assert ask.command_id("shell", "/one", "s1", line) == ask.command_id(
        "shell", "/two", "s1", line
    )
    rel = "go build ./..."
    assert ask.command_id("shell", "/one", "s1", rel) != ask.command_id("shell", "/two", "s1", rel)
    assert ask.command_id("shell", "/one", "s1", line) != ask.command_id(
        "shell", "/one", "s2", line
    )
    cases = {
        "cd /abs/repo && ls": "/abs/repo",
        "  cd   /abs/repo   &&  ls": "/abs/repo",
        "cd '/abs/my repo' && ls": "/abs/my repo",
        'cd "/abs/repo" && ls': "/abs/repo",
        "cd /abs/repo; ls": "/start",
        "cd rel && ls": "/start",
        "cd /abs/repo || ls": "/start",
        "cd /abs/$(x) && ls": "/start",
        "cd ~/repo && ls": "/start",
        "ls && cd /abs/repo && ls": "/start",
        "cd /abs/repo": "/start",
        "cd /abs/a\\ b && ls": "/start",
        'cd "/abs/$HOME" && ls': "/start",
    }
    for line, want in cases.items():
        assert ask.command_place("/start", line) == want, line
    # The Go twin pins the same id (standing_rules_test.go).
    assert ask.command_id("Bash", "/work", "s1", "cat .env") == "cmd-80c96061095c3905"


def test_the_standing_rules_run_with_no_envelope(tmp_path, monkeypatch):
    """Security O36: with no envelope registered, audit mode let every call
    through before the standing rules ran. They deny in every mode."""
    import json as _json

    from opendaisugi.warden import warden_and_contract

    home = tmp_path / "home"
    for d in ("code/app", ".config/coppice", ".ssh"):
        (home / d).mkdir(parents=True)
    monkeypatch.setenv("HOME", str(home))
    root = home / ".opendaisugi" / "warden"
    (root / "envelopes").mkdir(parents=True)
    for d in (home / ".opendaisugi", root, root / "envelopes"):
        d.chmod(0o700)

    def run(cmd, mode):
        p = {
            "tool_name": "Bash",
            "tool_input": {"command": cmd},
            "session_id": "s1",
            "cwd": str(home / "code" / "app"),
        }
        return warden_and_contract(_json.dumps(p).encode(), root=root, fmt="claude", mode=mode)

    for cmd in (
        "daisugi warden approve cmd-0123456789abcdef",
        "cat ~/.config/coppice/coppice.toml",
        "cat ~/.ssh/id_ed25519",
    ):
        for mode in ("audit", "enforce"):
            out = run(cmd, mode)
            assert out.exit_code == 2, (cmd, mode)
            assert "error" not in out.stderr and "The owner can allow" in out.stderr, out.stderr
    assert run("ls", "audit").exit_code == 0
