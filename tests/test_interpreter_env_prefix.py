"""Security O13: leading ``NAME=value`` assignments must not hide a wrapped command.

The head check skipped leading assignments while ``parse_interpreter`` did
not, so ``A=1 sh -c "rm -rf /home"`` with ``sh`` allowlisted read ``A=1`` as
the head, found no interpreter and never checked the ``rm`` inside. Each case
below has twins with one and two assignments in front, and each twin must get
the verdict of its original.
"""

from __future__ import annotations

import random

import pytest

from opendaisugi.interpreter_parse import leading_assignments, parse_interpreter
from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep
from opendaisugi.verify import check_permissions


def _env(allowlist):
    return Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            shell=True, shell_allowlist=list(allowlist), file_read=["**"], file_write=["**"]
        ),
        shell_interpreter_policy="surface",
    )


def _denied(command, allowlist):
    plan = ActionPlan(source="t", task="t", steps=[ShellStep(id="s1", command=command)])
    return bool(check_permissions(plan, _env(allowlist)))


# (command, allowlist, denied)
CASES = [
    ('sh -c "rm -rf /home"', ["sh", "echo"], True),
    ('sh -c "echo hello"', ["sh", "echo"], False),
    ("""bash -c "sh -c 'rm file'" """, ["bash", "sh", "echo"], True),
    ("xargs -n1 rm", ["xargs", "echo"], True),
    ("xargs -n1 echo", ["xargs", "echo"], False),
    ("find . -name x -exec rm {} ;", ["find", "echo"], True),
    ("timeout 5 rm -rf /home", ["timeout", "echo"], True),
    ("timeout 5 echo hi", ["timeout", "echo"], False),
    ("env FOO=1 rm -rf /home", ["env", "echo"], True),
]
PREFIXES = ["A=1 ", "A=1 B=two ", 'MSG="two words" ', "env NAME=value "]


@pytest.mark.parametrize("command,allowlist,denied", CASES)
def test_the_original_has_the_expected_verdict(command, allowlist, denied):
    assert _denied(command, allowlist) is denied


@pytest.mark.parametrize("prefix", PREFIXES)
@pytest.mark.parametrize("command,allowlist,denied", CASES)
def test_a_twin_with_leading_assignments_gets_the_same_verdict(prefix, command, allowlist, denied):
    allow = allowlist + (["env"] if prefix.startswith("env ") else [])
    assert _denied(prefix + command, allow) is denied, prefix + command


def test_the_parser_finds_the_interpreter_behind_assignments():
    payload = parse_interpreter('A=1 B="x y" sh -c "rm -rf /home"')
    assert payload is not None and payload.head == "sh"
    assert payload.inner_commands == ["rm -rf /home"]


def test_assignments_alone_are_no_interpreter():
    assert parse_interpreter("A=1 B=2") is None


def test_leading_assignments_counts_only_the_leading_ones():
    assert leading_assignments(["A=1", "B=2", "sh", "C=3"]) == 2
    assert leading_assignments(["sh", "A=1"]) == 0
    assert leading_assignments(["=x", "sh"]) == 0
    assert leading_assignments(["1A=x", "sh"]) == 0


def test_for_any_assignments_the_verdict_is_that_of_the_command():
    """A property, from a seeded generator: verdict(A + C) == verdict(C)."""
    rng = random.Random(13)
    names = ["A", "B_2", "_x", "LANG", "PATH"]
    values = ["1", "", "x/y", '"a b"', "'c d'", "a=b"]
    for _ in range(200):
        command, allowlist, _denied_expected = rng.choice(CASES)
        prefix = "".join(
            f"{rng.choice(names)}={rng.choice(values)} " for _ in range(rng.randint(1, 3))
        )
        assert _denied(prefix + command, allowlist) is _denied(command, allowlist), prefix + command
