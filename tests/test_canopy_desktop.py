"""The desktop launcher hands its daemon's token to the page, and to nobody else."""

from __future__ import annotations

import os
import re
import shutil
import signal
import socket
import subprocess
import sys
import urllib.parse
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parents[1]

pytestmark = pytest.mark.skipif(
    not (sys.platform == "linux" and shutil.which("curl") and shutil.which("bash")),
    reason="needs Linux, bash and curl",
)


@pytest.fixture
def desktop(tmp_path):
    home, tools = tmp_path / "home", tmp_path / "bin"
    home.mkdir()
    tools.mkdir()
    for name in ("chromium", "update-desktop-database"):
        (tools / name).write_text(f"#!/bin/sh\nprintf '%s\\n' \"$@\" >> '{tmp_path}/{name}.args'\n")
        (tools / name).chmod(0o755)
    (tools / "python3").symlink_to(sys.executable)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    env = {"HOME": str(home), "PATH": f"{tools}:/usr/bin:/bin"}
    subprocess.run(
        ["bash", str(REPO / "packaging/install-canopy.sh"), "--port", str(port)],
        env=env, cwd=tmp_path, check=True, capture_output=True, timeout=30,
    )  # fmt: skip

    def launch(*args, cwd=home):
        (tmp_path / "chromium.args").unlink(missing_ok=True)
        done = subprocess.run(
            [str(home / ".local/bin/canopy-desktop"), *args],
            env=env, cwd=cwd, check=True, capture_output=True, text=True, timeout=40,
        )  # fmt: skip
        opened = tmp_path / "chromium.args"
        return done.stdout, opened.read_text().splitlines() if opened.exists() else []

    yield launch, home / ".local/state/opendaisugi", port
    for proc in Path("/proc").iterdir():
        try:
            words = (proc / "cmdline").read_bytes().split(b"\0")
        except (OSError, NotADirectoryError):
            continue
        if (
            b"--port" in words
            and str(port).encode() in words
            and any(w.endswith(b"canopy_daemon.py") for w in words)
        ):
            os.kill(int(proc.name), signal.SIGTERM)


def test_the_sandbox_page_gets_the_token(desktop):
    launch, state, port = desktop
    _, args = launch("--sandbox")
    token = (state / "canopy-desktop.token").read_text().strip()
    page = state / "canopy-open.html"
    assert args[0] == f"--app=file://{page}"
    assert len(token) >= 32 and not any(token in a for a in args)
    link = re.search(r"url=([^\"]+)", page.read_text()).group(1)
    assert link == f"http://127.0.0.1:{port}/#token={urllib.parse.quote(token, safe='')}"
    for name in ("canopy-desktop.token", "canopy-open.html", "canopy-daemon.log"):
        assert (state / name).stat().st_mode & 0o077 == 0, name
    out, _ = launch("--check")
    assert "daemon: reachable" in out
    # A second start finds the same daemon with the same token.
    _, again = launch("--sandbox")
    assert again[0] == args[0] and (state / "canopy-desktop.token").read_text().strip() == token


def test_a_token_the_daemon_refuses_is_not_passed_on(desktop):
    launch, state, port = desktop
    _, args = launch("--token", "old")
    assert args[0] == f"--app=http://127.0.0.1:{port}/"
    assert not (state / "canopy-open.html").exists()


def test_the_launcher_loads_no_module_from_the_folder_it_starts_in(desktop, tmp_path):
    launch, state, _ = desktop
    hostile, ran = tmp_path / "hostile", tmp_path / "planted.ran"
    hostile.mkdir()
    for name in ("secrets", "html", "urllib"):
        (hostile / f"{name}.py").write_text(
            f"open({str(ran)!r}, 'a').write('{name} ')\nraise SystemExit(1)\n"
        )
    _, args = launch("--sandbox", cwd=hostile)
    assert not ran.exists(), ran.read_text()
    assert args[0] == f"--app=file://{state / 'canopy-open.html'}"
