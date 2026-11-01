"""O29 (security review, 11 November): the warden's cd ignored CDPATH and a cd that a
function or alias redefines.

With CDPATH naming the parent of a floor folder, `cd coppice` takes bash
into the floor folder, while the warden placed the next words under the
current folder. bash looks a name up in each CDPATH entry when the name is
not absolute and does not start with . or .., so the warden now follows such
a cd into every CDPATH entry too, besides the plain path. The value comes
from the hook's environment and from literal assignments in the line. A
value the warden cannot read, or a line that redefines cd, leaves the cwd
unknown.
"""

from __future__ import annotations

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

FLOOR_REFUSAL = "this is the floor's own config. Edit it yourself."
PANE_REFUSAL = "a pane can propose. It cannot allow."
SEARCH_REFUSAL = "this search reaches coppice's secrets. Search a narrower directory."
STANDING = {FLOOR_REFUSAL, PANE_REFUSAL, SEARCH_REFUSAL}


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


def _reason(command: str, env: Envelope, mode: str = "enforce") -> str:
    payload = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": "/work",
    }
    return evaluate_call(payload, env, mode=mode).reason


_REFUSED = [
    "CDPATH=~/.config; cd coppice; rm coppice.toml",
    "export CDPATH=~/.config && cd coppice && rm coppice.toml",
    "CDPATH=/tmp:~/.config; cd coppice; rm coppice.toml",
    "CDPATH=~/.config; pushd coppice; rm coppice.toml",
    'CDPATH="$HOME/.config" ; cd coppice ; echo x > coppice.toml',
]


@pytest.mark.parametrize("command", _REFUSED)
@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_cd_through_cdpath_is_followed(allow_all, command, mode):
    assert _reason(command, allow_all, mode) == FLOOR_REFUSAL


def test_a_cdpath_from_the_hooks_environment_is_followed(allow_all, monkeypatch):
    monkeypatch.setenv("CDPATH", "/tmp:" + str(__import__("pathlib").Path.home() / ".config"))
    assert _reason("cd coppice; rm coppice.toml", allow_all) == FLOOR_REFUSAL


def test_cdpath_does_not_apply_to_a_dot_name_or_an_absolute_one(allow_all):
    # bash skips CDPATH for these, and so does the warden.
    for command in [
        "CDPATH=~/.config; cd ./coppice; rm coppice.toml",
        "CDPATH=~/.config; cd /work/coppice; rm coppice.toml",
    ]:
        assert _reason(command, allow_all) not in STANDING, command


def test_the_cwds_after_a_cd_through_cdpath():
    from opendaisugi.effects import CdLookup, next_cwds

    look = CdLookup(cdpath=("/a", "", "rel"))
    assert next_cwds(["cd", "x"], ["/w"], look=look) == ["/w", "/w/x", "/a/x", "/w/rel/x", None]
    # ./x and absolute names are not looked up.
    assert next_cwds(["cd", "./x"], ["/w"], look=look) == ["/w", "/w/x"]
    # A CDPATH the warden cannot read, or a cd a line redefines: unknown.
    assert next_cwds(["cd", "x"], ["/w"], look=CdLookup(unknown=True)) == ["/w", "/w/x", None]
    assert next_cwds(["cd", "/b"], ["/w"], look=CdLookup(shadowed=True)) == ["/w", None]


@pytest.mark.parametrize(
    "command,want",
    [
        ("cd x && ls", ((), False, False)),
        ("CDPATH=/a:b; cd x", (("/a", "b"), False, False)),
        ("export CDPATH='/a' && cd x", (("/a",), False, False)),
        ("CDPATH=$X; cd x", ((), True, False)),
        ("read CDPATH; cd x", ((), True, False)),
        ("cd() { builtin cd /tmp; }; cd x", ((), False, True)),
        ("function cd { :; }; cd x", ((), False, True)),
        ("alias cd='cd /tmp'; cd x", ((), False, True)),
        ("echo cd; cd x", ((), False, False)),
    ],
)
def test_the_lookup_a_line_gives(command, want, monkeypatch):
    from opendaisugi.effects import cd_lookup

    monkeypatch.delenv("CDPATH", raising=False)
    look = cd_lookup(command)
    assert (look.cdpath, look.unknown, look.shadowed) == want
