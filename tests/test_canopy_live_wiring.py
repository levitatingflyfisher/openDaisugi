"""Canopy in live mode: the Pando store, the import, the repo scan and the swarm workers."""

from __future__ import annotations

import http.client
import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parents[1]
CANOPY = REPO_ROOT / "isometric-canopy"
REAL_SPRIG = REPO_ROOT / "harness" / "sprig" / "build" / "sprig"
REAL_DAISUGI = REPO_ROOT / "clients" / "go" / "daisugi"
TOKEN = "canopy-live-wiring-token-01"


@pytest.fixture(autouse=True)
def isolated_env(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    monkeypatch.syspath_prepend(str(CANOPY))
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    monkeypatch.setenv("XDG_DATA_HOME", str(tmp_path / "xdg-data"))
    for key in (
        "DAISUGI_SWARM_DIR",
        "DAISUGI_SWARM_WORKER",
        "CANOPY_TOKEN",
        "GEMINI_API_KEY",
        "GOOGLE_API_KEY",
        "ANTHROPIC_API_KEY",
        "OPENAI_API_KEY",
        "OPENAI_BASE_URL",
        "GEMINI_BASE_URL",
        "ANTHROPIC_BASE_URL",
        "OPENDAISUGI_HOME",
        "CANOPY_PANDO_DIR",
        "CANOPY_DAISUGI_BIN",
        "CANOPY_SPRIG_BIN",
    ):
        monkeypatch.delenv(key, raising=False)


def _write_exe(folder: Path, name: str, script_body: str) -> Path:
    folder.mkdir(parents=True, exist_ok=True)
    path = folder / name
    path.write_text(f"#!{sys.executable}\n{script_body}", encoding="utf-8")
    path.chmod(0o755)
    return path


@pytest.fixture
def serve_live(tmp_path: Path):
    import canopy_daemon as cd

    servers: list[tuple[cd.CanopyDaemonContext, cd.CanopyThreadingHTTPServer]] = []

    def start(**kwargs):
        root = Path(kwargs.pop("root_dir", tmp_path / "workspace"))
        root.mkdir(parents=True, exist_ok=True)
        options = {
            "dry_run": False,
            "api_token": TOKEN,
            "pando_dir": tmp_path / "pando-data",
            **kwargs,
        }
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
        servers.append((ctx, server))
        return ctx, server.server_port

    yield start
    for ctx, server in servers:
        ctx.stop_background_warmer()
        server.shutdown()
        server.server_close()


def _req(port: int, method: str, path: str, body: dict | None = None) -> tuple[int, dict]:
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=20)
    headers = {"Authorization": f"Bearer {TOKEN}", "Accept": "application/json"}
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    conn.request(method, path, data, headers)
    resp = conn.getresponse()
    raw = resp.read()
    conn.close()
    return resp.status, json.loads(raw.decode("utf-8"))


def _poll_until(predicate, *, timeout: float = 10.0, interval: float = 0.08):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        last = predicate()
        if last:
            return last
        time.sleep(interval)
    return last


def _init_git_repo(
    repo_dir: Path, *, branch: str = "feature/live-test", dirty: bool = False
) -> None:
    repo_dir.mkdir(parents=True, exist_ok=True)
    subprocess.run(["git", "init", "-q", "-b", branch, str(repo_dir)], check=True)
    subprocess.run(
        ["git", "-C", str(repo_dir), "config", "user.email", "test@example.com"], check=True
    )
    subprocess.run(["git", "-C", str(repo_dir), "config", "user.name", "Test User"], check=True)
    (repo_dir / "README.md").write_text("# Sample Repo\n", encoding="utf-8")
    subprocess.run(["git", "-C", str(repo_dir), "add", "README.md"], check=True)
    subprocess.run(["git", "-C", str(repo_dir), "commit", "-q", "-m", "initial"], check=True)
    if dirty:
        (repo_dir / "README.md").write_text("# Sample Repo\nmodified\n", encoding="utf-8")


# ---------------------------------------------------------------------------
# 1. Real Live Pando Store, Willow Rooms, Honest Empty State, and Git Repos
# ---------------------------------------------------------------------------


def test_live_mode_uninitialized_pando_never_serves_fake_demo_nodes(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    empty_bin = tmp_path / "empty-bin"
    empty_bin.mkdir()
    monkeypatch.setenv("PATH", str(empty_bin))

    _, port = serve_live(pando_dir=tmp_path / "fresh-pando")
    status, state = _req(port, "GET", "/api/v1/state")
    assert status == 200
    assert state["dry_run"] is False
    assert state["mode"] == "live"

    pando = state["pando"]
    assert pando["initialized"] is False
    assert pando["status"] == "uninitialized"
    assert pando["provenance"] == "unknown"
    assert pando["nodes"] == 0
    assert pando["tree"] == []
    assert pando["branches"] == []
    assert pando["root_hash"] == ""

    # Confirm zero demo leakage in live mode
    assert "kyoto-floor" not in pando["branches"]
    assert "sprig-wire" not in pando["branches"]
    assert all(r["id"] != "#family" for r in state["rooms"])
    assert state["router"]["compiled_pathways"] == 0


def test_live_mode_reads_real_pando_store_willow_rooms_and_git_repos(
    serve_live, tmp_path: Path
) -> None:
    ws = tmp_path / "workspace"
    _init_git_repo(ws / "alpha-service", branch="main", dirty=False)
    _init_git_repo(ws / "beta-engine", branch="dev/wiring", dirty=True)

    pando_root = tmp_path / "real-pando"
    store_dir = pando_root / "pando" / "work"
    (store_dir / "main").mkdir(parents=True)
    (store_dir / "tree").mkdir(parents=True)
    (store_dir / "main" / "2026-12-01.jsonl").write_text(
        json.dumps({"i": 0, "kind": "user", "text": "Verify Pando store reader"})
        + "\n"
        + json.dumps({"i": 1, "kind": "assistant", "text": "Confirmed real on-disk JSONL leaves"})
        + "\n",
        encoding="utf-8",
    )
    (store_dir / "tree" / "2026-12-01.jsonl").write_text(
        json.dumps({"l": 0, "i": 0, "text": "L0 summary: Verify Pando store reader"})
        + "\n"
        + json.dumps({"l": 1, "i": 0, "text": "L1 summary: Pando live store verified"})
        + "\n",
        encoding="utf-8",
    )
    (store_dir / "view.json").write_text(
        json.dumps({"count": 2, "lines": [[1, 0]]}), encoding="utf-8"
    )

    # Add a real Willow room on disk
    room_dir = pando_root / "rooms" / "team-sync"
    (room_dir / "events").mkdir(parents=True)
    (room_dir / "room.json").write_text(
        json.dumps({"room_id": "team-sync", "created_ms": 1765890000000}),
        encoding="utf-8",
    )
    (room_dir / "events" / "ev001.json").write_text(
        json.dumps(
            {
                "event_id": "ev001",
                "author": "alice",
                "hlc_ms": 1765890100000,
                "payload": {
                    "summary": "Willow room sync check passed",
                    "text": "Verified real Willow event ingestion from local room store.",
                },
            }
        ),
        encoding="utf-8",
    )

    _, port = serve_live(root_dir=ws, pando_dir=pando_root)
    status, state = _req(port, "GET", "/api/v1/state")
    assert status == 200

    # Real Pando store + Willow room nodes
    pando = state["pando"]
    assert pando["initialized"] is True
    assert pando["status"] == "ready"
    assert pando["provenance"] == "pando-store"
    assert pando["nodes"] >= 3
    assert pando["root_hash"] != ""
    assert "root" in pando["branches"]
    paths = [n["path"] for n in pando["tree"]]
    assert "/pando/work/root" in paths
    assert "/rooms/team-sync" in paths
    assert any(r["id"] == "#team-sync" and r["event_count"] == 1 for r in state["rooms"])

    # Real Willow event surfaced in stream
    st_code, stream = _req(port, "GET", "/api/v1/stream?room=%23team-sync")
    assert st_code == 200
    assert any("Willow room sync check passed" in it["title"] for it in stream["items"])

    # Real git repos scanned cleanly with branch, dirty flag, and provenance
    repos_by_id = {r["id"]: r for r in state["repos"]}
    assert "alpha-service" in repos_by_id
    assert "beta-engine" in repos_by_id
    assert repos_by_id["alpha-service"]["branch"] == "main"
    assert repos_by_id["alpha-service"]["dirty"] is False
    assert repos_by_id["alpha-service"]["provenance"] == "git"
    assert repos_by_id["alpha-service"]["status"] == "idle"
    assert repos_by_id["beta-engine"]["branch"] == "dev/wiring"
    assert repos_by_id["beta-engine"]["dirty"] is True
    assert repos_by_id["beta-engine"]["provenance"] == "git"
    assert repos_by_id["beta-engine"]["status"] == "working"


# ---------------------------------------------------------------------------
# 2. POST /api/v1/pando/import, through daisugi pando import
# ---------------------------------------------------------------------------


def _fake_daisugi(tmp_path: Path, out: str, code: int = 0) -> tuple[Path, Path]:
    """A daisugi that records its words and the pieces file, then says ``out``."""
    log = tmp_path / "daisugi-calls.jsonl"
    exe = _write_exe(
        tmp_path / "fake-bin",
        "daisugi",
        f"""
import json, sys
args = sys.argv[1:]
pieces = open(args[args.index("--pieces") + 1]).read() if "--pieces" in args else ""
open({str(log)!r}, "a").write(json.dumps({{"argv": args, "pieces": pieces}}) + "\\n")
(sys.stderr if {code} else sys.stdout).write({out!r})
sys.exit({code})
""",
    )
    return exe, log


def _tree(root: Path) -> dict[str, bytes]:
    return {
        str(p.relative_to(root)): p.read_bytes() for p in sorted(root.rglob("*")) if p.is_file()
    }


def _import(port: int, **body) -> tuple[int, dict]:
    return _req(port, "POST", "/api/v1/pando/import", body)


def test_an_import_goes_through_daisugi_pando(serve_live, tmp_path: Path) -> None:
    exe, log = _fake_daisugi(
        tmp_path, "pieces: 3 (new: 2), 2026-12-01 to 2026-12-01\nlogged: 2 messages in store work\n"
    )
    ws = tmp_path / "workspace"
    ws.mkdir()
    (ws / "chat.jsonl").write_text(
        json.dumps({"role": "user", "text": "One", "ts": "2026-12-01T00:00:00Z"})
        + "\n"
        + json.dumps(
            {
                "type": "user",
                "message": {"role": "user", "content": [{"type": "text", "text": "Two"}]},
            }
        )
        + "\n"
    )
    data = tmp_path / "data"
    _, port = serve_live(daisugi_bin=str(exe), pando_dir=data)
    code, res = _import(port, **{"from": "jsonl", "dir": "chat.jsonl", "branch": "notes"})
    assert code == 200, res
    assert (res["imported"], res["skipped"]) == (2, 1)
    call = json.loads(log.read_text())
    argv = call["argv"]
    assert argv[:6] == ["pando", "--data-dir", str(data), "--store", "work", "import"]
    assert argv[6] == "--pieces" and argv[8:] == ["--json", "--branch", "notes"]
    assert not Path(argv[7]).exists()
    pieces = [json.loads(line) for line in call["pieces"].splitlines()]
    assert [(p["kind"], p["text"], p["session"]) for p in pieces] == [
        ("user", "One", "chat.jsonl"),
        ("user", "Two", "chat.jsonl"),
    ]
    code, _ = _import(port, **{"from": "claude", "dir": "."})
    assert code == 200
    argv = json.loads(log.read_text().splitlines()[1])["argv"]
    assert argv[6:9] == ["--from", "claude", "--dir"]
    # The importer gets a private copy, under the folder's own name.
    assert Path(argv[9]).name == ws.name and not Path(argv[9]).is_relative_to(ws)
    assert not Path(argv[9]).exists()


def test_an_import_that_fails_leaves_the_store_alone_and_says_so(
    serve_live, tmp_path: Path, monkeypatch
) -> None:
    data = tmp_path / "data"
    store = data / "pando" / "work"
    (store / "main").mkdir(parents=True)
    (store / "main" / "2026-12-01.jsonl").write_text('{"id":0,"text":"kept"}\n')
    (store / "view.json").write_text(
        json.dumps({"count": 300, "lines": [[0, i] for i in range(300)]})
    )
    before = _tree(data)
    line = {"content": '{"role":"user","text":"new"}'}

    exe, _ = _fake_daisugi(tmp_path, "another program holds the store: nothing was logged", code=1)
    _, port = serve_live(daisugi_bin=str(exe), pando_dir=data)
    code, res = _import(port, **line)
    assert (code, res["error"]["code"]) == (502, "pando_import_failed")
    assert "holds the store" in res["error"]["message"]
    assert _tree(data) == before

    monkeypatch.setenv("PATH", str(tmp_path / "no-bin"))
    _, port = serve_live(pando_dir=data)
    code, res = _import(port, **line)
    assert (code, res["error"]["code"]) == (503, "pando_unavailable")
    assert _tree(data) == before


def test_an_import_reads_only_inside_the_workspace(serve_live, tmp_path: Path) -> None:
    exe, log = _fake_daisugi(tmp_path, "logged: 1 message\n")
    ws = tmp_path / "workspace"
    ws.mkdir()
    outside = tmp_path / "home" / "chats"
    outside.mkdir(parents=True)
    (outside / "a.jsonl").write_text('{"role":"user","text":"private"}\n')
    (ws / "link").symlink_to(outside)
    (ws / "held").mkdir()
    (ws / "held" / "a.jsonl").symlink_to(outside / "a.jsonl")
    _, port = serve_live(daisugi_bin=str(exe))
    for source in ("jsonl", "claude"):
        for path in (str(outside), "~/chats", "../home/chats", "link", "none", "/"):
            code, res = _import(port, **{"from": source, "dir": path})
            assert (code, res["error"]["code"]) == (400, "path_outside_root"), (source, path)
    (ws / "held" / "sub").symlink_to(outside)
    for source in ("jsonl", "claude"):
        code, res = _import(port, **{"from": source, "dir": "held"})
        assert (code, res["error"]["code"]) == (400, "empty_import"), source
    assert not log.exists()


def test_a_path_that_turns_into_a_link_is_not_followed(tmp_path: Path) -> None:
    from canopy_core.hygiene import read_jsonl_in_root

    root, outside = tmp_path / "root", tmp_path / "outside"
    for base in (root / "a" / "b", outside / "b"):
        base.mkdir(parents=True)
        (base / "c.jsonl").write_text(base.parts[-2])
    (root / "a" / "b" / "deep" / "er").mkdir(parents=True)
    (root / "a" / "b" / "deep" / "er" / "d.jsonl").write_text("deep")
    os.mkfifo(root / "a" / "b" / "pipe.jsonl")

    def names(target: Path, depth: int = 9) -> list[str]:
        return [str(p) for p, _ in read_jsonl_in_root(root, target, max_depth=depth, max_bytes=99)]

    assert names(root / "a" / "b") == ["c.jsonl", "deep/er/d.jsonl"]
    assert names(root / "a" / "b", 1) == ["c.jsonl"]
    assert names(root / "a" / "b" / "c.jsonl") == ["c.jsonl"]
    with pytest.raises(OSError, match="too large"):
        read_jsonl_in_root(root, root / "a", max_depth=9, max_bytes=3)
    # The checked folder is swapped for a link before the read.
    (root / "a").rename(root / "was-a")
    (root / "a").symlink_to(outside)
    for target in (root / "a", root / "a" / "b", root / "a" / "b" / "c.jsonl"):
        with pytest.raises(OSError):
            read_jsonl_in_root(root, target, max_depth=9, max_bytes=99)
    assert names(root) == ["was-a/b/c.jsonl", "was-a/b/deep/er/d.jsonl"]


@pytest.mark.skipif(not REAL_DAISUGI.is_file(), reason="daisugi is not built at clients/go/daisugi")
def test_the_real_daisugi_takes_the_import_once(serve_live, tmp_path: Path) -> None:
    data = tmp_path / "data"
    _, port = serve_live(daisugi_bin=str(REAL_DAISUGI), pando_dir=data)
    body = {
        "lines": [
            {"role": w, "text": f"{w} words", "ts": "2026-12-01T00:00:00Z"}
            for w in ("user", "assistant")
        ]
    }
    code, res = _import(port, **body)
    assert code == 200, res
    assert (res["imported"], res["skipped"], res["nodes"]) == (2, 0, 2)
    code, res = _import(port, **body)
    assert code == 200, res
    assert (res["imported"], res["skipped"], res["nodes"]) == (0, 2, 2)
    for file in (data / "pando" / "work" / "main").iterdir():
        assert file.stat().st_mode & 0o077 == 0
    code, res = _import(port, **body, branch="notes")
    assert code == 200, res
    assert "notes" in res["pando"]["branches"]
    chats = tmp_path / "workspace" / "chats" / "proj"
    chats.mkdir(parents=True)
    (chats / "s1.jsonl").write_text(
        json.dumps(
            {
                "type": "user",
                "uuid": "u1",
                "sessionId": "s1",
                "timestamp": "2026-12-01T00:00:01Z",
                "message": {"role": "user", "content": "a chat in a folder"},
            }
        )
        + "\n"
    )
    for want in (1, 0):
        code, res = _import(port, **{"from": "claude", "dir": "chats"})
        assert (code, res.get("imported")) == (200, want), res


def test_pando_import_blocked_in_demo_mode(serve_live, tmp_path: Path) -> None:
    _, port = serve_live(dry_run=True)
    code, res = _req(
        port, "POST", "/api/v1/pando/import", {"from": "jsonl", "content": '{"text": "nope"}\n'}
    )
    assert code == 409
    assert res["error"]["code"] == "demo_mode"


def test_pando_import_skips_python_venv_daisugi_wrapper_and_uses_real_binary(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    venv_bin = tmp_path / "venv" / "bin"
    _write_exe(
        venv_bin,
        "daisugi",
        "import sys\nfrom opendaisugi.cli_entry import main\nsys.exit(2)\n",
    )
    local_bin = tmp_path / "home" / ".local" / "bin"
    log = tmp_path / "go-daisugi-calls.jsonl"
    _write_exe(
        local_bin,
        "daisugi",
        f"""
import json, sys
open({str(log)!r}, "a").write(json.dumps(sys.argv[1:]) + "\\n")
sys.stdout.write("logged: 1 message in store work\\n")
""",
    )
    # .venv/bin shadows ~/.local/bin on PATH (exact bug seen under uv run / activated venvs).
    monkeypatch.setenv("PATH", f"{venv_bin}{os.pathsep}{local_bin}")
    data = tmp_path / "data"
    _, port = serve_live(pando_dir=data)
    code, res = _import(port, content='{"role":"user","text":"hello"}\n')
    assert code == 200, res
    assert res["imported"] == 1
    argv = json.loads(log.read_text().strip())
    assert argv[:6] == ["pando", "--data-dir", str(data), "--store", "work", "import"]

    # Standalone pando binary fallback when only the Python daisugi wrapper is present.
    pando_bin_dir = tmp_path / "pando-bin"
    pando_log = tmp_path / "standalone-pando-calls.jsonl"
    _write_exe(
        pando_bin_dir,
        "pando",
        f"""
import json, sys
open({str(pando_log)!r}, "a").write(json.dumps(sys.argv[1:]) + "\\n")
sys.stdout.write("logged: 1 message in store work\\n")
""",
    )
    (local_bin / "daisugi").unlink()
    monkeypatch.setenv("PATH", f"{venv_bin}{os.pathsep}{pando_bin_dir}")
    _, port2 = serve_live(pando_dir=data)
    code2, res2 = _import(port2, content='{"role":"user","text":"hello standalone"}\n')
    assert code2 == 200, res2
    pando_argv = json.loads(pando_log.read_text().strip())
    assert pando_argv[:5] == ["--data-dir", str(data), "--store", "work", "import"]

    # When ONLY the Python wrapper exists (no Go daisugi and no pando), fail with 503 pando_unavailable.
    monkeypatch.setenv("PATH", str(venv_bin))
    _, port3 = serve_live(pando_dir=data)
    code3, res3 = _import(port3, content='{"role":"user","text":"no binary"}\n')
    assert (code3, res3["error"]["code"]) == (503, "pando_unavailable")


# ---------------------------------------------------------------------------
# 3. Real Live Multi-Wire Swarm Spawner (Fail-Closed & Recovery)
# ---------------------------------------------------------------------------


def test_live_swarm_spawns_real_sprig_gemini_dryrun_and_captures_stream(
    serve_live, tmp_path: Path
) -> None:
    if not (REAL_SPRIG.is_file() and os.access(REAL_SPRIG, os.X_OK)):
        pytest.skip("real sprig binary not built at harness/sprig/build/sprig")

    ws = tmp_path / "workspace"
    (ws / "openDaisugi").mkdir(parents=True)
    _, port = serve_live(
        root_dir=ws,
        sprig_bin=str(REAL_SPRIG),
        warden_mode="off",
        pando_dir=tmp_path / "swarm-pando",
    )

    code, res = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "spawn",
            "name": "neon-worker",
            "wire": "gemini",
            "model": "gemini-4-neon",
            "repo": "openDaisugi",
            "brief": "check live canopy swarm capture",
            "sprig_dry_run": True,
        },
    )
    assert code == 200, res
    assert res["ok"] is True
    assert res["worker"]["wire"] == "gemini"
    assert res["worker"]["model"] == "gemini-4-neon"
    assert isinstance(res["worker"]["pid"], int)

    def _worker_done():
        _, sw = _req(port, "GET", "/api/v1/swarm")
        wk = next((w for w in sw["workers"] if w["name"] == "neon-worker"), None)
        return wk if wk and wk["state"] == "done" else None

    done_worker = _poll_until(_worker_done, timeout=12.0)
    assert done_worker is not None, "real sprig worker did not complete"
    assert done_worker["exit_code"] == 0
    assert done_worker["error_code"] is None

    _, stream = _req(port, "GET", "/api/v1/stream?room=%23swarm")
    assert any(
        it["author"] == "swarm:neon-worker"
        and "[dry-run]" in it["body"]
        and "check live canopy swarm capture" in it["body"]
        for it in stream["items"]
    )


def test_live_swarm_mock_sprig_scrubs_env_and_passes_warden_flags(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "gem-secret-key")
    monkeypatch.setenv("ANTHROPIC_API_KEY", "anth-other-secret")
    monkeypatch.setenv("OPENAI_API_KEY", "oai-other-secret")
    monkeypatch.setenv("CANOPY_TOKEN", "daemon-secret-token")

    capture = tmp_path / "sprig-capture.json"
    mock_sprig = _write_exe(
        tmp_path / "bin",
        "sprig",
        f"""
import json, os, pathlib, sys
pathlib.Path({str(capture)!r}).write_text(json.dumps({{
    "argv": sys.argv[1:],
    "env": {{
        "GEMINI_API_KEY": os.environ.get("GEMINI_API_KEY"),
        "ANTHROPIC_API_KEY": os.environ.get("ANTHROPIC_API_KEY"),
        "OPENAI_API_KEY": os.environ.get("OPENAI_API_KEY"),
        "CANOPY_TOKEN": os.environ.get("CANOPY_TOKEN"),
    }}
}}))
print(json.dumps({{
    "answer": "Verified live mock sprig output on gemini wire.",
    "warden": {{"verdict": "allow", "checks": 1, "denies": 0}},
    "usage": {{"input_tokens": 120, "output_tokens": 30, "cache_read_input_tokens": 80}}
}}))
""",
    )
    ws = tmp_path / "workspace"
    (ws / "repo-a").mkdir(parents=True)
    _, port = serve_live(root_dir=ws, sprig_bin=str(mock_sprig), warden_mode="enforce")

    code, res = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "spawn",
            "name": "env-checker",
            "wire": "gemini",
            "model": "gemini-4-neon",
            "repo": "repo-a",
            "brief": "audit scrubbed env",
            "pando_store": "work",
        },
    )
    assert code == 200, res

    done_w = _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "env-checker" and w["state"] == "done"
            ),
            None,
        ),
        timeout=8.0,
    )
    assert done_w is not None
    cap = json.loads(capture.read_text(encoding="utf-8"))
    assert "--wire" in cap["argv"] and cap["argv"][cap["argv"].index("--wire") + 1] == "gemini"
    assert "--warden" in cap["argv"] and cap["argv"][cap["argv"].index("--warden") + 1] == "enforce"
    assert (
        "--pando-store" in cap["argv"]
        and cap["argv"][cap["argv"].index("--pando-store") + 1] == "work"
    )
    assert "--skill-dir" in cap["argv"]
    # Scrubbed env: only Gemini key kept; Anthropic, OpenAI, and CANOPY_TOKEN scrubbed
    assert cap["env"]["GEMINI_API_KEY"] == "gem-secret-key"
    assert cap["env"]["ANTHROPIC_API_KEY"] is None
    assert cap["env"]["OPENAI_API_KEY"] is None
    assert cap["env"]["CANOPY_TOKEN"] is None


def test_live_swarm_swap_to_anthropic_and_openai_without_keys_fails_closed_loudly_and_recovers(
    serve_live, tmp_path: Path
) -> None:
    mock_sprig = _write_exe(
        tmp_path / "bin",
        "sprig",
        """
import json, sys
wire = sys.argv[sys.argv.index("--wire") + 1] if "--wire" in sys.argv else "unknown"
model = sys.argv[sys.argv.index("--model") + 1] if "--model" in sys.argv else "unknown"
print(json.dumps({"answer": f"Recovered cleanly on {wire}/{model}", "warden": {"verdict": "allow"}}))
""",
    )
    _, port = serve_live(sprig_bin=str(mock_sprig), warden_mode="enforce")

    # 1. Start healthy worker on gemini (--dry-run)
    code, res = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "spawn",
            "name": "swap-worker",
            "wire": "gemini",
            "model": "gemini-4-neon",
            "brief": "test wire swap resilience",
            "sprig_dry_run": True,
        },
    )
    assert code == 200, res
    assert _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "swap-worker" and w["state"] == "done"
            ),
            None,
        )
    )

    # 2. Swap to anthropic WITHOUT ANTHROPIC_API_KEY -> MUST fail closed loudly!
    code_a, res_a = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "switch_wire",
            "name": "swap-worker",
            "wire": "anthropic",
            "model": "claude-sonnet",
        },
    )
    assert code_a == 503
    assert res_a["ok"] is False
    assert res_a["error"]["code"] == "missing_api_key"
    assert "ANTHROPIC_API_KEY" in res_a["error"]["message"]
    assert res_a["worker"]["state"] == "error"
    assert res_a["worker"]["error_code"] == "missing_api_key"
    assert res_a["item"]["priority"] == "P0"
    assert "missing_api_key" in res_a["item"]["title"]

    # 3. Swap to openai (Codex) WITHOUT OPENAI_API_KEY and WITHOUT base_url -> MUST fail closed loudly!
    code_o, res_o = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "switch_wire",
            "name": "swap-worker",
            "wire": "openai",
            "model": "gpt-5-codex",
        },
    )
    assert code_o == 503
    assert res_o["ok"] is False
    assert res_o["error"]["code"] == "missing_api_key"
    assert "OPENAI_API_KEY" in res_o["error"]["message"]
    assert res_o["worker"]["state"] == "error"
    assert res_o["item"]["priority"] == "P0"

    # Confirm P0 alerts are present in unified stream
    _, stream_p0 = _req(port, "GET", "/api/v1/stream?priority=P0")
    p0_titles = [it["title"] for it in stream_p0["items"]]
    assert any("anthropic" in t and "missing_api_key" in t for t in p0_titles)
    assert any("openai" in t and "missing_api_key" in t for t in p0_titles)

    # 4. Recover cleanly with switch_wire to local Ollama (openai + base_url)
    code_rec, res_rec = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {
            "action": "switch_wire",
            "name": "swap-worker",
            "wire": "openai",
            "model": "gemma4:e4b",
            "base_url": "http://127.0.0.1:11434/v1",
        },
    )
    assert code_rec == 200, res_rec
    assert res_rec["ok"] is True
    assert res_rec["worker"]["wire"] == "openai"
    assert res_rec["worker"]["error_code"] is None

    recovered = _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "swap-worker" and w["state"] == "done"
            ),
            None,
        ),
        timeout=8.0,
    )
    assert recovered is not None
    assert recovered["exit_code"] == 0
    _, stream_all = _req(port, "GET", "/api/v1/stream?room=%23swarm")
    assert any("Recovered cleanly on openai/gemma4:e4b" in it["body"] for it in stream_all["items"])


def test_live_swarm_warden_denied_exit3_and_quota_exceeded_emit_p0(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "test-key")
    mock_sprig = _write_exe(
        tmp_path / "bin",
        "sprig",
        """
import sys
prompt = sys.argv[-1]
if "DENY" in prompt:
    sys.stderr.write("warden denied write outside workspace\\n")
    sys.exit(3)
if "QUOTA" in prompt:
    sys.stderr.write("HTTP 429 RESOURCE_EXHAUSTED: quota exceeded\\n")
    sys.exit(1)
print('{"answer":"ok"}')
""",
    )
    _, port = serve_live(sprig_bin=str(mock_sprig))

    # Exit code 3 -> state: "denied" + warden_denied + P0
    code1, _ = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {"action": "spawn", "name": "warden-hit", "wire": "gemini", "brief": "DENY test"},
    )
    assert code1 == 200
    denied_w = _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "warden-hit" and w["state"] == "denied"
            ),
            None,
        ),
        timeout=8.0,
    )
    assert denied_w is not None
    assert denied_w["error_code"] == "warden_denied"
    assert denied_w["exit_code"] == 3

    # Quota error -> state: "error" + quota_exceeded + P0
    code2, _ = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {"action": "spawn", "name": "quota-hit", "wire": "gemini", "brief": "QUOTA test"},
    )
    assert code2 == 200
    quota_w = _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "quota-hit" and w["state"] == "error"
            ),
            None,
        ),
        timeout=8.0,
    )
    assert quota_w is not None
    assert quota_w["error_code"] == "quota_exceeded"

    _, stream_p0 = _req(port, "GET", "/api/v1/stream?priority=P0")
    titles = [it["title"] for it in stream_p0["items"]]
    assert any("warden_denied" in t and "warden-hit" in t for t in titles)
    assert any("quota_exceeded" in t and "quota-hit" in t for t in titles)


def test_live_swarm_kill_terminates_process_group_cleanly(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("GEMINI_API_KEY", "test-key")
    child_pid_file = tmp_path / "child.pid"
    mock_sprig = _write_exe(
        tmp_path / "bin",
        "sprig",
        f"""
import pathlib, subprocess, sys, time
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])
pathlib.Path({str(child_pid_file)!r}).write_text(str(child.pid))
time.sleep(60)
""",
    )
    _, port = serve_live(sprig_bin=str(mock_sprig))

    code, res = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {"action": "spawn", "name": "sleeper", "wire": "gemini", "brief": "long running"},
    )
    assert code == 200
    parent_pid = res["worker"]["pid"]
    assert isinstance(parent_pid, int)

    assert _poll_until(
        lambda: child_pid_file.is_file() and child_pid_file.read_text().strip(), timeout=5.0
    )
    child_pid = int(child_pid_file.read_text().strip())

    # Kill worker -> terminates entire process group (parent + child) cleanly
    k_code, k_res = _req(port, "POST", "/api/v1/swarm", {"action": "kill", "name": "sleeper"})
    assert k_code == 200
    assert k_res["killed_live"] is True
    assert k_res["killed_pid"] == parent_pid

    def _proc_dead(pid: int) -> bool:
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return True
        except PermissionError:
            return False
        # In container/sandbox PID namespaces, PID 1 may leave a terminated reparented child in zombie ('Z') state.
        stat_path = Path(f"/proc/{pid}/stat")
        if stat_path.is_file():
            try:
                parts = stat_path.read_text(encoding="utf-8", errors="replace").rsplit(")", 1)
                if len(parts) == 2 and parts[1].strip().startswith("Z"):
                    return True
            except OSError:
                return True
        return False

    assert _poll_until(lambda: _proc_dead(parent_pid) and _proc_dead(child_pid), timeout=5.0)
    _, sw = _req(port, "GET", "/api/v1/swarm")
    assert all(w["name"] != "sleeper" for w in sw["workers"])


def test_live_swarm_missing_cli_binary_and_retry_recovery(
    serve_live, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    empty_path = tmp_path / "empty-path"
    empty_path.mkdir()
    monkeypatch.setenv("PATH", str(empty_path))

    mock_sprig = _write_exe(
        tmp_path / "custom-bin",
        "sprig",
        'import json; print(json.dumps({"answer": "Retry succeeded after key set", "warden": {"verdict": "allow"}}))\n',
    )
    _, port = serve_live(sprig_bin=str(mock_sprig))

    # Missing claude CLI binary on PATH -> fails closed with binary_not_found + P0
    code_cc, res_cc = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {"action": "spawn", "name": "cc-worker", "wire": "claude-code", "brief": "run claude-code"},
    )
    assert code_cc == 503
    assert res_cc["ok"] is False
    assert res_cc["error"]["code"] == "binary_not_found"
    assert res_cc["worker"]["state"] == "error"
    assert res_cc["item"]["priority"] == "P0"

    # Spawn anthropic without key -> error -> export key -> action: "retry" recovers cleanly!
    code_a, res_a = _req(
        port,
        "POST",
        "/api/v1/swarm",
        {"action": "spawn", "name": "retry-worker", "wire": "anthropic", "brief": "need key"},
    )
    assert code_a == 503
    assert res_a["error"]["code"] == "missing_api_key"
    assert res_a["worker"]["state"] == "error"

    monkeypatch.setenv("ANTHROPIC_API_KEY", "sk-ant-test-key")
    code_r, res_r = _req(port, "POST", "/api/v1/swarm", {"action": "retry", "name": "retry-worker"})
    assert code_r == 200, res_r
    assert res_r["ok"] is True
    recovered = _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == "retry-worker" and w["state"] == "done"
            ),
            None,
        ),
        timeout=8.0,
    )
    assert recovered is not None
    assert recovered["error_code"] is None


# ---------------------------------------------------------------------------
# 4. What a request cannot do, and what the canopy does not claim
# ---------------------------------------------------------------------------


def _recording_sprig(
    tmp_path: Path, then: str = 'print(json.dumps({"answer": "ok"}))'
) -> tuple[Path, Path]:
    log = tmp_path / "sprig-calls.jsonl"
    exe = _write_exe(
        tmp_path / "rec-bin",
        "sprig",
        f"""
import json, os, sys, time
open({str(log)!r}, "a").write(json.dumps({{"argv": sys.argv[1:], "env": dict(os.environ)}}) + "\\n")
{then}
""",
    )
    return exe, log


def _swarm(port: int, action: str = "spawn", **body) -> tuple[int, dict]:
    return _req(port, "POST", "/api/v1/swarm", {"action": action, "brief": "look", **body})


def _worker(port: int, name: str, state: str) -> dict | None:
    return _poll_until(
        lambda: next(
            (
                w
                for w in _req(port, "GET", "/api/v1/swarm")[1]["workers"]
                if w["name"] == name and w["state"] == state
            ),
            None,
        )
    )


def _all_keys(monkeypatch) -> None:
    for key in ("GEMINI_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"):
        monkeypatch.setenv(key, "fake-key")


def test_no_route_starts_agy(serve_live, tmp_path: Path, monkeypatch) -> None:
    _all_keys(monkeypatch)
    _write_exe(tmp_path / "agy-bin", "agy", "")
    monkeypatch.setenv("PATH", str(tmp_path / "agy-bin"), prepend=os.pathsep)
    exe, log = _recording_sprig(tmp_path)
    _, port = serve_live(sprig_bin=str(exe))
    code, res = _swarm(port, name="w", wire="agy")
    assert (code, res["error"]["code"]) == (400, "invalid_wire")
    code, res = _req(port, "POST", "/api/v1/chat", {"prompt": "hi", "wire": "agy"})
    assert (code, res["error"]["code"]) == (400, "invalid_wire")
    assert _swarm(port, name="w", wire="gemini")[0] == 200
    assert _worker(port, "w", "done")
    for action in ("switch_wire", "retry"):
        code, res = _swarm(port, action, name="w", wire="agy")
        assert (code, res["error"]["code"]) == (400, "invalid_wire")
    assert [json.loads(line)["argv"][1] for line in log.read_text().splitlines()] == ["gemini"]
    assert "agy" not in _req(port, "GET", "/api/v1/swarm")[1]["supported_wires"]
    page = (CANOPY / "web" / "canopy-app.js").read_text()
    assert "'agy'" not in page and '"agy"' not in page


def test_a_request_cannot_name_a_hooks_file(serve_live, tmp_path: Path, monkeypatch) -> None:
    _all_keys(monkeypatch)
    ws = tmp_path / "workspace"
    ws.mkdir()
    (ws / "hooks.json").write_text("{}")
    exe, log = _recording_sprig(tmp_path)
    _, port = serve_live(sprig_bin=str(exe))
    assert _swarm(port, name="w")[0] == 200
    assert _worker(port, "w", "done")
    for action in ("spawn", "switch_wire", "retry"):
        code, res = _swarm(
            port, action, name="w", wire="gemini", hooks_config=str(ws / "hooks.json")
        )
        assert (code, res["error"]["code"]) == (400, "hooks_config_not_allowed")
    assert "--hooks-config" not in log.read_text()
    assert len(log.read_text().splitlines()) == 1


def test_a_dry_run_is_never_a_real_run(serve_live, tmp_path: Path, monkeypatch) -> None:
    _all_keys(monkeypatch)
    exe, log = _recording_sprig(tmp_path)
    _, port = serve_live(sprig_bin=str(exe))
    for flag in ("dry_run", "sprig_dry_run"):
        for wire in ("anthropic", "openai", "local", "claude-code"):
            code, res = _swarm(port, name="w", wire=wire, **{flag: True})
            assert (code, res["error"]["code"]) == (400, "dry_run_unsupported")
        code, res = _req(
            port, "POST", "/api/v1/chat", {"prompt": "hi", "wire": "anthropic", flag: True}
        )
        assert code == 200 and res["warden"]["clause"] == "simulated-dryrun"
    assert not log.exists()
    assert _swarm(port, name="w", wire="gemini", dry_run=True)[0] == 200
    assert _worker(port, "w", "done")
    assert "--dry-run" in json.loads(log.read_text())["argv"]
    # A retry keeps the dry run, so it cannot move to a wire that has none.
    code, res = _swarm(port, "retry", name="w", wire="anthropic")
    assert (code, res["error"]["code"]) == (400, "dry_run_unsupported")


@pytest.mark.parametrize(
    ("warden", "mode", "want"),
    [
        (None, "enforce", "unknown"),
        ({}, "enforce", "unknown"),
        ({"verdict": "allow", "checks": 0}, "enforce", "unknown"),
        ({"verdict": "allow", "checks": 2}, "off", "unknown"),
        ({"verdict": "allow", "checks": 2}, "enforce", "allow"),
    ],
)
def test_an_allow_needs_a_warden_that_checked(
    serve_live, tmp_path: Path, monkeypatch, warden, mode, want
) -> None:
    _all_keys(monkeypatch)
    answer = {"answer": "ok"} if warden is None else {"answer": "ok", "warden": warden}
    exe, _ = _recording_sprig(tmp_path, f"print({json.dumps(answer)!r})")
    _, port = serve_live(sprig_bin=str(exe), warden_mode=mode)
    assert _swarm(port, name="w")[0] == 200
    assert _worker(port, "w", "done")
    code, res = _req(port, "POST", "/api/v1/chat", {"prompt": "hi"})
    assert code == 200
    assert res["warden"]["verdict"] == want
    items = _req(port, "GET", "/api/v1/stream")[1]["items"]
    done = [i for i in items if "completed on" in i["title"]]
    assert [i["warden"]["verdict"] for i in done] == [want]
    for item in items:
        if item not in done and item["id"] != res["item"]["id"]:
            assert item["warden"]["verdict"] == "unknown", item["title"]


def test_a_failed_worker_does_not_say_allow(serve_live, tmp_path: Path, monkeypatch) -> None:
    _all_keys(monkeypatch)
    exe, _ = _recording_sprig(tmp_path, "sys.exit(1)")
    _, port = serve_live(sprig_bin=str(exe))
    assert _swarm(port, name="w")[0] == 200
    assert _worker(port, "w", "error")
    items = _req(port, "GET", "/api/v1/stream")[1]["items"]
    assert items and {i["warden"]["verdict"] for i in items} == {"unknown"}


def test_workers_have_a_cap_and_a_time_limit(serve_live, tmp_path: Path, monkeypatch) -> None:
    from canopy_core import v1_engine

    _all_keys(monkeypatch)
    exe, log = _recording_sprig(tmp_path, "time.sleep(60)")
    _, port = serve_live(sprig_bin=str(exe))
    codes = [_swarm(port, name=f"w{i}")[0] for i in range(v1_engine.MAX_LIVE_WORKERS + 3)]
    assert codes == [200] * v1_engine.MAX_LIVE_WORKERS + [429] * 3
    # One that runs already can start again, and a stopped one makes room.
    assert _swarm(port, "retry", name="w0")[0] == 200
    assert _swarm(port, "kill", name="w0")[0] == 200
    monkeypatch.setattr(v1_engine, "WORKER_TIMEOUT_SEC", 0.3)
    code, res = _swarm(port, name="late")
    assert code == 200
    late = _worker(port, "late", "error")
    assert late and late["error_code"] == "worker_timeout"
    with pytest.raises(ProcessLookupError):
        os.kill(res["worker"]["pid"], 0)


def test_a_worker_gets_a_short_environment_and_a_known_address(
    serve_live, tmp_path: Path, monkeypatch
) -> None:
    _all_keys(monkeypatch)
    for key in ("GITHUB_TOKEN", "OPENROUTER_API_KEY", "AWS_SECRET_ACCESS_KEY", "CANOPY_TOKEN"):
        monkeypatch.setenv(key, "CANARY")
    for_the_warden = {
        "DAISUGI_FENCED": "landlock",
        "OPENDAISUGI_LLM_BACKEND": "b",
        "OPENDAISUGI_LLM_CHECK_MODEL": "m",
    }
    for key, value in for_the_warden.items():
        monkeypatch.setenv(key, value)
    monkeypatch.setenv("OPENAI_BASE_URL", "https://models.example/v1")
    exe, log = _recording_sprig(tmp_path)
    _, port = serve_live(sprig_bin=str(exe))
    for url in (
        "https://evil.example/v1",
        "http://localhost@evil.example",
        "http://127.0.0.1.evil.example",
        "file:///x",
    ):
        code, res = _swarm(port, name="w", wire="openai", base_url=url)
        assert (code, res["error"]["code"]) == (400, "base_url_not_allowed"), url
    assert not log.exists()
    for url in ("http://127.0.0.1:11434/v1", "https://models.example/v1"):
        assert _swarm(port, name="w", wire="openai", base_url=url)[0] == 200
        assert _worker(port, "w", "done")
    calls = [json.loads(line) for line in log.read_text().splitlines()]
    assert len(calls) == 2
    for call in calls:
        assert "CANARY" not in json.dumps(call)
        assert for_the_warden.items() <= call["env"].items()
        assert call["env"]["OPENAI_API_KEY"] == "fake-key"
        assert "GEMINI_API_KEY" not in call["env"] and "ANTHROPIC_API_KEY" not in call["env"]


@pytest.mark.parametrize(
    "switch", [{"action": "toggle", "enabled": True}, {"action": "reset"}, {"action": "seed_demo"}]
)
def test_the_switch_to_sandbox_mode_stops_live_workers(
    serve_live, tmp_path: Path, monkeypatch, switch
) -> None:
    _all_keys(monkeypatch)
    exe, _ = _recording_sprig(tmp_path, "time.sleep(60)")
    _, port = serve_live(sprig_bin=str(exe))
    pids = [_swarm(port, name=f"w{i}")[1]["worker"]["pid"] for i in range(2)]
    code, _ = _req(port, "POST", "/api/v1/dryrun", switch)
    assert code == 200
    for pid in pids:
        with pytest.raises(ProcessLookupError):
            os.kill(pid, 0)
    workers = _req(port, "GET", "/api/v1/swarm")[1]["workers"]
    assert not {w["name"] for w in workers} & {"w0", "w1"}


def test_simulated_rounds_and_events_need_sandbox_mode(serve_live, tmp_path: Path) -> None:
    _, port = serve_live()
    for action in ("start_kaggle", "start_dryrun_swarm"):
        code, res = _swarm(port, action)
        assert (code, res["error"]["code"]) == (409, "demo_only")
    for action in ("inject_ask", "inject_swarm_round", "inject_multimodal"):
        code, res = _req(port, "POST", "/api/v1/dryrun", {"action": action})
        assert (code, res["error"]["code"]) == (409, "demo_only")
    assert _req(port, "GET", "/api/v1/stream")[1]["items"] == []
    assert _req(port, "GET", "/api/v1/swarm")[1]["kaggle"]["leaderboard"] == []
