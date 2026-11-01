"""Native Gemini REST wire adaptation for the token-saving router.

Handles ``/v1beta/models/<model>:generateContent`` and
``/v1beta/models/<model>:streamGenerateContent`` (plus ``/v1/models/...``):

- Path detection and model extraction/rewriting for downgrades.
- Usage normalization from Gemini ``usageMetadata`` (``promptTokenCount``,
  ``candidatesTokenCount``, ``cachedContentTokenCount``) onto the meter's
  Anthropic-keyed buckets.
- Buffered text extraction from ``candidates[0].content.parts[*].text``.
- Incremental SSE sniffer for ``:streamGenerateContent?alt=sse`` responses.
"""

from __future__ import annotations

import json
import re
from typing import Any

_GEMINI_PATH_RE = re.compile(
    r"^(?P<prefix>.*?/v1(?:beta)?/models/)(?P<model>[^/:]+):(?P<action>streamGenerateContent|generateContent)/?$"
)


def is_gemini_wire(path: str) -> bool:
    """True for native Gemini ``:generateContent`` and ``:streamGenerateContent`` paths."""
    return bool(_GEMINI_PATH_RE.match(path))


def is_gemini_stream_path(path: str) -> bool:
    """True when ``path`` invokes ``:streamGenerateContent``."""
    m = _GEMINI_PATH_RE.match(path)
    return bool(m and m.group("action") == "streamGenerateContent")


def gemini_model_from_path(path: str) -> str:
    """Extract the model segment from a Gemini path, or ``""`` if not a Gemini path."""
    m = _GEMINI_PATH_RE.match(path)
    return m.group("model") if m else ""


def rewrite_gemini_model_path(path: str, new_model: str) -> str:
    """Replace the model segment in a Gemini path with ``new_model``."""
    m = _GEMINI_PATH_RE.match(path)
    if not m or not new_model:
        return path
    clean_model = new_model.removeprefix("gemini/")
    return f"{m.group('prefix')}{clean_model}:{m.group('action')}"


def gemini_body_to_router_body(body: dict[str, Any], model: str) -> dict[str, Any]:
    """Build a wire-neutral dict (``model``, ``system``, ``messages``) for ``Router.prepare``."""
    messages: list[dict[str, Any]] = []
    for item in body.get("contents") or []:
        if not isinstance(item, dict):
            continue
        role = item.get("role", "user")
        norm_role = "assistant" if role == "model" else "user"
        parts = item.get("parts") or []
        texts = [
            p.get("text", "")
            for p in parts
            if isinstance(p, dict) and isinstance(p.get("text"), str)
        ]
        messages.append({"role": norm_role, "content": "".join(texts)})

    out: dict[str, Any] = {"model": model, "messages": messages}
    sys_inst = body.get("systemInstruction") or body.get("system_instruction")
    if isinstance(sys_inst, dict):
        sys_parts = sys_inst.get("parts") or []
        sys_texts = [
            p.get("text", "")
            for p in sys_parts
            if isinstance(p, dict) and isinstance(p.get("text"), str)
        ]
        if sys_texts:
            out["system"] = "\n".join(sys_texts)
    return out


def normalize_gemini_usage(usage_meta: object) -> dict[str, int]:
    """Map Gemini ``usageMetadata`` onto the meter's Anthropic-keyed buckets."""
    if not isinstance(usage_meta, dict):
        return {}
    out: dict[str, int] = {}
    prompt = usage_meta.get("promptTokenCount")
    candidates = usage_meta.get("candidatesTokenCount")
    cached = usage_meta.get("cachedContentTokenCount", 0)
    cached = cached if isinstance(cached, int) and not isinstance(cached, bool) else 0
    if isinstance(prompt, int) and not isinstance(prompt, bool):
        out["input_tokens"] = max(0, prompt - cached)
        out["cache_read_input_tokens"] = cached
        out["cache_creation_input_tokens"] = 0
    if isinstance(candidates, int) and not isinstance(candidates, bool):
        out["output_tokens"] = candidates
    return out


def extract_gemini_text(data: dict[str, Any]) -> str:
    """Best-effort answer text from a buffered Gemini ``generateContent`` response."""
    try:
        candidates = data.get("candidates") or []
        if not isinstance(candidates, list) or not candidates:
            return ""
        content = candidates[0].get("content") if isinstance(candidates[0], dict) else None
        if not isinstance(content, dict):
            return ""
        parts = content.get("parts") or []
        if not isinstance(parts, list):
            return ""
        return "".join(
            p.get("text", "")
            for p in parts
            if isinstance(p, dict) and isinstance(p.get("text"), str)
        )
    except Exception:
        return ""


def gemini_stop_reason(finish: object) -> str | None:
    """Map Gemini ``finishReason`` onto the router's stop-reason vocabulary."""
    if finish == "STOP":
        return "end_turn"
    if finish in ("SAFETY", "RECITATION", "PROHIBITED_CONTENT", "SPII"):
        return "refusal"
    if finish == "MAX_TOKENS":
        return "max_tokens"
    return finish if isinstance(finish, str) else None


class GeminiUsageSniffer:
    """Incremental SSE reader for Gemini ``:streamGenerateContent`` chunks."""

    def __init__(self) -> None:
        self.usage: dict[str, int] = {}
        self.text: str = ""
        self.model: str | None = None
        self.stop_reason: str | None = None
        self._buf = ""

    def feed(self, chunk: bytes) -> None:
        self._buf += chunk.decode("utf-8", "replace")
        while "\n" in self._buf:
            line, self._buf = self._buf.split("\n", 1)
            line = line.strip()
            if not line.startswith("data:"):
                continue
            payload = line[len("data:") :].strip()
            if not payload or payload == "[DONE]":
                continue
            try:
                obj = json.loads(payload)
            except json.JSONDecodeError:
                continue
            if not isinstance(obj, dict):
                continue
            try:
                text = extract_gemini_text(obj)
                if text:
                    self.text += text
                candidates = obj.get("candidates") or []
                if isinstance(candidates, list) and candidates and isinstance(candidates[0], dict):
                    stop = gemini_stop_reason(candidates[0].get("finishReason"))
                    if stop is not None:
                        self.stop_reason = stop
                mv = obj.get("modelVersion")
                if isinstance(mv, str) and mv:
                    self.model = mv
                normalized = normalize_gemini_usage(obj.get("usageMetadata"))
                if normalized:
                    self.usage.update(normalized)
            except Exception:
                continue


__all__ = [
    "GeminiUsageSniffer",
    "extract_gemini_text",
    "gemini_body_to_router_body",
    "gemini_model_from_path",
    "gemini_stop_reason",
    "is_gemini_stream_path",
    "is_gemini_wire",
    "normalize_gemini_usage",
    "rewrite_gemini_model_path",
]
