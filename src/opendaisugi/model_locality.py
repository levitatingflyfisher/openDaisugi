"""Whether a model's requests stay local: an allow-list.

Captured text (commands, file contents, observed values) may be shown to a
local model only. Local is not an address test (security distill-pointers
review, 15 Nov 2026): the floor's own router serves OpenAI chat on a
loopback port and forwards it upstream, so loopback says nothing. A model
is local only when:

- the backend is the HTTP one (``claude -p`` goes to Anthropic);
- the wire is the chat wire (OpenAI or Ollama), never the Messages wire;
- the request URL is under exactly an endpoint ``daisugi tiers setup``
  recorded: the Tier-1 endpoint (``local_tier1.json``, written by
  ``--endpoint ... --wire``) or the recorded model host (``config.yaml``
  ``llm_base_url`` with ``llm_host_kind`` ollama or openai, written by
  ``--remote``). Scheme, host, port and path prefix must match;
- the endpoint is not on the router's port;
- the model is not an Ollama cloud model: Ollama serves those through the
  local daemon and runs them on ollama.com (a tag that is ``cloud`` or ends
  in ``-cloud``, such as ``gpt-oss:120b-cloud``);
- the file that records the endpoint is this user's own and no group or
  other user can write it.

Anything else is remote. Go has the same rule (cli/modellocality.go).
"""

from __future__ import annotations

import json
import os
import re
from collections.abc import Mapping
from pathlib import Path
from urllib.parse import urlsplit

# The router's default port (daisugi router start --port 8787). An endpoint
# on it is the gateway, never a local model.
ROUTER_PORT = 8787

_LOCAL_KINDS = ("ollama", "openai")
_CLOUD = re.compile(r"(?:^|[:\-])cloud$", re.IGNORECASE)


def is_cloud_model(name: str) -> bool:
    """Whether an Ollama model name names a cloud model (its tag is
    ``cloud`` or ends in ``-cloud``)."""
    return _CLOUD.search(name.strip()) is not None


def _parts(url: str) -> tuple[str, str, int, str] | None:
    """(scheme, host, port, path) of an http(s) URL with no user info, or
    None."""
    try:
        u = urlsplit(url.strip())
        port = u.port
    except ValueError:
        return None
    if u.scheme not in ("http", "https") or not u.hostname or u.username or u.password:
        return None
    if port is None:
        port = 443 if u.scheme == "https" else 80
    return u.scheme, u.hostname.lower(), port, u.path.rstrip("/")


def _owned(path: Path) -> bool:
    """Whether this user owns ``path`` and no group or other user can write
    it: a recorded file anyone else could change records nothing (security
    Low on the distill-pointers follow-up)."""
    try:
        st = os.stat(path)
    except OSError:
        return False
    return st.st_uid == os.getuid() and not st.st_mode & 0o022


def recorded_endpoints(data_dir: Path | str) -> list[str]:
    """The endpoints ``daisugi tiers setup`` recorded in ``data_dir``, those
    on the router's port left out."""
    from opendaisugi.config import load_config
    from opendaisugi.local_setup import tier1_config_path

    out: list[str] = []
    tier1 = tier1_config_path(data_dir)
    try:
        raw = json.loads(tier1.read_text()) if _owned(tier1) else None
    except (OSError, ValueError):
        raw = None
    if isinstance(raw, dict):
        base = raw.get("base_url")
        if isinstance(base, str) and raw.get("host_kind") in _LOCAL_KINDS:
            out.append(base)
    cfg_path = Path(data_dir) / "config.yaml"
    try:
        cfg = load_config(cfg_path) if _owned(cfg_path) else None
    except Exception:
        cfg = None
    if cfg is not None and cfg.llm_base_url and cfg.llm_host_kind in _LOCAL_KINDS:
        out.append(cfg.llm_base_url)
    return [u for u in out if (p := _parts(u)) is not None and p[2] != ROUTER_PORT]


def _under(url: str, endpoint: str) -> bool:
    a, b = _parts(url), _parts(endpoint)
    if a is None or b is None or a[:3] != b[:3]:
        return False
    return a[3] == b[3] or a[3].startswith(b[3] + "/")


def model_is_local(
    model: str,
    *,
    data_dir: Path | str | None = None,
    base_url: str | None = None,
    env: Mapping[str, str] | None = None,
) -> bool:
    """Whether ``model``'s requests stay local, resolved as the model client
    resolves them: the backend, the wire, and its URL against the endpoints
    recorded in ``data_dir`` (default: the data home)."""
    from opendaisugi.llm import resolve_backend

    env = os.environ if env is None else env
    try:
        backend = env.get("OPENDAISUGI_LLM_BACKEND") or resolve_backend(model=model)
    except Exception:
        return False
    if backend.strip() != "api":
        return False
    return wire_is_local(model, base_url=base_url, data_dir=data_dir, env=env)


def wire_is_local(
    model: str,
    *,
    base_url: str | None = None,
    data_dir: Path | str | None = None,
    env: Mapping[str, str] | None = None,
) -> bool:
    """Whether an HTTP call for ``model`` at ``base_url`` stays local: the
    chat wire, not a cloud model, at an endpoint recorded in ``data_dir``.
    An agent profile names its wire, so no backend is asked."""
    from opendaisugi.datahome import data_home
    from opendaisugi.llm_client import resolve_wire

    env = os.environ if env is None else env
    try:
        wire = resolve_wire(model, base_url=base_url, env=env)
    except Exception:
        return False
    if wire.kind != "chat" or is_cloud_model(wire.model):
        return False
    endpoints = recorded_endpoints(data_home() if data_dir is None else data_dir)
    return any(_under(wire.url, e) for e in endpoints)
