"""The floor refusal names the fix when a plain-name cd caused it.

On 14 Nov the floor rule refused ``(cd clients/go && go test ./pando
./internal/hermesdb)``. bash may look a plain name such as ``clients/go``
up in CDPATH (O33), so the warden cannot place the cwd after it, and
``./pando`` then shares its last part with the Pando dir. The rule stays
(board ruling A, 14 Nov). When the line passes with each plain-name cd
written ``cd ./name``, a name bash never looks up, the refusal says so, so
the agent fixes the line in one try. Any other floor refusal is unchanged.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.floor_config import REFUSAL as FLOOR_REFUSAL
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call
from opendaisugi.warden_state_rule import refusal as state_refusal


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
def repo(monkeypatch) -> Path:
    home = Path.home()
    for d in ("code/app/clients/go/pando", ".config/coppice", ".opendaisugi/pando"):
        (home / d).mkdir(parents=True, exist_ok=True)
    (home / ".config" / "coppice" / "coppice.toml").write_text("x")
    for v in ("XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "COPPICE_DATA_DIR", "CDPATH"):
        monkeypatch.delenv(v, raising=False)
    return home / "code" / "app"


def _reason(command: str, cwd: Path, env: Envelope) -> str:
    p = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": str(cwd),
    }
    return evaluate_call(p, env, mode="audit").reason


def _state() -> str:
    """The warden-state refusal for this home's data dir. The state rule is
    an invariant and runs before the floor rule, which is policy, so a line
    both refuse gets this one, with the same ./ hint."""
    return state_refusal(str(Path.home() / ".opendaisugi"))


def _hint(*names: str, refusal: str = FLOOR_REFUSAL) -> str:
    cds = ", ".join(f"cd ./{n}" for n in names)
    return (
        f"{refusal} If you meant the folder here, write {cds}: "
        "bash may look a plain name up in CDPATH, so the warden cannot place it."
    )


def test_the_refused_test_run_names_the_fix(repo, allow_all):
    line = "(cd clients/go && go test ./pando ./internal/hermesdb -count=1)"
    assert _reason(line, repo, allow_all) == _hint("clients/go", refusal=_state())


def test_the_fix_it_names_passes(repo, allow_all):
    line = "(cd ./clients/go && go test ./pando ./internal/hermesdb -count=1)"
    assert _reason(line, repo, allow_all) != FLOOR_REFUSAL
    assert not _reason(line, repo, allow_all).startswith(FLOOR_REFUSAL)


def test_each_plain_cd_is_named_once(repo, allow_all):
    line = "cd clients && cd go && go vet ./pando; cd clients && ls"
    assert _reason(line, repo, allow_all) == _hint("clients", "go", refusal=_state())


@pytest.mark.parametrize(
    "line",
    [
        "cat ~/.config/coppice/coppice.toml",
        "sed -i s/a/b/ ~/.config/coppice/coppice.toml",
        # The line still reaches the floor with ./ in front of the cd.
        "cd go && cat ~/.config/coppice/coppice.toml",
    ],
)
def test_any_other_floor_refusal_is_unchanged(repo, allow_all, line):
    assert _reason(line, repo, allow_all) == FLOOR_REFUSAL


@pytest.mark.parametrize(
    "line",
    [
        # A cd by a variable is not a plain name: no ./ form fixes it.
        'cd "$D" && rm pando/a',
        # A cd the warden cannot follow, not a plain name.
        'cd "$(git rev-parse --show-toplevel)" && rm pando/a',
    ],
)
def test_a_line_the_state_rule_refuses_first_gets_no_hint(repo, allow_all, line):
    assert _reason(line, repo, allow_all) == _state()
