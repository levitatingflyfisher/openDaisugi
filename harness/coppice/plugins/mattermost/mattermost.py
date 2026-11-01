#!/usr/bin/env python3
# /// script
# requires-python = ">=3.10"
# dependencies = []
# ///
"""Mattermost as a second door to the floor.

A message from an allowed person in a lead's channel goes to the pane with
that lead's label, as a prompt, through the server's own prompt rules. When
the lead's turn ends, its last message goes back to the channel. Each order
to a lead is copied to the steward: a floor note, and one line in the
steward's channel.

When enabled with multiple mapped channels, a lead's report can hand off work
to another channel-mapped lead with `@<label>: <message>` at the start of a
line (guarded by a strict hop cap and dedup cooldown). When a mapped lead
becomes blocked waiting on a decision, a read-only alert is posted to its
channel and the steward's channel. An optional Pando sink records orders,
handoffs, and reports through `daisugi pando append`.

It reads only its own table, [plugin.mattermost] in coppice.toml:

    url                       the Mattermost server, such as http://100.64.0.1:8065
    token_file                a file that holds the bot's token and nothing else,
                              readable by you alone
    channels                  channel id = pane label, one per lead and one for the steward
    allow_users               user id = the name the lead sees, such as "the owner"
    report_panes              the labels whose reports the server gives this plugin
    steward_label             the steward's label. Unset, the floor names it: the
                              pane the server tracks as its steward
    poll_seconds              idle poll interval in seconds (default 3)
    fast_poll_seconds         active poll interval after an order/handoff (default 1)
    fast_poll_window_seconds  seconds to stay on fast polling after activity (default 30)
    allow_agent_handoffs      route `@<label>: <msg>` lines between mapped leads (default true)
    max_handoff_hops          hard cap on chained agent handoffs (default 3)
    handoff_prefix            line prefix for handoffs (default "@")
    handoff_cooldown_seconds  dedup cooldown window for identical handoffs (default 30)
    alert_on_blocked          relay read-only blocked/ask alerts to channels (default true)
    pando_store               optional Pando store name; empty disables Pando logging
    pando_data_dir            optional Pando data directory passed as --data-dir

It stores per-channel cursor times and active reply thread ids in state_file,
so a restart does nothing twice and preserves in-flight reply threading. It
never sends a key, never answers a question a pane shows, and never allows or
denies.
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import stat
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "_lib"))

from floor_client import FloorClient, FloorError, config  # noqa: E402

NAME = "mattermost"
# One prompt may be 64 KiB at most (PROTOCOL.md, Ready prompts).
PROMPT_MAX = 64 * 1024
# A Mattermost post holds 16383 characters. A report is cut in parts well
# under that.
POST_CHARS = 12000
# After a restart a post older than this is not delivered, whatever the
# stored time says.
REPLAY_SECONDS = 300
POST_TRIES = 3
# The steward's label when neither the table nor the floor names one.
STEWARD_ROLE = "steward"
NO_STEWARD = "no steward on this floor; set steward_label in [plugin.mattermost]"
DEFAULT_POLL_SECONDS = 3.0
DEFAULT_FAST_POLL_SECONDS = 1.0
DEFAULT_FAST_POLL_WINDOW = 30.0
DEFAULT_MAX_HANDOFF_HOPS = 3
DEFAULT_HANDOFF_COOLDOWN = 30.0
DEFAULT_PANDO_TIMEOUT = 5.0
MAX_CHANNEL_BACKOFF = 30.0


def log(text: str) -> None:
    print(f"{NAME}: {text}", file=sys.stderr)


def _clamp_float(value, default: float, lo: float, hi: float) -> float:
    try:
        if value is None or isinstance(value, bool):
            return default
        num = float(value)
    except (TypeError, ValueError):
        return default
    return min(max(num, lo), hi)


def _clamp_int(value, default: int, lo: int, hi: int) -> int:
    try:
        if value is None or isinstance(value, bool):
            return default
        num = int(value)
    except (TypeError, ValueError):
        return default
    return min(max(num, lo), hi)


class SetupError(Exception):
    """The table is not complete, or the token file is not safe to use."""


def read_token(path: str) -> str:
    """The token in the file at path. It is never printed.

    The file must be a regular file that only its owner can read.
    """
    p = Path(os.path.expanduser(path))
    try:
        st = os.stat(p, follow_symlinks=False)
    except OSError as e:
        raise SetupError(f"cannot read the token file: {type(e).__name__}") from None
    if not stat.S_ISREG(st.st_mode):
        raise SetupError("the token file is not a regular file.")
    if st.st_mode & 0o077:
        raise SetupError("the token file can be read by others. Run chmod 600 on it.")
    token = p.read_text(encoding="utf-8").strip()
    if not token or any(c.isspace() for c in token):
        raise SetupError("the token file must hold the token and nothing else.")
    return token


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """A redirect is an error: the token goes to the server named and no other."""

    def redirect_request(self, *args, **kwargs):
        return None


class Mattermost:
    """The four Mattermost calls the door makes."""

    def __init__(self, url: str, token: str, timeout: float = 10.0) -> None:
        parts = urllib.parse.urlsplit(url)
        if parts.scheme not in ("http", "https") or not parts.netloc:
            raise SetupError("url must be an http or https address.")
        self.base = url.rstrip("/")
        self._token = token
        self.timeout = timeout
        # No proxy from the environment: the token goes straight to the server.
        self._opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect())

    def _call(self, method: str, path: str, body: dict | None = None) -> dict:
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + self._token)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        with self._opener.open(req, timeout=self.timeout) as resp:
            raw = resp.read(8 << 20)
        try:
            value = json.loads(raw or b"{}")
        except ValueError:
            return {}
        return value if isinstance(value, dict) else {}

    def me(self) -> str:
        return str(self._call("GET", "/api/v4/users/me").get("id", ""))

    def posts_since(self, channel: str, since_ms: int) -> list[dict]:
        """The posts of channel changed after since_ms, oldest first."""
        cid = urllib.parse.quote(channel, safe="")
        got = self._call("GET", f"/api/v4/channels/{cid}/posts?since={int(since_ms)}")
        posts = got.get("posts")
        if not isinstance(posts, dict):
            return []
        rows = [p for p in posts.values() if isinstance(p, dict)]
        rows.sort(key=lambda p: (int(p.get("create_at") or 0), str(p.get("id", ""))))
        return rows

    def post(self, channel: str, message: str, root_id: str = "") -> str:
        body = {"channel_id": channel, "message": message}
        if root_id:
            body["root_id"] = root_id
        got = self._call("POST", "/api/v4/posts", body)
        return str(got.get("id") or "")

    def react(self, user: str, post_id: str, emoji: str) -> None:
        self._call(
            "POST", "/api/v4/reactions", {"user_id": user, "post_id": post_id, "emoji_name": emoji}
        )


def clean(text: str) -> str:
    """Channel text as it may be typed into a pane.

    A carriage return would press Enter in the middle of the message, and
    an escape or another control character would be a key. Line ends become
    line feeds and every other control character is dropped.
    """
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    out = []
    for ch in text:
        o = ord(ch)
        if ch == "\n":
            out.append(ch)
        elif ch == "\t":
            out.append(" ")
        elif o < 0x20 or o == 0x7F or 0x80 <= o <= 0x9F:
            continue
        else:
            out.append(ch)
    return "".join(out).strip()


def one_line(text: str, limit: int) -> str:
    text = " ".join(text.split())
    return text if len(text) <= limit else text[: limit - 1] + "…"


def parts_of(text: str, limit: int = POST_CHARS) -> list[str]:
    """text in parts of at most limit characters, cut at a line end when one is near."""
    out = []
    while len(text) > limit:
        cut = text.rfind("\n", limit // 2, limit)
        if cut < 0:
            cut = limit
        out.append(text[:cut])
        text = text[cut:].lstrip("\n")
    if text:
        out.append(text)
    return out


def format_report_parts(label: str, text: str, limit: int = POST_CHARS) -> list[str]:
    """Split a report into parts, adding `[label i/N]` headers only on multi-part reports."""
    if len(text) <= limit:
        return [text]
    tag_label = one_line(label, 40)
    width = 3
    while True:
        reserve = len(f"[{tag_label} {'9' * width}/{'9' * width}]\n")
        body_limit = max(1, limit - reserve)
        raw = parts_of(text, body_limit)
        total = len(raw)
        if len(str(total)) <= width:
            break
        width = len(str(total))
    if total <= 1:
        return raw
    return [f"[{tag_label} {idx}/{total}]\n{part}" for idx, part in enumerate(raw, 1)]


MAX_HANDOFFS_PER_REPORT = 5


def parse_handoffs(
    text: str, source_label: str, targets: list[str], prefix: str = "@"
) -> list[tuple[str, str]]:
    """Extract explicit start-of-line handoff directives addressing other mapped leads.

    Self-mentions are ignored. Longest target label wins on prefix overlap.
    Lines inside Markdown fenced code blocks (``` or ~~~), indented lines, and
    blockquotes (>) are ignored so quoted logs or examples never trigger live
    prompt delivery.
    """
    pfx = prefix or "@"
    src_low = source_label.lower()
    candidates = sorted(
        [t for t in targets if t and t.lower() != src_low],
        key=len,
        reverse=True,
    )
    if not candidates:
        return []
    found: list[tuple[str, str]] = []
    in_fence = False
    fence_char = ""
    fence_len = 0
    for raw_line in text.splitlines():
        stripped = raw_line.strip()
        fence_match = re.match(r"^(`{3,}|~{3,})", stripped)
        if fence_match:
            marker = fence_match.group(1)
            if not in_fence:
                in_fence = True
                fence_char = marker[0]
                fence_len = len(marker)
            elif marker[0] == fence_char and len(marker) >= fence_len and stripped == marker:
                in_fence = False
                fence_char = ""
                fence_len = 0
            continue
        if in_fence:
            continue
        # Require column-0 directives (no leading indentation or blockquote).
        if not raw_line or raw_line[0] in (" ", "\t", ">"):
            continue
        line = raw_line.rstrip()
        if not line.startswith(pfx):
            continue
        rest = line[len(pfx) :].lstrip()
        if pfx != "@" and rest.startswith("@"):
            rest = rest[1:]
        rest_low = rest.lower()
        for target in candidates:
            if not rest_low.startswith(target.lower()):
                continue
            after = rest[len(target) :]
            m = re.match(r"^\s*:\s*(.+)$", after)
            if not m:
                continue
            body = clean(m.group(1))
            if body:
                found.append((target, body))
            break
    return found


def default_state_file() -> str:
    home = os.environ.get("XDG_STATE_HOME") or os.path.join(
        os.path.expanduser("~"), ".local", "state"
    )
    return os.path.join(home, "coppice", "mattermost-door.json")


class Door:
    """The link between the channels and the panes."""

    def __init__(self, floor, mm, cfg: dict, now=time.time, sleep=time.sleep) -> None:
        self.floor = floor
        self.mm = mm
        self.now = now
        self.sleep = sleep
        channels = cfg.get("channels")
        users = cfg.get("allow_users")
        self.channels = (
            {str(k): str(v) for k, v in channels.items()} if isinstance(channels, dict) else {}
        )
        self.users = {str(k): str(v) for k, v in users.items()} if isinstance(users, dict) else {}
        # A steward_label in the table wins. Without one the floor names
        # the steward, read from the pane.list the door makes anyway.
        self.steward_set = str(cfg.get("steward_label") or "")
        self.steward = self.steward_set or STEWARD_ROLE
        self._no_steward_said = False
        self.channel_of = {label: cid for cid, label in self.channels.items()}
        self.state_file = str(cfg.get("state_file") or default_state_file())
        self.me = ""
        # cursor is, per channel, the create time in ms of the last post handled.
        self.cursor: dict[str, int] = {}
        # thread is, per label, the post an undelivered report answers.
        self.thread: dict[str, str] = {}

        # Adaptive polling and per-channel backoff.
        self.poll_seconds = _clamp_float(cfg.get("poll_seconds"), DEFAULT_POLL_SECONDS, 0.1, 60.0)
        fast_default = min(DEFAULT_FAST_POLL_SECONDS, self.poll_seconds)
        self.fast_poll_seconds = _clamp_float(
            cfg.get("fast_poll_seconds"), fast_default, 0.1, self.poll_seconds
        )
        self.fast_poll_window = _clamp_float(
            cfg.get("fast_poll_window_seconds"), DEFAULT_FAST_POLL_WINDOW, 0.0, 600.0
        )
        self._active_until = 0.0
        self._chan_backoff: dict[str, float] = {}
        self._chan_next_at: dict[str, float] = {}

        # Agent-to-agent handoffs and loop guard.
        self.allow_agent_handoffs = bool(cfg.get("allow_agent_handoffs", True))
        self.max_handoff_hops = _clamp_int(
            cfg.get("max_handoff_hops"), DEFAULT_MAX_HANDOFF_HOPS, 0, 20
        )
        self.handoff_prefix = str(cfg.get("handoff_prefix") or "@")
        self.handoff_cooldown = _clamp_float(
            cfg.get("handoff_cooldown_seconds"), DEFAULT_HANDOFF_COOLDOWN, 0.0, 3600.0
        )
        self._hop_depth: dict[str, int] = {}
        self._recent_handoffs: dict[str, float] = {}

        # Read-only blocked/ask alerts.
        self.alert_on_blocked = bool(cfg.get("alert_on_blocked", True))
        self._pane_state: dict[str, str] = {}
        self._last_alert_key: dict[str, str] = {}

        # Optional fail-safe Pando memory sink (disabled when pando_store is empty).
        self.pando_store = str(cfg.get("pando_store") or "").strip()
        self.pando_data_dir = str(cfg.get("pando_data_dir") or "").strip()
        self.pando_bin = str(cfg.get("pando_bin") or "daisugi").strip() or "daisugi"
        self.pando_timeout = _clamp_float(
            cfg.get("pando_timeout_seconds"), DEFAULT_PANDO_TIMEOUT, 0.2, 30.0
        )

    # Adaptive polling.

    def _mark_active(self) -> None:
        if self.fast_poll_window > 0:
            self._active_until = self.now() + self.fast_poll_window

    def poll_interval(self) -> float:
        """Current poll delay: fast_poll_seconds right after activity, else poll_seconds."""
        if self.now() < self._active_until:
            return self.fast_poll_seconds
        return self.poll_seconds

    # The cursor and persistent thread state.

    def start(self) -> None:
        """Learn the bot's own id and where each channel and thread was left."""
        self.me = self.mm.me()
        if not self.me:
            raise SetupError("the server did not name the bot. Check the token.")
        saved_cursor: dict = {}
        saved_thread: dict = {}
        try:
            value = json.loads(Path(self.state_file).read_text(encoding="utf-8"))
            if isinstance(value, dict):
                if isinstance(value.get("cursor"), dict):
                    saved_cursor = value["cursor"]
                    if isinstance(value.get("thread"), dict):
                        saved_thread = value["thread"]
                else:
                    # Backward-compatible flat cursor-only state file.
                    saved_cursor = value
        except (OSError, ValueError):
            saved_cursor = {}
            saved_thread = {}
        now_ms = int(self.now() * 1000)
        floor_ms = now_ms - REPLAY_SECONDS * 1000
        for cid in self.channels:
            at = saved_cursor.get(cid)
            # A channel never seen starts now: old posts are not orders.
            self.cursor[cid] = (
                max(int(at), floor_ms)
                if isinstance(at, int) and not isinstance(at, bool)
                else now_ms
            )
        self.thread = {
            str(lbl): str(tid)
            for lbl, tid in saved_thread.items()
            if str(lbl) in self.channel_of and isinstance(tid, str) and tid
        }
        if not self.steward_set:
            try:
                self._rows()
            except FloorError as e:
                log(f"the floor did not list its panes: {e.message}")

    # The steward.

    def _rows(self) -> list[dict]:
        """The floor's live panes. With no steward_label set, the steward's
        label is taken from them: the one live row the floor marks steward."""
        rows = self.floor.call("pane.list").get("panes", [])
        if not isinstance(rows, list):
            rows = []
        if not self.steward_set:
            marked = [
                str(r.get("label") or "")
                for r in rows
                if isinstance(r, dict) and r.get("steward") is True and not r.get("closed")
            ]
            if len(marked) == 1 and marked[0]:
                self.steward = marked[0]
                self._no_steward_said = False
            else:
                self.steward = STEWARD_ROLE
                if not self._no_steward_said:
                    self._no_steward_said = True
                    log(NO_STEWARD)
        return [r for r in rows if isinstance(r, dict)]

    def _save(self) -> None:
        p = Path(self.state_file)
        try:
            p.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
            tmp = p.with_name(p.name + ".part")
            fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "w", encoding="utf-8") as f:
                json.dump({"cursor": self.cursor, "thread": self.thread}, f)
            os.replace(tmp, p)
        except OSError as e:
            log(f"cannot write the state file: {type(e).__name__}")

    # Optional Pando memory bridge.

    def _pando_record(self, kind_tag: str, summary: str) -> None:
        """Append one structured note to Pando via the CLI. Never blocks or raises."""
        if not self.pando_store:
            return
        record = f"[{kind_tag}] {one_line(summary, 1000)}"
        cmd = [
            self.pando_bin,
            "pando",
            "append",
            "--store",
            self.pando_store,
            "--kind",
            "note",
        ]
        if self.pando_data_dir:
            cmd.extend(["--data-dir", os.path.expanduser(self.pando_data_dir)])
        cmd.append("-")
        try:
            proc = subprocess.run(
                cmd,
                input=record + "\n",
                text=True,
                capture_output=True,
                timeout=self.pando_timeout,
                check=False,
            )
            if proc.returncode != 0:
                log(f"pando append failed with status {proc.returncode}")
        except (OSError, subprocess.SubprocessError) as e:
            log(f"pando append failed: {type(e).__name__}")

    # Channel to pane.

    def poll(self) -> None:
        """Handle each new post of each channel, oldest first, with per-channel backoff."""
        now_s = self.now()
        for cid, label in self.channels.items():
            if now_s < self._chan_next_at.get(cid, 0.0):
                continue
            since = self.cursor.get(cid, int(now_s * 1000))
            try:
                posts = self.mm.posts_since(cid, since)
            except OSError as e:
                log(f"cannot read channel {label}: {type(e).__name__}")
                prev = self._chan_backoff.get(cid, 0.0)
                delay = (
                    min(max(self.poll_seconds, prev * 2), MAX_CHANNEL_BACKOFF)
                    if prev
                    else min(max(self.poll_seconds, 1.0), MAX_CHANNEL_BACKOFF)
                )
                self._chan_backoff[cid] = delay
                self._chan_next_at[cid] = now_s + delay
                continue
            self._chan_backoff.pop(cid, None)
            self._chan_next_at.pop(cid, None)
            seen_at_cursor = getattr(self, "_seen_at_cursor", None)
            if seen_at_cursor is None:
                seen_at_cursor = {}
                self._seen_at_cursor = seen_at_cursor
            cur_seen = seen_at_cursor.setdefault(cid, set())
            for post in posts:
                at = int(post.get("create_at") or 0)
                pid = str(post.get("id") or "")
                cur = self.cursor.get(cid, 0)
                if at < cur:
                    continue
                if at == cur and pid and pid in cur_seen:
                    continue
                if at > cur:
                    self.cursor[cid] = at
                    cur_seen.clear()
                if pid:
                    cur_seen.add(pid)
                self._save()
                self.handle_post(cid, label, post)

    def _is_order(self, post: dict) -> bool:
        if post.get("delete_at") or post.get("type"):
            return False
        props = post.get("props") if isinstance(post.get("props"), dict) else {}

        def _prop_true(val) -> bool:
            if isinstance(val, bool):
                return val
            return str(val or "").strip().lower() in ("true", "1", "yes")

        if _prop_true(props.get("from_bot")) or _prop_true(props.get("from_webhook")):
            return False
        user = str(post.get("user_id", ""))
        return user != self.me and user in self.users

    def _answer(self, cid: str, post: dict, text: str) -> None:
        """One line in the thread of post. A failure is logged and no more."""
        try:
            self.mm.post(cid, text, root_id=str(post.get("root_id") or post.get("id") or ""))
        except OSError as e:
            log(f"an answer in the channel failed: {type(e).__name__}")

    def _pane(self, label: str) -> tuple[str, str]:
        """The id of the one live pane with label, or "" and why not."""
        rows = self._rows()
        ids = [str(r.get("id")) for r in rows if r.get("label") == label and not r.get("closed")]
        if not ids:
            return "", f"{label} has no pane now."
        if len(ids) > 1:
            return "", f"{len(ids)} panes are labelled {label}. Nothing was sent."
        return ids[0], ""

    def _label_for_pane(self, pane: str) -> str:
        """Resolve a live pane's label from pane.list, or empty string if unknown."""
        try:
            rows = self._rows()
        except FloorError as e:
            log(f"the floor did not list its panes: {e.message}")
            return ""
        for r in rows:
            if str(r.get("id") or "") == pane and not r.get("closed"):
                return str(r.get("label") or "")
        return ""

    def handle_post(self, cid: str, label: str, post: dict) -> None:
        if not self._is_order(post):
            return
        name = self.users[str(post.get("user_id"))]
        text = clean(str(post.get("message") or ""))
        files = bool(post.get("file_ids"))
        if not text:
            if files:
                self._answer(cid, post, "Attachments are not delivered. Nothing was sent.")
            return
        channel = one_line(label.lower(), 40)
        prompt = f"[Mattermost, channel {channel}, from {name}] {text}"
        if len(prompt.encode()) > PROMPT_MAX:
            self._answer(cid, post, "One message may be 64 KiB at most. Nothing was sent.")
            return
        try:
            pane, why = self._pane(label)
            if not pane:
                self._answer(cid, post, why)
                return
            got = self.floor.call("pane.send_text", pane=pane, text=prompt)
        except FloorError as e:
            # The server's own words: a pane that shows a question takes no
            # prompt, and nothing was sent.
            self._answer(cid, post, e.message or "The floor refused it. Nothing was sent.")
            return
        if got.get("queued"):
            self._answer(cid, post, str(got.get("note") or f"queued until {label} is ready"))
        else:
            try:
                self.mm.react(self.me, str(post.get("id")), "white_check_mark")
            except OSError as e:
                log(f"the mark on a delivered post failed: {type(e).__name__}")
        if files:
            self._answer(cid, post, "Attachments are not delivered. The text was.")
        # A fresh human order resets the handoff hop counter for this lead.
        self._hop_depth[label] = 0
        self.thread[label] = str(post.get("root_id") or post.get("id") or "")
        self._save()
        self._mark_active()
        if label != self.steward:
            self._copy(label, name, text, post)
        self._pando_record("mattermost order", f"channel={label} from={name}: {text}")

    def _copy(self, label: str, name: str, text: str, post: dict) -> None:
        """Every order to a lead is copied to the steward."""
        try:
            self.floor.call(
                "floor.note", text=f"order to {label} from {name}: {one_line(text, 300)}"
            )
        except FloorError as e:
            log(f"the note to the steward was refused: {e.message}")
        cid = self.channel_of.get(self.steward)
        if not cid:
            return
        link = f"{self.mm.base}/_redirect/pl/{post.get('id')}"
        try:
            self.mm.post(cid, f"Order to {label} from {name}: {one_line(text, 300)}\n{link}")
        except OSError as e:
            log(f"the copy in the steward's channel failed: {type(e).__name__}")

    # Agent-to-agent handoffs.

    def _prune_handoffs(self, now_s: float) -> None:
        if self.handoff_cooldown <= 0:
            self._recent_handoffs.clear()
            return
        cutoff = now_s - self.handoff_cooldown
        stale = [k for k, ts in self._recent_handoffs.items() if ts <= cutoff]
        for k in stale:
            del self._recent_handoffs[k]

    def _deliver_handoff(
        self,
        source: str,
        source_cid: str,
        source_root: str,
        source_post_id: str,
        target: str,
        msg: str,
        cur_hop: int,
    ) -> None:
        """Route one loop-guarded handoff from source lead to target lead."""
        next_hop = cur_hop + 1
        if next_hop > self.max_handoff_hops:
            notice = (
                f"Handoff from {source} to {target} blocked: "
                f"max hop limit ({self.max_handoff_hops}) reached."
            )
            try:
                self.mm.post(source_cid, notice, root_id=source_root)
            except OSError as e:
                log(f"a handoff block notice failed: {type(e).__name__}")
            try:
                self.floor.call(
                    "floor.note",
                    text=(
                        f"handoff loop blocked: {source} -> {target} "
                        f"exceeded {self.max_handoff_hops} hops"
                    ),
                )
            except FloorError as e:
                log(f"the note to the steward was refused: {e.message}")
            return

        now_s = self.now()
        self._prune_handoffs(now_s)
        digest = hashlib.sha256(f"{source}\0{target}\0{msg}".encode()).hexdigest()[:16]
        last_at = self._recent_handoffs.get(digest)
        if last_at is not None and (now_s - last_at) < self.handoff_cooldown:
            return

        prompt = f"[Mattermost handoff from {source}, hop {next_hop}/{self.max_handoff_hops}] {msg}"
        if len(prompt.encode()) > PROMPT_MAX:
            try:
                self.mm.post(
                    source_cid,
                    f"Handoff to {target} is past 64 KiB. Nothing was sent.",
                    root_id=source_root,
                )
            except OSError as e:
                log(f"a handoff notice failed: {type(e).__name__}")
            return

        try:
            pane, why = self._pane(target)
            if not pane:
                try:
                    self.mm.post(source_cid, why, root_id=source_root)
                except OSError as e:
                    log(f"a handoff notice failed: {type(e).__name__}")
                return
            got = self.floor.call("pane.send_text", pane=pane, text=prompt)
        except FloorError as e:
            try:
                self.mm.post(
                    source_cid,
                    e.message or f"The floor refused the handoff to {target}.",
                    root_id=source_root,
                )
            except OSError as err:
                log(f"a handoff refusal notice failed: {type(err).__name__}")
            return

        self._hop_depth[source] = max(self._hop_depth.get(source, 0), next_hop)
        self._hop_depth[target] = max(self._hop_depth.get(target, 0), next_hop)
        self._recent_handoffs[digest] = now_s
        self._mark_active()

        summary = one_line(msg, 300)
        source_link = f"{self.mm.base}/_redirect/pl/{source_post_id}" if source_post_id else ""
        target_cid = self.channel_of.get(target, "")
        target_post_id = ""
        if target_cid:
            target_text = (
                f"Handoff from {source} (hop {next_hop}/{self.max_handoff_hops}): {summary}"
            )
            if source_link:
                target_text += f"\n{source_link}"
            try:
                target_post_id = self.mm.post(target_cid, target_text)
            except OSError as e:
                log(f"the handoff notice in {target}'s channel failed: {type(e).__name__}")
            if target_post_id:
                self.thread[target] = target_post_id
                self._save()

        target_link = f"{self.mm.base}/_redirect/pl/{target_post_id}" if target_post_id else ""
        src_note = f"Handed off to {target} (hop {next_hop}/{self.max_handoff_hops})"
        if got.get("queued"):
            src_note += f": {got.get('note') or f'queued until {target} is ready'}"
        if target_link:
            src_note += f"\n{target_link}"
        try:
            self.mm.post(source_cid, src_note, root_id=source_root)
        except OSError as e:
            log(f"the handoff link in {source}'s channel failed: {type(e).__name__}")

        # Copy the steward on every handoff.
        try:
            self.floor.call(
                "floor.note",
                text=(
                    f"handoff {source} -> {target} "
                    f"(hop {next_hop}/{self.max_handoff_hops}): {summary}"
                ),
            )
        except FloorError as e:
            log(f"the note to the steward was refused: {e.message}")
        steward_cid = self.channel_of.get(self.steward)
        if steward_cid and steward_cid != target_cid:
            steward_msg = (
                f"Handoff {source} -> {target} (hop {next_hop}/{self.max_handoff_hops}): {summary}"
            )
            link = target_link or source_link
            if link:
                steward_msg += f"\n{link}"
            try:
                self.mm.post(steward_cid, steward_msg)
            except OSError as e:
                log(f"the handoff copy in the steward's channel failed: {type(e).__name__}")

        self._pando_record(
            "mattermost handoff",
            f"from={source} to={target} hop={next_hop}/{self.max_handoff_hops}: {msg}",
        )

    # Pane to channel.

    def handle_report(self, ev: dict) -> None:
        """Post a lead's report to its channel, in the thread of the order it answers."""
        label = str(ev.get("label") or "")
        cid = self.channel_of.get(label)
        text = str(ev.get("text") or "").strip()
        if not cid or not text:
            return
        root = self.thread.pop(label, "")
        self._save()
        first_post_id = ""
        for part in format_report_parts(label, text, POST_CHARS):
            ok, post_id = self._post_hard(cid, part, root)
            if not ok:
                try:
                    self.floor.call(
                        "floor.note",
                        text=f"Mattermost did not take {label}'s report. It is in the transcript.",
                    )
                except FloorError as e:
                    log(f"the note was refused: {e.message}")
                return
            if not first_post_id:
                first_post_id = post_id

        self._mark_active()
        self._pando_record("mattermost report", f"channel={label}: {text}")

        if not self.allow_agent_handoffs or len(self.channels) <= 1:
            return
        handoffs = parse_handoffs(text, label, list(self.channel_of.keys()), self.handoff_prefix)
        if not handoffs:
            return
        cur_hop = self._hop_depth.get(label, 0)
        source_root = root or first_post_id
        for target, msg in handoffs[:MAX_HANDOFFS_PER_REPORT]:
            self._deliver_handoff(label, cid, source_root, first_post_id, target, msg, cur_hop)

    def handle_state(self, ev: dict) -> None:
        """Relay a read-only alert when a mapped lead becomes blocked waiting on a decision."""
        if not self.alert_on_blocked:
            return
        pane = str(ev.get("pane") or "")
        st = str(ev.get("state") or "")
        if not pane:
            return
        if st == "blocked" and ev.get("held"):
            st = "held"
        if st != "blocked":
            self._pane_state[pane] = st
            self._last_alert_key.pop(pane, None)
            return

        ask = ev.get("ask") if isinstance(ev.get("ask"), dict) else {}
        card = ev.get("card") if isinstance(ev.get("card"), dict) else {}
        raw_summary = (
            ask.get("summary") or card.get("summary") or card.get("title") or ev.get("detail") or ""
        )
        summary = one_line(str(raw_summary), 300) if raw_summary else "approval needed at the pane"
        if ask.get("id"):
            dedup_key = f"ask:{ask['id']}"
        elif card.get("id"):
            dedup_key = f"card:{card['id']}"
        else:
            dedup_key = f"summary:{summary}"

        if self._pane_state.get(pane) == "blocked" and self._last_alert_key.get(pane) == dedup_key:
            return
        self._pane_state[pane] = "blocked"
        self._last_alert_key[pane] = dedup_key

        label = str(ev.get("label") or "") or self._label_for_pane(pane)
        lead_cid = self.channel_of.get(label)
        if not lead_cid:
            return
        alert = f"{label} is waiting on a decision: {summary}"
        try:
            self.mm.post(lead_cid, alert, root_id=self.thread.get(label, ""))
        except OSError as e:
            log(f"a blocked alert in {label}'s channel failed: {type(e).__name__}")
        steward_cid = self.channel_of.get(self.steward)
        if steward_cid and steward_cid != lead_cid:
            try:
                self.mm.post(steward_cid, alert)
            except OSError as e:
                log(f"a blocked alert in the steward's channel failed: {type(e).__name__}")

    def _post_hard(self, cid: str, text: str, root: str) -> tuple[bool, str]:
        wait = 1.0
        for attempt in range(POST_TRIES):
            try:
                post_id = self.mm.post(cid, text, root_id=root)
                return True, post_id
            except OSError as e:
                log(f"a report post failed: {type(e).__name__}")
                if attempt + 1 < POST_TRIES:
                    self.sleep(wait)
                    wait *= 2
        return False, ""


def main() -> int:
    cfg = config()
    if not cfg.get("url") or not cfg.get("channels") or not cfg.get("allow_users"):
        log("not set up. Set url, channels and allow_users in [plugin.mattermost] in coppice.toml.")
        return 0
    try:
        mm = Mattermost(str(cfg["url"]), read_token(str(cfg.get("token_file") or "")))
        client = FloorClient()
        client.hello()
        kinds = ["report", "state"] if bool(cfg.get("alert_on_blocked", True)) else ["report"]
        try:
            client.subscribe(kinds)
        except FloorError as e:
            if "state" in kinds:
                log(f"state alerts unavailable, subscribing to report only: {e.message}")
                client.subscribe(["report"])
            else:
                raise
        door = Door(client, mm, cfg)
        door.start()
    except SetupError as e:
        log(str(e))
        return 1
    except FloorError as e:
        log(str(e))
        return 1
    except OSError as e:
        # Only the kind of failure: an error's text can carry the address.
        log(f"cannot reach Mattermost or the floor: {type(e).__name__}")
        return 1
    next_poll = 0.0
    error_wait = 0.0
    try:
        while True:
            try:
                now_mono = time.monotonic()
                ev = client.next_event(timeout=max(0.05, next_poll - now_mono))
                if ev:
                    kind = ev.get("event")
                    if kind == "report":
                        door.handle_report(ev)
                        next_poll = min(next_poll, time.monotonic() + door.poll_interval())
                    elif kind == "state":
                        door.handle_state(ev)
                now_mono = time.monotonic()
                if now_mono >= next_poll:
                    try:
                        door.poll()
                        error_wait = 0.0
                        next_poll = now_mono + door.poll_interval()
                    except OSError as e:
                        log(f"cannot read the channels: {type(e).__name__}")
                        base = door.poll_interval()
                        error_wait = (
                            min(error_wait * 2, MAX_CHANNEL_BACKOFF)
                            if error_wait
                            else max(base * 2, 1.0)
                        )
                        next_poll = now_mono + error_wait
            except FloorError as e:
                log(str(e))
    except EOFError:
        # A lost connection is a failure, so the runner starts it again.
        log("the server closed the connection.")
        return 1


if __name__ == "__main__":
    sys.exit(main())
