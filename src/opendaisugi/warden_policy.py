"""The warden's policy: the rules a person can read, change or drop.

The warden's core is a mechanism: the allow, ask and deny contract, the
envelope check, the hook points, fail-closed handling, and the invariants
that stop the guarded agent from disarming or rewriting its own warden
(``warden._decide`` runs those first, and no layer here can lift one).
Every other standing rule is policy. It is written as data, in layers, and
each rule picks one of the matchers the core provides by name. The clever
parsing stays in tested core code; which rules run is the person's choice.

The layers, in the order they are read:

- **default**: ``<warden root>/policy/default.json``. ``daisugi install``
  writes the shipped copy there (``install_assets/warden/default-policy.json``)
  on every install. When the file is missing, the shipped copy is read.
- **user**: ``<warden root>/policy/user.json``, the person's own pack. A rule
  with the id of a default rule replaces it in place; a new id is added after
  the default rules; ``drop`` names default rules to leave out.
- **project**: ``<workspace>/.daisugi/warden-policy.json``, where the
  workspace is the harness's project directory while the call's cwd is
  inside it. The agent can write this file, so it may only narrow: a rule
  must deny or ask, its id must be new, and it may not drop a rule. A file
  that tries more is not read as policy at all: it counts as strict.

The first two live in warden state, which only the operator writes (an
invariant). ``warden_policy_layers`` in config.yaml names the layers that
load; it is guarded like ``warden_mode`` (daisugi's own config is an
invariant). When the key is missing, or config.yaml cannot be read, all
three load.

A layer that is present but cannot be read (not JSON, too large, not this
schema, or a project layer that widens) counts as present and strict: the
warden denies every call, with the reason, until the operator fixes it.

Every audit line names the layers loaded (``layers``).
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable

POLICY_DIR = "policy"
DEFAULT_FILE = "default.json"
USER_FILE = "user.json"
PROJECT_FILE = ".daisugi/warden-policy.json"
LAYERS_KEY = "warden_policy_layers"
LAYER_NAMES = ("default", "user", "project")
SHIPPED = Path(__file__).resolve().parent / "install_assets" / "warden" / "default-policy.json"
# A policy file larger than this is not read: it counts as strict.
MAX_POLICY_BYTES = 256 * 1024
DECISIONS = ("deny", "ask")
_ID = re.compile(r"[a-z0-9][a-z0-9-]{0,63}")
_TOP_KEYS = frozenset({"version", "name", "description", "rules", "drop"})
_RULE_KEYS = frozenset({"id", "match", "args", "decision", "reason"})
_MAX_REASON = 500


@dataclass(frozen=True)
class Rule:
    id: str
    match: str
    decision: str
    reason: str
    layer: str


@dataclass
class Policy:
    """The rules in force for one call, the layers they came from (for the
    audit line), and why any layer is strict."""

    rules: list[Rule] = field(default_factory=list)
    layers: list[str] = field(default_factory=list)
    strict: list[str] = field(default_factory=list)


class PolicyError(Exception):
    """A layer that cannot be read as policy. The message is one of a few
    fixed words, so every port says the same."""


# --- the matchers ---------------------------------------------------------
#
# Each takes (payload, judged record, warden root) and answers True when the
# call is one the rule is about. Each counts any error as a hit, as the rule
# modules do. ``refine`` adds a rule's hint to the reason a person wrote.


def _private_chat(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> bool:
    from opendaisugi.pane_rule import chat_wire_hit

    return chat_wire_hit(payload, record)


def _floor_config(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> bool:
    from opendaisugi.floor_config import floor_config_hit

    return floor_config_hit(payload, record)


def _shell_start(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.floor_config import shell_start_hit

    return shell_start_hit(payload, record)


def _search_root(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.search_rule import search_above_secret_hit

    return search_above_secret_hit(payload, record)


def _rank_vote(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.rank_rule import rank_record_hit

    return rank_record_hit(payload, record)


def _task_label(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.owner_rule import label_hit

    return label_hit(payload, record)


def _pack_verbs(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.owner_rule import pack_hit

    return pack_hit(payload, record)


def _secret_path(payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None) -> bool:
    from opendaisugi.secret_rule import secret_file_hit

    return secret_file_hit(payload, record)


def _warden_folder_read(
    payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> bool:
    from opendaisugi.warden_state_rule import warden_read_hit

    return warden_read_hit(payload, record, root)


def _floor_hint(reason: str, payload: dict[str, Any], record: dict[str, Any] | None) -> str:
    from opendaisugi.floor_config import floor_refusal

    return floor_refusal(payload, record, reason)


def _search_hint(reason: str, payload: dict[str, Any], record: dict[str, Any] | None) -> str:
    from opendaisugi.search_rule import search_refusal

    return search_refusal(payload, record, reason)


Hit = Callable[[dict[str, Any], "dict[str, Any] | None", "Path | None"], bool]
Refine = Callable[[str, dict[str, Any], "dict[str, Any] | None"], str]

# The named matchers, in the order the rules ran before they were policy.
MATCHERS: dict[str, tuple[Hit, Refine | None]] = {
    "private_chat": (_private_chat, None),
    "floor_config": (_floor_config, _floor_hint),
    "shell_start_files": (_shell_start, None),
    "search_root_above": (_search_root, _search_hint),
    "rank_vote": (_rank_vote, None),
    "task_label": (_task_label, None),
    "pack_verbs": (_pack_verbs, None),
    "secret_path": (_secret_path, None),
    "warden_folder_read": (_warden_folder_read, None),
}


def first_hit(
    policy: Policy, payload: dict[str, Any], record: dict[str, Any] | None, root: Path | None
) -> tuple[Rule, str] | None:
    """The first rule in force that the call meets, with its reason (and the
    matcher's hint), or None."""
    for rule in policy.rules:
        hit, refine = MATCHERS[rule.match]
        if hit(payload, record, root):
            reason = refine(rule.reason, payload, record) if refine else rule.reason
            return rule, reason
    return None


# --- reading the layers ---------------------------------------------------


def _read_text(path: Path) -> str | None:
    """The file's text, or None when it does not exist. Raises PolicyError
    when it exists but cannot be read."""
    try:
        with open(path, "rb") as f:
            data = f.read(MAX_POLICY_BYTES + 1)
    except FileNotFoundError:
        return None
    except NotADirectoryError:
        return None
    except OSError as exc:
        raise PolicyError("it cannot be read") from exc
    if len(data) > MAX_POLICY_BYTES:
        raise PolicyError(f"it is larger than {MAX_POLICY_BYTES} bytes")
    try:
        return data.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise PolicyError("it is not JSON") from exc


def parse_layer(text: str, layer: str) -> tuple[list[Rule], list[str]]:
    """One layer's rules and drops. Raises PolicyError when the text is not
    this schema. The project layer may only narrow (the check is here, so
    every layer is read through it): no drop, and every rule denies or asks."""
    try:
        doc = json.loads(text)
    except ValueError as exc:
        raise PolicyError("it is not JSON") from exc
    version = doc.get("version") if isinstance(doc, dict) else None
    if (
        not isinstance(doc, dict)
        or not set(doc) <= _TOP_KEYS
        or type(version) is not int
        or version != 1
    ):
        raise PolicyError("it does not follow the policy schema")
    rules_raw = doc.get("rules", [])
    drop = doc.get("drop", [])
    if not isinstance(rules_raw, list) or not isinstance(drop, list):
        raise PolicyError("it does not follow the policy schema")
    if not all(isinstance(d, str) for d in drop):
        raise PolicyError("it does not follow the policy schema")
    if drop and layer != "user":
        raise PolicyError("only the user layer may drop a rule")
    rules: list[Rule] = []
    seen: set[str] = set()
    for r in rules_raw:
        if not isinstance(r, dict) or not set(r) <= _RULE_KEYS:
            raise PolicyError("it does not follow the policy schema")
        rid, match, decision, reason = (
            r.get("id"),
            r.get("match"),
            r.get("decision"),
            r.get("reason"),
        )
        args = r.get("args", {})
        if not isinstance(rid, str) or not _ID.fullmatch(rid) or rid in seen:
            raise PolicyError("it does not follow the policy schema")
        if not isinstance(match, str) or match not in MATCHERS:
            raise PolicyError("it names a matcher the warden does not have")
        if args != {}:
            raise PolicyError("it gives a matcher arguments it does not take")
        if decision not in DECISIONS:
            raise PolicyError("a rule may only deny or ask")
        if not isinstance(reason, str) or not reason.strip() or len(reason) > _MAX_REASON:
            raise PolicyError("it does not follow the policy schema")
        seen.add(rid)
        rules.append(Rule(rid, match, decision, reason, layer))
    return rules, list(drop)


def _layer_setting(root: Path) -> list[str] | str:
    """The layers config.yaml names, or a reason the setting is strict.
    A missing key, or a config.yaml that cannot be read, names all three."""
    path = root.parent / "config.yaml"
    try:
        import yaml

        if not path.exists():
            return list(LAYER_NAMES)
        raw = yaml.safe_load(path.read_text())
    except Exception:  # noqa: BLE001 - the config falls back, as warden_mode does
        return list(LAYER_NAMES)
    if not isinstance(raw, dict) or LAYERS_KEY not in raw:
        return list(LAYER_NAMES)
    value = raw[LAYERS_KEY]
    if (
        not isinstance(value, list)
        or not all(isinstance(v, str) and v in LAYER_NAMES for v in value)
        or len(set(value)) != len(value)
    ):
        return f"config.yaml's {LAYERS_KEY} is not a list of default, user and project"
    return [n for n in LAYER_NAMES if n in value]


def strict_reason(layer: str, path: str, why: str) -> str:
    return (
        f"the warden cannot read its {layer} policy at {path} ({why}), so it denies "
        "every call until the operator fixes or removes it."
    )


def load_policy(root: Path, project_base: str | None) -> Policy:
    """The rules in force for one call: the layers config.yaml names, each
    read through parse_layer, merged in order."""
    pol = Policy()
    setting = _layer_setting(root)
    if isinstance(setting, str):
        pol.layers.append("config:strict")
        pol.strict.append(
            f"{setting}, so the warden denies every call until the operator fixes it."
        )
        return pol
    policy_dir = root / POLICY_DIR
    if "default" in setting:
        path = policy_dir / DEFAULT_FILE
        source = "default"
        try:
            text = _read_text(path)
            if text is None:
                path, source = SHIPPED, "default:shipped"
                text = _read_text(SHIPPED)
                if text is None:
                    raise PolicyError("it cannot be read")
            rules, _ = parse_layer(text, "default")
            pol.rules.extend(rules)
            pol.layers.append(source)
        except PolicyError as exc:
            pol.layers.append("default:strict")
            pol.strict.append(strict_reason("default", str(path), str(exc)))
    if "user" in setting:
        path = policy_dir / USER_FILE
        try:
            text = _read_text(path)
            if text is not None:
                rules, drop = parse_layer(text, "user")
                pol.rules = [r for r in pol.rules if r.id not in set(drop)]
                index = {r.id: i for i, r in enumerate(pol.rules)}
                for r in rules:
                    if r.id in index:
                        pol.rules[index[r.id]] = r
                    else:
                        index[r.id] = len(pol.rules)
                        pol.rules.append(r)
                pol.layers.append("user")
        except PolicyError as exc:
            pol.layers.append("user:strict")
            pol.strict.append(strict_reason("user", str(path), str(exc)))
    if "project" in setting and project_base:
        path = Path(project_base) / PROJECT_FILE
        try:
            text = _read_text(path)
            if text is not None:
                rules, _ = parse_layer(text, "project")
                lower = {r.id for r in pol.rules}
                if any(r.id in lower for r in rules):
                    raise PolicyError("a project layer may only add rules, never change one")
                pol.rules.extend(rules)
                pol.layers.append("project")
        except PolicyError as exc:
            pol.layers.append("project:strict")
            pol.strict.append(strict_reason("project", str(path), str(exc)))
    return pol


def project_base(payload: dict[str, Any]) -> str | None:
    """The workspace a project layer is read from: the harness's project
    directory while the call's cwd is inside it."""
    from opendaisugi.effects import workspace_root

    ws = workspace_root(payload.get("cwd"), os.environ.get("CLAUDE_PROJECT_DIR"))
    return ws.base if ws is not None else None


def shipped_text() -> str:
    return SHIPPED.read_text()
