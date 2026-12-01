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


@pytest.mark.skipif(
    shutil.which("git") is None or not (REPO / ".git").exists(), reason="needs the git checkout"
)
def test_no_old_part_name_is_left():
    r = subprocess.run(  # noqa: S603 - the repo's own check
        ["/bin/bash", str(REPO / "scripts" / "names-check.sh")],
        cwd=REPO,
        capture_output=True,
        text=True,
        timeout=120,
        check=False,
    )
    hits = r.stdout.splitlines()
    assert r.returncode == 0, (
        f"{len(hits)} old names (ADR-0026); allowlist: scripts/names-allow.txt\n"
        + "\n".join(hits[:40])
    )
