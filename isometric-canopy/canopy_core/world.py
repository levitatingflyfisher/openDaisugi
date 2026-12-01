"""
Level 0 Universal Zero-Config Filesystem & Git World Scanner for Canopy Pristine v5.0.

Zero Lock-In Law:
  - Accepts ANY `--root DIR` (e.g. `~/work`) with zero external lock-in,
    zero Johnny Decimal, and zero daisugi required.
  - If a `memory-palace-manifest.json` exists inside `--root`, uses those
    permanent 5-quarter coordinates while refreshing live git state.
  - Otherwise, discovers all git repos and top-level project directories safely
    (handling empty/bare/broken repos, symlink loops, unreadable 000 dirs,
    Unicode/emoji/space names), classifies them into balanced permanent isometric
    quarters, and assigns deterministic collision-free `(gx, gy)` parcels
    (`parcel_injective` invariant: zero duplicates, min spacing >= 3 tiles).
"""

from __future__ import annotations

import concurrent.futures
import hashlib
import json
import math
import os
import re
from pathlib import Path
from typing import Any

from .hygiene import (
    CANOPY_VERSION,
    is_safe_subpath,
    run_cmd,
    scrub_recursive,
    scrub_text,
    utc_now_iso,
)

SPRITES_CATALOG: dict[str, dict[str, str]] = {
    "b01": {
        "id": "b01",
        "file": "assets/sprites/b01.png",
        "name": "Citadel Observatory",
        "role": "Core platforms, infrastructure, governance, and orchestration tools",
        "traditions": "Greco-Roman fluted colonnade + Martian glass-and-brass dome + hinoki eaves",
    },
    "b02": {
        "id": "b02",
        "file": "assets/sprites/b02.png",
        "name": "Pando Conservatory",
        "role": "Knowledge bases, notes, memory vaults, and documentation hubs",
        "traditions": "Classical limestone & cedar rotunda + botanical glass dome + daisugi cedar",
    },
    "b03": {
        "id": "b03",
        "file": "assets/sprites/b03.png",
        "name": "Timber Villa",
        "role": "Primary applications, product frontends, and household apps",
        "traditions": "Tuscan hilltop stone villa + Japandi timber engawa + warm terracotta roof",
    },
    "b04": {
        "id": "b04",
        "file": "assets/sprites/b04.png",
        "name": "Arbor Library",
        "role": "Books, curricula, specs, skills, and reference collections",
        "traditions": "Greco-Roman pedimented travertine library + cypress garden + skylight spire",
    },
    "b05": {
        "id": "b05",
        "file": "assets/sprites/b05.png",
        "name": "Lantern Amphitheater",
        "role": "Web sites, media studios, portals, and publishing platforms",
        "traditions": "Classical guildhall & bell-tower + vaulted glass dome + brass astrolabe",
    },
    "b06": {
        "id": "b06",
        "file": "assets/sprites/b06.png",
        "name": "Craft Foundry",
        "role": "Systems libraries, Rust/Go/C engines, hardware, and backend services",
        "traditions": "Stone-and-hinoki foundry + hammered-copper cupola + brass solar petals",
    },
    "b07": {
        "id": "b07",
        "file": "assets/sprites/b07.png",
        "name": "Martian Biodome",
        "role": "Research labs, ML/AI experiments, simulators, and prototypes",
        "traditions": "Geodesic glass-and-brass biodome + classical travertine podium",
    },
    "b08": {
        "id": "b08",
        "file": "assets/sprites/b08.png",
        "name": "Garden Pavilion",
        "role": "Archives, backups, security stores, and preservation vaults",
        "traditions": "Biophilic Japandi cedar-and-limestone pavilion + koi pond terrace",
    },
    "b09": {
        "id": "b09",
        "file": "assets/sprites/b09.png",
        "name": "Village Villa",
        "role": "Companion utilities, scripts, worktrees, and compact repos",
        "traditions": "Classical European-Japandi stone townhouse + rooftop greenhouse pod",
    },
    "b10": {
        "id": "b10",
        "file": "assets/sprites/b10.png",
        "name": "Solarpunk Atelier",
        "role": "Design systems, art engines, UI kits, and creative tooling",
        "traditions": "Travertine-and-cedar corner atelier + faceted brass-and-glass cupola",
    },
    "b11": {
        "id": "b11",
        "file": "assets/sprites/b11.png",
        "name": "Terraced Botanical Aqueduct Hall",
        "role": "Shared services, infrastructure bridges, sync engines, and aqueduct hubs",
        "traditions": "Classical travertine colonnade + cascading canal basin + pergola terrace",
    },
    "b12": {
        "id": "b12",
        "file": "assets/sprites/b12.png",
        "name": "Martian Solar-Sail Observatory Spire",
        "role": "Visual studios, spatial interfaces, telemetry spires, and frontend craft",
        "traditions": "Fluted limestone watchtower + golden lotus solar sails + hinoki lantern gallery",
    },
    "b13": {
        "id": "b13",
        "file": "assets/sprites/b13.png",
        "name": "Mediterranean Market Loggia & Trade Exchange",
        "role": "Ventures, publishing houses, books, storefronts, and commercial exchanges",
        "traditions": "Arcaded Tuscan travertine market courtyard + fountain plaza + bougainvillea",
    },
    "b14": {
        "id": "b14",
        "file": "assets/sprites/b14.png",
        "name": "Steward's Civic Rotunda",
        "role": "Stateless orchestration, governance councils, and workshop coordination",
        "traditions": "Pantheon-inspired travertine rotunda + cedar oculus dome + classical portico",
    },
}

# 12 dedicated Workshop Lead Estates for the spacious default Owner View (pitch 6).
_OWNER_WORKSHOP_LEADS_SPEC: list[dict[str, Any]] = [
    {
        "id": "lead-core",
        "name": "Core · openDaisugi",
        "lead": "Core",
        "quarterId": "Q1_PLATFORM",
        "spriteId": "b01",
        "gx": 6,
        "gy": -6,
        "elevation": 1,
        "scale": 1.12,
        "primaryRepo": "openDaisugi",
        "pandoKey": "openDaisugi",
        "summary": "Core agentic workshop kernel, formal verification, skills canon, and workspace architecture.",
        "matchNames": {
            "opendaisugi",
            "opendaisugi-notes",
            "skills",
            "opendaisugi-worktrees",
        },
    },
    {
        "id": "lead-pando-memory",
        "name": "Pando · Memory Tree",
        "lead": "Core",
        "quarterId": "Q1_PLATFORM",
        "spriteId": "b02",
        "gx": 12,
        "gy": -6,
        "elevation": 1,
        "scale": 1.08,
        "primaryRepo": "pando",
        "pandoKey": "pando",
        "summary": "O(log N) hierarchical R2 memory fabric and verbatim zoom archive for durable agent recall.",
        "matchNames": {"pando", "pando-seed"},
    },
    {
        "id": "lead-steward-floor",
        "name": "Steward · Pure Floor",
        "lead": "Steward",
        "quarterId": "Q1_PLATFORM",
        "spriteId": "b14",
        "gx": 6,
        "gy": -12,
        "elevation": 1,
        "scale": 1.10,
        "primaryRepo": "steward",
        "pandoKey": "steward",
        "summary": "Pure stateless event queue, CI pipelines, host services, security posture, and floor coordination.",
        "matchNames": {
            "steward",
            "daisugi-ci",
            "services",
            "security-notes",
        },
    },
    {
        "id": "lead-docs",
        "name": "Docs · Knowledge Library",
        "lead": "Docs",
        "quarterId": "Q2_APPS",
        "spriteId": "b04",
        "gx": -12,
        "gy": 6,
        "elevation": 0,
        "scale": 1.06,
        "primaryRepo": "docs",
        "pandoKey": "docs",
        "summary": "Specifications, primers, reference collections, and structured documentation.",
        "matchNames": {"docs", "docs-inputs", "docs-worktrees"},
    },
    {
        "id": "lead-studio",
        "name": "Studio · Media & Design",
        "lead": "Studio",
        "quarterId": "Q3_VENTURES",
        "spriteId": "b05",
        "gx": -6,
        "gy": -6,
        "elevation": 0,
        "scale": 1.08,
        "primaryRepo": "media-studio",
        "pandoKey": "media-studio",
        "summary": "Media studio, web portals, narration craft, and publishing pipelines.",
        "matchNames": {
            "media-studio",
            "docs-site",
            "web-portal",
        },
    },
    {
        "id": "lead-apps",
        "name": "Apps · Local-First Suite",
        "lead": "Apps",
        "quarterId": "Q2_APPS",
        "spriteId": "b03",
        "gx": -6,
        "gy": 6,
        "elevation": 0,
        "scale": 1.12,
        "primaryRepo": "apps",
        "pandoKey": "apps",
        "summary": "Local-first application suite, shared conformance libraries, sync engine, and mobile PWA views.",
        "matchNames": {
            "apps",
            "web-app",
            "mobile-app",
            "desktop-app",
            "sync-engine",
        },
    },
    {
        "id": "lead-hardware",
        "name": "Hardware · Embedded Foundry",
        "lead": "Hardware",
        "quarterId": "Q4_RESEARCH",
        "spriteId": "b06",
        "gx": 12,
        "gy": 6,
        "elevation": 1,
        "scale": 1.06,
        "primaryRepo": "hardware-lab",
        "pandoKey": "hardware-lab",
        "summary": "Embedded acoustics, hardware prototypes, and DSP firmware.",
        "matchNames": {"hardware-lab", "dsp", "firmware"},
    },
    {
        "id": "lead-research-frontier",
        "name": "Research · Frontier AI & Math",
        "lead": "Research",
        "quarterId": "Q4_RESEARCH",
        "spriteId": "b07",
        "gx": 6,
        "gy": 6,
        "elevation": 1,
        "scale": 1.10,
        "primaryRepo": "research-notes",
        "pandoKey": "research-notes",
        "summary": "Frontier AI benchmarks, formal math, simulations, local ML models, and research synthesis.",
        "matchNames": {
            "research-notes",
            "benchmarks",
            "simulations",
            "models",
        },
    },
    {
        "id": "lead-ventures-press",
        "name": "Publishing · Press & Web",
        "lead": "Publishing",
        "quarterId": "Q3_VENTURES",
        "spriteId": "b13",
        "gx": -12,
        "gy": -6,
        "elevation": 0,
        "scale": 1.08,
        "primaryRepo": "publishing",
        "pandoKey": "publishing",
        "summary": "Publishing pipelines, print layouts, and web storefronts.",
        "matchNames": {"publishing", "press", "storefront"},
    },
    {
        "id": "lead-data",
        "name": "Data · Ledger & Ops",
        "lead": "Data",
        "quarterId": "Q2_APPS",
        "spriteId": "b09",
        "gx": -6,
        "gy": 12,
        "elevation": 0,
        "scale": 1.04,
        "primaryRepo": "data-ops",
        "pandoKey": "data-ops",
        "summary": "Local ledger tooling, data pipelines, notes, and operations.",
        "matchNames": {"data-ops", "finance", "ops-notes"},
    },
    {
        "id": "lead-canopy-studio",
        "name": "Canopy · Visual Studio",
        "lead": "Canopy",
        "quarterId": "Q1_PLATFORM",
        "spriteId": "b12",
        "gx": 12,
        "gy": -12,
        "elevation": 1,
        "scale": 1.10,
        "primaryRepo": "isometric-canopy",
        "pandoKey": "isometric-canopy",
        "summary": "2.5D isometric workspace map, architectural sprites, WebXR courtyard, and interactive UI labs.",
        "matchNames": {"isometric-canopy", "canopy", "web-studio", "sandboxes"},
    },
    {
        "id": "lead-archive",
        "name": "Archive · Preservation Vault",
        "lead": "Archive",
        "quarterId": "Q5_ARCHIVE",
        "spriteId": "b08",
        "gx": 6,
        "gy": 12,
        "elevation": 0,
        "scale": 1.06,
        "primaryRepo": "archive",
        "pandoKey": "archive",
        "summary": "Long-horizon backups, snapshot vaults, and legacy archive preservation.",
        "matchNames": {
            "archive",
            "backups",
            "snapshots",
            "opendaisugi-backups",
        },
    },
]

_OWNER_LEAD_AQUEDUCTS: list[dict[str, str]] = [
    {"from": "lead-core", "to": "lead-pando-memory", "label": "R2 Memory Tree"},
    {"from": "lead-core", "to": "lead-steward-floor", "label": "Stateless Steward"},
    {"from": "lead-core", "to": "lead-canopy-studio", "label": "Canopy Visual Map"},
    {"from": "lead-core", "to": "lead-research-frontier", "label": "Formal & AI Research"},
    {"from": "lead-apps", "to": "lead-docs", "label": "Docs & Specs"},
    {"from": "lead-apps", "to": "lead-data", "label": "Data & Ops"},
    {"from": "lead-studio", "to": "lead-ventures-press", "label": "Publishing & Art"},
    {"from": "lead-studio", "to": "lead-canopy-studio", "label": "Visual Assets"},
    {"from": "lead-research-frontier", "to": "lead-hardware", "label": "Hardware & DSP"},
    {"from": "lead-steward-floor", "to": "lead-archive", "label": "Backups & Vaults"},
]

DEFAULT_QUARTERS: list[dict[str, Any]] = [
    {
        "id": "Q1_PLATFORM",
        "jdBand": "10-19",
        "shortLabel": "Core",
        "name": "Core & Systems",
        "cardinal": "NE",
        "ring": "core",
        "dayColor": "#137f84",
        "nightColor": "#2ee8c5",
        "banner": "CORE & SYSTEMS",
        "summary": "Core engines, CLIs, infrastructure, Rust/Go/C systems, and platform tooling.",
    },
    {
        "id": "Q2_APPS",
        "jdBand": "20-29",
        "shortLabel": "Apps",
        "name": "Apps & Products",
        "cardinal": "SW",
        "ring": "core",
        "dayColor": "#2b8a58",
        "nightColor": "#56e39f",
        "banner": "APPS & PRODUCTS",
        "summary": "Web, mobile, desktop applications, UI kits, and user-facing services.",
    },
    {
        "id": "Q3_LIBRARIES",
        "jdBand": "30-39",
        "shortLabel": "Docs",
        "name": "Libraries & Docs",
        "cardinal": "NW",
        "ring": "core",
        "dayColor": "#b47b26",
        "nightColor": "#f5be58",
        "banner": "LIBRARIES & DOCS",
        "summary": "Shared libraries, specifications, notes, content, and publishing projects.",
    },
    {
        "id": "Q4_RESEARCH",
        "jdBand": "40-49",
        "shortLabel": "Labs",
        "name": "Labs & Research",
        "cardinal": "SE",
        "ring": "core",
        "dayColor": "#7f55a8",
        "nightColor": "#c39bff",
        "banner": "LABS & RESEARCH",
        "summary": "Python/ML experiments, data pipelines, simulations, and prototypes.",
    },
    {
        "id": "Q5_ARCHIVE",
        "jdBand": "50-59",
        "shortLabel": "Utils",
        "name": "Archive & Utilities",
        "cardinal": "E",
        "ring": "outer",
        "dayColor": "#5e7266",
        "nightColor": "#8cb69e",
        "banner": "ARCHIVE & UTILS",
        "summary": "Scripts, worktrees, scratchpads, backups, and archived repositories.",
    },
]

_SKIP_DIR_NAMES = frozenset(
    {
        ".git",
        ".hg",
        ".svn",
        "node_modules",
        ".venv",
        "venv",
        "__pycache__",
        "target",
        "build",
        "dist",
        ".next",
        ".dart_tool",
        ".cache",
        ".idea",
        ".vscode",
    }
)

_AUXILIARY_DIR_EXACT = frozenset(
    {
        "docs",
        "doc",
        "notes",
        "private",
        "scratch",
        "tmp",
        "temp",
        "sandbox",
        "worktrees",
        "scripts",
        "inputs",
        "outputs",
        "out",
        "preview",
        "packages",
        "vendor",
        "third_party",
        "archive",
        "backups",
        "backup",
    }
)

_AUXILIARY_DIR_SUFFIXES: tuple[str, ...] = (
    "-notes",
    "_notes",
    "-private",
    "_private",
    "-worktrees",
    "_worktrees",
    "-worktree",
    "_worktree",
    "-out",
    "_out",
    "-services",
    "_services",
    "-box",
    "_box",
    "-preview",
    "_preview",
    "-inputs",
    "_inputs",
    "-docs",
    "_docs",
    "-backup",
    "_backup",
    "-backups",
    "_backups",
    ".github.io",
    ".work",
    "scripts",
)

_AUXILIARY_DIR_PREFIXES: tuple[str, ...] = (
    "scratch-",
    "scratch_",
    "tmp-",
    "tmp_",
)

_GENERIC_PARENT_LABELS = frozenset(
    {
        "code",
        "work",
        "workspace",
        "workspaces",
        "src",
        "repos",
        "repo",
        "projects",
        "project",
        "git",
        "dev",
        "home",
    }
)


def is_auxiliary_workspace_dir(name: str) -> bool:
    """Return True for auxiliary/utility directories excluded from the flagship Floor grid."""
    low = str(name or "").strip().lower()
    if not low or low.startswith("."):
        return True
    if low in _SKIP_DIR_NAMES or low in _AUXILIARY_DIR_EXACT:
        return True
    if low.startswith(_AUXILIARY_DIR_PREFIXES):
        return True
    return low.endswith(_AUXILIARY_DIR_SUFFIXES)


_LANG_MARKERS: list[tuple[str, str]] = [
    ("Cargo.toml", "Rust"),
    ("go.mod", "Go"),
    ("pubspec.yaml", "Dart/Flutter"),
    ("pyproject.toml", "Python"),
    ("setup.py", "Python"),
    ("requirements.txt", "Python"),
    ("package.json", "TypeScript/JS"),
    ("tsconfig.json", "TypeScript/JS"),
    ("CMakeLists.txt", "C/C++"),
    ("Makefile", "C/C++"),
    ("lakefile.toml", "Lean 4"),
    ("lakefile.lean", "Lean 4"),
    ("mix.exs", "Elixir"),
    ("Gemfile", "Ruby"),
    ("pom.xml", "Java"),
    ("build.gradle", "Java/Kotlin"),
]

_OWNER_MANIFEST_FALLBACK: Path | None = None


def _slugify_id(name: str, rel_path: str) -> str:
    base = re.sub(r"[^A-Za-z0-9._-]+", "-", name.strip()).strip("-._").lower()
    if not base:
        base = "project"
    if len(base) > 40:
        base = base[:40].rstrip("-._")
    if rel_path and rel_path != name:
        h = hashlib.sha1(rel_path.encode("utf-8", "replace")).hexdigest()[:6]
        return f"{base}-{h}"
    return base


def _is_bare_git_dir(path: Path) -> bool:
    try:
        return (
            (path / "HEAD").is_file()
            and (path / "objects").is_dir()
            and (path / "refs").is_dir()
            and not (path / ".git").exists()
        )
    except OSError:
        return False


def _is_git_repo(path: Path) -> tuple[bool, bool]:
    """Return (is_git, is_bare) safely without raising on permission errors."""
    try:
        dot_git = path / ".git"
        if dot_git.is_dir() or dot_git.is_file():
            return True, False
        if _is_bare_git_dir(path):
            return True, True
        return False, False
    except OSError:
        return False, False


def _detect_language(path: Path) -> str:
    try:
        entries = {entry.name for entry in os.scandir(path)}
    except OSError:
        return "Folder"
    for marker, lang in _LANG_MARKERS:
        if marker in entries:
            return lang
    if any(name.endswith(".md") for name in entries):
        return "Markdown/Docs"
    if any(name.endswith(".py") for name in entries):
        return "Python"
    if any(name.endswith(".sh") for name in entries):
        return "Shell"
    return "Project"


def _read_git_head_fast(path: Path, is_bare: bool) -> tuple[str | None, bool]:
    """
    Fast pure-Python inspection of HEAD to handle bare, empty, or corrupted
    `.git/HEAD` without crashing. Returns (branch_or_sha, is_corrupt).
    """
    try:
        git_dir = path if is_bare else (path / ".git")
        if git_dir.is_file():
            raw = git_dir.read_text(encoding="utf-8", errors="replace").strip()
            if raw.startswith("gitdir:"):
                target = raw.split(":", 1)[1].strip()
                resolved = (path / target).resolve(strict=False)
                git_dir = resolved
            else:
                return None, True
        head_file = git_dir / "HEAD"
        if not head_file.is_file():
            return None, True
        raw_head = head_file.read_bytes()[:512]
        if b"\x00" in raw_head:
            return None, True
        text = raw_head.decode("utf-8", errors="replace").strip()
        if not text:
            return None, True
        if text.startswith("ref: "):
            ref = text[5:].strip()
            if ref.startswith("refs/heads/"):
                return ref[len("refs/heads/") :], False
            return ref, False
        if re.fullmatch(r"[0-9a-fA-F]{7,40}", text):
            return f"detached@{text[:7]}", False
        return None, True
    except OSError:
        return None, True


def inspect_git_repo(
    path: Path, *, is_bare: bool = False, fast_only: bool = False
) -> dict[str, Any]:
    """
    Read-only git status & HEAD inspection with bounded timeouts.
    Never crashes on empty, bare, unreadable, or corrupted repositories.
    """
    branch_fast, is_corrupt = _read_git_head_fast(path, is_bare)
    info: dict[str, Any] = {
        "isGitRepo": True,
        "isBare": is_bare,
        "isBroken": is_corrupt,
        "branch": branch_fast or ("broken" if is_corrupt else "HEAD"),
        "dirtyCount": 0,
        "isDirty": False,
        "commit": None,
        "commitDate": None,
        "commitSubject": None,
    }
    if is_corrupt or fast_only:
        return info

    if not is_bare:
        st = run_cmd(
            ["git", "--no-optional-locks", "-C", str(path), "status", "--porcelain"],
            timeout=1.5,
        )
        if st["ok"]:
            dirty_lines = [ln for ln in st["stdout"].splitlines() if ln.strip()]
            info["dirtyCount"] = len(dirty_lines)
            info["isDirty"] = len(dirty_lines) > 0
        elif not st["timed_out"] and "not a git repository" in st["stderr"].lower():
            info["isBroken"] = True
            return info

    # Skip redundant `git rev-parse` subprocess when fast pure-Python HEAD read succeeded.
    if not branch_fast:
        br_cmd = (
            [
                "git",
                "--no-optional-locks",
                "--git-dir",
                str(path),
                "rev-parse",
                "--abbrev-ref",
                "HEAD",
            ]
            if is_bare
            else [
                "git",
                "--no-optional-locks",
                "-C",
                str(path),
                "rev-parse",
                "--abbrev-ref",
                "HEAD",
            ]
        )
        br = run_cmd(br_cmd, timeout=1.2)
        if br["ok"] and br["stdout"].strip():
            info["branch"] = br["stdout"].strip()

    lg_cmd = (
        ["git", "--no-optional-locks", "--git-dir", str(path), "log", "-1", "--format=%h|%cs|%s"]
        if is_bare
        else ["git", "--no-optional-locks", "-C", str(path), "log", "-1", "--format=%h|%cs|%s"]
    )
    lg = run_cmd(lg_cmd, timeout=1.2)
    if lg["ok"] and "|" in lg["stdout"]:
        parts = lg["stdout"].strip().split("|", 2)
        if len(parts) == 3:
            info["commit"] = parts[0]
            info["commitDate"] = parts[1]
            info["commitSubject"] = scrub_text(parts[2])
    elif not lg["ok"] and "does not have any commits yet" in lg["stderr"].lower():
        info["commitSubject"] = "Empty repository (no commits yet)"

    return info


def _classify_quarter_and_sprite(
    name: str,
    rel_parent: str,
    language: str,
    is_git: bool,
    is_bare: bool,
) -> tuple[str, str]:
    low = f"{rel_parent}/{name}".lower()
    if any(k in low for k in ("steward", "civic", "council", "govern", "floor", "orchestr")):
        return "Q1_PLATFORM", "b14"
    if any(
        k in low for k in ("canopy", "spire", "observatory", "studio", "visual", "xr", "shader")
    ):
        return "Q1_PLATFORM", "b12"
    if any(k in low for k in ("aqueduct", "service", "bridge", "sync", "daemon", "relay", "ci")):
        return "Q1_PLATFORM", "b11"
    if any(k in low for k in ("market", "venture", "book", "press", "shop", "commerce", "store")):
        return "Q3_VENTURES" if "venture" in low else "Q3_LIBRARIES", "b13"
    if any(
        k in low
        for k in ("archive", "backup", "old", "legacy", "worktree", "scratch", "tmp", "sandbox")
    ):
        return "Q5_ARCHIVE", (
            "b09"
            if "worktree" in low
            else ("b07" if "scratch" in low or "sandbox" in low else "b08")
        )
    if any(
        k in low
        for k in ("doc", "note", "book", "wiki", "spec", "guide", "skill", "lens", "curriculum")
    ):
        return "Q3_LIBRARIES", ("b02" if "note" in low else "b04")
    if any(
        k in low
        for k in ("research", "sim", "bench", "ml", "ai", "experiment", "lab", "model", "data")
    ):
        return "Q4_RESEARCH", "b07"
    if any(k in low for k in ("site", "web", "blog", "landing", "media", "video")):
        return "Q2_APPS", "b05"
    if any(k in low for k in ("design", "style", "theme", "art", "ui", "paint", "icon")):
        return "Q2_APPS", "b10"
    if language in ("Dart/Flutter", "TypeScript/JS"):
        return "Q2_APPS", "b03"
    if language in ("Rust", "Go", "C/C++", "Lean 4"):
        return "Q1_PLATFORM", "b06"
    if language == "Python":
        return "Q4_RESEARCH", "b07"
    if language == "Markdown/Docs":
        return "Q3_LIBRARIES", "b04"
    if is_bare:
        return "Q5_ARCHIVE", "b08"
    if not is_git:
        return "Q3_LIBRARIES", "b09"
    # Balanced hash fallback across core quarters using all 14 architectural sprites.
    h = int(hashlib.sha1(name.encode("utf-8", "replace")).hexdigest()[:8], 16)
    choices = [
        ("Q1_PLATFORM", "b01"),
        ("Q1_PLATFORM", "b11"),
        ("Q1_PLATFORM", "b12"),
        ("Q1_PLATFORM", "b14"),
        ("Q2_APPS", "b03"),
        ("Q2_APPS", "b05"),
        ("Q2_APPS", "b10"),
        ("Q3_LIBRARIES", "b04"),
        ("Q3_LIBRARIES", "b13"),
        ("Q4_RESEARCH", "b06"),
        ("Q4_RESEARCH", "b07"),
    ]
    return choices[h % len(choices)]


def _quarter_slot_generator(
    quarter_index: int, count: int, pitch: int = 3
) -> list[tuple[int, int]]:
    """
    Generate `count` strictly unique `(gx, gy)` lattice coordinates for quarter
    `quarter_index` in `[0..4]` with guaranteed invariants:
      - `gx % pitch == 0` and `gy % pitch == 0`
      - Grand Cross Canal preserved: `gx != 0` and `gy != 0`
      - Five pairwise-disjoint infinite regions on `pitch*Z x pitch*Z`:
          * Q0 (NE):           u >= 1,  v <= -1
          * Q1 (SW):           u <= -1, v >= 1
          * Q2 (NW):           u <= -1, v <= -1
          * Q3 (SE Core):      u >= 1,  v >= 1, u <= v + 1
          * Q4 (East Terrace): u >= 3,  v >= 1, u >= v + 2
      - Every distinct `(u1, v1) != (u2, v2)` has Manhattan distance >= 3
        and Euclidean distance >= 3.0 tiles (zero sprite overlap at any scale).
    """
    if count <= 0:
        return []

    # Determine bounding shell size `side` guaranteed to hold >= count points.
    side = max(4, int(math.ceil(math.sqrt(count * 2.4))) + 4)
    pts: list[tuple[int, int]] = []
    while len(pts) < count:
        pts = []
        if quarter_index == 0:
            # NE: u >= 1, v <= -1
            for u in range(1, side + 1):
                for v in range(1, side + 1):
                    pts.append((u * pitch, -v * pitch))
            cx, cy = 9.0, -9.0
        elif quarter_index == 1:
            # SW: u <= -1, v >= 1
            for u in range(1, side + 1):
                for v in range(1, side + 1):
                    pts.append((-u * pitch, v * pitch))
            cx, cy = -9.0, 9.0
        elif quarter_index == 2:
            # NW: u <= -1, v <= -1
            for u in range(1, side + 1):
                for v in range(1, side + 1):
                    pts.append((-u * pitch, -v * pitch))
            cx, cy = -9.0, -9.0
        elif quarter_index == 3:
            # SE Core: u >= 1, v >= 1, u <= v + 1
            for v in range(1, side + 1):
                for u in range(1, min(side, v + 1) + 1):
                    pts.append((u * pitch, v * pitch))
            cx, cy = 6.0, 9.0
        else:
            # E/SE Outer Terrace (Archive): u >= 3, v >= 1, u >= v + 2
            for v in range(1, side + 1):
                for u in range(v + 2, side + 4):
                    pts.append((u * pitch, v * pitch))
            cx, cy = 18.0, 6.0
        if len(pts) < count:
            side = int(side * 1.5) + 4

    pts.sort(
        key=lambda pt: (math.hypot(pt[0] - cx, pt[1] - cy), abs(pt[0]) + abs(pt[1]), pt[1], pt[0])
    )
    return pts[:count]


def assign_parcels(entries: list[dict[str, Any]], *, pitch: int = 3) -> dict[str, tuple[int, int]]:
    """
    Deterministic injective parcel placement mapping every entry `id` to unique
    `(gx, gy)` coordinates with minimum spacing >= `pitch` (default 3 tiles).
    """
    quarter_order = {
        "Q1_PLATFORM": 0,
        "Q2_APPS": 1,
        "Q3_LIBRARIES": 2,
        "Q3_VENTURES": 2,
        "Q4_RESEARCH": 3,
        "Q5_ARCHIVE": 4,
    }
    by_q: dict[int, list[dict[str, Any]]] = {i: [] for i in range(5)}
    for entry in entries:
        q_idx = quarter_order.get(str(entry.get("quarterId", "")), 0)
        by_q[q_idx].append(entry)

    coords: dict[str, tuple[int, int]] = {}
    for q_idx, q_entries in by_q.items():
        ordered = sorted(
            q_entries,
            key=lambda e: (
                -int(e.get("promotionLevel", 1)),
                0 if (e.get("git") or {}).get("isDirty") else 1,
                str(e.get("name", "")).lower(),
                str(e.get("id", "")),
            ),
        )
        slots = _quarter_slot_generator(q_idx, len(ordered), pitch=pitch)
        for entry, slot in zip(ordered, slots, strict=True):
            eid = str(entry.get("id") or entry.get("jdId"))
            coords[eid] = slot

    return coords


def _build_developable_parcels(
    occupied: set[tuple[int, int]], quarters: list[dict[str, Any]], pitch: int = 3
) -> list[dict[str, Any]]:
    """Generate generous open meadow parcels surrounding occupied quarters (disjoint from occupied)."""
    q_ids = [q["id"] for q in quarters]
    while len(q_ids) < 5:
        q_ids.append(q_ids[-1] if q_ids else "Q1_PLATFORM")

    candidates = [
        (6, -18, q_ids[0], "North Acropolis Crest"),
        (15, -15, q_ids[0], "Solar Sail Overlook"),
        (-18, 6, q_ids[1], "Southwest Orchard Meadow"),
        (-15, 18, q_ids[1], "South Brook Terrace"),
        (-18, -12, q_ids[2], "West Cypress Ridge"),
        (-12, -18, q_ids[2], "Northwest Olive Terrace"),
        (9, 18, q_ids[3], "Observatory Ridge South"),
        (15, 15, q_ids[3], "East Biodome Spur"),
        (24, 3, q_ids[4], "Far East Sanctuary Slope"),
        (24, 9, q_ids[4], "Terraced Pine Meadow"),
    ]
    parcels: list[dict[str, Any]] = []
    used = set(occupied)
    for gx, gy, qid, label in candidates:
        # Step outward along radial direction if already occupied (for large worlds).
        cx, cy = gx, gy
        sx = pitch if cx >= 0 else -pitch
        sy = pitch if cy >= 0 else -pitch
        guard = 0
        while (cx, cy) in used and guard < 40:
            cx += sx
            cy += sy
            guard += 1
        if (cx, cy) not in used:
            used.add((cx, cy))
            parcels.append({"gx": cx, "gy": cy, "suggestedQuarter": qid, "label": label})
    return parcels


def _discover_projects_under_root(
    root: Path, *, max_depth: int = 2
) -> list[tuple[Path, str, bool, bool]]:
    """
    Safely discover git repos and top-level project folders under `root`.
    Handles symlink loops, unreadable directories, broken symlinks, and huge trees.
    Returns list of (path, rel_parent, is_git, is_bare).
    """
    if not root.exists() or not root.is_dir():
        return []

    root_real = root.resolve(strict=False)
    seen_inodes: set[tuple[int, int]] = set()
    try:
        st_root = os.stat(root_real)
        seen_inodes.add((st_root.st_dev, st_root.st_ino))
    except OSError:
        return []

    found: list[tuple[Path, str, bool, bool]] = []

    # Check if root itself is a git repo with no sub-repos.
    root_is_git, root_is_bare = _is_git_repo(root_real)

    def _walk(current: Path, depth: int) -> list[tuple[Path, str, bool, bool]]:
        local_hits: list[tuple[Path, str, bool, bool]] = []
        try:
            with os.scandir(current) as it:
                children = sorted(it, key=lambda e: e.name.lower())
        except OSError:
            return local_hits

        for entry in children:
            name = entry.name
            if not name or name.startswith(".") or name in _SKIP_DIR_NAMES:
                continue
            if is_auxiliary_workspace_dir(name):
                continue
            child_path = Path(entry.path)
            # Fail-closed boundary check: never follow symlinks escaping --root.
            if not is_safe_subpath(root_real, child_path):
                continue
            try:
                is_dir = entry.is_dir(follow_symlinks=True)
            except OSError:
                continue
            if not is_dir:
                continue
            try:
                st = os.stat(entry.path)
            except OSError:
                # Broken symlink or unreadable target.
                continue
            inode = (st.st_dev, st.st_ino)
            if inode in seen_inodes:
                # Symlink loop guard.
                continue
            seen_inodes.add(inode)

            is_git, is_bare = _is_git_repo(child_path)
            rel_parent = "" if current == root_real else str(current.relative_to(root_real))

            if is_git:
                local_hits.append((child_path, rel_parent, True, is_bare))
                continue

            # If at depth 0, check whether this folder is a container of nested git repos.
            if depth + 1 < max_depth:
                nested = _walk(child_path, depth + 1)
                if nested:
                    local_hits.extend(nested)
                    continue

            # Plain top-level project folder (depth 0) kept as fallback only when root has no git repos.
            if depth == 0:
                local_hits.append((child_path, rel_parent, False, False))

        return local_hits

    found = _walk(root_real, 0)
    git_only = [item for item in found if item[2]]
    if git_only:
        found = git_only
    if not found and root_is_git:
        found.append((root_real, "", True, root_is_bare))
    return found


def _enrich_manifest_sprites_and_spacing(entries: list[dict[str, Any]]) -> None:
    """
    Upgrade Full Filesystem entries to use all 14 AAA architectural sprites (b01..b14)
    and generous pitch=4 spacing so neighboring buildings breathe cleanly with rich variety.
    """
    explicit_sprites = {
        "steward": "b14",
        "isometric-canopy": "b12",
        "web-studio": "b12",
        "finance": "b13",
        "services": "b11",
        "daisugi-ci": "b11",
        "apps": "b11",
    }
    quarter_variety = {
        "Q1_PLATFORM": ["b01", "b14", "b11", "b12", "b02", "b06", "b10", "b04", "b05"],
        "Q2_APPS": ["b03", "b11", "b04", "b09", "b10", "b08", "b06", "b07", "b13"],
        "Q3_VENTURES": ["b13", "b05", "b04", "b03", "b10", "b02", "b09"],
        "Q4_RESEARCH": ["b07", "b06", "b12", "b01", "b02", "b04", "b05"],
        "Q5_ARCHIVE": ["b08", "b09", "b11", "b02", "b07", "b10", "b06"],
    }
    coords = assign_parcels(entries, pitch=4)
    seen_counts: dict[str, int] = {}
    for idx, e in enumerate(entries):
        name_low = str(e.get("name") or "").lower()
        sp = explicit_sprites.get(name_low) or str(e.get("spriteId") or "b01")
        if sp not in SPRITES_CATALOG:
            sp = "b01"
        # Diversify repeated sprites within dense quarters so neighbors vary gracefully.
        q_key = str(e.get("quarterId") or "Q1_PLATFORM")
        cnt_key = f"{q_key}:{sp}"
        seen_counts[cnt_key] = seen_counts.get(cnt_key, 0) + 1
        if name_low not in explicit_sprites and seen_counts[cnt_key] > 2:
            pool = quarter_variety.get(q_key, list(SPRITES_CATALOG.keys()))
            sp = pool[(idx + seen_counts[cnt_key]) % len(pool)]
        e["spriteId"] = sp
        e["spriteFile"] = SPRITES_CATALOG[sp]["file"]
        e["spriteName"] = SPRITES_CATALOG[sp]["name"]
        gx, gy = coords[e["id"]]
        e["gx"] = gx
        e["gy"] = gy


def _build_workshop_leads(
    entries: list[dict[str, Any]],
    quarters: list[dict[str, Any]],
    *,
    is_owner_workshop: bool,
) -> tuple[list[dict[str, Any]], list[dict[str, str]]]:
    """
    Build the spacious Project Lead Estates for the default `Workshop Leads` view:
      - On the Owner's workshop workspace: 12 dedicated Project Lead Estates spread
        generously on pitch=6 across hills, canals, and groves, using 12 distinct
        sprites out of b01..b14, each aggregating its real child repos and live git stats.
      - On any coworker `--root ~/work` workspace:
          * If <= 16 repos: 1:1 top-level project estates keeping exact coords & IDs.
          * If > 16 repos: auto-grouped Workspace/Org Leads on pitch=6.
    """
    if is_owner_workshop:
        by_name_low = {str(e.get("name") or "").lower(): e for e in entries}
        assigned_ids: set[str] = set()
        buckets: list[tuple[dict[str, Any], list[dict[str, Any]]]] = []
        for spec in _OWNER_WORKSHOP_LEADS_SPEC:
            children: list[dict[str, Any]] = []
            for e in entries:
                if e["id"] in assigned_ids:
                    continue
                n_low = str(e.get("name") or "").lower()
                if n_low in spec["matchNames"]:
                    children.append(e)
                    assigned_ids.add(e["id"])
            buckets.append((spec, children))

        # Assign any remaining uncategorized entries to the matching quarter's flagship lead.
        fallback_by_quarter = {
            "Q1_PLATFORM": 0,
            "Q2_APPS": 5,
            "Q3_VENTURES": 8,
            "Q4_RESEARCH": 7,
            "Q5_ARCHIVE": 11,
        }
        for e in entries:
            if e["id"] in assigned_ids:
                continue
            b_idx = fallback_by_quarter.get(str(e.get("quarterId") or ""), 5)
            buckets[b_idx][1].append(e)
            assigned_ids.add(e["id"])

        leads_out: list[dict[str, Any]] = []
        for idx, (spec, children) in enumerate(buckets):
            primary = by_name_low.get(spec["primaryRepo"].lower()) or (
                children[0] if children else None
            )
            git_repos = [c for c in children if (c.get("git") or {}).get("isGitRepo")]
            dirty_repos = [c for c in git_repos if (c.get("git") or {}).get("isDirty")]
            dirty_files = sum(int((c.get("git") or {}).get("dirtyCount") or 0) for c in dirty_repos)
            primary_git = dict((primary.get("git") or {}) if primary else {})
            if not primary_git.get("isGitRepo") and git_repos:
                primary_git = dict(git_repos[0].get("git") or {})
            agg_git = {
                "isGitRepo": len(git_repos) > 0,
                "branch": primary_git.get("branch") or "main",
                "isDirty": len(dirty_repos) > 0,
                "dirtyCount": dirty_files or len(dirty_repos),
                "commit": primary_git.get("commit"),
                "commitDate": primary_git.get("commitDate"),
                "commitSubject": primary_git.get("commitSubject"),
                "dirtyRepoCount": len(dirty_repos),
                "totalGitRepos": len(git_repos),
            }
            sp_id = spec["spriteId"]
            sp_meta = SPRITES_CATALOG[sp_id]
            child_summaries = [
                {
                    "id": c["id"],
                    "jdId": c.get("jdId", ""),
                    "name": c.get("name", c["id"]),
                    "path": c.get("path", ""),
                    "branch": (c.get("git") or {}).get("branch") or "",
                    "isGitRepo": bool((c.get("git") or {}).get("isGitRepo")),
                    "isDirty": bool((c.get("git") or {}).get("isDirty")),
                    "dirtyCount": int((c.get("git") or {}).get("dirtyCount") or 0),
                    "spriteId": c.get("spriteId", sp_id),
                }
                for c in sorted(
                    children,
                    key=lambda x: (
                        0 if str(x.get("name", "")).lower() == spec["primaryRepo"].lower() else 1,
                        0 if (x.get("git") or {}).get("isDirty") else 1,
                        str(x.get("name", "")).lower(),
                    ),
                )
            ]
            leads_out.append(
                {
                    "id": spec["id"],
                    "repo_id": primary["id"] if primary else spec["id"],
                    "jdId": primary.get("jdId", f"{idx + 1:02d}") if primary else f"{idx + 1:02d}",
                    "name": spec["name"],
                    "primaryRepoName": primary.get("name", spec["primaryRepo"])
                    if primary
                    else spec["primaryRepo"],
                    "path": primary.get("path", "") if primary else "",
                    "existsOnDisk": True,
                    "quarterId": spec["quarterId"],
                    "para": "lead",
                    "promotionLevel": 3,
                    "kind": "workshop-lead",
                    "isLeadEstate": True,
                    "lead": spec["lead"],
                    "summary": scrub_text(spec["summary"]),
                    "git": agg_git,
                    "gx": spec["gx"],
                    "gy": spec["gy"],
                    "spriteId": sp_id,
                    "spriteFile": sp_meta["file"],
                    "spriteName": sp_meta["name"],
                    "isHero": True,
                    "scale": spec["scale"],
                    "elevation": spec["elevation"],
                    "pandoKey": spec["pandoKey"],
                    "childRepos": child_summaries,
                    "childRepoCount": len(child_summaries),
                    "aliases": [spec["primaryRepo"]] + [c["name"] for c in child_summaries],
                }
            )
        return leads_out, list(_OWNER_LEAD_AQUEDUCTS)

    # Zero-config workspaces: show real 1:1 project estates up to 24 repos so
    # buildings display actual project names instead of generic parent folder counts.
    if len(entries) <= 24:
        simple_leads: list[dict[str, Any]] = []
        for e in entries:
            copy_e = dict(e)
            copy_e["isLeadEstate"] = False
            copy_e["childRepos"] = [
                {
                    "id": e["id"],
                    "jdId": e.get("jdId", ""),
                    "name": e.get("name", e["id"]),
                    "path": e.get("path", ""),
                    "branch": (e.get("git") or {}).get("branch") or "",
                    "isGitRepo": bool((e.get("git") or {}).get("isGitRepo")),
                    "isDirty": bool((e.get("git") or {}).get("isDirty")),
                    "dirtyCount": int((e.get("git") or {}).get("dirtyCount") or 0),
                    "spriteId": e.get("spriteId", "b01"),
                }
            ]
            copy_e["childRepoCount"] = 1
            simple_leads.append(copy_e)
        return simple_leads, []

    # Large non-workshop folder (>24 repos): auto-group by quarter (or meaningful
    # subfolder, never generic root names like "code") into <= 12 Lead Estates.
    quarter_names = {
        str(q.get("id") or ""): str(q.get("name") or q.get("shortLabel") or q.get("id") or "")
        for q in quarters
        if isinstance(q, dict)
    }
    groups: dict[str, list[dict[str, Any]]] = {}
    for e in entries:
        p_str = str(e.get("path") or "")
        parent_name = Path(p_str).parent.name if p_str else ""
        q_id = str(e.get("quarterId") or "Q1_PLATFORM")
        q_label = quarter_names.get(q_id) or q_id
        if parent_name and parent_name.lower() not in _GENERIC_PARENT_LABELS:
            grp_label = parent_name
        else:
            grp_label = q_label
        g_key = f"{q_id}::{grp_label}"
        groups.setdefault(g_key, []).append(e)

    # Cap to top 12 groups (merge tail into matching quarter)
    sorted_groups = sorted(groups.items(), key=lambda kv: (-len(kv[1]), kv[0]))
    if len(sorted_groups) > 12:
        top_groups = dict(sorted_groups[:12])
        top_keys = list(top_groups.keys())
        for _, tail_items in sorted_groups[12:]:
            top_groups[top_keys[-1]].extend(tail_items)
        sorted_groups = list(top_groups.items())

    sprite_cycle = [
        "b01",
        "b03",
        "b04",
        "b06",
        "b07",
        "b05",
        "b14",
        "b12",
        "b13",
        "b02",
        "b09",
        "b08",
    ]
    auto_leads: list[dict[str, Any]] = []
    for idx, (g_key, children) in enumerate(sorted_groups):
        q_id, grp_label = g_key.split("::", 1)
        primary = children[0]
        sp_id = sprite_cycle[idx % len(sprite_cycle)]
        sp_meta = SPRITES_CATALOG[sp_id]
        git_repos = [c for c in children if (c.get("git") or {}).get("isGitRepo")]
        dirty_repos = [c for c in git_repos if (c.get("git") or {}).get("isDirty")]
        lead_id = f"lead-{_slugify_id(grp_label, g_key)}"
        auto_leads.append(
            {
                "id": lead_id,
                "repo_id": primary["id"],
                "jdId": f"{idx + 1:02d}",
                "name": f"{grp_label} ({len(children)})",
                "primaryRepoName": primary.get("name", grp_label),
                "path": str(Path(primary["path"]).parent) if primary.get("path") else "",
                "existsOnDisk": True,
                "quarterId": q_id,
                "para": "lead",
                "promotionLevel": 2,
                "kind": "workspace-lead",
                "isLeadEstate": True,
                "lead": grp_label,
                "summary": f"Auto-grouped workspace cluster containing {len(children)} repositories ({len(dirty_repos)} dirty).",
                "git": {
                    "isGitRepo": len(git_repos) > 0,
                    "branch": (primary.get("git") or {}).get("branch") or "main",
                    "isDirty": len(dirty_repos) > 0,
                    "dirtyCount": len(dirty_repos),
                    "dirtyRepoCount": len(dirty_repos),
                    "totalGitRepos": len(git_repos),
                },
                "spriteId": sp_id,
                "spriteFile": sp_meta["file"],
                "spriteName": sp_meta["name"],
                "isHero": True,
                "scale": 1.06,
                "elevation": 1 if q_id in ("Q1_PLATFORM", "Q4_RESEARCH") else 0,
                "pandoKey": primary.get("name", grp_label),
                "childRepos": [
                    {
                        "id": c["id"],
                        "jdId": c.get("jdId", ""),
                        "name": c.get("name", c["id"]),
                        "path": c.get("path", ""),
                        "branch": (c.get("git") or {}).get("branch") or "",
                        "isGitRepo": bool((c.get("git") or {}).get("isGitRepo")),
                        "isDirty": bool((c.get("git") or {}).get("isDirty")),
                        "dirtyCount": int((c.get("git") or {}).get("dirtyCount") or 0),
                        "spriteId": c.get("spriteId", sp_id),
                    }
                    for c in children
                ],
                "childRepoCount": len(children),
            }
        )

    lead_coords = assign_parcels(auto_leads, pitch=6)
    for l_entry in auto_leads:
        gx, gy = lead_coords[l_entry["id"]]
        l_entry["gx"] = gx
        l_entry["gy"] = gy
    return auto_leads, []


def _load_existing_manifest(
    manifest_file: Path,
    root: Path,
    *,
    include_git: bool = True,
    max_workers: int = 12,
) -> dict[str, Any] | None:
    try:
        raw = json.loads(manifest_file.read_text(encoding="utf-8"))
        if not isinstance(raw, dict) or not isinstance(raw.get("entries"), list):
            return None
    except Exception:
        return None

    data = scrub_recursive(raw)
    entries: list[dict[str, Any]] = data["entries"]

    # Ensure every entry has canonical `id` and `repo_id` matching `jdId` / slug.
    for e in entries:
        eid = str(
            e.get("id")
            or e.get("jdId")
            or _slugify_id(str(e.get("name", "item")), str(e.get("path", "")))
        )
        e["id"] = eid
        e["repo_id"] = eid
        if "jdId" not in e:
            e["jdId"] = eid

    if include_git:
        git_targets = [
            e
            for e in entries
            if e.get("path")
            and Path(e["path"]).exists()
            and ((e.get("git") or {}).get("isGitRepo") or (Path(e["path"]) / ".git").exists())
        ]

        def _scan_one(entry: dict[str, Any]) -> tuple[str, dict[str, Any]]:
            p = Path(entry["path"])
            _, is_bare = _is_git_repo(p)
            info = inspect_git_repo(p, is_bare=is_bare, fast_only=False)
            return entry["id"], info

        updates: dict[str, dict[str, Any]] = {}
        workers = min(max(1, int(max_workers)), max(1, len(git_targets)))
        with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
            for eid, ginfo in pool.map(_scan_one, git_targets):
                updates[eid] = ginfo

        dirty_total = 0
        for e in entries:
            if e["id"] in updates:
                e["git"] = updates[e["id"]]
            if (e.get("git") or {}).get("isDirty"):
                dirty_total += 1
        data.setdefault("stats", {})["dirtyGitRepos"] = dirty_total
        data["stats"]["liveGitScannedAt"] = utc_now_iso()

    # Upgrade Full Filesystem entries to 14 unique sprites & generous pitch=4 spacing.
    _enrich_manifest_sprites_and_spacing(entries)

    # Recompute quarter centers & bounds after pitch=4 spacing upgrade.
    for q in data.get("quarters", []):
        q_members = [e for e in entries if e.get("quarterId") == q.get("id")]
        if q_members:
            xs = [int(e["gx"]) for e in q_members]
            ys = [int(e["gy"]) for e in q_members]
            q["center"] = {"gx": round(sum(xs) / len(xs), 2), "gy": round(sum(ys) / len(ys), 2)}
            q["bounds"] = {"minGx": min(xs), "maxGx": max(xs), "minGy": min(ys), "maxGy": max(ys)}
            q["buildingCount"] = len(q_members)

    # Refresh developable parcels so they never collide with pitch=4 coordinates.
    occupied = {(int(e["gx"]), int(e["gy"])) for e in entries}
    data["developableParcels"] = _build_developable_parcels(
        occupied, data.get("quarters", []), pitch=4
    )

    # Build 12 spacious Workshop Lead Estates for default Owner View.
    entry_names_low = {str(e.get("name") or "").lower() for e in entries}
    is_owner_workshop = "opendaisugi" in entry_names_low and "apps" in entry_names_low
    workshop_leads, lead_aqueducts = _build_workshop_leads(
        entries, data.get("quarters", []), is_owner_workshop=is_owner_workshop
    )

    sprite_dist: dict[str, int] = {f"b{i:02d}": 0 for i in range(1, 15)}
    for e in entries:
        sid = e.get("spriteId", "b01")
        sprite_dist[sid] = sprite_dist.get(sid, 0) + 1
    data.setdefault("stats", {})["spriteDistribution"] = sprite_dist
    data["stats"]["workshopLeadsCount"] = len(workshop_leads)

    data["schemaVersion"] = "6.0.0"
    data["canopyVersion"] = CANOPY_VERSION
    data["worldMode"] = "johnny_decimal_manifest"
    data["defaultViewMode"] = "filesystem"
    data["workshopLeads"] = workshop_leads
    data["leadAqueductLinks"] = lead_aqueducts
    data["rootDir"] = str(root)
    data["generatedAt"] = utc_now_iso()
    data["spritesCatalog"] = SPRITES_CATALOG
    return data


def _detect_jd_root(root: Path) -> bool:
    """Detect whether `root` itself uses Johnny Decimal `10-19-*`..`50-59-*` folders."""
    try:
        names = [e.name for e in os.scandir(root) if e.is_dir()]
    except OSError:
        return False
    jd_matches = sum(1 for n in names if re.match(r"^[0-9]{2}-[0-9]{2}\b", n))
    return jd_matches >= 3


def scan_world(
    root_dir: str | Path,
    *,
    manifest_path: str | Path | None = None,
    include_git: bool = True,
    max_workers: int = 12,
) -> dict[str, Any]:
    """
    Scan `root_dir` and return a complete Canopy v5.0 world payload.
    Works for ANY plain coworker directory (`--root ~/work`) with zero lock-in.
    """
    root = Path(root_dir).expanduser().resolve(strict=False)

    # 1. Explicit manifest or in-root manifest (optional enhancement, never required).
    chosen_manifest: Path | None = None
    if manifest_path is not None:
        cand = Path(manifest_path).expanduser()
        if cand.is_file():
            chosen_manifest = cand
    else:
        in_root = root / "memory-palace-manifest.json"
        if in_root.is_file():
            chosen_manifest = in_root

    if chosen_manifest is not None:
        loaded = _load_existing_manifest(
            chosen_manifest, root, include_git=include_git, max_workers=max_workers
        )
        if loaded is not None:
            return loaded

    # 2. Universal Zero-Config L0 Filesystem & Git Scan.
    is_jd_folder = _detect_jd_root(root)
    discovered = _discover_projects_under_root(root, max_depth=2)

    # For very large synthetic trees (> 160 repos), use fast pure-Python HEAD
    # inspection so layout & world generation completes comfortably under 250ms.
    fast_git_only = len(discovered) > 160

    git_items = [(p, is_bare) for (p, _rp, is_git, is_bare) in discovered if is_git]
    git_map: dict[str, dict[str, Any]] = {}
    if include_git and git_items:
        if fast_git_only:
            for p, is_bare in git_items:
                git_map[str(p)] = inspect_git_repo(p, is_bare=is_bare, fast_only=True)
        else:
            workers = min(max_workers, max(1, len(git_items)))
            with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
                futs = {
                    pool.submit(inspect_git_repo, p, is_bare=is_bare, fast_only=False): str(p)
                    for p, is_bare in git_items
                }
                for fut, key in futs.items():
                    git_map[key] = fut.result()

    used_ids: set[str] = set()
    entries: list[dict[str, Any]] = []
    for idx, (proj_path, rel_parent, is_git, is_bare) in enumerate(discovered):
        raw_name = proj_path.name
        rel_str = str(proj_path.relative_to(root)) if proj_path != root else raw_name
        base_id = _slugify_id(raw_name, rel_str)
        eid = base_id
        suffix = 2
        while eid in used_ids:
            eid = f"{base_id}-{suffix}"
            suffix += 1
        used_ids.add(eid)

        lang = "Git Bare" if is_bare else _detect_language(proj_path)
        qid, sprite_id = _classify_quarter_and_sprite(raw_name, rel_parent, lang, is_git, is_bare)

        # If root uses JD folders like `10-19-Building`, honor the band directly.
        if is_jd_folder:
            m_band = re.match(r"^(\d)\d-\d\d", rel_parent or raw_name)
            if m_band:
                band_digit = int(m_band.group(1))
                band_map = {
                    0: "Q1_PLATFORM",
                    1: "Q1_PLATFORM",
                    2: "Q2_APPS",
                    3: "Q3_LIBRARIES",
                    4: "Q4_RESEARCH",
                    5: "Q5_ARCHIVE",
                }
                qid = band_map.get(band_digit, "Q5_ARCHIVE")

        git_info = git_map.get(str(proj_path), {"isGitRepo": False})
        is_dirty = bool(git_info.get("isDirty"))
        promo = 2 if (is_git and is_dirty) else (1 if is_git else 0)
        summary_bits = [lang]
        if rel_parent:
            summary_bits.append(f"in {rel_parent}")
        if is_git:
            if is_bare:
                summary_bits.append("bare git repo")
            elif git_info.get("isBroken"):
                summary_bits.append("git metadata needs repair")
            else:
                summary_bits.append(f"branch {git_info.get('branch', 'HEAD')}")
        else:
            summary_bits.append("project folder")

        entries.append(
            {
                "id": eid,
                "repo_id": eid,
                "jdId": f"{idx + 1:02d}",
                "name": scrub_text(raw_name) or raw_name,
                "path": str(proj_path),
                "existsOnDisk": True,
                "quarterId": qid,
                "para": "project" if is_git else "resource",
                "promotionLevel": promo,
                "kind": "git-repo" if is_git else "project-folder",
                "language": lang,
                "summary": scrub_text(" · ".join(summary_bits)),
                "git": git_info,
                "spriteId": sprite_id,
                "spriteFile": SPRITES_CATALOG[sprite_id]["file"],
                "spriteName": SPRITES_CATALOG[sprite_id]["name"],
                "isHero": promo >= 2,
                "scale": 1.12 if promo >= 2 else (0.96 if promo == 1 else 0.88),
                "elevation": 1 if qid in ("Q1_PLATFORM", "Q4_RESEARCH") else 0,
            }
        )

    coords = assign_parcels(entries, pitch=3)
    occupied: set[tuple[int, int]] = set()
    q_pts: dict[str, list[tuple[int, int]]] = {}
    sprite_counts: dict[str, int] = {f"b{i:02d}": 0 for i in range(1, 15)}
    dirty_total = 0
    git_total = 0

    for e in entries:
        gx, gy = coords[e["id"]]
        e["gx"] = gx
        e["gy"] = gy
        occupied.add((gx, gy))
        q_pts.setdefault(e["quarterId"], []).append((gx, gy))
        sprite_counts[e["spriteId"]] = sprite_counts.get(e["spriteId"], 0) + 1
        if (e.get("git") or {}).get("isGitRepo"):
            git_total += 1
        if (e.get("git") or {}).get("isDirty"):
            dirty_total += 1

    quarters_out: list[dict[str, Any]] = []
    by_quarter_stats: dict[str, dict[str, Any]] = {}
    for q in DEFAULT_QUARTERS:
        q_copy = dict(q)
        if not is_jd_folder:
            q_copy["jdBand"] = ""
        pts = q_pts.get(q["id"], [])
        if pts:
            xs = [p[0] for p in pts]
            ys = [p[1] for p in pts]
            q_copy["center"] = {
                "gx": round(sum(xs) / len(xs), 2),
                "gy": round(sum(ys) / len(ys), 2),
            }
            q_copy["bounds"] = {
                "minGx": min(xs),
                "maxGx": max(xs),
                "minGy": min(ys),
                "maxGy": max(ys),
            }
        else:
            q_copy["center"] = {"gx": 0.0, "gy": 0.0}
            q_copy["bounds"] = {"minGx": 0, "maxGx": 0, "minGy": 0, "maxGy": 0}
        q_copy["buildingCount"] = len(pts)
        quarters_out.append(q_copy)
        by_quarter_stats[q["id"]] = {
            "jdBand": q["jdBand"],
            "name": q["name"],
            "totalEntries": len(pts),
            "gitRepos": sum(
                1
                for e in entries
                if e["quarterId"] == q["id"] and (e.get("git") or {}).get("isGitRepo")
            ),
        }

    developable = _build_developable_parcels(occupied, quarters_out, pitch=3)

    if occupied:
        coord_range = {
            "minGx": min(p[0] for p in occupied),
            "maxGx": max(p[0] for p in occupied),
            "minGy": min(p[1] for p in occupied),
            "maxGy": max(p[1] for p in occupied),
        }
    else:
        coord_range = {"minGx": -12, "maxGx": 12, "minGy": -12, "maxGy": 12}

    workshop_leads, lead_aqueducts = _build_workshop_leads(
        entries, quarters_out, is_owner_workshop=False
    )

    now_iso = utc_now_iso()
    return {
        "schemaVersion": "6.0.0",
        "canopyVersion": CANOPY_VERSION,
        "worldMode": "johnny_decimal_folder" if is_jd_folder else "universal_l0_folder",
        "defaultViewMode": "filesystem",
        "generatedAt": now_iso,
        "title": f"Canopy v6.0 - {root.name or str(root)}",
        "rootDir": str(root),
        "boxRoots": {
            "root": str(root),
            "localBridgeUrl": "http://127.0.0.1:8096",
        },
        "gridSpec": {
            "projection": "2:1_dimetric_isometric",
            "angleDeg": 26.565,
            "tilePitch": 3,
            "minBuildingSpacing": 3.0,
            "infiniteTerrain": True,
            "coordinateRange": coord_range,
            "grandCrossCanal": {
                "xAxisCenter": 0,
                "yAxisCenter": 0,
                "corridorHalfWidth": 2,
            },
        },
        "stats": {
            "totalEntries": len(entries),
            "totalGitRepos": git_total,
            "dirtyGitRepos": dirty_total,
            "workshopLeadsCount": len(workshop_leads),
            "liveGitScannedAt": now_iso,
            "byQuarter": by_quarter_stats,
            "spriteDistribution": sprite_counts,
        },
        "quarters": quarters_out,
        "entries": entries,
        "workshopLeads": workshop_leads,
        "leadAqueductLinks": lead_aqueducts,
        "spritesCatalog": SPRITES_CATALOG,
        "aqueductLinks": [],
        "developableParcels": developable,
    }
