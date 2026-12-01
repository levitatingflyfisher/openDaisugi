#!/usr/bin/env python3
"""Public-repo leak gate for openDaisugi: private names, paths and hosts.

The terms are private, so they are not in this file or anywhere in the repo.
They are read from a local file named by OPENDAISUGI_FIREWALL_TERMS, or from
~/.config/opendaisugi/firewall-terms.txt. With neither present (for example in
CI), the check says so and passes: it guards a maintainer's machine before a push.
tests/test_project_firewall.py runs the same check under pytest.

File format, one entry per line, '#' starts a comment:
  [word]     whole-word terms, matched without case
  [literal]  substrings, matched without case
  [allow]    TERM|PATH_PREFIX|REGEX: a match of TERM in a file under PATH_PREFIX
             (empty for any file) is allowed when the line matches REGEX

Exit code 0 = no leaks (or no terms file). Exit code 1 = leaks found.
Stdlib Python only.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import subprocess
import sys

REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent
SKIP_FILES = {
    # A compressed word list: random short letter runs are not names.
    "clients/go/internal/pyre/names_gen.go",
}


def terms_path() -> pathlib.Path:
    env = os.environ.get("OPENDAISUGI_FIREWALL_TERMS")
    if env:
        return pathlib.Path(env)
    return pathlib.Path.home() / ".config" / "opendaisugi" / "firewall-terms.txt"


def load_terms(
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


def tracked_files(repo_root: pathlib.Path = REPO_ROOT) -> list[str]:
    out = subprocess.check_output(["git", "ls-files"], cwd=repo_root, text=True)
    return [line for line in out.splitlines() if line]


def scan_repo(path: pathlib.Path, repo_root: pathlib.Path = REPO_ROOT) -> list[str]:
    words, literals, allows = load_terms(path)
    if not words and not literals:
        return []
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
    for rel in tracked_files(repo_root):
        if rel in SKIP_FILES:
            continue
        if literal_re and literal_re.search(rel):
            violations.append(f"{rel}:0: literal in the file path")
        if word_re:
            for m in word_re.finditer(rel):
                if not allowed(rel, rel, m.group(0)):
                    violations.append(f"{rel}:0: term in the file path")
                    break
        file = repo_root / rel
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
    return violations


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Check the public openDaisugi repo for private-term leaks."
    )
    parser.add_argument("--json", action="store_true", help="Emit a JSON summary on stdout")
    parser.add_argument("--count", action="store_true", help="Print only the violation count")
    parser.add_argument("--max-show", type=int, default=60, help="Maximum violations to print")
    args = parser.parse_args(argv)

    path = terms_path()
    if not path.is_file():
        print("SKIP: no private firewall terms on this machine.")
        return 0
    violations = scan_repo(path)
    if args.count:
        print(len(violations))
    elif args.json:
        print(
            json.dumps(
                {
                    "ok": not violations,
                    "leaks": len(violations),
                    "violations": violations[: args.max_show],
                },
                indent=2,
            )
        )
    elif violations:
        print(f"FAIL: found {len(violations)} leak(s):", file=sys.stderr)
        for v in violations[: args.max_show]:
            print(f"  {v}", file=sys.stderr)
        if len(violations) > args.max_show:
            print(f"  ... and {len(violations) - args.max_show} more", file=sys.stderr)
    else:
        print("PASS: 0 leaks across tracked openDaisugi files.")
    return 0 if not violations else 1


if __name__ == "__main__":
    raise SystemExit(main())
