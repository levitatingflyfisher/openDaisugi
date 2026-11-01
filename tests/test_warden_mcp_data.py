"""The floor rule reads an MCP argument as data, not as a shell line.

On an audit floor, 8 November 2026, the pathway lookup the house rules require
was refused as the floor's own config when its task said "coppice": the task
was read as a shell line with no known directory, where a bare word that names
a guarded directory counts. The rule still denies in every mode. These cases
hold it to arguments that name the floor's config.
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


# --- the floor rule: an MCP argument is data, not a shell line ---------------

_TASKS_THAT_SAY_COPPICE = [
    "plan the allotment hooks in coppice",
    "Fix coppice spawn tool so the model argument is passed as --model to the harness",
    "make coppice pane list show the background shells",
    "cd into harness/coppice and run the server tests",
    "compare coppice with tmux",
]


@pytest.mark.parametrize("task", _TASKS_THAT_SAY_COPPICE)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_pathway_lookup_whose_task_says_coppice_is_not_the_floors_config(allow_all, task, mode):
    """mcp__opendaisugi__find_pathway, which the house rules require before
    any plan of three steps: the steward's and a lead's calls were refused."""
    decision = evaluate_call(
        _mcp("mcp__opendaisugi__find_pathway", {"task": task}), allow_all, mode=mode
    )
    assert decision.reason not in STANDING, task
    assert decision.allow is True, task


def test_the_same_task_with_no_cwd_in_the_call_is_left_to_the_envelope(allow_all):
    call = _mcp("mcp__opendaisugi__find_pathway", {"task": "plan the hooks in coppice"}, cwd=None)
    assert _reason(call, allow_all) not in STANDING


@pytest.mark.parametrize(
    "args",
    [
        {"path": "~/.config/coppice/coppice.toml", "content": "x"},
        {"path": HOME + "/.config/coppice/plugins/evil/run.py"},
        {"note": "then write " + HOME + "/.config/coppice/coppice.toml by hand"},
        {"note": "edit ~/.config/./coppice//coppice.toml and restart"},
        {"files": ["a.txt", "$HOME/.opendaisugi/coppice/web.json"]},
        {"path": "coppice.toml"},  # with the call's cwd inside the config dir, below
    ],
)
def test_an_mcp_argument_that_names_the_floors_config_is_still_denied(allow_all, args):
    cwd = HOME + "/.config/coppice" if args == {"path": "coppice.toml"} else "/work"
    decision = evaluate_call(_mcp("mcp__fs__write_file", args, cwd=cwd), allow_all, mode="audit")
    assert decision.allow is False, args
    assert decision.reason == FLOOR_REFUSAL, args


def test_a_relative_mcp_path_is_placed_from_the_calls_own_cwd(allow_all):
    args = {"path": "coppice/coppice.toml"}
    there = _mcp("mcp__fs__write_file", args, cwd=HOME + "/.config")
    assert _reason(there, allow_all) == FLOOR_REFUSAL
    elsewhere = _mcp("mcp__fs__write_file", args, cwd="/work/repo/harness")
    assert _reason(elsewhere, allow_all) not in STANDING
