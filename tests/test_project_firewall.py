"""CI project firewall: keep private names, paths and hosts out of the repository.

The terms are private, so they are not in this file. The test reads them from a
local file named by OPENDAISUGI_FIREWALL_TERMS, or from
~/.config/opendaisugi/firewall-terms.txt, and skips when neither exists.

File format, one entry per line, '#' starts a comment:
  [word]     whole-word terms, matched without case
  [literal]  substrings, matched without case
  [allow]    TERM|PATH_PREFIX|REGEX: a match of TERM in a file under PATH_PREFIX
             (empty for any file) is allowed when the line matches REGEX
"""

from __future__ import annotations

import os
import pathlib
import re
import subprocess

import pytest

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
SKIP_FILES = {
    "tests/test_project_firewall.py",
    # A compressed word list: random short letter runs are not names.
    "clients/go/internal/pyre/names_gen.go",
}


def _terms_path() -> pathlib.Path:
    env = os.environ.get("OPENDAISUGI_FIREWALL_TERMS")
    if env:
        return pathlib.Path(env)
    # conftest points HOME at a scratch folder and keeps the real one here.
    home = os.environ.get("DAISUGI_TEST_REAL_HOME") or str(pathlib.Path.home())
    return pathlib.Path(home) / ".config" / "opendaisugi" / "firewall-terms.txt"


def _load_terms(
    path: pathlib.Path,
) -> tuple[list[str], list[str], list[tuple[str, str, re.Pattern[str]]]]:
    words: list[str] = []
    literals: list[str] = []
    allows: list[tuple[str, str, re.Pattern[str]]] = []
    section = ""
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("[") and line.endswith("]"):
            section = line[1:-1]
            continue
        if section == "word":
            words.append(line)
        elif section == "literal":
            literals.append(line)
        elif section == "allow":
            term, prefix, regex = line.split("|", 2)
            allows.append((term.lower(), prefix, re.compile(regex)))
    return words, literals, allows


def _tracked_files() -> list[str]:
    out = subprocess.check_output(["git", "ls-files"], cwd=REPO_ROOT, text=True)
    return [line for line in out.splitlines() if line]


def test_project_firewall_zero_leaks() -> None:
    path = _terms_path()
    if not path.is_file():
        pytest.skip("no private firewall terms on this machine")
    words, literals, allows = _load_terms(path)
    if not words and not literals:
        pytest.skip("the firewall terms file is empty")

    word_re = (
        re.compile(r"\b(?:" + "|".join(re.escape(t) for t in words) + r")\b", re.IGNORECASE)
        if words
        else None
    )
    literal_re = (
        re.compile("|".join(re.escape(t) for t in literals), re.IGNORECASE) if literals else None
    )
    needles = tuple(t.lower() for t in (*words, *literals))

    def allowed(rel: str, line: str, token: str) -> bool:
        low = token.lower()
        return any(t == low and rel.startswith(p) and rx.search(line) for t, p, rx in allows)

    violations: list[str] = []
    for rel in _tracked_files():
        if rel in SKIP_FILES:
            continue
        file = REPO_ROOT / rel
        if not file.is_file():
            continue
        raw = file.read_bytes()
        if b"\x00" in raw[:8192]:
            continue
        text = raw.decode("utf-8", errors="ignore")
        if not any(n in text.lower() for n in needles):
            continue
        for lineno, line in enumerate(text.splitlines(), start=1):
            if not any(n in line.lower() for n in needles):
                continue
            if literal_re:
                for m in literal_re.finditer(line):
                    violations.append(f"{rel}:{lineno}: literal {m.group(0)!r}")
            if word_re:
                for m in word_re.finditer(line):
                    if not allowed(rel, line, m.group(0)):
                        violations.append(f"{rel}:{lineno}: term {m.group(0)!r}")

    assert not violations, f"Project firewall found {len(violations)} violation(s):\n" + "\n".join(
        violations[:60]
    )


def test_terms_path_reads_the_real_home(monkeypatch: pytest.MonkeyPatch) -> None:
    """conftest points HOME at a scratch folder, so the default terms file
    must be looked up under the real home, or the firewall always skips."""
    monkeypatch.delenv("OPENDAISUGI_FIREWALL_TERMS", raising=False)
    monkeypatch.setenv("DAISUGI_TEST_REAL_HOME", "/real/home")
    assert _terms_path() == pathlib.Path("/real/home/.config/opendaisugi/firewall-terms.txt")
