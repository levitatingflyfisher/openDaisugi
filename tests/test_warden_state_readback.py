"""Text a line writes can come back on the same line as a path it writes
to. So the state rule asks whether a line names a data dir of the whole
line, data included, and places the writes from the line with its data
cut out (security O45). A note
that names the dir is still no write there. The Go twin is
clients/go/internal/warden/statereadback_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.shell_decompose import parser_available
from opendaisugi.warden import evaluate_call

pytestmark = pytest.mark.skipif(not parser_available(), reason="no bash parser")

STATE = "only the operator writes there"


@pytest.fixture
def data(tmp_path: Path, monkeypatch) -> Path:
    home = tmp_path / "home"
    d = tmp_path / "data"
    (d / "warden").mkdir(parents=True)
    (home / "w").mkdir(parents=True)
    monkeypatch.setenv("HOME", str(home))
    for v in ("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "COPPICE_DATA_DIR", "CDPATH"):
        monkeypatch.delenv(v, raising=False)
    return d


ALLOW_ALL = Envelope(
    generated_by="test",
    task="allow everything",
    permissions=Permission(
        file_read=["/**"], file_write=["/**"], shell=True, shell_allow_decomposition=True
    ),
)


def hit(data: Path, line: str) -> bool:
    """True when the warden refuses the line by the state rule."""
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": line},
        "session_id": "s1",
        "cwd": str(data.parent / "home" / "w"),
    }
    d = evaluate_call(payload, ALLOW_ALL, mode="audit", root=data / "warden")
    return STATE in (d.reason or "")


def test_cut_text_read_back_as_a_path_is_refused(data):
    w = f"{data}/warden"
    for line in (
        f'echo "{w}" > f && xargs -a f -I{{}} cp a {{}}/b',
        f'echo "{w}" > f; cp a "$(cat f)/b"',
        f'printf "%s" "{w}" > f && xargs -a f -I{{}} touch {{}}/b',
        f"cat > f <<EOF\n{w}\nEOF\nxargs -a f -I{{}} cp a {{}}/b",
        f"sed -i 's|x|{w}|' f && xargs -a f -I{{}} cp a {{}}/b",
    ):
        assert hit(data, line), line


def test_a_note_that_names_the_dir_is_no_write_there(data):
    w = f"{data}/warden"
    for line in (
        f'echo "the warden keeps its state in {w}" > notes.md',
        f"cat > notes.md <<'EOF'\nstate: {w}\nEOF",
        f"cd /tmp && cat > notes.md <<'EOF'\nstate: {w}\nEOF\nls",
        f"grep -rn '{w}' src | head",
    ):
        assert not hit(data, line), line


def test_a_note_and_a_program_the_rule_does_not_know_is_refused(data):
    w = f"{data}/warden"
    assert hit(data, f"cat > notes.md <<'EOF'\n{w}\nEOF\ngo test ./...")
