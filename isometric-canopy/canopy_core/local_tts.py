"""
Built-in Warm Local TTS Engine Manager for Canopy.

Supports configurable local engines via `CANOPY_TTS_ENGINE=chatterbox|kokoro|orpheus|auto`:
  - `chatterbox` (default when configured): Unquantized Western MIT Chatterbox 500M
    (`exaggeration=0.80, cfg_weight=0.48`, conditioned on the permanent Anime-Tara
    reference WAV at `~/.local/share/opendaisugi/canopy/voices/chatterbox_anime_tara_ref.wav`
    or `CANOPY_TTS_REF_WAV`), with warm-model caching, sentence-by-sentence streaming,
    ITU-R BS.1770 `-16 LUFS` peak-safe loudness normalization (zero clipping), and
    automatic idle VRAM unload (`CANOPY_TTS_IDLE_UNLOAD_SEC`, default 600s).
  - `kokoro`: Warm local Kokoro-82M subprocess worker (`CANOPY_KOKORO_PYTHON`).
  - `orpheus`: Optional local OpenAI-compatible / Orpheus HTTP endpoint (`CANOPY_ORPHEUS_URL`).

Zero external TCP ports are opened by the built-in subprocess workers: each communicates
via newline-delimited JSON over stdin/stdout and shuts down cleanly with the daemon or
after the configured idle VRAM timeout.
"""

from __future__ import annotations

import base64
import io
import json
import math
import os
import queue
import re
import shutil
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
import wave
from pathlib import Path
from typing import Any, Iterator

DEFAULT_KOKORO_PYTHON = (
    Path(os.environ.get("CANOPY_KOKORO_PYTHON", ""))
    if os.environ.get("CANOPY_KOKORO_PYTHON")
    else Path("/nonexistent/kokoro-python")
)
KOKORO_HF_CACHE_DIR = Path.home() / ".cache" / "huggingface" / "hub" / "models--hexgrad--Kokoro-82M"
MAX_TTS_TEXT_CHARS = 2400

DEFAULT_CHATTERBOX_VOICE_ID = "anime_tara"
DEFAULT_CHATTERBOX_EXAG = 0.80
DEFAULT_CHATTERBOX_CFG = 0.48
DEFAULT_CHATTERBOX_TEMP = 0.78
DEFAULT_IDLE_UNLOAD_SEC = 600.0
DEFAULT_TARGET_LUFS = -16.0
DEFAULT_PEAK_DBFS = -1.0

CHATTERBOX_VOICES: list[dict[str, str]] = [
    {
        "id": DEFAULT_CHATTERBOX_VOICE_ID,
        "label": "Anime Tara (Chatterbox 500M)",
        "accent": "US",
        "lang": "a",
        "engine": "chatterbox",
    },
]

BUILTIN_VOICES: list[dict[str, str]] = [
    {"id": "af_heart", "label": "Heart", "accent": "US", "lang": "a", "engine": "kokoro"},
    {"id": "am_michael", "label": "Michael", "accent": "US", "lang": "a", "engine": "kokoro"},
    {"id": "bf_emma", "label": "Emma", "accent": "UK", "lang": "b", "engine": "kokoro"},
    {"id": "bm_george", "label": "George", "accent": "UK", "lang": "b", "engine": "kokoro"},
]
VALID_VOICE_RE = re.compile(r"^[ab][fm]_[a-z0-9_]{2,24}$")
DEFAULT_VOICE_ID = "af_heart"
VALID_ENGINES = ("auto", "chatterbox", "kokoro", "orpheus")


def resolve_tts_engine(explicit: str | None = None) -> str:
    raw = str(explicit or os.environ.get("CANOPY_TTS_ENGINE") or "auto").strip().lower()
    if raw in ("chatterbox-500m", "chatterbox500m", "cb"):
        return "chatterbox"
    if raw in ("kokoro-82m", "kokoro-82m-builtin"):
        return "kokoro"
    if raw in ("orpheus-3b", "orpheus3b"):
        return "orpheus"
    if raw in VALID_ENGINES:
        return raw
    return "auto"


def resolve_idle_unload_sec(explicit: float | None = None) -> float:
    if explicit is not None:
        try:
            return max(0.0, float(explicit))
        except (TypeError, ValueError):
            return DEFAULT_IDLE_UNLOAD_SEC
    raw = os.environ.get("CANOPY_TTS_IDLE_UNLOAD_SEC", "").strip()
    if raw:
        try:
            return max(0.0, float(raw))
        except ValueError:
            pass
    return DEFAULT_IDLE_UNLOAD_SEC


def resolve_kokoro_python(explicit: str | Path | None = None) -> Path:
    if explicit:
        return Path(explicit).expanduser()
    env_py = os.environ.get("CANOPY_KOKORO_PYTHON", "").strip()
    if env_py:
        return Path(env_py).expanduser()
    return DEFAULT_KOKORO_PYTHON


def resolve_chatterbox_python(explicit: str | Path | None = None) -> Path:
    if explicit:
        return Path(explicit).expanduser()
    env_py = os.environ.get("CANOPY_CHATTERBOX_PYTHON", "").strip()
    if env_py:
        return Path(env_py).expanduser()
    return Path("/nonexistent/chatterbox-python")


def resolve_chatterbox_model_dir(explicit: str | Path | None = None) -> Path | None:
    if explicit:
        return Path(explicit).expanduser()
    env_dir = os.environ.get("CANOPY_CHATTERBOX_MODEL_DIR", "").strip()
    if env_dir:
        return Path(env_dir).expanduser()
    return None


def resolve_chatterbox_ref_wav(
    explicit: str | Path | None = None,
    *,
    home_dir: Path | None = None,
) -> Path:
    if explicit:
        return Path(explicit).expanduser()
    env_ref = os.environ.get("CANOPY_TTS_REF_WAV", "").strip()
    if env_ref:
        return Path(env_ref).expanduser()
    base_home = Path(home_dir).expanduser() if home_dir is not None else Path.home()
    return (
        base_home
        / ".local"
        / "share"
        / "opendaisugi"
        / "canopy"
        / "voices"
        / "chatterbox_anime_tara_ref.wav"
    )


def resolve_orpheus_url(explicit: str | None = None) -> str:
    raw = str(explicit or os.environ.get("CANOPY_ORPHEUS_URL") or "").strip()
    return raw.rstrip("/")


def _venv_has_package(python_path: Path, package_name: str) -> bool:
    if not python_path.is_file() or not os.access(python_path, os.X_OK):
        return False
    venv_root = python_path.parent.parent
    lib_dir = venv_root / "lib"
    if not lib_dir.is_dir():
        return False
    try:
        for child in lib_dir.iterdir():
            if (child / "site-packages" / package_name).is_dir():
                return True
    except OSError:
        return False
    return False


def is_local_kokoro_available(python_path: str | Path | None = None) -> bool:
    """Fast (<1 ms) filesystem check proving the local Kokoro venv is installed."""
    return _venv_has_package(resolve_kokoro_python(python_path), "kokoro")


def is_local_chatterbox_available(
    python_path: str | Path | None = None,
    ref_wav: str | Path | None = None,
    model_dir: str | Path | None = None,
    *,
    home_dir: Path | None = None,
) -> bool:
    """Fast (<1 ms) filesystem check proving Chatterbox 500M venv + ref WAV are installed."""
    py = resolve_chatterbox_python(python_path)
    if not _venv_has_package(py, "chatterbox"):
        return False
    ref = resolve_chatterbox_ref_wav(ref_wav, home_dir=home_dir)
    if not ref.is_file():
        return False
    mdir = resolve_chatterbox_model_dir(model_dir)
    if mdir is not None and not mdir.is_dir():
        return False
    return True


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


def normalize_chatterbox_voice_id(voice: str | None) -> str:
    raw = str(voice or DEFAULT_CHATTERBOX_VOICE_ID).strip().lower()
    if raw in ("", "default", "tara", "anime_tara", "anime-tara", "chatterbox", "af_heart"):
        return DEFAULT_CHATTERBOX_VOICE_ID
    return re.sub(r"[^a-z0-9_-]", "", raw)[:32] or DEFAULT_CHATTERBOX_VOICE_ID


def normalize_speed(speed: Any) -> float:
    try:
        val = float(speed)
    except (TypeError, ValueError):
        return 1.05
    if val != val:  # NaN guard
        return 1.05
    return max(0.6, min(2.0, round(val, 2)))


def normalize_exaggeration(val: Any) -> float:
    try:
        num = float(val)
    except (TypeError, ValueError):
        return DEFAULT_CHATTERBOX_EXAG
    if num != num:
        return DEFAULT_CHATTERBOX_EXAG
    return max(0.0, min(1.5, round(num, 3)))


def normalize_cfg_weight(val: Any) -> float:
    try:
        num = float(val)
    except (TypeError, ValueError):
        return DEFAULT_CHATTERBOX_CFG
    if num != num:
        return DEFAULT_CHATTERBOX_CFG
    return max(0.0, min(1.0, round(num, 3)))


def normalize_temperature(val: Any) -> float:
    try:
        num = float(val)
    except (TypeError, ValueError):
        return DEFAULT_CHATTERBOX_TEMP
    if num != num:
        return DEFAULT_CHATTERBOX_TEMP
    return max(0.1, min(1.5, round(num, 3)))


# ---------------------------------------------------------------------------
# Natural sentence & clause splitter for low-TTFA sentence streaming
# ---------------------------------------------------------------------------

_ABBREV_RE = re.compile(
    r"\b(?:Mr|Mrs|Ms|Dr|Prof|Sr|Jr|St|Mt|vs|etc|e\.g|i\.e|U\.S|U\.K)\.",
    re.IGNORECASE,
)
_SENTENCE_SPLIT_RE = re.compile(r"(?<=[.!?])\s+(?=[A-Z0-9\"'(])|(?<=[.!?])\s+$|\n+")
_CLAUSE_SPLIT_RE = re.compile(r"(?<=[,;:])\s+|\s+-\s+")


def _split_long_clause(text: str, max_chars: int, *, prefer_early: bool = False) -> list[str]:
    """Split a long sentence on natural punctuation/clause boundaries without breaking words."""
    s = text.strip()
    if len(s) <= max_chars:
        return [s] if s else []

    out: list[str] = []
    remaining = s
    first = True
    while remaining:
        limit = max_chars if not first or not prefer_early else max_chars
        if len(remaining) <= limit:
            out.append(remaining.strip())
            break
        window = remaining[: limit + 1]
        cut = -1
        # Prefer clause punctuation (comma, semicolon, colon) in the sweet spot.
        min_pos = max(24, limit // 3)
        for m in _CLAUSE_SPLIT_RE.finditer(window):
            if m.start() >= min_pos:
                cut = m.end()
                if prefer_early and first:
                    break
        if cut < min_pos:
            # Prefer conjunction boundary (" and ", " but ", " so ", " because ").
            for conj in (" and ", " but ", " so ", " because ", " while ", " when "):
                idx = window.rfind(conj, min_pos)
                if idx >= min_pos:
                    cut = idx
                    break
        if cut < min_pos:
            sp = window.rfind(" ")
            cut = sp if sp >= 16 else limit
        piece = remaining[:cut].strip()
        remaining = remaining[cut:].strip()
        if piece:
            out.append(piece)
        first = False
    return out


def split_speech_sentences(
    text: str,
    *,
    max_first_chars: int = 95,
    max_chunk_chars: int = 220,
) -> list[str]:
    """
    Split scrubbed speech text into natural sentences/clauses for streaming TTS.

    Keeps the opening chunk short (<= `max_first_chars`) so Chatterbox 500M returns
    first audio in ~1.0-1.5s, while subsequent chunks are full natural sentences
    synthesized faster than real-time in the background for gapless playback.
    """
    clean = re.sub(r"\s+", " ", str(text or "")).strip()
    if not clean:
        return []
    if len(clean) > MAX_TTS_TEXT_CHARS:
        clean = clean[:MAX_TTS_TEXT_CHARS].rsplit(" ", 1)[0] or clean[:MAX_TTS_TEXT_CHARS]

    # Protect abbreviations and decimal numbers from false sentence splits.
    protected = clean
    tokens: list[tuple[str, str]] = []

    def _stash(match: re.Match[str]) -> str:
        tok = f"__ABBR{len(tokens)}__"
        tokens.append((tok, match.group(0)))
        return tok

    protected = _ABBREV_RE.sub(_stash, protected)
    protected = re.sub(r"(?<=\d)\.(?=\d)", "__DOT__", protected)

    raw_parts = [p.strip() for p in _SENTENCE_SPLIT_RE.split(protected) if p and p.strip()]
    sentences: list[str] = []
    for part in raw_parts:
        restored = part.replace("__DOT__", ".")
        for tok, orig in tokens:
            restored = restored.replace(tok, orig)
        restored = restored.strip()
        if restored:
            sentences.append(restored)

    if not sentences:
        return [clean]

    chunks: list[str] = []
    for idx, sent in enumerate(sentences):
        if idx == 0 and len(sent) > max_first_chars:
            parts = _split_long_clause(sent, max_first_chars, prefer_early=True)
            if parts:
                chunks.append(parts[0])
                tail = " ".join(parts[1:]).strip()
                if tail:
                    chunks.extend(_split_long_clause(tail, max_chunk_chars, prefer_early=False))
        elif len(sent) > max_chunk_chars:
            chunks.extend(_split_long_clause(sent, max_chunk_chars, prefer_early=False))
        else:
            chunks.append(sent)

    # Merge tiny fragments into neighbors so Chatterbox always has crisp prosody
    # while keeping chunk 0 snappy (~1.0-1.5s TTFA).
    merged: list[str] = []
    for ch in chunks:
        if len(merged) == 1 and len(merged[0]) < 36 and len(merged[0]) + 1 + len(ch) <= 135:
            merged[0] = f"{merged[0]} {ch}"
        elif len(merged) >= 2 and len(ch) < 28 and len(merged[-1]) + 1 + len(ch) <= max_chunk_chars:
            merged[-1] = f"{merged[-1]} {ch}"
        else:
            merged.append(ch)
    return merged


# ---------------------------------------------------------------------------
# Audio helpers: WAV concatenation & optional MP3 encoding
# ---------------------------------------------------------------------------


def concat_wav_chunks(wav_chunks: list[bytes], *, gap_ms: int = 45) -> bytes:
    """Concatenate mono 16-bit PCM WAV chunks cleanly with a tiny natural breath gap."""
    valid = [w for w in wav_chunks if w]
    if not valid:
        raise ValueError("No WAV chunks to concatenate.")
    if len(valid) == 1:
        return valid[0]

    frames: list[bytes] = []
    sr = 24000
    nch = 1
    sw = 2
    for idx, blob in enumerate(valid):
        with wave.open(io.BytesIO(blob), "rb") as wf:
            if idx == 0:
                sr = wf.getframerate()
                nch = wf.getnchannels()
                sw = wf.getsampwidth()
            frames.append(wf.readframes(wf.getnframes()))
            if gap_ms > 0 and idx + 1 < len(valid):
                silence_frames = int(sr * (gap_ms / 1000.0))
                frames.append(b"\x00" * (silence_frames * nch * sw))

    out = io.BytesIO()
    with wave.open(out, "wb") as wf:
        wf.setnchannels(nch)
        wf.setsampwidth(sw)
        wf.setframerate(sr)
        wf.writeframes(b"".join(frames))
    return out.getvalue()


def wav_to_mp3_bytes(wav_bytes: bytes, *, bitrate: str = "192k") -> bytes:
    """Convert WAV bytes to MP3 via ffmpeg if available; raises RuntimeError if unavailable."""
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        raise RuntimeError("ffmpeg is not installed for MP3 encoding.")
    proc = subprocess.run(
        [
            ffmpeg,
            "-hide_banner",
            "-loglevel",
            "error",
            "-f",
            "wav",
            "-i",
            "pipe:0",
            "-vn",
            "-c:a",
            "libmp3lame",
            "-b:a",
            bitrate,
            "-f",
            "mp3",
            "pipe:1",
        ],
        input=wav_bytes,
        capture_output=True,
        timeout=20.0,
        check=False,
    )
    if proc.returncode != 0 or not proc.stdout:
        raise RuntimeError(
            f"ffmpeg MP3 encode failed: {proc.stderr.decode('utf-8', errors='replace')[:180]}"
        )
    return proc.stdout


# ---------------------------------------------------------------------------
# Persistent Warm Local Kokoro-82M Subprocess Worker (backward-compatible)
# ---------------------------------------------------------------------------


class LocalKokoroWorker:
    """Thread-safe manager for one persistent warm Kokoro-82M subprocess."""

    def __init__(
        self,
        *,
        python_path: str | Path | None = None,
        prefer_cpu: bool = False,
        startup_timeout_sec: float = 240.0,
        request_timeout_sec: float = 35.0,
        idle_unload_sec: float | None = None,
    ) -> None:
        self.python_path = resolve_kokoro_python(python_path)
        self.prefer_cpu = bool(prefer_cpu)
        self.startup_timeout_sec = float(startup_timeout_sec)
        self.request_timeout_sec = float(request_timeout_sec)
        self.idle_unload_sec = resolve_idle_unload_sec(idle_unload_sec)
        self._lock = threading.Lock()
        self._proc: subprocess.Popen[str] | None = None
        self._device: str = "unknown"
        self._ready: bool = False
        self._warming: bool = False
        self._last_error: str = ""
        self._warmed_at: float = 0.0
        self._last_used_at: float = 0.0

    def available(self) -> bool:
        return is_local_kokoro_available(self.python_path)

    def is_running(self) -> bool:
        proc = self._proc
        return proc is not None and proc.poll() is None and self._ready

    def status(self) -> dict[str, Any]:
        avail = self.available()
        running = self.is_running()
        idle_s = round(max(0.0, time.monotonic() - self._last_used_at), 1) if running else 0.0
        return {
            "available": avail,
            "engine": "kokoro-82m-builtin" if avail else "browser-speech-synthesis",
            "warmed": running,
            "warming": self._warming,
            "vram_loaded": bool(running and self._device == "cuda"),
            "device": self._device if running else "idle",
            "idle_unload_sec": self.idle_unload_sec,
            "idle_seconds": idle_s,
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

    def unload(self) -> bool:
        with self._lock:
            was_running = self.is_running()
            self._terminate_locked()
            return was_running

    def shutdown(self) -> None:
        self.unload()

    def _ensure_started_locked(self, *, default_voice: str = DEFAULT_VOICE_ID) -> None:
        if self._proc is not None and self._proc.poll() is None and self._ready:
            return
        self._terminate_locked()
        if not self.available():
            raise RuntimeError(f"Local Kokoro venv not found at {self.python_path}")

        env = dict(os.environ)
        env["PYTHONUNBUFFERED"] = "1"
        env["TQDM_DISABLE"] = "1"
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
        now = time.monotonic()
        self._warmed_at = now
        self._last_used_at = now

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
            self._last_used_at = time.monotonic()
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
# Persistent Warm Local Chatterbox 500M Worker (Western MIT, exag=0.80, cfg=0.48)
# ---------------------------------------------------------------------------


class LocalChatterboxWorker:
    """
    Thread-safe warm subprocess worker for unquantized Western MIT Chatterbox 500M.

    Features:
      - Preloads Chatterbox 500M on CUDA and precomputes speaker conditionals for
        the configured Western Anime-Tara reference WAV (`exag=0.80, cfg=0.48`).
      - Automatic idle VRAM auto-unload watchdog: after `idle_unload_sec` (default
        600s / 10 min) of inactivity, cleanly unloads & terminates the worker so
        GPU VRAM returns to 0 MiB used by TTS, and transparently restarts on next use.
      - Fast sentence-by-sentence synthesis with `-16 LUFS` peak-safe normalization.
    """

    def __init__(
        self,
        *,
        python_path: str | Path | None = None,
        model_dir: str | Path | None = None,
        ref_wav: str | Path | None = None,
        home_dir: Path | None = None,
        exaggeration: float | None = None,
        cfg_weight: float | None = None,
        temperature: float | None = None,
        idle_unload_sec: float | None = None,
        startup_timeout_sec: float = 240.0,
        request_timeout_sec: float = 90.0,
    ) -> None:
        self.python_path = resolve_chatterbox_python(python_path)
        self.model_dir = resolve_chatterbox_model_dir(model_dir)
        self.ref_wav = resolve_chatterbox_ref_wav(ref_wav, home_dir=home_dir)
        self.exaggeration = normalize_exaggeration(
            exaggeration
            if exaggeration is not None
            else os.environ.get("CANOPY_TTS_EXAGGERATION", DEFAULT_CHATTERBOX_EXAG)
        )
        self.cfg_weight = normalize_cfg_weight(
            cfg_weight
            if cfg_weight is not None
            else os.environ.get("CANOPY_TTS_CFG_WEIGHT", DEFAULT_CHATTERBOX_CFG)
        )
        self.temperature = normalize_temperature(
            temperature
            if temperature is not None
            else os.environ.get("CANOPY_TTS_TEMPERATURE", DEFAULT_CHATTERBOX_TEMP)
        )
        self.idle_unload_sec = resolve_idle_unload_sec(idle_unload_sec)
        self.startup_timeout_sec = float(startup_timeout_sec)
        self.request_timeout_sec = float(request_timeout_sec)

        self._lock = threading.Lock()
        self._proc: subprocess.Popen[str] | None = None
        self._device: str = "idle"
        self._ready: bool = False
        self._warming: bool = False
        self._last_error: str = ""
        self._warmed_at: float = 0.0
        self._last_used_at: float = 0.0
        self._unload_count: int = 0
        self._watchdog_stop = threading.Event()
        self._watchdog_thread: threading.Thread | None = None

    def available(self) -> bool:
        return is_local_chatterbox_available(
            self.python_path,
            self.ref_wav,
            self.model_dir,
        )

    def is_running(self) -> bool:
        proc = self._proc
        return proc is not None and proc.poll() is None and self._ready

    def status(self) -> dict[str, Any]:
        avail = self.available()
        running = self.is_running()
        idle_s = round(max(0.0, time.monotonic() - self._last_used_at), 1) if running else 0.0
        return {
            "available": avail,
            "engine": "chatterbox-500m" if avail else "browser-speech-synthesis",
            "warmed": running,
            "warming": self._warming,
            "vram_loaded": bool(running and self._device == "cuda"),
            "device": self._device if running else "idle",
            "idle_unload_sec": self.idle_unload_sec,
            "idle_seconds": idle_s,
            "unload_count": self._unload_count,
            "ref_wav_ready": self.ref_wav.is_file(),
            "ref_wav_name": self.ref_wav.name,
            "params": {
                "exaggeration": self.exaggeration,
                "cfg_weight": self.cfg_weight,
                "temperature": self.temperature,
            },
            "voices": list(CHATTERBOX_VOICES),
            "default_voice": DEFAULT_CHATTERBOX_VOICE_ID,
            "last_error": self._last_error,
        }

    def _start_watchdog_locked(self) -> None:
        if self.idle_unload_sec <= 0:
            return
        if self._watchdog_thread is not None and self._watchdog_thread.is_alive():
            return
        self._watchdog_stop.clear()

        def _watch() -> None:
            poll = min(15.0, max(0.5, self.idle_unload_sec / 4.0))
            while not self._watchdog_stop.wait(poll):
                if not self.is_running():
                    return
                idle = time.monotonic() - self._last_used_at
                if idle < self.idle_unload_sec:
                    continue
                if self._lock.acquire(blocking=False):
                    try:
                        if self.is_running() and (
                            time.monotonic() - self._last_used_at >= self.idle_unload_sec
                        ):
                            self._unload_count += 1
                            self._terminate_locked(send_unload=True)
                            return
                    finally:
                        self._lock.release()

        self._watchdog_thread = threading.Thread(
            target=_watch, name="canopy-chatterbox-idle", daemon=True
        )
        self._watchdog_thread.start()

    def warm_async(self) -> None:
        if not self.available() or self.is_running() or self._warming:
            return
        self._warming = True

        def _bg() -> None:
            try:
                with self._lock:
                    self._ensure_started_locked()
            except Exception as exc:
                self._last_error = str(exc)[:240]
            finally:
                self._warming = False

        threading.Thread(target=_bg, name="canopy-chatterbox-warm", daemon=True).start()

    def _terminate_locked(self, *, send_unload: bool = False) -> None:
        proc = self._proc
        self._proc = None
        self._ready = False
        self._device = "idle"
        if proc is None:
            return
        if send_unload and proc.poll() is None and proc.stdin is not None:
            try:
                proc.stdin.write(json.dumps({"cmd": "unload"}) + "\n")
                proc.stdin.flush()
            except Exception:
                pass
        try:
            if proc.stdin:
                proc.stdin.close()
        except Exception:
            pass
        try:
            if proc.poll() is None:
                try:
                    proc.wait(timeout=3.0)
                except subprocess.TimeoutExpired:
                    proc.terminate()
                    try:
                        proc.wait(timeout=2.0)
                    except subprocess.TimeoutExpired:
                        proc.kill()
                        proc.wait(timeout=2.0)
        except Exception:
            pass

    def unload(self) -> bool:
        """Immediately unload Chatterbox 500M and release 100% of GPU VRAM."""
        self._watchdog_stop.set()
        with self._lock:
            was_running = self.is_running()
            self._terminate_locked(send_unload=True)
            if was_running:
                self._unload_count += 1
            return was_running

    def shutdown(self) -> None:
        self.unload()

    def _ensure_started_locked(self) -> None:
        if self._proc is not None and self._proc.poll() is None and self._ready:
            return
        self._terminate_locked()
        if not self.available():
            raise RuntimeError(
                "Local Chatterbox 500M runtime or reference WAV is unavailable. "
                "Set CANOPY_CHATTERBOX_PYTHON and CANOPY_TTS_REF_WAV."
            )

        env = dict(os.environ)
        env["PYTHONUNBUFFERED"] = "1"
        env["TQDM_DISABLE"] = "1"
        env.setdefault("OMP_NUM_THREADS", "4")
        env.setdefault("OPENBLAS_NUM_THREADS", "4")
        if self.model_dir is not None:
            env["CANOPY_CHATTERBOX_MODEL_DIR"] = str(self.model_dir)
            env.setdefault("HF_HUB_OFFLINE", "1")
            env.setdefault("TRANSFORMERS_OFFLINE", "1")
        env["CANOPY_TTS_REF_WAV"] = str(self.ref_wav)

        script_path = str(Path(__file__).resolve())
        cmd = [
            str(self.python_path),
            script_path,
            "--chatterbox-worker",
            "--ref-wav",
            str(self.ref_wav),
            "--exaggeration",
            str(self.exaggeration),
            "--cfg-weight",
            str(self.cfg_weight),
            "--temperature",
            str(self.temperature),
        ]
        if self.model_dir is not None:
            cmd.extend(["--model-dir", str(self.model_dir)])

        proc = subprocess.Popen(
            cmd,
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
                    if len(stderr_tail_lines) > 25:
                        stderr_tail_lines.pop(0)
            except Exception:
                pass

        threading.Thread(target=_drain_stderr, name="canopy-chatterbox-stderr", daemon=True).start()

        result_box: dict[str, Any] = {}

        def _read_ready() -> None:
            try:
                assert proc.stdout is not None
                result_box["line"] = proc.stdout.readline()
            except Exception as exc:
                result_box["err"] = str(exc)

        reader = threading.Thread(target=_read_ready, daemon=True)
        reader.start()
        reader.join(timeout=self.startup_timeout_sec)
        if reader.is_alive():
            self._terminate_locked()
            self._last_error = (
                f"Chatterbox worker startup timed out after {self.startup_timeout_sec:.0f}s"
            )
            raise RuntimeError(self._last_error)

        raw_line = str(result_box.get("line") or "").strip()
        if not raw_line:
            stderr_tail = " | ".join(stderr_tail_lines[-5:])
            self._terminate_locked()
            self._last_error = f"Chatterbox worker exited before ready: {stderr_tail[:260]}"
            raise RuntimeError(self._last_error)

        try:
            hello = json.loads(raw_line)
        except Exception as exc:
            self._terminate_locked()
            self._last_error = f"Invalid Chatterbox ready JSON: {exc}"
            raise RuntimeError(self._last_error) from exc

        if not hello.get("ok"):
            self._terminate_locked()
            self._last_error = str(hello.get("error") or "Chatterbox worker failed to initialize")
            raise RuntimeError(self._last_error)

        self._device = str(hello.get("device") or "cuda")
        self._ready = True
        self._last_error = ""
        now = time.monotonic()
        self._warmed_at = now
        self._last_used_at = now
        self._start_watchdog_locked()

    def synthesize_sentence(
        self,
        sentence: str,
        *,
        voice: str = DEFAULT_CHATTERBOX_VOICE_ID,
        exaggeration: float | None = None,
        cfg_weight: float | None = None,
        temperature: float | None = None,
        seed: int | None = None,
    ) -> tuple[bytes, dict[str, Any]]:
        """Synthesize a single natural sentence into normalized -16 LUFS 24kHz PCM16 WAV."""
        clean_text = str(sentence or "").strip()
        if not clean_text:
            raise ValueError("Empty sentence for Chatterbox synthesis.")

        norm_voice = normalize_chatterbox_voice_id(voice)
        exag = self.exaggeration if exaggeration is None else normalize_exaggeration(exaggeration)
        cfg = self.cfg_weight if cfg_weight is None else normalize_cfg_weight(cfg_weight)
        temp = self.temperature if temperature is None else normalize_temperature(temperature)

        with self._lock:
            self._ensure_started_locked()
            proc = self._proc
            if proc is None or proc.stdin is None or proc.stdout is None:
                raise RuntimeError("Chatterbox worker pipe unavailable.")

            req_obj: dict[str, Any] = {
                "cmd": "synth",
                "text": clean_text,
                "voice": norm_voice,
                "exaggeration": exag,
                "cfg_weight": cfg,
                "temperature": temp,
            }
            if seed is not None:
                req_obj["seed"] = int(seed)

            t0 = time.perf_counter()
            try:
                proc.stdin.write(json.dumps(req_obj, ensure_ascii=False) + "\n")
                proc.stdin.flush()
            except OSError as exc:
                self._terminate_locked()
                self._last_error = f"Chatterbox worker write error: {exc}"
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
                    f"Chatterbox synthesis timed out after {self.request_timeout_sec:.0f}s"
                )
                raise RuntimeError(self._last_error)

            raw_resp = str(out_box.get("line") or "").strip()
            if not raw_resp:
                self._terminate_locked()
                self._last_error = "Chatterbox worker closed stdout unexpectedly."
                raise RuntimeError(self._last_error)

            resp = json.loads(raw_resp)
            if not resp.get("ok"):
                err_msg = str(resp.get("error") or "Chatterbox synthesis failed")
                self._last_error = err_msg[:240]
                raise RuntimeError(err_msg)

            wav_bytes = base64.b64decode(resp["wav_b64"])
            elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 1)
            self._device = str(resp.get("device") or self._device)
            self._last_used_at = time.monotonic()
            dur_s = float(resp.get("duration_sec") or 0.0)
            synth_ms = float(resp.get("synth_ms") or elapsed_ms)
            rtf = round((synth_ms / 1000.0) / dur_s, 4) if dur_s > 0.01 else 0.0
            meta = {
                "ok": True,
                "engine": "chatterbox-500m",
                "voice": norm_voice,
                "exaggeration": exag,
                "cfg_weight": cfg,
                "temperature": temp,
                "device": self._device,
                "sample_rate": int(resp.get("sample_rate") or 24000),
                "duration_sec": dur_s,
                "synth_ms": synth_ms,
                "roundtrip_ms": elapsed_ms,
                "rtf": rtf,
                "lufs": float(resp.get("lufs") or DEFAULT_TARGET_LUFS),
                "clipped_samples": int(resp.get("clipped_samples") or 0),
                "spoken_text": clean_text,
            }
            return wav_bytes, meta

    def synthesize(
        self,
        text: str,
        *,
        voice: str = DEFAULT_CHATTERBOX_VOICE_ID,
        speed: float = 1.0,
        exaggeration: float | None = None,
        cfg_weight: float | None = None,
        temperature: float | None = None,
    ) -> tuple[bytes, dict[str, Any]]:
        """Synthesize full text (split into natural sentences) into a single normalized WAV."""
        del speed  # Chatterbox prosody & pace come naturally from exag=0.80, cfg=0.48 + ref WAV.
        sentences = split_speech_sentences(text)
        if not sentences:
            raise ValueError("Empty text for Chatterbox synthesis.")

        t0 = time.perf_counter()
        chunks: list[bytes] = []
        total_dur = 0.0
        total_synth_ms = 0.0
        first_chunk_ms = 0.0
        last_meta: dict[str, Any] = {}
        for idx, sent in enumerate(sentences):
            wav_b, meta = self.synthesize_sentence(
                sent,
                voice=voice,
                exaggeration=exaggeration,
                cfg_weight=cfg_weight,
                temperature=temperature,
            )
            if idx == 0:
                first_chunk_ms = meta["synth_ms"]
            chunks.append(wav_b)
            total_dur += float(meta.get("duration_sec") or 0.0)
            total_synth_ms += float(meta.get("synth_ms") or 0.0)
            last_meta = meta

        merged_wav = concat_wav_chunks(chunks, gap_ms=45)
        roundtrip_ms = round((time.perf_counter() - t0) * 1000.0, 1)
        rtf = round((total_synth_ms / 1000.0) / total_dur, 4) if total_dur > 0.01 else 0.0
        out_meta = dict(last_meta)
        out_meta.update(
            {
                "duration_sec": round(total_dur, 3),
                "synth_ms": round(total_synth_ms, 1),
                "ttfa_ms": round(first_chunk_ms, 1),
                "roundtrip_ms": roundtrip_ms,
                "rtf": rtf,
                "sentence_count": len(sentences),
                "spoken_text": " ".join(sentences),
            }
        )
        return merged_wav, out_meta


# ---------------------------------------------------------------------------
# Unified Local TTS Engine Manager (`CANOPY_TTS_ENGINE=chatterbox|kokoro|orpheus`)
# ---------------------------------------------------------------------------


class LocalTTSManager:
    """
    Unified thread-safe TTS facade for Canopy supporting:
      - Chatterbox 500M (Western MIT, exag=0.80, cfg=0.48, Anime-Tara ref)
      - Kokoro-82M built-in warm subprocess
      - Optional external Orpheus / OpenAI-compatible HTTP TTS endpoint
    Provides sentence-streaming synthesis with background prefetching so sentence 1
    plays immediately while sentences 2..N synthesize ahead at ~2.15x RT.
    """

    def __init__(
        self,
        *,
        engine: str | None = None,
        chatterbox: LocalChatterboxWorker | None = None,
        kokoro: LocalKokoroWorker | None = None,
        orpheus_url: str | None = None,
        home_dir: Path | None = None,
        idle_unload_sec: float | None = None,
    ) -> None:
        self.configured_engine = resolve_tts_engine(engine)
        self.chatterbox = chatterbox or LocalChatterboxWorker(
            home_dir=home_dir,
            idle_unload_sec=idle_unload_sec,
        )
        self.kokoro = kokoro or LocalKokoroWorker(idle_unload_sec=idle_unload_sec)
        self.orpheus_url = resolve_orpheus_url(orpheus_url)

    def _active_engine(self, override: str | None = None) -> str:
        choice = resolve_tts_engine(override) if override else self.configured_engine
        if choice == "chatterbox":
            if self.chatterbox.available():
                return "chatterbox"
            if self.kokoro.available():
                return "kokoro"
            if self.orpheus_url:
                return "orpheus"
            return "none"
        if choice == "kokoro":
            if self.kokoro.available():
                return "kokoro"
            if self.chatterbox.available():
                return "chatterbox"
            if self.orpheus_url:
                return "orpheus"
            return "none"
        if choice == "orpheus":
            if self.orpheus_url:
                return "orpheus"
            if self.chatterbox.available():
                return "chatterbox"
            if self.kokoro.available():
                return "kokoro"
            return "none"
        # auto: prefer Chatterbox 500M -> Kokoro-82M -> Orpheus
        if self.chatterbox.available():
            return "chatterbox"
        if self.kokoro.available():
            return "kokoro"
        if self.orpheus_url:
            return "orpheus"
        return "none"

    def available_engines(self) -> list[str]:
        out: list[str] = []
        if self.chatterbox.available():
            out.append("chatterbox")
        if self.kokoro.available():
            out.append("kokoro")
        if self.orpheus_url:
            out.append("orpheus")
        return out

    def available(self) -> bool:
        return self._active_engine() != "none"

    def is_running(self) -> bool:
        return self.chatterbox.is_running() or self.kokoro.is_running()

    def status(self) -> dict[str, Any]:
        active = self._active_engine()
        cb_status = self.chatterbox.status()
        ko_status = self.kokoro.status()
        voices: list[dict[str, str]] = []
        if self.chatterbox.available():
            voices.extend(CHATTERBOX_VOICES)
        if self.kokoro.available() or not voices:
            voices.extend(BUILTIN_VOICES)

        if active == "chatterbox":
            primary = cb_status
            default_voice = DEFAULT_CHATTERBOX_VOICE_ID
        elif active == "kokoro":
            primary = ko_status
            default_voice = DEFAULT_VOICE_ID
        elif active == "orpheus":
            primary = {
                "available": True,
                "engine": "orpheus-3b",
                "warmed": True,
                "warming": False,
                "vram_loaded": False,
                "device": "http",
                "idle_unload_sec": 0.0,
                "idle_seconds": 0.0,
                "last_error": "",
            }
            default_voice = "tara"
        else:
            primary = {
                "available": False,
                "engine": "browser-speech-synthesis",
                "warmed": False,
                "warming": False,
                "vram_loaded": False,
                "device": "idle",
                "idle_unload_sec": self.chatterbox.idle_unload_sec,
                "idle_seconds": 0.0,
                "last_error": cb_status.get("last_error") or ko_status.get("last_error") or "",
            }
            default_voice = DEFAULT_VOICE_ID

        return {
            **primary,
            "configured_engine": self.configured_engine,
            "active_engine": active,
            "available_engines": self.available_engines(),
            "streaming": active in ("chatterbox", "kokoro", "orpheus"),
            "voices": voices,
            "default_voice": default_voice,
            "engines": {
                "chatterbox": cb_status,
                "kokoro": ko_status,
                "orpheus": {"available": bool(self.orpheus_url), "url": self.orpheus_url},
            },
        }

    def warm_async(self) -> None:
        active = self._active_engine()
        if active == "chatterbox":
            self.chatterbox.warm_async()
        elif active == "kokoro":
            self.kokoro.warm_async()

    def unload(self) -> dict[str, Any]:
        cb_unloaded = self.chatterbox.unload()
        ko_unloaded = self.kokoro.unload()
        return {
            "ok": True,
            "chatterbox_unloaded": cb_unloaded,
            "kokoro_unloaded": ko_unloaded,
            "vram_loaded": False,
        }

    def shutdown(self) -> None:
        self.chatterbox.shutdown()
        self.kokoro.shutdown()

    def _synthesize_orpheus(
        self,
        text: str,
        *,
        voice: str = "tara",
        speed: float = 1.0,
    ) -> tuple[bytes, dict[str, Any]]:
        if not self.orpheus_url:
            raise RuntimeError("CANOPY_ORPHEUS_URL is not configured.")
        payload = json.dumps(
            {
                "model": "orpheus",
                "input": text,
                "voice": voice or "tara",
                "speed": normalize_speed(speed),
                "response_format": "wav",
            }
        ).encode("utf-8")
        req = urllib.request.Request(
            f"{self.orpheus_url}/v1/audio/speech",
            data=payload,
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        t0 = time.perf_counter()
        with urllib.request.urlopen(req, timeout=30.0) as resp:
            wav_bytes = resp.read()
        elapsed_ms = round((time.perf_counter() - t0) * 1000.0, 1)
        return wav_bytes, {
            "ok": True,
            "engine": "orpheus-3b",
            "voice": voice or "tara",
            "device": "http",
            "sample_rate": 24000,
            "synth_ms": elapsed_ms,
            "roundtrip_ms": elapsed_ms,
            "spoken_text": text,
        }

    def synthesize(
        self,
        text: str,
        *,
        voice: str | None = None,
        speed: float = 1.05,
        engine: str | None = None,
        audio_format: str = "wav",
        exaggeration: float | None = None,
        cfg_weight: float | None = None,
        temperature: float | None = None,
    ) -> tuple[bytes, dict[str, Any]]:
        active = self._active_engine(engine)
        if active == "chatterbox":
            wav_bytes, meta = self.chatterbox.synthesize(
                text,
                voice=voice or DEFAULT_CHATTERBOX_VOICE_ID,
                speed=speed,
                exaggeration=exaggeration,
                cfg_weight=cfg_weight,
                temperature=temperature,
            )
        elif active == "kokoro":
            wav_bytes, meta = self.kokoro.synthesize(
                text,
                voice=voice or DEFAULT_VOICE_ID,
                speed=speed,
            )
        elif active == "orpheus":
            wav_bytes, meta = self._synthesize_orpheus(
                text,
                voice=voice or "tara",
                speed=speed,
            )
        else:
            raise RuntimeError("No local TTS engine is available on this host.")

        fmt = str(audio_format or "wav").strip().lower()
        if fmt == "mp3":
            mp3_bytes = wav_to_mp3_bytes(wav_bytes)
            meta["format"] = "mp3"
            meta["mime"] = "audio/mpeg"
            return mp3_bytes, meta
        meta["format"] = "wav"
        meta["mime"] = "audio/wav"
        return wav_bytes, meta

    def synthesize_stream(
        self,
        text: str,
        *,
        voice: str | None = None,
        speed: float = 1.05,
        engine: str | None = None,
        audio_format: str = "wav",
        exaggeration: float | None = None,
        cfg_weight: float | None = None,
        temperature: float | None = None,
        cancel_event: threading.Event | None = None,
    ) -> Iterator[dict[str, Any]]:
        """
        Yield sentence-streamed audio events with background prefetching:
          1. Yields a `plan` event immediately with split sentences and engine metadata.
          2. Synthesizes sentence 0 immediately and queues sentences 1..N in a background
             producer thread so the caller receives chunk 0 at minimum TTFA while chunk 1..N
             synthesize ahead at ~2.15x RT with zero playback gaps.
          3. Setting `cancel_event` (e.g. client barge-in / broken pipe) immediately halts
             remaining sentences.
        """
        sentences = split_speech_sentences(text)
        if not sentences:
            raise ValueError("No speakable sentences provided.")

        active = self._active_engine(engine)
        if active == "none":
            raise RuntimeError("No local TTS engine is available on this host.")

        fmt = str(audio_format or "wav").strip().lower()
        if fmt not in ("wav", "mp3"):
            fmt = "wav"

        yield {
            "type": "plan",
            "engine": "chatterbox-500m"
            if active == "chatterbox"
            else ("kokoro-82m-builtin" if active == "kokoro" else "orpheus-3b"),
            "active_engine": active,
            "total": len(sentences),
            "sentences": list(sentences),
            "format": fmt,
        }

        stop = cancel_event or threading.Event()
        buf: queue.Queue[dict[str, Any] | None] = queue.Queue(maxsize=4)

        def _produce() -> None:
            try:
                for idx, sent in enumerate(sentences):
                    if stop.is_set():
                        break
                    if active == "chatterbox":
                        audio_bytes, meta = self.chatterbox.synthesize_sentence(
                            sent,
                            voice=voice or DEFAULT_CHATTERBOX_VOICE_ID,
                            exaggeration=exaggeration,
                            cfg_weight=cfg_weight,
                            temperature=temperature,
                        )
                    elif active == "kokoro":
                        audio_bytes, meta = self.kokoro.synthesize(
                            sent,
                            voice=voice or DEFAULT_VOICE_ID,
                            speed=speed,
                        )
                    else:
                        audio_bytes, meta = self._synthesize_orpheus(
                            sent,
                            voice=voice or "tara",
                            speed=speed,
                        )
                    if stop.is_set():
                        break
                    mime = "audio/wav"
                    if fmt == "mp3":
                        audio_bytes = wav_to_mp3_bytes(audio_bytes)
                        mime = "audio/mpeg"
                    chunk_ev = {
                        "type": "chunk",
                        "index": idx,
                        "total": len(sentences),
                        "text": sent,
                        "mime": mime,
                        "format": fmt,
                        "audio_bytes": audio_bytes,
                        "meta": meta,
                    }
                    while not stop.is_set():
                        try:
                            buf.put(chunk_ev, timeout=0.2)
                            break
                        except queue.Full:
                            continue
            except Exception as exc:
                if not stop.is_set():
                    try:
                        buf.put({"type": "error", "error": str(exc)[:260]}, timeout=1.0)
                    except queue.Full:
                        pass
            finally:
                try:
                    buf.put(None, timeout=1.0)
                except queue.Full:
                    pass

        producer = threading.Thread(target=_produce, name="canopy-tts-stream", daemon=True)
        producer.start()

        try:
            while True:
                item = buf.get()
                if item is None:
                    break
                yield item
                if item.get("type") == "error":
                    break
        finally:
            stop.set()


# ---------------------------------------------------------------------------
# Subprocess Audio Normalization (-16 LUFS ITU-R BS.1770 + peak-safe limiter)
# ---------------------------------------------------------------------------


def _k_weight_biquads(sample_rate: float) -> tuple[tuple[Any, Any], tuple[Any, Any]]:
    """
    Compute ITU-R BS.1770-4 K-weighting pre-filter (high-shelf) and RLB (high-pass)
    biquad coefficients at arbitrary `sample_rate` (e.g. 24000 Hz) via bilinear transform.
    """
    import numpy as np

    fs = float(sample_rate)

    # Stage 1: High-shelf (+4 dB above ~1681.97 Hz)
    db_gain = 3.999843853973347
    f0 = 1681.974450955533
    q = 0.7071752369554196
    k = math.tan(math.pi * f0 / fs)
    vh = 10.0 ** (db_gain / 20.0)
    vb = vh**0.4996667741545416
    a0 = 1.0 + k / q + k * k
    b_shelf = np.array(
        [
            (vh + vb * k / q + k * k) / a0,
            2.0 * (k * k - vh) / a0,
            (vh - vb * k / q + k * k) / a0,
        ],
        dtype=np.float64,
    )
    a_shelf = np.array(
        [1.0, 2.0 * (k * k - 1.0) / a0, (1.0 - k / q + k * k) / a0],
        dtype=np.float64,
    )

    # Stage 2: High-pass RLB (~38.135 Hz)
    f0_hp = 38.13547087602444
    q_hp = 0.5003270373238773
    k_hp = math.tan(math.pi * f0_hp / fs)
    a0_hp = 1.0 + k_hp / q_hp + k_hp * k_hp
    b_hp = np.array([1.0, -2.0, 1.0], dtype=np.float64) / a0_hp
    a_hp = np.array(
        [1.0, 2.0 * (k_hp * k_hp - 1.0) / a0_hp, (1.0 - k_hp / q_hp + k_hp * k_hp) / a0_hp],
        dtype=np.float64,
    )
    return (b_shelf, a_shelf), (b_hp, a_hp)


def _measure_lufs(samples: Any, sample_rate: int = 24000) -> float:
    import numpy as np

    arr = np.asarray(samples, dtype=np.float64)
    if arr.size == 0:
        return -70.0
    try:
        from scipy.signal import lfilter

        (b1, a1), (b2, a2) = _k_weight_biquads(sample_rate)
        kw = lfilter(b2, a2, lfilter(b1, a1, arr))
    except Exception:
        kw = arr

    # 100ms block thresholded loudness so leading/trailing silence never skews gain.
    blk = max(1, int(sample_rate * 0.1))
    n_blk = max(1, kw.size // blk)
    trimmed = kw[: n_blk * blk].reshape(n_blk, blk)
    energies = np.mean(trimmed * trimmed, axis=1)
    abs_thresh = 10.0 ** ((-70.0 + 0.691) / 10.0)
    active_blocks = energies[energies > abs_thresh]
    if active_blocks.size == 0:
        mean_e = float(np.mean(kw * kw))
    else:
        rel_lufs = -0.691 + 10.0 * math.log10(max(float(np.mean(active_blocks)), 1e-12))
        rel_thresh = 10.0 ** (((rel_lufs - 10.0) + 0.691) / 10.0)
        loud_blocks = active_blocks[active_blocks > rel_thresh]
        mean_e = float(np.mean(loud_blocks if loud_blocks.size > 0 else active_blocks))
    if mean_e <= 1e-12:
        return -70.0
    return -0.691 + 10.0 * math.log10(mean_e)


def _normalize_lufs_peak_safe(
    samples: Any,
    sample_rate: int = 24000,
    *,
    target_lufs: float = DEFAULT_TARGET_LUFS,
    peak_dbfs: float = DEFAULT_PEAK_DBFS,
) -> tuple[Any, float, int]:
    """
    Normalize mono float audio to `-16 LUFS` with a smooth peak-safe ceiling (`-1 dBFS`),
    zero DC offset, 4ms edge fades, and strictly zero clipped samples.
    """
    import numpy as np

    arr = np.asarray(samples, dtype=np.float64).reshape(-1)
    if arr.size == 0:
        return np.zeros(int(sample_rate * 0.1), dtype=np.float32), -70.0, 0

    arr = arr - float(np.mean(arr))
    measured = _measure_lufs(arr, sample_rate)
    if measured > -60.0:
        gain_db = max(-12.0, min(18.0, target_lufs - measured))
        arr = arr * (10.0 ** (gain_db / 20.0))

    # Smooth soft-knee ceiling at peak_dbfs (-1.0 dBFS ~= 0.89125) to guarantee 0 clipping.
    ceiling = 10.0 ** (peak_dbfs / 20.0)
    knee = ceiling * 0.88
    abs_x = np.abs(arr)
    over = abs_x > knee
    if np.any(over):
        headroom = ceiling - knee
        scaled = (abs_x[over] - knee) / max(headroom, 1e-6)
        arr[over] = np.sign(arr[over]) * (knee + headroom * np.tanh(scaled))

    # Hard safety guard strictly inside [-ceiling, +ceiling].
    max_abs = float(np.max(np.abs(arr))) if arr.size else 0.0
    if max_abs > ceiling:
        arr = arr * (ceiling / max_abs)

    # 4ms raised-cosine edge fades + subtle breath margin so Bluetooth/ASR never clips onset.
    fade_n = min(int(sample_rate * 0.004), arr.size // 4)
    if fade_n > 1:
        ramp = 0.5 * (1.0 - np.cos(np.linspace(0.0, math.pi, fade_n)))
        arr[:fade_n] *= ramp
        arr[-fade_n:] *= ramp[::-1]

    pad_pre = np.zeros(int(sample_rate * 0.015), dtype=np.float64)
    pad_post = np.zeros(int(sample_rate * 0.025), dtype=np.float64)
    arr_padded = np.concatenate([pad_pre, arr, pad_post])

    out_f32 = arr_padded.astype(np.float32)
    final_lufs = round(_measure_lufs(out_f32, sample_rate), 2)
    clipped = int(np.sum(np.abs(out_f32) >= 0.9999))
    return out_f32, final_lufs, clipped


def _pcm16_wav_bytes(samples: Any, sample_rate: int = 24000) -> bytes:
    import numpy as np

    arr = np.asarray(samples, dtype=np.float32)
    arr = np.clip(arr, -1.0, 1.0)
    pcm16 = np.round(arr * 32767.0).astype(np.int16)
    buf = io.BytesIO()
    with wave.open(buf, "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(sample_rate)
        wf.writeframes(pcm16.tobytes())
    return buf.getvalue()


def _choose_device(min_free_mb: int = 600) -> str:
    import torch

    if os.environ.get("CANOPY_KOKORO_CPU") == "1" or os.environ.get("CANOPY_TTS_CPU") == "1":
        return "cpu"
    if not torch.cuda.is_available():
        return "cpu"
    try:
        free_bytes, _total_bytes = torch.cuda.mem_get_info()
        if free_bytes >= min_free_mb * 1024 * 1024:
            return "cuda"
        return "cpu"
    except Exception:
        return "cpu"


# ---------------------------------------------------------------------------
# Subprocess worker entrypoint: Kokoro-82M (`--worker`)
# ---------------------------------------------------------------------------


def _run_worker_stdio(initial_voice: str = DEFAULT_VOICE_ID) -> int:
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

    device = _choose_device(min_free_mb=600)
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
            if req.get("cmd") == "unload":
                pipelines.clear()
                if torch.cuda.is_available():
                    torch.cuda.empty_cache()
                _emit({"ok": True, "unloaded": True})
                break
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

            norm_audio, lufs, clipped = _normalize_lufs_peak_safe(audio_all, sample_rate=24000)
            wav_bytes = _pcm16_wav_bytes(norm_audio, sample_rate=24000)
            synth_ms = round((time.perf_counter() - t0) * 1000.0, 1)
            dur_sec = round(len(norm_audio) / 24000.0, 3)
            _emit(
                {
                    "ok": True,
                    "device": device,
                    "voice": actual_voice,
                    "sample_rate": 24000,
                    "duration_sec": dur_sec,
                    "synth_ms": synth_ms,
                    "lufs": lufs,
                    "clipped_samples": clipped,
                    "wav_b64": base64.b64encode(wav_bytes).decode("ascii"),
                }
            )
        except Exception as exc:
            _emit({"ok": False, "error": str(exc)[:300]})

    return 0


# ---------------------------------------------------------------------------
# Subprocess worker entrypoint: Chatterbox 500M (`--chatterbox-worker`)
# ---------------------------------------------------------------------------


def _run_chatterbox_worker_stdio(
    *,
    ref_wav: str,
    model_dir: str | None = None,
    exaggeration: float = DEFAULT_CHATTERBOX_EXAG,
    cfg_weight: float = DEFAULT_CHATTERBOX_CFG,
    temperature: float = DEFAULT_CHATTERBOX_TEMP,
) -> int:
    real_stdout = sys.stdout
    sys.stdout = sys.stderr

    def _emit(obj: dict[str, Any]) -> None:
        real_stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
        real_stdout.flush()

    try:
        import gc
        import warnings

        warnings.filterwarnings("ignore", category=UserWarning)
        warnings.filterwarnings("ignore", category=FutureWarning)
        import torch
        from chatterbox.tts import ChatterboxTTS
    except Exception as exc:
        _emit({"ok": False, "error": f"Failed to import Chatterbox runtime: {exc}"})
        return 1

    ref_path = Path(ref_wav).expanduser()
    if not ref_path.is_file():
        _emit({"ok": False, "error": f"Reference WAV not found: {ref_path}"})
        return 1

    device = _choose_device(min_free_mb=3200)
    if device == "cuda":
        try:
            torch.backends.cuda.matmul.allow_tf32 = True
            torch.backends.cudnn.allow_tf32 = True
        except Exception:
            pass

    t0_load = time.perf_counter()
    try:
        if model_dir and Path(model_dir).expanduser().is_dir():
            model = ChatterboxTTS.from_local(str(Path(model_dir).expanduser()), device=device)
        else:
            model = ChatterboxTTS.from_pretrained(device=device)
        cached_exag = normalize_exaggeration(exaggeration)
        model.prepare_conditionals(str(ref_path), exaggeration=cached_exag)
        with torch.no_grad():
            torch.manual_seed(42)
            _ = model.generate(
                "Warmup sentence for timing.",
                exaggeration=cached_exag,
                cfg_weight=normalize_cfg_weight(cfg_weight),
                temperature=normalize_temperature(temperature),
            )
            if device == "cuda":
                torch.cuda.synchronize()
    except Exception as exc:
        _emit({"ok": False, "error": f"Chatterbox init failed: {exc}"})
        return 1

    load_ms = round((time.perf_counter() - t0_load) * 1000.0, 1)
    sample_rate = int(getattr(model, "sr", 24000) or 24000)
    _emit(
        {
            "ok": True,
            "ready": True,
            "device": device,
            "sample_rate": sample_rate,
            "load_ms": load_ms,
            "voice": DEFAULT_CHATTERBOX_VOICE_ID,
        }
    )

    seq_counter = 0
    for raw_line in sys.stdin:
        line = raw_line.strip()
        if not line:
            continue
        try:
            req = json.loads(line)
            if req.get("cmd") == "unload":
                try:
                    del model
                except Exception:
                    pass
                gc.collect()
                if torch.cuda.is_available():
                    torch.cuda.empty_cache()
                _emit({"ok": True, "unloaded": True})
                os._exit(0)

            text = str(req.get("text") or "").strip()
            if not text:
                _emit({"ok": False, "error": "Empty text"})
                continue

            req_exag = normalize_exaggeration(req.get("exaggeration", exaggeration))
            req_cfg = normalize_cfg_weight(req.get("cfg_weight", cfg_weight))
            req_temp = normalize_temperature(req.get("temperature", temperature))
            if abs(req_exag - cached_exag) > 1e-4:
                model.prepare_conditionals(str(ref_path), exaggeration=req_exag)
                cached_exag = req_exag

            seq_counter += 1
            seed = req.get("seed")
            if seed is not None:
                torch.manual_seed(int(seed))
            else:
                torch.manual_seed(9400 + (seq_counter % 97))

            t0 = time.perf_counter()
            with torch.no_grad():
                if device == "cuda":
                    torch.cuda.synchronize()
                wav_t = model.generate(
                    text,
                    exaggeration=req_exag,
                    cfg_weight=req_cfg,
                    temperature=req_temp,
                )
                if device == "cuda":
                    torch.cuda.synchronize()
            synth_ms = round((time.perf_counter() - t0) * 1000.0, 1)

            wav_np = wav_t.squeeze().detach().cpu().float().numpy()
            norm_audio, lufs, clipped = _normalize_lufs_peak_safe(
                wav_np,
                sample_rate=sample_rate,
                target_lufs=DEFAULT_TARGET_LUFS,
                peak_dbfs=DEFAULT_PEAK_DBFS,
            )
            wav_bytes = _pcm16_wav_bytes(norm_audio, sample_rate=sample_rate)
            dur_sec = round(len(norm_audio) / float(sample_rate), 3)
            _emit(
                {
                    "ok": True,
                    "device": device,
                    "voice": DEFAULT_CHATTERBOX_VOICE_ID,
                    "sample_rate": sample_rate,
                    "duration_sec": dur_sec,
                    "synth_ms": synth_ms,
                    "lufs": lufs,
                    "clipped_samples": clipped,
                    "wav_b64": base64.b64encode(wav_bytes).decode("ascii"),
                }
            )
        except Exception as exc:
            _emit({"ok": False, "error": str(exc)[:300]})

    return 0


def _arg_value(argv: list[str], flag: str, default: str = "") -> str:
    if flag in argv:
        idx = argv.index(flag)
        if idx + 1 < len(argv):
            return argv[idx + 1]
    return default


if __name__ == "__main__":
    if "--chatterbox-worker" in sys.argv:
        raise SystemExit(
            _run_chatterbox_worker_stdio(
                ref_wav=_arg_value(
                    sys.argv,
                    "--ref-wav",
                    str(resolve_chatterbox_ref_wav()),
                ),
                model_dir=_arg_value(sys.argv, "--model-dir", "") or None,
                exaggeration=normalize_exaggeration(
                    _arg_value(sys.argv, "--exaggeration", str(DEFAULT_CHATTERBOX_EXAG))
                ),
                cfg_weight=normalize_cfg_weight(
                    _arg_value(sys.argv, "--cfg-weight", str(DEFAULT_CHATTERBOX_CFG))
                ),
                temperature=normalize_temperature(
                    _arg_value(sys.argv, "--temperature", str(DEFAULT_CHATTERBOX_TEMP))
                ),
            )
        )
    voice_arg = _arg_value(sys.argv, "--voice", DEFAULT_VOICE_ID)
    raise SystemExit(_run_worker_stdio(initial_voice=voice_arg))
