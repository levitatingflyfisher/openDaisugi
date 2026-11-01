"""The warden's rule that no node of the delegation tree widens itself or
its children.

Any agent may start children inside its own envelope: trees of agents,
swarms that call swarms. The one invariant is no escalation. A child never
gets a tool, a key or a budget its parent lacks. ``daisugi tree run`` and
``tree spawn`` hold that themselves: each proves the child's envelope fits
inside the parent's (``tree.edge_ok``: the tools, the scope of each
permission, the deadline, the invariants) and that the child's budget fits
in what the parent has left (``tree._budget_reasons``), and the child gets
a key only through a descriptor its starter already holds. A proof that
fails refuses the child.

That proof checks the child against the parent the line names. So the
warden allows a ``tree run`` or ``tree spawn`` from an agent's shell when:

- every ``--parent`` names the caller's own session, the node whose
  envelope the warden checks this call against, so the child is proved
  against the caller and never against a wider ancestor;
- the line names no other tree: no ``--root`` or ``--data-dir``, and no
  ``unset``, ``env`` or assignment of ``HOME``, an ``XDG_`` variable, an
  ``OPENDAISUGI_`` variable or a ``DAISUGI_`` variable (each could point
  the proof at a ledger or warden root the agent wrote, or drop the fence
  sprig starts the child under).

The verbs that would widen a node with no proof stay denied, each with
what it would escalate: ``warden register``, ``warden init``, ``start``
and ``tree root`` register an envelope with no parent to fit inside;
``tree end`` reports a node's use, which sets what its parent gets back;
``tree answer`` allow starts a child that failed the proof; and
``agent-profiles bundle`` writes every provider key the operator's
profiles name.

A read of any of them passes (``--help``; ``tree check`` and ``tree
status``; ``agent-profiles list``), as the command table says
(``daisugi_verbs``). The line is read as ``owner_rule`` reads it.
"""

from __future__ import annotations

import re
from typing import Any

from opendaisugi.owner_rule import TREE_START_VERBS, runs_verb, verb_uses

REGISTER_REFUSAL = (
    "a child may not get tools its parent lacks: this registers an envelope with no "
    "edge proof. Start a child with daisugi tree run or tree spawn --parent "
    "<your session>, which proves it fits."
)
END_REFUSAL = (
    "a child may not get budget its parent lacks: tree end reports a node's use, which "
    "sets what its parent gets back. tree run ends the children it starts."
)
ANSWER_REFUSAL = (
    "a child may not get tools its parent lacks: allow starts a child that failed the "
    "edge proof. Only the operator answers an ask."
)
KEY_REFUSAL = (
    "a child may not get a key its parent lacks: agent-profiles bundle writes every provider key."
)
PARENT_REFUSAL = (
    "a child may not get tools its parent lacks: --parent must name your own session, "
    "so the edge proof checks the child against your envelope."
)
ELSEWHERE_REFUSAL = (
    "a child may not get tools its parent lacks: this points the tree at another data "
    "dir, warden root or fence (--root, --data-dir, unset, env, or a HOME, XDG_, "
    "OPENDAISUGI_ or DAISUGI_ variable)."
)
UNREAD_REFUSAL = (
    "a child may not get tools its parent lacks: the warden cannot read which parent "
    "this line names. Write it with plain words."
)

_REGISTER_VERBS = frozenset(
    {("warden", "register"), ("warden", "init"), ("start",), ("tree", "root")}
)
_DENY = (
    (_REGISTER_VERBS, REGISTER_REFUSAL),
    (frozenset({("tree", "end")}), END_REFUSAL),
    (frozenset({("tree", "answer")}), ANSWER_REFUSAL),
    (frozenset({("agent-profiles", "bundle")}), KEY_REFUSAL),
)

# A line that could point the tree somewhere else: an assignment of a
# variable that moves the data dir, the warden root or the fence, or a
# word that clears one.
_ELSEWHERE = re.compile(
    r"(^|[^A-Za-z0-9_])(HOME|XDG_[A-Z0-9_]*|OPENDAISUGI_[A-Z0-9_]*|DAISUGI_[A-Z0-9_]*)="
    r"|(^|[^A-Za-z0-9_-])(unset|env)($|[^A-Za-z0-9_-])"
)
_ELSEWHERE_OPTIONS = ("--root", "--data-dir")


def _option_values(args: list[str], flag: str) -> list[str] | None:
    """The values ``flag`` takes in ``args``, or None when one has none."""
    out: list[str] = []
    for i, a in enumerate(args):
        if a == flag:
            if i + 1 >= len(args):
                return None
            out.append(args[i + 1])
        elif a.startswith(flag + "="):
            out.append(a[len(flag) + 1 :])
    return out


def start_reason(command: str, session: str) -> str | None:
    """Why a line that starts a child is refused, or None when every child
    it starts has the caller's own session as its parent and the line
    points the tree nowhere else."""
    uses = verb_uses(command, TREE_START_VERBS)
    if uses is None:
        return UNREAD_REFUSAL
    if not uses:
        return None
    if _ELSEWHERE.search(command):
        return ELSEWHERE_REFUSAL
    for args in uses:
        if any(a == o or a.startswith(o + "=") for a in args for o in _ELSEWHERE_OPTIONS):
            return ELSEWHERE_REFUSAL
        parents = _option_values(args, "--parent")
        if not parents or session == "no-session" or any(p != session for p in parents):
            return PARENT_REFUSAL
    return None


def tree_reason(text: str, session: str) -> str | None:
    """Why ``text`` is refused as a widening of the tree, or None."""
    for verbs, reason in _DENY:
        if runs_verb(text, verbs):
            return reason
    return start_reason(text, session)


def names_tree_write(text: str) -> bool:
    """True when ``text`` runs a verb that widens a node with no proof."""
    return any(runs_verb(text, verbs) for verbs, _ in _DENY)


def tree_write_reason(payload: dict[str, Any], record: dict[str, Any] | None) -> str | None:
    """The refusal for a shell call that would widen the tree, or None. Any
    error refuses, so a broken check denies."""
    from opendaisugi.hook import _safe_session_id

    try:
        if record is None or record.get("step_type") != "shell":
            return None
        command = record.get("command")
        if not isinstance(command, str):
            return None
        return tree_reason(command, _safe_session_id(payload.get("session_id")))
    except Exception:  # noqa: BLE001 - fail closed
        return REGISTER_REFUSAL
