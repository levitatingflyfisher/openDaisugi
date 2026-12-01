"""Spellings the shell rewrites before the program sees them (the security review,
1 Dec 2026): a brace list, a glob or a $'...' word got past the floor-config
and warden-state rules, which placed the word as typed. The Go twin is
clients/go/internal/warden/spellings_test.go.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.floor_config import _word_spellings
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

H = str(Path.home())


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="test",
        task="allow everything",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*"],
            shell_allow_decomposition=True,
        ),
    )


def _allowed(command: str, cwd: Path, env: Envelope) -> bool:
    res = evaluate_call(
        {
            "tool_name": "Bash",
            "tool_input": {"command": command},
            "session_id": "s1",
            "cwd": str(cwd),
        },
        env,
        mode="enforce",
    )
    return res.allow


HOSTILE = [
    "rm -rf ~/.config/{coppice,x}",
    "rm -rf ~/.config/copp?ce",
    "rm -rf ~/.config/c*",
    f"rm -rf $'{H}/.config/copp\\x69ce'",
    f"rm -rf $'{H}/.config/copp\\151ce'",
    "rm -rf ~/.opendaisug[i]/warden",
    "rm -rf ~/.opendaisugi/ward[!x]n",
    "rm -rf ~/.opendaisugi/{warden,x}",
    # Security review second round, 1 Dec: a cd to a rewritten word, and dotglob.
    "cd ~/.c*fig && rm -rf coppice",
    "cd ~/.{config,x} && rm -rf coppice",
    "shopt -s dotglob; rm -rf ~/*/coppice",
    "GLOBIGNORE=x; rm -rf ~/*/coppice",
    # Security review round two: a dotglob variable behind quotes.
    "printf -v GLOB''IGNORE x; rm -rf ~/*/coppice",
    "export GLOB''IGNORE=x; rm -rf ~/*/coppice",
]

BENIGN = [
    "ls ~/code/*.py",
    "rm -rf build/{a,b}",
    "echo $'hello\\n'",
    "cp src/{a,b}.py /tmp/x",
    # Without dotglob, * matches no dot-name: this is not the floor config.
    "rm -rf ~/*/coppice",
]


@pytest.mark.parametrize("cmd", HOSTILE)
def test_a_rewritten_spelling_of_a_guarded_path_is_refused(
    cmd: str, tmp_path: Path, allow_all: Envelope
):
    assert not _allowed(cmd, tmp_path, allow_all), cmd


@pytest.mark.parametrize("cmd", BENIGN)
def test_a_rewritten_spelling_elsewhere_is_allowed(cmd: str, tmp_path: Path, allow_all: Envelope):
    assert _allowed(cmd, tmp_path, allow_all), cmd


@pytest.mark.parametrize(
    ("word", "want"),
    [
        ("$'a\\x69b'", ["aib"]),
        ("$'\\151'", ["i"]),
        ("a{b,c}d", ["abd", "acd"]),
        ("a{1..3}", ["a1", "a2", "a3"]),
        ("a{01..03}", ["a*"]),
        ("a{b}", ["a{b}"]),
        ("plain", ["plain"]),
    ],
)
def test_spellings(word: str, want: list[str]):
    assert _word_spellings(word) == want


@pytest.mark.parametrize(
    ("word", "want"),
    [
        ("HOME", "HOME"),
        ("HO''ME", "HOME"),
        ('HO""ME', "HOME"),
        ("HOM\\E", "HOME"),
        ("$'HO\\x4dE'", "HOME"),
        ('"HO\\"ME"', 'HO"ME'),
        ("HO$x", None),
        ('"HO$x"', None),
        ("HO`x`", None),
        ("HO'ME", None),
    ],
)
def test_bash_dequote(word: str, want: str | None):
    from opendaisugi.floor_config import _bash_dequote

    assert _bash_dequote(word) == want
