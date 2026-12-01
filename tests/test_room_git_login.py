"""A git remote's password reaches git, and never a command line or git's config."""

from __future__ import annotations

import base64
import http.server
import os
import subprocess
import threading
from pathlib import Path

import pytest

from opendaisugi.room import (
    BAD_ADDRESS,
    RoomError,
    _clean_git_env,
    _split_git_login,
    init_room,
    load_room,
    parse_invite_uri,
    post_event,
    save_room_remote,
    sync_git,
)

PASSWORD = "CAN/ARY@ +%'\"$x\\"
QUOTED = "CAN%2FARY%40%20+%25%27%22%24x%5C"


def _git(*args: str, **kw) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["git", *args], capture_output=True, text=True, check=True, **kw)


def _command_lines(address: str) -> list[str]:
    """The command lines on this machine that name our own server."""
    lines = []
    for entry in Path("/proc").glob("[0-9]*/cmdline"):
        try:
            lines.append(entry.read_bytes().replace(b"\0", b" ").decode(errors="replace"))
        except OSError:
            continue
    return [line for line in lines if address in line]


@pytest.fixture
def serve():
    """Start HTTP servers that record each request's login and git's command lines."""
    servers = []

    def start(answer):
        class Handler(http.server.BaseHTTPRequestHandler):
            def _do(self):
                got = self.headers.get("Authorization")
                srv.logins.append(base64.b64decode(got.split()[1]).decode() if got else None)
                srv.lines.extend(_command_lines(f"127.0.0.1:{srv.server_address[1]}"))
                answer(self, srv.logins[-1])

            do_GET = do_POST = _do

            def log_message(self, *args):
                pass

        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        srv.logins, srv.lines = [], []
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        servers.append(srv)
        return srv

    yield start
    for srv in servers:
        srv.shutdown()
        srv.server_close()


def _refuse(req) -> None:
    req.send_response(401)
    req.send_header("WWW-Authenticate", 'Basic realm="git"')
    req.send_header("Content-Length", "0")
    req.end_headers()


def _git_backend(root: Path):
    """Answer with git's own HTTP server, for one login only."""
    program = Path(_git("--exec-path").stdout.strip()) / "git-http-backend"
    if not program.exists():
        pytest.skip("this git has no http-backend")

    def answer(req, login):
        body = req.rfile.read(int(req.headers.get("Content-Length") or 0))
        if login != f"u:{PASSWORD}":
            return _refuse(req)
        path, _, query = req.path.partition("?")
        env = {
            **os.environ,
            "GIT_PROJECT_ROOT": str(root),
            "GIT_HTTP_EXPORT_ALL": "1",
            "REMOTE_USER": "u",
            "REQUEST_METHOD": req.command,
            "PATH_INFO": path,
            "QUERY_STRING": query,
            "CONTENT_TYPE": req.headers.get("Content-Type", ""),
            "CONTENT_LENGTH": str(len(body)),
            "HTTP_CONTENT_ENCODING": req.headers.get("Content-Encoding", ""),
            "GIT_PROTOCOL": req.headers.get("Git-Protocol", ""),
        }
        out = subprocess.run([str(program)], input=body, env=env, capture_output=True).stdout
        head, _, payload = out.partition(b"\r\n\r\n")
        headers = [line.split(": ", 1) for line in head.decode().split("\r\n")]
        status = next((v for k, v in headers if k == "Status"), "200")
        req.send_response(int(status.split()[0]))
        for key, value in headers:
            if key != "Status":
                req.send_header(key, value)
        req.send_header("Content-Length", str(len(payload)))
        req.end_headers()
        req.wfile.write(payload)

    return answer


def test_a_password_syncs_and_shows_on_no_command_line(tmp_path, serve):
    _git("init", "--bare", "-b", "main", str(tmp_path / "srv" / "r.git"))
    srv = serve(_git_backend(tmp_path / "srv"))
    port = srv.server_address[1]
    url = f"http://u:{QUOTED}@127.0.0.1:{port}/r.git"

    first = init_room("r", root=tmp_path / "a")
    post_event(first, author="alice", text="one")
    assert sync_git(first, url).pushed_events == 1
    post_event(first, author="alice", text="two")
    assert sync_git(first, url).pushed_events == 1
    other = init_room("r", root=tmp_path / "b")
    assert sync_git(other, url).pulled_events == 2
    assert load_room(other).digest() == load_room(first).digest()

    assert f"u:{PASSWORD}" in srv.logins
    if Path("/proc/self/cmdline").exists():
        assert srv.lines
    assert not [line for line in srv.lines if "CAN" in line]
    for room in (first, other):
        for file in (room / ".sync-git").rglob("*"):
            assert not file.is_file() or b"CAN" not in file.read_bytes(), file


def test_a_cache_that_holds_a_password_loses_it(tmp_path):
    bare = tmp_path / "r.git"
    _git("init", "--bare", "-b", "main", str(bare))
    rdir = init_room("r", root=tmp_path / "a")
    post_event(rdir, author="alice", text="one")
    sync_git(rdir, str(bare))
    config = rdir / ".sync-git" / ".git" / "config"
    dead = "http://u:CANARY@127.0.0.1:1/r.git"
    _git("-C", str(rdir / ".sync-git"), "remote", "set-url", "origin", dead)
    assert "CANARY" in config.read_text()
    with pytest.raises(RoomError):
        sync_git(rdir, dead)
    assert "CANARY" not in config.read_text()


def test_another_host_does_not_get_the_login(tmp_path, serve):
    other = serve(lambda req, login: _refuse(req))

    def redirect(req, login):
        req.send_response(302)
        req.send_header("Location", f"http://localhost:{other.server_address[1]}{req.path}")
        req.send_header("Content-Length", "0")
        req.end_headers()

    srv = serve(redirect)
    rdir = init_room("r", root=tmp_path)
    with pytest.raises(RoomError):
        sync_git(rdir, f"http://u:CANARY@127.0.0.1:{srv.server_address[1]}/r.git")
    assert other.logins
    assert set(other.logins) == {None}


# The Go, coppice and Rust tests hold the same cases.
@pytest.mark.parametrize(
    ("remote", "clean", "user", "password"),
    [
        ("https://u:p%2F%40+%25@h.example:8/o/r.git", "https://h.example:8/o/r.git", "u", "p/@+%"),
        ("HTTPS://u:a:b%zz@[fd7a::1]/r", "HTTPS://[fd7a::1]/r", "u", "a:b%zz"),
        ("https://TOKEN:@h/r", "https://h/r", "TOKEN", ""),
        ("https://me%40x@h/r", "https://h/r", "me@x", None),
        ("https://h/r", "https://h/r", None, None),
        ("ssh://git:CANARY@h:22/r", "ssh://git@h:22/r", None, None),
        ("ssh://git@h/r", "ssh://git@h/r", None, None),
        ("git@h:o/r", "git@h:o/r", None, None),
        ("file:///srv/a@b/r", "file:///srv/a@b/r", None, None),
        ("/srv/a:b@c/r", "/srv/a:b@c/r", None, None),
    ],
)
def test_the_login_leaves_the_address(remote, clean, user, password):
    got, env = _split_git_login(remote)
    assert got == clean
    if password is None:
        assert "WILLOW_GIT_PASSWORD" not in env
        assert env.get("GIT_CONFIG_VALUE_0") == user
    else:
        assert (env["WILLOW_GIT_USER"], env["WILLOW_GIT_PASSWORD"]) == (user, password)
        # Git itself gets the same login for this host, and for no other.
        asked = _git(
            "credential", "fill", input=f"url={clean}\n\n", env={**_clean_git_env(), **env}
        ).stdout
        assert f"username={user}\npassword={password}\n" in asked


def test_a_login_with_a_line_break_is_refused():
    with pytest.raises(RoomError) as got:
        _split_git_login("https://u:CAN%0AARY@h/r")
    assert str(got.value) == BAD_ADDRESS


@pytest.mark.parametrize("login", ["u:x[CANARY", "u:CAN℀ARY"])
def test_a_git_login_that_urllib_cannot_read_is_saved(tmp_path, login):
    rdir = init_room("r", root=tmp_path)
    save_room_remote(rdir, "git", f"https://{login}@h/r.git")
    if os.name == "posix":
        assert (rdir / "room.json").stat().st_mode & 0o777 == 0o600


def test_an_invite_that_urllib_cannot_read_is_refused_without_quoting_it():
    with pytest.raises(RoomError) as got:
        parse_invite_uri("willow://[CANARY/r?target=https://u:CANARY@h/r")
    assert got.value.code == "invalid_invite_uri"
    assert "CANARY" not in str(got.value)
