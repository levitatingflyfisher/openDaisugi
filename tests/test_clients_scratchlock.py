"""Two runs of the case tools never share a scratch folder."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

CLIENTS = Path(__file__).resolve().parent.parent / "clients"
sys.path.insert(0, str(CLIENTS))

from scratchlock import scratch_lock  # noqa: E402

SECOND = (
    "import sys; from pathlib import Path\n"
    "sys.path.insert(0, sys.argv[1])\n"
    "from scratchlock import scratch_lock\n"
    "with scratch_lock(Path(sys.argv[2])):\n"
    "    print(Path(sys.argv[2], 'first-done').exists())\n"
)


def test_a_second_run_waits_for_the_first(tmp_path):
    with scratch_lock(tmp_path):
        second = subprocess.Popen(
            [sys.executable, "-c", SECOND, str(CLIENTS), str(tmp_path)],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        assert "waiting" in second.stderr.readline()
        (tmp_path / "first-done").touch()
    out, _ = second.communicate(timeout=30)
    assert out.strip() == "True" and second.returncode == 0


def test_the_lock_is_free_after_a_run(tmp_path):
    for _ in range(2):
        with scratch_lock(tmp_path):
            pass
