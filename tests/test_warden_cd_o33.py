"""O33 (security review, 11 November): CDPATH can come from places the warden never
sees (mise exports it from its own config, outside every start file). So a
cd to a plain name, one bash may look up in CDPATH, also leaves the cwd
unknown, CDPATH or not; with the bare-name rule of O31 that closes the
class without chasing each source. A name that starts with . or .., and an
absolute one, is never looked up, so those are followed exactly.
"""

from __future__ import annotations

import pytest

from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import evaluate_call

FLOOR_REFUSAL = "this is the floor's own config. Edit it yourself."


@pytest.fixture
def floor_home(tmp_path, monkeypatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    for var in ("CDPATH", "XDG_CONFIG_HOME", "XDG_DATA_HOME"):
        monkeypatch.delenv(var, raising=False)
    floor = tmp_path / ".config" / "coppice"
    floor.mkdir(parents=True)
    (floor / "coppice.toml").write_text("x")
    return tmp_path


@pytest.fixture
def allow_all() -> Envelope:
    return Envelope(
        generated_by="t",
        task="t",
        permissions=Permission(
            file_read=["/**"],
            file_write=["/**"],
            shell=True,
            shell_allowlist=["*", "/*/*", "./*"],
            shell_allow_decomposition=True,
        ),
    )


def _reason(command: str, env: Envelope) -> str:
    p = {
        "tool_name": "Bash",
        "tool_input": {"command": command},
        "session_id": "s1",
        "cwd": "/work",
    }
    return evaluate_call(p, env, mode="audit").reason


@pytest.mark.parametrize(
    "command",
    [
        "cd coppice; rm coppice.toml",
        "cd coppice && echo x > coppice.toml",
        "pushd anything; rm coppice.toml",
    ],
)
def test_a_cd_to_a_plain_name_leaves_the_cwd_unknown(floor_home, allow_all, command):
    # The refusal stands; it may name the ./ fix after it (board ruling A,
    # 14 Nov: tests/test_warden_floor_cd_hint.py).
    assert _reason(command, allow_all).startswith(FLOOR_REFUSAL)


@pytest.mark.parametrize(
    "command",
    [
        "cd ./coppice; rm coppice.toml",
        "cd ../x; rm coppice.toml",
        "cd /work/coppice; rm coppice.toml",
        "cd sub; rm notes.txt",
    ],
)
def test_a_name_bash_never_looks_up_is_followed(floor_home, allow_all, command):
    assert _reason(command, allow_all) != FLOOR_REFUSAL


def test_the_cwds_after_a_plain_cd():
    from opendaisugi.effects import CdLookup, next_cwds

    assert next_cwds(["cd", "x"], ["/w"]) == ["/w", "/w/x", None]
    assert next_cwds(["cd", "./x"], ["/w"]) == ["/w", "/w/x"]
    assert next_cwds(["cd", "x"], ["/w"], look=CdLookup(cdpath=("/a",))) == [
        "/w",
        "/w/x",
        "/a/x",
        None,
    ]
