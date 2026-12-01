"""The one-time step that takes prompt text out of an old store (security
round 3, the steward's ruling: no copies kept aside; git history is the archive).

`daisugi pathways scrub-prompts`: an old captured trace whose task is a
prompt gets its pointer when its transcript still gives it, else the
placeholder; a pathway row that is not its own public view is deleted
with its local body; both databases are vacuumed, so no old text stays in
a free page. A registry whose git history holds a non-public bundle stops
the step before anything changes. --dry-run only counts.
"""

from __future__ import annotations

import json
import sqlite3
import subprocess
from pathlib import Path

import yaml
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.journal import Journal
from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep, VerificationResult
from opendaisugi.pathway import CompiledPathway
from opendaisugi.pathway_local import local_pathway, store_pathway
from opendaisugi.pathway_store import PathwayStore

OLD = "file the zebra-quokka-7731 notes"
LOST = "a prompt whose transcript is gone"
runner = CliRunner()


def _trace(j: Journal, task: str, source: str) -> str:
    env = Envelope(
        generated_by="t", task=task, permissions=Permission(shell=True, shell_allowlist=["ls"])
    )
    plan = ActionPlan(source=source, task=task, steps=[ShellStep(id="s1", command="ls")])
    res = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    return j.log(task=task, envelope=env, plan=plan, result=res)


def _floor(tmp_path, monkeypatch) -> tuple[Path, dict[str, str]]:
    monkeypatch.setenv("HOME", str(tmp_path))
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path))
    t = tmp_path / ".claude" / "projects" / "-w" / "s1.jsonl"
    t.parent.mkdir(parents=True)
    rows = [
        {
            "type": "user",
            "timestamp": "2026-11-14T10:00:00Z",
            "message": {"content": "an earlier prompt"},
        },
        {"type": "user", "timestamp": "2026-11-14T10:05:00Z", "message": {"content": OLD}},
    ]
    t.write_text("".join(json.dumps(r) + "\n" for r in rows))
    dd = tmp_path / "data"
    j = Journal(data_dir=dd)
    ids = {
        "old": _trace(j, OLD, "hook-capture"),
        "lost": _trace(j, LOST, "hook-capture"),
        "agent": _trace(j, "an agent's own task", "agent"),
        "pointer": _trace(j, "captured session s1 prompt 0", "hook-capture"),
    }
    store = PathwayStore(dd / "pathways.db")
    raw = CompiledPathway(
        id="pw_old",
        task_description=OLD,
        task_embedding=[0.5],
        distilled_at=1.0,
        source_trace_ids=[],
        envelope=Envelope(
            generated_by="t", task=OLD, permissions=Permission(shell=True, shell_allowlist=["ls"])
        ),
        plan_template=ActionPlan(source="t", task=OLD, steps=[ShellStep(id="s1", command="ls")]),
    )
    store.put(raw)  # as an old tend stored it: raw, in the row
    kept = raw.model_copy(update={"id": "pw_new"}, deep=True)
    assert store_pathway(store, kept) is None
    return dd, ids


def _task(dd: Path, tid: str) -> str:
    y = yaml.safe_load((dd / "journal" / "traces" / f"{tid}.yaml").read_text())
    with sqlite3.connect(dd / "journal" / "index.db") as con:
        (row,) = con.execute("SELECT task FROM traces WHERE id = ?", (tid,)).fetchall()
    assert y["task"] == y["plan"]["task"] == y["envelope"]["task"] == row[0]
    return row[0]


def _all_bytes(dd: Path) -> bytes:
    return b"".join(f.read_bytes() for f in dd.rglob("*") if f.is_file())


def test_the_dry_run_counts_and_changes_nothing(tmp_path, monkeypatch):
    dd, ids = _floor(tmp_path, monkeypatch)
    before = _all_bytes(dd)
    res = runner.invoke(app, ["pathways", "scrub-prompts", "--dry-run", "--data-dir", str(dd)])
    assert res.exit_code == 0, res.output
    assert (
        "would rewrite 1 trace(s) to a pointer, 1 to the placeholder; would delete 1 pathway(s)"
        in res.output
    )
    assert _all_bytes(dd) == before


def test_the_step_leaves_no_prompt_text(tmp_path, monkeypatch):
    dd, ids = _floor(tmp_path, monkeypatch)
    res = runner.invoke(app, ["pathways", "scrub-prompts", "--data-dir", str(dd)])
    assert res.exit_code == 0, res.output
    assert (
        "rewrote 1 trace(s) to a pointer, 1 to the placeholder; deleted 1 pathway(s)" in res.output
    )
    assert _task(dd, ids["old"]) == "captured session s1 prompt 1"
    assert _task(dd, ids["lost"]) == f"captured session {ids['lost']}"
    assert _task(dd, ids["agent"]) == "an agent's own task"
    assert _task(dd, ids["pointer"]) == "captured session s1 prompt 0"
    store = PathwayStore(dd / "pathways.db")
    assert [p.id for p in store.list_all()] == ["pw_new"] and local_pathway(
        store, "pw_new"
    ) is not None
    body = _all_bytes(dd)
    assert b"zebra-quokka-7731" not in body and LOST.encode() not in body
    # A second run finds nothing.
    again = runner.invoke(app, ["pathways", "scrub-prompts", "--data-dir", str(dd)])
    assert (
        "rewrote 0 trace(s) to a pointer, 0 to the placeholder; deleted 0 pathway(s)"
        in again.output
    )


def _dirty_registry(repo, dd):
    """A registry clone whose history holds a bundle that is not public."""
    (repo / "pathways").mkdir(parents=True)
    for args in (["init", "-q"], ["config", "user.email", "t@test"], ["config", "user.name", "t"]):
        subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True)
    old = PathwayStore(dd / "pathways.db").get("pw_old")
    (repo / "pathways" / "x.yaml").write_text(
        yaml.safe_dump({"pathway": old.model_dump(mode="json")})
    )
    subprocess.run(["git", "-C", str(repo), "add", "."], check=True, capture_output=True)
    subprocess.run(
        ["git", "-C", str(repo), "commit", "-qm", "old"], check=True, capture_output=True
    )
    (repo / "pathways" / "x.yaml").unlink()  # gone from the tree, still in the history
    subprocess.run(
        ["git", "-C", str(repo), "commit", "-qam", "rm"], check=True, capture_output=True
    )


def test_a_registry_with_prompt_text_in_its_history_stops_the_step(tmp_path, monkeypatch):
    dd, ids = _floor(tmp_path, monkeypatch)
    repo = tmp_path / "registry"
    _dirty_registry(repo, dd)
    before = _all_bytes(dd)
    res = runner.invoke(
        app, ["pathways", "scrub-prompts", "--data-dir", str(dd), "--registry", str(repo)]
    )
    assert res.exit_code == 3
    assert "registry" in res.output and "history" in res.output and "owner" in res.output
    assert _all_bytes(dd) == before


def test_the_default_registry_clone_is_checked_too(tmp_path, monkeypatch):
    """With no --registry, the clone the registry commands use by default
    (<data dir>/registry) is checked when it is there (security Low)."""
    dd, ids = _floor(tmp_path, monkeypatch)
    _dirty_registry(dd / "registry", dd)
    before = {k: v for k, v in _files(dd).items() if not k.startswith("registry/")}
    res = runner.invoke(app, ["pathways", "scrub-prompts", "--data-dir", str(dd)])
    assert res.exit_code == 3, res.output
    assert "registry" in res.output and "owner" in res.output
    after = {k: v for k, v in _files(dd).items() if not k.startswith("registry/")}
    assert after == before


def _files(dd):
    return {str(f.relative_to(dd)): f.read_bytes() for f in dd.rglob("*") if f.is_file()}


def test_a_deleted_local_body_leaves_no_text_in_a_free_page(tmp_path, monkeypatch):
    """The local table is vacuumed too: a body deleted with its row must not
    stay in a free page of pathways_local.db."""
    from opendaisugi.pathway_local import LocalPathways

    dd, _ = _floor(tmp_path, monkeypatch)
    store = PathwayStore(dd / "pathways.db")
    body = store.get("pw_old").model_copy(deep=True)
    body.plan_template.steps[0].command = "ls heron-ibex-4402-" + "x" * 4000
    LocalPathways(dd / "pathways_local.db").put(body)
    assert b"heron-ibex-4402" in (dd / "pathways_local.db").read_bytes()
    res = runner.invoke(app, ["pathways", "scrub-prompts", "--data-dir", str(dd)])
    assert res.exit_code == 0, res.output
    assert b"heron-ibex-4402" not in (dd / "pathways_local.db").read_bytes()
