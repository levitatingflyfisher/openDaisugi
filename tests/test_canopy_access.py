"""The canopy daemon's access check: who may ask, and what a request may change."""

from __future__ import annotations

import http.client
import json
import socket
import sys
import threading
from pathlib import Path

import pytest

CANOPY = Path(__file__).resolve().parents[1] / "isometric-canopy"
TOKEN = "t0ken/+="


@pytest.fixture(autouse=True)
def canopy_path(monkeypatch, tmp_path):
    monkeypatch.syspath_prepend(str(CANOPY))
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    for name in ("DAISUGI_SWARM_DIR", "DAISUGI_SWARM_WORKER", "CANOPY_TOKEN"):
        monkeypatch.delenv(name, raising=False)


@pytest.fixture
def bin_dir(monkeypatch, tmp_path):
    """A PATH that holds only what the test puts there."""
    folder = tmp_path / "bin"
    folder.mkdir()
    monkeypatch.setenv("PATH", str(folder))
    return folder


def program(folder: Path, name: str, log: Path, says: str = "") -> None:
    """A stand-in command that records its folder and arguments."""
    path = folder / name
    path.write_text(
        f"#!{sys.executable}\nimport json, os, sys\n"
        f"open({str(log)!r}, 'a').write(json.dumps([os.getcwd(), sys.argv[1:]]) + '\\n')\n"
        f"print({says!r})\n"
    )
    path.chmod(0o755)


def calls(log: Path) -> list:
    return [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []


@pytest.fixture
def serve(tmp_path):
    import canopy_daemon as cd

    servers = []

    def start(**kwargs):
        root = tmp_path / "root"
        (root / "repo").mkdir(parents=True, exist_ok=True)
        options = {"dry_run": True, "api_token": TOKEN, **kwargs}
        ctx = cd.CanopyDaemonContext(
            root_dir=root,
            web_dir=CANOPY / "web",
            state_dir=tmp_path / "state",
            steward_state_dir=tmp_path / "steward",
            home_dir=tmp_path / "home",
            enable_local_tts=False,
            silent=True,
            **options,
        )
        server = cd.CanopyThreadingHTTPServer(("127.0.0.1", 0), cd.make_handler_class(ctx))
        threading.Thread(target=server.serve_forever, daemon=True).start()
        servers.append(server)
        return ctx, server.server_port

    yield start
    for server in servers:
        server.shutdown()
        server.server_close()


def ask(port, method, path, body=None, *, token=TOKEN, **headers):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=20)
    sent = {k.replace("_", "-"): v for k, v in headers.items()}
    if token is not None:
        sent.setdefault("Authorization", b"Bearer " + token.encode())
    data = None
    if body is not None:
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        sent.setdefault("Content-Type", "application/json")
    conn.request(method, path, data, sent)
    resp = conn.getresponse()
    raw = resp.read()
    out = resp.status, dict(resp.getheaders()), raw
    conn.close()
    return out


def test_the_token_is_always_needed(serve):
    ctx, port = serve()
    assert ask(port, "GET", "/api/health")[0] == 200
    for token in (None, "", "wrong"):
        for method, path, body in (
            ("GET", "/api/health", None),
            ("GET", "/api/v1/state", None),
            ("GET", "/ws/v1/events", None),
            ("POST", "/api/v1/chat", {"prompt": "x"}),
            ("POST", "/api/steward/run-once", None),
            ("POST", "/api/chat/clear", None),
        ):
            assert ask(port, method, path, body, token=token)[0] == 401, (token, path)
    # The page's address is in histories and logs: no token is read from it.
    assert ask(port, "GET", "/api/health?token=wrong", token=None)[0] == 401
    assert ask(port, "GET", "/api/health?token=t0ken/%2B%3D", token=None)[0] == 401
    # The page itself has no secret in it.
    status, _, page = ask(port, "GET", "/", token=None)
    assert status == 200 and TOKEN.encode() not in page


def test_a_daemon_without_a_token_makes_one(serve):
    ctx, port = serve(api_token=None)
    assert len(ctx.api_token) >= 32
    assert ask(port, "GET", "/api/health", token=None)[0] == 401
    assert ask(port, "GET", "/api/health", token=ctx.api_token)[0] == 200


def test_a_token_no_header_can_carry_is_refused_at_start(monkeypatch, capsys):
    import canopy_daemon as cd

    monkeypatch.setenv("CANOPY_TOKEN", "t\u00f6ken")
    monkeypatch.setattr(sys, "argv", ["canopy_daemon.py", "--dry-run"])
    with pytest.raises(SystemExit) as stop:
        cd.main()
    assert stop.value.code == 2 and "ASCII" in capsys.readouterr().err


def test_another_site_is_refused_even_with_the_token(serve):
    _, port = serve(allowed_origins=["https://canopy.example"])
    own = f"http://127.0.0.1:{port}"
    for origin in (
        "https://evil.example",
        "null",
        "http://127.0.0.1:1",
        "http://localhost",
        own + ".evil.example",
    ):
        for method in ("GET", "POST", "OPTIONS"):
            status, headers, _ = ask(port, method, "/api/health", Origin=origin)
            assert status == 403 and "Access-Control-Allow-Origin" not in headers, (method, origin)
    for origin in (own, "https://canopy.example"):
        status, headers, _ = ask(port, "GET", "/api/health", Origin=origin)
        assert status == 200 and headers["Access-Control-Allow-Origin"] == origin
        assert ask(port, "OPTIONS", "/api/v1/chat", token=None, Origin=origin)[0] == 204


def test_a_strange_host_name_is_refused(serve):
    _, port = serve(allowed_origins=["https://canopy.example"])
    for host in (f"evil.example:{port}", "", "127.0.0.1.evil.example", "evil@example"):
        assert ask(port, "GET", "/api/health", Host=host)[0] == 403, host
        assert ask(port, "GET", "/", Host=host)[0] == 403, host
    for host in (f"localhost:{port}", "LOCALHOST", "[::1]:8096", "canopy.example"):
        assert ask(port, "GET", "/api/health", Host=host)[0] == 200, host
    with socket.create_connection(("127.0.0.1", port), timeout=5) as sock:
        sock.sendall(b"GET /api/health HTTP/1.0\r\n\r\n")
        assert b" 403 " in sock.recv(200)


def test_a_form_cannot_post_json(serve):
    _, port = serve()
    for ctype in ("text/plain", "application/x-www-form-urlencoded", "multipart/form-data"):
        assert ask(port, "POST", "/api/v1/chat", {"prompt": "x"}, Content_Type=ctype)[0] == 415
    ok = ask(
        port,
        "POST",
        "/api/v1/chat",
        {"prompt": "x"},
        Content_Type="application/json; charset=utf-8",
    )
    assert ok[0] == 200


def test_a_refused_body_is_not_read_as_the_next_request(serve):
    _, port = serve()
    inner = b"GET /api/health HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer x\r\n\r\n"
    with socket.create_connection(("127.0.0.1", port), timeout=5) as sock:
        sock.sendall(
            b"POST /api/v1/chat HTTP/1.1\r\nHost: localhost\r\nContent-Length: %d\r\n\r\n"
            % len(inner)
            + inner
        )
        got = b""
        try:
            while chunk := sock.recv(4096):
                got += chunk
        except ConnectionResetError:
            pass
    assert got.count(b"HTTP/1.1 ") == 1 and b" 401 " in got


def websocket(port, protocols=None, **headers):
    sent = {
        "Upgrade": "websocket",
        "Connection": "Upgrade",
        "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
    }
    if protocols:
        sent["Sec-WebSocket-Protocol"] = protocols
    lines = [f"Host: 127.0.0.1:{port}", *(f"{k}: {v}" for k, v in {**sent, **headers}.items())]
    with socket.create_connection(("127.0.0.1", port), timeout=5) as sock:
        sock.sendall(("GET /ws/v1/events HTTP/1.1\r\n" + "\r\n".join(lines) + "\r\n\r\n").encode())
        return sock.recv(1000).split(b"\r\n\r\n")[0].decode()


def test_the_websocket_takes_the_token_as_a_subprotocol(serve):
    _, port = serve()
    good = f"canopy.v1, canopy.token.{TOKEN.encode().hex()}"
    answer = websocket(port, good)
    assert " 101 " in answer and "Sec-WebSocket-Protocol: canopy.v1" in answer
    assert "canopy.token" not in answer
    for bad in (None, "canopy.v1", "canopy.v1, canopy.token.zz", "canopy.v1, canopy.token.00"):
        assert " 401 " in websocket(port, bad), bad
    assert " 403 " in websocket(port, good, Origin="https://evil.example")


def test_a_request_cannot_leave_demo_mode(serve, bin_dir, tmp_path, monkeypatch):
    monkeypatch.setenv("GEMINI_API_KEY", "k")
    log = tmp_path / "sprig.log"
    program(bin_dir, "sprig", log, '{"answer": "hi"}')
    _, port = serve()
    status, _, raw = ask(port, "POST", "/api/v1/dryrun", {"action": "toggle", "enabled": False})
    assert status == 409 and json.loads(raw)["error"]["code"] == "started_in_sandbox"
    assert ask(port, "POST", "/api/v1/dryrun", {"action": "toggle"})[0] == 409
    assert (
        ask(port, "POST", "/api/v1/chat", {"prompt": "x", "dry_run": False, "wire": "gemini"})[0]
        == 200
    )
    assert calls(log) == []


@pytest.mark.parametrize("mode", ["enforce", "audit"])
def test_a_live_turn_runs_under_the_daemons_warden(serve, bin_dir, tmp_path, monkeypatch, mode):
    monkeypatch.setenv("GEMINI_API_KEY", "k")
    log = tmp_path / "sprig.log"
    program(bin_dir, "sprig", log, '{"answer": "hi"}')
    (tmp_path / "outside").mkdir()
    ctx, port = serve(dry_run=False, **({} if mode == "enforce" else {"warden_mode": mode}))
    # Demo mode on and off again leaves the warden as it was started.
    assert ask(port, "POST", "/api/v1/dryrun", {"action": "toggle", "enabled": True})[0] == 200
    assert ask(port, "POST", "/api/v1/dryrun", {"action": "toggle", "enabled": False})[0] == 200
    root = str(tmp_path / "root")
    for repo, folder in (
        ("repo", root + "/repo"),
        ("../outside", root),
        (str(tmp_path / "outside"), root),
    ):
        log.unlink(missing_ok=True)
        status, _, raw = ask(
            port, "POST", "/api/v1/chat", {"prompt": "--warden=off", "repo": repo, "warden": "off"}
        )
        assert status == 200, raw
        [[cwd, argv]] = calls(log)
        assert cwd == folder
        assert argv[argv.index("--warden") + 1] == mode
        assert argv[-2:] == ["--", "--warden=off"]
        assert "--hooks-config" not in argv


def test_the_older_chat_route_keeps_the_warden_and_the_root(serve, bin_dir, tmp_path):
    log = tmp_path / "sprig.log"
    program(bin_dir, "sprig", log, "hi")
    _, port = serve(dry_run=False)
    turn = {"target_type": "repo", "message": "x", "harness": "sprig", "include_pando_view": False}
    for asked in (
        {"warden": "off"},
        {"warden": False},
        {"warden_mode": "audit"},
        {"warden": "nonsense"},
        {},
    ):
        log.unlink(missing_ok=True)
        status, _, raw = ask(port, "POST", "/api/chat", {**turn, **asked})
        assert status == 200, raw
        [[_, argv]] = calls(log)
        assert "-warden=enforce" in argv, asked
    log.unlink()
    for extra in ({}, {"async": True}):
        for path in (str(tmp_path), "/", str(tmp_path / "root" / ".."), "~"):
            assert ask(port, "POST", "/api/chat", {**turn, **extra, "repo_path": path})[0] == 400, (
                path
            )
    assert calls(log) == []


def test_a_harness_the_warden_cannot_hold_does_not_run(bin_dir, tmp_path):
    from canopy_core.harnesses import run_stateless_turn

    log = tmp_path / "ran.log"
    for name in ("codex", "claude"):
        program(bin_dir, name, log, "hi")
    # There is no daisugi on this PATH, so claude gets no warden settings.
    for name in ("codex", "claude"):
        ok, why, receipt = run_stateless_turn("x", harness=name, include_pando_view=False)
        assert not ok and receipt["error"] == "warden_not_enforced", why
    assert calls(log) == []
    ok, _, _ = run_stateless_turn(
        "x", harness="codex", warden_mode="audit", include_pando_view=False
    )
    assert ok and len(calls(log)) == 1


def test_a_request_may_only_be_stricter():
    from canopy_core.harnesses import request_warden_mode

    for configured, body, want in (
        ("enforce", {"warden": "off"}, "enforce"),
        ("audit", {"warden": "off"}, "audit"),
        ("audit", {"warden": "enforce"}, "enforce"),
        ("off", {"warden_mode": "audit"}, "audit"),
        ("off", {"warden": True}, "enforce"),
        ("off", {}, "off"),
        ("nonsense", {}, "enforce"),
        (None, {}, "enforce"),
    ):
        assert request_warden_mode(body, configured) == want, (configured, body)


@pytest.mark.parametrize("started", ["demo", "live"])
def test_demo_mode_starts_no_program(serve, bin_dir, tmp_path, monkeypatch, started):
    monkeypatch.setenv("GEMINI_API_KEY", "k")
    log = tmp_path / "ran.log"
    for name in ("sprig", "daisugi", "claude", "bridge"):
        program(bin_dir, name, log, "hi")
    ctx, port = serve(dry_run=started == "demo")
    if started == "live":
        assert ask(port, "POST", "/api/v1/dryrun", {"action": "toggle", "enabled": True})[0] == 200
    turn = {"target_type": "repo", "message": "x", "harness": "sprig", "dry_run": False}
    for chat_cmd in (None, str(bin_dir / "bridge")):
        ctx.chat_cmd = chat_cmd
        for path, body in (
            ("/api/chat", turn),
            ("/api/chat", {**turn, "async": True}),
            ("/api/chat", {**turn, "harness": "steward"}),
            ("/api/steward/send", {"project_id": "p", "message": "x"}),
            ("/api/steward/run-once", None),
            ("/api/a/route/nobody/listed", {}),
        ):
            status, _, raw = ask(port, "POST", path, body)
            assert status == 409 and json.loads(raw)["error"]["code"] == "demo_mode", path
    assert (
        ask(port, "POST", "/api/v1/chat", {"prompt": "x", "dry_run": False, "wire": "gemini"})[0]
        == 200
    )
    assert ask(port, "POST", "/api/focus", {"repo_id": "r"})[0] == 200
    assert calls(log) == []


@pytest.mark.parametrize("bridge", [False, True])
def test_a_turn_with_no_folder_runs_in_the_root(serve, bin_dir, tmp_path, monkeypatch, bridge):
    import canopy_core.voice_chat as voice_chat

    log = tmp_path / "ran.log"
    program(bin_dir, "sprig", log, "hi")
    outside = tmp_path / "outside"
    outside.mkdir()
    monkeypatch.chdir(outside)
    _, port = serve(dry_run=False, chat_cmd=str(bin_dir / "sprig") if bridge else None)
    root = tmp_path / "root"
    turn = {"target_type": "repo", "message": "x", "harness": "sprig", "include_pando_view": False}

    def folder(want_status=200, **extra):
        log.unlink(missing_ok=True)
        status, _, raw = ask(port, "POST", "/api/chat", {**turn, **extra})
        assert status == want_status, raw
        return [cwd for cwd, _ in calls(log)]

    assert folder() == [str(root)]
    assert folder(repo_path=str(root / "repo")) == [str(root / "repo")]
    assert folder(400, repo_path=str(root / "no-such-folder")) == []

    # A lead's own workspace is checked too. Named, it must be in the root;
    # only guessed, it does not move the turn.
    lead = {"id": "lead", "name": "Lead", "workspace": str(outside)}
    monkeypatch.setattr(voice_chat, "resolve_stateless_lead", lambda *a, **k: lead)
    assert folder(400, lead_id="lead") == []
    assert folder() == [str(root)]
    lead["workspace"] = str(root / "repo")
    assert folder(lead_id="lead") == [str(root / "repo")]


def test_a_v1_turn_never_follows_a_scanned_repo_out_of_the_root(tmp_path):
    from canopy_core.v1_engine import CanopyV1Engine

    root, outside = tmp_path / "root", tmp_path / "outside"
    root.mkdir()
    outside.mkdir()
    (root / "link").symlink_to(outside)
    engine = CanopyV1Engine(root_dir=root, dry_run=False)
    engine._live_repos_unlocked = lambda: [{"id": "far", "path": str(outside)}]
    for repo in ("link", "far", "..", "unknown"):
        assert engine._resolve_repo_cwd(repo) == root, repo


def test_demo_mode_answers_no_route_that_starts_a_program():
    """Demo mode starts no program. The voice routes start the local voice
    worker, so demo mode refuses them, under both names."""
    import canopy_daemon as cd

    for route in (
        "/api/voice/tts",
        "/api/voice/tts/stream",
        "/api/voice/tts/unload",
        "/api/voice/transcribe",
        "/api/voice/partial",
        "/api/v1/voice/tts",
        "/api/v1/voice/tts/stream",
        "/api/v1/voice/transcribe",
    ):
        assert not cd._demo_answers(route), route
    assert cd._demo_answers("/api/v1/chat")
