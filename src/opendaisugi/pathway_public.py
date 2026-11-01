"""The public view of a pathway: what a remote model or an export may see.

Traces hold the owner's prompts as their tasks, and the model writes a
pathway's description from them. Prompt text may stay in the local journal
and be shown to the local model; it never reaches a remote model or leaves
in an export (board ruling, 14 Nov 2026).

The view is an allow-list (the security review, 14 Nov 2026): it keeps what is
named here and drops everything else, so a field added later is dropped
too. Per step: its id, type and dependencies, and

- shell: the program's name, never its arguments;
- file_read, file_write: the folder, ending in "/", with the home
  written ``~``; no content;
- network: the scheme and host; no path, query or headers;
- mcp: the server and the tool; no arguments;
- a robot step: its numbers.

Any other step type (task, vla, skill, agentic: the free-text ones) is
refused, whatever the plan says its source was. The description is written
from the step types. The envelope keeps its permissions, with the home
written ``~`` and no argument rules, and nothing else of its text. Pathway
parameters (the values the cluster saw) are dropped. Every id must be a
plain id.
"""

from __future__ import annotations

import posixpath
import re
from collections.abc import Callable
from typing import Any
from urllib.parse import urlsplit

from opendaisugi.models import ActionPlan, Envelope, Permission
from opendaisugi.pathway import CompiledPathway


class NotPublicError(ValueError):
    """A pathway that cannot be made safe to show or to leave the box."""


_ID = re.compile(r"[A-Za-z0-9._:-]{1,128}")
_NAME = re.compile(r"[A-Za-z0-9._+-]{1,128}")
_MODEL_NAME = re.compile(r"[A-Za-z0-9._/:+-]{0,128}")

# The step fields kept beyond id, type and depends_on, per allowed type.
# Each kept text field is rewritten below; the robot fields are numbers.
_STEP_FIELDS: dict[str, tuple[str, ...]] = {
    "shell": ("command",),
    "file_read": ("path",),
    "file_write": ("path",),
    "network": ("url", "method"),
    "mcp": ("server", "tool"),
    "joint_move": ("joint_targets", "duration_s", "velocity_scale"),
    "cartesian_move": ("target_position", "target_orientation", "duration_s", "velocity_scale"),
    "gripper": ("action", "hold_s"),
    "sim_reset": ("seed",),
}

# The permission fields kept; every other one takes its default.
_PERMISSION_FIELDS = (
    "file_read",
    "file_write",
    "network",
    "network_hosts",
    "shell",
    "shell_allowlist",
    "shell_allow_decomposition",
    "mcp_allowlist",
    "custom_step_allowlist",
    "max_execution_time_s",
    "max_output_size_mb",
)


def public_description(plan: ActionPlan) -> str:
    """The description of a plan from its step types only: how many steps,
    then each type and its count, in order of first use."""
    counts: dict[str, int] = {}
    for s in plan.steps:
        counts[s.type] = counts.get(s.type, 0) + 1
    n = len(plan.steps)
    noun = "step" if n == 1 else "steps"
    if not counts:
        return f"A pathway of {n} {noun}."
    return f"A pathway of {n} {noun}: " + ", ".join(f"{t} {c}" for t, c in counts.items()) + "."


def _home() -> str:
    """The home the view writes as ``~``: the password database's, never
    $HOME (security distill-pointers Medium), so a changed HOME cannot put the
    real home path into an export. "" when there is none."""
    from opendaisugi.userhome import user_home

    return user_home() or ""


def _tilde(path: str, home: str) -> str:
    if home and home != "/" and (path == home or path.startswith(home + "/")):
        return "~" + path[len(home) :]
    return path


def _folder(path: str, home: str) -> str:
    """The folder of a file path, ending in "/": a path that already ends
    in "/" is a folder and stays, so the view of a view is the same."""
    if path.endswith("/"):
        d = posixpath.normpath(path)
    else:
        d = posixpath.dirname(posixpath.normpath(path)) if path else ""
    d = _tilde(d or ".", home)
    return d if d.endswith("/") else d + "/"


def _origin(url: str) -> str:
    try:
        u = urlsplit(url)
        port = u.port
    except ValueError:
        return ""
    if u.scheme not in ("http", "https") or not u.hostname:
        return ""
    return f"{u.scheme}://{u.hostname.lower()}{f':{port}' if port else ''}/"


def _program(command: str) -> str:
    from opendaisugi.verify import _extract_shell_head

    head = _extract_shell_head(command.strip())
    name = posixpath.basename(head) if head else ""
    return name if _NAME.fullmatch(name) else ""


def _refuse(what: str) -> NotPublicError:
    return NotPublicError(f"{what}; a pathway with it is not shown or exported")


def _public_step(step: Any, home: str) -> dict[str, Any]:
    kind = step.type
    if kind not in _STEP_FIELDS:
        raise _refuse(f"step {step.id} ({kind}) is not a step the public view keeps")
    if not _ID.fullmatch(step.id) or not all(_ID.fullmatch(d) for d in step.depends_on):
        raise _refuse(f"step {step.id!r} has an id that is not a plain id")
    out: dict[str, Any] = {"id": step.id, "type": kind, "depends_on": list(step.depends_on)}
    for field in _STEP_FIELDS[kind]:
        out[field] = getattr(step, field)
    if kind == "shell":
        out["command"] = _program(step.command)
        if not out["command"]:
            raise _refuse(f"step {step.id} (shell) names no program")
    elif kind in ("file_read", "file_write"):
        out["path"] = _folder(step.path, home)
        if kind == "file_write":
            out["content"] = ""
    elif kind == "network":
        out["url"] = _origin(step.url)
    elif kind == "mcp":
        if not (_NAME.fullmatch(step.server) and _NAME.fullmatch(step.tool)):
            raise _refuse(f"step {step.id} (mcp) has a server or tool that is not a plain name")
    return out


def _public_permissions(perm: Permission, home: str) -> dict[str, Any]:
    out: dict[str, Any] = {f: getattr(perm, f) for f in _PERMISSION_FIELDS}
    out["file_read"] = [_tilde(g, home) for g in perm.file_read]
    out["file_write"] = [_tilde(g, home) for g in perm.file_write]
    out["shell_allowlist"] = [posixpath.basename(h) for h in perm.shell_allowlist]
    return out


def _public(
    pathway: CompiledPathway, vec: list[float], embedding_model: str, home: str | None = None
) -> CompiledPathway:
    """The view. ``home`` is the home written as ``~`` (a case script passes
    its synthetic one); None is the password database's."""
    home = _home() if home is None else (posixpath.normpath(home) if home.startswith("/") else "")
    plan = pathway.plan_template
    for s in plan.steps:
        if s.type not in _STEP_FIELDS:
            raise _refuse(f"step {s.id} ({s.type}) is not a step the public view keeps")
    for what, val in (
        ("pathway", pathway.id),
        ("plan", plan.id),
        ("envelope", pathway.envelope.id),
    ):
        if not _ID.fullmatch(val):
            raise _refuse(f"the {what} id is not a plain id")
    desc = public_description(plan)
    steps = [_public_step(s, home) for s in plan.steps]
    env = pathway.envelope
    envelope = Envelope.model_validate(
        {
            "id": env.id,
            "generated_by": "public",
            "task": desc,
            "permissions": _public_permissions(env.permissions, home),
            "tightening_only": env.tightening_only,
            "stakes": env.stakes,
            "shell_interpreter_policy": env.shell_interpreter_policy,
        }
    )
    template = ActionPlan.model_validate(
        {"id": plan.id, "source": "public", "task": desc, "steps": steps}
    )
    return CompiledPathway.model_validate(
        {
            "id": pathway.id,
            "task_description": desc,
            "task_embedding": vec,
            "embedding_model": embedding_model if _MODEL_NAME.fullmatch(embedding_model) else "",
            "embedding_model_version": pathway.embedding_model_version
            if _MODEL_NAME.fullmatch(pathway.embedding_model_version)
            else "",
            "envelope": envelope,
            "plan_template": template,
            "source_trace_ids": [t for t in pathway.source_trace_ids if _ID.fullmatch(t)],
            "version": pathway.version,
            "hit_count": pathway.hit_count,
            "distilled_at": pathway.distilled_at,
            "last_activation_at": pathway.last_activation_at,
            "failure_count": pathway.failure_count,
            "activation_count": pathway.activation_count,
            "structure_signature": None,
            "parameters": [],
            # A bool, not text: the view keeps the fenced-origin mark, so a
            # marked pathway stays marked wherever its view goes.
            "fenced_only": pathway.fenced_only is True,
        }
    )


def public_copy(
    pathway: CompiledPathway,
    *,
    embed: Callable[[str], list[float]],
    embedding_model: str,
    home: str | None = None,
) -> CompiledPathway:
    """The copy of ``pathway`` that may leave the box: the public view, with
    the description embedded by the active matcher (``embed``, named
    ``embedding_model``). Raises NotPublicError when the view refuses the
    pathway or the description cannot be embedded."""
    _public(pathway, [], embedding_model, home)  # refuses before any embedding
    desc = public_description(pathway.plan_template)
    try:
        vec = [float(x) for x in embed(desc)]
    except Exception as exc:
        raise NotPublicError(f"cannot embed the public description: {exc}") from exc
    if not vec:
        raise NotPublicError("cannot embed the public description: the embedder returned nothing")
    return _public(pathway, vec, embedding_model, home)


def public_view(pathway: CompiledPathway, *, home: str | None = None) -> CompiledPathway | None:
    """The pathway as a remote model may see it: the public texts and no
    embedding. None when the view refuses it: such a pathway is not shown at
    all. What an MCP tool returns goes to the calling agent's model, so the
    tools show this view."""
    try:
        return _public(pathway, [], pathway.embedding_model, home)
    except NotPublicError:
        return None


def is_public(pathway: CompiledPathway) -> bool:
    """Whether ``pathway`` is its own public view."""
    try:
        require_public(pathway)
    except NotPublicError:
        return False
    return True


def require_public(pathway: CompiledPathway) -> None:
    """Raise NotPublicError unless ``pathway`` is its own public view, its
    embedding aside. Every publish calls it, so nothing else reaches a
    bundle: the check and the view are one list."""
    view = _public(pathway, list(pathway.task_embedding), pathway.embedding_model)
    if view.model_dump() != pathway.model_dump():
        raise NotPublicError(
            f"pathway {pathway.id} is not its public copy: export it with "
            "`daisugi registry publish` or `daisugi pathways export`, which write one"
        )


def active_public_copy(pathway: CompiledPathway) -> CompiledPathway:
    """public_copy with the active matcher: its embedder and its name."""
    from opendaisugi._search import _get_model, active_model_name

    def embed(text: str) -> list[float]:
        return list(_get_model().encode([text], convert_to_numpy=True)[0])

    try:
        name = active_model_name()
    except Exception as exc:
        raise NotPublicError(f"cannot embed the public description: {exc}") from exc
    return public_copy(pathway, embed=embed, embedding_model=name)
