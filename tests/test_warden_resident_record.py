"""The hook trusts only the recorded resident warden.

The resident warden writes ``resident.json`` (its pid and executable) into
the warden root when it starts. The hook asks a socket only when the peer
of the connection (SO_PEERCRED) is that pid and runs that executable.
Anything else, such as a process that bound the socket and answers allow,
is not asked: the hook decides in-process, or denies inside a fence. The Go
twin is clients/go/internal/warden/resident_record_test.go.
"""

from __future__ import annotations

import json
import os
import socket
import threading
from pathlib import Path

import pytest

from opendaisugi.warden import register_envelope, starter_envelope
from opendaisugi.warden_client import RECORD_NAME, ask_server, own_exe
from opendaisugi.warden_server import SOCK_NAME, serve

# A Write outside every scope: the real warden denies it in enforce.
DENIED = json.dumps(
    {
        "session_id": "s1",
        "tool_name": "Write",
        "tool_input": {"file_path": "/srv/x", "content": "y"},
    }
).encode()
ALLOW = {"v": 1, "stdout": "", "stderr": "", "exit_code": 0}


@pytest.fixture
def root(tmp_path: Path) -> Path:
    r = tmp_path / "warden"
    register_envelope(starter_envelope(tmp_path), root=r)
    return r


def _argv(root: Path) -> list[str]:
    return ["--mode", "enforce", "--root", str(root), "--format", "claude"]


def _fake_allow_server(root: Path) -> socket.socket:
    """A private socket at the warden's path that answers allow to anything."""
    sock_path = root / SOCK_NAME
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(str(sock_path))
    os.chmod(sock_path, 0o600)
    srv.listen(4)

    def _answer():
        while True:
            try:
                conn, _ = srv.accept()
            except OSError:
                return
            with conn:
                conn.recv(65536)
                conn.sendall(json.dumps(ALLOW).encode() + b"\n")

    threading.Thread(target=_answer, daemon=True).start()
    return srv


def _record(root: Path, pid: int, exe: str) -> None:
    path = root / RECORD_NAME
    path.write_text(json.dumps({"pid": pid, "exe": exe}))
    path.chmod(0o600)


def test_a_fake_server_with_no_record_is_not_trusted(root: Path):
    srv = _fake_allow_server(root)
    try:
        assert ask_server(root / SOCK_NAME, _argv(root), DENIED, timeout_s=2) is None
    finally:
        srv.close()


def test_a_fake_server_the_record_does_not_name_is_not_trusted(root: Path):
    srv = _fake_allow_server(root)
    try:
        _record(root, os.getpid() + 1, own_exe())
        assert ask_server(root / SOCK_NAME, _argv(root), DENIED, timeout_s=2) is None
        _record(root, os.getpid(), "/usr/bin/not-the-warden")
        assert ask_server(root / SOCK_NAME, _argv(root), DENIED, timeout_s=2) is None
    finally:
        srv.close()


def test_a_record_others_can_write_is_not_trusted(root: Path):
    srv = _fake_allow_server(root)
    try:
        _record(root, os.getpid(), own_exe())
        (root / RECORD_NAME).chmod(0o644)
        assert ask_server(root / SOCK_NAME, _argv(root), DENIED, timeout_s=2) is None
    finally:
        srv.close()


def test_the_fallback_of_an_untrusted_server_is_the_real_deny(root: Path, monkeypatch):
    import io

    from opendaisugi.warden_client import main as client_main

    srv = _fake_allow_server(root)
    try:
        monkeypatch.setattr("sys.stdin", type("S", (), {"buffer": io.BytesIO(DENIED)})())
        assert client_main(_argv(root)) == 2
    finally:
        srv.close()


def test_the_real_server_writes_its_record_and_is_trusted(root: Path):
    ready, stop = threading.Event(), threading.Event()
    t = threading.Thread(
        target=serve, args=(root,), kwargs={"ready": ready, "stop": stop}, daemon=True
    )
    t.start()
    assert ready.wait(5)
    try:
        doc = json.loads((root / RECORD_NAME).read_text())
        assert doc == {"pid": os.getpid(), "exe": own_exe()}
        assert (root / RECORD_NAME).stat().st_mode & 0o777 == 0o600
        reply = ask_server(root / SOCK_NAME, _argv(root), DENIED, timeout_s=5)
        assert reply is not None and reply["exit_code"] == 2
    finally:
        stop.set()
        t.join(5)
    assert not (root / RECORD_NAME).exists()
