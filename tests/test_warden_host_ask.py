"""Unknown becomes ask, on Claude Code only.

The warden has a third answer beside allow and deny: ask. Two cases are
"unknown" and get it: a shell line the warden cannot read, and a call the
envelope does not cover (every violation is a permissions one). Claude Code's
PreToolUse hook then answers ``permissionDecision: "ask"`` and Claude Code
shows its own prompt, in the terminal and over Remote Control on the phone.
In a ``-p`` run nobody can answer, so Claude Code denies the call and the
model reads the reason.

Only the claude format asks, only when the hook passes --claude-ask, and
only in a permission mode where Claude Code is known to prompt or deny. Every
other format keeps today's deny: Codex runs the claude-shaped hook and treats
ask as allow, so a Codex hook (no --claude-ask) must never ask. The standing
rules (secrets, the warden's own state, the floor's config, ...) stay hard
denies. The Go twin is clients/go/internal/warden/host_ask_test.go.
"""

from __future__ import annotations

import json

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.search_rule import UNREAD_REFUSAL
from opendaisugi.warden import (
    ASK_NOTE,
    register_envelope,
    run_argv,
    warden_and_contract,
    warden_settings_json,
)

UNREAD_LINE = 'grep -rn "x /'


@pytest.fixture
def home(tmp_path, monkeypatch):
    h = tmp_path / "home"
    for d in ("code/app", ".config/coppice", ".ssh"):
        (h / d).mkdir(parents=True)
    monkeypatch.setenv("HOME", str(h))
    monkeypatch.delenv("CLAUDE_PROJECT_DIR", raising=False)
    monkeypatch.delenv("COPPICE_SOCK", raising=False)
    monkeypatch.delenv("COPPICE_PANE", raising=False)
    return h


def _root(home, *, envelope: bool = True):
    root = home / ".opendaisugi" / "warden"
    (root / "envelopes").mkdir(parents=True)
    for d in (home / ".opendaisugi", root, root / "envelopes"):
        d.chmod(0o700)
    if envelope:
        work = str(home / "code" / "app")
        register_envelope(
            Envelope(
                generated_by="test",
                task="ask test",
                permissions=Permission(
                    file_read=[work + "/**"],
                    file_write=[work + "/**"],
                    shell=True,
                    shell_allowlist=["ls", "grep", "cat"],
                ),
            ),
            root=root,
        )
    return root


def _payload(home, tool, tool_input, *, mode="default"):
    p = {
        "tool_name": tool,
        "tool_input": tool_input,
        "session_id": "s1",
        "tool_use_id": "tu1",
        "cwd": str(home / "code" / "app"),
        "hook_event_name": "PreToolUse",
    }
    if mode is not None:
        p["permission_mode"] = mode
    return p


def _run(root, payload, *, fmt="claude", mode="enforce", claude_ask=True):
    return warden_and_contract(
        json.dumps(payload).encode(), root=root, fmt=fmt, mode=mode, claude_ask=claude_ask
    )


def _ask_body(out):
    assert out.exit_code == 0, (out.stdout, out.stderr)
    assert out.stderr == ""
    body = json.loads(out.stdout)
    hso = body["hookSpecificOutput"]
    assert set(body) == {"hookSpecificOutput"}
    assert hso["hookEventName"] == "PreToolUse"
    assert hso["permissionDecision"] == "ask"
    return hso["permissionDecisionReason"]


# ------------------------------------------------------------- the two asks


@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_an_unread_line_asks_on_claude_code(home, mode):
    root = _root(home)
    out = _run(root, _payload(home, "Bash", {"command": UNREAD_LINE}), mode=mode)
    reason = _ask_body(out)
    assert UNREAD_REFUSAL in reason
    assert ASK_NOTE in reason
    assert "tap on the phone" not in reason
    # The prompt is the approval: no phone proposal is written.
    assert not (root / "proposals").exists() or not any((root / "proposals").iterdir())


def test_an_unread_line_asks_with_no_envelope_too(home):
    root = _root(home, envelope=False)
    reason = _ask_body(_run(root, _payload(home, "Bash", {"command": UNREAD_LINE})))
    assert UNREAD_REFUSAL in reason


def test_a_call_the_envelope_does_not_cover_asks_in_enforce(home):
    root = _root(home)
    out = _run(root, _payload(home, "Write", {"file_path": "/srv/x", "content": "y"}))
    reason = _ask_body(out)
    assert reason.startswith("permissions: ")
    assert "/srv/x" in reason and ASK_NOTE in reason


def test_audit_mode_still_allows_an_envelope_miss(home):
    root = _root(home)
    out = _run(root, _payload(home, "Write", {"file_path": "/srv/x", "content": "y"}), mode="audit")
    assert out.exit_code == 0
    assert json.loads(out.stdout) == {"continue": True}


def test_the_ask_is_in_the_audit_log_and_the_session_tree(home):
    root = _root(home)
    _ask_body(_run(root, _payload(home, "Bash", {"command": UNREAD_LINE})))
    rec = json.loads((root / "audit" / "s1.jsonl").read_text().splitlines()[-1])
    assert rec["host_ask"] is True
    assert rec["allow"] is False and rec["would_deny"] is True
    tree = (root.parent / "sessions" / "s1.jsonl").read_text().splitlines()
    verdict = [json.loads(x) for x in tree if json.loads(x).get("type") == "verdict"][-1]
    assert verdict["decision"] == "ask"


def test_a_deny_logs_no_host_ask_key(home):
    root = _root(home)
    _run(root, _payload(home, "Bash", {"command": UNREAD_LINE}), claude_ask=False)
    rec = json.loads((root / "audit" / "s1.jsonl").read_text().splitlines()[-1])
    assert "host_ask" not in rec


# ------------------------------------------------------- what stays a deny


@pytest.mark.parametrize(
    "cmd",
    [
        "cat ~/.ssh/id_ed25519",
        "cat ~/.config/coppice/coppice.toml",
        "daisugi warden approve cmd-0123456789abcdef",
    ],
)
def test_a_standing_rule_stays_a_hard_deny(home, cmd):
    root = _root(home)
    out = _run(root, _payload(home, "Bash", {"command": cmd}))
    assert out.exit_code == 2, out.stdout
    assert out.stdout == ""
    assert "The owner can allow this one call with a tap on the phone" in out.stderr


def test_an_unrecognized_tool_stays_a_deny(home):
    root = _root(home)
    out = _run(root, _payload(home, "TotallyNovelTool", {}))
    assert out.exit_code == 2 and "unrecognized tool" in out.stderr


def test_only_permission_violations_are_unknown():
    from opendaisugi.warden import _envelope_miss

    perm = {
        "stage": "permissions",
        "message": "Step 's0' file_write path '/srv/x' not permitted by file_write []",
        "detail": {"step": "s0", "path": "/srv/x"},
    }
    assert _envelope_miss([perm]) is True
    # A permissions violation of a shape the warden does not name decided.
    assert _envelope_miss([{"stage": "permissions", "message": "m"}]) is False
    assert _envelope_miss([perm, dict(perm)]) is True
    assert _envelope_miss([]) is False
    for stage in ("predicate", "z3", "delegation", "robotics"):
        assert _envelope_miss([perm, {"stage": stage, "message": "m"}]) is False


# ------------------------------------------------------------ harness gating


@pytest.mark.parametrize("fmt", ["pi", "opencode", "hermes", "openclaw"])
def test_no_other_format_ever_asks(home, fmt):
    root = _root(home)
    for p in (
        _payload(home, "Bash", {"command": UNREAD_LINE}),
        _payload(home, "Write", {"file_path": "/srv/x", "content": "y"}),
    ):
        asked = _run(root, p, fmt=fmt, claude_ask=True)
        plain = _run(root, p, fmt=fmt, claude_ask=False)
        assert "permissionDecision" not in asked.stdout
        assert (asked.exit_code, asked.stdout) == (plain.exit_code, plain.stdout)
        if fmt in ("pi", "opencode"):
            assert asked.exit_code == 2
        else:
            body = json.loads(asked.stdout)
            assert body.get("decision") == "block" or body.get("block") is True


def test_the_claude_format_without_the_flag_denies(home):
    """Codex runs the claude-shaped hook with no --claude-ask: it must deny,
    because Codex reads an ask as an allow."""
    root = _root(home)
    out = _run(root, _payload(home, "Bash", {"command": UNREAD_LINE}), claude_ask=False)
    assert out.exit_code == 2 and out.stdout == ""
    assert "tap on the phone" in out.stderr


@pytest.mark.parametrize("pmode", ["bypassPermissions", "auto", None, "", "manual", 3])
def test_a_mode_that_may_not_prompt_denies(home, pmode):
    """bypassPermissions may skip a hook's ask (the docs are silent), auto
    may answer it with a classifier (not yet tested live), and a payload
    with no mode or a strange one proves nothing: all deny."""
    root = _root(home)
    out = _run(root, _payload(home, "Bash", {"command": UNREAD_LINE}, mode=pmode))
    assert out.exit_code == 2 and out.stdout == ""


@pytest.mark.parametrize("pmode", ["default", "acceptEdits", "plan", "dontAsk"])
def test_the_modes_that_prompt_or_deny_ask(home, pmode):
    root = _root(home)
    _ask_body(_run(root, _payload(home, "Bash", {"command": UNREAD_LINE}, mode=pmode)))


def test_the_flag_parses_on_the_command_line(home):
    root = _root(home)
    raw = json.dumps(_payload(home, "Bash", {"command": UNREAD_LINE})).encode()
    argv = ["--mode", "enforce", "--root", str(root), "--format", "claude", "--claude-ask"]
    _ask_body(run_argv(argv, raw))
    out = run_argv(argv[:-1], raw)
    assert out.exit_code == 2


def test_settings_bake_the_flag_for_claude_only(tmp_path):
    def cmd(**kw):
        doc = json.loads(warden_settings_json(root=tmp_path, python="py", **kw))
        return doc["hooks"]["PreToolUse"][0]["hooks"][0]["command"]

    assert " --claude-ask" in cmd(claude_ask=True, mode="enforce")
    assert cmd(claude_ask=True, mode="enforce").endswith(" || exit 2")
    assert "--claude-ask" not in cmd(mode="enforce")
    for fmt in ("pi", "opencode", "hermes", "openclaw"):
        assert "--claude-ask" not in cmd(claude_ask=True, fmt=fmt)


def test_the_codex_install_never_asks(tmp_path, monkeypatch):
    from opendaisugi import install

    monkeypatch.setenv("HOME", str(tmp_path))
    hooks = tmp_path / ".codex" / "hooks.json"
    hooks.parent.mkdir()
    install._patch_codex_warden(hooks, enforce=True)
    text = hooks.read_text()
    assert "warden" in text and "--claude-ask" not in text


def test_the_settings_command_takes_the_flag(tmp_path):
    from typer.testing import CliRunner

    from opendaisugi.cli import app

    args = ["warden", "settings", "--enforce", "--root", str(tmp_path)]
    on = CliRunner().invoke(app, [*args, "--claude-ask"])
    off = CliRunner().invoke(app, args)
    assert on.exit_code == 0 and off.exit_code == 0, on.output
    assert "--claude-ask" in on.output and "--claude-ask" not in off.output


# ------------------------------------- the pane is blocked the moment it asks
#
# coppice holds typing into a pane at a permission prompt (prompthold.go). It
# reads the screen and the Notification hook, which both come after Claude
# Code draws the prompt. The warden knows first: it marks the pane blocked
# through the coppice socket the moment it answers ask. The ask id is
# "harness", the one coppice keeps for the harness's own prompt, so the hold
# stands until a later report replaces it. Best effort: no socket, a dead
# one, or one that never answers still gets the ask, within the report's
# budget.


class _FakeCoppice:
    """A scratch coppice socket that records each request line."""

    def __init__(self, path, *, answer=True):
        import socket
        import threading

        self.path = str(path)
        self.lines: list[dict] = []
        self.answer = answer
        self.srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.srv.bind(self.path)
        self.srv.listen(8)
        self.srv.settimeout(0.05)
        self.stop = threading.Event()
        self.held = []
        self.t = threading.Thread(target=self._serve, daemon=True)
        self.t.start()

    def _serve(self):
        while not self.stop.is_set():
            try:
                conn, _ = self.srv.accept()
            except OSError:
                continue
            self.held.append(conn)
            conn.settimeout(1.0)
            buf = b""
            try:
                while not buf.endswith(b"\n"):
                    chunk = conn.recv(65536)
                    if not chunk:
                        break
                    buf += chunk
            except OSError:
                pass
            for raw in buf.splitlines():
                if raw.strip():
                    req = json.loads(raw)
                    self.lines.append(req)
                    if self.answer:
                        conn.sendall(
                            (json.dumps({"id": req.get("id"), "ok": True}) + "\n").encode()
                        )

    def close(self):
        self.stop.set()
        self.t.join(timeout=2)
        for c in self.held:
            c.close()
        self.srv.close()


def _short_dir():
    # A unix socket path is capped near 108 bytes; pytest's tmp_path is long.
    import tempfile
    from pathlib import Path

    return Path(tempfile.mkdtemp(prefix="cs-", dir=str(Path(__file__).resolve().parents[1])))


def _states(fake):
    return [r["event"] for r in fake.lines if r.get("cmd") == "pane.report_state"]


def test_the_ask_marks_the_pane_blocked_through_coppice(home, monkeypatch):
    import shutil
    import time

    d = _short_dir()
    try:
        fake = _FakeCoppice(d / "c.sock")
        monkeypatch.setenv("COPPICE_SOCK", fake.path)
        monkeypatch.setenv("COPPICE_PANE", "w1:p3")
        root = _root(home)
        t0 = time.time()
        _ask_body(_run(root, _payload(home, "Bash", {"command": UNREAD_LINE})))
        fake.close()
        evs = _states(fake)
        assert [e["state"] for e in evs] == ["blocked"], evs
        ev = evs[0]
        assert ev["source"] == "warden"
        assert ev["ask"]["id"] == "harness"
        assert ev["ask"]["deadline"] > t0
        assert ev["verdict"]["decision"] == "ask"
        assert [r["pane"] for r in fake.lines] == ["w1:p3"]
        # The session tree keeps the same state.
        tree = (root.parent / "sessions" / "s1.jsonl").read_text().splitlines()
        state = [json.loads(x) for x in tree if json.loads(x).get("type") == "state"][-1]
        assert state["state"] == "blocked"
    finally:
        shutil.rmtree(d, ignore_errors=True)


def test_an_allow_or_a_deny_still_reports_working(home, monkeypatch):
    import shutil

    d = _short_dir()
    try:
        fake = _FakeCoppice(d / "c.sock")
        monkeypatch.setenv("COPPICE_SOCK", fake.path)
        monkeypatch.setenv("COPPICE_PANE", "w1:p3")
        root = _root(home)
        _run(root, _payload(home, "Bash", {"command": "ls"}))
        _run(root, _payload(home, "Bash", {"command": "cat ~/.ssh/id_ed25519"}))
        fake.close()
        assert [e["state"] for e in _states(fake)] == ["working", "working"]
    finally:
        shutil.rmtree(d, ignore_errors=True)


@pytest.mark.parametrize("kind", ["missing", "silent"])
def test_the_ask_happens_when_coppice_cannot_take_the_report(home, monkeypatch, kind):
    import shutil
    import time

    d = _short_dir()
    fake = None
    try:
        if kind == "missing":
            monkeypatch.setenv("COPPICE_SOCK", str(d / "gone.sock"))
        else:
            fake = _FakeCoppice(d / "c.sock", answer=False)
            monkeypatch.setenv("COPPICE_SOCK", fake.path)
        monkeypatch.setenv("COPPICE_PANE", "w1:p3")
        root = _root(home)
        t0 = time.monotonic()
        _ask_body(_run(root, _payload(home, "Bash", {"command": UNREAD_LINE})))
        assert time.monotonic() - t0 < 5.0
    finally:
        if fake is not None:
            fake.close()
        shutil.rmtree(d, ignore_errors=True)
