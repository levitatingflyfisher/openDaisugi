"""The search refusal names the fix when a plain-name cd caused it.

On 17 Nov the search rule refused a line from the book clone
(cmd-91d25d8d43a7fb6b): ``cd <book>; cd series/organizing-people; grep -rli
seam book/chapters ...``. bash may look a plain name such as
``series/organizing-people`` up in CDPATH (O33), so the warden cannot place
the cwd after it, and every relative search root then counts as reaching.
The rule stays (board ruling A, 14 Nov). The old refusal sent the agent to
"search a narrower directory", which cannot fix this line. When the line
passes with each plain-name cd written ``cd ./name``, a name bash never
looks up, the refusal says so, as the floor refusal does. Any other search
refusal is unchanged.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.search_rule import SEARCH_REFUSAL
from opendaisugi.warden import evaluate_call


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*", "/*/*", "./*"],
            shell_allow_decomposition=True,
        ),
    )


@pytest.fixture
def book(monkeypatch) -> Path:
    home = Path.home()
    root = home / "code" / "book"
    for d in ("series/organizing-people/book/chapters", "series/organizing-people/data", "go"):
        (root / d).mkdir(parents=True, exist_ok=True)
    for v in ("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "COPPICE_DATA_DIR", "CDPATH"):
        monkeypatch.delenv(v, raising=False)
    return root


def _reason(command: str, cwd: Path, env: Envelope) -> str:
    p = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": str(cwd),
    }
    return evaluate_call(p, env, mode="audit").reason


def _hint(*names: str) -> str:
    cds = ", ".join(f"cd ./{n}" for n in names)
    return (
        f"{SEARCH_REFUSAL} If you meant the folder here, write {cds}: "
        "bash may look a plain name up in CDPATH, so the warden cannot place it."
    )


def _line(book: Path, cd: str) -> str:
    return (
        f"cd {book}; rm -f .box-strip.py; {cd}; "
        "grep -rli 'seam' book/chapters book/leadership data/read-next.json; ls sources/boxes"
    )


def test_the_refused_line_names_the_fix(book, allow_all):
    line = _line(book, "cd series/organizing-people")
    assert _reason(line, book.parent, allow_all) == _hint("series/organizing-people")


def test_the_fix_it_names_passes(book, allow_all):
    line = _line(book, "cd ./series/organizing-people")
    assert not _reason(line, book.parent, allow_all).startswith(SEARCH_REFUSAL)


def test_each_plain_cd_is_named_once(book, allow_all):
    line = "cd series && cd organizing-people && grep -r x book; cd series && ls"
    assert _reason(line, book, allow_all) == _hint("series", "organizing-people")


@pytest.mark.parametrize(
    "line",
    [
        "grep -r x ~",
        # The line still reaches with ./ in front of the cd.
        "cd go && grep -r x ~",
        # A cd by a variable is not a plain name: no ./ form fixes it.
        'cd "$D" && grep -r x .',
        # A cd the warden cannot follow, not a plain name.
        'cd "$(git rev-parse --show-toplevel)" && grep -r x .',
    ],
)
def test_any_other_search_refusal_is_unchanged(book, allow_all, line):
    assert _reason(line, book, allow_all) == SEARCH_REFUSAL
