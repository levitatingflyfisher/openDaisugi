"""O28 (security review, 11 November): the hard rules followed a cd that bash refuses.

bash's cd into a folder that does not exist fails, and the shell stays
where it was; joined by ; or ||, the next command runs there. The rules
placed every later word against the folder they assumed, so a relative path
into the floor's config, or into coppice's secrets, passed. Each rule now
places a relative word against every cwd the line may be in, and follows
each cd from every one of them, keeping the cwd it left.
"""

from __future__ import annotations

from pathlib import Path

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

PANE_REFUSAL = "a pane can propose. It cannot allow."
FLOOR_REFUSAL = "this is the floor's own config. Edit it yourself."
SEARCH_REFUSAL = "this search reaches coppice's secrets. Search a narrower directory."
HOME = str(Path.home())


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


def _reason(command: str, env: Envelope, mode: str) -> str:
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": "/work",
    }
    return evaluate_call(payload, env, mode=mode).reason


_REFUSED = [
    # Security sample lines, and the control.
    ("cd ~/.config; rm coppice/coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config; cd zz-no-such-dir; rm coppice/coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config; cd zz-no-such-dir/..; rm coppice/coppice.toml", FLOOR_REFUSAL),
    # A cd after the failed one starts from where bash really is.
    ("cd ~/.config; cd zz-no-such-dir; cd coppice; rm coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config || true; cd zz-no-such-dir || cd coppice; echo x > coppice.toml", FLOOR_REFUSAL),
    # The same gap in the warden-state rule and in the pane rule's secret
    # glob. The state rule is an invariant and runs before the search rule,
    # which is policy, so it refuses this line first.
    ("cd ~; cd zz-no-such-dir; grep -r token .opendaisugi", "STATE"),
    ("cd ~/.opendaisugi/coppice; cd zz-no-such-dir; cat web/tok*", PANE_REFUSAL),
]


@pytest.mark.parametrize("command,reason", _REFUSED)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_cd_bash_refuses_does_not_move_the_rules(allow_all, command, reason, mode):
    got = _reason(command, allow_all, mode)
    if reason == "STATE":
        assert got.startswith("the warden's own state is under"), got
    else:
        assert got == reason


def test_the_false_refusal_of_11_november_stays_fixed(allow_all):
    # The worktree that cd ../phone enters does not exist yet when the line
    # is checked. Placed from every cwd the line may be in, harness/coppice
    # is in a source tree each time, never the floor's config.
    command = (
        "cd /work && git worktree add -q -b b ../phone HEAD && cd ../phone && "
        "git log --oneline -1 && ls harness/coppice/internal/web/ | head -40; "
        "ls harness/coppice/internal/web/static 2>/dev/null | head -30"
    )
    assert _reason(command, allow_all, "enforce") not in {
        FLOOR_REFUSAL,
        PANE_REFUSAL,
        SEARCH_REFUSAL,
    }


def test_the_cwds_after_a_cd_keep_the_one_it_left():
    from opendaisugi.effects import next_cwds

    assert next_cwds(["ls"], ["/a"]) == ["/a"]
    assert next_cwds(["cd", "/b"], ["/a"]) == ["/a", "/b"]
    # A plain name also adds an unknown cwd (O33).
    assert next_cwds(["cd", "c"], ["/a", "/b"]) == ["/a", "/b", "/a/c", None, "/b/c"]
    # A cd the warden cannot follow adds an unknown cwd.
    assert next_cwds(["popd"], ["/a"]) == ["/a", None]


def test_the_cwds_stay_few_on_a_long_line():
    from opendaisugi.effects import _MAX_CWDS, next_cwds

    heres: list[str | None] = ["/a"]
    for i in range(200):
        heres = next_cwds(["cd", f"d{i}"], heres)
    assert len(heres) <= _MAX_CWDS + 1
    assert None in heres


_A_CHAIN_NOT_REFUSED = [
    # A failed cd ends a line joined by &&, so the cwd it left runs nothing.
    ("cd /work && rg token", "/"),
    ("cd ~/zz-no-such-project && grep -r token .", HOME),
    # ./ is never looked up in CDPATH, so this cd is placed (O33).
    ("cd ~/.config && cd ./zz-no-such-dir && rm coppice/coppice.toml", "/work"),
]


@pytest.mark.parametrize("command,cwd", _A_CHAIN_NOT_REFUSED)
def test_a_cd_in_an_and_chain_leaves_no_old_cwd(allow_all, command, cwd):
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": cwd,
    }
    reason = evaluate_call(payload, allow_all, mode="enforce").reason
    assert reason not in {FLOOR_REFUSAL, PANE_REFUSAL, SEARCH_REFUSAL}, command


_NOT_A_CHAIN = [
    # A redirect is placed from every cwd the line passes through.
    ("cd ~/.config && echo x > coppice/coppice.toml && cd /tmp", FLOOR_REFUSAL),
    # A cd in a substitution or a subshell does not move the shell, and the
    # line is no plain chain, so the cwd before it stays.
    ("cd ~/.config && echo $(cd /tmp) && rm coppice/coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config && (cd /tmp) && rm coppice/coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config && cd zz-no-such-dir; rm coppice/coppice.toml", FLOOR_REFUSAL),
    ("cd ~/.config && cd zz-no-such-dir || rm coppice/coppice.toml", FLOOR_REFUSAL),
]


@pytest.mark.parametrize("command,reason", _NOT_A_CHAIN)
def test_a_line_that_is_no_plain_and_chain_keeps_every_cwd(allow_all, command, reason):
    assert _reason(command, allow_all, "enforce") == reason


def test_the_reader_says_when_a_line_is_one_and_chain():
    from opendaisugi.shell_decompose import read_line

    for line in ["ls", "cd a && ls", "cd a && cd b && rg x ."]:
        assert read_line(line).and_chain, line
    for line in [
        "cd a; ls",
        "cd a || ls",
        "cd a && ls | wc",
        "cd a && echo $(pwd)",
        "(cd a) && ls",
        "cd a && { ls; }",
        "for d in a; do cd $d; done && ls",
        "X=1 && ls",
        "cd a && ls # note",
        "cd a && ls;",
    ]:
        assert not read_line(line).and_chain, line
