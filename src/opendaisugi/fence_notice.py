"""The one-line notice for agent work that runs without a fence.

The warden checks commands and tool calls. Only a fence stops a file
access (ADR-0028). Where coppice is in use (a coppice.toml exists) and its config leaves agent
work unfenced, warden on or off, `daisugi warden status`, `daisugi status`
and `daisugi start` say so in the floor's own line (O43).

The check reads no kernel state, so the same files give the same answer on
every box. A kernel without Landlock under ``fence = "auto"`` is coppice's
to report on its floor: it is the one that knows what the kernel answers.
The Go and Rust ports hold the same rule (``fencenotice.go``,
``fencenotice.rs``).
"""

from __future__ import annotations

import os
from pathlib import Path

LINE = (
    "Files are not confined: the warden checks commands, but only a fence stops "
    'a file access. Turn the fence on with fence = "auto" in coppice.toml.'
)

# The coppice floor shows a notice whenever agent work runs unfenced, warden
# on or off (O43). With the warden off, "auto" would not fence either, so the
# lines name "on".
LINE_OFF = (
    "Files are not confined: the fence is off, and so is the warden. "
    'Turn the fence on with fence = "on" in coppice.toml.'
)
LINE_WARDEN_OFF = (
    'Files are not confined: fence = "auto" fences agent panes only while the warden is on, '
    'and the warden is off. Turn the warden on, or set fence = "on" in coppice.toml.'
)


# A fence setting that cannot be read (security Low on 003217b3): say so, warden
# on or off, rather than fall quietly to "auto".
LINE_UNKNOWN = (
    "Cannot tell whether files are confined: the fence setting in coppice.toml cannot be read. "
    "coppice pane list shows each pane's fence."
)


def notice(fence_mode: str, warden_on: bool) -> str:
    """The coppice floor's notice for the config's part of the rule: "off"
    gives LINE with the warden on and LINE_OFF without it; "auto" (or unset)
    with the warden off gives LINE_WARDEN_OFF; anything else "". The kernel's
    Landlock ABI and the panes the operator set off are coppice's own to
    name."""
    if fence_mode == "on":
        return ""
    if fence_mode == "unknown":
        return LINE_UNKNOWN
    if fence_mode == "off":
        return LINE if warden_on else LINE_OFF
    return "" if warden_on else LINE_WARDEN_OFF


def coppice_config_path(env: dict[str, str] | None = None, home: Path | None = None) -> Path:
    """Where coppice reads its config: $XDG_CONFIG_HOME/coppice/coppice.toml,
    else ~/.config/coppice/coppice.toml."""
    e = os.environ if env is None else env
    base = e.get("XDG_CONFIG_HOME", "")
    if not base:
        base = str((home if home is not None else Path.home()) / ".config")
    return Path(base) / "coppice" / "coppice.toml"


def config_turns_fence_off(path: Path) -> bool:
    """True when the top level of coppice.toml says ``fence = "off"``. A
    missing or unreadable file, any other value, or a key under a table does
    not count."""
    return config_fence_mode(path) == "off"


def warden_is_on(root: Path) -> bool:
    """True when the root holds envelopes and no DISARMED marker (coppice
    reads the warden the same way)."""
    if not (root / "envelopes").exists():
        return False
    return not os.path.lexists(root / "DISARMED")


def config_fence_mode(path: Path) -> str | None:
    """The top-level fence setting of coppice.toml, read as TOML as coppice
    reads it: "on", "off" or "auto" (unset reads as "auto"); "unknown" when
    the file does not parse or the value is not one of those. None when the
    file is missing or unreadable: coppice is not in use here."""
    import tomllib

    try:
        text = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError):
        return None
    try:
        data = tomllib.loads(text)
    except tomllib.TOMLDecodeError:
        return "unknown"
    value = data.get("fence", "auto")
    return value if value in ("on", "off", "auto") else "unknown"


def unconfined_notice(
    root: Path, env: dict[str, str] | None = None, home: Path | None = None
) -> str:
    """The notice the status commands show: the floor's line for the
    config's part of the rule (``notice``), warden on or off, or "" when no
    coppice.toml exists, so a plain daisugi user is not told about a floor
    they do not run (O43)."""
    mode = config_fence_mode(coppice_config_path(env, home))
    if mode is None:
        return ""
    return notice(mode, warden_is_on(root))


def unconfined(root: Path, env: dict[str, str] | None = None, home: Path | None = None) -> bool:
    """True when the status commands show a notice (unconfined_notice)."""
    return unconfined_notice(root, env, home) != ""
