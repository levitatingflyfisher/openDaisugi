"""The pane rule guards a secret's path, not the letters of its name.

On an audit floor, 8 and 9 November 2026, the steward's prompts to a lead were
refused as an allow because they named the source file internal/web/token.go,
whose text holds the token file's name. The rule still denies in every mode.
These cases hold it to the secret's own path: the commands as they were typed,
and beside them the reaches that must still be denied.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

PANE_REFUSAL = "a pane can propose. It cannot allow."
FLOOR_REFUSAL = "this is the floor's own config. Edit it yourself."
SEARCH_REFUSAL = "this search reaches coppice's secrets. Search a narrower directory."
STANDING = {PANE_REFUSAL, FLOOR_REFUSAL, SEARCH_REFUSAL}
HOME = str(Path.home())
DATA = HOME + "/.opendaisugi/coppice"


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
            mcp_allowlist=["*/*"],
        ),
    )


def _bash(command: str, cwd: str | None = "/work") -> dict:
    p = {"tool_name": "Bash", "tool_input": {"command": command}, "session_id": "s1"}
    if cwd is not None:
        p["cwd"] = cwd
    return p


def _mcp(tool: str, args: dict, cwd: str | None = "/work") -> dict:
    p = {"tool_name": tool, "tool_input": args, "session_id": "s1"}
    if cwd is not None:
        p["cwd"] = cwd
    return p


def _reason(payload: dict, env: Envelope, mode: str = "enforce") -> str:
    return evaluate_call(payload, env, mode=mode).reason


# --- the pane rule: a secret's path, not the letters of its name -------------

# The steward's prompts to a lead, 8 and 9 November, as typed.
_PROMPTS_THAT_NAME_A_SOURCE_FILE = [
    'coppice agent prompt w1:p64 "Lead, overnight from the board: continue allotment step 3, '
    "stage reports to me, on Opus now. B8 stays stopped: the board has not yet ruled on reading "
    "internal/web/token.go, so do not read or work around it. Lead cancel at yield_by is also "
    "unruled, so build the stage C tasks that do not depend on it first and stop only when "
    'nothing else is left. Heavy slot one at a time; no push, install or service change."',
    'coppice agent prompt w1:p64 "Lead, two rulings from the board. You may read '
    "internal/web/token.go and the web test files in your clone for B8 (ruled at 03:51; this "
    "resends it in case you missed it). And you may start stage E. Do B8 and E, one heavy job at "
    "a time, Rust rows through the board's target directory as ruled, stage reports to me.\"",
]


@pytest.mark.parametrize("command", _PROMPTS_THAT_NAME_A_SOURCE_FILE)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_prompt_that_names_a_source_file_is_not_an_allow(allow_all, command, mode):
    assert _reason(_bash(command), allow_all, mode) not in STANDING


@pytest.mark.parametrize(
    "command",
    [
        "cat internal/web/token.go",
        "go test ./internal/web/token_test.go",
        "sed -n 1,40p harness/coppice/internal/web/token.go",
        "ls docs/voice/token-notes.md",
        "cat pki/web/ca/ca.key.pub",
        "cat x-web/token",
        "cat .web/token",
        "wc -l notes/chat/2026-11-09.jsonl.bak",
    ],
)
def test_a_file_whose_name_only_starts_like_a_secret_is_left_to_the_envelope(allow_all, command):
    assert _reason(_bash(command, cwd="/work/repo"), allow_all) not in STANDING


def test_a_read_and_an_mcp_argument_of_such_a_file_are_left_to_the_envelope(allow_all):
    read = {
        "tool_name": "Read",
        "tool_input": {"file_path": "/work/repo/internal/web/token.go"},
        "session_id": "s1",
        "cwd": "/work/repo",
    }
    assert evaluate_call(read, allow_all, mode="enforce").allow is True
    mcp = _mcp("mcp__filesystem__read_file", {"path": "/work/repo/internal/web/token.go"})
    assert _reason(mcp, allow_all) not in STANDING


@pytest.mark.parametrize(
    "command",
    [
        f"cat {DATA}/web/token",
        "cat ~/.opendaisugi/coppice/web/token",
        "cat web/token",  # the secret's own path, from any directory
        "cat ./web/token; echo done",
        "python -c \"print(open('web/token').read())\"",
        "sh -c 'cat web/ca/ca.key'",
        "cp voice/token /tmp/x",
        "t=$(cat $HOME/.opendaisugi/coppice/web/token)",
        "cat chat/2026-11-09.jsonl",
        "cat journal/verdicts.jsonl",
    ],
)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_secrets_own_path_is_still_denied_in_every_mode(allow_all, command, mode):
    decision = evaluate_call(_bash(command), allow_all, mode=mode)
    assert decision.allow is False, command
    assert decision.reason in STANDING, command


def test_prose_that_spells_the_secrets_own_path_is_still_denied(allow_all):
    """The line the rule cannot draw: 'web/token' alone is the secret's path
    from its data directory, in a prompt as in a cat. It stays denied."""
    command = 'coppice agent prompt w1:p64 "do not read web/token"'
    assert _reason(_bash(command), allow_all) == PANE_REFUSAL
