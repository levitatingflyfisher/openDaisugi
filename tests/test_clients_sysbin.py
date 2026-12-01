"""The recorded cases' system PATH holds the box's programs but no agent:
an agent CLI installed system-wide must not change what a case records."""

from __future__ import annotations

import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "clients"))

import sysbin  # noqa: E402


def _prog(path: Path) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\n")
    path.chmod(0o755)
    return path


def _fresh(monkeypatch, tmp_path, dirs):
    monkeypatch.setattr(sysbin, "SYSTEM_DIRS", tuple(str(d) for d in dirs))
    monkeypatch.setattr(sysbin, "_built", None)
    monkeypatch.setenv("DAISUGI_SYSBIN_ROOT", str(tmp_path / "root"))


def test_agents_are_left_out_and_the_first_folder_wins(monkeypatch, tmp_path):
    usr, bin_ = tmp_path / "usr-bin", tmp_path / "bin"
    git = _prog(usr / "git")
    _prog(bin_ / "git")
    sh = _prog(bin_ / "sh")
    for agent in ("agy", "claude", "codex", "sprig", "daisugi"):
        _prog(usr / agent)
    (usr / "notes.txt").write_text("not a program")
    _fresh(monkeypatch, tmp_path, [usr, bin_])
    folder = Path(sysbin.system_path())
    assert sorted(os.listdir(folder)) == ["git", "sh"]
    assert os.readlink(folder / "git") == str(git)
    assert os.readlink(folder / "sh") == str(sh)


def test_the_folder_is_reused_and_rebuilt_when_the_programs_change(monkeypatch, tmp_path):
    usr = tmp_path / "usr-bin"
    _prog(usr / "git")
    _fresh(monkeypatch, tmp_path, [usr])
    first = sysbin.system_path()
    monkeypatch.setattr(sysbin, "_built", None)
    assert sysbin.system_path() == first
    _prog(usr / "make")
    monkeypatch.setattr(sysbin, "_built", None)
    second = sysbin.system_path()
    assert second != first and sorted(os.listdir(second)) == ["git", "make"]
    # Installing an agent changes nothing the cases see.
    _prog(usr / "agy")
    monkeypatch.setattr(sysbin, "_built", None)
    assert sysbin.system_path() == second


def test_fill_names_the_folder(monkeypatch, tmp_path):
    _prog(tmp_path / "usr-bin" / "git")
    _fresh(monkeypatch, tmp_path, [tmp_path / "usr-bin"])
    assert sysbin.fill("/x:{SYS}") == "/x:" + sysbin.system_path()
    assert sysbin.fill("/x:/y") == "/x:/y"
