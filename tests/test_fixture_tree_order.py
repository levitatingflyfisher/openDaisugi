"""The fixture tree readers list a tree in name order whatever order the disk
returns folders in. Minted ids ({PLANHASH1}, {RUN1}) are numbered in the
order they first appear, so a walk that follows the disk numbers them one
way on one machine and another way on the next."""

from __future__ import annotations

import os
import sys
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "clients"))

import cli_cases  # noqa: E402
import garden_cases  # noqa: E402
import pathway_cases  # noqa: E402

READERS = {
    "garden": garden_cases.read_tree,
    "cli": cli_cases.read_tree,
    "pathway": pathway_cases.read_tree,
}


def _lay_out(home: Path) -> None:
    for d in ("weave", "journal/rankings", "a"):
        (home / d).mkdir(parents=True)
        (home / d / "f.txt").write_text(d, encoding="utf-8")


def _reversed_walk(real):
    """os.walk, with each folder's subfolders handed over in reverse name
    order: a disk that returns them that way."""

    def walk(top, *args, **kwargs):
        for dirpath, dirnames, filenames in real(top, *args, **kwargs):
            dirnames.sort(reverse=True)
            yield dirpath, dirnames, filenames

    return walk


@pytest.mark.parametrize("name", sorted(READERS))
def test_a_tree_reads_in_name_order_whatever_the_disk_order(
    name: str, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    home = tmp_path / "home"
    _lay_out(home)
    # The CLI reader normalizes text against a short case root; the order is
    # what is tested here, so its text passes through as it is.
    monkeypatch.setattr(cli_cases, "norm_text", lambda text, *a, **k: text)
    plain = list(READERS[name](home))
    monkeypatch.setattr(os, "walk", _reversed_walk(os.walk))
    assert list(READERS[name](home)) == plain
    files = [k for k in plain if k.endswith("f.txt")]
    assert files == ["a/f.txt", "journal/rankings/f.txt", "weave/f.txt"]
