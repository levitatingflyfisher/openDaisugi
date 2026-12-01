"""A room's saved token or password leaves only when the person asks for it."""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.daisugi_verbs import is_read
from opendaisugi.room import (
    INVITE_LOGIN_NOTE,
    INVITE_TOKEN_NOTE,
    RoomError,
    hide_url_secrets,
    init_room,
    save_room_remote,
)
from opendaisugi.room_mcp import WillowMcpServer

# The Go, coppice and Rust tests hold the same pairs.
URLS = [
    (
        "https://u:CANARY@h.example/r.git",
        "https://h.example/r.git",
    ),
    (
        "HTTPS://CANARY@h.example:8/r?x=a@b",
        "HTTPS://h.example:8/r?x=a@b",
    ),
    (
        "http://u:CAN@ARY@h/r",
        "http://h/r",
    ),
    (
        "https://u:CAN ARY@h/r",
        "https://h/r",
    ),
    (
        "ssh://git:CANARY@h/r.git",
        "ssh://git@h/r.git",
    ),
    (
        "ssh://git@h:22/r.git",
        "ssh://git@h:22/r.git",
    ),
    (
        "git@h.example:org/r.git",
        "git@h.example:org/r.git",
    ),
    (
        "alice@box:/srv/rooms",
        "alice@box:/srv/rooms",
    ),
    (
        "/srv/a@b/r.git",
        "/srv/a@b/r.git",
    ),
    (
        "https://h.example/@team/r",
        "https://h.example/@team/r",
    ),
    (
        "fatal: 'https://u:CANARY@h/r' and ftp://u:CANARY@k/x failed",
        "fatal: 'https://h/r' and ftp://u@k/x failed",
    ),
]


@pytest.mark.parametrize(("text", "public"), URLS)
def test_a_url_loses_its_secrets(text: str, public: str) -> None:
    assert hide_url_secrets(text) == public
    assert str(RoomError(text)) == public


REMOTES = {
    "token": ("http", "http://127.0.0.1:8097", {"auth_token": "CANARY"}),
    "url": ("git", "https://u:CANARY@h.example/r.git", {"branch": "main"}),
}


def _room(root: Path, kind: str) -> None:
    transport, target, extra = REMOTES[kind]
    save_room_remote(init_room("r", root=root), transport, target, **extra)


def _run(root: Path, *args: str):
    return CliRunner().invoke(app, ["willow", args[0], "r", "--root", str(root), *args[1:]])


@pytest.mark.parametrize("kind", sorted(REMOTES))
@pytest.mark.parametrize("fmt", [[], ["--json"]])
def test_an_invite_leaves_the_saved_secret_out_and_says_so(tmp_path, kind, fmt):
    note, name = {
        "token": (INVITE_TOKEN_NOTE, "token"),
        "url": (INVITE_LOGIN_NOTE, "login"),
    }[kind]
    _room(tmp_path, kind)
    got = _run(tmp_path, "invite", *fmt)
    assert got.exit_code == 0, got.output
    assert "CANARY" not in got.output
    assert got.stderr.strip() == note
    if fmt:
        assert json.loads(got.stdout)["left_out"] == [name]


@pytest.mark.parametrize("fmt", [[], ["--json"]])
def test_show_token_shows_the_rooms_token_and_never_a_login(tmp_path, fmt):
    _room(tmp_path / "a", "token")
    got = _run(tmp_path / "a", "invite", "--show-token", *fmt)
    assert got.exit_code == 0, got.output
    assert "token=CANARY" in got.stdout
    assert got.stderr == ""
    assert "left_out" not in got.stdout

    _room(tmp_path / "b", "url")
    got = _run(tmp_path / "b", "invite", "--show-token", *fmt)
    assert got.exit_code == 0, got.output
    assert "CANARY" not in got.output
    assert INVITE_LOGIN_NOTE in got.stderr


def test_a_login_typed_with_the_call_stays_out_of_the_invite(tmp_path):
    got = _run(tmp_path, "invite", "--git", "https://u:CANARY@h.example/r.git")
    assert got.exit_code == 0, got.output
    assert "CANARY" not in got.output
    assert INVITE_LOGIN_NOTE in got.stderr


# Each of these fails without a network: a closed port, or a refused address.
BAD_SYNCS = [
    ("http", "http://u:CANARY@127.0.0.1:1"),
    ("git", "http://u:CANARY@127.0.0.1:1/r.git"),
    ("git", "ext::https://u:CANARY@h/r.git"),
    ("git", "-https://u:CANARY@h/r.git"),
    ("http", "ftp://u:CANARY@h/r"),
]


@pytest.mark.parametrize(("kind", "target"), BAD_SYNCS)
def test_a_sync_error_never_quotes_the_login(tmp_path, kind, target):
    init_room("r", root=tmp_path)
    for fmt in ([], ["--json"]):
        got = _run(tmp_path, "sync", f"--{kind}={target}", *fmt)
        assert got.exit_code != 0
        assert got.output.strip()
        assert "CANARY" not in got.output

    server = WillowMcpServer(root=tmp_path)
    reply = server.call_tool("willow_sync", {"room": "r", "remote_kind": kind, "target": target})
    assert reply["isError"] is True
    assert "CANARY" not in json.dumps(reply)


def test_a_token_given_with_the_call_is_in_the_invite(tmp_path):
    _room(tmp_path, "token")
    got = _run(tmp_path, "invite", "--auth-token", "typed")
    assert "token=typed" in got.stdout
    assert "CANARY" not in got.output
    assert got.stderr == ""


def test_an_invite_with_no_secret_says_nothing_about_one(tmp_path):
    save_room_remote(init_room("r", root=tmp_path), "git", "git@h.example:org/r.git")
    got = _run(tmp_path, "invite", "--json")
    assert got.stderr == ""
    assert "left_out" not in json.loads(got.stdout)


@pytest.mark.parametrize("kind", sorted(REMOTES))
@pytest.mark.parametrize("fmt", [[], ["--json"]])
def test_status_never_shows_the_secret(tmp_path, kind, fmt):
    _room(tmp_path, kind)
    got = _run(tmp_path, "status", *fmt)
    assert got.exit_code == 0, got.output
    assert "CANARY" not in got.output


@pytest.mark.parametrize("group", ["willow", "room"])
def test_showing_the_token_is_not_a_read(group):
    assert is_read([group, "invite", "r"])
    assert not is_read([group, "invite", "r", "--show-token"])
