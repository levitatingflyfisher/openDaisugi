"""A real herdr server for one test, in a scratch HOME of its own.

Herdr keeps its API socket under `$HOME/.config/herdr`, so a server started
with HOME pointed at a new directory never sees the operator's own server,
socket or config. `herdr server` runs headless. A fresh server has no
workspace; the backend's spawn makes one when `tab create` says so, so the
sandbox leaves the server empty and the contract covers that path.

The scratch config turns off Herdr's two background checks against
herdr.dev (the version check and the agent-detection manifest check), so a
test makes no network call. Herdr then uses the manifests it ships with.

The directory is short (`mkdtemp` under TMPDIR, not `tmp_path`): a unix
socket path holds at most 107 bytes, and Herdr's client socket sits four
levels below HOME.

Stop: `herdr server stop` through the socket, then the server's own pid,
then any process still running with this HOME (a pane's shell), each by its
own pid. Nothing is matched by name.
"""

from __future__ import annotations

import contextlib
import os
import shutil
import signal
import subprocess
import tempfile
import time
from collections.abc import Iterator
from pathlib import Path

import pytest

#: Herdr's background checks against herdr.dev, both off.
SCRATCH_CONFIG = "[update]\nversion_check = false\nmanifest_check = false\n"

# Variables that would point herdr at the operator's own config, state or
# pane. HOME alone decides where the scratch server lives.
_FOREIGN_VARS = (
    "XDG_CONFIG_HOME",
    "XDG_STATE_HOME",
    "XDG_DATA_HOME",
    "XDG_CACHE_HOME",
    "XDG_RUNTIME_DIR",
    "HERDR_CONFIG_PATH",
    "HERDR_SOCKET_PATH",
    "HERDR_BIN_PATH",
    "HERDR_PANE_ID",
    "HERDR_PANE",
    "HERDR_TAB_ID",
    "HERDR_WORKSPACE_ID",
    "HERDR_ENV",
)
_START_S = 10.0


def _herdr(exe: str, args: list[str], timeout: float = 10) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [exe, *args], capture_output=True, text=True, timeout=timeout, check=False
    )


def stop_processes_with_home(home: Path) -> list[int]:
    """SIGKILL every process of this user whose environment holds HOME=home.
    Each by its own pid. Returns the pids it signalled."""
    want = f"HOME={home}".encode()
    me = os.getuid()
    hit: list[int] = []
    for d in Path("/proc").iterdir():
        if not d.name.isdigit() or int(d.name) == os.getpid():
            continue
        try:
            if d.stat().st_uid != me:
                continue
            env = (d / "environ").read_bytes().split(b"\0")
        except OSError:
            continue
        if want in env:
            with contextlib.suppress(OSError):
                os.kill(int(d.name), signal.SIGKILL)
                hit.append(int(d.name))
    return hit


@contextlib.contextmanager
def herdr_server(monkeypatch: pytest.MonkeyPatch) -> Iterator[Path]:
    """Start a herdr server in a new scratch HOME and point this process at
    it (HOME is set through monkeypatch, so it comes back after the test).
    Yields the scratch HOME. Skips when herdr is not on PATH; fails when
    herdr is there and its server does not come up."""
    exe = shutil.which("herdr")
    if exe is None:
        pytest.skip("herdr is not on PATH. install herdr from herdr.dev to run the herdr rows.")
    home = Path(tempfile.mkdtemp(prefix="herdr-"))
    cfg = home / ".config" / "herdr"
    cfg.mkdir(parents=True)
    (cfg / "config.toml").write_text(SCRATCH_CONFIG)
    monkeypatch.setenv("HOME", str(home))
    for var in _FOREIGN_VARS:
        monkeypatch.delenv(var, raising=False)
    log = (home / "server.log").open("w")
    proc = subprocess.Popen(
        [exe, "server"],
        cwd=home,
        stdin=subprocess.DEVNULL,
        stdout=log,
        stderr=subprocess.STDOUT,
        start_new_session=True,
    )
    try:
        deadline = time.monotonic() + _START_S
        up = False
        while time.monotonic() < deadline and proc.poll() is None:
            if (cfg / "herdr.sock").exists() and _herdr(
                exe, ["session", "list", "--json"], 2
            ).returncode == 0:
                up = True
                break
            time.sleep(0.05)
        if not up:
            pytest.fail(
                f"herdr server did not start in {home}: {(home / 'server.log').read_text()}"
            )
        yield home
    finally:
        with contextlib.suppress(OSError, subprocess.SubprocessError):
            _herdr(exe, ["server", "stop"], timeout=10)
        try:
            proc.wait(10)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        log.close()
        stop_processes_with_home(home)
        shutil.rmtree(home, ignore_errors=True)
