"""What the Canopy stream shows and reads aloud for an item."""

from __future__ import annotations

import sys
import time
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "isometric-canopy"))

from canopy_core.v1_engine import _make_spoken_brief  # noqa: E402


@pytest.mark.parametrize(
    ("title", "body", "want"),
    [
        (
            "Round 3",
            "Judge completed Round 3.\n\n- Candidate A: **9.25 / 10** (WINNER)\n- Candidate B: 8.85 / 10",
            "Judge completed Round 3. Candidate A: 9.25 / 10 (WINNER) Candidate B: 8.85 / 10.",
        ),
        (
            "Reply from demo",
            "Handled in `demo` (Sandbox mode, $0.00 API cost). Next.",
            "Reply from demo. Handled in demo (Sandbox mode, $0.00 API cost). Next.",
        ),
        ("open v1.py now", "open v1.py now", "open v1.py now."),
        ("say **hi**", "say **hi**", "say hi."),
        (
            "Ready?",
            "See [the plan](https://example.com/a.b). Go! Later.",
            "Ready? See the plan. Go!",
        ),
        ("Only a title", "", "Only a title"),
        ("", "", "Update ready in Canopy."),
    ],
)
def test_a_brief_keeps_numbers_whole_and_drops_markdown(title: str, body: str, want: str) -> None:
    assert _make_spoken_brief(title, body) == want


def test_a_long_brief_is_cut_once() -> None:
    brief = _make_spoken_brief("", "word " * 100)
    assert len(brief) <= 220 and brief.endswith("...") and not brief.endswith("....")


@pytest.mark.parametrize("unit", ["[", "[a](", "[a](b", "](", "**", ". ", "`"])
def test_a_brief_of_broken_marks_is_made_at_once(unit: str) -> None:
    start = time.perf_counter()
    _make_spoken_brief("t", unit * 40_000)
    assert time.perf_counter() - start < 2
