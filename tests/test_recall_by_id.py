"""Recall by id: reuse a stored pathway without showing it.

recall and find_pathway answer with a handle (the pathway's id, the
similarity, the tier and the step types). run_plan(pathway_id=...) loads
the pathway's local body on this box, re-verifies it against the caller's
envelope and runs it under the supervisor. Nothing of the template goes
back: per step only its id, type, verdict and evidence hash, and the output
of a file_read inside the caller's workspace, clipped (security review ruling).
"""

from __future__ import annotations

import json

import pytest

from opendaisugi import Daisugi
from opendaisugi.models import (
    ActionPlan,
    Envelope,
    FileReadStep,
    Permission,
    ShellStep,
)
from opendaisugi.pathway import CompiledPathway, PathwayMatch, PathwayParameter
from opendaisugi.pathway_local import local_store_for, store_pathway
from opendaisugi.pathway_store import PathwayStore

pytest.importorskip("mcp")

from opendaisugi.mcp_server import build_server  # noqa: E402

CANARY = "heron-ibex-4402"
HANDLE_KEYS = {"hit", "reason", "pathway_id", "similarity", "tier", "description", "step_types"}


class _Found(PathwayStore):
    """A real two-half store whose find returns its first row."""

    def find(self, task, *, threshold=None):
        rows = self.list_all()
        return PathwayMatch(pathway=rows[0], similarity=0.9) if rows else None


def _full(steps, *, typed: bool = False, pid: str = "pw") -> CompiledPathway:
    return CompiledPathway(
        id=pid,
        task_description="captured session s1 prompt 0",
        task_embedding=[0.5, 0.5],
        envelope=Envelope(
            generated_by="distilled",
            task="captured session s1 prompt 0",
            permissions=Permission(shell=True, shell_allowlist=["echo"], file_read=["/**"]),
        ),
        plan_template=ActionPlan(source="hook-capture", task="captured", steps=steps),
        source_trace_ids=["t1"],
        distilled_at=1.0,
        parameters=[
            PathwayParameter(
                name="s1.command",
                step_index=0,
                step_id="s1",
                field="command",
                head="echo",
                observed=[f"echo {CANARY}"],
            )
        ]
        if typed
        else [],
    )


def _echo(pid: str = "pw", typed: bool = False) -> CompiledPathway:
    return _full([ShellStep(id="s1", command=f"echo {CANARY}")], typed=typed, pid=pid)


def _store(folder, pathway: CompiledPathway) -> _Found:
    store = _Found(folder / "pathways.db")
    assert store_pathway(store, pathway) is None
    return store


@pytest.fixture(autouse=True)
def _home(monkeypatch, tmp_path):
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    monkeypatch.setenv("HOME", "/home/u")
    monkeypatch.delenv("DAISUGI_APPROVE", raising=False)
    monkeypatch.chdir(tmp_path)


def _env(**perm) -> dict:
    p = {"shell": True, "shell_allowlist": ["echo"], **perm}
    return Envelope(generated_by="t", task="x", permissions=Permission(**p)).model_dump(mode="json")


async def _call(d: Daisugi, tool: str, args: dict) -> dict:
    _, out = await build_server(d).call_tool(tool, args)
    return out


def _daisugi(tmp_path, store) -> Daisugi:
    return Daisugi(data_dir=tmp_path / "data", cache=False, pathway_store=store)


def _trace(d: Daisugi):
    (row,) = d.journal.list_recent(limit=5)
    return d.journal.load_trace(row.id)


def _absent(value) -> None:
    assert CANARY not in json.dumps(value, default=str), value


# ----- the handle -----


@pytest.mark.asyncio
async def test_recall_gives_a_handle_with_no_canary(tmp_path):
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo()))
    out = await _call(d, "recall", {"task": "say it", "envelope": _env()})
    _absent(out)
    assert HANDLE_KEYS <= set(out)
    assert out["hit"] is True and out["reason"] is None
    assert out["pathway_id"] == "pw" and out["similarity"] == 0.9
    assert out["tier"] == "frozen"
    assert out["description"] == "A pathway of 1 step: shell 1."
    assert out["step_types"] == ["shell"]
    assert "plan" not in out
    assert out["provenance"]["pathway_id"] == "pw"


@pytest.mark.asyncio
async def test_find_pathway_gives_a_handle_with_no_canary(tmp_path):
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo(typed=True)))
    out = await _call(d, "find_pathway", {"task": "say it"})
    _absent(out)
    assert HANDLE_KEYS <= set(out)
    assert out["hit"] is True and out["pathway_id"] == "pw" and out["tier"] == "typed"
    assert out["pathway"]["plan_template"]["steps"][0]["command"] == "echo"  # the public view


@pytest.mark.asyncio
async def test_recall_misses_when_the_body_does_not_verify(tmp_path):
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo()))
    out = await _call(d, "recall", {"task": "say it", "envelope": _env(shell=False)})
    assert out["hit"] is False and out["pathway_id"] is None
    assert out["reason"] == "reuse failed verification against your envelope"


@pytest.mark.asyncio
async def test_a_pathway_with_no_local_body_is_not_a_hit(tmp_path):
    store = _store(tmp_path / "data", _echo())
    local_store_for(store).delete("pw")
    d = _daisugi(tmp_path, store)
    for tool, args in (
        ("find_pathway", {"task": "say it"}),
        ("recall", {"task": "say it", "envelope": _env()}),
    ):
        out = await _call(d, tool, args)
        assert out["hit"] is False and out["pathway_id"] is None, tool
        assert "no local body" in out["reason"]


@pytest.mark.asyncio
async def test_find_pathway_with_no_store_is_a_miss(tmp_path):
    d = Daisugi(data_dir=tmp_path, cache=False, pathway_store=False)
    out = await _call(d, "find_pathway", {"task": "anything"})
    assert out["hit"] is False and out["reason"] == "no pathway store"


# ----- run_plan by id -----


@pytest.mark.asyncio
async def test_run_by_id_runs_the_local_template_and_answers_without_it(tmp_path):
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo()))
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": _env()})
    _absent(out)
    assert out["status"] == "succeeded" and out["reason"] is None
    assert out["pathway_id"] == "pw" and out["integrity_passed"] is True
    (step,) = out["steps"]
    assert step["id"] == "s1" and step["type"] == "shell"
    assert step["verdict"] == "succeeded" and step["verify_result"] is True
    assert len(step["evidence_hash"]) == 64
    assert step["output"] is None
    # The run's journal holds the template as captured: it ran on this box.
    trace = _trace(d)
    assert CANARY in trace.plan.steps[0].command


@pytest.mark.asyncio
async def test_a_live_shell_step_returns_no_output(tmp_path, monkeypatch):
    monkeypatch.setenv("DAISUGI_APPROVE", "always")
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo()))
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": _env(), "dry_run": False})
    _absent(out)
    assert out["status"] == "succeeded"
    assert out["steps"][0]["output"] is None
    rows = d.journal.receipts_for_run(out["run_id"])
    assert CANARY in rows[0].evidence["stdout"]  # it did run, and printed it


def _reader(path: str) -> CompiledPathway:
    return _full([FileReadStep(id="r1", path=path)])


@pytest.mark.asyncio
async def test_a_file_read_inside_the_workspace_returns_its_output_clipped(tmp_path, monkeypatch):
    monkeypatch.setenv("DAISUGI_APPROVE", "always")
    ws = tmp_path / "ws"
    ws.mkdir()
    monkeypatch.chdir(ws)
    (ws / "notes.txt").write_text("é" * 3000)  # 6000 bytes
    d = _daisugi(tmp_path, _store(tmp_path / "data", _reader(str(ws / "notes.txt"))))
    env = _env(file_read=[str(tmp_path / "**")])
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": env, "dry_run": False})
    assert out["status"] == "succeeded", out
    (step,) = out["steps"]
    assert step["output"] == "é" * 2048 and step["output_clipped"] is True
    assert out["output_clip_bytes"] == 4096


@pytest.mark.asyncio
async def test_a_file_read_outside_the_workspace_returns_no_output(tmp_path, monkeypatch):
    monkeypatch.setenv("DAISUGI_APPROVE", "always")
    (tmp_path / "ws").mkdir()
    monkeypatch.chdir(tmp_path / "ws")
    (tmp_path / "other.txt").write_text(f"secret {CANARY}")
    d = _daisugi(tmp_path, _store(tmp_path / "data", _reader(str(tmp_path / "other.txt"))))
    env = _env(file_read=[str(tmp_path / "**")])
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": env, "dry_run": False})
    _absent(out)
    assert out["status"] == "succeeded"
    assert out["steps"][0]["output"] is None


@pytest.mark.asyncio
async def test_a_dry_run_file_read_returns_no_output(tmp_path, monkeypatch):
    (tmp_path / "ws").mkdir()
    monkeypatch.chdir(tmp_path / "ws")
    path = tmp_path / "ws" / f"notes-{CANARY}.txt"
    d = _daisugi(tmp_path, _store(tmp_path / "data", _reader(str(path))))
    out = await _call(
        d, "run_plan", {"pathway_id": "pw", "envelope": _env(file_read=[str(tmp_path / "**")])}
    )
    _absent(out)
    assert out["steps"][0]["output"] is None


# ----- typed pathways -----


@pytest.mark.asyncio
@pytest.mark.parametrize("local", [False, True])
async def test_a_typed_pathway_binds_only_with_a_local_model(tmp_path, monkeypatch, local):
    import opendaisugi.pathway_bind as bind_mod
    import opendaisugi.pathway_run as run_mod

    bound: list[tuple[CompiledPathway, str]] = []

    async def _bind(pw, task, **kw):
        bound.append((pw, task))
        return pw.plan_template.model_copy(
            update={"steps": [ShellStep(id="s1", command="echo ok")]}
        )

    monkeypatch.setattr(bind_mod, "bind_parameters", _bind)
    monkeypatch.setattr(run_mod, "model_is_local", lambda model, data_dir=None: local)
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo(typed=True)))
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": _env(), "task": "say ok"})
    _absent(out)
    assert out["status"] == "succeeded" and out["tier"] == "typed"
    trace = _trace(d)
    if local:
        assert out["bound"] is True
        assert bound[0][1] == "say ok" and bound[0][0].parameters[0].observed  # the local body
        assert trace.plan.steps[0].command == "echo ok"
    else:
        assert out["bound"] is False and bound == []  # frozen: nothing sent
        assert trace.plan.steps[0].command == f"echo {CANARY}"


@pytest.mark.asyncio
async def test_a_typed_pathway_whose_frozen_body_does_not_fit_is_refused(tmp_path, monkeypatch):
    import opendaisugi.pathway_run as run_mod

    monkeypatch.setattr(run_mod, "model_is_local", lambda model, data_dir=None: False)
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo(typed=True)))
    out = await _call(
        d, "run_plan", {"pathway_id": "pw", "envelope": _env(shell=False), "task": "x"}
    )
    assert out["status"] == "refused" and out["run_id"] is None and out["steps"] == []
    assert out["reason"] == "reuse failed verification against your envelope"
    assert d.journal.list_recent(limit=5) == []


# ----- fail closed -----


@pytest.mark.asyncio
async def test_unknown_and_bodiless_and_foreign_ids_are_refused(tmp_path):
    store = _store(tmp_path / "data", _echo())
    other = _store(tmp_path / "other", _echo(pid="pw-other"))
    bare = _echo(pid="pw-bare")
    assert store_pathway(store, bare) is None
    local_store_for(store).delete("pw-bare")
    d = _daisugi(tmp_path, store)
    cases = {
        "pw-nope": "no pathway with this id in this data folder",
        "pw-other": "no pathway with this id in this data folder",
        "pw-bare": "the pathway has no local body on this box",
        "not a/plain id": "not a pathway id",
    }
    assert other.get("pw-other") is not None
    for pid, reason in cases.items():
        out = await _call(d, "run_plan", {"pathway_id": pid, "envelope": _env()})
        assert out["status"] == "refused" and out["reason"] == reason, (pid, out)
        assert out["run_id"] is None and out["steps"] == []
    assert d.journal.list_recent(limit=5) == []


@pytest.mark.asyncio
async def test_a_body_the_public_view_refuses_is_refused(tmp_path):
    from opendaisugi.models import TaskStep
    from opendaisugi.pathway_local import LocalPathways

    store = _store(tmp_path / "data", _echo())
    # Plant a free-text body under the id, as an old or hand-made table might.
    LocalPathways(tmp_path / "data" / "pathways_local.db").put(
        _full([TaskStep(id="s1", prompt=f"write {CANARY}")])
    )
    d = _daisugi(tmp_path, store)
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": _env()})
    _absent(out)
    assert out["status"] == "refused"
    assert out["reason"] == "the pathway holds text written for its task"


@pytest.mark.asyncio
async def test_plan_and_pathway_id_are_one_or_the_other(tmp_path):
    d = _daisugi(tmp_path, _store(tmp_path / "data", _echo()))
    plan = ActionPlan(source="t", task="t", steps=[ShellStep(id="s1", command="echo hi")])
    for args in (
        {"plan": plan.model_dump(mode="json"), "pathway_id": "pw", "envelope": _env()},
        {"envelope": _env()},
        {"plan": plan.model_dump(mode="json"), "task": "x", "envelope": _env()},
    ):
        with pytest.raises(Exception, match="plan|pathway_id|task"):
            await build_server(d).call_tool("run_plan", args)


@pytest.mark.asyncio
@pytest.mark.parametrize("name", [".env", ".env.local", "id_ed25519", "server.key", "link.txt"])
async def test_a_secret_file_inside_the_workspace_returns_no_output(tmp_path, monkeypatch, name):
    """Security review Medium on recall-by-id: the warden refuses a Read of a secret
    file, so run by id never returns one's text, wherever the workspace is.
    ``link.txt`` is a plain name that resolves to a ``.env``."""
    monkeypatch.setenv("DAISUGI_APPROVE", "always")
    ws = tmp_path / "ws"
    ws.mkdir()
    monkeypatch.chdir(ws)
    (ws / ".env").write_text(f"TOKEN={CANARY}")
    if name == "link.txt":
        (ws / name).symlink_to(ws / ".env")
    elif name != ".env":
        (ws / name).write_text(f"TOKEN={CANARY}")
    d = _daisugi(tmp_path, _store(tmp_path / "data", _reader(str(ws / name))))
    env = _env(file_read=[str(tmp_path / "**")])
    out = await _call(d, "run_plan", {"pathway_id": "pw", "envelope": env, "dry_run": False})
    _absent(out)
    assert out["steps"][0]["output"] is None


def test_with_no_home_there_is_no_workspace(tmp_path, monkeypatch):
    """Security review Low 1: no password-database home means no workspace."""
    from opendaisugi.pathway_run import workspace

    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: (_ for _ in ()).throw(KeyError()))
    assert workspace() is None
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: "/home/u")
    assert workspace() == str(tmp_path.resolve())


@pytest.mark.parametrize("where", ["data", "data/journal", "xdg/opendaisugi/x", "xdg"])
def test_a_working_folder_by_a_guarded_data_folder_is_no_workspace(tmp_path, monkeypatch, where):
    """Security review Low 2: the warden guards its data folders against
    a Read, so a working folder inside one, or above one, is no workspace."""
    from opendaisugi.pathway_run import workspace

    home = tmp_path / "home"
    (home / ".opendaisugi").mkdir(parents=True)
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(home))
    monkeypatch.setenv("OPENDAISUGI_HOME", str(tmp_path / "data"))
    monkeypatch.setenv("XDG_DATA_HOME", str(tmp_path / "xdg"))
    cwd = tmp_path / where
    cwd.mkdir(parents=True, exist_ok=True)
    monkeypatch.chdir(cwd)
    assert workspace() is None
    for legacy in (home / ".opendaisugi", home / ".opendaisugi" / "pathways"):
        legacy.mkdir(exist_ok=True)
        monkeypatch.chdir(legacy)
        assert workspace() is None
    plain = tmp_path / "project"
    plain.mkdir()
    monkeypatch.chdir(plain)
    assert workspace() == str(plain.resolve())
