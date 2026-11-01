"""O30 (security review, 11 November): in audit mode the warden allowed on any
escape, a signal included, before its hard rules had run. Any process of the
user may send that signal, so a loop that signals every check would let a
hard-ruled line through. An escape now allows in audit mode only once the
call's hard rules have passed.
"""

from __future__ import annotations

from opendaisugi import warden
from opendaisugi.models import Envelope, Permission


def _env() -> Envelope:
    return Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*"],
            shell_allow_decomposition=True,
        ),
    )


def test_an_escape_before_the_hard_rules_in_audit_mode_denies():
    out = warden._escape_outcome(
        "audit", KeyboardInterrupt(), fmt="claude", hard_rules_passed=False
    )
    assert out.exit_code == 2
    assert "DENIED" in out.stderr


def test_an_escape_after_the_hard_rules_in_audit_mode_allows():
    out = warden._escape_outcome("audit", KeyboardInterrupt(), fmt="claude", hard_rules_passed=True)
    assert out.exit_code == 0


def test_an_escape_in_enforce_mode_denies_either_way():
    for passed in (False, True):
        out = warden._escape_outcome(
            "enforce", KeyboardInterrupt(), fmt="claude", hard_rules_passed=passed
        )
        assert out.exit_code == 2


def test_a_call_marks_its_hard_rules_passed_only_after_them(tmp_path, monkeypatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    plain = {
        "tool_name": "Bash",
        "tool_input": {"command": "git status"},
        "session_id": "s1",
        "cwd": "/work",
    }
    floor_file = str(tmp_path / ".config" / "coppice" / "coppice.toml")
    refused = {
        "tool_name": "Write",
        "tool_input": {"file_path": floor_file, "content": "x"},
        "session_id": "s1",
    }
    warden._CALL.hard_rules_passed = False
    d = warden.evaluate_call(refused, _env(), mode="audit")
    assert d.allow is False
    assert not warden._hard_rules_passed()
    warden.evaluate_call(plain, _env(), mode="audit")
    assert warden._hard_rules_passed()
    warden._CALL.hard_rules_passed = False


def test_run_argv_starts_each_call_with_the_mark_down(tmp_path):
    warden._CALL.hard_rules_passed = True
    warden.run_argv(
        ["--mode", "audit", "--root", str(tmp_path / "root"), "--format", "claude"], b"not json"
    )
    assert not warden._hard_rules_passed()
