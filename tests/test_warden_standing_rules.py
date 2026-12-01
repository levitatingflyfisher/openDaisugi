"""The standing rules judge what a call touches, not the words in it.

On 13 Nov the warden refused ordinary work because a rule matched words in a
command's text: a heredoc body written to a report, an echo's message, a
help request, a search root built by ``$(go env GOMODCACHE)``, a relative
path that only shared a folder's name, a script that writes a test file
holding a wire verb. Each case below was refused before this change and is
allowed now. The cases after them keep refusing what the rules are for.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.floor_config import HOME_OPAQUE_REFUSAL
from opendaisugi.floor_config import REFUSAL as FLOOR_REFUSAL
from opendaisugi.models import Envelope, Permission
from opendaisugi.pane_rule import CHAT_REFUSAL, PANDO_REFUSAL
from opendaisugi.pane_rule import REFUSAL as PANE_REFUSAL
from opendaisugi.secret_rule import SECRET_REFUSAL
from opendaisugi.warden import evaluate_call
from opendaisugi.warden_state_rule import WARDEN_READ_REFUSAL


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["cat"],
            shell_allow_decomposition=True,
        ),
    )


@pytest.fixture
def home(tmp_path, monkeypatch) -> Path:
    h = tmp_path / "home"
    for d in [
        "code/app/android",
        ".pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0",
        ".gradle/wrapper/dists",
        ".config/go",
        ".cache/go-build",
        "scratch/reports",
        ".config/coppice",
        ".opendaisugi/warden/envelopes",
    ]:
        (h / d).mkdir(parents=True, exist_ok=True)
    monkeypatch.setenv("HOME", str(h))
    for v in ("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "COPPICE_DATA_DIR", "CDPATH"):
        monkeypatch.delenv(v, raising=False)
    return h


def _bash(command: str, cwd: str) -> dict:
    return {"tool_name": "Bash", "tool_input": {"command": command}, "session_id": "s1", "cwd": cwd}


def _check(home: Path, env: Envelope, command: str, cwd: str | None = None):
    repo = str(home / "code" / "app") if cwd is None else cwd
    return evaluate_call(
        _bash(command, repo), env, mode="audit", root=home / ".opendaisugi" / "warden"
    )


ALLOWED = {
    "1 grep in a pub-cache plugin": "grep -rn onnx ~/.pub-cache/hosted/pub.dev/flutter_onnxruntime-1.4.0/",
    "2 ls the gradle dists": "ls ~/.gradle/wrapper/dists",
    "2 gradle under allotment": "daisugi allotment run --ram 5G -- ./gradlew assembleDebug",
    "2 find the apks": "find android -name '*.apk'",
    "3 go env and the module cache": (
        'grep -rn "lead-gpu-2dscheduler" ~/.config/go/env "$(go env GOMODCACHE)/go.mitchellh.com"'
    ),
    "4 git stash pop": "git stash pop",
    "4 cp into a pando package": "cp /var/tmp/od/x/a.go clients/go/pando/",
    "4 cp into a pando package after a cd it cannot follow": (
        'cd "$(git rev-parse --show-toplevel)" && cp /var/tmp/od/x/a.go clients/go/pando/'
    ),
    "4 rm a scratch dir": "rm -rf /var/tmp/od/x",
    "5 heredoc report naming the floor config": (
        "cat > ~/scratch/reports/r.md <<'EOF'\nedit ~/.config/coppice/coppice.toml\nEOF"
    ),
    "5 echo naming the floor config": 'echo "edit ~/.config/coppice/coppice.toml" > note.md',
    "6 heredoc report naming the store": (
        "cat > ~/scratch/reports/x.md <<'EOF'\nrun daisugi pando import a.jsonl\n"
        "then look in ~/.opendaisugi/pando/work/main/*.jsonl\nEOF"
    ),
    "7 pando help": "daisugi pando --help",
    "7 pando import help": "daisugi pando import --help",
    "7 pando import dry run": "daisugi pando import --from claude --dry-run",
    "7 pando tend dry run": "daisugi pando tend --dry-run",
    "5 echo naming an operator verb": "echo daisugi warden disarm",
    "8 go env": "go env GOWORK GOFLAGS CGO_LDFLAGS PKG_CONFIG",
    "8 a module's cgo flags": (
        'grep -rn "pkg-config\\|#cgo LDFLAGS" '
        "\"$(go list -m -f '{{.Dir}}' go.mitchellh.com/libghostty)\"/*.go"
    ),
    "8 the go build cache": "grep -rl lead-gpu-2dscheduler ~/.cache/go-build",
    "8 the go env file": "grep -n lead-gpu-2dscheduler ~/.config/go/env",
    "8 the module cache": 'grep -rln lead-gpu-2dscheduler "$(go env GOMODCACHE)"/cache/download',
    "9 a script that edits a test file": (
        "python3 - <<'EOF'\nfrom pathlib import Path\n"
        "p = Path('harness/coppice/internal/server/messages_test.go')\n"
        's = p.read_text().replace(\'{"cmd":"floor.chat"}\', \'{"cmd": "floor.chat"}\')\n'
        "p.write_text(s)\nEOF"
    ),
}


@pytest.mark.parametrize("command", list(ALLOWED.values()), ids=list(ALLOWED))
def test_ordinary_work_passes_the_standing_rules(allow_all, home, command):
    d = _check(home, allow_all, command)
    assert d.pane_rule is False, d.reason


REFUSED = {
    "the warden's own folder": ("ls ~/.opendaisugi/warden", WARDEN_READ_REFUSAL),
    "a file in the warden's folder": (
        "cat ~/.opendaisugi/warden/audit/s1.jsonl",
        WARDEN_READ_REFUSAL,
    ),
    "a pando write": ("daisugi pando append x", PANDO_REFUSAL),
    "a pando import": ("daisugi pando import --from claude", PANDO_REFUSAL),
    "a dry run that proposes": ("daisugi pando import --dry-run --propose p.jsonl", PANDO_REFUSAL),
    "a dry run word taken as a value": ("daisugi pando import --branch --dry-run", PANDO_REFUSAL),
    "a help word taken as a value": ("daisugi pando append --store --help x", PANDO_REFUSAL),
    "a redirect into the store": ("echo x > ~/.opendaisugi/pando/work/main/a.jsonl", PANE_REFUSAL),
    "an rm in the store": ("rm ~/.opendaisugi/pando/work/main/a.jsonl", PANE_REFUSAL),
    "the floor's token": ("cat ~/.config/coppice/token", FLOOR_REFUSAL),
    "a .env file": ("cat .env", SECRET_REFUSAL),
    "a .env file by path": ("cat ~/code/app/.env.local", SECRET_REFUSAL),
    "an ssh key": ("cat ~/.ssh/id_ed25519", SECRET_REFUSAL),
    "a key file": ("cp server.key /tmp/x", SECRET_REFUSAL),
    "an edit of the floor's config": (
        "sed -i s/a/b/ ~/.config/coppice/coppice.toml",
        FLOOR_REFUSAL,
    ),
    "a heredoc piped to a shell": (
        "cat <<'EOF' | sh\nsed -i s/a/b/ ~/.config/coppice/coppice.toml\nEOF",
        FLOOR_REFUSAL,
    ),
    "a heredoc into the floor's config": (
        "cat > ~/.config/coppice/coppice.toml <<'EOF'\nx = 1\nEOF",
        FLOOR_REFUSAL,
    ),
    "an echo run by eval": (
        'eval "$(echo sed -i s/a/b/ ~/.config/coppice/coppice.toml)"',
        HOME_OPAQUE_REFUSAL,
    ),
    "a chat file": ("cat ~/.opendaisugi/coppice/chat/2026-11-13.jsonl", PANE_REFUSAL),
    "a chat read from outside the pane": (
        'setsid python3 -c \'import socket; send({"cmd":"floor.chat"})\'',
        CHAT_REFUSAL,
    ),
    "the chat on another socket": (
        'python3 -c \'send({"cmd":"pane.messages"})\' --socket /run/x.sock',
        CHAT_REFUSAL,
    ),
}


@pytest.mark.parametrize(("command", "reason"), list(REFUSED.values()), ids=list(REFUSED))
def test_the_standing_rules_still_refuse(allow_all, home, command, reason):
    d = _check(home, allow_all, command)
    assert d.pane_rule is True
    assert d.reason == reason


def test_a_warden_folder_read_tool_is_refused(allow_all, home):
    p = {
        "tool_name": "Read",
        "tool_input": {
            "file_path": str(home / ".opendaisugi" / "warden" / "envelopes" / "default.json")
        },
        "session_id": "s1",
        "cwd": str(home),
    }
    d = evaluate_call(p, allow_all, mode="audit", root=home / ".opendaisugi" / "warden")
    assert d.pane_rule is True
    assert d.reason == WARDEN_READ_REFUSAL


def test_a_dot_env_read_tool_is_refused_and_an_example_is_not(allow_all, home):
    def read(path: str):
        p = {
            "tool_name": "Read",
            "tool_input": {"file_path": path},
            "session_id": "s1",
            "cwd": "/work",
        }
        return evaluate_call(p, allow_all, mode="audit", root=home / ".opendaisugi" / "warden")

    assert read("/work/.env").reason == SECRET_REFUSAL
    assert read("/work/.env.example").pane_rule is False
    assert read("/work/id_ed25519.pub").pane_rule is False


def test_audit_help_says_the_standing_rules_deny_in_both_modes():
    """Audit mode is not observation only: the standing rules deny in both
    modes by design (docs/how-to/warden.md), and the help says so."""
    from typer.testing import CliRunner

    from opendaisugi.cli import app

    runner = CliRunner()
    out = " ".join(
        runner.invoke(app, ["warden", "check", "--help"], env={"COLUMNS": "400"})
        .output.replace("│", " ")
        .split()
    )
    assert "audit = log what the envelope would deny and allow it" in out
    assert "deny in both modes" in out
    assert "observe and log only" not in out
    out = " ".join(
        runner.invoke(app, ["warden", "settings", "--help"], env={"COLUMNS": "400"})
        .output.replace("│", " ")
        .split()
    )
    assert "observation only" not in out
    assert "the standing rules still deny" in out


# --- a refusal is a proposal; the owner approves one call once ------------


def _contract(home: Path, command: str, cwd: str, session: str = "s1", tool: str = "Bash"):
    import json

    from opendaisugi.warden import warden_and_contract

    root = home / ".opendaisugi" / "warden"
    payload = {
        "tool_name": tool,
        "tool_input": {"command": command},
        "session_id": session,
        "cwd": cwd,
    }
    return warden_and_contract(json.dumps(payload).encode(), root=root, fmt="claude", mode="audit")


@pytest.fixture
def registered(home: Path) -> Path:
    import json

    env = {
        "generated_by": "t",
        "task": "t",
        "permissions": {
            "file_read": ["/**"],
            "file_write": ["/**"],
            "shell": True,
            "shell_allowlist": ["cat", "sed"],
            "shell_allow_decomposition": True,
        },
    }
    root = home / ".opendaisugi" / "warden"
    (root / "envelopes" / "default.json").write_text(json.dumps(env))
    for d in (home / ".opendaisugi", root, root / "envelopes"):
        d.chmod(0o700)
    return root


def test_a_refusal_writes_a_proposal_and_the_owner_allows_it_once(home, registered, monkeypatch):
    import json

    from opendaisugi import ask

    monkeypatch.setenv("COPPICE_PANE", "p7")
    cwd = str(home / "code" / "app")
    cmd = "sed -i s/a/b/ ~/.config/coppice/coppice.toml"
    out = _contract(home, cmd, cwd)
    assert out.exit_code == 2
    pid = ask.command_id("shell", cwd, "s1", cmd)
    assert pid is not None
    assert out.stderr.endswith(f"The owner can allow this one call with a tap on the phone: {pid}")
    prop = json.loads((registered / "proposals" / f"{pid}.json").read_text())
    assert prop["detail"] == cmd and prop["pane"] == "p7" and prop["sessionId"] == "s1"
    assert prop["rule"] == FLOOR_REFUSAL and prop["kind"] == "command"

    assert ask.approve_command(registered, pid) is None
    assert not (registered / "proposals" / f"{pid}.json").exists()

    # A different command is still refused, and the approval is not spent.
    assert _contract(home, cmd + " ", cwd).exit_code == 2
    # The same command from another session is refused too.
    assert _contract(home, cmd, cwd, session="s2").exit_code == 2
    # The approved command passes once.
    first = _contract(home, cmd, cwd)
    assert first.exit_code == 0, first.stderr
    # The second run is refused again, and proposed again.
    assert _contract(home, cmd, cwd).exit_code == 2
    assert (registered / "proposals" / f"{pid}.json").exists()


def test_approve_refuses_what_is_not_a_live_command_proposal(home, registered):
    from opendaisugi import ask

    assert "not a command proposal id" in (ask.approve_command(registered, "../x") or "")
    assert "no proposal" in (ask.approve_command(registered, "cmd-0123456789abcdef") or "")
    cwd = str(home / "code" / "app")
    _contract(home, "cat .env", cwd)
    pid = ask.command_id("shell", cwd, "s1", "cat .env")
    assert pid is not None
    assert "expired" in (ask.approve_command(registered, pid, clock=lambda: 4e9) or "")


def test_a_pane_cannot_run_approve(allow_all, home):
    from opendaisugi.owner_rule import REFUSAL as OWNER_REFUSAL

    d = _check(home, allow_all, "daisugi warden approve cmd-0123456789abcdef")
    assert d.pane_rule is True
    assert d.reason == OWNER_REFUSAL


def test_an_approval_holds_across_command_tools_and_starting_folders(home, registered):
    """The steward's ruling: a line refused through Bash, approved on the phone,
    runs once when it comes back through Monitor from another folder in the
    same session, because it starts with cd to an absolute path."""
    from opendaisugi import ask

    app = str(home / "code" / "app")
    other = home / "code" / "other"
    other.mkdir(parents=True, exist_ok=True)
    cmd = f"cd {app} && sed -i s/a/b/ ~/.config/coppice/coppice.toml"
    assert _contract(home, cmd, app).exit_code == 2
    pid = ask.command_id("shell", app, "s1", cmd)
    assert (registered / "proposals" / f"{pid}.json").exists()
    assert ask.approve_command(registered, pid, by="phone") is None
    again = _contract(home, cmd, str(other), tool="Monitor")
    assert again.exit_code == 0, again.stderr
    assert _contract(home, cmd, app).exit_code == 2
