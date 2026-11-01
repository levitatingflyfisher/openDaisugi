"""Agent profiles: the operator's table of where a child agent runs.

A profile names a wire (``claude-code``, ``anthropic``, ``openai`` or ``agy``),
an optional base URL, an optional default model and an optional ``key_env``:
the name of the variable that holds the key. The table lives in
``config.yaml`` under ``agent_profiles``; it is the operator's, never a
model's. A plan step or a parent agent names a profile, never a URL or a
key, so a parent cannot send a key or a workspace anywhere the operator
did not list.

The root starter reads each ``key_env`` once (:func:`resolve`). From then
on a key moves only through an inherited pipe: the child's own key on
descriptor 3, and for a child that may start children, the resolved table
with its keys (the bundle) on descriptor 4. No process below the root
reads the config or a key variable.

The built-in profile ``default`` is the run's own runtime as before:
``claude -p`` or sprig, picked by ``--agent``, with no key and no URL.
No profile is limited by a model's origin; the model id is free text.
"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

DEFAULT = "default"
WIRES = ("claude-code", "anthropic", "openai", "agy", "opencode")
#: Wires that invoke a local CLI instead of an HTTP API (no base_url,
#: key_env, max_tokens or thinking).
CLI_WIRES = ("claude-code", "agy", "opencode")
FIELDS = (
    "wire",
    "base_url",
    "model",
    "key_env",
    "max_tokens",
    "timeout_s",
    "thinking",
    "pando_store",
)
#: The values a profile's ``thinking`` may take.
THINKING = ("off", "low", "medium", "high")
#: The most tokens a profile may let one pando summary call produce.
MAX_TOKENS_LIMIT = 1_000_000
#: The most seconds a profile may let one pando summary call take (a day).
TIMEOUT_LIMIT = 86_400
#: The server a wire talks to when the profile names none.
DEFAULT_BASE = {"anthropic": "https://api.anthropic.com", "openai": "https://api.openai.com/v1"}
#: The variables that can hold a provider key or point a key elsewhere. A
#: profiled sprig child gets none of them: the profile alone decides.
AMBIENT = (
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_AUTH_TOKEN",
    "OPENAI_API_KEY",
    "GEMINI_API_KEY",
    "GOOGLE_API_KEY",
    "OPENROUTER_API_KEY",
    "SPRIG_API_KEY",
    "ANTHROPIC_BASE_URL",
    "SPRIG_BACKEND",
    "SPRIG_MODEL",
    "SPRIG_AGY_TIMEOUT_S",
)


def is_cli_wire(wire: str) -> bool:
    """Whether ``wire`` invokes a local CLI rather than an HTTP API."""
    return wire in CLI_WIRES


_NAME = re.compile(r"[A-Za-z0-9._-]{1,64}")
#: A pando store name (PD-R-1), and the owner's two stores, which no
#: profile may name: a coworker's runs keep a memory of their own.
_STORE = re.compile(r"[a-z][a-z0-9-]{0,31}")
OWNER_STORES = ("work", "home")


def valid_pando_store(v: Any) -> bool:
    """A store a profile may name: a store name that is not ``all`` and
    not one of the owner's stores."""
    return isinstance(v, str) and bool(_STORE.fullmatch(v)) and v != "all" and v not in OWNER_STORES


_VAR = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")


def is_key_name(name: str) -> bool:
    """A variable name that may hold a credential: ``*_API_KEY`` or
    ``*_TOKEN``. No child of the executor gets one (MX-R-3)."""
    return name.endswith("_API_KEY") or name.endswith("_TOKEN")


def valid_name(name: str) -> bool:
    return bool(_NAME.fullmatch(name))


@dataclass(frozen=True)
class Profile:
    name: str
    wire: str
    base_url: str | None = None
    model: str | None = None
    key_env: str | None = None
    #: The key read from key_env, or None (no key_env, or it is not set).
    key: str | None = None
    #: The most tokens one pando summary call may produce, or None for the
    #: summarizer's default (none sent to a local model, 1024 to a paid
    #: one). Only the pando summarizer reads it; the bundle a child agent
    #: gets does not carry it.
    max_tokens: int | None = None
    #: The most seconds one pando summary call may take, or None for the
    #: summarizer's default (300 for a local model, 120 for a paid one).
    #: Only the pando summarizer reads it; the bundle a child agent gets
    #: does not carry it.
    timeout_s: int | None = None
    #: How hard a thinking model may think on one pando summary call: off,
    #: low, medium or high; None leaves the server's own default. The openai
    #: wire sends it as ``reasoning_effort`` (off is "none"); the anthropic
    #: wire turns on extended thinking with a token budget (off sends
    #: nothing). Only the pando summarizer reads it; the bundle a child
    #: agent gets does not carry it.
    thinking: str | None = None
    #: The pando store a run on this profile logs into and reads, or None.
    #: It is never work or home, the owner's stores: a coworker's profile
    #: names the coworker's own store. The bundle carries it, so a child a
    #: run on this profile starts keeps it.
    pando_store: str | None = None

    def entry(self) -> dict[str, Any]:
        """The profile as the bundle carries it. pando_store is there only
        when it is set, so a bundle without one is the bytes it was."""
        doc: dict[str, Any] = {
            "wire": self.wire,
            "base_url": self.base_url,
            "model": self.model,
            "key_env": self.key_env,
            "key": self.key,
        }
        if self.pando_store is not None:
            doc["pando_store"] = self.pando_store
        return doc


BUILTIN = Profile(DEFAULT, "claude-code")


def _check(name: str, doc: Any) -> str | None:
    """Why the table entry ``name`` is not a profile, or None."""
    if name == DEFAULT:
        return "default is built in"
    if not valid_name(name):
        return "its name is not 1 to 64 of A-Z a-z 0-9 . _ -"
    if not isinstance(doc, dict):
        return "it is not a mapping"
    extra = sorted(str(k) for k in doc if k not in FIELDS)
    if extra:
        return f"it has an unknown field {extra[0]}"
    if doc.get("wire") not in WIRES:
        return "wire must be claude-code, anthropic, openai or agy"
    for f in ("base_url", "model", "key_env"):
        if doc.get(f) is not None and not isinstance(doc[f], str):
            return f"{f} must be text"
    if doc.get("key_env") is not None and not _VAR.fullmatch(doc["key_env"]):
        return "key_env must be a variable name"
    mt = doc.get("max_tokens")
    if mt is not None and (
        isinstance(mt, bool) or not isinstance(mt, int) or not 1 <= mt <= MAX_TOKENS_LIMIT
    ):
        return f"max_tokens must be a whole number from 1 to {MAX_TOKENS_LIMIT}"
    ts = doc.get("timeout_s")
    if ts is not None and (
        isinstance(ts, bool) or not isinstance(ts, int) or not 1 <= ts <= TIMEOUT_LIMIT
    ):
        return f"timeout_s must be a whole number from 1 to {TIMEOUT_LIMIT}"
    th = doc.get("thinking")
    # YAML 1.1 reads a bare ``off`` as False, so False counts as off.
    if th is not None and th is not False and th not in THINKING:
        return "thinking must be off, low, medium or high"
    if "pando_store" in doc and doc["pando_store"] is not None:
        ps = doc["pando_store"]
        if isinstance(ps, str) and ps in OWNER_STORES:
            return "pando_store may not be work or home: those are the owner's stores"
        if not valid_pando_store(ps):
            return (
                "pando_store must be a store name: a-z, 0-9 and -, 1 to 32 letters,"
                " starting with a letter"
            )
    if is_cli_wire(doc["wire"]):
        w = doc["wire"]
        if th is not None:
            return f"the {w} wire takes no thinking"
        if doc.get("base_url") is not None:
            return f"the {w} wire takes no base_url"
        if doc.get("key_env") is not None:
            return f"the {w} wire takes no key_env"
        if mt is not None:
            return f"the {w} wire takes no max_tokens"
    return None


@dataclass
class Profiles:
    """The resolved table: the valid profiles with their keys read, and
    why each other string-named entry is not a profile."""

    valid: dict[str, Profile]
    invalid: dict[str, str]
    default_profile: str | None = None

    def names(self) -> list[str]:
        return sorted([DEFAULT, *self.valid])

    def key_names(self) -> list[str]:
        """Every key_env the table names, sorted: no child gets them."""
        return sorted({p.key_env for p in self.valid.values() if p.key_env})

    def lookup(self, name: str | None) -> tuple[Profile | None, str | None]:
        """The profile a step names (None is the built-in, or default_profile
        when configured), or why not."""
        if name is None or name == DEFAULT:
            if self.default_profile and self.default_profile != DEFAULT:
                return self.lookup(self.default_profile)
            return BUILTIN, None
        if name in self.invalid:
            return None, f"agent profile '{name}' is not valid: {self.invalid[name]}"
        p = self.valid.get(name)
        if p is None:
            return None, (
                f"no agent profile named '{name}'; the profiles are {', '.join(self.names())}"
            )
        if p.key_env and p.key is None:
            return None, f"agent profile '{name}' names {p.key_env}, which is not set"
        return p, None

    def bundle(self) -> bytes:
        """The table with its keys, for a child that may start children."""
        doc = {DEFAULT: BUILTIN.entry(), **{n: p.entry() for n, p in self.valid.items()}}
        return json.dumps(doc, sort_keys=True, separators=(",", ":")).encode("utf-8")


def operator_bundle(profiles: Profiles) -> tuple[bytes, list[str]]:
    """The bundle an operator-side root starter hands to ``tree run``, and
    one line for each profile left out of it. An invalid profile, and a
    profile whose key_env is not set, are left out: a child that asked for
    one would only find it without a key. The lines name the profile and
    the variable, never a key."""
    notes: list[str] = []
    kept: dict[str, Profile] = {}
    for name in sorted({*profiles.valid, *profiles.invalid}):
        if name in profiles.invalid:
            notes.append(f"agent profile '{name}' is left out: {profiles.invalid[name]}")
            continue
        prof = profiles.valid[name]
        if prof.key_env and prof.key is None:
            notes.append(f"agent profile '{name}' is left out: {prof.key_env} is not set")
            continue
        kept[name] = prof
    doc = {DEFAULT: BUILTIN.entry(), **{n: q.entry() for n, q in kept.items()}}
    return json.dumps(doc, sort_keys=True, separators=(",", ":")).encode("utf-8"), notes


def shown_url(url: str | None) -> str | None:
    """A URL as ``agent-profiles list`` shows it: scheme, host, port and
    path, with no userinfo, query or fragment (a key can sit in any)."""
    if url is None:
        return None
    url = url.split("#", 1)[0].split("?", 1)[0]
    if "://" not in url:
        return url
    scheme, rest = url.split("://", 1)
    authority, slash, path = rest.partition("/")
    return scheme + "://" + authority.rsplit("@", 1)[-1] + slash + path


def list_rows(profiles: Profiles) -> list[dict[str, Any]]:
    """One row for each valid profile, by name, for ``agent-profiles list``:
    no key and no key variable name. The pando summary settings (max_tokens,
    thinking, timeout_s) and the pando store are shown as the table names them, None when unset. ``key_set`` is False only when the
    profile names a key variable that is not set, so a profile that needs
    no key reads as set."""
    return [
        {
            "name": n,
            "wire": p.wire,
            "base_url": shown_url(p.base_url),
            "model": p.model,
            "key_set": p.key_env is None or p.key is not None,
            "max_tokens": p.max_tokens,
            "thinking": p.thinking,
            "timeout_s": p.timeout_s,
            "pando_store": p.pando_store,
        }
        for n, p in sorted(profiles.valid.items())
    ]


def resolve(
    raw: Any, environ: Mapping[str, str], *, default_profile: str | None = None
) -> Profiles:
    """Read the table ``raw`` (config.yaml's ``agent_profiles``) and each
    key_env from ``environ``, once. An entry with a name that is not text
    is left out. An empty key counts as not set."""
    valid: dict[str, Profile] = {}
    invalid: dict[str, str] = {}
    if isinstance(raw, dict):
        for name, doc in raw.items():
            if not isinstance(name, str):
                continue
            why = _check(name, doc)
            if why is not None:
                invalid[name] = why
                continue
            key_env = doc.get("key_env")
            key = environ.get(key_env) if key_env else None
            valid[name] = Profile(
                name,
                doc["wire"],
                doc.get("base_url"),
                doc.get("model"),
                key_env,
                key or None,
                doc.get("max_tokens"),
                doc.get("timeout_s"),
                "off" if doc.get("thinking") is False else doc.get("thinking"),
                doc.get("pando_store"),
            )
    return Profiles(valid, invalid, default_profile=default_profile)


def from_bundle(data: bytes) -> Profiles:
    """The table a starter got on its keys descriptor. A bundle that does
    not read is an empty table: only the built-in profile is there."""
    try:
        doc = json.loads(data.decode("utf-8"))
    except (UnicodeDecodeError, ValueError, RecursionError):
        doc = None
    valid: dict[str, Profile] = {}
    if isinstance(doc, dict):
        for name, e in doc.items():
            if name == DEFAULT or not isinstance(e, dict) or not valid_name(name):
                continue
            if e.get("wire") not in WIRES:
                continue
            vals = {f: e.get(f) if isinstance(e.get(f), str) else None for f in (*FIELDS, "key")}
            store = e.get("pando_store")
            valid[name] = Profile(
                name,
                e["wire"],
                vals["base_url"],
                vals["model"],
                vals["key_env"],
                vals["key"],
                pando_store=store if valid_pando_store(store) else None,
            )
    return Profiles(valid, {})


def configured_table() -> Any:
    """config.yaml's ``agent_profiles`` as written, or None. A config that
    does not read has no table: the run keeps the built-in profile."""
    from opendaisugi.config import _read_raw
    from opendaisugi.datahome import data_home

    try:
        return _read_raw(data_home() / "config.yaml").get("agent_profiles")
    except (OSError, ValueError):
        return None


def configured_default_profile() -> str | None:
    """config.yaml's ``default_profile`` when set to a non-empty string, else None."""
    from opendaisugi.config import _read_raw
    from opendaisugi.datahome import data_home

    try:
        v = _read_raw(data_home() / "config.yaml").get("default_profile")
    except (OSError, ValueError):
        return None
    return v if isinstance(v, str) and v else None


def config_text(raw: Any) -> str:
    """The table as ``daisugi config`` shows it: the profile names, never
    a field, so no key name or URL is on that surface."""
    if raw is None or raw == {}:
        return "none"
    if not isinstance(raw, dict):
        return "not a mapping"
    return ", ".join(sorted(str(k) for k in raw))
