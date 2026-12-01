"""`tend --explain-clusters`: a dry run that measures tend's clusters.

It prints, per cluster, its size, the projects its traces come from (the
folders their transcripts live in under the projects root, for
information) and the task and shape cosine ranges to the centroid, then a
totals line: numbers and project folder names only, never a prompt, a
task text, a command or a path inside a project (the openDaisugi lead's plan, step 3).
tend does not group by project: pathways should generalise across leads
(the owner, 15 Nov 2026).
"""

from __future__ import annotations

import json
import sqlite3
from pathlib import Path

import numpy as np
import pytest
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.config import Config, save_config
from opendaisugi.distiller import Distiller
from opendaisugi.hook import pointer_task, resolve_pointer, resolve_pointer_project
from opendaisugi.journal import Journal
from opendaisugi.pathway_store import PathwayStore

runner = CliRunner()
CANARY = "zebra-quokka-7731"


@pytest.fixture(autouse=True)
def _home(tmp_path, monkeypatch):
    # The transcript check takes the home from the password database, never $HOME.
    monkeypatch.setenv("HOME", str(tmp_path / "not-the-home"))
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path))


@pytest.fixture
def local(monkeypatch):
    import opendaisugi.distiller as _dist

    monkeypatch.setattr(_dist, "_model_is_local", lambda model, data_dir=None: True)


def _transcript(home: Path, project: str, sid: str, prompt: str) -> None:
    p = home / ".claude" / "projects" / project / f"{sid}.jsonl"
    p.parent.mkdir(parents=True, exist_ok=True)
    row = {"type": "user", "timestamp": "2026-11-14T10:00:00.000Z", "message": {"content": prompt}}
    p.write_text(json.dumps(row) + "\n")


def _seed(journal: Journal, task: str, command: str = "find /work/x") -> str:
    from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep, VerificationResult

    env = Envelope(
        generated_by="t",
        task=task,
        permissions=Permission(shell=True, shell_allowlist=[command.split()[0]], file_read=["**"]),
    )
    plan = ActionPlan(source="t", task=task, steps=[ShellStep(id="s1", command=command)])
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    tid = journal.log(task=task, envelope=env, plan=plan, result=result)
    with sqlite3.connect(journal._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


def _distiller(dd: Path, store: PathwayStore | None = None) -> Distiller:
    d = Distiller(
        journal=Journal(data_dir=dd),
        pathway_store=store or PathwayStore(":memory:"),
        model="m",
        min_traces=3,
        similarity_threshold=0.9,
    )
    d._embed_tasks = lambda tasks: np.ones((len(tasks), 4))
    d._embed_plan_structures = lambda sigs: np.ones((len(sigs), 4))
    return d


def _two_projects(tmp_path: Path, dd: Path) -> dict[str, list[str]]:
    """Three traces in each of two projects, identical prompts and plans,
    interleaved in the journal."""
    journal = Journal(data_dir=dd)
    ids: dict[str, list[str]] = {"-work-alpha": [], "-work-beta": []}
    for i in range(3):
        for project in ids:
            sid = f"{project[6:]}{i}"
            _transcript(tmp_path, project, sid, f"tidy the notes {CANARY}")
            ids[project].append(_seed(journal, pointer_task(sid, 0), f"find /work/{CANARY}"))
    return ids


def test_a_pointer_resolves_with_its_project_folder(tmp_path):
    _transcript(tmp_path, "-work-alpha", "s1", "tidy the notes")
    assert resolve_pointer_project(pointer_task("s1", 0)) == ("tidy the notes", "-work-alpha")
    assert resolve_pointer(pointer_task("s1", 0)) == "tidy the notes"
    assert resolve_pointer_project(pointer_task("gone", 0)) is None
    assert resolve_pointer_project("a plain task") is None


def test_two_projects_with_the_same_work_still_give_one_cluster(tmp_path, local):
    dd = tmp_path / "data"
    _two_projects(tmp_path, dd)
    d = _distiller(dd)
    assert d.count_candidates() == 1
    (c,) = d.explain_clusters().clusters
    # tend lists the newest trace first; beta's was seeded last.
    assert c.size == 6 and c.projects == ["-work-beta", "-work-alpha"]


def test_a_trace_with_no_project_joins_a_project_cluster(tmp_path, local):
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(3):
        _transcript(tmp_path, "-work-alpha", f"s{i}", "tidy the notes")
        _seed(journal, pointer_task(f"s{i}", 0))
    _seed(journal, "a plain task, no project")
    (c,) = _distiller(dd).explain_clusters().clusters
    assert c.size == 4 and c.projects == [None, "-work-alpha"]


def test_a_pointer_whose_transcript_is_gone_is_left_out(tmp_path, local):
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(3):
        _transcript(tmp_path, "-work-alpha", f"s{i}", "tidy the notes")
        _seed(journal, pointer_task(f"s{i}", 0))
    _seed(journal, pointer_task("gone", 0))
    warnings: list[str] = []
    groups, _ = _distiller(dd)._choose_groups(0.0, warnings)
    assert [len(g[0]) for g in groups] == [3]
    assert warnings == ["tend: left out 1 trace(s) whose prompt its transcript no longer gives."]


def test_explain_gives_numbers_and_project_names(tmp_path, local):
    dd = tmp_path / "data"
    _two_projects(tmp_path, dd)
    exp = _distiller(dd).explain_clusters()
    assert [(c.projects, c.size) for c in exp.clusters] == [(["-work-beta", "-work-alpha"], 6)]
    c = exp.clusters[0]
    assert (c.task.min, c.task.median, c.task.max) == (1.0, 1.0, 1.0)
    assert c.shape is not None and c.shape.max == 1.0
    assert exp.totals is not None
    assert exp.totals.model_dump() == {
        "clusters": 1,
        "traces": 6,
        "projects": 2,
        "distillable": 1,
        "min_traces": 3,
    }


def test_explain_cosine_ranges(tmp_path, local):
    """min, median and max of each member's cosine to the cluster centroid,
    for the task half and the shape half apart."""
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(4):
        _seed(journal, f"task {i}")
    d = _distiller(dd)
    d.similarity_threshold = 0.5
    tv = np.array([[1.0, 0.0], [1.0, 0.2], [1.0, 0.4], [1.0, 0.1]])
    d._embed_tasks = lambda tasks: tv
    d._embed_plan_structures = lambda sigs: np.array([[1.0, 0.0]] * 4)
    exp = d.explain_clusters()
    (c,) = exp.clusters
    assert c.projects == [None] and c.size == 4
    centroid = tv.mean(axis=0)
    cos = sorted(
        float(np.dot(v / np.linalg.norm(v), centroid / np.linalg.norm(centroid))) for v in tv
    )
    assert c.task.min == round(cos[0], 4)
    assert c.task.median == round((cos[1] + cos[2]) / 2, 4)
    assert c.task.max == round(cos[3], 4)
    assert (c.shape.min, c.shape.max) == (1.0, 1.0)


def test_explain_with_no_shape_weight_has_no_shape(tmp_path, local):
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(3):
        _seed(journal, f"task {i}")
    d = _distiller(dd)
    d.structure_weight = 0.0
    (c,) = d.explain_clusters().clusters
    assert c.shape is None


def test_explain_with_no_local_model_stops_at_the_trace_check(tmp_path):
    dd = tmp_path / "data"
    _two_projects(tmp_path, dd)
    exp = _distiller(dd).explain_clusters()
    assert exp.clusters == [] and exp.totals is None
    assert exp.warnings[0] == (
        "tend: left out all 6 trace(s); m is not a local model, "
        "and a trace's task may hold the owner's words."
    )


# The CLI.


def _cli_floor(tmp_path: Path, monkeypatch) -> Path:
    dd = tmp_path / "data"
    _two_projects(tmp_path, dd)
    save_config(Config(matcher_model="lexical"), dd / "config.yaml")
    monkeypatch.setenv("OPENDAISUGI_HOME", str(dd))
    return dd


def _snapshot(dd: Path) -> dict[str, bytes]:
    return {str(p.relative_to(dd)): p.read_bytes() for p in sorted(dd.rglob("*")) if p.is_file()}


def test_cli_explain_text_holds_no_prompt_and_writes_nothing(tmp_path, monkeypatch, local):
    dd = _cli_floor(tmp_path, monkeypatch)
    before = _snapshot(dd)
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--explain-clusters"])
    assert res.exit_code == 0, res.output
    assert CANARY not in res.output
    assert "tidy" not in res.output and "find" not in res.output and "/work" not in res.output
    assert res.output.splitlines() == [
        "cluster 1: projects=-work-beta,-work-alpha size=6 task min=1.000 median=1.000 max=1.000 "
        "shape min=1.000 median=1.000 max=1.000 permissions kept=2 lifted=2",
        "total: 1 cluster(s), 6 trace(s), 2 project(s), 1 at or above min_traces=3",
    ]
    assert _snapshot(dd) == before
    assert not (dd / "pathways.db").exists()


def test_cli_explain_json(tmp_path, monkeypatch, local):
    dd = _cli_floor(tmp_path, monkeypatch)
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--explain-clusters", "--json"])
    assert res.exit_code == 0, res.output
    assert CANARY not in res.output
    out = json.loads(res.output)
    one = {"min": 1.0, "median": 1.0, "max": 1.0}
    assert out["clusters"] == [
        {
            "projects": ["-work-beta", "-work-alpha"],
            "size": 6,
            "task": one,
            "shape": one,
            "permissions": {"kept": 2, "with_lifting": 2},
        }
    ]
    assert out["matchers"] is None
    assert out["totals"] == {
        "clusters": 1,
        "traces": 6,
        "projects": 2,
        "distillable": 1,
        "min_traces": 3,
    }
    assert out["warnings"] == []
    # The same bytes the Go port prints (clients/go/internal/cli/tendexplain_test.go).
    assert res.output == json.dumps(out, indent=2) + "\n"
    assert '"min": 1.0,' in res.output


def test_cli_explain_stops_at_the_trace_check(tmp_path, monkeypatch):
    dd = _cli_floor(tmp_path, monkeypatch)
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--explain-clusters"])
    assert res.exit_code == 0, res.output
    assert res.output == (
        "  warning: tend: left out all 6 trace(s); anthropic/claude-sonnet-4-20250514 is not "
        "a local model, and a trace's task may hold the owner's words.\n"
        "  warning: tend: only 0 successful trace(s) in the last 30 days, below min_traces=3; "
        "no pathways distilled.\n"
    )
    assert "cluster" not in res.output and "total:" not in res.output
    assert CANARY not in res.output


def test_cli_explain_with_no_journal_writes_nothing(tmp_path, monkeypatch, local):
    home = tmp_path / "home"
    save_config(Config(matcher_model="lexical"), home / "config.yaml")
    monkeypatch.setenv("OPENDAISUGI_HOME", str(home))
    dd = tmp_path / "empty"
    dd.mkdir()
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--explain-clusters"])
    assert res.exit_code == 0, res.output
    assert list(dd.iterdir()) == []
    assert "below min_traces=3" in res.output


# How many permission entries survive tend's intersection, per cluster.


def _seed_perms(journal: Journal, task: str, file_read: list[str]) -> str:
    from opendaisugi.models import ActionPlan, Envelope, Permission, ShellStep, VerificationResult

    env = Envelope(
        generated_by="t",
        task=task,
        permissions=Permission(shell=True, shell_allowlist=["find"], file_read=file_read),
    )
    plan = ActionPlan(source="t", task=task, steps=[ShellStep(id="s1", command="find /w")])
    result = VerificationResult(
        ok=True, violations=[], warnings=[], envelope_id=env.id, plan_id=plan.id, duration_ms=0.1
    )
    tid = journal.log(task=task, envelope=env, plan=plan, result=result)
    with sqlite3.connect(journal._db_path) as con:
        con.execute(
            "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
            (f"run_{tid}", tid),
        )
    return tid


def test_explain_counts_the_permissions_the_intersection_keeps(tmp_path, local):
    """tend intersects the train traces' envelopes (the first 60%, at least
    one); the count is the list entries that survive."""
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(5):
        _seed_perms(journal, f"task {i}", [f"/w/{i}", "/w/shared", "/w/also"])
    (c,) = _distiller(dd).explain_clusters().clusters
    # find, /w/shared, /w/also: three of the five each train trace holds.
    assert c.permissions.kept == 3 and c.permissions.with_lifting == 3  # no context: the same


def test_explain_counts_one_train_trace_whole(tmp_path, local):
    dd = tmp_path / "data"
    journal = Journal(data_dir=dd)
    for i in range(3):
        _seed_perms(journal, f"task {i}", [f"/w/{i}", "/w/shared"])
    (c,) = _distiller(dd).explain_clusters().clusters
    assert c.permissions.kept == 3  # int(3 * 0.6) = 1 train trace: all its entries


# --compare-matchers.


class _Emb:
    """A stand-in embedder: one direction per distinct first word."""

    def encode(self, texts, convert_to_numpy=True):
        out = []
        for t in texts:
            v = np.zeros(8)
            v[sum(map(ord, (t.split() or [""])[0])) % 8] = 1.0
            out.append(v)
        return np.array(out)


def test_compare_matchers_gives_numbers_per_matcher(tmp_path, local):
    dd = tmp_path / "data"
    _two_projects(tmp_path, dd)
    d = _distiller(dd)
    seen: list[str] = []

    def _local(key, _real):
        seen.append(key)
        if key == "potion":
            return None, 0.59, "its model is not in the local cache"
        return _Emb(), 0.25, None

    d._local_embedder = _local
    got = d.compare_matchers(["lexical", "potion", "int8"])
    assert seen == ["lexical", "potion", "int8"]
    assert [m.model_dump() for m in got] == [
        {
            "matcher": "lexical",
            "today": True,
            "available": True,
            "reason": None,
            "threshold": 0.25,
            "clusters": 1,
            "sizes": [6],
            "task_median": 1.0,
            "shape_median": 1.0,
            "distillable": 1,
        },
        {
            "matcher": "potion",
            "today": False,
            "available": False,
            "reason": "its model is not in the local cache",
            "threshold": 0.59,
            "clusters": None,
            "sizes": None,
            "task_median": None,
            "shape_median": None,
            "distillable": None,
        },
        {
            "matcher": "int8",
            "today": False,
            "available": True,
            "reason": None,
            "threshold": 0.25,
            "clusters": 1,
            "sizes": [6],
            "task_median": 1.0,
            "shape_median": 1.0,
            "distillable": 1,
        },
    ]


def test_a_matcher_not_in_the_cache_is_never_downloaded(tmp_path, monkeypatch):
    """local_embedder fetches nothing: potion only from a local directory or
    the Hugging Face cache, int8 only from its cache after the hash check."""
    import importlib.util

    from opendaisugi import _model_fetch, _search

    def _no_fetch(*a, **k):
        raise AssertionError("a download was attempted")

    monkeypatch.setattr(_model_fetch, "fetch", _no_fetch)
    monkeypatch.setattr(_search, "_potion_source", _no_fetch)
    monkeypatch.setenv("XDG_CACHE_HOME", str(tmp_path / "cache"))
    monkeypatch.delenv("OPENDAISUGI_INT8_MODEL", raising=False)
    monkeypatch.delenv("OPENDAISUGI_POTION_MODEL", raising=False)
    monkeypatch.setenv("HF_HUB_CACHE", str(tmp_path / "hf"))
    import huggingface_hub

    calls = []

    def _snapshot(*a, local_files_only=False, **k):
        calls.append(local_files_only)
        raise FileNotFoundError("not cached")

    monkeypatch.setattr(huggingface_hub, "snapshot_download", _snapshot)
    emb, threshold, why = _search.local_embedder("potion")
    if importlib.util.find_spec("model2vec") is None:
        assert (emb, why) == (None, _search.NOT_INSTALLED)
    else:
        assert (emb, threshold, why) == (None, 0.59, _search.NOT_CACHED)
        assert calls == [True]
    emb, threshold, why = _search.local_embedder("int8")
    assert emb is None and threshold == 0.45
    assert why in (_search.NOT_CACHED, _search.NOT_INSTALLED, _search.NO_CPU_BUILD)
    assert not (tmp_path / "cache").exists()
    emb, _, why = _search.local_embedder("potion-other")
    assert (emb, why) == (None, _search.NOT_BUILT)
    monkeypatch.setenv("OPENDAISUGI_POTION_MODEL", "someone/other-model")
    if importlib.util.find_spec("model2vec") is not None:
        assert _search.local_embedder("potion")[2] == _search.OTHER_POTION
    assert _search.local_embedder("all-MiniLM-L6-v2")[2] == _search.NOT_CHECKED
    assert _search.local_embedder("lexical")[2] is None


def test_cli_compare_matchers_holds_no_prompt(tmp_path, monkeypatch, local):
    from opendaisugi import _search

    dd = _cli_floor(tmp_path, monkeypatch)
    before = _snapshot(dd)

    def _local(key):
        if key == "lexical":
            return _search._LexicalEmbedder(), 0.25, None
        return None, {"potion": 0.59, "int8": 0.45}[key], _search.NOT_CACHED

    monkeypatch.setattr(_search, "local_embedder", _local)
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--compare-matchers"])
    assert res.exit_code == 0, res.output
    assert CANARY not in res.output
    assert "tidy" not in res.output and "find" not in res.output and "/work" not in res.output
    assert res.output.splitlines()[2:] == [
        "matcher lexical (today): threshold=0.25 clusters=1 sizes=6 task median=1.000 "
        "shape median=1.000 1 at or above min_traces=3",
        "matcher potion: not available: its model is not in the local cache",
        "matcher int8: not available: its model is not in the local cache",
    ]
    assert _snapshot(dd) == before
    res = runner.invoke(app, ["tend", "--data-dir", str(dd), "--compare-matchers", "--json"])
    assert CANARY not in res.output
    out = json.loads(res.output)
    assert [m["matcher"] for m in out["matchers"]] == ["lexical", "potion", "int8"]
    assert out["matchers"][0]["sizes"] == [6]
