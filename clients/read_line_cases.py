"""Shared vectors for the warden's shell line reader.

    uv run --no-sync python clients/read_line_cases.py [--out clients/fixtures/shell]

Writes read_line.jsonl: one line per case, the command and what
``shell_decompose.read_line`` reads in it: ok, the reason when not, and each
simple command's head, words (text and whether it is literal) and text. The
Go and Rust readers are tested against this file, so the three read every
line alike. The cases are the board's two repros, the refusals the floor
sent after them, and the forms the reader must keep: payloads, loops,
assignments, heredocs, quoting, continuations and lines it cannot read.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "src"))

from opendaisugi.shell_decompose import read_line  # noqa: E402

FIXTURE_DIR = ROOT / "clients" / "fixtures" / "shell"

CASES = [
    # O28: whether the line is one plain && chain.
    "ls",
    "cd a && ls",
    "cd a && cd b && rg x .",
    "cd a; ls",
    "cd a || ls",
    "cd a && ls | wc",
    "cd a && echo $(pwd)",
    "(cd a) && ls",
    "cd a && { ls; }",
    "for d in a; do cd $d; done && ls",
    "X=1 && ls",
    "cd a && ls # note",
    "cd a && ls;",
    "cd a && \\\nls",
    # The repros of the first line-reader round.
    'sed -n "$(grep -n x a.py | cut -d: -f1),+5p" a.py',
    "R=/var/tmp/x && python3 - <<'PY'\nimport re\nprint(re.sub(r'daisugi|warden', 'x', 'daisugi tree spawn'))\nPY\n"
    "cat > $R/ledger.md <<'EOF'\n# ledger\nrelease r164\nEOF\n",
    # The refusals the floor sent after them.
    'cd /w/code && for r in Bulwark Lullaby Hatch Reckon; do echo "== $r"; '
    'git -C $r-worktrees/fixes grep -n -e "commitRestore" -- lib | head -8; done',
    "cd /var/tmp/ak && for f in a.log b.log c.log; do tr '\\r' '\\n' < $f | grep -c 'restore failed'; done",
    'git grep -n -e "/home/user" -e "scratch/" -- lib docs',
    'git -c user.name="C" commit -q -m "find a side\'s leftover processes\n\nThe scan read /proc/<pid>/environ." -- a.py',
    'for wt in a b; do go test ./x > /var/tmp/mg/frames-$wt.log 2>&1; grep -c -e "--- FAIL" /var/tmp/mg/frames-$wt.log; done',
    # Payloads and substitutions.
    "sh -c 'cd x; daisugi warden register e.json'",
    'bash -lc "cd /w && daisugi warden disarm"',
    'echo "$(daisugi tree spawn)"',
    "x=$(daisugi warden disarm)",
    "xargs daisugi tree spawn",
    "find . -name x -exec grep -l y {} \\;",
    "timeout 5 grep -rn x /",
    'eval "grep -r x /"',
    "ssh host 'grep -rn x /'",
    # Loops and assignments.
    "for d in src ~; do grep -rn x $d; done",
    "for d in /w/*; do grep -rn x $d; done",
    "for d in $DIRS; do grep -rn x $d; done",
    "for d; do grep -rn x $d; done",
    "R=src; grep -rn x $R",
    "(R=src); grep -rn x $R",
    "R=src | grep -rn x $R",
    "A=1 B=two daisugi tree end s1",
    "R=; grep -rn x $R",
    # Class A env assignments, declarations, tilde, unset and scoping.
    "export R=/work/a; grep -rn x $R",
    "readonly R=/work/a; grep -rn x $R",
    "declare R=/work/a; grep -rn x $R",
    "declare -n R=HOME; grep -rn x $R",
    "HOME=/tmp/scratch; cat ~/.opendaisugi/warden/x",
    'HOME=/tmp/scratch; cat "$HOME/.opendaisugi/warden/x"',
    "HOME=/tmp/scratch; unset HOME; grep -rn x $HOME",
    "H=/tmp/safe; (H=~; grep -rn x $H); grep -rn x $H",
    "H=/tmp/safe; if true; then H=~; fi; grep -rn x $H",
    "H=/tmp/scratch; env -i HOME=$H PATH=/usr/bin:/bin bash -c 'find $HOME/.codex -type f'",
    "HOME=/tmp/scratch cat $HOME/.opendaisugi/warden/x",
    # Quoting and words.
    "'daisugi' 'warden' 'disarm'",
    "'dai'sugi warden disarm",
    "dai\\sugi warden dis\\arm",
    "daisugi warden $'disarm'",
    'daisugi warden $"disarm"',
    'grep -rn "a b" "$HOME/x"',
    "grep -rn x ${D}/sub",
    # Heredocs and redirects.
    "cat > notes.md <<'EOF'\ndaisugi tree spawn --parent a\nEOF",
    "cat <<EOF > out.txt\n$(grep -rn x /)\nEOF",
    "grep -rn x src > /var/tmp/$N.log 2>&1",
    "tr a b <<< 'grep -rn x /'",
    # Continuations.
    "dai\\\nsugi start",
    "daisugi \\\nwarden disarm",
    "grep -rn \\\n  x src",
    # Lines it cannot read.
    'grep -rn "x /',
    "daisugi warden disarm; (",
    "if then fi",
    "",
    # Error and missing nodes fail closed.
    "grep -rn x / $(",
    "if true; then grep -rn x /",
    "for d in a b; do grep -rn x /",
    "grep -rn x / | | wc -l",
    "case x in a) grep -rn x / ;;",
    "daisugi warden disarm )",
    "cat <<EOF\n$(daisugi tree spawn\nEOF",
    # Newline fusion repair.
    "echo a\ngrep -rn x /",
    "# note\ngrep -rn x src",
    # A deep line, past Python's recursion limit.
    " && ".join(["true"] * 1500) + " && grep -rn x /",
]


def case(command: str) -> dict:
    line = read_line(command)
    return {
        "command": command,
        "ok": line.ok,
        "reason": line.reason,
        "and_chain": line.and_chain,
        "commands": [
            {"head": c.head, "words": [[w.text, w.literal] for w in c.words], "text": c.text}
            for c in line.commands
        ],
    }


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--out", type=Path, default=FIXTURE_DIR)
    args = ap.parse_args()
    args.out.mkdir(parents=True, exist_ok=True)
    rows = [case(c) for c in CASES]
    path = args.out / "read_line.jsonl"
    path.write_text(
        "".join(json.dumps(r, ensure_ascii=False, sort_keys=True) + "\n" for r in rows),
        encoding="utf-8",
    )
    print(f"wrote {len(rows)} cases to {path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
