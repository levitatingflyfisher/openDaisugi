"""A room's saved token or password leaves only when the person asks for it."""

from __future__ import annotations

import json
from pathlib import Path

import pytest
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.daisugi_verbs import is_read
from opendaisugi.room import (
    BAD_ADDRESS,
    INVITE_LOGIN_NOTE,
    INVITE_TOKEN_NOTE,
    RoomError,
    hide_url_secrets,
    init_room,
    save_room_remote,
    validate_remote_config,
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


BAD = [
    ("git", "https://u:CAN/ARY@host/r.git"),
    ("git", "ssh://u:CAN/ARY@host/r"),
    ("git", "https://host/r.git?access_token=CANARY"),
    ("http", "http://host:1/?token=CANARY"),
    ("http", "http://u:CAN/ARY@host:1"),
    ("http", "http://u:CAN#ARY@host:1"),
    ("git", "https://u:CAN?ARY@host/r.git"),
    ("git", "https://u:12/CANARY@host/r.git"),
    ("git", "https://CANARY/x@host/r.git"),
    ("git", "https://u:CAN@ARY@host/r.git"),
    ("git", "https://host:CANARY/r.git"),
    ("git", "x y://u:CANARY@host/r.git"),
    ("git", "u:CANARY@host:org/r.git"),
    ("ssh", "u:CANARY@host:/srv"),
    ("http", "http://u:x[CANARY@host"),
    ("http", "http://u:CAN\u2100ARY@host"),
]
GOOD = [
    ("git", "https://u:p%2F%40@host:8443/org/r.git"),
    ("git", "ssh://git@host:22/r.git"),
    ("git", "https://[fd7a::1]:8/r.git"),
    ("git", "file:///srv/a@b/r.git"),
    ("git", "git@h.example:org/r.git"),
    ("git", "/srv/none/a:b@c/r.git"),
    ("ssh", "alice@box:/srv/a@b"),
    ("http", "http://127.0.0.1:8097/rooms"),
]


def _refused(text: str) -> None:
    assert "refusing the remote's address" in text
    assert "ARY" not in text


@pytest.mark.parametrize(("kind", "target"), BAD)
def test_an_address_that_could_hide_a_secret_is_refused(tmp_path, kind, target):
    with pytest.raises(RoomError) as got:
        validate_remote_config(kind, target)
    assert str(got.value) == BAD_ADDRESS
    assert got.value.code == "invalid_remote"

    rdir = init_room("r", root=tmp_path)
    for fmt in ([], ["--json"]):
        for verb in ("invite", "sync"):
            res = _run(tmp_path, verb, f"--{kind}={target}", *fmt)
            assert res.exit_code != 0
            _refused(res.output)
    server = WillowMcpServer(root=tmp_path)
    reply = server.call_tool("willow_sync", {"room": "r", "remote_kind": kind, "target": target})
    assert reply["isError"] is True
    _refused(json.dumps(reply))

    # One that was saved before the check existed.
    meta = json.loads((rdir / "room.json").read_text())
    assert "remote" not in meta
    meta["remote"] = {"transport": kind, "target": target}
    (rdir / "room.json").write_text(json.dumps(meta))
    for fmt in ([], ["--json"]):
        for verb in ("invite", "sync"):
            res = _run(tmp_path, verb, *fmt)
            assert res.exit_code != 0
            _refused(res.output)
        res = _run(tmp_path, "status", *fmt)
        assert res.exit_code == 0, res.output
        _refused(res.stdout)
        if fmt:
            assert json.loads(res.stdout)["remote_error"] == BAD_ADDRESS


def test_a_room_with_a_refused_remote_still_works_and_can_be_corrected(tmp_path):
    rdir = init_room("r", root=tmp_path)
    meta = json.loads((rdir / "room.json").read_text())
    meta["remote"] = {"transport": "git", "target": "https://host/@team/r.git"}
    (rdir / "room.json").write_text(json.dumps(meta))

    got = _run(tmp_path, "post", "--author", "alice", "hello")
    assert got.exit_code == 0, got.output
    for verb in ("status", "log", "view"):
        assert _run(tmp_path, verb).exit_code == 0
    event = json.loads(_run(tmp_path, "log", "--json").stdout)[0]["event_id"]
    assert "hello" in _run(tmp_path, "show", event).stdout
    assert "%40" in _run(tmp_path, "status").stdout

    other = init_room("r", root=tmp_path / "other")
    got = _run(tmp_path, "sync", "--dir", str(other))
    assert got.exit_code == 0, got.output
    status = json.loads(_run(tmp_path, "status", "--json").stdout)
    assert status["remote"] == {"transport": "dir", "target": str(other)}
    assert "remote_error" not in status


@pytest.mark.parametrize(("kind", "target"), GOOD)
def test_a_plain_address_is_kept_as_it_is(kind, target):
    assert validate_remote_config(kind, target)["target"] == target
