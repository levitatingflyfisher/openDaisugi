"""The coppice compare masks the clock values in a data dir file, so two
servers that make the same record in different seconds still agree."""

from __future__ import annotations

import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

from clients.coppice_compare import mask_file  # noqa: E402


def _layout(started: int, ended: int) -> str:
    return f'{{"panes": {{"w1:p1": {{"closed": true, "started_at": {started}, "ended_at": {ended}}}}}}}'


def test_records_made_in_different_seconds_agree() -> None:
    a = mask_file("layout.json", _layout(1798042549, 1798042551))
    b = mask_file("layout.json", _layout(1798042550, 1798042552))
    assert a == b
    assert '"started_at": "{MASKED}"' in a and '"ended_at": "{MASKED}"' in a


def test_other_numbers_stay_as_they_are() -> None:
    text = '{"cols": 120, "rows": 40, "next_pane": 2}'
    assert mask_file("layout.json", text) == text
