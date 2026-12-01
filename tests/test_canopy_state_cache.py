"""Regression tests for Canopy /api/v1/state snapshot caching and low-CPU background warming."""

from __future__ import annotations

import json
import sys
import threading
import time
import urllib.request
from pathlib import Path

import pytest

CANOPY_DIR = Path(__file__).resolve().parents[1] / "isometric-canopy"
if str(CANOPY_DIR) not in sys.path:
    sys.path.insert(0, str(CANOPY_DIR))

import canopy_daemon  # noqa: E402
from canopy_core import CanopyV1Engine, adapters  # noqa: E402


def _make_large_pando_store(root: Path, *, num_leaves: int = 1600) -> Path:
    """Create a Pando work store exceeding the 256 KiB tail-seek threshold."""
    store = root / "pando" / "work"
    (store / "main").mkdir(parents=True)
    (store / "tree").mkdir(parents=True)

    pad = "x" * 220
    with (store / "main" / "2026-12-01.jsonl").open("w", encoding="utf-8") as fh:
        for i in range(num_leaves):
            fh.write(json.dumps({"i": i, "kind": "user", "text": f"leaf-{i} {pad}"}) + "\n")
    with (store / "tree" / "2026-12-01.jsonl").open("w", encoding="utf-8") as fh:
        for i in range(600):
            fh.write(json.dumps({"l": 0, "i": i, "text": f"L0 summary {i} {pad}"}) + "\n")
        fh.write(json.dumps({"l": 3, "i": 7, "text": "Top L3 summary node verified"}) + "\n")
    (store / "view.json").write_text(
        json.dumps({"count": num_leaves, "lines": [[3, 7], [0, 599]]}),
        encoding="utf-8",
    )
    return root


def test_v1_state_stale_while_revalidate_never_blocks_or_overlaps(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    pando_root = tmp_path / "pando-data"
    store = pando_root / "pando" / "work"
    (store / "main").mkdir(parents=True)
    (store / "main" / "2026-12-01.jsonl").write_text(
        json.dumps({"i": 0, "text": "initial leaf"}) + "\n", encoding="utf-8"
    )
    (store / "view.json").write_text(json.dumps({"count": 1, "lines": []}), encoding="utf-8")

    eng = CanopyV1Engine(
        root_dir=tmp_path,
        dry_run=False,
        pando_dir=pando_root,
        state_ttl_sec=1.0,
    )
    try:
        # Initial warm populates the live Pando cache.
        initial = eng.get_state()
        assert initial["pando"]["initialized"] is True
        assert initial["pando"]["nodes"] == 1

        # Simulate a slow disk refresh and expire the TTL manually.
        orig_read = eng._read_live_pando_state
        started = threading.Event()
        release = threading.Event()
        calls = 0
        calls_lock = threading.Lock()
        overlap = 0
        active = 0

        def slow_read(*, store: str = "work", ingest_willow: bool = True):
            nonlocal calls, active, overlap
            with calls_lock:
                calls += 1
                active += 1
                if active > 1:
                    overlap += 1
            started.set()
            release.wait(timeout=2.0)
            try:
                return orig_read(store=store, ingest_willow=ingest_willow)
            finally:
                with calls_lock:
                    active -= 1

        monkeypatch.setattr(eng, "_read_live_pando_state", slow_read)
        eng._live_pando_ts = time.monotonic() - 10.0

        # Multiple concurrent readers after TTL expiry MUST return stale data fast
        # (< 150ms) and trigger at most ONE background refresh.
        t0 = time.perf_counter()
        st_a = eng.get_state()
        st_b = eng.get_state()
        st_c = eng.get_state()
        elapsed_ms = (time.perf_counter() - t0) * 1000.0

        assert elapsed_ms < 150.0, f"stale-while-revalidate blocked for {elapsed_ms:.1f}ms"
        assert st_a["pando"]["nodes"] == 1
        assert st_b is st_a
        assert st_c is st_a

        assert started.wait(timeout=1.0)
        release.set()

        # Wait briefly for the single background refresh to complete.
        deadline = time.monotonic() + 2.0
        while eng._live_pando_refreshing and time.monotonic() < deadline:
            time.sleep(0.01)

        assert calls == 1
        assert overlap == 0
    finally:
        eng.shutdown()


def test_large_pando_store_uses_bounded_tail_seek_and_mtime_cache(tmp_path: Path) -> None:
    pando_root = _make_large_pando_store(tmp_path, num_leaves=1600)
    eng = CanopyV1Engine(root_dir=tmp_path, dry_run=False, pando_dir=pando_root)
    try:
        t0 = time.perf_counter()
        st1 = eng.get_state()
        cold_ms = (time.perf_counter() - t0) * 1000.0

        pando = st1["pando"]
        assert pando["initialized"] is True
        assert pando["nodes"] == 1600
        assert pando["tree"][0]["children"][0]["summary"] == "Top L3 summary node verified"
        assert cold_ms < 250.0

        # Force an incremental refresh when nothing on disk changed -> hits mtime fingerprint cache.
        t1 = time.perf_counter()
        eng.refresh_live_pando_snapshot(store="work", ingest_willow=True)
        refresh_ms = (time.perf_counter() - t1) * 1000.0
        assert refresh_ms < 50.0

        # Warm get_state returns the cached object in < 5ms.
        t2 = time.perf_counter()
        st2 = eng.get_state()
        warm_ms = (time.perf_counter() - t2) * 1000.0
        assert warm_ms < 5.0
        assert st2["pando"]["nodes"] == 1600
    finally:
        eng.shutdown()


def test_probe_pando_single_flight_prevents_overlapping_subprocesses(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    fake_bin = tmp_path / "daisugi"
    fake_bin.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    fake_bin.chmod(0o755)

    adapters._PANDO_PROBE_CACHE.clear()
    adapters._PANDO_PROBE_INFLIGHT.clear()

    release = threading.Event()
    entered = threading.Event()
    status_calls = 0
    pending_calls = 0
    lock = threading.Lock()

    def fake_run_cmd(argv, *, timeout=5.0, env=None):
        nonlocal status_calls, pending_calls
        if "status" in argv:
            with lock:
                status_calls += 1
            entered.set()
            release.wait(timeout=2.0)
            return {
                "ok": True,
                "returncode": 0,
                "stdout": json.dumps({"messages": 42, "pending": 3}),
                "stderr": "",
                "elapsed_ms": 12.0,
                "timed_out": False,
                "command": argv,
            }
        with lock:
            pending_calls += 1
        return {
            "ok": True,
            "returncode": 0,
            "stdout": "root: 3 pending, 3 leaves and 0 parents\ntotal: 3 pending, 3 leaves and 0 parents\n",
            "stderr": "",
            "elapsed_ms": 15.0,
            "timed_out": False,
            "command": argv,
        }

    monkeypatch.setattr(adapters, "_which", lambda name, env=None: str(fake_bin))
    monkeypatch.setattr(adapters, "run_cmd", fake_run_cmd)

    results: list[dict] = []

    def worker():
        results.append(adapters.probe_pando(store="work", data_dir=tmp_path / "data", ttl_sec=30.0))

    t1 = threading.Thread(target=worker)
    t2 = threading.Thread(target=worker)
    t1.start()
    assert entered.wait(timeout=1.0)
    t2.start()
    time.sleep(0.05)
    release.set()
    t1.join(timeout=2.0)
    t2.join(timeout=2.0)

    assert len(results) == 2
    assert all(r["ok"] and r["pending_total"] == 3 for r in results)
    assert status_calls == 1
    assert pending_calls == 1


def test_daemon_warmer_does_not_poll_stack_or_pando_pending_and_serves_fast_state(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    stack_calls = 0

    def fail_if_called(*args, **kwargs):
        nonlocal stack_calls
        stack_calls += 1
        return {"ok": True, "active_levels": []}

    monkeypatch.setattr(canopy_daemon, "build_stack_wiring", fail_if_called)

    ctx = canopy_daemon.CanopyDaemonContext(
        root_dir=tmp_path,
        web_dir=canopy_daemon.DEFAULT_WEB_DIR,
        state_dir=tmp_path / "state",
        pando_dir=tmp_path / "pando-data",
        home_dir=tmp_path,
        api_token="test-token-fast",
        silent=True,
    )
    server = canopy_daemon.CanopyThreadingHTTPServer(
        ("127.0.0.1", 0), canopy_daemon.make_handler_class(ctx)
    )
    port = server.server_port
    srv_thread = threading.Thread(target=server.serve_forever, daemon=True)
    srv_thread.start()
    try:
        ctx.start_background_warmer(interval_sec=2.0, seed_fast=True)
        time.sleep(0.15)
        assert stack_calls == 0

        req = urllib.request.Request(
            f"http://127.0.0.1:{port}/api/v1/state",
            headers={"Authorization": "Bearer test-token-fast"},
        )
        timings_ms: list[float] = []
        etags: list[str] = []
        data: dict = {}
        for _ in range(3):
            t0 = time.perf_counter()
            with urllib.request.urlopen(req, timeout=5) as resp:
                assert resp.status == 200
                etags.append(resp.headers.get("ETag") or "")
                data = json.loads(resp.read().decode("utf-8"))
            timings_ms.append((time.perf_counter() - t0) * 1000.0)
        assert data["ok"] is True
        assert min(timings_ms) < 200.0, f"expected fast cached state, got {timings_ms}"
        assert etags[0] and etags[0] == etags[1] == etags[2]
        assert stack_calls == 0
    finally:
        server.shutdown()
        server.server_close()
        ctx.stop_background_warmer()
