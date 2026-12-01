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


def test_audit_mode_allows_and_records_the_persona_deny(root, tmp_path):
    n = _write(tmp_path / "p.json", _env(file_read=[f"{tmp_path}/ws/docs/**"]))
    assert _check(root, _read(f"{tmp_path}/ws/src/a.py"), n, mode="audit").exit_code == 0
    assert any(NARROW_PREFIX in p.read_text() for p in root.rglob("*.jsonl"))


def test_no_session_envelope_still_denies_with_a_persona(tmp_path):
    empty = tmp_path / "empty-root"
    empty.mkdir(mode=0o700)
    n = _write(tmp_path / "p.json", _env(file_read=["/**"]))
    out = _check(empty, _read(f"{tmp_path}/ws/a"), n)
    assert out.exit_code == 2
    assert "no envelope registered" in out.stderr
