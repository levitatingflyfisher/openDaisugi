"""The survivor count of the real-sprig kill case (MX-R-13) stays inside the run's
own process tree: it kills only processes this run started whose whole argv is the
marker, each by its exact pid. A look-alike anywhere else on the box survives."""

from __future__ import annotations

import json
import os
import signal
import subprocess
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parent.parent

pytestmark = pytest.mark.skipif(sys.platform != "linux", reason="reads /proc and uses prctl")

# Run in a child: importing agentic_fakes patches garden_cases.invoke, and the
# subreaper must not be set on the pytest process.
CHILD = r"""
import json, os, subprocess, sys, time
sys.path.insert(0, sys.argv[1])
import agentic_fakes as a

outside = int(sys.argv[2])
mode = sys.argv[3]
if mode == "subreaper":
    a._become_subreaper()
    # A shell that backgrounds the marker and exits: its orphan is reparented here.
    subprocess.run(["sh", "-c", "sleep 31415 >/dev/null 2>&1 &"], check=True)
    time.sleep(0.3)
    inside = like = None
else:
    inside = subprocess.Popen(["sleep", "31415"])
    like = subprocess.Popen(["sleep", "31415.5"])
    time.sleep(0.3)
try:
    mine = a._descendants(os.getpid())
    n = a._survivors("sleep 31415")
    out = {
        "n": n,
        "outside_was_mine": outside in mine,
        # _survivors reaps what it kills, so the pid is gone, not a zombie.
        "inside_gone": not os.path.exists(f"/proc/{inside.pid}") if inside else None,
        "like_alive": like.poll() is None if like else None,
        "left": [p for p in a._descendants(os.getpid())
                 if open(f"/proc/{p}/cmdline", "rb").read() == b"sleep\0" + b"31415\0"],
    }
finally:
    for proc in (inside, like):
        if proc is not None and proc.poll() is None:
            proc.kill()
            proc.wait()
print(json.dumps(out))
"""


def _outside_lookalike() -> int:
    """A 'sleep 31415' that is not under the child: its shell exits at once, so
    it is reparented to the box's own subreaper, never to the test."""
    out = subprocess.run(
        ["sh", "-c", "sleep 31415 >/dev/null 2>&1 & echo $!"],
        capture_output=True,
        text=True,
        check=True,
        start_new_session=True,
    )
    return int(out.stdout.strip())


def _alive(pid: int) -> bool:
    try:
        state = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[0]
    except OSError:
        return False
    return state != "Z"


def _run(mode: str, outside: int) -> dict:
    proc = subprocess.run(
        [sys.executable, "-c", CHILD, str(ROOT / "clients"), str(outside), mode],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr[-2000:]
    return json.loads(proc.stdout)


@pytest.mark.parametrize("mode", ["child", "subreaper"])
def test_only_the_runs_own_exact_marker_is_killed(mode: str) -> None:
    outside = _outside_lookalike()
    try:
        got = _run(mode, outside)
        assert got["n"] == 1
        assert got["left"] == []
        assert not got["outside_was_mine"]
        assert _alive(outside), "a look-alike outside the run was killed"
        if mode == "child":
            assert got["inside_gone"]
            assert got["like_alive"], "a process whose argv only holds the marker was killed"
    finally:
        try:
            os.kill(outside, signal.SIGKILL)
        except ProcessLookupError:
            pass


def test_the_subreaper_is_cleared_after_a_survivor_case(tmp_path: Path) -> None:
    """invoke clears the subreaper after the case and reaps what it left, so a
    later case's orphans go back to the box's reaper, not pile up as zombies."""
    code = r"""
import json, sys
from pathlib import Path
sys.path.insert(0, sys.argv[1])
import agentic_fakes as a
work = Path(sys.argv[2])
(work / "home").mkdir(parents=True)
a._generic_invoke = lambda *args, **kw: {"exit": 0}
a.invoke({"survivor_marker": "sleep 31415"}, [], {}, work, work)
import ctypes
got = ctypes.c_int(-1)
ctypes.CDLL(None).prctl(37, ctypes.byref(got), 0, 0, 0)  # PR_GET_CHILD_SUBREAPER
print(json.dumps({"subreaper": got.value, "count": (work / "home" / ".survivors").read_text()}))
"""
    proc = subprocess.run(
        [sys.executable, "-c", code, str(ROOT / "clients"), str(tmp_path / "w")],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr[-2000:]
    assert json.loads(proc.stdout) == {"subreaper": 0, "count": "0\n"}
