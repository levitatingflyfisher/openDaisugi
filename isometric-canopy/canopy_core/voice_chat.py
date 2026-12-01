"""
Canopy v7.0 Local Voice Proxy & Ongoing Conversational Turn Engine.

Zero-external-dependency Python 3 implementation providing:
  - Honest, fast (400ms) local probes for `daisugi voice serve` (:7477) and
    optional Kokoro TTS (:8880), always advertising browser Web Speech fallback.
  - Clean audio proxy for `/api/voice/transcribe` and `/api/voice/partial`
    with bounded upload size and structured offline setup hints.
  - Safe, zero-shell-injection (`shell=False` strictly enforced) ongoing
    conversational turns (`/api/chat`) capped strictly under 7168 bytes
    (Theorem T4):
      * Optional `--chat-cmd` argv-only command forwarding
      * Optional live Antigravity `ConversationService` (`ANTIGRAVITY_LS_ADDRESS`)
        or `agy --print` forwarding when running inside a live desktop session
      * Stateless Pure Steward dispatch (`daisugi steward send`) with read-only
        inbox/ledger reply context (respecting isolated `--steward-state-dir`)
  - Isolated per-state-dir rolling JSONL chat history (`state_dir/chat_history.jsonl`)
    shared between Desktop PWA and Coppice Terminal Shadow.
"""

from __future__ import annotations

import base64
import concurrent.futures
import json
import os
import re
import shlex
import subprocess
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
from typing import Any, Callable

from .adapters import (
    _which,
    build_steward_payload,
    probe_steward_state,
    sanitize_request_id,
    steward_send,
)
from .harnesses import (
    AGY_HELD,
    AGY_HELD_REASON,
    DEFAULT_TURN_TIMEOUT_SEC,
    DEFAULT_WARDEN_MODE,
    AgyStreamParser,
    request_warden_mode,
    resolve_harness,
    run_stateless_turn,
)
from .hygiene import (
    HARD_STEWARD_CAP_BYTES,
    MAX_SEND_BYTES,
    folder_in_root,
    parse_json_safe,
    run_cmd,
    scrub_markdown,
    scrub_stream_delta,
    scrub_text,
    terminate_process_cleanly,
    utc_now_iso,
)
from .local_tts import (
    BUILTIN_VOICES,
    CHATTERBOX_VOICES,
    DEFAULT_CHATTERBOX_VOICE_ID,
    DEFAULT_VOICE_ID,
    is_local_chatterbox_available,
    is_local_kokoro_available,
)
from .pando_tree import validate_branch, validate_store
from .stateless_leads import read_lead_rules, resolve_stateless_lead

DEFAULT_VOICE_URL = "http://127.0.0.1:45599"
DEFAULT_KOKORO_URL = "http://127.0.0.1:8880"
VOICE_PROBE_TIMEOUT_SEC = 0.4
VOICE_PROXY_TIMEOUT_SEC = 25.0
MAX_VOICE_AUDIO_BYTES = 16 * 1024 * 1024  # 16 MiB cap on uploaded audio clips
MAX_CHAT_HISTORY_RECORDS = 500
VALID_TARGET_TYPES = ("steward", "repo", "session")


def _resolve_voice_token(explicit_token: str | None = None, *, home_dir: Path | None = None) -> str:
    """Resolve optional bearer token for local `daisugi voice serve` (read-only)."""
    if explicit_token and str(explicit_token).strip():
        return str(explicit_token).strip()
    env_tok = os.environ.get("CANOPY_VOICE_TOKEN") or os.environ.get("DAISUGI_VOICE_TOKEN") or ""
    if env_tok.strip():
        return env_tok.strip()
    base_home = home_dir if home_dir is not None else Path.home()
    candidates = [
        base_home / ".opendaisugi" / "coppice" / "voice" / "token",
        base_home / ".opendaisugi" / "coppice" / "web_token",
        base_home / ".local" / "state" / "coppice" / "web_token",
        base_home / ".config" / "coppice" / "web_token",
    ]
    for path in candidates:
        try:
            if path.is_file():
                tok = path.read_text(encoding="utf-8").strip()
                if tok:
                    return tok
        except OSError:
            continue
    return ""


def _http_get_json_fast(
    url: str,
    *,
    timeout: float = VOICE_PROBE_TIMEOUT_SEC,
    headers: dict[str, str] | None = None,
) -> tuple[bool, int, Any, str]:
    """Perform a bounded HTTP GET with strict short timeout. Never raises."""
    req_headers = {"Accept": "application/json"}
    if headers:
        req_headers.update(headers)
    req = urllib.request.Request(url, headers=req_headers, method="GET")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read(65536).decode("utf-8", errors="replace")
            parsed, _ = parse_json_safe(raw)
            return True, int(resp.status), (parsed if parsed is not None else raw.strip()), ""
    except urllib.error.HTTPError as exc:
        try:
            err_body = exc.read(4096).decode("utf-8", errors="replace")
        except Exception:
            err_body = str(exc)
        return False, int(exc.code), None, err_body
    except Exception as exc:
        return False, 0, None, str(exc)


def _probe_daisugi_voice_http(
    voice_url: str,
    *,
    token: str = "",
    timeout: float = VOICE_PROBE_TIMEOUT_SEC,
) -> dict[str, Any]:
    """
    Probe local `daisugi voice serve` (`/status`, falling back to `/health`).
    Honest: returns online=False whenever unreachable.
    """
    base = voice_url.rstrip("/")
    headers = {"Authorization": f"Bearer {token}"} if token else {}

    ok, status, data, err = _http_get_json_fast(f"{base}/status", timeout=timeout, headers=headers)
    probed_endpoint = "/status"
    if not ok and status in (404, 405):
        ok, status, data, err = _http_get_json_fast(
            f"{base}/health", timeout=timeout, headers=headers
        )
        probed_endpoint = "/health"

    if not ok:
        return {
            "online": False,
            "http_status": status,
            "endpoint": probed_endpoint,
            "engine": "browser-webspeech",
            "partial_streaming": False,
            "detail": scrub_text(err[:180]) if err else "offline",
        }

    engine = "daisugi-voice"
    partial_streaming = False
    if isinstance(data, dict):
        engine = str(
            data.get("engine") or data.get("model") or data.get("stt_engine") or "parakeet-v2"
        )
        partial_streaming = bool(
            data.get("partial_streaming")
            or data.get("partial")
            or data.get("streaming")
            or "/partial" in str(data.get("endpoints") or "")
        )
    elif isinstance(data, str) and data:
        low = data.lower()
        if "parakeet" in low:
            engine = "parakeet-v2"
        elif "whisper" in low:
            engine = "whisper-local"

    return {
        "online": True,
        "http_status": status,
        "endpoint": probed_endpoint,
        "engine": scrub_text(engine),
        "partial_streaming": partial_streaming,
        "data": data if isinstance(data, dict) else {"raw": str(data)[:180]},
        "detail": f"online ({probed_endpoint})",
    }


def _probe_kokoro_tts_http(
    kokoro_url: str,
    *,
    timeout: float = VOICE_PROBE_TIMEOUT_SEC,
) -> dict[str, Any]:
    """Probe optional local Kokoro TTS (`/v1/models`) with fast 400ms timeout."""
    base = kokoro_url.rstrip("/")
    ok, status, data, err = _http_get_json_fast(f"{base}/v1/models", timeout=timeout)
    if not ok:
        return {
            "online": False,
            "http_status": status,
            "engine": "browser-speech-synthesis",
            "models": [],
            "detail": scrub_text(err[:180]) if err else "offline",
        }

    models: list[str] = []
    if isinstance(data, dict):
        items = data.get("data") if isinstance(data.get("data"), list) else data.get("models")
        if isinstance(items, list):
            for item in items[:8]:
                if isinstance(item, dict) and item.get("id"):
                    models.append(str(item["id"]))
                elif isinstance(item, str):
                    models.append(item)
    return {
        "online": True,
        "http_status": status,
        "engine": models[0] if models else "kokoro-tts",
        "models": models,
        "detail": "online (/v1/models)",
    }


_FENCED_CODE_RE = re.compile(
    r"```[^\n]*\n[\s\S]*?```|```[\s\S]*?$|~~~[^\n]*\n[\s\S]*?~~~", re.MULTILINE
)
_MD_IMAGE_RE = re.compile(r"!\[([^\]]*)\]\([^)]*\)")
_MD_LINK_RE = re.compile(r"\[([^\]]+)\]\([^)]*\)")
_BARE_URL_RE = re.compile(r"https?://([^\s<>)\]]+)", re.IGNORECASE)
_INLINE_CODE_RE = re.compile(r"`+([^`]+)`+")
_TABLE_SEP_RE = re.compile(r"^\s*\|?(?:\s*:?-{2,}:?\s*\|)+\s*:?-{2,}:?\s*\|?\s*$", re.MULTILINE)
_HEADING_RE = re.compile(r"^\s*#{1,6}\s+(.+?)\s*#*\s*$", re.MULTILINE)
_HR_RE = re.compile(r"^\s*([-*_]\s*){3,}$", re.MULTILINE)
_BLOCKQUOTE_RE = re.compile(r"^\s*>\s?", re.MULTILINE)
_BULLET_RE = re.compile(r"^\s*(?:[-*+•]|\d+[.)])\s+", re.MULTILINE)


def _url_to_spoken_domain(match: re.Match[str]) -> str:
    body = match.group(1) or ""
    host = body.split("/", 1)[0].split("?", 1)[0].split("#", 1)[0]
    host = host.split(":", 1)[0].strip().rstrip(".,;:!?")
    if host.lower().startswith("www."):
        host = host[4:]
    if not host:
        return "link"
    return host.replace(".", " dot ").replace("-", " ")


def strip_markdown_for_speech(text: str) -> str:
    """
    Transform Markdown into clean, natural spoken prose for TTS.
    Guarantees zero raw '#', '*', '`', '|', or 'http://'/'https://' URLs reach speech synthesis.
    """
    if not text:
        return ""
    s = str(text).replace("\r\n", "\n").replace("\r", "\n")

    # 1. Fenced code blocks -> concise spoken placeholder
    s = _FENCED_CODE_RE.sub(" Code snippet shown on screen. ", s)

    # 2. Remove HTML tags while keeping inner text
    s = re.sub(r"<script[\s\S]*?</script>", " ", s, flags=re.IGNORECASE)
    s = re.sub(r"<style[\s\S]*?</style>", " ", s, flags=re.IGNORECASE)
    s = re.sub(r"<[^>]+>", " ", s)

    # 3. Markdown images & links -> readable label only
    s = _MD_IMAGE_RE.sub(lambda m: f" {m.group(1).strip()} " if m.group(1).strip() else " ", s)
    s = _MD_LINK_RE.sub(lambda m: m.group(1), s)

    # 4. Bare URLs -> readable domain only (e.g. "example dot com")
    s = _BARE_URL_RE.sub(_url_to_spoken_domain, s)

    # 5. Table separator rows & table pipes
    s = _TABLE_SEP_RE.sub(" ", s)
    s = re.sub(r"\s*\|\s*", ", ", s)

    # 6. Headings -> natural sentence pause, zero "pound sign"
    def _heading_repl(m: re.Match[str]) -> str:
        title = m.group(1).strip()
        if not title:
            return ""
        if title[-1] not in ".!?":
            title += "."
        return title + "\n"

    s = _HEADING_RE.sub(_heading_repl, s)

    # 7. Horizontal rules, blockquotes, list bullets
    s = _HR_RE.sub(" ", s)
    s = _BLOCKQUOTE_RE.sub("", s)
    lines: list[str] = []
    for raw_ln in s.split("\n"):
        ln = raw_ln.strip()
        if not ln:
            continue
        is_bullet = bool(_BULLET_RE.match(ln))
        if is_bullet:
            ln = _BULLET_RE.sub("", ln).strip()
            if ln and ln[-1] not in ".!?,;:":
                ln += "."
        elif lines and lines[-1] and lines[-1][-1] not in ".!?,;:":
            lines[-1] += "."
        if ln:
            lines.append(ln)
    s = " ".join(lines)

    # 8. Inline code, bold, italic, strikethrough
    s = _INLINE_CODE_RE.sub(r"\1", s)
    s = re.sub(r"\*\*\*([^*]+)\*\*\*", r"\1", s)
    s = re.sub(r"\*\*([^*]+)\*\*", r"\1", s)
    s = re.sub(r"\*([^*\n]+)\*", r"\1", s)
    s = re.sub(r"___([^_]+)___", r"\1", s)
    s = re.sub(r"__([^_]+)__", r"\1", s)
    s = re.sub(r"(?<!\w)_([^_\n]+)_(?!\w)", r"\1", s)
    s = re.sub(r"~~([^~]+)~~", r"\1", s)

    # 9. Clean issue numbers (#123 -> number 123) and strip any remaining raw markdown / JSON symbols
    s = re.sub(r"#(\d+)", r"number \1", s)
    s = s.replace("\u2014", ", ").replace("\u2013", ", ").replace("--", ", ")
    s = re.sub(r"[#*`~|{}\[\]<>\\^]", " ", s)

    # 10. Collapse repeated punctuation and whitespace
    s = re.sub(r"([.!?]){2,}", r"\1", s)
    s = re.sub(r"([.!?])\s*,+", r"\1", s)
    s = re.sub(r",\s*,+", ", ", s)
    s = re.sub(r"\s+([.,!?;:])", r"\1", s)
    s = re.sub(r"([.,!?;:])([^\s\d\"')\]])", r"\1 \2", s)
    s = re.sub(r"\s+", " ", s).strip()
    s = s.lstrip(",.;: ").rstrip(",").strip()
    return s


# ---------------------------------------------------------------------------
# Wispr-Style Natural Transcript Cleanup (Zero Hardcoded Domain Biases)
# ---------------------------------------------------------------------------

_ONES_WORDS: dict[str, int] = {
    "zero": 0,
    "one": 1,
    "two": 2,
    "three": 3,
    "four": 4,
    "five": 5,
    "six": 6,
    "seven": 7,
    "eight": 8,
    "nine": 9,
    "ten": 10,
    "eleven": 11,
    "twelve": 12,
    "thirteen": 13,
    "fourteen": 14,
    "fifteen": 15,
    "sixteen": 16,
    "seventeen": 17,
    "eighteen": 18,
    "nineteen": 19,
}
_TENS_WORDS: dict[str, int] = {
    "twenty": 20,
    "thirty": 30,
    "forty": 40,
    "fifty": 50,
    "sixty": 60,
    "seventy": 70,
    "eighty": 80,
    "ninety": 90,
}
_COMMON_WORDS: frozenset[str] = frozenset(
    {
        "about",
        "after",
        "again",
        "always",
        "around",
        "because",
        "before",
        "between",
        "change",
        "check",
        "clean",
        "could",
        "different",
        "doing",
        "every",
        "first",
        "found",
        "going",
        "great",
        "house",
        "important",
        "instead",
        "little",
        "maybe",
        "minute",
        "morning",
        "never",
        "number",
        "other",
        "people",
        "place",
        "please",
        "point",
        "pretty",
        "quick",
        "really",
        "right",
        "second",
        "should",
        "simple",
        "something",
        "start",
        "still",
        "their",
        "there",
        "these",
        "thing",
        "think",
        "those",
        "three",
        "through",
        "today",
        "tomorrow",
        "under",
        "using",
        "version",
        "water",
        "where",
        "which",
        "while",
        "without",
        "working",
        "world",
        "would",
        "write",
    }
)

_FILLER_HESITATION_RE = re.compile(
    r"(?:^|(?<=[\s(\[\-—]))(?:u+m+|u+h+|e+r+m*|a+h+|h+m+)(?:[,\-—]+|\b)(?:\s*,)?",
    re.IGNORECASE,
)
_MID_FILLER_PHRASE_RE = re.compile(
    r",\s*(?:you know|i mean|like)\s*,",
    re.IGNORECASE,
)
_STUTTER_RE = re.compile(
    r"\b(i|we|you|they|it|he|she|the|a|an|to|in|on|at|for|of|and|but|is|was|are|were|can|do|did|let|just|please|so)\s+\1\b",
    re.IGNORECASE,
)
_RESET_CLAUSE_RE = re.compile(
    r"^.+?(?:[,\-—;.]|\s)\s*(?:scratch that|never\s*mind|forget that)\s*[,.\-—:]?\s+(.+)$",
    re.IGNORECASE,
)
_INLINE_CORRECTION_RE = re.compile(
    r"\b([A-Za-z0-9']+)(?:\s*,\s*|\s+)(?:wait\s+no|no\s+wait|actually\s+no|sorry\s+i\s+meant)\s*[,]?\s+([A-Za-z0-9']+)",
    re.IGNORECASE,
)
_SPOKEN_PERCENT_RE = re.compile(
    r"\b("
    + "|".join(_TENS_WORDS.keys())
    + r")(?:[\s-]+("
    + "|".join(k for k in _ONES_WORDS if _ONES_WORDS[k] < 10 and _ONES_WORDS[k] > 0)
    + r"))?\s+percent\b",
    re.IGNORECASE,
)
_SPOKEN_SINGLE_PERCENT_RE = re.compile(
    r"\b(" + "|".join(_ONES_WORDS.keys()) + r")\s+percent\b",
    re.IGNORECASE,
)
_SPOKEN_TIME_RE = re.compile(
    r"\b(at|around|by|until|before|after)\s+(one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\s+(fifteen|thirty|forty[\s-]?five)\b",
    re.IGNORECASE,
)
_QUESTION_START_RE = re.compile(
    r"^(?:what|where|when|why|who|whom|whose|which|how|is|are|was|were|can|could|would|should|will|do|does|did|have|has|had)\b",
    re.IGNORECASE,
)


def _damerau_one(a: str, b: str) -> bool:
    """Return True iff `a` and `b` are within Damerau-Levenshtein distance <= 1."""
    if a == b:
        return True
    la, lb = len(a), len(b)
    if abs(la - lb) > 1:
        return False
    if la == lb:
        diffs = [i for i in range(la) if a[i] != b[i]]
        if len(diffs) == 1:
            return True
        if len(diffs) == 2:
            i, j = diffs
            return j == i + 1 and a[i] == b[j] and a[j] == b[i]
        return False
    short, long = (a, b) if la < lb else (b, a)
    i = j = 0
    edits = 0
    while i < len(short) and j < len(long):
        if short[i] == long[j]:
            i += 1
            j += 1
        else:
            edits += 1
            if edits > 1:
                return False
            j += 1
    return True


def _extract_context_terms(prior_turns: list[Any] | None) -> dict[str, str]:
    """
    Extract distinctive terms (proper nouns, CamelCase, acronyms) ONLY from the
    active conversation's recent turns. Zero hardcoded domain/project lists.
    """
    if not prior_turns:
        return {}
    texts: list[str] = []
    for item in list(prior_turns)[-8:]:
        if isinstance(item, str):
            if item.strip():
                texts.append(item.strip())
        elif isinstance(item, dict):
            for key in ("user_text", "reply_text", "text", "cleaned_transcript", "content"):
                val = item.get(key)
                if isinstance(val, str) and val.strip():
                    texts.append(val.strip())

    terms: dict[str, str] = {}
    for blob in texts:
        # Split sentences so ordinary sentence-initial words aren't mistaken for proper nouns.
        for sent in re.split(r"(?<=[.!?])\s+|\n+", blob):
            words = re.findall(r"[A-Za-z][A-Za-z0-9_-]{1,31}", sent)
            for idx, w in enumerate(words):
                low = w.lower()
                if low in _COMMON_WORDS or len(w) < 3:
                    continue
                has_internal_cap = any(c.isupper() for c in w[1:])
                is_acronym = w.isupper() and len(w) >= 2
                is_mid_cap = idx > 0 and w[0].isupper()
                if has_internal_cap or is_acronym or is_mid_cap:
                    terms[low] = w
    return terms


def _phonetic_key(word: str) -> str:
    """Lightweight language-general phonetic normalization for homophone matching."""
    w = word.lower()
    w = re.sub(r"cks|ks|cs", "x", w)
    w = w.replace("ph", "f").replace("ck", "k").replace("qu", "kw")
    w = re.sub(r"([a-z])\1+", r"\1", w)
    return w


def _apply_context_alignment(text: str, context_terms: dict[str, str]) -> str:
    if not text or not context_terms:
        return text
    term_items = [(k, v, _phonetic_key(k)) for k, v in context_terms.items()]

    def _replace_word(match: re.Match[str]) -> str:
        word = match.group(0)
        low = word.lower()
        if low in context_terms:
            return context_terms[low]
        if len(low) >= 6 and low not in _COMMON_WORDS:
            pkey = _phonetic_key(low)
            for ctx_low, ctx_orig, ctx_pkey in term_items:
                if len(ctx_low) >= 6 and ctx_low[0] == low[0]:
                    if _damerau_one(low, ctx_low) or (
                        len(pkey) >= 5 and _damerau_one(pkey, ctx_pkey)
                    ):
                        return ctx_orig
        return word

    return re.sub(r"\b[A-Za-z][A-Za-z0-9_-]{2,31}\b", _replace_word, text)


def _deterministic_wispr_cleanup(
    raw_text: str,
    *,
    prior_turns: list[Any] | None = None,
) -> str:
    s = re.sub(r"\s+", " ", str(raw_text or "")).strip()
    if not s:
        return ""

    # 1. Strip spoken hesitations (um, uh, er, erm, hmm) and mid-sentence filler tags.
    s = _FILLER_HESITATION_RE.sub(" ", s)
    s = _MID_FILLER_PHRASE_RE.sub(", ", s)
    s = re.sub(r"^\s*(?:so|well)\s*,\s*(?=[A-Za-z])", "", s, flags=re.IGNORECASE)

    # 2. Resolve explicit false starts ("..., scratch that, ...") and inline corrections.
    reset_m = _RESET_CLAUSE_RE.match(s)
    if reset_m and len(reset_m.group(1).strip()) >= 4:
        s = reset_m.group(1).strip()
    s = _INLINE_CORRECTION_RE.sub(r"\2", s)

    # 3. Collapse immediate word stutters ("I I think" -> "I think").
    for _ in range(2):
        s = _STUTTER_RE.sub(r"\1", s)

    # 4. Natural spoken percentages and clock times.
    def _pct_repl(m: re.Match[str]) -> str:
        tens = _TENS_WORDS.get(m.group(1).lower(), 0)
        ones = _ONES_WORDS.get((m.group(2) or "").lower(), 0)
        return f"{tens + ones}%"

    s = _SPOKEN_PERCENT_RE.sub(_pct_repl, s)
    s = _SPOKEN_SINGLE_PERCENT_RE.sub(
        lambda m: f"{_ONES_WORDS[m.group(1).lower()]}%",
        s,
    )

    def _time_repl(m: re.Match[str]) -> str:
        prep = m.group(1)
        hr = _ONES_WORDS[m.group(2).lower()]
        mins_word = m.group(3).lower().replace("-", " ").replace(" ", "")
        mins = {"fifteen": "15", "thirty": "30", "fortyfive": "45"}[mins_word]
        return f"{prep} {hr}:{mins}"

    s = _SPOKEN_TIME_RE.sub(_time_repl, s)

    # 5. Tidy punctuation spacing and standalone pronoun "I".
    s = re.sub(r"\s+([.,!?;:])", r"\1", s)
    s = re.sub(r"([.,!?;:])([^\s\d\"')\]%])", r"\1 \2", s)
    s = re.sub(r",\s*,+", ", ", s)
    s = re.sub(r"^[,;:\s\-—]+", "", s)
    s = re.sub(r"\s+", " ", s).strip()
    s = re.sub(r"\bi('(?:m|ll|ve|d))?\b", lambda m: "I" + (m.group(1) or ""), s)

    # 6. Align proper nouns/technical terms ONLY from active conversation's prior turns.
    ctx_terms = _extract_context_terms(prior_turns)
    if ctx_terms:
        s = _apply_context_alignment(s, ctx_terms)

    # 7. Capitalize sentence starts and add clean terminal punctuation if missing.
    if s:
        s = s[0].upper() + s[1:]
        s = re.sub(
            r"([.!?]\s+)([a-z])",
            lambda m: m.group(1) + m.group(2).upper(),
            s,
        )
        if s[-1] not in ".!?":
            low_s = s.lower()
            is_q = bool(_QUESTION_START_RE.match(s)) and not low_s.startswith("how to ")
            s += "?" if is_q else "."

    return s


def _llm_wispr_cleanup(
    candidate_text: str,
    *,
    prior_turns: list[Any] | None,
    llm_url: str,
    llm_model: str,
    timeout: float = 3.5,
) -> str | None:
    """Optional fast OpenAI-compatible Wispr cleanup pass when explicitly configured."""
    context_lines: list[str] = []
    if prior_turns:
        for item in list(prior_turns)[-6:]:
            if isinstance(item, str) and item.strip():
                context_lines.append(item.strip()[:220])
            elif isinstance(item, dict):
                u = str(item.get("user_text") or "").strip()
                a = str(item.get("reply_text") or "").strip()
                if u:
                    context_lines.append(f"User: {u[:180]}")
                if a:
                    context_lines.append(f"Assistant: {a[:180]}")
    ctx_block = "\n".join(context_lines[-6:])
    system_prompt = (
        "Clean up this spoken transcript into natural, crisp prose. "
        "Remove filler words (um, uh), stutters, and false starts. "
        "Fix punctuation, numbers, and obvious homophones using ONLY common sense "
        "and the recent conversation turns below. Keep the speaker's exact meaning "
        "and voice. Return ONLY the cleaned text with zero explanation."
    )
    user_prompt = (
        f"Recent conversation turns:\n{ctx_block}\n\nTranscript:\n{candidate_text}"
        if ctx_block
        else f"Transcript:\n{candidate_text}"
    )
    payload = json.dumps(
        {
            "model": llm_model,
            "temperature": 0.0,
            "max_tokens": max(96, len(candidate_text) + 64),
            "messages": [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": user_prompt},
            ],
        }
    ).encode("utf-8")
    url = llm_url.rstrip("/")
    if not url.endswith("/chat/completions"):
        url = f"{url}/v1/chat/completions" if not url.endswith("/v1") else f"{url}/chat/completions"
    req = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json", "Accept": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw_body = resp.read(65536).decode("utf-8", errors="replace")
        parsed, _ = parse_json_safe(raw_body)
        if not isinstance(parsed, dict):
            return None
        choices = parsed.get("choices")
        if not isinstance(choices, list) or not choices:
            return None
        msg = choices[0].get("message") if isinstance(choices[0], dict) else None
        out = str((msg or {}).get("content") or "").strip()
        if not out:
            return None
        # Strip accidental wrapping quotes or prefix chatter.
        if len(out) >= 2 and out[0] == '"' and out[-1] == '"':
            out = out[1:-1].strip()
        if out.lower().startswith(("cleaned:", "cleaned transcript:", "here is")):
            return None
        # Guard against hallucinated expansion or destructive truncation.
        if len(out) > max(len(candidate_text) * 1.45, len(candidate_text) + 40):
            return None
        if len(candidate_text) >= 20 and len(out) < len(candidate_text) * 0.45:
            return None
        return out
    except Exception:
        return None


def clean_transcript_wispr(
    raw_text: str,
    *,
    prior_turns: list[Any] | None = None,
    llm_url: str | None = None,
    llm_model: str | None = None,
    timeout: float = 3.5,
) -> dict[str, Any]:
    """
    Wispr-style natural speech cleanup pass:
      - Removes um/uh fillers, stutters, and false starts.
      - Fixes punctuation, numbers, and obvious homophones using ONLY common sense
        and the active conversation's prior turns (zero hardcoded keyword lists).
      - Optionally invokes a configured fast local LLM (`CANOPY_STT_CLEANUP_URL` +
        `CANOPY_STT_CLEANUP_MODEL`) with automatic deterministic fallback.
    """
    raw = str(raw_text or "").strip()
    if not raw:
        return {
            "raw_transcript": "",
            "cleaned_transcript": "",
            "cleaned": False,
            "cleanup_mode": "none",
        }

    det = _deterministic_wispr_cleanup(raw, prior_turns=prior_turns)
    resolved_url = str(llm_url or os.environ.get("CANOPY_STT_CLEANUP_URL") or "").strip()
    resolved_model = str(llm_model or os.environ.get("CANOPY_STT_CLEANUP_MODEL") or "").strip()

    if resolved_url and resolved_model:
        llm_out = _llm_wispr_cleanup(
            det,
            prior_turns=prior_turns,
            llm_url=resolved_url,
            llm_model=resolved_model,
            timeout=timeout,
        )
        if llm_out:
            return {
                "raw_transcript": raw,
                "cleaned_transcript": scrub_text(llm_out),
                "cleaned": llm_out != raw,
                "cleanup_mode": "llm",
            }

    cleaned_out = scrub_text(det)
    return {
        "raw_transcript": raw,
        "cleaned_transcript": cleaned_out,
        "cleaned": cleaned_out != raw,
        "cleanup_mode": "deterministic",
    }


def _transcode_audio_to_pcm16_wav(raw_bytes: bytes) -> bytes | None:
    """Transcode arbitrary audio (float32 WAV, M4A, WebM, Ogg, MP3) to 16kHz mono PCM16 WAV."""
    ffmpeg = _which("ffmpeg")
    if not ffmpeg:
        return None
    try:
        proc = subprocess.run(
            [
                ffmpeg,
                "-hide_banner",
                "-loglevel",
                "error",
                "-i",
                "pipe:0",
                "-ar",
                "16000",
                "-ac",
                "1",
                "-c:a",
                "pcm_s16le",
                "-f",
                "wav",
                "pipe:1",
            ],
            input=raw_bytes,
            capture_output=True,
            timeout=15.0,
            check=False,
        )
        if proc.returncode == 0 and len(proc.stdout) > 44:
            return proc.stdout
    except Exception:
        return None
    return None


def probe_voice_status(
    *,
    voice_url: str = DEFAULT_VOICE_URL,
    kokoro_url: str = DEFAULT_KOKORO_URL,
    voice_token: str | None = None,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
    timeout: float = VOICE_PROBE_TIMEOUT_SEC,
    enable_local_tts: bool = True,
    local_tts_status: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """
    Concurrently probe local `daisugi voice serve` (:45599), built-in warm local TTS
    (Chatterbox 500M / Kokoro-82M / Orpheus), and optional external Kokoro TTS (:8880)
    with strict 400ms timeout.
    """
    tok = _resolve_voice_token(voice_token, home_dir=home_dir)
    daisugi_bin = _which("daisugi", env=env)

    builtin_avail = False
    builtin_meta: dict[str, Any] = {}
    if enable_local_tts:
        if isinstance(local_tts_status, dict):
            builtin_meta = local_tts_status
            builtin_avail = bool(local_tts_status.get("available"))
        else:
            if is_local_chatterbox_available(home_dir=home_dir):
                builtin_avail = True
                builtin_meta = {
                    "available": True,
                    "engine": "chatterbox-500m",
                    "active_engine": "chatterbox",
                    "streaming": True,
                    "voices": list(CHATTERBOX_VOICES),
                    "default_voice": DEFAULT_CHATTERBOX_VOICE_ID,
                }
            elif is_local_kokoro_available():
                builtin_avail = True
                builtin_meta = {
                    "available": True,
                    "engine": "kokoro-82m-builtin",
                    "active_engine": "kokoro",
                    "streaming": True,
                    "voices": list(BUILTIN_VOICES),
                    "default_voice": DEFAULT_VOICE_ID,
                }

    if builtin_avail:
        stt = _probe_daisugi_voice_http(voice_url, token=tok, timeout=timeout)
        tts_local = True
        tts_engine = str(builtin_meta.get("engine") or "chatterbox-500m")
        tts_url_out = "/api/voice/tts"
        tts_models = [tts_engine]
        tts_detail = f"builtin warm worker ({tts_engine}, {builtin_meta.get('device', 'ready')})"
        tts_voices = list(builtin_meta.get("voices") or CHATTERBOX_VOICES)
        tts_default_voice = str(builtin_meta.get("default_voice") or DEFAULT_CHATTERBOX_VOICE_ID)
    else:
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            stt_fut = pool.submit(_probe_daisugi_voice_http, voice_url, token=tok, timeout=timeout)
            tts_fut = pool.submit(_probe_kokoro_tts_http, kokoro_url, timeout=timeout)
            stt = stt_fut.result()
            tts = tts_fut.result()
        tts_local = bool(tts["online"])
        tts_engine = tts["engine"] if tts["online"] else "browser-speech-synthesis"
        tts_url_out = kokoro_url.rstrip("/")
        tts_models = tts.get("models", [])
        tts_detail = tts["detail"]
        tts_voices = list(BUILTIN_VOICES)
        tts_default_voice = DEFAULT_VOICE_ID

    return {
        "ok": True,
        "stt_local": bool(stt["online"]),
        "stt_engine": stt["engine"] if stt["online"] else "browser-webspeech",
        "stt_url": voice_url.rstrip("/"),
        "stt_cleanup": True,
        "partial_streaming": bool(stt["online"] and stt["partial_streaming"]),
        "tts_local": tts_local,
        "tts_engine": tts_engine,
        "tts_active_engine": str(
            builtin_meta.get("active_engine") or ("none" if not tts_local else "kokoro")
        ),
        "tts_configured_engine": str(builtin_meta.get("configured_engine") or "auto"),
        "tts_available_engines": list(builtin_meta.get("available_engines") or []),
        "tts_streaming": bool(builtin_meta.get("streaming", builtin_avail)),
        "tts_url": tts_url_out,
        "tts_endpoint": "/api/voice/tts" if builtin_avail else "",
        "tts_stream_endpoint": "/api/voice/tts/stream" if builtin_avail else "",
        "tts_models": tts_models,
        "tts_voices": tts_voices,
        "tts_default_voice": tts_default_voice,
        "tts_warmed": bool(builtin_meta.get("warmed", False)),
        "tts_vram_loaded": bool(builtin_meta.get("vram_loaded", False)),
        "tts_idle_unload_sec": float(builtin_meta.get("idle_unload_sec") or 0.0),
        "tts_device": str(builtin_meta.get("device") or ("ready" if builtin_avail else "browser")),
        "browser_fallback": True,
        "daisugi_voice_installed": bool(daisugi_bin),
        "token_configured": bool(tok),
        "setup_hint": "daisugi voice serve",
        "details": {
            "stt": stt["detail"],
            "tts": tts_detail,
        },
        "probed_at": utc_now_iso(),
    }


def proxy_voice_audio(
    endpoint_kind: str,
    raw_body: bytes,
    content_type: str = "application/octet-stream",
    *,
    voice_url: str = DEFAULT_VOICE_URL,
    voice_token: str | None = None,
    home_dir: Path | None = None,
    timeout: float = VOICE_PROXY_TIMEOUT_SEC,
    prior_turns: list[Any] | None = None,
    cleanup: bool = True,
) -> tuple[int, dict[str, Any]]:
    """
    Proxy an audio blob cleanly to local `daisugi voice serve` (`/transcribe` or `/partial`).
    Passes bearer token when configured, auto-transcodes odd WAV/container formats via ffmpeg
    if the voice server reports `bad_audio`, and runs Wispr-style natural cleanup on final
    transcripts (returning both `raw_transcript` and `cleaned_transcript`).
    """
    if endpoint_kind not in ("transcribe", "partial"):
        return 400, {
            "ok": False,
            "error": f"Unsupported voice proxy endpoint: {endpoint_kind}",
            "browser_fallback": True,
            "timestamp": utc_now_iso(),
        }

    if not raw_body:
        return 400, {
            "ok": False,
            "error": "Empty audio payload.",
            "browser_fallback": True,
            "timestamp": utc_now_iso(),
        }

    if len(raw_body) > MAX_VOICE_AUDIO_BYTES:
        return 413, {
            "ok": False,
            "error": f"Audio payload exceeds {MAX_VOICE_AUDIO_BYTES} bytes cap.",
            "browser_fallback": True,
            "timestamp": utc_now_iso(),
        }

    # Support JSON envelope `{audio_b64, content_type, prior_turns, cleanup}` in addition to raw binary audio.
    send_bytes = raw_body
    send_ctype = (content_type or "application/octet-stream").strip()
    inline_prior_turns: list[Any] = []
    want_cleanup = bool(cleanup)
    looks_like_json = "application/json" in send_ctype.lower() or raw_body.lstrip()[:1] == b"{"
    if looks_like_json:
        parsed_in, err_in = parse_json_safe(raw_body.decode("utf-8", errors="replace"))
        if err_in or not isinstance(parsed_in, dict):
            return 400, {
                "ok": False,
                "error": "Invalid JSON audio envelope.",
                "browser_fallback": True,
                "timestamp": utc_now_iso(),
            }
        b64 = parsed_in.get("audio_b64") or parsed_in.get("audio")
        if not isinstance(b64, str) or not b64.strip():
            return 400, {
                "ok": False,
                "error": "JSON voice payload must include base64 field 'audio_b64'.",
                "browser_fallback": True,
                "timestamp": utc_now_iso(),
            }
        try:
            send_bytes = base64.b64decode("".join(b64.split()), validate=True)
        except Exception:
            return 400, {
                "ok": False,
                "error": "Invalid base64 in 'audio_b64'.",
                "browser_fallback": True,
                "timestamp": utc_now_iso(),
            }
        if not send_bytes:
            return 400, {
                "ok": False,
                "error": "Decoded 'audio_b64' audio payload is empty.",
                "browser_fallback": True,
                "timestamp": utc_now_iso(),
            }
        send_ctype = str(parsed_in.get("content_type") or "audio/wav").strip() or "audio/wav"
        if isinstance(parsed_in.get("prior_turns"), list):
            for turn in parsed_in["prior_turns"]:
                if isinstance(turn, dict):
                    inline_prior_turns.append(turn)
                elif isinstance(turn, str) and turn.strip():
                    inline_prior_turns.append({"text": turn.strip()})
        if "cleanup" in parsed_in:
            want_cleanup = bool(parsed_in["cleanup"])

    merged_prior_turns: list[Any] = []
    if prior_turns:
        merged_prior_turns.extend(prior_turns)
    if inline_prior_turns:
        merged_prior_turns.extend(inline_prior_turns)
    effective_prior_turns = merged_prior_turns or None

    base = voice_url.rstrip("/")
    target_url = f"{base}/{endpoint_kind}"
    tok = _resolve_voice_token(voice_token, home_dir=home_dir)

    def _post_once(url: str, body_bytes: bytes, ctype: str) -> tuple[int, str, str]:
        headers = {
            "Content-Type": ctype,
            "Accept": "application/json",
        }
        if tok:
            headers["Authorization"] = f"Bearer {tok}"
        req = urllib.request.Request(url, data=body_bytes, headers=headers, method="POST")
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            body_text = resp.read(262144).decode("utf-8", errors="replace")
            return int(resp.status), body_text, ""

    try:
        status, body_text, _ = _post_once(target_url, send_bytes, send_ctype)
    except urllib.error.HTTPError as exc:
        err_txt = exc.read(4096).decode("utf-8", errors="replace")
        # Auto-transcode non-PCM16 WAV / odd container formats when Parakeet returns bad_audio.
        if exc.code == 400 and "bad_audio" in err_txt:
            pcm16 = _transcode_audio_to_pcm16_wav(send_bytes)
            if pcm16:
                try:
                    status, body_text, _ = _post_once(target_url, pcm16, "audio/wav")
                except urllib.error.HTTPError as exc_retry:
                    err_retry = exc_retry.read(4096).decode("utf-8", errors="replace")
                    return int(exc_retry.code), {
                        "ok": False,
                        "offline": False,
                        "browser_fallback": True,
                        "error": scrub_text(
                            f"daisugi voice returned HTTP {exc_retry.code}: {err_retry[:200]}"
                        ),
                        "setup_hint": "daisugi voice serve",
                        "timestamp": utc_now_iso(),
                    }
                except Exception as exc_retry:
                    return 503, {
                        "ok": False,
                        "offline": True,
                        "browser_fallback": True,
                        "error": f"Local daisugi voice server is offline at {base}.",
                        "detail": scrub_text(str(exc_retry)[:200]),
                        "setup_hint": "Run `daisugi voice serve` to enable local STT.",
                        "command": "daisugi voice serve",
                        "timestamp": utc_now_iso(),
                    }
            else:
                return int(exc.code), {
                    "ok": False,
                    "offline": False,
                    "browser_fallback": True,
                    "error": scrub_text(f"daisugi voice returned HTTP {exc.code}: {err_txt[:200]}"),
                    "setup_hint": "daisugi voice serve",
                    "timestamp": utc_now_iso(),
                }
        elif endpoint_kind == "partial" and exc.code in (404, 405):
            try:
                status, body_text, _ = _post_once(f"{base}/transcribe", send_bytes, send_ctype)
            except urllib.error.HTTPError as exc2:
                err_txt2 = exc2.read(4096).decode("utf-8", errors="replace")
                return int(exc2.code), {
                    "ok": False,
                    "offline": False,
                    "browser_fallback": True,
                    "error": scrub_text(
                        f"daisugi voice returned HTTP {exc2.code}: {err_txt2[:200]}"
                    ),
                    "setup_hint": "daisugi voice serve",
                    "timestamp": utc_now_iso(),
                }
            except Exception as exc2:
                return 503, {
                    "ok": False,
                    "offline": True,
                    "browser_fallback": True,
                    "error": f"Local daisugi voice server is offline at {base}.",
                    "detail": scrub_text(str(exc2)[:200]),
                    "setup_hint": "Run `daisugi voice serve` to enable local STT, or use browser Web Speech API.",
                    "command": "daisugi voice serve",
                    "timestamp": utc_now_iso(),
                }
        else:
            return int(exc.code), {
                "ok": False,
                "offline": False,
                "browser_fallback": True,
                "error": scrub_text(f"daisugi voice returned HTTP {exc.code}: {err_txt[:200]}"),
                "setup_hint": "daisugi voice serve",
                "timestamp": utc_now_iso(),
            }
    except Exception as exc:
        return 503, {
            "ok": False,
            "offline": True,
            "browser_fallback": True,
            "error": f"Local daisugi voice server is offline at {base}.",
            "detail": scrub_text(str(exc)[:200]),
            "setup_hint": "Run `daisugi voice serve` to enable local STT, or use browser Web Speech API.",
            "command": "daisugi voice serve",
            "timestamp": utc_now_iso(),
        }

    parsed, _ = parse_json_safe(body_text)
    if isinstance(parsed, dict):
        raw_transcript = scrub_text(
            str(
                parsed.get("raw_text") or parsed.get("text") or parsed.get("transcript") or ""
            ).strip()
        )
        engine_name = str(parsed.get("engine") or parsed.get("model") or "daisugi-voice")
        duration_s = parsed.get("duration_s")
        rtf = parsed.get("rtf")
    else:
        raw_transcript = scrub_text(body_text.strip())
        engine_name = "daisugi-voice"
        duration_s = None
        rtf = None

    if endpoint_kind == "transcribe" and want_cleanup and raw_transcript:
        clean_res = clean_transcript_wispr(raw_transcript, prior_turns=effective_prior_turns)
        cleaned_transcript = clean_res["cleaned_transcript"]
        cleaned_flag = bool(clean_res["cleaned"])
        cleanup_mode = str(clean_res["cleanup_mode"])
    else:
        cleaned_transcript = raw_transcript
        cleaned_flag = False
        cleanup_mode = "none"

    out_payload: dict[str, Any] = {
        "ok": True,
        "text": cleaned_transcript,
        "raw_transcript": raw_transcript,
        "cleaned_transcript": cleaned_transcript,
        "cleaned": cleaned_flag,
        "cleanup_mode": cleanup_mode,
        "partial": endpoint_kind == "partial",
        "engine": engine_name,
        "timestamp": utc_now_iso(),
    }
    if duration_s is not None:
        out_payload["duration_s"] = duration_s
    if rtf is not None:
        out_payload["rtf"] = rtf
    if isinstance(parsed, dict):
        out_payload["raw"] = parsed
    return status, out_payload


# ---------------------------------------------------------------------------
# Isolated Per-State-Dir Rolling Conversation History (`chat_history.jsonl`)
# ---------------------------------------------------------------------------


class ChatHistoryStore:
    """
    Rolling append-only JSONL conversation log backed by `<state_dir>/chat_history.jsonl`.
    Shared between Canopy Desktop PWA and Coppice Terminal Shadow; isolated per state_dir.
    """

    def __init__(self, state_dir: Path, *, max_records: int = MAX_CHAT_HISTORY_RECORDS) -> None:
        self.state_dir = Path(state_dir).expanduser()
        self.history_path = self.state_dir / "chat_history.jsonl"
        self.max_records = max(10, int(max_records))
        self._lock = threading.Lock()

    def _read_all_unlocked(self) -> list[dict[str, Any]]:
        if not self.history_path.is_file():
            return []
        records: list[dict[str, Any]] = []
        try:
            raw_lines = self.history_path.read_text(encoding="utf-8", errors="replace").splitlines()
        except OSError:
            return []
        for line in raw_lines:
            stripped = line.strip()
            if not stripped:
                continue
            obj, _ = parse_json_safe(stripped)
            if isinstance(obj, dict):
                records.append(obj)
        return records

    def append(self, turn: dict[str, Any]) -> dict[str, Any]:
        """Append one turn record atomically, pruning cleanly above `max_records`."""
        with self._lock:
            self.state_dir.mkdir(parents=True, exist_ok=True)
            records = self._read_all_unlocked()
            records.append(turn)
            if len(records) > self.max_records:
                records = records[-self.max_records :]
                tmp_path = self.history_path.with_suffix(".jsonl.tmp")
                content = "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in records)
                tmp_path.write_text(content, encoding="utf-8")
                os.replace(tmp_path, self.history_path)
            else:
                with self.history_path.open("a", encoding="utf-8") as fh:
                    fh.write(json.dumps(turn, ensure_ascii=False) + "\n")
        return turn

    def read(self, *, limit: int = 40, repo_id: str | None = None) -> dict[str, Any]:
        """Return recent conversation turns plus flattened role-based messages."""
        safe_limit = max(1, min(200, int(limit)))
        with self._lock:
            records = self._read_all_unlocked()
        if repo_id and str(repo_id).strip():
            rq = str(repo_id).strip().lower()
            records = [r for r in records if str(r.get("repo_id") or "").lower() == rq]
        recent = records[-safe_limit:]

        messages: list[dict[str, Any]] = []
        for t in recent:
            if t.get("user_text"):
                messages.append(
                    {
                        "id": f"{t.get('request_id', '')}:u",
                        "role": "user",
                        "text": t.get("user_text", ""),
                        "spoken": bool(t.get("spoken")),
                        "target_type": t.get("target_type", "steward"),
                        "repo_id": t.get("repo_id", ""),
                        "repo_name": t.get("repo_name", ""),
                        "session_id": t.get("session_id", ""),
                        "harness": t.get("harness", ""),
                        "timestamp": t.get("timestamp", ""),
                    }
                )
            if t.get("reply_text"):
                messages.append(
                    {
                        "id": f"{t.get('request_id', '')}:a",
                        "role": "assistant",
                        "text": t.get("reply_text", ""),
                        "speak": bool(t.get("speak")),
                        "mode": t.get("mode", ""),
                        "target_type": t.get("target_type", "steward"),
                        "repo_id": t.get("repo_id", ""),
                        "repo_name": t.get("repo_name", ""),
                        "session_id": t.get("session_id", ""),
                        "harness": t.get("harness", ""),
                        "request_id": t.get("request_id", ""),
                        "timestamp": t.get("timestamp", ""),
                    }
                )

        return {
            "ok": True,
            "history_path": str(self.history_path),
            "total": len(records),
            "limit": safe_limit,
            "turns": recent,
            "messages": messages,
            "timestamp": utc_now_iso(),
        }

    def clear(self) -> dict[str, Any]:
        with self._lock:
            try:
                if self.history_path.exists():
                    self.history_path.unlink()
            except OSError:
                pass
        return {"ok": True, "cleared": True, "timestamp": utc_now_iso()}


# ---------------------------------------------------------------------------
# Ongoing Conversational Turn Endpoint (`POST /api/chat`)
# ---------------------------------------------------------------------------


def _resolve_repo_context(
    repo_id: str,
    world: dict[str, Any] | None,
) -> tuple[str, str]:
    """Resolve human-readable repo_name and filesystem path from canonical world."""
    if not repo_id or not isinstance(world, dict):
        return "", ""
    q = repo_id.strip().lower()
    for lead in world.get("workshopLeads", []) or []:
        if str(lead.get("id") or "").lower() == q or str(lead.get("name") or "").lower() == q:
            return str(lead.get("name") or ""), str(lead.get("path") or "")
    for entry in world.get("entries", []) or []:
        eid = str(entry.get("id") or entry.get("repo_id") or "").lower()
        ename = str(entry.get("name") or "").lower()
        if q in (eid, ename):
            return str(entry.get("name") or ""), str(entry.get("path") or "")
    return "", ""


def _forward_via_chat_cmd(
    chat_cmd: str,
    *,
    message: str,
    target_type: str,
    repo_id: str,
    repo_name: str,
    repo_path: str,
    session_id: str,
    harness: str,
    branch: str = "root",
    warden_mode: str = DEFAULT_WARDEN_MODE,
    log_to_pando: bool = False,
    spoken: bool,
    request_id: str,
    env: dict[str, str] | None = None,
    timeout: float = DEFAULT_TURN_TIMEOUT_SEC,
    cancel_event: threading.Event | None = None,
    on_proc: Callable[[subprocess.Popen[str]], None] | None = None,
    on_delta: Callable[[str], None] | None = None,
    on_status: Callable[[str], None] | None = None,
) -> tuple[bool, str, dict[str, Any]]:
    """
    Execute an operator-configured `--chat-cmd` strictly argv-only (`shell=False`).
    Context is passed via CANOPY_CHAT_* env vars and message is passed after `--`.
    """
    try:
        argv = shlex.split(chat_cmd)
    except ValueError as exc:
        return False, f"Invalid --chat-cmd syntax: {exc}", {"error": str(exc)}
    if not argv:
        return False, "Empty --chat-cmd.", {"error": "empty_cmd"}

    run_env = dict(env if env is not None else os.environ)
    run_env.update(
        {
            "CANOPY_CHAT_TARGET": target_type,
            "CANOPY_CHAT_REPO_ID": repo_id,
            "CANOPY_CHAT_REPO_NAME": repo_name,
            "CANOPY_CHAT_REPO_PATH": repo_path,
            "CANOPY_CHAT_SESSION_ID": session_id,
            "CANOPY_CHAT_HARNESS": harness,
            "CANOPY_HARNESS": harness,
            "CANOPY_CHAT_BRANCH": branch,
            "CANOPY_WARDEN": warden_mode,
            "CANOPY_LOG_PANDO": "1" if log_to_pando else "0",
            "CANOPY_CHAT_SPOKEN": "1" if spoken else "0",
            "CANOPY_CHAT_REQUEST_ID": request_id,
            "CANOPY_CHAT_MESSAGE": message,
        }
    )

    if on_status is not None:
        on_status("Streaming via chat command...")

    def _on_cmd_line(raw_line: str) -> None:
        if on_delta is None:
            return
        stripped = raw_line.strip()
        if stripped.startswith("{") and stripped.endswith("}"):
            parsed_line, _ = parse_json_safe(stripped)
            if isinstance(parsed_line, dict) and isinstance(parsed_line.get("reply_text"), str):
                on_delta(scrub_stream_delta(parsed_line["reply_text"]))
                return
        clean = scrub_stream_delta(raw_line)
        if clean:
            on_delta(clean)

    cmd = argv + ["--", message]
    res = run_cmd(
        cmd,
        timeout=timeout,
        cwd=repo_path,
        env=run_env,
        cancel_event=cancel_event,
        on_proc=on_proc,
        on_stdout_line=_on_cmd_line if on_delta is not None else None,
    )
    receipt = {
        "returncode": res["returncode"],
        "elapsed_ms": res["elapsed_ms"],
        "timed_out": res["timed_out"],
        "cancelled": bool(res.get("cancelled", False)),
        "shell_exec": False,
        "command": argv + ["--", "<message>"],
    }
    if not res["ok"]:
        err_txt = scrub_text(
            (res["stderr"] or res.get("error") or "chat command failed").strip()[:300]
        )
        return False, err_txt, receipt

    stdout = res["stdout"].strip()
    parsed, _ = parse_json_safe(stdout)
    if isinstance(parsed, dict) and isinstance(parsed.get("reply_text"), str):
        reply = scrub_markdown(parsed["reply_text"])
    else:
        reply = scrub_markdown(stdout) or "Command completed with no output."
    return True, reply, receipt


def _forward_via_antigravity_ls(
    *,
    message: str,
    repo_name: str,
    repo_path: str,
    session_id: str,
    env: dict[str, str] | None = None,
    timeout: float = 8.0,
    turn_timeout: float = DEFAULT_TURN_TIMEOUT_SEC,
    cancel_event: threading.Event | None = None,
    on_proc: Callable[[subprocess.Popen[str]], None] | None = None,
    on_delta: Callable[[str], None] | None = None,
    on_status: Callable[[str], None] | None = None,
) -> tuple[bool, str, dict[str, Any]]:
    """
    Forward a live conversation turn using local Antigravity `ConversationService`
    when `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` are present in env.
    Strictly HTTP+JSON to loopback/local address, zero shell invocation.
    """
    if AGY_HELD:
        # A prompt to the conversation service runs the same agent as the CLI.
        return False, "", {"available": False, "reason": AGY_HELD_REASON}
    src_env = env if env is not None else os.environ
    ls_addr = (src_env.get("ANTIGRAVITY_LS_ADDRESS") or "").strip()
    csrf = (src_env.get("ANTIGRAVITY_CSRF_TOKEN") or "").strip()
    if not ls_addr or not csrf:
        return False, "", {"available": False}

    # Refuse non-local hostnames unless explicitly loopback to stay fail-closed.
    host_part = ls_addr.split(":", 1)[0].strip().lower()
    if host_part not in ("127.0.0.1", "localhost", "::1"):
        return False, "", {"available": False, "reason": "non_loopback_ls_address"}

    headers = {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        "x-antigravity-csrf-token": csrf,
    }

    def _call_ls(method: str, body: dict[str, Any]) -> tuple[bool, dict[str, Any], str]:
        url = f"http://{ls_addr}/product.v1.ConversationService/{method}"
        raw = json.dumps(body, ensure_ascii=False).encode("utf-8")
        req = urllib.request.Request(url, data=raw, headers=headers, method="POST")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                txt = resp.read(262144).decode("utf-8", errors="replace")
                parsed, _ = parse_json_safe(txt)
                return True, (parsed if isinstance(parsed, dict) else {}), ""
        except Exception as exc:
            return False, {}, str(exc)

    # If targeting a specific existing session, read its live runState first.
    if session_id and session_id != "new":
        ok_get, conv, _ = _call_ls("GetConversation", {"conversationId": session_id})
        if ok_get and conv:
            state = conv.get("state") if isinstance(conv.get("state"), dict) else {}
            run_state = str(state.get("runState") or "RUN_STATE_IDLE")
            summary = scrub_text(str(state.get("summary") or ""))
            # Also try live `agy --conversation <id>` (streaming NDJSON when callbacks provided) for true multi-turn reply.
            agy_bin = _which("agy", env=dict(src_env))
            if agy_bin and re.fullmatch(r"[A-Za-z0-9._-]{4,128}", session_id):
                use_stream = on_delta is not None or on_status is not None
                agy_parser = AgyStreamParser() if use_stream else None
                fmt = "stream-json" if use_stream else "text"
                if use_stream and on_status is not None:
                    on_status("Streaming via agy conversation...")
                res = run_cmd(
                    [
                        agy_bin,
                        "--conversation",
                        session_id,
                        "--output-format",
                        fmt,
                        f"--print={message}",
                    ],
                    timeout=turn_timeout,
                    cwd=repo_path if repo_path and Path(repo_path).is_dir() else None,
                    env=dict(src_env),
                    cancel_event=cancel_event,
                    on_proc=on_proc,
                    on_stdout_line=(
                        (
                            lambda ln: agy_parser.feed_line(
                                ln, on_delta=on_delta, on_status=on_status
                            )
                        )  # type: ignore[union-attr]
                        if agy_parser is not None
                        else None
                    ),
                )
                if res["ok"]:
                    reply_out = (
                        agy_parser.final_text() if agy_parser is not None else ""
                    ) or scrub_markdown(res["stdout"])
                    if reply_out:
                        return (
                            True,
                            reply_out,
                            {
                                "transport": "agy-cli-conversation",
                                "conversation_id": session_id,
                                "run_state": run_state,
                                "shell_exec": False,
                                "elapsed_ms": res["elapsed_ms"],
                            },
                        )
            # Otherwise report live ConversationService state honestly.
            return (
                False,
                "",
                {
                    "available": True,
                    "conversation_id": session_id,
                    "run_state": run_state,
                    "summary": summary,
                },
            )

    # Create a new live conversation when explicitly requested (session_id == "new" or empty).
    create_body: dict[str, Any] = {
        "title": f"Canopy: {repo_name or 'Workshop'}",
        "tags": ["canopy"],
        "prompt": [{"text": message}],
    }
    proj_id = (src_env.get("ANTIGRAVITY_PROJECT_ID") or "").strip()
    if proj_id:
        create_body["projectId"] = proj_id

    ok_cr, created, err_cr = _call_ls("CreateConversation", create_body)
    if not ok_cr:
        return False, "", {"available": False, "error": scrub_text(err_cr[:180])}

    conv = created.get("conversation") if isinstance(created.get("conversation"), dict) else created
    cid = str(conv.get("id") or "")
    reply = f"Started live Antigravity conversation {cid[:12] or 'session'} on {repo_name or 'workspace'}."
    return (
        True,
        scrub_text(reply),
        {
            "transport": "antigravity-conversation-service",
            "conversation_id": cid,
            "ls_address": ls_addr,
            "shell_exec": False,
        },
    )


def _summarize_steward_reply_context(
    steward_state: dict[str, Any],
    *,
    request_id: str,
    repo_id: str,
) -> dict[str, Any]:
    """Extract concise read-only inbox & ledger context from stateless Steward state."""
    inbox = steward_state.get("inbox") if isinstance(steward_state.get("inbox"), list) else []
    ledger = steward_state.get("ledger") if isinstance(steward_state.get("ledger"), list) else []

    pending_count = 0
    for item in inbox:
        if isinstance(item, dict):
            st = str(item.get("status") or "pending").lower()
            if st in ("pending", "queued", "unread", "new", "open", ""):
                pending_count += 1

    latest_ledger_note = ""
    for entry in reversed(ledger[-10:]):
        if not isinstance(entry, dict):
            continue
        txt = str(
            entry.get("summary")
            or entry.get("outcome")
            or entry.get("body")
            or entry.get("result")
            or ""
        ).strip()
        if not txt:
            continue
        if request_id and request_id in json.dumps(entry, ensure_ascii=False):
            latest_ledger_note = scrub_text(txt[:200])
            break
        if repo_id and repo_id.lower() in txt.lower():
            latest_ledger_note = scrub_text(txt[:200])
            break
        if not latest_ledger_note:
            latest_ledger_note = scrub_text(txt[:160])

    return {
        "inbox_total": len(inbox),
        "inbox_pending": pending_count,
        "ledger_total": len(ledger),
        "latest_ledger": latest_ledger_note,
        "run_once_ready": bool((steward_state.get("config") or {}).get("run_once_ready")),
    }


def handle_chat_turn(
    body: dict[str, Any],
    *,
    root_dir: Path,
    history_store: ChatHistoryStore,
    world: dict[str, Any] | None = None,
    steward_state_dir: Path | None = None,
    home_dir: Path | None = None,
    chat_cmd: str | None = None,
    allow_live_ls: bool = False,
    default_harness: str = "auto",
    default_warden: str = DEFAULT_WARDEN_MODE,
    env: dict[str, str] | None = None,
    cancel_event: threading.Event | None = None,
    on_proc: Callable[[subprocess.Popen[str]], None] | None = None,
    on_delta: Callable[[str], None] | None = None,
    on_status: Callable[[str], None] | None = None,
) -> tuple[int, dict[str, Any]]:
    """
    Process one ongoing conversational turn (`POST /api/chat`).
    Enforces strict `< 7168` byte cap (Theorem T4) and argv-only execution (`shell=False`).
    Routes cleanly through:
      1. Explicit `--chat-cmd` argv-only override if configured
      2. Optional live Antigravity ConversationService when `allow_live_ls` and targeting a session
      3. Pluggable stateless harness runner (`harnesses.py`) when `harness != "steward"`
      4. Stateless Pure Steward queue (`daisugi steward send`) when `harness == "steward"`
    """
    if not isinstance(body, dict):
        return 400, {
            "ok": False,
            "error": "Request body must be a JSON object.",
            "timestamp": utc_now_iso(),
        }

    raw_msg = body.get("message")
    if not isinstance(raw_msg, str):
        return 400, {
            "ok": False,
            "error": "Field 'message' is required and must be a string.",
            "timestamp": utc_now_iso(),
        }
    if "\x00" in raw_msg:
        return 400, {
            "ok": False,
            "error": "Field 'message' must not contain null bytes.",
            "timestamp": utc_now_iso(),
        }
    message = raw_msg.strip()
    if not message:
        return 400, {
            "ok": False,
            "error": "Field 'message' must be non-empty.",
            "timestamp": utc_now_iso(),
        }

    raw_msg_bytes = len(message.encode("utf-8"))
    if raw_msg_bytes >= HARD_STEWARD_CAP_BYTES or raw_msg_bytes > MAX_SEND_BYTES:
        return 400, {
            "ok": False,
            "error": (
                f"Message is {raw_msg_bytes} bytes, exceeding Canopy's strict < 7168-byte cap "
                f"(enforced limit: {MAX_SEND_BYTES} bytes)."
            ),
            "max_bytes": MAX_SEND_BYTES,
            "hard_cap_bytes": HARD_STEWARD_CAP_BYTES,
            "timestamp": utc_now_iso(),
        }

    target_type = str(body.get("target_type") or "steward").strip().lower()
    if target_type not in VALID_TARGET_TYPES:
        target_type = "steward"

    repo_id = (
        str(body.get("repo_id") or body.get("project_id") or "").replace("\x00", "").strip()[:64]
    )
    lead_id_req = str(body.get("lead_id") or "").replace("\x00", "").strip()[:64]
    session_id = str(body.get("session_id") or "").replace("\x00", "").strip()[:128]
    raw_harness = str(body.get("harness") or "").replace("\x00", "").strip().lower()[:32]
    effective_harness = raw_harness or str(default_harness or "auto").strip().lower() or "auto"
    warden_mode = request_warden_mode(body, default_warden)
    raw_branch = body.get("branch")
    clean_branch = validate_branch(str(raw_branch) if raw_branch is not None else "root")
    if clean_branch is None:
        return 400, {
            "ok": False,
            "error": "Invalid Pando branch name.",
            "timestamp": utc_now_iso(),
        }
    clean_store = validate_store(str(body.get("store") or "work"))
    if clean_store is None:
        return 400, {
            "ok": False,
            "error": "Invalid Pando store name.",
            "timestamp": utc_now_iso(),
        }
    log_to_pando = bool(body.get("log_to_pando", False))
    dry_run = bool(body.get("dry_run", False))
    model_override = str(body.get("model") or "").replace("\x00", "").strip()[:96] or None
    spoken = bool(body.get("spoken", False))

    repo_name, repo_path = _resolve_repo_context(repo_id, world)
    if not repo_name and body.get("project_name"):
        repo_name = str(body.get("project_name")).replace("\x00", "").strip()[:120]
    if not repo_path and body.get("repo_path"):
        repo_path = str(body.get("repo_path")).replace("\x00", "").strip()[:512]

    # Auto-resolve any of the 17 stateless leads from lead_id, repo_id, project_name, branch, or repo_path.
    matched_lead = resolve_stateless_lead(
        lead_id_req or repo_id or repo_name,
        branch=clean_branch if clean_branch not in ("root", "main") else None,
        repo_path=repo_path or None,
        home_dir=home_dir,
    )
    if matched_lead is None and target_type == "steward" and not repo_id and not lead_id_req:
        matched_lead = resolve_stateless_lead("steward", home_dir=home_dir)

    lead_id = ""
    lead_name = ""
    lead_rules = ""
    lead_view_bytes: int | None = None
    if matched_lead is not None:
        lead_id = str(matched_lead.get("id") or "")
        lead_name = str(matched_lead.get("name") or "")
        lead_rules = read_lead_rules(matched_lead)
        lead_view_bytes = int(matched_lead.get("view_bytes") or 24576)
        lead_ws = str(matched_lead.get("workspace") or "").strip()
        # A lead that was only guessed does not move the turn out of the root.
        if lead_ws and (lead_id_req or (not repo_path and folder_in_root(root_dir, lead_ws))):
            repo_path = lead_ws
        if not repo_name:
            repo_name = lead_name
        if not repo_id:
            repo_id = lead_id
        lead_branch = str(matched_lead.get("pando_branch") or "").strip()
        if lead_branch and (
            raw_branch is None
            or str(raw_branch).strip().lower() in ("", "root", "main")
            or lead_id_req
        ):
            vb = validate_branch(lead_branch)
            if vb is not None:
                clean_branch = vb
        lead_store = str(matched_lead.get("pando_store") or "").strip()
        if lead_store and not body.get("store"):
            vs = validate_store(lead_store)
            if vs is not None:
                clean_store = vs

    # The last word on the folder, whoever named it: the request, the world
    # scan or a lead's own workspace.
    folder = folder_in_root(root_dir, repo_path)
    if folder is None:
        return 400, {
            "ok": False,
            "error": f"The turn's folder is not in the workspace root: {repo_path}. Start the daemon with a --root that holds it.",
            "timestamp": utc_now_iso(),
        }
    repo_path = str(folder)

    req_id = sanitize_request_id(body.get("request_id"), repo_id or target_type)

    # Validate full formatted Steward envelope against < 7168 cap BEFORE any action!
    steward_req_body = {
        "project_id": repo_id or target_type,
        "project_name": repo_name or (f"{effective_harness}:{session_id}" if session_id else ""),
        "path": repo_path,
        "message": (
            f"[target={target_type}"
            + (f" harness={effective_harness}" if effective_harness else "")
            + (f" branch={clean_branch}" if clean_branch != "root" else "")
            + (f" session={session_id}" if session_id else "")
            + (" voice=1" if spoken else "")
            + f"]\n{message}"
        ),
        "request_id": req_id,
    }
    try:
        _formatted_payload, req_id = build_steward_payload(steward_req_body)
    except ValueError as exc:
        return 400, {
            "ok": False,
            "error": str(exc),
            "max_bytes": MAX_SEND_BYTES,
            "hard_cap_bytes": HARD_STEWARD_CAP_BYTES,
            "timestamp": utc_now_iso(),
        }

    now_iso = utc_now_iso()
    repo_label = repo_name or repo_id or "Workshop Floor"

    # Route 1: Explicit `--chat-cmd` live conversational bridge (argv-only, shell=False).
    effective_chat_cmd = (chat_cmd or os.environ.get("CANOPY_CHAT_CMD") or "").strip()
    if effective_chat_cmd:
        ok_cmd, reply_text, receipt = _forward_via_chat_cmd(
            effective_chat_cmd,
            message=message,
            target_type=target_type,
            repo_id=repo_id,
            repo_name=repo_name,
            repo_path=repo_path,
            session_id=session_id,
            harness=effective_harness,
            branch=clean_branch,
            warden_mode=warden_mode,
            log_to_pando=log_to_pando,
            spoken=spoken,
            request_id=req_id,
            env=env,
            cancel_event=cancel_event,
            on_proc=on_proc,
            on_delta=on_delta,
            on_status=on_status,
        )
        turn = {
            "request_id": req_id,
            "timestamp": now_iso,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": effective_harness,
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "user_text": scrub_text(message),
            "reply_text": reply_text,
            "spoken": spoken,
            "speak": spoken and ok_cmd,
            "mode": "chat-cmd" if ok_cmd else "chat-cmd-error",
            "receipt": receipt,
        }
        history_store.append(turn)
        return (200 if ok_cmd else 502), {
            "ok": ok_cmd,
            "mode": turn["mode"],
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": effective_harness,
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "request_id": req_id,
            "reply_text": reply_text,
            "speak": turn["speak"],
            "receipt": receipt,
            "turn": turn,
            "timestamp": now_iso,
        }

    # Route 2: Optional live Antigravity ConversationService forwarding when targeting an active session.
    if allow_live_ls and not dry_run and target_type == "session" and raw_harness in ("", "agy"):
        ok_ls, reply_ls, receipt_ls = _forward_via_antigravity_ls(
            message=message,
            repo_name=repo_label,
            repo_path=repo_path,
            session_id=session_id,
            env=env,
            cancel_event=cancel_event,
            on_proc=on_proc,
            on_delta=on_delta,
            on_status=on_status,
        )
        if ok_ls:
            turn = {
                "request_id": req_id,
                "timestamp": now_iso,
                "target_type": target_type,
                "repo_id": repo_id,
                "repo_name": repo_name,
                "session_id": str(receipt_ls.get("conversation_id") or session_id),
                "harness": raw_harness or "agy",
                "branch": clean_branch,
                "warden_mode": warden_mode,
                "user_text": scrub_text(message),
                "reply_text": reply_ls,
                "spoken": spoken,
                "speak": spoken,
                "mode": "agy-live",
                "receipt": receipt_ls,
            }
            history_store.append(turn)
            return 200, {
                "ok": True,
                "mode": "agy-live",
                "target_type": target_type,
                "repo_id": repo_id,
                "repo_name": repo_name,
                "session_id": turn["session_id"],
                "harness": turn["harness"],
                "branch": clean_branch,
                "warden_mode": warden_mode,
                "request_id": req_id,
                "reply_text": reply_ls,
                "speak": spoken,
                "receipt": receipt_ls,
                "turn": turn,
                "timestamp": now_iso,
            }

    # Route 3: Pluggable stateless harness runner (`harnesses.py`) when harness != "steward".
    if effective_harness != "steward":
        recent = history_store.read(limit=4, repo_id=repo_id or None).get("turns", [])
        ok_h, reply_h, receipt_h = run_stateless_turn(
            message,
            harness=effective_harness,
            model=model_override,
            warden_mode=warden_mode,
            store=clean_store,
            branch=clean_branch,
            target_type=target_type,
            repo_id=repo_id,
            repo_name=repo_name,
            repo_path=repo_path,
            lead_id=lead_id,
            lead_name=lead_name,
            lead_rules=lead_rules,
            recent_turns=recent,
            include_pando_view=bool(body.get("include_pando_view", True)),
            pando_view_cap_bytes=lead_view_bytes or (24 * 1024),
            log_to_pando=bool(log_to_pando and not dry_run),
            dry_run=dry_run,
            home_dir=home_dir,
            env=env,
            cancel_event=cancel_event,
            on_proc=on_proc,
            on_delta=on_delta,
            on_status=on_status,
        )
        resolved_h = str(receipt_h.get("resolved_harness") or effective_harness)
        mode_h = (
            "stateless-dry-run"
            if dry_run and ok_h
            else ("stateless-harness" if ok_h else "stateless-harness-error")
        )
        turn = {
            "request_id": req_id,
            "timestamp": now_iso,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "lead_id": lead_id,
            "lead_name": lead_name,
            "stateless_lead": bool(lead_id),
            "session_id": session_id,
            "harness": resolved_h,
            "requested_harness": effective_harness,
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "user_text": scrub_text(message),
            "reply_text": reply_h,
            "spoken": spoken,
            "speak": spoken and ok_h and not dry_run,
            "mode": mode_h,
            "receipt": receipt_h,
        }
        if not dry_run:
            history_store.append(turn)

        if ok_h:
            http_status = 200
        elif receipt_h.get("error") in ("unknown_harness", "invalid_branch", "invalid_store"):
            http_status = 400
        elif receipt_h.get("error") in ("binary_unavailable", "harness_held"):
            http_status = 503
        else:
            http_status = 502

        return http_status, {
            "ok": ok_h,
            "mode": mode_h,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "lead_id": lead_id,
            "lead_name": lead_name,
            "stateless_lead": bool(lead_id),
            "workspace": repo_path,
            "session_id": session_id,
            "harness": resolved_h,
            "requested_harness": effective_harness,
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "log_to_pando": log_to_pando,
            "dry_run": dry_run,
            "request_id": req_id,
            "reply_text": reply_h,
            "speak": turn["speak"],
            "receipt": receipt_h,
            "turn": turn,
            "timestamp": now_iso,
        }

    # Route 4: Stateless Pure Steward dispatch + ledger/inbox reply context (`harness == "steward"`).
    st_code, st_res = steward_send(steward_req_body, state_dir=steward_state_dir, env=env)
    if st_code == 200 and st_res.get("ok"):
        st_state = probe_steward_state(state_dir=steward_state_dir, home_dir=home_dir, env=env)
        ctx_info = _summarize_steward_reply_context(st_state, request_id=req_id, repo_id=repo_id)

        dup_note = " (idempotent duplicate)" if st_res.get("duplicate") else ""
        reply_parts = [f"Queued for Steward ({req_id}) on {repo_label}{dup_note}."]
        if session_id:
            reply_parts.append(
                f"Context tagged for {effective_harness or 'session'} {session_id[:16]}."
            )
        if ctx_info["latest_ledger"]:
            reply_parts.append(f"Latest ledger: {ctx_info['latest_ledger']}")
        else:
            reply_parts.append(f"Inbox now holds {ctx_info['inbox_pending']} pending item(s).")

        reply_text = scrub_text(" ".join(reply_parts))
        turn = {
            "request_id": req_id,
            "timestamp": now_iso,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": "steward",
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "user_text": scrub_text(message),
            "reply_text": reply_text,
            "spoken": spoken,
            "speak": spoken,
            "mode": "steward-queued",
            "receipt": st_res,
            "steward_context": ctx_info,
        }
        history_store.append(turn)
        return 200, {
            "ok": True,
            "mode": "steward-queued",
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": "steward",
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "request_id": req_id,
            "reply_text": reply_text,
            "speak": spoken,
            "receipt": st_res,
            "steward_context": ctx_info,
            "turn": turn,
            "timestamp": now_iso,
        }

    # Graceful L0-only fallback when daisugi CLI is not installed on the machine.
    if st_code == 503:
        reply_text = scrub_text(
            f"Recorded locally for {repo_label} ({req_id}). "
            "Install daisugi to queue messages into Pure Steward, or pass --chat-cmd to wire a live chat backend."
        )
        turn = {
            "request_id": req_id,
            "timestamp": now_iso,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": "steward",
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "user_text": scrub_text(message),
            "reply_text": reply_text,
            "spoken": spoken,
            "speak": spoken,
            "mode": "local-log-only",
            "receipt": st_res,
        }
        history_store.append(turn)
        return 200, {
            "ok": True,
            "mode": "local-log-only",
            "steward_wired": False,
            "target_type": target_type,
            "repo_id": repo_id,
            "repo_name": repo_name,
            "session_id": session_id,
            "harness": "steward",
            "branch": clean_branch,
            "warden_mode": warden_mode,
            "request_id": req_id,
            "reply_text": reply_text,
            "speak": spoken,
            "receipt": st_res,
            "setup_hint": "Install daisugi for L4 Pure Steward dispatch, or restart canopy_daemon.py with --chat-cmd.",
            "turn": turn,
            "timestamp": now_iso,
        }

    # Real error from steward_send (e.g. non-zero exit code).
    err_reply = scrub_text(
        st_res.get("error") or st_res.get("stderr") or "Steward dispatch failed."
    )
    return st_code, {
        "ok": False,
        "mode": "steward-error",
        "target_type": target_type,
        "repo_id": repo_id,
        "repo_name": repo_name,
        "harness": "steward",
        "branch": clean_branch,
        "warden_mode": warden_mode,
        "request_id": req_id,
        "error": err_reply,
        "reply_text": err_reply,
        "speak": False,
        "receipt": st_res,
        "timestamp": now_iso,
    }


# ---------------------------------------------------------------------------
# Async Non-Aborting Chat Job Queue (`POST /api/chat` with `async: true`)
# ---------------------------------------------------------------------------


def validate_chat_request(
    body: dict[str, Any],
    *,
    default_harness: str = "auto",
    default_warden: str = DEFAULT_WARDEN_MODE,
    home_dir: Path | None = None,
    env: dict[str, str] | None = None,
) -> tuple[bool, tuple[int, dict[str, Any]] | None, dict[str, Any]]:
    """
    Synchronously validate an incoming `/api/chat` payload BEFORE spawning an async worker:
      - enforces strict `< 7168` byte cap (Theorem T4)
      - rejects null bytes, empty messages, and invalid branch/store names
      - resolves display harness and warden mode immediately for HTTP 202 metadata
    """
    if not isinstance(body, dict):
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": "Request body must be a JSON object.",
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )

    raw_msg = body.get("message")
    if not isinstance(raw_msg, str):
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": "Field 'message' is required and must be a string.",
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )
    if "\x00" in raw_msg:
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": "Field 'message' must not contain null bytes.",
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )
    message = raw_msg.strip()
    if not message:
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": "Field 'message' must be non-empty.",
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )

    raw_msg_bytes = len(message.encode("utf-8"))
    if raw_msg_bytes >= HARD_STEWARD_CAP_BYTES or raw_msg_bytes > MAX_SEND_BYTES:
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": (
                        f"Message is {raw_msg_bytes} bytes, exceeding Canopy's strict < 7168-byte cap "
                        f"(enforced limit: {MAX_SEND_BYTES} bytes)."
                    ),
                    "max_bytes": MAX_SEND_BYTES,
                    "hard_cap_bytes": HARD_STEWARD_CAP_BYTES,
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )

    clean_branch = validate_branch(
        str(body.get("branch")) if body.get("branch") is not None else "root"
    )
    if clean_branch is None:
        return (
            False,
            (400, {"ok": False, "error": "Invalid Pando branch name.", "timestamp": utc_now_iso()}),
            {},
        )

    clean_store = validate_store(str(body.get("store") or "work"))
    if clean_store is None:
        return (
            False,
            (400, {"ok": False, "error": "Invalid Pando store name.", "timestamp": utc_now_iso()}),
            {},
        )

    target_type = str(body.get("target_type") or "steward").strip().lower()
    if target_type not in VALID_TARGET_TYPES:
        target_type = "steward"

    repo_id = (
        str(body.get("repo_id") or body.get("project_id") or "").replace("\x00", "").strip()[:64]
    )
    session_id = str(body.get("session_id") or "").replace("\x00", "").strip()[:128]
    raw_harness = str(body.get("harness") or "").replace("\x00", "").strip().lower()[:32]
    effective_harness = raw_harness or str(default_harness or "auto").strip().lower() or "auto"
    warden_mode = request_warden_mode(body, default_warden)

    req_id = sanitize_request_id(body.get("request_id"), repo_id or target_type)
    steward_req_body = {
        "project_id": repo_id or target_type,
        "project_name": str(body.get("project_name") or "").replace("\x00", "").strip()[:120],
        "path": str(body.get("repo_path") or "").replace("\x00", "").strip()[:512],
        "message": (
            f"[target={target_type}"
            + (f" harness={effective_harness}" if effective_harness else "")
            + (f" branch={clean_branch}" if clean_branch != "root" else "")
            + (f" session={session_id}" if session_id else "")
            + (" voice=1" if bool(body.get("spoken", False)) else "")
            + f"]\n{message}"
        ),
        "request_id": req_id,
    }
    try:
        build_steward_payload(steward_req_body)
    except ValueError as exc:
        return (
            False,
            (
                400,
                {
                    "ok": False,
                    "error": str(exc),
                    "max_bytes": MAX_SEND_BYTES,
                    "hard_cap_bytes": HARD_STEWARD_CAP_BYTES,
                    "timestamp": utc_now_iso(),
                },
            ),
            {},
        )

    resolved_h, _spec, _bin = resolve_harness(effective_harness, home_dir=home_dir, env=env)
    return (
        True,
        None,
        {
            "request_id": req_id,
            "target_type": target_type,
            "repo_id": repo_id,
            "requested_harness": effective_harness,
            "resolved_harness": resolved_h or effective_harness,
            "warden_mode": warden_mode,
            "branch": clean_branch,
            "store": clean_store,
        },
    )


class ChatJobManager:
    """
    Thread-safe in-memory concurrent async job queue with real-time token streaming
    for `/api/chat` turns.
    - Returns HTTP 202 immediately with `job_id` (zero global lock blocking new submissions).
    - Tracks live `partial_text`, `status_line`, append-only `chunks` with monotonic `seq`,
      and a per-job `threading.Condition` notified on every delta, status update, or completion.
    - Supports both SSE (`GET /api/chat/job/<id>/stream`) and polling (`GET /api/chat/job/<id>`)
      plus clean per-job cancellation (`POST /api/chat/job/<id>/cancel`).
    """

    def __init__(self, *, max_jobs: int = 120) -> None:
        self._lock = threading.Lock()
        self._jobs: dict[str, dict[str, Any]] = {}
        self._order: list[str] = []
        self._max_jobs = max(16, int(max_jobs))

    def _prune_unlocked(self) -> None:
        if len(self._order) <= self._max_jobs:
            return
        keep: list[str] = []
        excess = len(self._order) - self._max_jobs
        dropped = 0
        for jid in self._order:
            job = self._jobs.get(jid)
            if job is None:
                continue
            if dropped < excess and job.get("status") != "running":
                self._jobs.pop(jid, None)
                dropped += 1
            else:
                keep.append(jid)
        self._order = keep

    @staticmethod
    def _snapshot_unlocked(rec: dict[str, Any]) -> dict[str, Any]:
        end_ts = rec["finished_at"] if rec["finished_at"] is not None else time.time()
        elapsed_s = round(max(0.0, end_ts - rec["started_at"]), 2)
        return {
            "ok": True,
            "job_id": rec["job_id"],
            "status": rec["status"],
            "started_at": rec["started_at"],
            "started_at_iso": rec["started_at_iso"],
            "elapsed_s": elapsed_s,
            "harness": rec["harness"],
            "warden_mode": rec["warden_mode"],
            "branch": rec["branch"],
            "request_id": rec["request_id"],
            "pid": rec["pid"],
            "http_status": rec["http_status"],
            "partial_text": rec["partial_text"],
            "status_line": rec["status_line"],
            "seq": rec["seq"],
            "chunk_count": len(rec["chunks"]),
            "result": rec["result"],
            "timestamp": utc_now_iso(),
        }

    def has_job(self, job_id: str) -> tuple[int, str | None]:
        clean_id = str(job_id or "").strip()
        if not clean_id or not re.fullmatch(r"[A-Za-z0-9._-]{3,64}", clean_id):
            return 400, "Invalid job_id."
        with self._lock:
            if clean_id not in self._jobs:
                return 404, f"Chat job not found: {clean_id}"
        return 200, None

    def submit(
        self,
        body: dict[str, Any],
        *,
        root_dir: Path,
        history_store: ChatHistoryStore,
        world: dict[str, Any] | None = None,
        steward_state_dir: Path | None = None,
        home_dir: Path | None = None,
        chat_cmd: str | None = None,
        allow_live_ls: bool = False,
        default_harness: str = "auto",
        default_warden: str = DEFAULT_WARDEN_MODE,
        env: dict[str, str] | None = None,
        on_complete: Callable[[], None] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        """Validate synchronously and spawn background worker thread, returning HTTP 202 immediately."""
        valid, err_resp, meta = validate_chat_request(
            body,
            default_harness=default_harness,
            default_warden=default_warden,
            home_dir=home_dir,
            env=env,
        )
        if not valid:
            assert err_resp is not None
            return err_resp

        job_id = f"job-{uuid.uuid4().hex[:12]}"
        started_at = time.time()
        started_iso = utc_now_iso()
        cancel_event = threading.Event()
        job_cond = threading.Condition(threading.Lock())
        job_copy = dict(body)
        job_copy["request_id"] = meta["request_id"]

        initial_status = f"Starting {meta['resolved_harness']}..."
        record: dict[str, Any] = {
            "job_id": job_id,
            "status": "running",
            "started_at": started_at,
            "started_at_iso": started_iso,
            "finished_at": None,
            "request_id": meta["request_id"],
            "harness": meta["resolved_harness"],
            "requested_harness": meta["requested_harness"],
            "warden_mode": meta["warden_mode"],
            "branch": meta["branch"],
            "target_type": meta["target_type"],
            "repo_id": meta["repo_id"],
            "cancel_event": cancel_event,
            "cond": job_cond,
            "partial_text": "",
            "status_line": initial_status,
            "chunks": [],
            "seq": 0,
            "proc": None,
            "pid": None,
            "http_status": None,
            "result": None,
        }

        with self._lock:
            self._jobs[job_id] = record
            self._order.append(job_id)
            self._prune_unlocked()

        def _on_proc(proc: subprocess.Popen[str]) -> None:
            should_kill = False
            with job_cond:
                record["proc"] = proc
                record["pid"] = getattr(proc, "pid", None)
                if record["status"] == "cancelled" or cancel_event.is_set():
                    should_kill = True
                job_cond.notify_all()
            if should_kill:
                terminate_process_cleanly(proc)

        def _on_delta(text_delta: str) -> None:
            if not text_delta:
                return
            with job_cond:
                if record["status"] != "running" or cancel_event.is_set():
                    return
                record["partial_text"] += text_delta
                record["seq"] += 1
                if record["status_line"].startswith("Starting "):
                    record["status_line"] = f"Streaming via {record['harness']}..."
                elapsed_s = round(max(0.0, time.time() - record["started_at"]), 2)
                record["chunks"].append(
                    {
                        "seq": record["seq"],
                        "event": "delta",
                        "text": text_delta,
                        "partial_text": record["partial_text"],
                        "elapsed_s": elapsed_s,
                    }
                )
                job_cond.notify_all()

        def _on_status(status_line: str) -> None:
            clean_st = scrub_text(status_line)[:160]
            if not clean_st:
                return
            with job_cond:
                if record["status"] != "running" or cancel_event.is_set():
                    return
                record["status_line"] = clean_st
                record["seq"] += 1
                elapsed_s = round(max(0.0, time.time() - record["started_at"]), 2)
                record["chunks"].append(
                    {
                        "seq": record["seq"],
                        "event": "status",
                        "status_line": clean_st,
                        "elapsed_s": elapsed_s,
                    }
                )
                job_cond.notify_all()

        def _worker() -> None:
            try:
                http_status, payload = handle_chat_turn(
                    job_copy,
                    root_dir=root_dir,
                    history_store=history_store,
                    world=world,
                    steward_state_dir=steward_state_dir,
                    home_dir=home_dir,
                    chat_cmd=chat_cmd,
                    allow_live_ls=allow_live_ls,
                    default_harness=default_harness,
                    default_warden=default_warden,
                    env=env,
                    cancel_event=cancel_event,
                    on_proc=_on_proc,
                    on_delta=_on_delta,
                    on_status=_on_status,
                )
            except Exception as exc:
                http_status = 500
                payload = {
                    "ok": False,
                    "mode": "async-worker-error",
                    "error": scrub_text(str(exc)[:300]),
                    "reply_text": scrub_text(f"Async chat worker failed: {exc}"[:300]),
                    "speak": False,
                    "timestamp": utc_now_iso(),
                }

            done_ts = time.time()
            with job_cond:
                record["proc"] = None
                record["http_status"] = http_status
                if record["status"] == "cancelled" or cancel_event.is_set():
                    record["status"] = "cancelled"
                    record["status_line"] = "Cancelled"
                    if record["finished_at"] is None:
                        record["finished_at"] = done_ts
                    record["result"] = {
                        "ok": False,
                        "cancelled": True,
                        "mode": "cancelled",
                        "harness": record["harness"],
                        "warden_mode": record["warden_mode"],
                        "request_id": record["request_id"],
                        "reply_text": "Turn cancelled by operator.",
                        "speak": False,
                        "timestamp": utc_now_iso(),
                    }
                else:
                    record["finished_at"] = done_ts
                    is_ok = http_status == 200 and bool(payload.get("ok"))
                    record["status"] = "done" if is_ok else "error"
                    record["status_line"] = "Completed" if is_ok else "Error"
                    if payload.get("harness"):
                        record["harness"] = str(payload["harness"])
                    final_reply = payload.get("reply_text")
                    if isinstance(final_reply, str) and final_reply.strip():
                        if not record["partial_text"].strip():
                            # Emit one delta chunk if backend produced a non-streaming final reply (e.g., dry-run / steward).
                            record["seq"] += 1
                            elapsed_s = round(max(0.0, done_ts - record["started_at"]), 2)
                            record["partial_text"] = final_reply
                            record["chunks"].append(
                                {
                                    "seq": record["seq"],
                                    "event": "delta",
                                    "text": final_reply,
                                    "partial_text": final_reply,
                                    "elapsed_s": elapsed_s,
                                }
                            )
                        elif is_ok:
                            record["partial_text"] = final_reply
                    record["result"] = payload
                job_cond.notify_all()
            if on_complete is not None:
                try:
                    on_complete()
                except Exception:
                    pass

        worker = threading.Thread(target=_worker, name=f"canopy-chat-{job_id}", daemon=True)
        worker.start()

        return 202, {
            "ok": True,
            "job_id": job_id,
            "status": "running",
            "status_line": initial_status,
            "started_at": started_at,
            "started_at_iso": started_iso,
            "request_id": meta["request_id"],
            "harness": meta["resolved_harness"],
            "requested_harness": meta["requested_harness"],
            "warden_mode": meta["warden_mode"],
            "branch": meta["branch"],
            "stream_url": f"/api/chat/job/{job_id}/stream",
            "timestamp": started_iso,
        }

    def get_job(self, job_id: str) -> tuple[int, dict[str, Any]]:
        clean_id = str(job_id or "").strip()
        if not clean_id or not re.fullmatch(r"[A-Za-z0-9._-]{3,64}", clean_id):
            return 400, {"ok": False, "error": "Invalid job_id.", "timestamp": utc_now_iso()}

        with self._lock:
            rec = self._jobs.get(clean_id)
        if rec is None:
            return 404, {
                "ok": False,
                "error": f"Chat job not found: {clean_id}",
                "timestamp": utc_now_iso(),
            }

        with rec["cond"]:
            payload = self._snapshot_unlocked(rec)
        return 200, payload

    def iter_stream_events(
        self,
        job_id: str,
        *,
        last_seq: int = 0,
        keepalive_sec: float = 10.0,
    ):
        """
        Yield `(event_name, payload)` tuples for SSE streaming of one chat job.
        Never holds any lock while yielding. Supports reconnects via `last_seq`.
        """
        clean_id = str(job_id or "").strip()
        with self._lock:
            rec = self._jobs.get(clean_id)
        if rec is None:
            return

        cond: threading.Condition = rec["cond"]
        cursor = max(0, int(last_seq))
        sent_initial_status = False

        while True:
            pending: list[dict[str, Any]] = []
            init_status: dict[str, Any] | None = None
            final_snap: dict[str, Any] | None = None

            with cond:
                if cursor < len(rec["chunks"]):
                    pending = [dict(c) for c in rec["chunks"][cursor:]]
                    if pending:
                        cursor = int(pending[-1]["seq"])
                else:
                    # Handle any case where seq != index
                    pending = [dict(c) for c in rec["chunks"] if int(c["seq"]) > cursor]
                    if pending:
                        cursor = int(pending[-1]["seq"])

                if (
                    not pending
                    and not sent_initial_status
                    and cursor == 0
                    and rec["status"] == "running"
                ):
                    sent_initial_status = True
                    init_status = {
                        "seq": 0,
                        "status_line": rec["status_line"],
                        "elapsed_s": round(max(0.0, time.time() - rec["started_at"]), 2),
                    }
                elif not pending and rec["status"] == "running":
                    cond.wait(timeout=max(0.5, float(keepalive_sec)))
                    pending = [dict(c) for c in rec["chunks"] if int(c["seq"]) > cursor]
                    if pending:
                        cursor = int(pending[-1]["seq"])

                if rec["status"] != "running":
                    final_snap = self._snapshot_unlocked(rec)

            if init_status is not None:
                yield ("status", init_status)

            for chunk in pending:
                ev_name = str(chunk.get("event") or "delta")
                if ev_name == "status":
                    yield (
                        "status",
                        {
                            "seq": chunk["seq"],
                            "status_line": chunk["status_line"],
                            "elapsed_s": chunk["elapsed_s"],
                        },
                    )
                else:
                    yield (
                        "delta",
                        {
                            "seq": chunk["seq"],
                            "text": chunk["text"],
                            "partial_text": chunk["partial_text"],
                            "elapsed_s": chunk["elapsed_s"],
                        },
                    )

            if final_snap is not None:
                yield ("done", final_snap)
                break

            if not pending and init_status is None:
                yield ("keepalive", None)

    def cancel_job(self, job_id: str) -> tuple[int, dict[str, Any]]:
        clean_id = str(job_id or "").strip()
        if not clean_id or not re.fullmatch(r"[A-Za-z0-9._-]{3,64}", clean_id):
            return 400, {"ok": False, "error": "Invalid job_id.", "timestamp": utc_now_iso()}

        with self._lock:
            rec = self._jobs.get(clean_id)
        if rec is None:
            return 404, {
                "ok": False,
                "error": f"Chat job not found: {clean_id}",
                "timestamp": utc_now_iso(),
            }

        proc_to_kill: subprocess.Popen[str] | None = None
        with rec["cond"]:
            prev_status = rec["status"]
            if prev_status in ("done", "error", "cancelled"):
                end_ts = rec["finished_at"] if rec["finished_at"] is not None else time.time()
                return 200, {
                    "ok": True,
                    "job_id": clean_id,
                    "status": prev_status,
                    "cancelled": prev_status == "cancelled",
                    "already_finished": True,
                    "elapsed_s": round(max(0.0, end_ts - rec["started_at"]), 2),
                    "timestamp": utc_now_iso(),
                }
            rec["cancel_event"].set()
            rec["status"] = "cancelled"
            rec["status_line"] = "Cancelled"
            rec["finished_at"] = time.time()
            proc_to_kill = rec.get("proc")
            pid = rec.get("pid")
            elapsed_s = round(max(0.0, rec["finished_at"] - rec["started_at"]), 2)
            rec["result"] = {
                "ok": False,
                "cancelled": True,
                "mode": "cancelled",
                "harness": rec["harness"],
                "warden_mode": rec["warden_mode"],
                "request_id": rec["request_id"],
                "reply_text": "Turn cancelled by operator.",
                "speak": False,
                "timestamp": utc_now_iso(),
            }
            rec["cond"].notify_all()

        terminated = terminate_process_cleanly(proc_to_kill)
        return 200, {
            "ok": True,
            "job_id": clean_id,
            "status": "cancelled",
            "cancelled": True,
            "terminated_proc": terminated,
            "pid": pid,
            "elapsed_s": elapsed_s,
            "timestamp": utc_now_iso(),
        }
