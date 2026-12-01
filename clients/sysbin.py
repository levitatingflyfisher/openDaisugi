"""A system PATH with no agent on it, for the recorded cases.

The cases ran with ``/usr/bin:/bin`` on PATH, so a box that installs an
agent CLI system-wide (Antigravity's ``agy`` in /usr/bin) answered
differently from one that does not: ``daisugi install`` detected the
runtime, and every install case recorded the box it ran on. A case that
wants a runtime on PATH names it (``path_bins``) and gets a stub.

``system_path()`` is a folder of symlinks to every program in /usr/bin and
/bin, except the agents and openDaisugi's own binaries. It is built once
per listing of those folders, under the cases' scratch, never in the repo,
and the cases name it ``{SYS}`` in their bodies, so no fixture holds it.
"""

from __future__ import annotations

import hashlib
import os
import shutil
from pathlib import Path

# Programs a case must never find on the box: agent runtimes the installer
# detects, and openDaisugi's own binaries (a case puts the one it tests
# first on PATH itself).
AGENTS = frozenset(
    {
        "agy",
        "claude",
        "codex",
        "coppice",
        "daisugi",
        "daisugi-warden",
        "gemini",
        "hermes",
        "openclaw",
        "opencode",
        "pando",
        "sprig",
        "weave",
    }
)
SYSTEM_DIRS = ("/usr/bin", "/bin")
PLACEHOLDER = "{SYS}"

_built: str | None = None


def _root() -> Path:
    return Path(
        os.environ.get("DAISUGI_SYSBIN_ROOT") or Path.home() / "opendaisugi-scratch" / "sysbin"
    )


def _listing() -> dict[str, str]:
    """Each program name to the path it resolves to on the system PATH:
    the first folder that has it wins, as a shell's lookup does."""
    found: dict[str, str] = {}
    for d in SYSTEM_DIRS:
        try:
            names = sorted(os.listdir(d))
        except OSError:
            continue
        for name in names:
            if name in found or name in AGENTS:
                continue
            p = os.path.join(d, name)
            if os.path.isfile(p) and os.access(p, os.X_OK):
                found[name] = p
    return found


def system_path() -> str:
    """The folder: built on first use, then reused while the system's
    program list stays the same."""
    global _built
    if _built is not None:
        return _built
    listing = _listing()
    digest = hashlib.sha256(
        "\n".join(f"{k}\t{v}" for k, v in sorted(listing.items())).encode()
    ).hexdigest()[:16]
    root = _root()
    target = root / digest
    if not target.is_dir():
        root.mkdir(parents=True, exist_ok=True)
        tmp = root / f".{digest}.{os.getpid()}"
        shutil.rmtree(tmp, ignore_errors=True)
        tmp.mkdir()
        for name, path in listing.items():
            os.symlink(path, tmp / name)
        try:
            os.rename(tmp, target)
        except OSError:
            # Another run built it first.
            shutil.rmtree(tmp, ignore_errors=True)
    _built = str(target)
    return _built


def fill(text: str) -> str:
    """``text`` with ``{SYS}`` as the folder."""
    return text.replace(PLACEHOLDER, system_path()) if PLACEHOLDER in text else text
