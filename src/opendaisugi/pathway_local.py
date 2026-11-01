"""The local half of a pathway (security round 3, answer c).

The pathway store's rows hold each pathway's public view only: every
reader of ``pathways.db`` (find, list, export, the registry, the garden, the
MCP tools) is then safe by construction. A pathway's full body, its
runnable template with the commands as captured, its real envelope and its
parameters with their observed values, lives beside it in
``pathways_local.db``. That file is never exported, bundled, published or
shown, and is read only through ``local_pathway``, by what runs on this
box: run_plan by id, ``orchestrate`` and ``envelope_for``.

Neither half holds a prompt: tasks are pointers in the journal, and both
halves carry the step-type description as their task text.
"""

from __future__ import annotations

import json
import logging
import os
import sqlite3
from pathlib import Path

from opendaisugi.pathway import CompiledPathway
from opendaisugi.pathway_public import NotPublicError, _public, public_description

LOCAL_DB_NAME = "pathways_local.db"

_log = logging.getLogger("opendaisugi.pathway_local")


class LocalPathways:
    """The local-only table: one full pathway body per id."""

    def __init__(self, db_path: str | Path) -> None:
        self._path = Path(db_path)
        if str(db_path) != ":memory:":
            from opendaisugi.datahome import make_private_dirs

            make_private_dirs(self._path.parent)
            # The commands as captured: readable by this user only.
            os.close(os.open(self._path, os.O_CREAT | os.O_WRONLY, 0o600))
            os.chmod(self._path, 0o600)
        with self._connect() as con:
            con.execute(
                "CREATE TABLE IF NOT EXISTS pathway_local (id TEXT PRIMARY KEY, body TEXT NOT NULL)"
            )

    def _connect(self) -> sqlite3.Connection:
        return sqlite3.connect(self._path)

    def put(self, pathway: CompiledPathway) -> None:
        with self._connect() as con:
            con.execute(
                "INSERT OR REPLACE INTO pathway_local (id, body) VALUES (?, ?)",
                (pathway.id, pathway.model_dump_json()),
            )

    def get(self, pathway_id: str) -> CompiledPathway | None:
        with self._connect() as con:
            row = con.execute(
                "SELECT body FROM pathway_local WHERE id = ?", (pathway_id,)
            ).fetchone()
        if row is None:
            return None
        return CompiledPathway.model_validate(json.loads(row[0]))

    def delete(self, pathway_id: str) -> None:
        with self._connect() as con:
            con.execute("DELETE FROM pathway_local WHERE id = ?", (pathway_id,))


def local_store_for(store) -> LocalPathways | None:
    """The local table beside a pathway store, or None for an in-memory one."""
    path = getattr(store, "_db_path", None)
    if path is None or str(path) == ":memory:":
        return None
    return LocalPathways(Path(path).with_name(LOCAL_DB_NAME))


def _without_task_text(pathway: CompiledPathway) -> CompiledPathway:
    desc = public_description(pathway.plan_template)
    env = pathway.envelope.model_copy(
        update={"task": desc, "summary": None, "cache_key": None}, deep=True
    )
    plan = pathway.plan_template.model_copy(update={"task": desc}, deep=True)
    return pathway.model_copy(
        update={"task_description": desc, "envelope": env, "plan_template": plan}, deep=True
    )


def store_pathway(store, pathway: CompiledPathway) -> str | None:
    """Store ``pathway``: its public view in the store's row, its full body
    in the local table. Returns why it was not stored, or None. A pathway
    the public view refuses (a free-text step) is not stored at all."""
    full = _without_task_text(pathway)
    try:
        public = _public(full, list(full.task_embedding), full.embedding_model)
    except NotPublicError as exc:
        return str(exc)
    local = local_store_for(store)
    if local is not None:
        local.put(full)
    store.put(public)
    return None


def local_pathway(store, pathway_id: str, context: dict | None = None) -> CompiledPathway | None:
    """The full body of a stored pathway, for what runs on this box. None
    when the store no longer holds the pathway, or it has no local body. A
    body that holds a context parameter is bound from ``context``, the
    caller's own (``context_params.caller_context``); with no context, or a
    parameter it has no value for, it is None. Every reuse reads the body
    here, so none runs a literal ``{workspace}``."""
    try:
        if store.get(pathway_id) is None:
            return None
    except AttributeError:  # a store with no rows of its own (a test's stub)
        return None
    local = local_store_for(store)
    body = local.get(pathway_id) if local is not None else None
    if body is not None:
        from opendaisugi.context_params import NEEDS_BINDING, needs_binding

        if needs_binding(body):
            if context is None:
                # Nothing binds it here: a body with {workspace} and the like
                # is not a runnable plan, so nothing is reused.
                _log.warning("pathway %s not reused: %s", pathway_id, NEEDS_BINDING)
                return None
            # Bound from the caller's own context (step 3); a parameter that
            # cannot be bound means no reuse: the caller plans fresh.
            from opendaisugi.context_params import bind_pathway

            bound = bind_pathway(body, context)
            if bound is None:
                _log.info("pathway %s not reused: a context parameter has no value", pathway_id)
            return bound
    return body
