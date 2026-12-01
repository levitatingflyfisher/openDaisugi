"""CI Project-Firewall Guard: prevent sibling-project, persona, and host leaks.

Scans every tracked text file in the repository for:
  - Sibling applications, ventures, and private repositories
  - Private workshop personas and lead identifiers
  - Personal host paths, Tailscale IPs, and Tailscale hostnames
  - Removed personal cockpit features (Trellis feed, morning site roll-call)
"""

from __future__ import annotations

import pathlib
import re
import subprocess

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent

SKIP_FILES = {
    "tests/test_project_firewall.py",
    # Base64-encoded compressed word list can contain random 3-letter sequences (e.g. OMI+).
    "clients/go/internal/pyre/names_gen.go",
}

BANNED_SIBLING_PROJECTS = (
    "trellis",
    "openhearth",
    "ohcourse",
    "ohsite",
    "peckish",
    "lullaby",
    "stilllife",
    "bulwark",
    "sundial",
    "furrow",
    "lilt",
    "mantle",
    "punctumtemporis",
    "reckon",
    "weatherglass",
    "nightglass",
    "parlour",
    "porch",
    "glean",
    "paperlantern",
    "paintbox",
    "audioguardian",
    "audioio",
    "blissbox",
    "deseretbench",
    "heroname",
    "famous-names",
    "lamplighter",
    "surprisemecode",
    "operationbierstadt",
    "perpetualcommotionsim",
    "dronecraft",
    "pfbook",
    "a3f",
    "omarchy",
    "jd-work",
    "jd-home",
    "handyscripts",
    "iss-skills",
    "lenses-private",
    "box-rescue",
)

BANNED_PERSONAS = (
    "banto",
    "kitayama",
    "tenjin",
    "irori",
    "kataribe",
    "kumiko",
    "gunshi",
    "monomi",
    "akindo",
    "fude",
    "takumi",
    "michi",
    "akari",
    "noren",
    "soro",
    "tombo",
    "kura",
    "buzz",
    "rowan",
    "walter",
    "omi",
)

BANNED_LITERALS = (
    "/home/office",
    "100.93.154.31",
    "tailaa65f1",
    "Q2_OPENHEARTH",
    "COPPICE_TRELLIS_DIR",
    "trellis_feed",
    "trellis-dir",
    "card-morning-sites",
    "lead-kitayama-opendaisugi",
    "lead-rowan-trellis",
    "lead-walter-lantern",
    "lead-openhearth-fleet",
    "lead-omi-household",
    "lead-audioio-foundry",
)

WORD_PATTERN = re.compile(
    r"\b(?:"
    + "|".join(re.escape(t) for t in (*BANNED_SIBLING_PROJECTS, *BANNED_PERSONAS))
    + r")\b",
    re.IGNORECASE,
)

LITERAL_PATTERN = re.compile(
    "|".join(re.escape(t) for t in BANNED_LITERALS),
    re.IGNORECASE,
)

# Narrow, explicit exceptions for legitimate non-leak English/etymology/public-tool usages.
_KITAYAMA_ETYMOLOGY_RE = re.compile(r"\bKitayama\s+(?:region|cedar)\b")
_PUBLIC_BUZZ_APP_RE = re.compile(r"MacWhisper[,;/]\s*Buzz\b")
_PHONE_BUZZ_VERB_RE = re.compile(
    r"\b(?:not\s+buzz|buzz\s+(?:the\s+phone|twice|a\s+phone))\b",
    re.IGNORECASE,
)


def _is_allowlisted_match(rel_path: str, line: str, token: str) -> bool:
    low = token.lower()
    if low == "kitayama" and (
        rel_path == "docs/explanation/history.md"
        or rel_path.startswith("docs/research/boards/garden/")
    ):
        return bool(_KITAYAMA_ETYMOLOGY_RE.search(line))
    if low == "buzz":
        if rel_path.startswith("docs/research/stt-2026-10") and _PUBLIC_BUZZ_APP_RE.search(line):
            return True
        if _PHONE_BUZZ_VERB_RE.search(line):
            return True
    return False


def _tracked_files() -> list[str]:
    out = subprocess.check_output(
        ["git", "ls-files"],
        cwd=REPO_ROOT,
        text=True,
    )
    return [line for line in out.splitlines() if line]


def test_project_firewall_zero_leaks() -> None:
    violations: list[str] = []
    fast_needles = tuple(
        t.lower() for t in (*BANNED_SIBLING_PROJECTS, *BANNED_PERSONAS, *BANNED_LITERALS)
    )

    for rel in _tracked_files():
        if rel in SKIP_FILES:
            continue
        path = REPO_ROOT / rel
        if not path.is_file():
            continue
        raw = path.read_bytes()
        if b"\x00" in raw[:8192]:
            continue
        text = raw.decode("utf-8", errors="ignore")
        low = text.lower()
        if not any(needle in low for needle in fast_needles):
            continue

        # Only scan line-by-line when a file actually contains a candidate substring.
        for lineno, line in enumerate(text.splitlines(), start=1):
            line_low = line.lower()
            if not any(needle in line_low for needle in fast_needles):
                continue
            for match in LITERAL_PATTERN.finditer(line):
                violations.append(f"{rel}:{lineno}: literal {match.group(0)!r}")
            for match in WORD_PATTERN.finditer(line):
                tok = match.group(0)
                if _is_allowlisted_match(rel, line, tok):
                    continue
                violations.append(f"{rel}:{lineno}: banned term {tok!r}")

    assert not violations, (
        f"Project firewall found {len(violations)} violation(s):\n"
        + "\n".join(violations[:60])
    )
