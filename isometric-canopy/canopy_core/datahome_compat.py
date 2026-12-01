"""Canonical openDaisugi data/state home resolution for Canopy.

Delegates directly to ``opendaisugi.datahome`` when importable and mirrors
the exact same DH-R-1 + XDG_STATE_HOME rules using stdlib only when Canopy
is launched standalone without ``opendaisugi`` on ``sys.path``.
"""

from __future__ import annotations

import os
from collections.abc import Mapping
from pathlib import Path

try:
    from opendaisugi.datahome import (
        data_home as _od_data_home,
    )
    from opendaisugi.datahome import (
        state_home as _od_state_home,
    )
    from opendaisugi.datahome import (
        usable as _od_usable,
    )
except ImportError:  # pragma: no cover - standalone fallback
    _od_data_home = None
    _od_state_home = None
    _od_usable = None


def usable_path(value: str | None, home: Path) -> Path | None:
    if _od_usable is not None:
        return _od_usable(value, home)
    if not value:
        return None
    h = str(home)
    if value == "~":
        value = h
    elif value.startswith("~/"):
        value = h + value[1:]
    return Path(value) if value.startswith("/") else None


def resolve_data_home(
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> Path:
    if _od_data_home is not None:
        return _od_data_home(env=env, home=home)
    environ = os.environ if env is None else env
    h = Path.home() if home is None else Path(home)
    d = usable_path(environ.get("OPENDAISUGI_HOME"), h)
    if d is not None:
        return d
    dot = h / ".opendaisugi"
    x = usable_path(environ.get("XDG_DATA_HOME"), h)
    if x is not None and not dot.exists():
        return x / "opendaisugi"
    return dot


def resolve_state_home(
    env: Mapping[str, str] | None = None,
    home: Path | str | None = None,
) -> Path:
    if _od_state_home is not None:
        return _od_state_home(env=env, home=home)
    environ = os.environ if env is None else env
    h = Path.home() if home is None else Path(home)
    x = usable_path(environ.get("XDG_STATE_HOME"), h)
    if x is not None:
        return x
    return h / ".local" / "state"
