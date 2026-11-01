"""The Codex rules file: the warden's prefix-shaped cases in Codex's own form.

Codex (0.170) reads ``prefix_rule(...)`` lines from every ``*.rules`` file
under ``~/.codex/rules/``. A rule matches a command whose argument list
starts with its ``pattern``. Its ``decision`` is ``prompt`` (Codex asks in its
own approval prompt, before each matching run) or ``forbidden`` (Codex
blocks it with no prompt). When rules disagree, the strictest wins.

Codex's PreToolUse hook cannot ask: it reads a hook's ``ask`` as an allow.
So the warden's hook only allows or denies under Codex, and this file is
where an ask goes. ``daisugi install`` writes it in the warden layer as
``~/.codex/rules/opendaisugi.rules``, rewrites it on every install, and
removes it on uninstall. It never touches another rules file.

What goes in, and why each is a prefix: only ``forbidden`` rules, one per
command, for the verbs that change how the warden enforces: ``warden
approve``, ``arm``, ``disarm``, ``init``, ``register`` and ``serve``,
``graft install`` and ``remove``, ``install``, and ``recipe apply`` and
``revert`` (``owner_rule.ENFORCEMENT_VERBS``). The warden denies them in every
mode, whatever words follow the verb, so a prefix rule says what the warden
says. The warden also catches the spellings a prefix misses (an absolute
path to ``daisugi``, an option before the verb, an ``env`` or ``uv run``
wrapper). Everything else stays with the warden's hook, which allows or
denies.

Python is the source. The Go binary embeds the rendered file
(``clients/go/internal/install/assets/codex/opendaisugi.rules``), and a test
holds the two equal. Regenerate it with::

    uv run python -m opendaisugi.codex_rules > clients/go/internal/install/assets/codex/opendaisugi.rules
"""

from __future__ import annotations

import json
from dataclasses import dataclass
from pathlib import Path
from typing import Union

from opendaisugi import owner_rule

FILE_NAME = "opendaisugi.rules"

# A pattern element: one literal word, or a tuple of alternatives.
Word = Union[str, tuple[str, ...]]

# The words owner_rule reads as the daisugi program.
DAISUGI_HEADS: tuple[str, ...] = ("daisugi", "daisugi-py", "opendaisugi")
PYTHON_HEADS: tuple[str, ...] = ("python", "python3")
DAISUGI_MODULES: tuple[str, ...] = ("opendaisugi", "opendaisugi.cli", "opendaisugi.cli_entry")


@dataclass(frozen=True)
class Rule:
    pattern: tuple[Word, ...]
    decision: str
    justification: str
    example: str


def _one(words: list[str]) -> Word:
    return words[0] if len(words) == 1 else tuple(sorted(words))


def _verb_rules() -> list[Rule]:
    groups = ((owner_rule.ENFORCEMENT_VERBS, owner_rule.REFUSAL),)
    out: list[Rule] = []
    for verbs, why in groups:
        # One rule per command: its subcommands as alternatives.
        by_cmd: dict[str, list[str]] = {}
        for v in verbs:
            by_cmd.setdefault(v[0], [])
            if len(v) > 1:
                by_cmd[v[0]].append(v[1])
        for cmd in sorted(by_cmd):
            subs = by_cmd[cmd]
            tail: tuple[Word, ...] = (cmd,) + ((_one(subs),) if subs else ())
            example = " ".join([cmd] + ([sorted(subs)[0]] if subs else []))
            just = f"{why} The warden denies it too."
            out.append(Rule((DAISUGI_HEADS, *tail), "forbidden", just, f"daisugi {example}"))
            out.append(
                Rule(
                    (PYTHON_HEADS, "-m", DAISUGI_MODULES, *tail),
                    "forbidden",
                    just,
                    f"python3 -m opendaisugi.cli {example}",
                )
            )
    return out


RULES: tuple[Rule, ...] = tuple(_verb_rules())


def _word(w: Word) -> str:
    if isinstance(w, tuple):
        return "[" + ", ".join(json.dumps(x) for x in w) + "]"
    return json.dumps(w)


HEADER = """\
# Written by `daisugi install` (the warden layer). Every install rewrites
# this file and `daisugi install --uninstall` removes it: put your own rules
# in another file in this folder.
#
# forbidden: the verbs that change how the warden enforces. The warden
#   denies them in every mode; Codex blocks them first.
# Everything else stays with the warden's PreToolUse hook, which allows or
# denies.
"""


def render() -> str:
    parts = [HEADER]
    for r in RULES:
        parts.append(
            "\nprefix_rule(\n"
            f"    pattern = [{', '.join(_word(w) for w in r.pattern)}],\n"
            f"    decision = {json.dumps(r.decision)},\n"
            f"    justification = {json.dumps(r.justification)},\n"
            f"    match = [{json.dumps(r.example)}],\n"
            ")\n"
        )
    return "".join(parts)


def rules_path(home: Path) -> Path:
    return home / ".codex" / "rules" / FILE_NAME


def write(home: Path) -> list[Path]:
    """Write the file when it is missing or differs. No backup: the file is
    daisugi's own, and its header says so."""
    path = rules_path(home)
    text = render()
    try:
        if path.read_text() == text:
            return []
    except (FileNotFoundError, NotADirectoryError):
        pass
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    return [path]


def remove(home: Path) -> list[Path]:
    path = rules_path(home)
    if not path.exists() and not path.is_symlink():
        return []
    path.unlink()
    try:
        path.parent.rmdir()  # only when nothing else is in rules/
    except OSError:
        pass
    return [path]


if __name__ == "__main__":
    import sys

    sys.stdout.write(render())
