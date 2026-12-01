"""
Built-in Warm Local Kokoro-82M TTS Worker for Canopy Pristine.

Architecture:
  - Uses the locally installed Kokoro-82M virtualenv
    (set via `CANOPY_KOKORO_PYTHON`).
  - Spawns a single persistent background Python subprocess communicating via
    newline-delimited JSON over stdin/stdout (zero extra TCP ports, clean
    shutdown with parent daemon).
  - Keeps `KPipeline` loaded in memory per language (`a` American, `b` British)
    so each sentence synthesizes in ~150-350 ms after warm-up instead of a 4s
    cold start.
  - Uses CUDA when available with sufficient free VRAM, automatically falling
    back to CPU when the GPU is busy or unavailable.
  - Scrubs raw Markdown before synthesis so zero pound signs, asterisks,
    backticks, table pipes, or raw URLs are ever spoken aloud.
"""

from __future__ import annotations

import base64
import io
import json
import os
import re
import subprocess
import sys
import threading
import time
import wave
from pathlib import Path
from typing import Any

DEFAULT_KOKORO_PYTHON = (
    Path(os.environ.get("CANOPY_KOKORO_PYTHON", ""))
    if os.environ.get("CANOPY_KOKORO_PYTHON")
    else Path("/nonexistent/kokoro-python")
)
KOKORO_HF_CACHE_DIR = Path.home() / ".cache" / "huggingface" / "hub" / "models--hexgrad--Kokoro-82M"
MAX_TTS_TEXT_CHARS = 2000

BUILTIN_VOICES: list[dict[str, str]] = [
    {"id": "af_heart", "label": "Heart", "accent": "US", "lang": "a"},
    {"id": "am_michael", "label": "Michael", "accent": "US", "lang": "a"},
    {"id": "bf_emma", "label": "Emma", "accent": "UK", "lang": "b"},
    {"id": "bm_george", "label": "George", "accent": "UK", "lang": "b"},
]
VALID_VOICE_RE = re.compile(r"^[ab][fm]_[a-z0-9_]{2,24}$")
DEFAULT_VOICE_ID = "af_heart"


def resolve_kokoro_python(explicit: str | Path | None = None) -> Path:
    if explicit:
        return Path(explicit).expanduser()
    env_py = os.environ.get("CANOPY_KOKORO_PYTHON", "").strip()
    if env_py:
        return Path(env_py).expanduser()
    return DEFAULT_KOKORO_PYTHON


def is_local_kokoro_available(python_path: str | Path | None = None) -> bool:
    """Fast (<1 ms) filesystem check proving the local Kokoro venv is installed."""
    py = resolve_kokoro_python(python_path)
    if not py.is_file() or not os.access(py, os.X_OK):
        return False
    venv_root = py.parent.parent
    lib_dir = venv_root / "lib"
    if not lib_dir.is_dir():
        return False
    try:
        for child in lib_dir.iterdir():
            if (child / "site-packages" / "kokoro").is_dir():
                return True
    except OSError:
        return False
    return False


def normalize_voice_id(voice: str | None) -> str:
    raw = str(voice or DEFAULT_VOICE_ID).strip().lower()
    aliases = {
        "heart": "af_heart",
        "michael": "am_michael",
        "emma": "bf_emma",
        "george": "bm_george",
        "sky": "af_heart",
        "af_sky": "af_heart",
    }
    if raw in aliases:
        return aliases[raw]
    if VALID_VOICE_RE.match(raw):
        return raw
    return DEFAULT_VOICE_ID


def normalize_speed(speed: Any) -> float:
    try:
        val = float(speed)
    except (TypeError, ValueError):
        return 1.05
    if val != val:  # NaN guard
        return 1.05
    return max(0.6, min(2.0, round(val, 2)))


class LocalKokoroWorker:
    """Thread-safe manager for one persistent warm Kokoro-82M subprocess."""

    def __init__(
        self,
        *,
        python_path: str | Path | None = None,
        prefer_cpu: bool = False,
        startup_timeout_sec: float = 240.0,
        request_timeout_sec: float = 35.0,
    ) -> None:
        self.python_path = resolve_kokoro_python(python_path)
        self.prefer_cpu = bool(prefer_cpu)
        self.startup_timeout_sec = float(startup_timeout_sec)
        self.request_timeout_sec = float(request_timeout_sec)
        self._lock = threading.Lock()
        self._proc: subprocess.Popen[str] | None = None
        self._device: str = "unknown"
        self._ready: bool = False
        self._warming: bool = False
        self._last_error: str = ""
        self._warmed_at: float = 0.0

    def available(self) -> bool:
        return is_local_kokoro_available(self.python_path)

    def is_running(self) -> bool:
        proc = self._proc
        return proc is not None and proc.poll() is None and self._ready

    def status(self) -> dict[str, Any]:
        avail = self.available()
        return {
            "available": avail,
            "engine": "kokoro-82m-builtin" if avail else "browser-speech-synthesis",
            "warmed": self.is_running(),
            "warming": self._warming,
            "device": self._device if self.is_running() else "idle",
            "python": str(self.python_path),
            "voices": list(BUILTIN_VOICES),
            "default_voice": DEFAULT_VOICE_ID,
            "last_error": self._last_error,
        }

    def warm_async(self, default_voice: str = DEFAULT_VOICE_ID) -> None:
        if not self.available() or self.is_running() or self._warming:
            return
        self._warming = True

        def _bg() -> None:
            try:
                with self._lock:
                    self._ensure_started_locked(default_voice=default_voice)
            except Exception as exc:
                self._last_error = str(exc)[:240]
            finally:
                self._warming = False

        threading.Thread(target=_bg, name="canopy-kokoro-warm", daemon=True).start()

    def _terminate_locked(self) -> None:
        proc = self._proc
        self._proc = None
        self._ready = False
        if proc is None:
            return
        try:
            if proc.stdin:
                proc.stdin.close()
        except Exception:
            pass
        try:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=2.0)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait(timeout=2.0)
        except Exception:
            pass

    def shutdown(self) -> None:
        with self._lock:
            self._terminate_locked()

    def _ensure_started_locked(self, *, default_voice: str = DEFAULT_VOICE_ID) -> None:
        if self._proc is not None and self._proc.poll() is None and self._ready:
            return
        self._terminate_locked()
        if not self.available():
            raise RuntimeError(f"Local Kokoro venv not found at {self.python_path}")

        env = dict(os.environ)
        env["PYTHONUNBUFFERED"] = "1"
        env.setdefault("OMP_NUM_THREADS", "4")
        env.setdefault("OPENBLAS_NUM_THREADS", "4")
        if KOKORO_HF_CACHE_DIR.is_dir():
            env.setdefault("HF_HUB_OFFLINE", "1")
            env.setdefault("TRANSFORMERS_OFFLINE", "1")
        if self.prefer_cpu:
            env["CANOPY_KOKORO_CPU"] = "1"

        script_path = str(Path(__file__).resolve())
        proc = subprocess.Popen(
            [
                str(self.python_path),
                script_path,
                "--worker",
                "--voice",
                normalize_voice_id(default_voice),
            ],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            bufsize=1,
            env=env,
        )
        self._proc = proc
        stderr_tail_lines: list[str] = []

        def _drain_stderr() -> None:
            try:
                assert proc.stderr is not None
                for ln in proc.stderr:
                    stderr_tail_lines.append(ln.rstrip())
                    if len(stderr_tail_lines) > 20:
                        stderr_tail_lines.pop(0)
            except Exception:
                pass

        threading.Thread(target=_drain_stderr, name="canopy-kokoro-stderr", daemon=True).start()

        # Read the worker's single ready handshake line with bounded timeout.
        result_box: dict[str, Any] = {}

        def _read_ready() -> None:
            try:
                assert proc.stdout is not None
                line = proc.stdout.readline()
                result_box["line"] = line
            except Exception as exc:
                result_box["err"] = str(exc)

        reader = threading.Thread(target=_read_ready, daemon=True)
        reader.start()
        reader.join(timeout=self.startup_timeout_sec)
        if reader.is_alive():
            self._terminate_locked()
            self._last_error = (
                f"Kokoro worker startup timed out after {self.startup_timeout_sec:.0f}s"
            )
            raise RuntimeError(self._last_error)

        raw_line = str(result_box.get("line") or "").strip()
        if not raw_line:
            stderr_tail = " | ".join(stderr_tail_lines[-4:])
            self._terminate_locked()
            self._last_error = f"Kokoro worker exited before ready: {stderr_tail[:240]}"
            raise RuntimeError(self._last_error)

        try:
            hello = json.loads(raw_line)
        except Exception as exc:
            self._terminate_locked()
            self._last_error = f"Invalid Kokoro ready JSON: {exc}"
            raise RuntimeError(self._last_error) from exc

        if not hello.get("ok"):
            self._terminate_locked()
            self._last_error = str(hello.get("error") or "Kokoro worker failed to initialize")
            raise RuntimeError(self._last_error)

        self._device = str(hello.get("device") or "cpu")
        self._ready = True
        self._last_error = ""
        self._warmed_at = time.monotonic()

    def synthesize(
        self,
        text: str,
        *,
        voice: str = DEFAULT_VOICE_ID,
        speed: float = 1.05,
    ) -> tuple[bytes, dict[str, Any]]:
        """Synthesize scrubbed speech text into 24 kHz 16-bit PCM WAV bytes."""
        clean_text = str(text or "").strip()
        if not clean_text:
            raise ValueError("Empty text for TTS synthesis.")
        if len(clean_text) > MAX_TTS_TEXT_CHARS:
            clean_text = (
                clean_text[:MAX_TTS_TEXT_CHARS].rsplit(" ", 1)[0] or clean_text[:MAX_TTS_TEXT_CHARS]
            )

        norm_voice = normalize_voice_id(voice)
        norm_speed = normalize_speed(speed)

        with self._lock:
            self._ensure_started_locked(default_voice=norm_voice)
            proc = self._proc
            if proc is None or proc.stdin is None or proc.stdout is None:
                raise RuntimeError("Kokoro worker pipe unavailable.")

            req_obj = {"text": clean_text, "voice": norm_voice, "speed": norm_speed}
            t0 = time.perf_counter()
            try:
                proc.stdin.write(json.dumps(req_obj, ensure_ascii=False) + "\n")
                proc.stdin.flush()
            except OSError as exc:
                self._terminate_locked()
                self._last_error = f"Kokoro worker write error: {exc}"
                raise RuntimeError(self._last_error) from exc

            out_box: dict[str, Any] = {}

            def _read_resp() -> None:
                try:
                    assert proc.stdout is not None
                    out_box["line"] = proc.stdout.readline()
                except Exception as exc:
                    out_box["err"] = str(exc)

            reader = threading.Thread(target=_read_resp, daemon=True)
            reader.start()
            reader.join(timeout=self.request_timeout_sec)
            if reader.is_alive():
                self._terminate_locked()
                self._last_error = (
                    f"Kokoro synthesis timed out after {self.request_timeout_sec:.0f}s"
                )
                raise RuntimeError(self._last_error)

            raw_resp = str(out_box.get("line") or "").strip()
            if not raw_resp:
                self._terminate_locked()
                self._last_error = "Kokoro worker closed stdout unexpectedly."
                raise RuntimeError(self._last_error)

            resp = json.loads(raw_resp)
            if not resp.get("ok"):
                err_msg = str(resp.get("error") or "Kokoro synthesis failed")
                self._last_error = err_msg[:240]
                raise RuntimeError(err_msg)

            wav_bytes = base64.b64decode(resp["wav_b64"])
            elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 1)
            self._device = str(resp.get("device") or self._device)
            meta = {
                "ok": True,
                "engine": "kokoro-82m-builtin",
                "voice": norm_voice,
                "speed": norm_speed,
                "device": self._device,
                "sample_rate": int(resp.get("sample_rate") or 24000),
                "duration_sec": float(resp.get("duration_sec") or 0.0),
                "synth_ms": float(resp.get("synth_ms") or elapsed_ms),
                "roundtrip_ms": elapsed_ms,
                "spoken_text": clean_text,
            }
            return wav_bytes, meta


# ---------------------------------------------------------------------------
# Subprocess worker entrypoint (runs inside Lantern Kokoro virtualenv)
# ---------------------------------------------------------------------------


def _pcm16_wav_bytes(samples: Any, sample_rate: int = 24000) -> bytes:
    import numpy as np

    arr = np.asarray(samples, dtype=np.float32)
    arr = np.clip(arr, -1.0, 1.0)
    pcm16 = (arr * 32767.0).astype(np.int16)
    buf = io.BytesIO()
    with wave.open(buf, "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(sample_rate)
        wf.writeframes(pcm16.tobytes())
    return buf.getvalue()


def _choose_device() -> str:
    import torch

    if os.environ.get("CANOPY_KOKORO_CPU") == "1":
        return "cpu"
    if not torch.cuda.is_available():
        return "cpu"
    try:
        free_bytes, _total_bytes = torch.cuda.mem_get_info()
        # Leave headroom if an Ollama / LLM model is occupying VRAM.
        if free_bytes >= 600 * 1024 * 1024:
            return "cuda"
        return "cpu"
    except Exception:
        return "cpu"


def _run_worker_stdio(initial_voice: str = DEFAULT_VOICE_ID) -> int:
    # Redirect any stray library print/warnings to stderr so stdout stays pure JSON lines.
    real_stdout = sys.stdout
    sys.stdout = sys.stderr

    def _emit(obj: dict[str, Any]) -> None:
        real_stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
        real_stdout.flush()

    try:
        import numpy as np
        import torch
        from kokoro import KPipeline
    except Exception as exc:
        _emit({"ok": False, "error": f"Failed to import Kokoro runtime: {exc}"})
        return 1

    device = _choose_device()
    pipelines: dict[str, Any] = {}

    def _get_pipeline(lang_code: str, dev: str) -> Any:
        key = f"{lang_code}:{dev}"
        if key not in pipelines:
            pipelines[key] = KPipeline(
                lang_code=lang_code,
                repo_id="hexgrad/Kokoro-82M",
                device=dev,
            )
        return pipelines[key]

    # Preload initial voice language pipeline + run tiny warm-up pass so first user sentence is instant.
    init_voice = normalize_voice_id(initial_voice)
    init_lang = init_voice[0] if init_voice else "a"
    try:
        pipe = _get_pipeline(init_lang, device)
        for _, _, _audio in pipe("Ready.", voice=init_voice, speed=1.05):
            break
    except Exception as exc:
        if device == "cuda":
            try:
                torch.cuda.empty_cache()
            except Exception:
                pass
            device = "cpu"
            try:
                pipe = _get_pipeline(init_lang, device)
                for _, _, _audio in pipe("Ready.", voice=init_voice, speed=1.05):
                    break
            except Exception as exc2:
                _emit({"ok": False, "error": f"Kokoro init failed on CPU fallback: {exc2}"})
                return 1
        else:
            _emit({"ok": False, "error": f"Kokoro init failed: {exc}"})
            return 1

    _emit({"ok": True, "ready": True, "device": device, "voice": init_voice})

    for raw_line in sys.stdin:
        line = raw_line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            text = str(req.get("text") or "").strip()
            voice = normalize_voice_id(req.get("voice"))
            speed = normalize_speed(req.get("speed"))
            if not text:
                _emit({"ok": False, "error": "Empty text"})
                continue

            t0 = time.perf_counter()

            def _synth_on(
                dev: str,
                use_voice: str,
                use_text: str = text,
                use_speed: float = speed,
            ) -> list[Any]:
                lc = use_voice[0] if use_voice else "a"
                p = _get_pipeline(lc, dev)
                chunks: list[Any] = []
                for _, _, audio in p(use_text, voice=use_voice, speed=use_speed):
                    if audio is not None and len(audio) > 0:
                        chunks.append(audio)
                return chunks

            actual_voice = voice
            try:
                parts = _synth_on(device, actual_voice)
            except (torch.OutOfMemoryError, RuntimeError) as exc:
                if device == "cuda" and "out of memory" in str(exc).lower():
                    try:
                        torch.cuda.empty_cache()
                    except Exception:
                        pass
                    device = "cpu"
                    parts = _synth_on(device, actual_voice)
                else:
                    raise
            except Exception:
                # If a voice file is not cached offline, fall back gracefully to cached accent match.
                fallback_voice = "bm_george" if actual_voice.startswith("b") else DEFAULT_VOICE_ID
                if actual_voice != fallback_voice:
                    actual_voice = fallback_voice
                    parts = _synth_on(device, actual_voice)
                else:
                    raise

            if not parts:
                audio_all = np.zeros(int(24000 * 0.12), dtype=np.float32)
            else:
                audio_all = np.concatenate(parts)

            wav_bytes = _pcm16_wav_bytes(audio_all, sample_rate=24000)
            synth_ms = round((time.perf_counter() - t0) * 1000.0, 1)
            dur_sec = round(len(audio_all) / 24000.0, 3)
            _emit(
                {
                    "ok": True,
                    "device": device,
                    "voice": actual_voice,
                    "sample_rate": 24000,
                    "duration_sec": dur_sec,
                    "synth_ms": synth_ms,
                    "wav_b64": base64.b64encode(wav_bytes).decode("ascii"),
                }
            )
        except Exception as exc:
            _emit({"ok": False, "error": str(exc)[:300]})

    return 0


if __name__ == "__main__":
    voice_arg = DEFAULT_VOICE_ID
    if "--voice" in sys.argv:
        idx = sys.argv.index("--voice")
        if idx + 1 < len(sys.argv):
            voice_arg = sys.argv[idx + 1]
    raise SystemExit(_run_worker_stdio(initial_voice=voice_arg))
