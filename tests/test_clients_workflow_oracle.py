"""CI checks the weave fixture against the oracle as it is now, not only the
Go binary against the fixture: the case writer keeps stored answers unless
it runs with --fresh, so without this a stale fixture passes every compare."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "clients"))

import garden_cases  # noqa: E402

WORKFLOW = ROOT / ".github" / "workflows" / "clients.yml"


def _job() -> dict:
    return yaml.safe_load(WORKFLOW.read_text(encoding="utf-8"))["jobs"]["weave-oracle"]


def test_the_oracle_job_reruns_every_weave_case_and_blocks() -> None:
    job = _job()
    assert job["needs"] == "go"
    assert "continue-on-error" not in job
    runs = [s.get("run", "") for s in job["steps"]]
    calls = [r for r in runs if "weave_compare.py" in r]
    assert len(calls) == 1
    call = " ".join(calls[0].split("\\\n"))
    assert "--oracle" in call and "--sprig" in call
    assert "--only" not in call and "--skip" not in call
    assert not any(s.get("continue-on-error") for s in job["steps"])


def test_the_job_has_room_for_the_rerun() -> None:
    assert _job()["timeout-minutes"] >= 60


def test_weave_sets_a_45_s_snap_window() -> None:
    # In a child: importing weave_cases here would change garden_cases for
    # every later test in the session.
    code = "import weave_cases, garden_cases; print(garden_cases.NOW_SNAP_S)"
    out = subprocess.run(
        [sys.executable, "-c", code],
        cwd=ROOT / "clients",
        capture_output=True,
        text=True,
        check=True,
    )
    assert out.stdout.strip() == "45.0"


def test_a_45_s_window_keeps_both_kinds_of_stamp(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(garden_cases, "NOW_SNAP_S", 45.0)
    t0 = 1_000_000.0
    assert garden_cases._offset(t0 + 44.0, t0) == "+0"
    assert garden_cases._offset(t0 + 61.0, t0) == "+60"
    assert garden_cases._offset(t0 + 88.0, t0) == "+60"
