"""auto-tend cuts a captured session at the owner's prompts.

A capture holds only tool calls. One whole session as one trace, with the
task "captured session <id>", clusters by the id and distils nothing
(board, 14 Nov 2026). auto-tend reads the session's Claude transcript
(the record's transcript_path, the file PandoR2 reads) and makes one trace
per prompt, and the calls made from that prompt until the next are its
plan. The trace's task is a pointer, "captured session <id> prompt <n>",
never the prompt itself (security round 3): no prompt text is stored. Only a
local tend resolves the pointer, in memory. A transcript is read only from
under ~/.claude/projects, named for its own session, and under a size cap.
tend leaves out the placeholder traces.
"""

from __future__ import annotations

import json
import sqlite3
from datetime import datetime
from pathlib import Path

import numpy as np
import pytest
from typer.testing import CliRunner

from opendaisugi import hook
from opendaisugi.cli import app
from opendaisugi.config import Config, save_config
from opendaisugi.hook import claude_prompts, is_placeholder_task, pointer_task, resolve_pointer
from opendaisugi.journal import Journal


@pytest.fixture(autouse=True)
def _a_local_model(monkeypatch):
    """These tests are about distilling, not about which model may see a
    task: the tend's model counts as local (tests/test_model_locality.py
    and test_pathway_model_view.py test that rule)."""
    import opendaisugi.distiller as _dist

    monkeypatch.setattr(_dist, "_model_is_local", lambda model, data_dir=None: True)


runner = CliRunner()


@pytest.fixture(autouse=True)
def _home(tmp_path, monkeypatch):
    monkeypatch.setenv("HOME", str(tmp_path))
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path))


def _projects(tmp_path: Path) -> Path:
    return tmp_path / ".claude" / "projects" / "-work-proj"


def _at(hms: str) -> float:
    return datetime.fromisoformat(f"2026-11-14T{hms}+00:00").timestamp()


def _ts(hms: str) -> str:
    return f"2026-11-14T{hms}.000Z"


def _user(hms: str, content, **extra) -> dict:
    return {
        "type": "user",
        "timestamp": _ts(hms),
        "message": {"role": "user", "content": content},
        **extra,
    }


TRANSCRIPT = [
    _user("10:00:00", "fix the reader page count"),
    {
        "type": "assistant",
        "timestamp": _ts("10:00:02"),
        "message": {
            "content": [
                {"type": "tool_use", "id": "t1", "name": "Bash", "input": {"command": "ls x"}}
            ]
        },
    },
    _user("10:00:04", [{"type": "tool_result", "tool_use_id": "t1", "content": "ok"}]),
    _user("10:01:00", "meta words", isMeta=True),
    _user("10:02:00", "a sidechain prompt", isSidechain=True),
    _user("10:03:00", "<command-name>/clear</command-name>"),
    _user("10:04:00", "<system-reminder>hook text</system-reminder>"),
    _user("10:05:00", "<task-notification>a helper ended</task-notification>"),
    _user("10:06:00", [{"type": "text", "text": "   "}]),
    _user(
        "10:10:00",
        [
            {
                "type": "text",
                "text": (
                    '<cross-session-message from="uds:/tmp/x.sock" from-name="steward">\n'
                    "write the tend page\n</cross-session-message>\n\nThis came from another Claude session"
                ),
            }
        ],
    ),
    {"type": "summary", "summary": "not a row of the chat"},
    "not an object",
]


def _write_transcript(path: Path, rows=TRANSCRIPT) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(
        "".join((json.dumps(r) if not isinstance(r, str) else r) + "\n" for r in rows) + "{broken\n"
    )
    return path


def _write_capture(root: Path, sid: str, transcript: Path | None) -> None:
    root.mkdir(parents=True, exist_ok=True)
    recs = [
        {
            "captured_at": _at("10:00:01"),
            "tool_name": "Bash",
            "step_type": "shell",
            "command": "ls x",
        },
        {
            "captured_at": _at("10:00:30"),
            "tool_name": "Read",
            "step_type": "file_read",
            "path": "/work/a.py",
        },
        {
            "captured_at": _at("10:10:05"),
            "tool_name": "Bash",
            "step_type": "shell",
            "command": "git status",
        },
    ]
    with (root / f"{sid}.jsonl").open("w") as f:
        for r in recs:
            r = {**r, "session_id": sid}
            if transcript is not None:
                r["transcript_path"] = str(transcript)
            f.write(json.dumps(r) + "\n")


def _auto_tend(dd: Path):
    res = runner.invoke(
        app,
        [
            "hook",
            "auto-tend",
            "--data-dir",
            str(dd),
            "--captures-root",
            str(dd / "captures"),
            "--skip-distill",
            "--force",
        ],
    )
    assert res.exit_code == 0, res.output
    return res


def _traces(dd: Path) -> list[tuple[str, list]]:
    j = Journal(data_dir=dd)
    out = []
    for tid, task in sqlite3.connect(j._db_path).execute(
        "SELECT id, task FROM traces ORDER BY rowid"
    ):
        rec = j.load_trace(tid)
        out.append(
            (
                task,
                [
                    (s.type, getattr(s, "command", None) or getattr(s, "path", None))
                    for s in rec.plan.steps
                ],
            )
        )
    return out


def test_the_prompts_of_a_claude_transcript(tmp_path):
    t = _write_transcript(tmp_path / "t.jsonl")
    assert claude_prompts(t) == [
        (_at("10:00:00"), "fix the reader page count"),
        (_at("10:10:00"), "write the tend page"),
    ]


def test_a_missing_transcript_has_no_prompts(tmp_path):
    assert claude_prompts(tmp_path / "gone.jsonl") == []


def test_the_placeholder_task():
    assert is_placeholder_task("captured session 3f2a-9c")
    assert not is_placeholder_task("captured session of the reader work")
    assert not is_placeholder_task("fix the reader")


def _no_prompt_text_stored(dd: Path) -> None:
    for f in dd.rglob("*"):
        if f.is_file():
            body = f.read_bytes()
            for words in (b"fix the reader page count", b"write the tend page"):
                assert words not in body, (f, words)


def test_auto_tend_cuts_a_session_at_its_prompts(tmp_path):
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    _write_capture(tmp_path / "captures", "s1", _write_transcript(_projects(tmp_path) / "s1.jsonl"))
    res = _auto_tend(tmp_path)
    assert "converted 1 sessions" in res.output
    assert _traces(tmp_path) == [
        ("captured session s1 prompt 0", [("shell", "ls x"), ("file_read", "/work/a.py")]),
        ("captured session s1 prompt 1", [("shell", "git status")]),
    ]
    # The pointer resolves to the prompt, in memory; the store holds none.
    assert resolve_pointer("captured session s1 prompt 0") == "fix the reader page count"
    assert resolve_pointer("captured session s1 prompt 1") == "write the tend page"
    assert resolve_pointer("captured session s1 prompt 2") is None
    _no_prompt_text_stored(tmp_path / "journal")
    assert Journal(data_dir=tmp_path).is_session_converted("s1")
    # A second run converts nothing.
    _auto_tend(tmp_path)
    assert len(_traces(tmp_path)) == 2


def test_a_session_with_no_transcript_keeps_one_placeholder_trace(tmp_path):
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    _write_capture(tmp_path / "captures", "s1", None)
    _auto_tend(tmp_path)
    ((task, steps),) = _traces(tmp_path)
    assert task == "captured session s1" and len(steps) == 3


def test_a_placeholder_conversion_is_redone_once_the_prompts_are_there(tmp_path):
    """The catch-up's 155 sessions were converted as placeholders; the next
    auto-tend converts each again by its prompts, once."""
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    transcript = _projects(tmp_path) / "s1.jsonl"
    _write_capture(tmp_path / "captures", "s1", transcript)
    _auto_tend(tmp_path)  # the transcript is not there yet: a placeholder
    assert [t for t, _ in _traces(tmp_path)] == ["captured session s1"]
    _write_transcript(transcript)
    _auto_tend(tmp_path)
    assert [t for t, _ in _traces(tmp_path)] == [
        "captured session s1",
        pointer_task("s1", 0),
        pointer_task("s1", 1),
    ]
    _auto_tend(tmp_path)
    assert len(_traces(tmp_path)) == 3


@pytest.mark.parametrize("where", ["outside", "link out", "another session", "too big"])
def test_a_transcript_is_read_only_from_its_own_place(tmp_path, monkeypatch, where):
    """O42's rule, in the oracle: a transcript under ~/.claude/projects,
    named for its own session, under the size cap. Anything else is no
    cut, and the session stays one placeholder trace."""
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    if where == "outside":
        t = _write_transcript(tmp_path / "elsewhere" / "s1.jsonl")
    elif where == "link out":
        real = _write_transcript(tmp_path / "elsewhere" / "s1.jsonl")
        t = _projects(tmp_path) / "s1.jsonl"
        t.parent.mkdir(parents=True, exist_ok=True)
        t.symlink_to(real)
    elif where == "another session":
        t = _write_transcript(_projects(tmp_path) / "s2.jsonl")
    else:
        t = _write_transcript(_projects(tmp_path) / "s1.jsonl")
        monkeypatch.setattr(hook, "TRANSCRIPT_MAX_BYTES", 10)
    _write_capture(tmp_path / "captures", "s1", t)
    _auto_tend(tmp_path)
    assert [task for task, _ in _traces(tmp_path)] == ["captured session s1"]
    assert resolve_pointer("captured session s1 prompt 0") is None


def test_a_planted_home_gives_no_prompt(tmp_path, monkeypatch):
    """The warden's home is the password database's, never $HOME (security
    distill-pointers Medium): a process that sets HOME cannot feed a tend
    planted prompts, nor cut a session at them."""
    planted = tmp_path / "planted"
    _write_transcript(planted / ".claude" / "projects" / "x" / "s1.jsonl")
    monkeypatch.setenv("HOME", str(planted))
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path / "real"))
    assert resolve_pointer("captured session s1 prompt 0") is None
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    _write_capture(tmp_path / "captures", "s1", planted / ".claude" / "projects" / "x" / "s1.jsonl")
    _auto_tend(tmp_path)
    assert [task for task, _ in _traces(tmp_path)] == ["captured session s1"]

    # With no entry in the password database, nothing passes.
    def _no_entry():
        raise KeyError("no such uid")

    monkeypatch.setattr("opendaisugi.userhome._lookup", _no_entry)
    monkeypatch.setenv("HOME", str(planted))
    assert resolve_pointer("captured session s1 prompt 0") is None


def test_a_pointer_names_only_a_plain_session():
    assert resolve_pointer("captured session ../x prompt 0") is None
    assert resolve_pointer("captured session * prompt 0") is None
    assert resolve_pointer("fix the reader") is None
    assert not is_placeholder_task(pointer_task("s1", 0))


def _seed(journal, task: str, command: str = "find /tmp"):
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


@pytest.mark.asyncio
async def test_tend_leaves_out_placeholder_traces(tmp_path, monkeypatch):
    from opendaisugi import distiller as dist_mod
    from opendaisugi.distiller import Distiller, GeneralizedTemplate
    from opendaisugi.pathway_store import PathwayStore

    journal = Journal(data_dir=tmp_path)
    store = PathwayStore(tmp_path / "pathways.db")
    real = [_seed(journal, f"tidy temp files {i}") for i in range(3)]
    for i in range(3):
        _seed(journal, f"captured session sess-{i}", "git status")
    distiller = Distiller(journal=journal, pathway_store=store, model="m", min_traces=3)
    monkeypatch.setattr(distiller, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(distiller, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))

    async def _describe(*, plan, envelope, pitfalls, model):
        return GeneralizedTemplate(task_description="tidy temp files", plan_template=plan)

    monkeypatch.setattr(dist_mod, "_generalize_template", _describe)
    report = await distiller.tend()
    assert report.created == 1, report.warnings
    (pathway,) = store.list_all()
    assert sorted(pathway.source_trace_ids) == sorted(real)
    assert "tend: left out 3 captured-session trace(s) with no task text." in report.warnings


@pytest.mark.asyncio
async def test_tend_with_only_placeholder_traces_distils_nothing(tmp_path, monkeypatch):
    from opendaisugi.distiller import Distiller
    from opendaisugi.pathway_store import PathwayStore

    journal = Journal(data_dir=tmp_path)
    for i in range(4):
        _seed(journal, f"captured session sess-{i}")
    distiller = Distiller(
        journal=journal, pathway_store=PathwayStore(tmp_path / "p.db"), model="m", min_traces=3
    )
    monkeypatch.setattr(distiller, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(distiller, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    report = await distiller.tend()
    assert report.created == 0
    assert report.warnings[0] == "tend: left out 4 captured-session trace(s) with no task text."
    assert distiller.count_candidates() == 0
