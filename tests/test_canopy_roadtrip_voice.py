"""Tests for Canopy Road-Trip Voice backend (Chatterbox 500M streaming, idle VRAM unload, Wispr cleanup)."""

from __future__ import annotations

import base64
import io
import json
import sys
import threading
import time
import urllib.request
import wave
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

REPO_ROOT = Path(__file__).resolve().parent.parent
CANOPY_DIR = REPO_ROOT / "isometric-canopy"
if str(CANOPY_DIR) not in sys.path:
    sys.path.insert(0, str(CANOPY_DIR))

import canopy_daemon  # noqa: E402
from canopy_core.local_tts import (  # noqa: E402
    DEFAULT_CHATTERBOX_CFG,
    DEFAULT_CHATTERBOX_EXAG,
    LocalChatterboxWorker,
    LocalTTSManager,
    concat_wav_chunks,
    resolve_chatterbox_ref_wav,
    resolve_tts_engine,
    split_speech_sentences,
)
from canopy_core.voice_chat import (  # noqa: E402
    _resolve_voice_token,
    clean_transcript_wispr,
    proxy_voice_audio,
)


def _make_wav_bytes(duration_s: float = 0.2, sr: int = 24000) -> bytes:
    n = int(sr * duration_s)
    buf = io.BytesIO()
    with wave.open(buf, "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(sr)
        wf.writeframes(b"\x00\x01" * n)
    return buf.getvalue()


def test_split_speech_sentences_keeps_first_chunk_fast_and_preserves_abbreviations() -> None:
    text = (
        "Dr. Lin checked v1.5 metrics, and the morning build passed all twenty checks without a single retry. "
        "Next up is the road-trip voice pipeline. Let's roll!"
    )
    chunks = split_speech_sentences(text, max_first_chars=90, max_chunk_chars=220)
    assert len(chunks) >= 3
    assert len(chunks[0]) <= 95
    assert "Dr. Lin" in chunks[0]
    assert "v1.5" in chunks[0]
    joined = " ".join(chunks)
    assert "road-trip voice pipeline" in joined
    assert "Let's roll!" in joined


def test_concat_wav_chunks_roundtrip() -> None:
    c1 = _make_wav_bytes(0.15)
    c2 = _make_wav_bytes(0.20)
    merged = concat_wav_chunks([c1, c2], gap_ms=50)
    with wave.open(io.BytesIO(merged), "rb") as wf:
        assert wf.getnchannels() == 1
        assert wf.getsampwidth() == 2
        assert wf.getframerate() == 24000
        dur = wf.getnframes() / float(wf.getframerate())
        assert 0.38 <= dur <= 0.43


def test_resolve_chatterbox_ref_wav_env_and_default(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.delenv("CANOPY_TTS_REF_WAV", raising=False)
    default_path = resolve_chatterbox_ref_wav(home_dir=tmp_path)
    assert default_path == (
        tmp_path
        / ".local"
        / "share"
        / "opendaisugi"
        / "canopy"
        / "voices"
        / "chatterbox_anime_tara_ref.wav"
    )
    custom = tmp_path / "custom_ref.wav"
    monkeypatch.setenv("CANOPY_TTS_REF_WAV", str(custom))
    assert resolve_chatterbox_ref_wav(home_dir=tmp_path) == custom


def test_resolve_tts_engine_aliases(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CANOPY_TTS_ENGINE", "chatterbox")
    assert resolve_tts_engine() == "chatterbox"
    assert resolve_tts_engine("kokoro-82m-builtin") == "kokoro"
    assert resolve_tts_engine("orpheus") == "orpheus"
    assert resolve_tts_engine("invalid-engine") == "auto"


def test_resolve_voice_token_prefers_coppice_voice_token(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.delenv("CANOPY_VOICE_TOKEN", raising=False)
    monkeypatch.delenv("DAISUGI_VOICE_TOKEN", raising=False)
    tok_file = tmp_path / ".opendaisugi" / "coppice" / "voice" / "token"
    tok_file.parent.mkdir(parents=True)
    tok_file.write_text("voice-secret-123\n", encoding="utf-8")
    assert _resolve_voice_token(home_dir=tmp_path) == "voice-secret-123"


def test_wispr_cleanup_removes_fillers_stutters_false_starts_and_uses_prior_turns() -> None:
    raw = "um, I I think we should set it to three, wait no, four and um check the chatterboks latency at seven thirty"
    prior = [
        {
            "user_text": "How fast is Chatterbox on our GPU?",
            "reply_text": "Chatterbox runs at 2.15x real-time.",
        }
    ]
    res = clean_transcript_wispr(raw, prior_turns=prior)
    assert res["raw_transcript"] == raw
    cleaned = res["cleaned_transcript"]
    assert res["cleaned"] is True
    assert res["cleanup_mode"] == "deterministic"
    assert "um" not in cleaned.lower().split()
    assert "I I" not in cleaned
    assert "four" in cleaned
    assert "three" not in cleaned
    assert "Chatterbox" in cleaned
    assert "at 7:30" in cleaned
    assert cleaned.endswith(".")


def test_wispr_cleanup_question_and_scratch_that() -> None:
    raw = (
        "send it to the team, scratch that, what is the status of twenty five percent of the tests"
    )
    res = clean_transcript_wispr(raw)
    assert res["cleaned_transcript"] == "What is the status of 25% of the tests?"


def test_proxy_voice_audio_returns_raw_and_cleaned_transcripts() -> None:
    captured: dict[str, str] = {}

    class FakeVoiceHandler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: object) -> None:
            del fmt, args

        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0"))
            _ = self.rfile.read(length)
            captured["auth"] = self.headers.get("Authorization", "")
            payload = json.dumps(
                {
                    "text": "um can we we check the build at seven thirty",
                    "raw_text": "um can we we check the build at seven thirty",
                    "engine": "parakeet",
                    "duration_s": 2.4,
                    "rtf": 0.22,
                }
            ).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    srv = HTTPServer(("127.0.0.1", 0), FakeVoiceHandler)
    port = srv.server_address[1]
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    try:
        status, payload = proxy_voice_audio(
            "transcribe",
            _make_wav_bytes(0.1, sr=16000),
            "audio/wav",
            voice_url=f"http://127.0.0.1:{port}",
            voice_token="tok-xyz",
        )
        assert status == 200
        assert captured["auth"] == "Bearer tok-xyz"
        assert payload["ok"] is True
        assert payload["raw_transcript"] == "um can we we check the build at seven thirty"
        assert payload["cleaned_transcript"] == "Can we check the build at 7:30?"
        assert payload["text"] == payload["cleaned_transcript"]
        assert payload["cleaned"] is True
    finally:
        srv.shutdown()
        srv.server_close()


def test_tts_stream_endpoint_and_unload(tmp_path: Path) -> None:
    fake_wav = _make_wav_bytes(0.25, sr=24000)

    class StubChatterbox(LocalChatterboxWorker):
        def __init__(self) -> None:
            super().__init__(idle_unload_sec=600.0)
            self._loaded = False

        def available(self) -> bool:
            return True

        def is_running(self) -> bool:
            return self._loaded

        def unload(self) -> bool:
            was = self._loaded
            self._loaded = False
            return was

        def synthesize_sentence(self, sentence: str, **kwargs: object) -> tuple[bytes, dict]:
            del kwargs
            self._loaded = True
            return fake_wav, {
                "ok": True,
                "engine": "chatterbox-500m",
                "voice": "anime_tara",
                "exaggeration": DEFAULT_CHATTERBOX_EXAG,
                "cfg_weight": DEFAULT_CHATTERBOX_CFG,
                "device": "cuda",
                "sample_rate": 24000,
                "duration_sec": 0.25,
                "synth_ms": 95.0,
                "rtf": 0.38,
                "lufs": -16.0,
                "clipped_samples": 0,
                "spoken_text": sentence,
            }

    stub_cb = StubChatterbox()
    ctx = canopy_daemon.CanopyDaemonContext(
        root_dir=tmp_path,
        web_dir=CANOPY_DIR / "web",
        state_dir=tmp_path / "state",
        home_dir=tmp_path,
        enable_local_tts=True,
        dry_run=False,  # demo mode answers no voice route; the engines are stubs
        api_token="test-token-123",
        silent=True,
    )
    ctx.local_tts = LocalTTSManager(engine="chatterbox", chatterbox=stub_cb)

    srv = canopy_daemon.CanopyThreadingHTTPServer(
        ("127.0.0.1", 0), canopy_daemon.make_handler_class(ctx)
    )
    port = srv.server_port
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    try:
        req = urllib.request.Request(
            f"http://127.0.0.1:{port}/api/voice/tts/stream",
            data=json.dumps(
                {
                    "text": "Everything is looking steady on the morning dashboard. "
                    "The second sentence follows right behind while you drive."
                }
            ).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Authorization": "Bearer test-token-123",
            },
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=10.0) as resp:
            assert resp.status == 200
            lines = [
                json.loads(line)
                for line in resp.read().decode("utf-8").splitlines()
                if line.strip()
            ]
        assert lines[0]["type"] == "plan"
        assert lines[0]["engine"] == "chatterbox-500m"
        chunks = [ln for ln in lines if ln["type"] == "chunk"]
        assert len(chunks) == 2
        assert chunks[0]["lufs"] == -16.0
        assert chunks[0]["clipped_samples"] == 0
        assert base64.b64decode(chunks[0]["audio_b64"]) == fake_wav
        assert lines[-1]["type"] == "done"
        assert stub_cb.is_running() is True

        # Unload VRAM endpoint
        unload_req = urllib.request.Request(
            f"http://127.0.0.1:{port}/api/voice/tts/unload",
            data=b"{}",
            headers={
                "Content-Type": "application/json",
                "Authorization": "Bearer test-token-123",
            },
            method="POST",
        )
        with urllib.request.urlopen(unload_req, timeout=5.0) as resp2:
            body2 = json.loads(resp2.read().decode("utf-8"))
        assert body2["ok"] is True
        assert body2["chatterbox_unloaded"] is True
        assert stub_cb.is_running() is False
    finally:
        srv.shutdown()
        srv.server_close()


def test_idle_vram_watchdog_unloads_automatically() -> None:
    worker = LocalChatterboxWorker(idle_unload_sec=0.25)
    unloaded = threading.Event()

    class FakeProc:
        def __init__(self) -> None:
            self._alive = True
            self.stdin = io.StringIO()

        def poll(self) -> int | None:
            return None if self._alive else 0

        def wait(self, timeout: float | None = None) -> int:
            del timeout
            self._alive = False
            unloaded.set()
            return 0

        def terminate(self) -> None:
            self._alive = False
            unloaded.set()

    worker._proc = FakeProc()  # type: ignore[assignment]
    worker._ready = True
    worker._device = "cuda"
    worker._last_used_at = time.monotonic()
    with worker._lock:
        worker._start_watchdog_locked()

    assert unloaded.wait(timeout=2.5), "Idle VRAM watchdog did not unload worker"
    assert worker.is_running() is False
    assert worker._unload_count >= 1


def test_daemon_transcribe_accepts_json_audio_b64_chunked_and_raw_binary(tmp_path: Path) -> None:
    import socket

    seen: list[dict[str, object]] = []

    class FakeParakeetHandler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: object) -> None:
            del fmt, args

        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(length)
            seen.append(
                {
                    "path": self.path,
                    "content_type": self.headers.get("Content-Type", ""),
                    "body": body,
                }
            )
            if not body.startswith(b"RIFF"):
                err = json.dumps({"error": "bad_audio"}).encode("utf-8")
                self.send_response(400)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(err)))
                self.end_headers()
                self.wfile.write(err)
                return
            payload = json.dumps(
                {
                    "text": "um check the canopy voice pipeline please",
                    "raw_text": "um check the canopy voice pipeline please",
                    "engine": "parakeet",
                    "duration_s": 1.2,
                    "rtf": 0.14,
                }
            ).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    parakeet_srv = HTTPServer(("127.0.0.1", 0), FakeParakeetHandler)
    parakeet_port = parakeet_srv.server_address[1]
    t_voice = threading.Thread(target=parakeet_srv.serve_forever, daemon=True)
    t_voice.start()

    ctx = canopy_daemon.CanopyDaemonContext(
        root_dir=tmp_path,
        web_dir=CANOPY_DIR / "web",
        state_dir=tmp_path / "state",
        home_dir=tmp_path,
        voice_url=f"http://127.0.0.1:{parakeet_port}",
        enable_local_tts=False,
        dry_run=False,  # demo mode answers no voice route; the engines are stubs
        api_token="voice-e2e-token",
        silent=True,
    )
    daemon_srv = canopy_daemon.CanopyThreadingHTTPServer(
        ("127.0.0.1", 0), canopy_daemon.make_handler_class(ctx)
    )
    daemon_port = daemon_srv.server_port
    t_daemon = threading.Thread(target=daemon_srv.serve_forever, daemon=True)
    t_daemon.start()

    wav_bytes = _make_wav_bytes(0.4, sr=16000)
    json_payload = json.dumps(
        {
            "audio_b64": base64.b64encode(wav_bytes).decode("ascii"),
            "content_type": "audio/wav",
            "cleanup": True,
            "prior_turns": ["Canopy voice test turn"],
        }
    ).encode("utf-8")

    try:
        # 1. Standard JSON envelope matching canopy_api.dart
        req = urllib.request.Request(
            f"http://127.0.0.1:{daemon_port}/api/voice/transcribe",
            data=json_payload,
            headers={
                "Content-Type": "application/json",
                "Authorization": "Bearer voice-e2e-token",
            },
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=5.0) as resp:
            assert resp.status == 200
            data = json.loads(resp.read().decode("utf-8"))
        assert data["ok"] is True
        assert data["cleaned_transcript"] == "Check the canopy voice pipeline please."
        assert seen[-1]["content_type"] == "audio/wav"
        assert seen[-1]["body"] == wav_bytes

        # 2. HTTP/1.1 Transfer-Encoding: chunked JSON envelope (what Dart HttpClient sends without Content-Length)
        chunked_req = (
            (
                f"POST /api/v1/voice/transcribe HTTP/1.1\r\n"
                f"Host: 127.0.0.1:{daemon_port}\r\n"
                f"Authorization: Bearer voice-e2e-token\r\n"
                f"Content-Type: application/json\r\n"
                f"Transfer-Encoding: chunked\r\n"
                f"Connection: close\r\n\r\n"
                f"{len(json_payload):x}\r\n"
            ).encode("ascii")
            + json_payload
            + b"\r\n0\r\n\r\n"
        )
        with socket.create_connection(("127.0.0.1", daemon_port), timeout=5.0) as sock:
            sock.sendall(chunked_req)
            raw_resp = b""
            while True:
                part = sock.recv(4096)
                if not part:
                    break
                raw_resp += part
        header_blob, _, body_blob = raw_resp.partition(b"\r\n\r\n")
        assert b"200 OK" in header_blob
        chunked_data = json.loads(body_blob.decode("utf-8"))
        assert chunked_data["ok"] is True
        assert chunked_data["cleaned_transcript"] == "Check the canopy voice pipeline please."

        # 3. Raw binary WAV upload (web MediaRecorder path)
        raw_req = urllib.request.Request(
            f"http://127.0.0.1:{daemon_port}/api/voice/transcribe",
            data=wav_bytes,
            headers={
                "Content-Type": "audio/wav",
                "Authorization": "Bearer voice-e2e-token",
            },
            method="POST",
        )
        with urllib.request.urlopen(raw_req, timeout=5.0) as resp3:
            assert resp3.status == 200
            raw_data = json.loads(resp3.read().decode("utf-8"))
        assert raw_data["ok"] is True

        # 4. Invalid / empty JSON audio returns clean HTTP 400 with descriptive error
        bad_req = urllib.request.Request(
            f"http://127.0.0.1:{daemon_port}/api/voice/transcribe",
            data=json.dumps({"audio_b64": ""}).encode("utf-8"),
            headers={
                "Content-Type": "application/json",
                "Authorization": "Bearer voice-e2e-token",
            },
            method="POST",
        )
        with pytest.raises(urllib.error.HTTPError) as exc_info:
            urllib.request.urlopen(bad_req, timeout=5.0)
        assert exc_info.value.code == 400
        err_body = json.loads(exc_info.value.read().decode("utf-8"))
        assert err_body["ok"] is False
        assert "audio_b64" in err_body["error"]
    finally:
        daemon_srv.shutdown()
        daemon_srv.server_close()
        parakeet_srv.shutdown()
        parakeet_srv.server_close()


def test_world_scan_filters_auxiliary_clutter_and_avoids_code_n_labels(tmp_path: Path) -> None:
    from canopy_core.stateless_leads import load_stateless_registry
    from canopy_core.world import scan_world

    code_root = tmp_path / "code"
    code_root.mkdir()
    flagship = ["openDaisugi", "pando", "ledger-app", "alpha-service"]
    auxiliary_git = [
        "alpha-notes",
        "team-private",
        "box-services",
        "demo.github.io",
        "devScripts",
    ]
    non_git = ["docs", "site-out", "repo-worktrees", "scratch", "host-box"]

    for name in flagship + auxiliary_git:
        d = code_root / name
        (d / ".git").mkdir(parents=True)
        (d / ".git" / "HEAD").write_text("ref: refs/heads/main\n", encoding="utf-8")
    for name in non_git:
        (code_root / name).mkdir()

    world = scan_world(code_root, include_git=False)
    assert world["defaultViewMode"] == "filesystem"
    names = [e["name"] for e in world["entries"]]
    assert sorted(names) == sorted(flagship)
    for lead in world["workshopLeads"]:
        assert not str(lead.get("name", "")).lower().startswith("code (")

    # Even with > 24 flagship repos under a folder named "code", workshopLeads never emits "code (N)".
    for idx in range(26):
        d = code_root / f"project-{idx:02d}"
        (d / ".git").mkdir(parents=True)
        (d / ".git" / "HEAD").write_text("ref: refs/heads/main\n", encoding="utf-8")
    big_world = scan_world(code_root, include_git=False)
    assert big_world["defaultViewMode"] == "filesystem"
    for lead in big_world["workshopLeads"]:
        assert not str(lead.get("name", "")).lower().startswith("code (")

    # Stateless leads registry never leaves a bare "code" display name.
    leads_dir = tmp_path / "leads"
    leads_dir.mkdir()
    (leads_dir / "registry.json").write_text(
        json.dumps(
            {
                "schema_version": "1.0.0",
                "leads": [
                    {
                        "id": "lead-voice",
                        "name": "code",
                        "pando_branch": "voice-engine",
                        "role": "Voice pipeline",
                    }
                ],
            }
        ),
        encoding="utf-8",
    )
    reg = load_stateless_registry(leads_dir=leads_dir)
    assert reg["leads"][0]["name"] == "Voice Engine"
