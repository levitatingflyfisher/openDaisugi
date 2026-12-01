"""Reuse a stored pathway by its id, without showing it (recall by id).

What an MCP tool returns goes to the calling agent's model, which is
remote. So ``recall`` and ``find_pathway`` answer with a handle: the
pathway's id, the similarity, its tier, and its step types. The agent passes
the id to ``run_plan``; the server loads the pathway's local body (the
commands as captured), re-verifies it against the caller's envelope and runs
it under the supervisor. The template never leaves this box.

The answer of a run by id gives, per step, its id, type, verdict and
evidence hash. It gives no output for a shell, network or MCP step, or any
other step, with one exception: a file_read
step that succeeded in a live run, whose file lies inside the caller's
workspace, returns the file's text, clipped to ``OUTPUT_CLIP_BYTES``. The
caller's workspace is the server's working folder (the harness starts the
server in its project); a working folder that is ``/``, the home, or above
the home is no workspace, nor is any folder when the password database
gives no home, nor one inside or above a data folder the warden guards,
and then no output goes back. A file the warden would refuse
to Read as a secret (``.env``, a key file) never returns its text, however
its path is spelled or linked (security recall-by-id review).

A typed pathway binds its parameters only with a model whose requests stay
local (model_locality), with the caller's task text. Otherwise it runs
frozen, or is refused when frozen does not verify. Every refusal is a miss
with a reason, never a partial run.
"""

from __future__ import annotations

import os
from typing import Any

from opendaisugi.model_locality import model_is_local
from opendaisugi.models import ActionPlan, Envelope
from opendaisugi.pathway import CompiledPathway, PathwayMatch
from opendaisugi.pathway_local import local_pathway
from opendaisugi.pathway_public import _ID, public_description, public_view
from opendaisugi.router_recall import _failure_reason
from opendaisugi.verify import verify

# The most of a file_read's output a run by id returns, in UTF-8 bytes.
OUTPUT_CLIP_BYTES = 4096

NOT_AN_ID = "not a pathway id"
UNKNOWN_ID = "no pathway with this id in this data folder"
NO_BODY = "the pathway has no local body on this box"
NOT_PUBLIC = "the pathway holds text written for its task"
FENCED_ONLY = "the pathway is fenced_only and requires a fenced caller"


def _miss(reason: str) -> dict[str, Any]:
    """A miss names nothing of the pathway: not its id, not its similarity."""
    return {
        "hit": False,
        "reason": reason,
        "pathway_id": None,
        "similarity": None,
        "tier": None,
        "description": None,
        "step_types": None,
    }


def _tier(body: CompiledPathway) -> str:
    return "typed" if body.parameters else "frozen"


def _hit(body: CompiledPathway, similarity: float) -> dict[str, Any]:
    return {
        "hit": True,
        "reason": None,
        "pathway_id": body.id,
        "similarity": similarity,
        "tier": _tier(body),
        "description": public_description(body.plan_template),
        "step_types": [s.type for s in body.plan_template.steps],
    }


def runnable_body(
    store: Any, pathway_id: Any, *, fenced_caller: bool = False
) -> tuple[CompiledPathway | None, str | None]:
    """The local body of the pathway ``pathway_id`` in ``store``, or why
    there is none to run. An id is looked up only in this store, so an id
    from another data folder is unknown here."""
    if not isinstance(pathway_id, str) or not _ID.fullmatch(pathway_id):
        return None, NOT_AN_ID
    try:
        row = store.get(pathway_id)
    except AttributeError:  # a store with no rows of its own (a test's stub)
        row = None
    if row is None:
        return None, UNKNOWN_ID
    body = local_pathway(store, pathway_id)
    if body is None or body.id != pathway_id:
        return None, NO_BODY
    if body.fenced_only and not fenced_caller:
        return None, FENCED_ONLY
    if public_view(body) is None:
        return None, NOT_PUBLIC
    return body, None


def find_handle(
    store: Any, match: PathwayMatch | None, *, fenced_caller: bool = False
) -> dict[str, Any]:
    """The handle for a match: a hit only when the pathway has a runnable
    local body the public view keeps."""
    if match is None:
        return _miss("no matching pathway")
    if public_view(match.pathway) is None:
        return _miss(NOT_PUBLIC)
    body, why = runnable_body(store, match.pathway.id, fenced_caller=fenced_caller)
    if body is None:
        return _miss(why or NO_BODY)
    return _hit(body, match.similarity)


def recall_handle(
    store: Any,
    match: PathwayMatch | None,
    envelope: Envelope,
    *,
    z3_timeout_ms: int,
    fenced_caller: bool = False,
) -> dict[str, Any]:
    """find_handle, then the body as stored re-verified against the
    caller's envelope: a hit means run_plan by id will run it."""
    out = find_handle(store, match, fenced_caller=fenced_caller)
    if not out["hit"]:
        return {**out, "provenance": None}
    body, _ = runnable_body(store, out["pathway_id"], fenced_caller=fenced_caller)
    assert body is not None and match is not None
    result = verify(body.plan_template, envelope, z3_timeout_ms=z3_timeout_ms)
    if not result.ok:
        return {**_miss(_failure_reason(result)), "provenance": None}
    out["provenance"] = {
        "pathway_id": body.id,
        "similarity": match.similarity,
        "tier": _tier(body),
        "source_trace_count": len(body.source_trace_ids),
        "distilled_at": body.distilled_at,
        "hit_count": match.pathway.hit_count,
    }
    return out


async def plan_for(
    body: CompiledPathway,
    envelope: Envelope,
    *,
    task: str,
    model: str,
    data_dir: Any,
    z3_timeout_ms: int,
) -> tuple[ActionPlan | None, bool, str | None]:
    """The plan a run by id runs: (plan, bound, why not). A typed body is
    bound by ``model`` for ``task`` only when the model is local; the plan
    must then verify against the caller's envelope."""
    bound = bool(body.parameters) and bool(task) and model_is_local(model, data_dir=data_dir)
    if bound:
        from opendaisugi import pathway_bind

        plan = await pathway_bind.bind_parameters(
            body, task, envelope=envelope, model=model, z3_timeout_ms=z3_timeout_ms
        )
    else:
        plan = body.plan_template.model_copy(deep=True)
    result = verify(plan, envelope, z3_timeout_ms=z3_timeout_ms)
    if not result.ok:
        return None, bound, _failure_reason(result)
    return plan, bound, None


def workspace() -> str | None:
    """The caller's workspace: the server's working folder, resolved. None
    when it is ``/``, the home, or a folder above the home."""
    from opendaisugi.userhome import user_home

    try:
        cwd = os.path.realpath(os.getcwd())
    except OSError:
        return None
    if cwd == "/":
        return None
    home = user_home()
    if not home:
        return None  # no home to test against: no workspace (security review Low 1)
    home = os.path.realpath(home)
    if home == cwd or home.startswith(cwd.rstrip("/") + "/"):
        return None
    # The warden guards its data folders against a Read (wardenReadHit), so
    # a working folder inside one, or above one, is no workspace either
    # (security review Low 2 on recall-by-id).
    from opendaisugi.datahome import guarded_data_dirs

    for d in guarded_data_dirs(home=home):
        g = os.path.realpath(d)
        if g == cwd or g.startswith(cwd.rstrip("/") + "/") or cwd.startswith(g + "/"):
            return None
    return cwd


def _inside(path: str, ws: str) -> bool:
    try:
        real = os.path.realpath(path)
    except (OSError, ValueError):
        return False
    return real == ws or real.startswith(ws + "/")


def names_secret_file(path: str, ws: str) -> bool:
    """Whether ``path`` names a secret file by the rule the warden applies
    to a Read: as typed, normalized and resolved from ``ws`` (security review Medium
    on recall-by-id). Run by id never returns such a file's text."""
    from opendaisugi.pane_rule import path_names_secret
    from opendaisugi.secret_rule import names_secret

    try:
        real = os.path.realpath(os.path.join(ws, path))
    except (OSError, ValueError):
        return True
    return names_secret(path) or names_secret(real) or path_names_secret(path, ws)


def clip(text: str) -> tuple[str, bool]:
    """``text`` cut to OUTPUT_CLIP_BYTES of UTF-8, never inside a character."""
    raw = text.encode("utf-8", errors="replace")
    if len(raw) <= OUTPUT_CLIP_BYTES:
        return text, False
    return raw[:OUTPUT_CLIP_BYTES].decode("utf-8", errors="ignore"), True


def refused(pathway_id: Any, reason: str) -> dict[str, Any]:
    return {
        "pathway_id": pathway_id
        if isinstance(pathway_id, str) and _ID.fullmatch(pathway_id)
        else None,
        "run_id": None,
        "status": "refused",
        "reason": reason,
        "integrity_passed": False,
        "failed_step_id": None,
        "failed_step_type": None,
        "tier": None,
        "bound": False,
        "output_clip_bytes": OUTPUT_CLIP_BYTES,
        "steps": [],
    }


def answer(
    body: CompiledPathway,
    plan: ActionPlan,
    session: Any,
    receipts: list[Any],
    *,
    bound: bool,
    dry_run: bool,
) -> dict[str, Any]:
    """What the caller learns of a run by id."""
    types = {s.id: s.type for s in plan.steps}
    paths = {s.id: getattr(s, "path", None) for s in plan.steps}
    by_step = {r.step_id: r for r in receipts}
    ws = None if dry_run else workspace()
    steps = []
    for o in session.steps:
        r = by_step.get(o.step_id)
        output, clipped = None, False
        path = paths.get(o.step_id)
        if (
            ws is not None
            and types.get(o.step_id) == "file_read"
            and o.status == "succeeded"
            and isinstance(path, str)
            and _inside(path, ws)
            and not names_secret_file(path, ws)
        ):
            output, clipped = clip(o.stdout)
        steps.append(
            {
                "id": o.step_id,
                "type": types.get(o.step_id),
                "verdict": o.status,
                "verify_result": r.verify_result if r is not None else None,
                "evidence_hash": r.evidence_hash if r is not None else None,
                "output": output,
                "output_clipped": clipped,
            }
        )
    failed = session.failed_step_id
    return {
        "pathway_id": body.id,
        "run_id": session.id,
        "status": session.status.value,
        "reason": None,
        "integrity_passed": session.integrity_passed,
        "failed_step_id": failed,
        "failed_step_type": types.get(failed) if failed is not None else None,
        "tier": _tier(body),
        "bound": bound,
        "output_clip_bytes": OUTPUT_CLIP_BYTES,
        "steps": steps,
    }


__all__ = [
    "OUTPUT_CLIP_BYTES",
    "answer",
    "clip",
    "names_secret_file",
    "find_handle",
    "plan_for",
    "recall_handle",
    "refused",
    "runnable_body",
    "workspace",
]
