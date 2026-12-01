#!/usr/bin/env python3
"""Public-repo leak check for openDaisugi: private names, paths and hosts.

The terms are private, so they are not in this file or anywhere in the repo.
They are read from a local file named by OPENDAISUGI_FIREWALL_TERMS, or from
~/.config/opendaisugi/firewall-terms.txt. With neither present, or with a file
that holds no term, the check fails: a check that checked nothing must not
read as a pass. CI, where no private terms can exist, says so with
--no-terms-ok.
tests/test_project_firewall.py runs the same check under pytest.

A name split into string pieces ("ab" + "cd", "ab" "cd", or "".join of a list)
is still a name in public source, so the pieces are joined before the match.
The output names a file, a line and the entry's number in the terms file. It
never holds the term: a check's log may be public too.

File format, one entry per line, '#' starts a comment:
  [word]     whole-word terms, matched without case
  [literal]  substrings, matched without case
  [allow]    TERM|PATH_PREFIX|REGEX: a match of TERM in a file under PATH_PREFIX
             (empty for any file) is allowed when the line matches REGEX

Exit code 0 = no leaks. Exit code 1 = leaks found. Exit code 2 = no terms
(exit 0 with --no-terms-ok).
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


# What stands between two pieces of one string: the closing quote, a joining
# operator or none, perhaps a line end and a comment, and the opening quote
# with its prefix.
_GAP = r"""(?:\s|\\\n|\#[^\n]*\n|//[^\n]*\n)*"""
_SPLICE = re.compile(rf"""["'`]{_GAP}(?:\+|\.\.?|&|~)?{_GAP}[rbfuRBFU]{{0,2}}["'`]""")
_JOIN_CALL = re.compile(r"""join\(\s*[\[(]([^\])]*)[\])]""")
_LIST_GAP = re.compile(rf"""["'`]{_GAP},{_GAP}[rbfuRBFU]{{0,2}}["'`]""")


def join_pieces(text: str) -> tuple[str, list[tuple[int, int]]]:
    """The text with split strings joined, and where each join is: pairs of
    (offset in the joined text, offset in the original text after the cut)."""
    cuts = [m.span() for m in _SPLICE.finditer(text)]
    for call in _JOIN_CALL.finditer(text):
        base = call.start(1)
        cuts += [(base + a, base + b) for a, b in (m.span() for m in _LIST_GAP.finditer(call[1]))]
    out: list[str] = []
    joins: list[tuple[int, int]] = []
    at = size = 0
    for start, end in sorted(cuts):
        if start < at:
            continue
        out.append(text[at:start])
        size += start - at
        joins.append((size, end))
        at = end
    out.append(text[at:])
    return "".join(out), joins


class Scanner:
    """The terms of one file, as patterns. A hit is named by its entry."""

    def __init__(self, path: pathlib.Path) -> None:
        words, literals, self.allows = load_terms(path)
        # The plain text is searched for each term first: a pattern of them
        # all takes a minute over the recorded fixtures.
        self.terms = [
            (t.lower(), re.compile(re.escape(t), re.IGNORECASE), False, f"[literal] entry {i}")
            for i, t in enumerate(literals, 1)
        ] + [
            (
                t.lower(),
                re.compile(rf"\b{re.escape(t)}\b", re.IGNORECASE),
                True,
                f"[word] entry {i}",
            )
            for i, t in enumerate(words, 1)
        ]

    def allowed(self, rel: str, line: str, token: str) -> bool:
        low = token.lower()
        return any(t == low and rel.startswith(p) and rx.search(line) for t, p, rx in self.allows)

    def hits(self, rel: str, text: str) -> list[tuple[int, int, str]]:
        """(start, end, entry) of each term in the text that is not allowed."""
        low = text.lower()
        if len(low) != len(text):  # a letter that grows in lower case
            low = "".join(c.lower() if len(c.lower()) == 1 else c for c in text)
        found = []
        for term, pattern, is_word, entry in self.terms:
            at = low.find(term)
            while at >= 0:
                m = pattern.match(text, at)
                if m:
                    first = text.rfind("\n", 0, at) + 1
                    last = text.find("\n", m.end())
                    line = text[first : last if last >= 0 else len(text)]
                    if not is_word or not self.allowed(rel, line, m[0]):
                        found.append((at, m.end(), entry))
                at = low.find(term, at + 1)
        return sorted(found)

    def scan(self, rel: str, text: str) -> list[str]:
        out = [
            f"{rel}:{text.count(chr(10), 0, start) + 1}: {entry}"
            for start, _, entry in self.hits(rel, text)
        ]
        joined, joins = join_pieces(text)
        for start, end, entry in self.hits(rel, joined) if joins else []:
            across = [orig for at, orig in joins if start < at < end]
            if across:
                line = text.count("\n", 0, across[0]) + 1
                out.append(f"{rel}:{line}: {entry}, split into string pieces")
        return out


def scan_repo(path: pathlib.Path, repo_root: pathlib.Path = REPO_ROOT) -> list[str]:
    scanner = Scanner(path)
    if not scanner.terms:
        return []
    violations: list[str] = []
    for rel in tracked_files(repo_root):
        if rel in SKIP_FILES:
            continue
        shown = rel
        for start, end, entry in sorted(scanner.hits(rel, rel), reverse=True):
            shown = shown[:start] + "***" + shown[end:]
            violations.append(f"{entry} in a file path")
        if shown != rel:
            violations.append(f"the path is {shown}")
        file = repo_root / rel
        if not file.is_file():
            continue
        raw = file.read_bytes()
        if b"\x00" in raw[:8192]:
            continue
        found = scanner.scan(rel, raw.decode("utf-8", errors="ignore"))
        violations += [v.replace(rel, shown, 1) for v in found]
    return violations


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Check the public openDaisugi repo for private-term leaks."
    )
    parser.add_argument("--json", action="store_true", help="Emit a JSON summary on stdout")
    parser.add_argument("--count", action="store_true", help="Print only the violation count")
    parser.add_argument("--max-show", type=int, default=60, help="Maximum violations to print")
    parser.add_argument(
        "--no-terms-ok",
        action="store_true",
        help="Pass with a notice when there are no terms (CI only: no private terms exist there)",
    )
    args = parser.parse_args(argv)

    path = terms_path()
    if not path.is_file() or not Scanner(path).terms:
        if args.no_terms_ok:
            print("NOTICE: no private firewall terms here; nothing was checked.")
            return 0
        print(
            f"FAIL: no private firewall terms at {path}, so nothing was checked. "
            "Set OPENDAISUGI_FIREWALL_TERMS to the terms file.",
            file=sys.stderr,
        )
        return 2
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
