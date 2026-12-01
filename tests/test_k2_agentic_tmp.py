"""The fixture normalizer names an agentic scratch path by placeholder, and
does it in one pass over the text: a long line with no space or quote in it
(the stage-F "huge line" cases) must not make it backtrack."""

from __future__ import annotations

import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "clients"))

from k2_cases import _AGENTIC_TMP  # noqa: E402


def _sub(text: str) -> str:
    return _AGENTIC_TMP.sub("{AGENTIC_TMP}", text)


def test_a_scratch_path_becomes_the_placeholder() -> None:
    assert _sub("cd /var/x/tmp/daisugi-agentic-a1_B && ls") == "cd {AGENTIC_TMP} && ls"
    assert _sub("\"/p/tmp/daisugi-agentic-q\", 'a/tmp/daisugi-agentic-r'") == (
        "\"{AGENTIC_TMP}\", '{AGENTIC_TMP}'"
    )
    assert _sub("x\\a/tmp/daisugi-agentic-z") == "x\\{AGENTIC_TMP}"


def test_text_without_a_scratch_path_is_left_alone() -> None:
    text = "a /tmp/daisugi-other b tmp/daisugi-agentic-"
    assert _sub(text) == text


def test_a_long_line_with_no_separator_is_one_pass() -> None:
    line = "abcdefgh" * 150_000
    t = time.monotonic()
    assert _sub(line) == line
    assert time.monotonic() - t < 1.0
