"""The CLI compare reads two answers that differ only by the numbering of
minted ids as the same answer, and no other difference."""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "clients"))

from cli_compare import same_up_to_ids  # noqa: E402


def _run(t1: str, t2: str, p_a: str, p_b: str) -> dict:
    return {
        "exit": 0,
        "tree": {
            f"traces/{{{t1}}}.yaml": {"text": f"plan_id: {{{p_a}}}\n"},
            f"traces/{{{t2}}}.yaml": {"text": f"plan_id: {{{p_b}}}\n"},
        },
    }


def test_swapped_trace_numbers_are_the_same_answer() -> None:
    a = _run("TRACE1", "TRACE2", "PLAN3", "PLAN4")
    b = _run("TRACE1", "TRACE2", "PLAN4", "PLAN3")
    assert same_up_to_ids(a, b)


def test_a_real_difference_stays_one() -> None:
    a = _run("TRACE1", "TRACE2", "PLAN3", "PLAN4")
    b = _run("TRACE1", "TRACE2", "PLAN3", "PLAN3")
    assert not same_up_to_ids(a, b)
    c = {**a, "exit": 1}
    assert not same_up_to_ids(a, c)
