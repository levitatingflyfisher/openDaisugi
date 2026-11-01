"""No tracked file names a mount of a real machine.

The public repo carries no machine details. A mount path in a plan or a
script default once named the laptop's own disk. The fake mounts the tests
use are a short, known list, so any other name under /mnt/ fails here.
"""

import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FAKE_MOUNTS = {"a", "c", "home", "out", "ref", "x"}


def test_every_mount_path_in_the_repo_is_a_known_fake():
    out = subprocess.run(
        ["git", "grep", "-I", "-o", "-h", "-E", r"/mnt/[A-Za-z0-9_.-]+"],
        cwd=ROOT,
        capture_output=True,
        text=True,
        check=False,
    ).stdout
    names = {re.sub(r"^/mnt/", "", m) for m in out.split()}
    assert names <= FAKE_MOUNTS, sorted(names - FAKE_MOUNTS)
