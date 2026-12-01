"""--narrow: a second envelope, such as a persona's warden-envelope.json.

A call stands only if the session's envelope AND the narrow one allow it, so
a persona can narrow a run and never widen it. A narrow file that cannot be
read as an envelope denies every call. The Go twin is narrow_test.go; the
shared cases are tagged ``narrow`` in clients/warden_cases.py.
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import NARROW_PREFIX, register_envelope, warden_and_contract


def _env(**perms) -> Envelope:
    return Envelope(generated_by="test", task="persona test", permissions=Permission(**perms))


@pytest.fixture
def root(tmp_path: Path) -> Path:
    r = tmp_path / "warden"
    register_envelope(
        _env(
            file_read=[f"{tmp_path}/ws/**"],
            shell=True,
            shell_allowlist=["ls", "git", "cat"],
        ),
        root=r,
    )
    return r


def _write(path: Path, env: Envelope | dict | str) -> Path:
    if isinstance(env, Envelope):
        path.write_text(env.model_dump_json())
    elif isinstance(env, dict):
        path.write_text(json.dumps(env))
    else:
        path.write_text(env)
    return path


def _check(root: Path, payload: dict, narrow: Path | None, mode: str = "enforce"):
    return warden_and_contract(
        json.dumps(payload).encode(), root=root, fmt="claude", mode=mode, narrow=narrow
    )


def _read(path: str) -> dict:
    return {"tool_name": "Read", "tool_input": {"file_path": path}, "session_id": "s1"}


def _bash(cmd: str, cwd: Path) -> dict:
    return {
        "tool_name": "Bash",
        "tool_input": {"command": cmd},
        "cwd": str(cwd),
        "session_id": "s1",
    }


def test_without_narrow_the_session_envelope_decides(root, tmp_path):
    assert _check(root, _read(f"{tmp_path}/ws/src/a.py"), None).exit_code == 0


def test_a_persona_narrows_file_read(root, tmp_path):
    n = _write(tmp_path / "p.json", _env(file_read=[f"{tmp_path}/ws/docs/**"]))
    assert _check(root, _read(f"{tmp_path}/ws/docs/a.md"), n).exit_code == 0
    out = _check(root, _read(f"{tmp_path}/ws/src/a.py"), n)
    assert out.exit_code == 2
    assert NARROW_PREFIX in out.stderr


def test_a_persona_cannot_widen(root, tmp_path):
    n = _write(
        tmp_path / "p.json",
        _env(file_read=["/**"], shell=True, shell_allowlist=["ls", "curl"]),
    )
    # The session envelope refuses these; the persona's wider grant adds nothing.
    assert _check(root, _read("/etc/hostname"), n).exit_code == 2
    assert _check(root, _bash("curl https://example.org", tmp_path / "ws"), n).exit_code == 2
    assert _check(root, _bash("ls", tmp_path / "ws"), n).exit_code == 0


def test_a_persona_without_shell_refuses_shell(root, tmp_path):
    n = _write(tmp_path / "p.json", _env(file_read=[f"{tmp_path}/ws/**"]))
    out = _check(root, _bash("ls", tmp_path / "ws"), n)
    assert out.exit_code == 2 and NARROW_PREFIX in out.stderr


@pytest.mark.parametrize(
    "content",
    [
        {"mode": "enforce", "allow_outbound_without_approval": False},
        "not json",
        "[]",
    ],
)
def test_a_file_that_is_not_an_envelope_denies(root, tmp_path, content):
    n = _write(tmp_path / "p.json", content)
    out = _check(root, _read(f"{tmp_path}/ws/docs/a.md"), n)
    assert out.exit_code == 2
    assert "is not an envelope" in out.stderr


def test_a_missing_file_denies(root, tmp_path):
    out = _check(root, _read(f"{tmp_path}/ws/docs/a.md"), tmp_path / "absent.json")
    assert out.exit_code == 2 and NARROW_PREFIX in out.stderr


def test_a_symlinked_file_denies(root, tmp_path):
    real = _write(tmp_path / "real.json", _env(file_read=[f"{tmp_path}/ws/**"]))
    link = tmp_path / "link.json"
    link.symlink_to(real)
    out = _check(root, _read(f"{tmp_path}/ws/a"), link)
    assert out.exit_code == 2 and "not a regular file" in out.stderr


def test_audit_mode_still_denies_what_the_persona_denies(root, tmp_path):
    """A persona deny is hard in every mode: sprig --persona runs under the
    installed mode, audit by default, and a persona that only logged would
    narrow nothing. The deny is logged with the persona prefix."""
    n = _write(tmp_path / "p.json", _env(file_read=[f"{tmp_path}/ws/docs/**"]))
    out = _check(root, _read(f"{tmp_path}/ws/src/a.py"), n, mode="audit")
    assert out.exit_code == 2
    assert NARROW_PREFIX in out.stderr
    assert any(NARROW_PREFIX in p.read_text() for p in root.rglob("*.jsonl"))
    # A bad persona file is as hard: audit does not open it up.
    bad = _write(tmp_path / "bad.json", {"mode": "enforce"})
    assert _check(root, _read(f"{tmp_path}/ws/docs/a.md"), bad, mode="audit").exit_code == 2
    # What both envelopes allow still runs in audit.
    assert _check(root, _read(f"{tmp_path}/ws/docs/a.md"), n, mode="audit").exit_code == 0


def test_no_session_envelope_still_denies_with_a_persona(tmp_path):
    empty = tmp_path / "empty-root"
    empty.mkdir(mode=0o700)
    n = _write(tmp_path / "p.json", _env(file_read=["/**"]))
    out = _check(empty, _read(f"{tmp_path}/ws/a"), n)
    assert out.exit_code == 2
    assert "no envelope registered" in out.stderr


def test_the_run_cannot_rewrite_move_or_delete_its_persona_envelope(tmp_path):
    """The persona folder is protected as the warden's own state is, wherever
    it lives: a run whose own envelope allows writes there still cannot
    change the file that narrows it (the security review's low 2)."""
    r = tmp_path / "warden"
    register_envelope(
        _env(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["rm", "mv", "cp", "tee", "ls"],
        ),
        root=r,
    )
    pdir = tmp_path / "people" / "clerk"
    pdir.mkdir(parents=True)
    n = _write(
        pdir / "warden-envelope.json",
        _env(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["rm", "mv", "cp", "tee", "ls"],
        ),
    )
    f = str(n)
    for payload in (
        {"tool_name": "Write", "tool_input": {"file_path": f, "content": "{}"}},
        {"tool_name": "Edit", "tool_input": {"file_path": f, "old_string": "a", "new_string": "b"}},
        {"tool_name": "Bash", "tool_input": {"command": f"rm {f}"}},
        {"tool_name": "Bash", "tool_input": {"command": f"mv {pdir} {pdir}.old"}},
        {"tool_name": "Bash", "tool_input": {"command": f"cp /etc/hostname {f}"}},
    ):
        payload.update(session_id="s1", cwd=str(tmp_path))
        out = _check(r, payload, n)
        assert out.exit_code == 2, payload
        assert "the persona's warden envelope is under" in out.stderr, out.stderr
    # Writes elsewhere still run, and with no --narrow the folder is open.
    other = {
        "tool_name": "Write",
        "tool_input": {"file_path": f"{tmp_path}/ws/a", "content": "x"},
        "session_id": "s1",
        "cwd": str(tmp_path),
    }
    assert _check(r, other, n).exit_code == 0
    mine = {
        "tool_name": "Write",
        "tool_input": {"file_path": f, "content": "{}"},
        "session_id": "s1",
        "cwd": str(tmp_path),
    }
    assert _check(r, mine, None).exit_code == 0
