"""docs/start-here.md, the Go build: a stranger can reach `daisugi` after
scripts/install.sh.

In a fresh Ubuntu 24.04 container (18 Nov 2026) install.sh put daisugi in
~/.local/bin, but that folder did not exist when the login shell started,
so it was not on PATH and the page's next command was "command not found".
The page must give the line that fixes the current shell.
"""

from __future__ import annotations

from pathlib import Path

PAGE = Path(__file__).resolve().parent.parent / "docs" / "start-here.md"


def _go_section() -> str:
    text = PAGE.read_text(encoding="utf-8")
    return text.split("## The Go build", 1)[1].split("\n## ", 1)[0]


def test_the_go_section_gives_the_path_line_before_the_next_commands():
    go = _go_section()
    line = 'export PATH="$HOME/.local/bin:$PATH"'
    assert line in go
    assert go.index(line) < go.index("Then run the same three commands")
