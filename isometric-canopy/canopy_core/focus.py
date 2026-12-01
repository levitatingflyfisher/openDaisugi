"""Lossless bi-directional focus state between Canopy Isometric GUI and Coppice Terminal Shadow."""

from __future__ import annotations

import json
import os
import tempfile
import urllib.parse
from pathlib import Path
from typing import Any

from .datahome_compat import resolve_state_home
from .hygiene import utc_now_iso

CANONICAL_FOCUS_VERSION = 1
VALID_SOURCES = ("gui", "tui")
FOCUS_STRING_FIELDS = ("repo_id", "repo_path", "harness", "session_id", "pando_key")


def _clean_str(val: Any, max_len: int = 1024) -> str:
    if val is None:
        return ""
    s = str(val).replace("\x00", "")
    return s[:max_len]


def normalize_focus(raw: dict[str, Any] | None, *, default_source: str = "gui") -> dict[str, Any]:
    """Normalize any dict into the exact canonical v1 focus schema."""
    data = raw if isinstance(raw, dict) else {}
    src = _clean_str(data.get("source"), 16).lower()
    if src not in VALID_SOURCES:
        src = default_source if default_source in VALID_SOURCES else "gui"
    updated = _clean_str(data.get("updated_at"), 64) or utc_now_iso()
    return {
        "version": CANONICAL_FOCUS_VERSION,
        "repo_id": _clean_str(data.get("repo_id"), 256),
        "repo_path": _clean_str(data.get("repo_path"), 1024),
        "harness": _clean_str(data.get("harness"), 64),
        "session_id": _clean_str(data.get("session_id"), 512),
        "pando_key": _clean_str(data.get("pando_key"), 256),
        "source": src,
        "updated_at": updated,
    }


def encode_focus(focus: dict[str, Any]) -> str:
    """Serialize canonical focus state to UTF-8 JSON (lossless)."""
    canon = normalize_focus(focus)
    return json.dumps(canon, ensure_ascii=False, indent=2) + "\n"


def decode_focus(raw_json: str) -> tuple[dict[str, Any], bool]:
    """
    Decode JSON text into canonical focus state.
    Returns (focus_dict, ok). Never raises on corrupt/truncated input.
    """
    try:
        parsed = json.loads(raw_json)
        if not isinstance(parsed, dict):
            return normalize_focus({}), False
        return normalize_focus(parsed), True
    except Exception:
        return normalize_focus({}), False


def build_gui_deeplink(focus: dict[str, Any], base_url: str = "http://127.0.0.1:8096/") -> str:
    """Build exact Canopy Isometric GUI deep-link preserving repo, session, harness, and pando_key."""
    canon = normalize_focus(focus)
    params: list[tuple[str, str]] = []
    if canon["repo_id"]:
        params.append(("focus", canon["repo_id"]))
    if canon["session_id"]:
        params.append(("session", canon["session_id"]))
    if canon["harness"]:
        params.append(("harness", canon["harness"]))
    if canon["pando_key"]:
        params.append(("pando", canon["pando_key"]))
    base = base_url.rstrip("/") + "/"
    if not params:
        return base
    return f"{base}?{urllib.parse.urlencode(params)}"


def parse_gui_query(query_string: str, *, repo_path: str = "") -> dict[str, Any]:
    """Inverse of build_gui_deeplink: reconstruct canonical focus from URL query params."""
    qs = urllib.parse.parse_qs(query_string.lstrip("?"), keep_blank_values=False)
    return normalize_focus(
        {
            "repo_id": qs.get("focus", [""])[0],
            "repo_path": repo_path,
            "harness": qs.get("harness", [""])[0],
            "session_id": qs.get("session", [""])[0],
            "pando_key": qs.get("pando", [""])[0],
            "source": "gui",
        }
    )


class FocusStore:
    """
    Atomic persistent focus store backed by `<state_dir>/focus.json`.
    State directory resolution order:
      1. explicit `state_dir` argument
      2. `CANOPY_STATE_DIR` environment variable
      3. `$XDG_STATE_HOME/canopy` (or `~/.local/state/canopy`)
    """

    def __init__(
        self, state_dir: str | Path | None = None, *, home_dir: Path | None = None
    ) -> None:
        if state_dir is not None and str(state_dir).strip():
            self.state_dir = Path(state_dir).expanduser()
        elif os.environ.get("CANOPY_STATE_DIR"):
            self.state_dir = Path(os.environ["CANOPY_STATE_DIR"]).expanduser()
        else:
            self.state_dir = resolve_state_home(home=home_dir) / "canopy"
        self.focus_path = self.state_dir / "focus.json"

    def read(self) -> dict[str, Any]:
        """Read current focus state gracefully; recovers cleanly from missing or corrupt files."""
        if not self.focus_path.exists():
            return normalize_focus({"source": "gui"})
        try:
            raw = self.focus_path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError, ValueError):
            return normalize_focus({"source": "gui"})
        focus, ok = decode_focus(raw)
        if not ok:
            return normalize_focus({"source": "gui"})
        return focus

    def write(self, focus: dict[str, Any], *, source: str | None = None) -> dict[str, Any]:
        """
        Atomically persist canonical focus state via temp file + fsync + os.replace.
        Guarantees concurrent readers never see a partially written JSON file.
        """
        merged = dict(focus) if isinstance(focus, dict) else {}
        if source in VALID_SOURCES:
            merged["source"] = source
        merged["updated_at"] = utc_now_iso()
        canon = normalize_focus(merged)
        encoded = encode_focus(canon)

        self.state_dir.mkdir(parents=True, exist_ok=True)
        fd, tmp_name = tempfile.mkstemp(prefix=".focus-", suffix=".tmp", dir=str(self.state_dir))
        try:
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                fh.write(encoded)
                fh.flush()
                os.fsync(fh.fileno())
            os.replace(tmp_name, self.focus_path)
        except Exception:
            try:
                os.unlink(tmp_name)
            except OSError:
                pass
            raise
        return canon

    def update(
        self,
        *,
        repo_id: str | None = None,
        repo_path: str | None = None,
        harness: str | None = None,
        session_id: str | None = None,
        pando_key: str | None = None,
        source: str = "gui",
    ) -> dict[str, Any]:
        """Patch fields on the current focus state and atomically write."""
        current = self.read()
        if repo_id is not None:
            current["repo_id"] = repo_id
        if repo_path is not None:
            current["repo_path"] = repo_path
        if harness is not None:
            current["harness"] = harness
        if session_id is not None:
            current["session_id"] = session_id
        if pando_key is not None:
            current["pando_key"] = pando_key
        return self.write(current, source=source)
