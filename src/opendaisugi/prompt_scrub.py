"""The one-time step that takes prompt text out of an old store (security
round 3; the steward's ruling: no copies kept aside, git history is the archive).

- A captured trace (plan source ``hook-capture``) whose task is neither a
  pointer nor the placeholder holds a prompt: it gets its pointer when a
  transcript under ~/.claude/projects still gives that prompt, else the
  placeholder ``captured session <trace id>``. The task is rewritten in
  the trace's file (its task, plan task and envelope task) and its index
  row. Other traces, an agent's own task, are left as they are.
- A pathway row that is not its own public view is deleted, with its local
  body.
- Both databases are vacuumed, so no old text stays in a free page.
- A registry whose git history holds a bundle that is not its own public
  view stops the step before anything changes: that is the owner's call.

``dry_run`` counts and changes nothing.
"""

from __future__ import annotations

import sqlite3
import subprocess
from dataclasses import dataclass
from pathlib import Path

import yaml

from opendaisugi.hook import (
    _projects_root,
    claude_prompts,
    is_placeholder_task,
    parse_pointer,
    placeholder_task,
    pointer_task,
    transcript_ok,
)


class RegistryHoldsPrompts(Exception):
    """The registry's git history holds prompt text: the owner decides."""


@dataclass
class ScrubReport:
    pointers: int = 0
    placeholders: int = 0
    pathways: int = 0


def _prompt_index() -> dict[str, str]:
    """Every prompt the transcripts under ~/.claude/projects give, to its
    pointer (the first, in file order)."""
    out: dict[str, str] = {}
    root = _projects_root()
    if root is None or not root.is_dir():
        return out
    for f in sorted(root.glob("*/*.jsonl")):
        sid = f.stem
        real = transcript_ok(f, sid)
        if real is None:
            continue
        for n, (_at, text) in enumerate(claude_prompts(real)):
            out.setdefault(text, pointer_task(sid, n))
    return out


def _registry_holds_prompts(repo: Path) -> str | None:
    """Why the registry's history is not clean, or None."""
    from opendaisugi.pathway import CompiledPathway
    from opendaisugi.pathway_public import NotPublicError, require_public

    if not (repo / ".git").exists():
        return None

    def git(*args: str) -> str:
        return subprocess.run(
            ["git", "-C", str(repo), *args], check=True, capture_output=True, text=True
        ).stdout

    for commit in git("rev-list", "--all").split():
        for name in git("ls-tree", "-r", "--name-only", commit).split("\n"):
            if not (name.startswith("pathways/") and name.endswith(".yaml")):
                continue
            try:
                raw = yaml.safe_load(git("show", f"{commit}:{name}"))
                require_public(CompiledPathway.model_validate(raw["pathway"]))
            except NotPublicError:
                return f"commit {commit[:12]} holds {name}, which is not a public view"
            except Exception as exc:  # unreadable is not clean either
                return f"commit {commit[:12]} holds {name}, which cannot be read ({exc})"
    return None


def scrub(data_dir: Path, *, dry_run: bool, registry: Path | None = None) -> ScrubReport:
    if registry is not None:
        why = _registry_holds_prompts(registry)
        if why is not None:
            raise RegistryHoldsPrompts(why)
    report = ScrubReport()
    index_db = data_dir / "journal" / "index.db"
    traces_dir = data_dir / "journal" / "traces"
    if index_db.exists():
        prompts = _prompt_index()
        with sqlite3.connect(index_db) as con:
            rows = con.execute("SELECT id, task FROM traces").fetchall()
            for tid, task in rows:
                if parse_pointer(task) is not None or is_placeholder_task(task):
                    continue
                path = traces_dir / f"{tid}.yaml"
                try:
                    body = yaml.safe_load(path.read_text())
                except OSError:
                    continue
                if (body.get("plan") or {}).get("source") != "hook-capture":
                    continue
                new = prompts.get(task)
                if new is None:
                    new = placeholder_task(tid)
                    report.placeholders += 1
                else:
                    report.pointers += 1
                if dry_run:
                    continue
                body["task"] = new
                body.setdefault("plan", {})["task"] = new
                body.setdefault("envelope", {})["task"] = new
                path.write_text(yaml.safe_dump(body, sort_keys=False))
                con.execute("UPDATE traces SET task = ? WHERE id = ?", (new, tid))
        if not dry_run:
            with sqlite3.connect(index_db) as con:
                con.execute("VACUUM")
    pathways_db = data_dir / "pathways.db"
    if pathways_db.exists():
        from opendaisugi.pathway_local import local_store_for
        from opendaisugi.pathway_public import is_public
        from opendaisugi.pathway_store import PathwayStore

        store = PathwayStore(pathways_db)
        local = local_store_for(store)
        for p in store.list_all():
            if is_public(p):
                continue
            report.pathways += 1
            if not dry_run:
                store.delete(p.id)
                if local is not None:
                    local.delete(p.id)
        if not dry_run:
            # The local table too: a deleted body must not stay in a free page.
            for db in (pathways_db, pathways_db.with_name("pathways_local.db")):
                if db.exists():
                    with sqlite3.connect(db) as con:
                        con.execute("VACUUM")
    return report
