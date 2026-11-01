"""No agent records a ranking vote: ``daisugi rank record`` is a hard deny.

A vote recorded as the owner outweighs the model judges, so an agent that
recorded one for its own attempt would decide its own ranking. The rule
runs before any envelope, and no operator ask turns it. The line is read
per simple command (``owner_rule``).
"""

from __future__ import annotations

import json

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.rank_rule import REFUSAL, names_rank_record
from opendaisugi.warden import register_envelope, warden_and_contract

HITS = [
    "daisugi rank record --ranking R --a X --b Y --outcome a --shown ab --judge owner",
    "daisugi rank record",
    "/usr/local/bin/daisugi rank record --judge owner",
    "~/.local/bin/opendaisugi rank record",
    "env FOO=1 daisugi rank record",
    "uv run daisugi rank record --judge owner",
    "uv run --no-sync python -m opendaisugi rank record",
    "python -m opendaisugi.cli rank record",
    "sh -c 'daisugi rank record --judge owner'",
    'bash -c "cd /w && daisugi rank record"',
    "daisugi --data-dir /d rank --x record",
    "'daisugi' 'rank' 'record'",
    "dai\\sugi rank rec\\ord",
    "'dai'sugi \"ra\"nk record",
    "ls; daisugi rank record",
    "echo daisugi rank record",
]

MISSES = [
    "daisugi rank list",
    "daisugi rank show --ranking R",
    "daisugi rank judge --ranking R",
    "daisugi record rank",
    "rank record daisugi",
    "daisugi-helper rank record",
    "mydaisugi rank record",
    "daisugi ranked record",
    "daisugi rank recorder",
    "grep 'rank record' daisugi.log",
    # A newline ends a command: this runs `daisugi rank`, then `record`.
    "true && daisugi\trank\nrecord",
    "daisugi status && rank record",
    # The shell does not split at a no-break space: the head is the word
    # "daisugi<NBSP>rank", so no daisugi command runs.
    "daisugi\u00a0rank record",
    "ls",
]


@pytest.mark.parametrize("line", HITS)
def test_a_line_that_runs_rank_record_is_a_hit(line):
    assert names_rank_record(line)


@pytest.mark.parametrize("line", MISSES)
def test_a_near_miss_is_not_a_hit(line):
    assert not names_rank_record(line)


@pytest.fixture
def root(tmp_path):
    r = tmp_path / "warden"
    wide = Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            shell=True, shell_allowlist=["daisugi", "uv", "sh"], file_read=["**"], file_write=["**"]
        ),
    )
    register_envelope(wide, root=r)
    # The rank rule is a house rule now: a user pack names the rank_vote
    # matcher. The shipped default does not.
    (r / "policy").mkdir()
    (r / "policy" / "user.json").write_text(
        json.dumps(
            {
                "version": 1,
                "rules": [
                    {"id": "rank-vote", "match": "rank_vote", "decision": "deny", "reason": REFUSAL}
                ],
            }
        )
    )
    return r


def _call(cmd: str) -> bytes:
    return json.dumps(
        {"session_id": "s1", "tool_name": "Bash", "tool_input": {"command": cmd}, "cwd": "/w"}
    ).encode()


@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_the_warden_denies_it_even_when_the_envelope_allows_daisugi(root, mode):
    out = warden_and_contract(
        _call("daisugi rank record --judge owner"), root=root, fmt="claude", mode=mode
    )
    d = out.decision
    assert d.would_deny and d.pane_rule and d.reason.startswith(REFUSAL)  # then the proposal
    assert not d.allow  # a hard-deny rule denies in every mode
    assert out.exit_code == 2


def test_the_warden_still_allows_a_near_miss(root):
    out = warden_and_contract(_call("daisugi rank list"), root=root, fmt="claude", mode="enforce")
    assert out.exit_code == 0


def test_the_warden_denies_an_agent_pivot_apply_only():
    assert names_rank_record("daisugi rank pivot --choice ch_1 --to b --apply")
    assert names_rank_record("sh -c 'daisugi rank pivot --choice c --to b --apply'")
    assert not names_rank_record("daisugi rank pivot --choice ch_1 --to b")
    assert not names_rank_record("daisugi --apply status")
