"""The Mattermost door, driven by a fake Mattermost and a fake floor.

The fake Mattermost is a loopback HTTP server the test starts. The fake
floor is a table of answers, or for the whole-script test the fake coppice
socket. No test reaches a real Mattermost server or a real coppice.
"""

from __future__ import annotations

import importlib.util
import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import pytest

from tests.floor.plugin_fakes import PLUGINS, FakeFloor, run_plugin

SCRIPT = PLUGINS / "mattermost" / "mattermost.py"
MANIFEST = json.loads((PLUGINS / "mattermost" / "manifest.json").read_text())
TOKEN = "fake-bot-token-0123456789"
BOT = "bot-user-id"
OWNER = "owner-user-id"
NOW_MS = 1_800_000_000_000


def load():
    spec = importlib.util.spec_from_file_location("mattermost_door", SCRIPT)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


door_mod = load()


class FakeMattermost:
    """A loopback Mattermost: users/me, a channel's posts, a new post, a reaction."""

    def __init__(self) -> None:
        self.channel_posts: dict[str, list[dict]] = {}
        self.posted: list[dict] = []
        self.reactions: list[dict] = []
        self.requests: list[dict] = []
        self.fail_posts = 0
        self.fail_channels: set[str] = set()
        self.redirect_to = ""
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def _send(self, code: int, body: dict) -> None:
                raw = json.dumps(body).encode()
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def _note(self, body: str = "") -> None:
                fake.requests.append(
                    {
                        "method": self.command,
                        "path": self.path,
                        "auth": self.headers.get("Authorization", ""),
                        "body": body,
                    }
                )

            def do_GET(self):  # noqa: N802
                self._note()
                if fake.redirect_to:
                    self.send_response(302)
                    self.send_header("Location", fake.redirect_to)
                    self.end_headers()
                    return
                if self.headers.get("Authorization") != "Bearer " + TOKEN:
                    return self._send(401, {"message": "bad token"})
                url = urlsplit(self.path)
                if url.path == "/api/v4/users/me":
                    return self._send(200, {"id": BOT})
                parts = url.path.split("/")
                if len(parts) == 6 and parts[3] == "channels" and parts[5] == "posts":
                    if parts[4] in fake.fail_channels:
                        return self._send(500, {"message": "channel error"})
                    since = int(parse_qs(url.query).get("since", ["0"])[0])
                    rows = [
                        p
                        for p in fake.channel_posts.get(parts[4], [])
                        if max(p.get("create_at", 0), p.get("update_at", 0)) > since
                    ]
                    return self._send(
                        200, {"order": [p["id"] for p in rows], "posts": {p["id"]: p for p in rows}}
                    )
                return self._send(404, {})

            def do_POST(self):  # noqa: N802
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n).decode()
                self._note(body)
                if self.headers.get("Authorization") != "Bearer " + TOKEN:
                    return self._send(401, {"message": "bad token"})
                if self.path == "/api/v4/posts":
                    if fake.fail_posts > 0:
                        fake.fail_posts -= 1
                        return self._send(503, {"message": "down"})
                    fake.posted.append(json.loads(body))
                    return self._send(201, {"id": f"new{len(fake.posted)}"})
                if self.path == "/api/v4/reactions":
                    fake.reactions.append(json.loads(body))
                    return self._send(200, {})
                return self._send(404, {})

            def log_message(self, *args):
                pass

        self.srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.srv.server_address[1]}"
        threading.Thread(target=self.srv.serve_forever, daemon=True).start()

    def say(
        self, channel: str, post_id: str, message: str, user: str = OWNER, at: int = NOW_MS, **more
    ) -> dict:
        post = {
            "id": post_id,
            "channel_id": channel,
            "user_id": user,
            "message": message,
            "create_at": at,
            "update_at": at,
            "delete_at": 0,
            "type": "",
            "root_id": "",
            "props": {},
            "file_ids": [],
        }
        post.update(more)
        self.channel_posts.setdefault(channel, []).append(post)
        return post

    def close(self) -> None:
        self.srv.shutdown()
        self.srv.server_close()


class Floor:
    """A floor that answers from a table and records every request."""

    def __init__(self, panes: list[dict] | None = None) -> None:
        self.panes = (
            panes if panes is not None else [{"id": "w1:p7", "label": "Sumac", "closed": False}]
        )
        self.calls: list[dict] = []
        self.send_result: dict = {"sent": 9}
        self.send_error: tuple[str, str] | None = None

    def call(self, cmd: str, **fields) -> dict:
        self.calls.append({"cmd": cmd, **fields})
        if cmd == "pane.list":
            return {"panes": self.panes}
        if cmd == "pane.send_text":
            if self.send_error:
                raise door_mod.FloorError(*self.send_error)
            return dict(self.send_result)
        return {}

    def sent(self, cmd: str) -> list[dict]:
        return [c for c in self.calls if c["cmd"] == cmd]


@pytest.fixture
def mm():
    fake = FakeMattermost()
    yield fake
    fake.close()


def config(mm: FakeMattermost, tmp_path: Path, **more) -> dict:
    cfg = {
        "url": mm.url,
        "channels": {"chan-sumac": "Sumac", "chan-steward": "Steward"},
        "allow_users": {OWNER: "the owner"},
        "steward_label": "Steward",
        "state_file": str(tmp_path / "state" / "door.json"),
    }
    cfg.update(more)
    return cfg


def door(mm: FakeMattermost, tmp_path: Path, floor: Floor | None = None, **more):
    floor = floor or Floor()
    client = door_mod.Mattermost(mm.url, TOKEN)
    d = door_mod.Door(
        floor, client, config(mm, tmp_path, **more), now=lambda: NOW_MS / 1000, sleep=lambda s: None
    )
    d.start()
    return d, floor


# Channel to pane.


def test_an_order_in_a_leads_channel_goes_to_that_leads_pane(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "run the suite again", at=NOW_MS + 10)
    d.poll()
    assert floor.sent("pane.send_text") == [
        {
            "cmd": "pane.send_text",
            "pane": "w1:p7",
            "text": "[Mattermost, channel sumac, from the owner] run the suite again",
        }
    ]
    assert mm.reactions == [{"user_id": BOT, "post_id": "post1", "emoji_name": "white_check_mark"}]


def test_an_order_is_delivered_once(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "once", at=NOW_MS + 10)
    d.poll()
    d.poll()
    again, floor2 = door(mm, tmp_path)
    again.poll()
    assert len(floor.sent("pane.send_text")) == 1
    assert floor2.sent("pane.send_text") == []


def test_old_posts_are_not_orders(mm, tmp_path):
    mm.say("chan-sumac", "old", "from last week", at=NOW_MS - 10)
    d, floor = door(mm, tmp_path)
    d.poll()
    assert floor.sent("pane.send_text") == []


def test_a_restart_never_replays_a_post_older_than_five_minutes(mm, tmp_path):
    state = tmp_path / "state" / "door.json"
    state.parent.mkdir()
    state.write_text(json.dumps({"chan-sumac": NOW_MS - 3_600_000}))
    mm.say("chan-sumac", "stale", "an hour old", at=NOW_MS - 1_800_000)
    mm.say("chan-sumac", "fresh", "a minute old", at=NOW_MS - 60_000)
    d, floor = door(mm, tmp_path)
    d.poll()
    texts = [c["text"] for c in floor.sent("pane.send_text")]
    assert texts == ["[Mattermost, channel sumac, from the owner] a minute old"]


@pytest.mark.parametrize(
    "more",
    [
        {"user": "a-stranger"},
        {"user": BOT},
        {"props": {"from_bot": "true"}},
        {"props": {"from_webhook": "true"}},
        {"type": "system_join_channel"},
        {"delete_at": NOW_MS + 20},
    ],
)
def test_only_an_allowed_persons_own_post_is_an_order(mm, tmp_path, more):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "do it", at=NOW_MS + 10, **more)
    d.poll()
    assert floor.calls == []
    assert mm.posted == [] and mm.reactions == []


def test_a_channel_that_is_not_in_the_table_is_never_read(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-other", "post1", "do it", at=NOW_MS + 10)
    d.poll()
    assert floor.calls == []
    assert not any("chan-other" in r["path"] for r in mm.requests)


def test_control_characters_never_reach_the_pane(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "first\r\nsecond\rthird\x1b[A\x03\x7f\tend\x9b", at=NOW_MS + 10)
    d.poll()
    text = floor.sent("pane.send_text")[0]["text"]
    assert text == "[Mattermost, channel sumac, from the owner] first\nsecond\nthird[A end"
    assert not any(ord(c) < 0x20 and c != "\n" for c in text)


def test_a_queued_order_gets_the_servers_own_words(mm, tmp_path):
    floor = Floor()
    floor.send_result = {"sent": 0, "queued": 1, "note": "queued until Sumac is ready"}
    d, _ = door(mm, tmp_path, floor)
    mm.say("chan-sumac", "post1", "when you can", at=NOW_MS + 10)
    d.poll()
    assert mm.reactions == []
    assert {
        "channel_id": "chan-sumac",
        "message": "queued until Sumac is ready",
        "root_id": "post1",
    } in mm.posted


def test_a_refused_order_gets_the_refusal_and_no_copy(mm, tmp_path):
    floor = Floor()
    floor.send_error = ("bad_request", "Sumac shows a question. Answer it at the pane.")
    d, _ = door(mm, tmp_path, floor)
    mm.say("chan-sumac", "post1", "yes", at=NOW_MS + 10)
    d.poll()
    assert mm.posted == [
        {
            "channel_id": "chan-sumac",
            "message": "Sumac shows a question. Answer it at the pane.",
            "root_id": "post1",
        }
    ]
    assert mm.reactions == [] and floor.sent("floor.note") == []


def test_a_label_with_no_pane_says_so(mm, tmp_path):
    d, floor = door(mm, tmp_path, Floor(panes=[{"id": "w1:p7", "label": "Sumac", "closed": True}]))
    mm.say("chan-sumac", "post1", "hello", at=NOW_MS + 10)
    d.poll()
    assert floor.sent("pane.send_text") == []
    assert mm.posted == [
        {"channel_id": "chan-sumac", "message": "Sumac has no pane now.", "root_id": "post1"}
    ]


def test_two_panes_with_one_label_get_nothing(mm, tmp_path):
    panes = [{"id": "w1:p7", "label": "Sumac"}, {"id": "w1:p9", "label": "Sumac"}]
    d, floor = door(mm, tmp_path, Floor(panes=panes))
    mm.say("chan-sumac", "post1", "hello", at=NOW_MS + 10)
    d.poll()
    assert floor.sent("pane.send_text") == []
    assert mm.posted[0]["message"] == "2 panes are labelled Sumac. Nothing was sent."


def test_an_attachment_is_not_delivered_and_the_thread_says_so(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "", at=NOW_MS + 10, file_ids=["f1"])
    mm.say("chan-sumac", "post2", "see the picture", at=NOW_MS + 20, file_ids=["f2"])
    d.poll()
    assert len(floor.sent("pane.send_text")) == 1
    said = [(p["root_id"], p["message"]) for p in mm.posted if p["channel_id"] == "chan-sumac"]
    assert said == [
        ("post1", "Attachments are not delivered. Nothing was sent."),
        ("post2", "Attachments are not delivered. The text was."),
    ]


def test_a_message_past_the_prompt_cap_is_not_sent(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "x" * (64 * 1024), at=NOW_MS + 10)
    d.poll()
    assert floor.calls == []
    assert mm.posted[0]["message"] == "One message may be 64 KiB at most. Nothing was sent."


# The copy to the steward.


def test_every_order_to_a_lead_is_copied_to_the_steward(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "drop the port,\nrender first", at=NOW_MS + 10)
    d.poll()
    assert floor.sent("floor.note") == [
        {"cmd": "floor.note", "text": "order to Sumac from the owner: drop the port, render first"}
    ]
    assert mm.posted == [
        {
            "channel_id": "chan-steward",
            "message": f"Order to Sumac from the owner: drop the port, render first\n{mm.url}/_redirect/pl/post1",
        }
    ]


def test_an_order_to_the_steward_goes_to_its_pane_and_is_not_copied(mm, tmp_path):
    panes = [{"id": "w1:p7", "label": "Sumac"}, {"id": "w1:p73", "label": "Steward"}]
    d, floor = door(mm, tmp_path, Floor(panes=panes))
    mm.say("chan-steward", "post1", "status please", at=NOW_MS + 10)
    d.poll()
    assert [c["pane"] for c in floor.sent("pane.send_text")] == ["w1:p73"]
    assert floor.sent("floor.note") == [] and mm.posted == []


# Which label is the steward.


def lead_and_desk(desk_label: str = "desk", **row) -> list[dict]:
    """A lead pane and a steward pane the floor marks as its steward."""
    return [
        {"id": "w1:p7", "label": "lead-a", "closed": False},
        {"id": "w1:p9", "label": desk_label, "closed": False, "steward": True, **row},
    ]


def unset(mm, tmp_path, floor: Floor):
    """A door with no steward_label, so the floor names the steward."""
    return door(
        mm,
        tmp_path,
        floor,
        channels={"chan-lead": "lead-a", "chan-desk": "desk"},
        steward_label="",
    )


def test_the_configured_steward_label_wins_over_the_floor(mm, tmp_path):
    floor = Floor(panes=lead_and_desk("other"))
    d, floor = door(
        mm,
        tmp_path,
        floor,
        channels={"chan-lead": "lead-a", "chan-desk": "desk"},
        steward_label="desk",
    )
    assert d.steward == "desk"
    mm.say("chan-lead", "post1", "go", at=NOW_MS + 10)
    d.poll()
    assert d.steward == "desk"
    assert [p["channel_id"] for p in mm.posted] == ["chan-desk"]


def test_with_no_steward_label_the_floor_names_the_steward(mm, tmp_path):
    d, floor = unset(mm, tmp_path, Floor(panes=lead_and_desk()))
    assert d.steward == "desk"
    assert floor.sent("pane.list"), "the door did not ask the floor at start"
    mm.say("chan-lead", "post1", "go", at=NOW_MS + 10)
    d.poll()
    assert [p["channel_id"] for p in mm.posted] == ["chan-desk"]
    assert floor.sent("floor.note") == [
        {"cmd": "floor.note", "text": "order to lead-a from the owner: go"}
    ]


def test_an_order_in_the_floors_steward_channel_is_not_copied(mm, tmp_path):
    d, floor = unset(mm, tmp_path, Floor(panes=lead_and_desk()))
    mm.say("chan-desk", "post1", "status please", at=NOW_MS + 10)
    d.poll()
    assert [c["pane"] for c in floor.sent("pane.send_text")] == ["w1:p9"]
    assert floor.sent("floor.note") == [] and mm.posted == []


def test_an_ended_steward_row_names_no_steward(mm, tmp_path):
    d, floor = unset(mm, tmp_path, Floor(panes=lead_and_desk(closed=True)))
    assert d.steward == "steward"


def test_a_floor_with_no_steward_gives_the_role_word_and_one_line(mm, tmp_path, capsys):
    panes = [{"id": "w1:p7", "label": "lead-a", "closed": False}]
    d, floor = unset(mm, tmp_path, Floor(panes=panes))
    assert d.steward == "steward"
    mm.say("chan-lead", "post1", "one", at=NOW_MS + 10)
    mm.say("chan-lead", "post2", "two", at=NOW_MS + 20)
    d.poll()
    err = capsys.readouterr().err
    line = "no steward on this floor; set steward_label in [plugin.mattermost]"
    assert err.count(line) == 1, err
    # The role word has no channel here, so only the floor note is made.
    assert len(floor.sent("floor.note")) == 2 and mm.posted == []


def test_the_door_follows_a_new_steward_on_the_next_order(mm, tmp_path):
    floor = Floor(panes=lead_and_desk())
    d, floor = door(
        mm,
        tmp_path,
        floor,
        channels={"chan-lead": "lead-a", "chan-desk": "desk", "chan-desk2": "desk-two"},
        steward_label="",
    )
    assert d.steward == "desk"
    floor.panes = lead_and_desk("desk-two")
    mm.say("chan-lead", "post1", "go", at=NOW_MS + 10)
    d.poll()
    assert d.steward == "desk-two"
    assert [p["channel_id"] for p in mm.posted] == ["chan-desk2"]


def test_a_configured_label_needs_no_floor_call_at_start(mm, tmp_path):
    d, floor = door(mm, tmp_path, Floor(panes=lead_and_desk()), steward_label="desk")
    assert floor.sent("pane.list") == []


def test_the_manifest_names_no_steward():
    assert MANIFEST["config"]["steward_label"] == ""


# Pane to channel.


def test_a_report_goes_to_the_leads_channel_in_the_orders_thread(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "run it", at=NOW_MS + 10)
    d.poll()
    mm.posted.clear()
    d.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "It passes."})
    d.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "And a second turn."}
    )
    assert mm.posted == [
        {"channel_id": "chan-sumac", "message": "It passes.", "root_id": "post1"},
        {"channel_id": "chan-sumac", "message": "And a second turn."},
    ]


def test_a_report_for_a_label_with_no_channel_is_dropped(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "Vine", "text": "Done."})
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "", "text": "Done."})
    assert mm.posted == []


def test_a_long_report_is_split_in_order(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    lines = [f"line {i} " + "w" * 90 for i in range(400)]
    d.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "\n".join(lines)}
    )
    assert len(mm.posted) > 1
    assert all(len(p["message"]) <= door_mod.POST_CHARS for p in mm.posted)
    total = len(mm.posted)
    bodies = []
    for idx, p in enumerate(mm.posted, 1):
        prefix = f"[Sumac {idx}/{total}]\n"
        assert p["message"].startswith(prefix)
        bodies.append(p["message"][len(prefix) :])
    assert "\n".join(bodies).split("\n") == lines


def test_a_report_is_tried_again_and_then_dropped_with_a_note(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.fail_posts = 2
    d.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Third time."})
    assert [p["message"] for p in mm.posted] == ["Third time."]
    mm.posted.clear()
    mm.fail_posts = 3
    d.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Lost."})
    assert mm.posted == []
    assert floor.sent("floor.note") == [
        {
            "cmd": "floor.note",
            "text": "Mattermost did not take Sumac's report. It is in the transcript.",
        }
    ]


# The token and the server.


def test_every_request_carries_the_token_and_none_goes_elsewhere(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "go", at=NOW_MS + 10)
    d.poll()
    assert mm.requests and all(r["auth"] == "Bearer " + TOKEN for r in mm.requests)


def test_a_redirect_is_an_error_and_is_not_followed(mm, tmp_path):
    other = FakeMattermost()
    try:
        mm.redirect_to = other.url + "/api/v4/users/me"
        client = door_mod.Mattermost(mm.url, TOKEN)
        with pytest.raises(OSError):
            client.me()
        assert other.requests == []
    finally:
        other.close()


def test_the_token_file_must_be_the_owners_alone(tmp_path):
    f = tmp_path / "bot.token"
    f.write_text(TOKEN + "\n")
    f.chmod(0o600)
    assert door_mod.read_token(str(f)) == TOKEN
    f.chmod(0o640)
    with pytest.raises(door_mod.SetupError, match="can be read by others"):
        door_mod.read_token(str(f))
    link = tmp_path / "link.token"
    link.symlink_to(f)
    f.chmod(0o600)
    with pytest.raises(door_mod.SetupError, match="not a regular file"):
        door_mod.read_token(str(link))
    with pytest.raises(door_mod.SetupError) as e:
        door_mod.read_token(str(tmp_path / "missing"))
    assert TOKEN not in str(e.value) and str(tmp_path) not in str(e.value)


def test_the_url_must_be_http(tmp_path):
    for bad in ("file:///etc/passwd", "ftp://x", "100.64.0.1:8065", ""):
        with pytest.raises(door_mod.SetupError):
            door_mod.Mattermost(bad, TOKEN)


# The manifest and the whole script.


def test_the_manifest_asks_for_no_key_and_no_answer():
    assert MANIFEST["listens"] == ["report", "state"]
    assert sorted(MANIFEST["needs"]) == ["floor.note", "pane.list", "pane.send_text"]
    assert "pane.send_keys" not in MANIFEST["needs"]
    assert "agent.allow" not in MANIFEST["needs"]
    assert "agent.deny" not in MANIFEST["needs"]
    assert MANIFEST["config"]["url"] == ""


def test_with_no_settings_it_has_nothing_to_do(tmp_path):
    sock = tmp_path / "f.sock"
    floor = FakeFloor(sock)
    try:
        proc = run_plugin("mattermost", "mattermost.py", sock, config={})
    finally:
        floor.close()
    assert proc.returncode == 0
    assert "not set up" in proc.stderr
    assert floor.requests == []


def test_the_script_delivers_an_order_and_posts_a_report(mm, tmp_path):
    token = tmp_path / "bot.token"
    token.write_text(TOKEN + "\n")
    token.chmod(0o600)
    state = tmp_path / "door.json"
    now_ms = int(time.time() * 1000)
    state.write_text(json.dumps({"chan-sumac": now_ms - 5000, "chan-steward": now_ms - 5000}))
    mm.say("chan-sumac", "post1", "run it", at=now_ms - 1000)
    sock = tmp_path / "f.sock"
    floor = FakeFloor(
        sock,
        answers={
            "pane.list": lambda req: {
                "panes": [{"id": "w1:p7", "label": "Sumac", "closed": False}]
            },
            "pane.send_text": lambda req: {"sent": 7},
        },
        events=[
            {
                "event": "report",
                "pane": "w1:p7",
                "label": "Sumac",
                "id": "9",
                "text": "It passes.",
                "ts": 1.0,
            }
        ],
        quiet=1.5,
    )
    cfg = config(mm, tmp_path, token_file=str(token), state_file=str(state), poll_seconds=0.2)
    try:
        proc = run_plugin("mattermost", "mattermost.py", sock, config=cfg)
    finally:
        floor.close()
    assert proc.returncode == 1, proc.stderr
    assert "the server closed the connection" in proc.stderr
    assert TOKEN not in proc.stderr and TOKEN not in proc.stdout
    assert [r["text"] for r in floor.sent("pane.send_text")] == [
        "[Mattermost, channel sumac, from the owner] run it"
    ]
    assert {"channel_id": "chan-sumac", "message": "It passes."} in mm.posted
    assert floor.sent("events.subscribe")[0]["kinds"] == ["report", "state"]
    used = {r["cmd"] for r in floor.requests} - {"hello", "events.subscribe"}
    assert used <= set(MANIFEST["needs"]), used


def test_a_token_others_can_read_stops_the_script_and_is_not_printed(mm, tmp_path):
    token = tmp_path / "bot.token"
    token.write_text(TOKEN + "\n")
    token.chmod(0o644)
    sock = tmp_path / "f.sock"
    floor = FakeFloor(sock)
    try:
        proc = run_plugin(
            "mattermost", "mattermost.py", sock, config=config(mm, tmp_path, token_file=str(token))
        )
    finally:
        floor.close()
    assert proc.returncode == 1
    assert "can be read by others" in proc.stderr
    assert TOKEN not in proc.stderr
    assert mm.requests == []


# Agent-to-agent handoffs and loop guard.


def multi_lead_door(mm, tmp_path, clock=None, **more):
    panes = [
        {"id": "w1:p7", "label": "Sumac", "closed": False},
        {"id": "w1:p8", "label": "Kit", "closed": False},
        {"id": "w1:p9", "label": "Steward", "closed": False, "steward": True},
    ]
    floor = Floor(panes=panes)
    client = door_mod.Mattermost(mm.url, TOKEN)
    cfg = config(
        mm,
        tmp_path,
        channels={"chan-sumac": "Sumac", "chan-kit": "Kit", "chan-steward": "Steward"},
        **more,
    )
    now_fn = clock if clock is not None else (lambda: NOW_MS / 1000)
    d = door_mod.Door(floor, client, cfg, now=now_fn, sleep=lambda s: None)
    d.start()
    return d, floor


def test_agent_handoff_routes_to_target_links_channels_and_copies_steward(mm, tmp_path):
    d, floor = multi_lead_door(mm, tmp_path)
    d.handle_report(
        {
            "event": "report",
            "pane": "w1:p7",
            "label": "Sumac",
            "text": "Tests passed.\n@Kit: verify the build\x1b[A\x03\x7f\tnow",
        }
    )
    assert floor.sent("pane.send_text") == [
        {
            "cmd": "pane.send_text",
            "pane": "w1:p8",
            "text": "[Mattermost handoff from Sumac, hop 1/3] verify the build[A now",
        }
    ]
    kit_posts = [p for p in mm.posted if p["channel_id"] == "chan-kit"]
    assert len(kit_posts) == 1
    assert "Handoff from Sumac (hop 1/3): verify the build[A now" in kit_posts[0]["message"]
    assert "/_redirect/pl/new1" in kit_posts[0]["message"]

    sumac_posts = [p for p in mm.posted if p["channel_id"] == "chan-sumac"]
    assert len(sumac_posts) == 2
    assert "Handed off to Kit (hop 1/3)" in sumac_posts[1]["message"]
    assert "/_redirect/pl/new2" in sumac_posts[1]["message"]

    steward_posts = [p for p in mm.posted if p["channel_id"] == "chan-steward"]
    assert len(steward_posts) == 1
    assert "Handoff Sumac -> Kit (hop 1/3)" in steward_posts[0]["message"]
    assert floor.sent("floor.note") == [
        {
            "cmd": "floor.note",
            "text": "handoff Sumac -> Kit (hop 1/3): verify the build[A now",
        }
    ]

    # Kit's reply threads neatly under the handoff notice in Kit's channel.
    mm.posted.clear()
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "Kit", "text": "Build green."})
    assert mm.posted == [{"channel_id": "chan-kit", "message": "Build green.", "root_id": "new2"}]


def test_agent_handoff_ignores_self_mentions_midline_and_unmapped_labels(mm, tmp_path):
    d, floor = multi_lead_door(mm, tmp_path)
    d.handle_report(
        {
            "event": "report",
            "pane": "w1:p7",
            "label": "Sumac",
            "text": "@Sumac: note to self\n@sumac: lowercase self\nI told @Kit: earlier\n@Ghost: unknown",
        }
    )
    assert floor.sent("pane.send_text") == []
    assert floor.sent("floor.note") == []
    assert [p["channel_id"] for p in mm.posted] == ["chan-sumac"]


def test_agent_handoff_opt_out_and_custom_prefix(mm, tmp_path):
    d_off, floor_off = multi_lead_door(mm, tmp_path, allow_agent_handoffs=False)
    d_off.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: please check"}
    )
    assert floor_off.sent("pane.send_text") == []

    d_pfx, floor_pfx = multi_lead_door(mm, tmp_path, handoff_prefix="HANDOFF ")
    d_pfx.handle_report(
        {
            "event": "report",
            "pane": "w1:p7",
            "label": "Sumac",
            "text": "@Kit: ignored under custom prefix\nHANDOFF Kit: run check",
        }
    )
    assert floor_pfx.sent("pane.send_text") == [
        {
            "cmd": "pane.send_text",
            "pane": "w1:p8",
            "text": "[Mattermost handoff from Sumac, hop 1/3] run check",
        }
    ]


def test_agent_handoff_max_hop_loop_guard_blocks_ping_pong(mm, tmp_path):
    t = [NOW_MS / 1000]
    d, floor = multi_lead_door(mm, tmp_path, clock=lambda: t[0], max_handoff_hops=3)

    d.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: step 1"})
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "Kit", "text": "@Sumac: step 2"})
    d.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: step 3"})
    # Hop 4 must be blocked!
    mm.posted.clear()
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "Kit", "text": "@Sumac: step 4"})

    sent = floor.sent("pane.send_text")
    assert len(sent) == 3
    assert [s["text"] for s in sent] == [
        "[Mattermost handoff from Sumac, hop 1/3] step 1",
        "[Mattermost handoff from Kit, hop 2/3] step 2",
        "[Mattermost handoff from Sumac, hop 3/3] step 3",
    ]
    assert any("max hop limit (3) reached" in p["message"] for p in mm.posted)
    assert any("handoff loop blocked: Kit -> Sumac" in n["text"] for n in floor.sent("floor.note"))

    # A fresh human order to Kit resets the hop depth so new chains work.
    mm.say("chan-kit", "human1", "fresh task", at=NOW_MS + 10)
    d.poll()
    d.handle_report({"event": "report", "pane": "w1:p8", "label": "Kit", "text": "@Sumac: fresh 1"})
    assert floor.sent("pane.send_text")[-1]["text"] == (
        "[Mattermost handoff from Kit, hop 1/3] fresh 1"
    )


def test_agent_handoff_dedup_cooldown_suppresses_repeat_until_window_expires(mm, tmp_path):
    t = [NOW_MS / 1000]
    d, floor = multi_lead_door(mm, tmp_path, clock=lambda: t[0], handoff_cooldown_seconds=30)

    d.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: same msg"}
    )
    t[0] += 5.0
    d.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: same msg"}
    )
    assert len(floor.sent("pane.send_text")) == 1

    t[0] += 31.0
    d.handle_report(
        {"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "@Kit: same msg"}
    )
    assert len(floor.sent("pane.send_text")) == 2


# Persistent cursor + thread state across restart.


def test_thread_state_persists_across_restart_and_loads_legacy_cursor_json(mm, tmp_path):
    d1, _ = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "start work", at=NOW_MS + 10)
    d1.poll()
    state_path = tmp_path / "state" / "door.json"
    saved = json.loads(state_path.read_text(encoding="utf-8"))
    assert saved["cursor"]["chan-sumac"] == NOW_MS + 10
    assert saved["thread"] == {"Sumac": "post1"}
    assert (state_path.stat().st_mode & 0o777) == 0o600

    # Simulate plugin restart: a fresh Door restores the thread and replies in-thread.
    mm.posted.clear()
    d2, _ = door(mm, tmp_path)
    assert d2.thread == {"Sumac": "post1"}
    d2.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Finished."})
    assert mm.posted == [{"channel_id": "chan-sumac", "message": "Finished.", "root_id": "post1"}]
    after = json.loads(state_path.read_text(encoding="utf-8"))
    assert after["thread"] == {}

    # Backward compatibility: legacy flat cursor-only JSON loads cleanly with empty threads.
    state_path.write_text(json.dumps({"chan-sumac": NOW_MS - 10_000}), encoding="utf-8")
    d3, _ = door(mm, tmp_path)
    assert d3.cursor["chan-sumac"] == NOW_MS - 10_000
    assert d3.thread == {}


# Pando memory bridge.


def _write_fake_daisugi(tmp_path: Path, body: str) -> Path:
    bin_path = tmp_path / "fake-daisugi"
    bin_path.write_text(f"#!/usr/bin/env python3\n{body}\n", encoding="utf-8")
    bin_path.chmod(0o755)
    return bin_path


def test_pando_sink_records_order_report_and_handoff(mm, tmp_path):
    log_file = tmp_path / "pando-calls.jsonl"
    fake_bin = _write_fake_daisugi(
        tmp_path,
        f"""
import json, pathlib, sys
rec = {{"argv": sys.argv[1:], "stdin": sys.stdin.read()}}
with pathlib.Path({str(log_file)!r}).open("a", encoding="utf-8") as f:
    f.write(json.dumps(rec) + "\\n")
""",
    )
    data_dir = tmp_path / "pando-data"
    d, _ = multi_lead_door(
        mm,
        tmp_path,
        pando_store="floor-ops",
        pando_data_dir=str(data_dir),
        pando_bin=str(fake_bin),
    )
    mm.say("chan-sumac", "post1", "check status", at=NOW_MS + 10)
    d.poll()
    d.handle_report(
        {
            "event": "report",
            "pane": "w1:p7",
            "label": "Sumac",
            "text": "Done.\n@Kit: verify release",
        }
    )

    calls = [json.loads(line) for line in log_file.read_text(encoding="utf-8").splitlines()]
    assert len(calls) == 3
    for call in calls:
        assert call["argv"] == [
            "pando",
            "append",
            "--store",
            "floor-ops",
            "--kind",
            "note",
            "--data-dir",
            str(data_dir),
            "-",
        ]
    assert calls[0]["stdin"].startswith(
        "[mattermost order] channel=Sumac from=the owner: check status"
    )
    assert calls[1]["stdin"].startswith(
        "[mattermost report] channel=Sumac: Done. @Kit: verify release"
    )
    assert calls[2]["stdin"].startswith(
        "[mattermost handoff] from=Sumac to=Kit hop=1/3: verify release"
    )


def test_pando_sink_fails_open_on_error_missing_binary_and_timeout(mm, tmp_path, capsys):
    # 1. Non-zero exit from pando CLI does not block order delivery.
    bad_bin = _write_fake_daisugi(tmp_path, "import sys; sys.stderr.write('locked'); sys.exit(1)")
    d1, floor1 = door(mm, tmp_path, pando_store="work", pando_bin=str(bad_bin))
    mm.say("chan-sumac", "post1", "still delivers", at=NOW_MS + 10)
    d1.poll()
    assert len(floor1.sent("pane.send_text")) == 1
    err1 = capsys.readouterr().err
    assert "pando append failed with status 1" in err1
    assert TOKEN not in err1 and mm.url not in err1

    # 2. Timeout does not block report delivery (also preserves persisted thread root_id).
    slow_bin = _write_fake_daisugi(tmp_path, "import time; time.sleep(5)")
    d2, _ = door(
        mm, tmp_path, pando_store="work", pando_bin=str(slow_bin), pando_timeout_seconds=0.2
    )
    mm.posted.clear()
    d2.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Report ok."})
    assert mm.posted == [{"channel_id": "chan-sumac", "message": "Report ok.", "root_id": "post1"}]
    err2 = capsys.readouterr().err
    assert "TimeoutExpired" in err2
    assert TOKEN not in err2 and mm.url not in err2

    # 3. Missing binary does not block delivery.
    d3, _ = door(mm, tmp_path, pando_store="work", pando_bin=str(tmp_path / "no-such-bin"))
    mm.posted.clear()
    d3.handle_report({"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Still ok."})
    assert mm.posted == [{"channel_id": "chan-sumac", "message": "Still ok."}]
    err3 = capsys.readouterr().err
    assert "FileNotFoundError" in err3


# Read-only blocked / ask alert relay.


def test_blocked_state_relays_deduped_alert_to_lead_and_steward_without_approving(mm, tmp_path):
    d, floor = door(mm, tmp_path)
    mm.say("chan-sumac", "post1", "deploy", at=NOW_MS + 10)
    d.poll()
    mm.posted.clear()

    ask = {"id": "toolu_1", "tool": "Bash", "summary": "rm -rf build"}
    # A held ask waits on the steward first and must not alert yet.
    d.handle_state(
        {"event": "state", "pane": "w1:p7", "state": "blocked", "ask": ask, "held": {"by": "w1:p9"}}
    )
    assert mm.posted == []

    # When the hold clears, one alert goes to Sumac's thread and Steward's channel.
    d.handle_state({"event": "state", "pane": "w1:p7", "state": "blocked", "ask": ask})
    # Duplicate tick for the same ask must not spam.
    d.handle_state({"event": "state", "pane": "w1:p7", "state": "blocked", "ask": ask})
    assert mm.posted == [
        {
            "channel_id": "chan-sumac",
            "message": "Sumac is waiting on a decision: rm -rf build",
            "root_id": "post1",
        },
        {
            "channel_id": "chan-steward",
            "message": "Sumac is waiting on a decision: rm -rf build",
        },
    ]
    # Thread is preserved for the eventual report.
    assert d.thread["Sumac"] == "post1"

    # Returning to working then blocking again alerts on the new decision.
    mm.posted.clear()
    d.handle_state({"event": "state", "pane": "w1:p7", "state": "working"})
    d.handle_state(
        {
            "event": "state",
            "pane": "w1:p7",
            "state": "blocked",
            "ask": {"id": "toolu_2", "summary": "git push origin main"},
        }
    )
    assert len(mm.posted) == 2
    assert mm.posted[0]["message"] == "Sumac is waiting on a decision: git push origin main"

    # Unmapped pane is ignored.
    mm.posted.clear()
    d.handle_state(
        {
            "event": "state",
            "pane": "w9:p99",
            "state": "blocked",
            "ask": {"id": "toolu_3", "summary": "other"},
        }
    )
    assert mm.posted == []

    # Security invariant: NEVER calls agent.allow, agent.deny, or pane.send_keys.
    cmds = {c["cmd"] for c in floor.calls}
    assert not (cmds & {"agent.allow", "agent.deny", "pane.send_keys"})


def test_script_relays_blocked_alert_and_falls_back_when_state_unlisted(mm, tmp_path):
    token = tmp_path / "bot.token"
    token.write_text(TOKEN + "\n")
    token.chmod(0o600)
    state_file = tmp_path / "door.json"
    now_ms = int(time.time() * 1000)
    state_file.write_text(json.dumps({"chan-sumac": now_ms, "chan-steward": now_ms}))

    # Part A: Full script receives state: blocked and relays read-only alert.
    sock = tmp_path / "f1.sock"
    floor = FakeFloor(
        sock,
        answers={
            "pane.list": lambda req: {"panes": [{"id": "w1:p7", "label": "Sumac", "closed": False}]}
        },
        events=[
            {
                "event": "state",
                "pane": "w1:p7",
                "state": "blocked",
                "ask": {"id": "a1", "summary": "drop table users"},
                "ts": 1.0,
            }
        ],
        quiet=1.0,
    )
    cfg = config(mm, tmp_path, token_file=str(token), state_file=str(state_file), poll_seconds=0.2)
    try:
        proc = run_plugin("mattermost", "mattermost.py", sock, config=cfg)
    finally:
        floor.close()
    assert proc.returncode == 1, proc.stderr
    assert {
        "channel_id": "chan-sumac",
        "message": "Sumac is waiting on a decision: drop table users",
    } in mm.posted
    assert {
        "channel_id": "chan-steward",
        "message": "Sumac is waiting on a decision: drop table users",
    } in mm.posted
    cmds = {r["cmd"] for r in floor.requests}
    assert not (cmds & {"agent.allow", "agent.deny", "pane.send_keys"})

    # Part B: If server only permits ["report"], plugin degrades gracefully without crashing.
    mm.posted.clear()
    sock2 = tmp_path / "f2.sock"

    def sub_report_only(req):
        if "state" in (req.get("kinds") or []):
            return {
                "error": {
                    "code": "unauthorized",
                    "message": "plugin mattermost does not listen to state in its manifest",
                }
            }
        return {}

    floor2 = FakeFloor(
        sock2,
        answers={"events.subscribe": sub_report_only},
        events=[{"event": "report", "pane": "w1:p7", "label": "Sumac", "text": "Fallback ok."}],
        quiet=1.0,
    )
    try:
        proc2 = run_plugin("mattermost", "mattermost.py", sock2, config=cfg)
    finally:
        floor2.close()
    assert proc2.returncode == 1, proc2.stderr
    assert [s["kinds"] for s in floor2.sent("events.subscribe")] == [
        ["report", "state"],
        ["report"],
    ]
    assert {"channel_id": "chan-sumac", "message": "Fallback ok."} in mm.posted


# Adaptive polling and per-channel backoff.


def test_adaptive_polling_speeds_up_after_activity_and_relaxes_when_idle(mm, tmp_path):
    t = [NOW_MS / 1000]
    d, _ = multi_lead_door(
        mm,
        tmp_path,
        clock=lambda: t[0],
        poll_seconds=3.0,
        fast_poll_seconds=1.0,
        fast_poll_window_seconds=20.0,
    )
    assert d.poll_interval() == 3.0

    mm.say("chan-sumac", "post1", "go", at=NOW_MS + 10)
    d.poll()
    assert d.poll_interval() == 1.0

    t[0] += 19.0
    assert d.poll_interval() == 1.0

    t[0] += 2.0
    assert d.poll_interval() == 3.0


def test_per_channel_backoff_isolates_failing_channel_from_healthy_ones(mm, tmp_path, capsys):
    t = [NOW_MS / 1000]
    d, floor = multi_lead_door(mm, tmp_path, clock=lambda: t[0], poll_seconds=3.0)

    mm.fail_channels.add("chan-sumac")
    mm.say("chan-kit", "kit1", "healthy order", at=NOW_MS + 10)
    d.poll()

    # Healthy channel still received its order despite chan-sumac failing.
    assert [c["pane"] for c in floor.sent("pane.send_text")] == ["w1:p8"]
    err = capsys.readouterr().err
    assert "cannot read channel Sumac" in err
    assert TOKEN not in err and mm.url not in err

    # Immediately polling again skips the backed-off channel.
    before_reqs = len(mm.requests)
    t[0] += 1.0
    d.poll()
    sumac_calls = [
        r for r in mm.requests[before_reqs:] if "/channels/chan-sumac/posts" in r["path"]
    ]
    assert sumac_calls == []

    # After backoff window elapses and channel recovers, chan-sumac delivers normally.
    mm.fail_channels.discard("chan-sumac")
    mm.say("chan-sumac", "sumac1", "recovered order", at=NOW_MS + 20)
    t[0] += 5.0
    d.poll()
    assert [c["pane"] for c in floor.sent("pane.send_text")] == ["w1:p8", "w1:p7"]
