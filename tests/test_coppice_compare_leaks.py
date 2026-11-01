"""Security O26: the compare's leak scan never reads another process's environment.

A process's environment can hold tokens, so the scan finds a side's leftover
processes by their working directory and their command line, which hold
none. The test plants a token in a detached child's environment and proves
the child is found and no environ file is opened.
"""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

from clients import coppice_compare as cc  # noqa: E402


def _no_environ(monkeypatch):
    opened = []
    real_bytes, real_text = Path.read_bytes, Path.read_text

    def guard_bytes(self, *a, **k):
        if self.name == "environ":
            opened.append(str(self))
        return real_bytes(self, *a, **k)

    def guard_text(self, *a, **k):
        if self.name == "environ":
            opened.append(str(self))
        return real_text(self, *a, **k)

    monkeypatch.setattr(Path, "read_bytes", guard_bytes)
    monkeypatch.setattr(Path, "read_text", guard_text)
    return opened


def _detached(cwd: Path, *argv: str) -> subprocess.Popen:
    env = {
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
        "SECRET_TOKEN": "tok-should-never-be-read",
    }
    return subprocess.Popen(
        list(argv),
        cwd=cwd,
        env=env,
        start_new_session=True,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )


def test_a_detached_child_working_in_the_scratch_dir_is_found_without_reading_its_environment(
    tmp_path, monkeypatch
):
    work = tmp_path / "side"
    (work / "proj").mkdir(parents=True)
    child = _detached(work / "proj", "sleep", "30")
    try:
        opened = _no_environ(monkeypatch)
        found = cc.pane_pids(str(work / "c.sock"), str(work))
        assert child.pid in found
        assert opened == []
    finally:
        child.kill()
        child.wait()


def test_a_child_that_names_the_scratch_dir_on_its_command_line_is_found(tmp_path, monkeypatch):
    work = tmp_path / "side"
    work.mkdir()
    child = _detached(tmp_path, "sh", "-c", "sleep 30; :", "sh", str(work))
    try:
        _no_environ(monkeypatch)
        assert child.pid in cc.pane_pids(str(work / "c.sock"), str(work))
    finally:
        child.kill()
        child.wait()


def test_a_process_of_another_side_is_not_counted(tmp_path, monkeypatch):
    work, other = tmp_path / "side", tmp_path / "side2"
    work.mkdir()
    other.mkdir()
    child = _detached(other, "sleep", "30")
    try:
        _no_environ(monkeypatch)
        assert child.pid not in cc.pane_pids(str(work / "c.sock"), str(work))
    finally:
        child.kill()
        child.wait()


def test_the_source_reads_no_environ_file():
    src = (ROOT / "clients" / "coppice_compare.py").read_text(encoding="utf-8")
    assert '"environ"' not in src and "/environ" not in src
