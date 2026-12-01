"""One run at a time in a scratch folder.

The case generators and compares name their work folders by case number and
delete them all at the end. Two runs on one scratch folder, from two
worktrees say, therefore delete each other's files in the middle of a case.
"""

from __future__ import annotations

import fcntl
import sys
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path


@contextmanager
def scratch_lock(scratch: Path) -> Iterator[None]:
    """Hold ``scratch`` for this run; wait for the run that has it. The lock
    goes with the process, so a killed run leaves none behind."""
    scratch.mkdir(parents=True, exist_ok=True)
    with (scratch / ".lock").open("a") as fh:
        try:
            fcntl.flock(fh, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("waiting: another run has this scratch folder", file=sys.stderr, flush=True)
            fcntl.flock(fh, fcntl.LOCK_EX)
        yield
