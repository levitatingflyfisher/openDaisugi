"""ADR-0026's names stay: scripts/names-check.sh passes on the tracked tree.

Nothing ran the check for a month and 560 old words drifted back in. Running it with
the suite keeps the owner's renames (warden, router, steward) from drifting again.
"""

from __future__ import annotations

import shutil
import subprocess
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parent.parent
ALLOW = REPO / "scripts" / "names-allow.txt"

needs_git = pytest.mark.skipif(
    shutil.which("git") is None or not (REPO / ".git").exists(), reason="needs the git checkout"
)


def _check(*flags: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(  # noqa: S603 - the repo's own check
        ["/bin/bash", str(REPO / "scripts" / "names-check.sh"), *flags],
        cwd=REPO,
        capture_output=True,
        text=True,
        timeout=120,
        check=False,
    )


def _allow_lines(kind: str) -> list[str]:
    # The same reading as names-check.sh: cut at the first #, then trim.
    out = []
    for ln in ALLOW.read_text(encoding="utf-8").splitlines():
        body = ln.split("#", 1)[0].rstrip()
        if body.startswith(kind + " "):
            out.append(body[len(kind) + 1 :].strip())
    return out


@needs_git
def test_no_old_part_name_is_left():
    r = _check()
    hits = r.stdout.splitlines()
    assert r.returncode == 0, (
        f"{len(hits)} old names (ADR-0026); allowlist: scripts/names-allow.txt\n"
        + "\n".join(hits[:40])
    )


@needs_git
def test_every_path_line_covers_a_hit():
    """A path line that covers no old word, or sits under another path line, only hides future drift."""
    every_hit = _check("--no-paths", "--no-phrases").stdout.splitlines()
    prefixes = _allow_lines("path")
    covered = [q for q in prefixes for p in prefixes if p != q and q.startswith(p)]
    assert covered == [], f"path lines already covered by a shorter one: {covered}"
    idle = [p for p in prefixes if not any(h.startswith(p) for h in every_hit)]
    assert idle == [], f"path lines that cover no hit; remove them: {idle}"


@needs_git
def test_every_phrase_line_hides_a_hit():
    """A phrase that hides nothing would silently allow the next line that holds it."""
    hits = [h.lower() for h in _check("--no-phrases").stdout.splitlines()]
    idle = [p for p in _allow_lines("phrase") if not any(p.lower() in h for h in hits)]
    assert idle == [], f"phrase lines that hide no hit; remove them: {idle}"
