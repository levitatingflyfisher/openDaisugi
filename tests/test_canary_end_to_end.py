"""Two canaries, end to end (security rounds 2 and 3, 14 Nov 2026).

PROMPT is the owner's prompt in three captured sessions. COMMAND is in the
agent's commands, as agents quote a prompt in commit messages and
searches. auto-tend cuts the sessions at the prompt and tend distils them
with a local model. Then, by construction:

- PROMPT is in no store at all: not the journal's files, not its index,
  not the pathway rows, not the local table. Tasks are pointers.
- COMMAND is only where the commands as captured live: the journal and the
  local table. The pathway rows hold the allow-listed view.
- Neither reaches any MCP tool's answer, any export format, the registry
  bundle and its history, or any request a remote model gets; and the
  embedding drawn from the prompts never leaves the box.
"""

from __future__ import annotations

import hashlib
import json
import sqlite3
import subprocess
from datetime import datetime
from pathlib import Path
from typing import Any

import numpy as np
import pytest
from typer.testing import CliRunner

from opendaisugi import Daisugi
from opendaisugi.config import Config, save_config
from opendaisugi.distiller import _generalize_template as _REAL_GENERALIZE
from opendaisugi.journal import Journal
from opendaisugi.pathway_store import PathwayStore

PROMPT = "zebra-quokka-7731"
COMMAND = "heron-ibex-4402"
runner = CliRunner()


def _at(hms: str) -> float:
    return datetime.fromisoformat(f"2026-11-14T{hms}+00:00").timestamp()


def _session(root: Path, projects: Path, sid: str) -> None:
    t = projects / f"{sid}.jsonl"
    t.parent.mkdir(parents=True, exist_ok=True)
    row = {
        "type": "user",
        "timestamp": "2026-11-14T10:00:00.000Z",
        "message": {"role": "user", "content": f"please file the {PROMPT} notes"},
    }
    t.write_text(json.dumps(row) + "\n")
    root.mkdir(parents=True, exist_ok=True)
    recs = [
        {
            "captured_at": _at("10:00:01"),
            "tool_name": "Bash",
            "step_type": "shell",
            "command": f"git commit -m 'file the {COMMAND} notes'",
        },
        {
            "captured_at": _at("10:00:02"),
            "tool_name": "Read",
            "step_type": "file_read",
            "path": f"/work/proj/notes-{COMMAND}.txt",
        },
        {
            "captured_at": _at("10:00:03"),
            "tool_name": "WebFetch",
            "step_type": "network",
            "url": f"https://example.com/search?q={COMMAND}",
        },
    ]
    with (root / f"{sid}.jsonl").open("w") as f:
        for r in recs:
            f.write(json.dumps({**r, "session_id": sid, "transcript_path": str(t)}) + "\n")


def _text_vector(text: str) -> list[float]:
    h = hashlib.sha256(text.encode()).digest()
    return [b / 255 for b in h[:4]]


class _Model:
    def encode(self, texts, convert_to_numpy=True):
        return np.ones((len(texts), 4))


@pytest.fixture
def floor(tmp_path, monkeypatch) -> dict[str, Any]:
    from opendaisugi import _search
    from opendaisugi import distiller as dist_mod
    from opendaisugi.cli import app
    from opendaisugi.distiller import Distiller

    monkeypatch.setenv("HOME", str(tmp_path))
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path))
    monkeypatch.setattr(_search, "_get_model", lambda: _Model())
    dd = tmp_path / "data"
    dd.mkdir()
    save_config(Config(auto_tend=True), dd / "config.yaml")
    for i in range(3):
        _session(dd / "captures", tmp_path / ".claude" / "projects" / "-work-proj", f"s{i}")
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
    journal = Journal(data_dir=dd)
    with sqlite3.connect(journal._db_path) as con:
        for (tid,) in list(con.execute("SELECT id FROM traces")):
            con.execute(
                "UPDATE traces SET run_id = ?, run_status = 'succeeded' WHERE id = ?",
                (f"run_{tid}", tid),
            )
    store = PathwayStore(dd / "pathways.db")
    d = Distiller(journal=journal, pathway_store=store, model="ollama/local", min_traces=3)
    seen: list[str] = []

    def embed(tasks):
        seen.extend(tasks)
        return np.array([_text_vector(t) for t in tasks])

    monkeypatch.setattr(d, "_embed_tasks", embed)
    monkeypatch.setattr(d, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    monkeypatch.setattr(dist_mod, "_model_is_local", lambda model, data_dir=None: True)
    import asyncio

    report = asyncio.run(d.tend())
    assert report.created == 1, report.warnings
    # The local tend saw the prompts, in memory.
    assert any(PROMPT in t for t in seen)
    (pathway,) = store.list_all()
    return {"dd": dd, "store": store, "journal": journal, "pathway": pathway, "tmp": tmp_path}


def _absent(what: str, value: Any, *canaries: str) -> None:
    text = value if isinstance(value, str) else json.dumps(value, default=str)
    for c in canaries or (PROMPT, COMMAND):
        assert c not in text, f"{c} reached {what}"


def _bytes_of(folder: Path) -> dict[str, bytes]:
    return {str(f): f.read_bytes() for f in folder.rglob("*") if f.is_file()}


def test_the_stores_hold_no_prompt_and_commands_only_locally(floor):
    dd = floor["dd"]
    for name, body in _bytes_of(dd / "journal").items():
        assert PROMPT.encode() not in body, f"the prompt is in {name}"
    main = (dd / "pathways.db").read_bytes()
    local = (dd / "pathways_local.db").read_bytes()
    assert PROMPT.encode() not in main and PROMPT.encode() not in local
    assert COMMAND.encode() not in main, "a command reached the pathway rows"
    assert COMMAND.encode() in local, "the local body lost its runnable commands"
    assert any(COMMAND.encode() in b for b in _bytes_of(dd / "journal").values())


def _values(obj: Any, key: str):
    if isinstance(obj, dict):
        for k, v in obj.items():
            if k == key:
                yield v
            yield from _values(v, key)
    elif isinstance(obj, list):
        for v in obj:
            yield from _values(v, key)


@pytest.mark.asyncio
async def test_no_mcp_tool_answer_holds_a_canary_or_an_embedding(floor):
    pytest.importorskip("mcp")
    from opendaisugi.mcp_server import build_server
    from opendaisugi.models import Envelope, Permission
    from opendaisugi.pathway import PathwayMatch

    store, pathway = floor["store"], floor["pathway"]

    class _Match(PathwayStore):
        def __init__(self):
            # The real store's file: run_plan by id reads the local body beside it.
            self._db_path = store._db_path

        def get(self, pathway_id):
            return store.get(pathway_id)

        def find(self, task, *, threshold=None):
            return PathwayMatch(pathway=pathway, similarity=0.9)

        def list_all(self):
            return store.list_all()

        def stats(self):
            return store.stats()

    d = Daisugi(data_dir=floor["dd"], cache=False, pathway_store=_Match())
    server = build_server(d)
    env = Envelope(
        generated_by="t",
        task="x",
        permissions=Permission(
            shell=True,
            shell_allowlist=["git"],
            file_read=["/work/**"],
            network=True,
            network_hosts=["example.com"],
        ),
    )
    calls = [
        ("find_pathway", {"task": PROMPT}),
        ("list_pathways", {}),
        ("recall", {"task": "file notes", "envelope": env.model_dump(mode="json")}),
        ("recent_runs", {"limit": 50}),
        ("pathway_stats", {}),
    ]
    for t in floor["journal"].list_successful_traces():
        calls.append(("receipts_for_run", {"run_id": f"run_{t.trace_id}"}))
    # Recall by id: the handle names the pathway, and run_plan runs its local
    # body. Neither answer holds the commands as captured.
    calls.append(
        (
            "run_plan",
            {"pathway_id": pathway.id, "envelope": env.model_dump(mode="json"), "task": PROMPT},
        )
    )
    answers = {}
    for name, args in calls:
        _, out = await server.call_tool(name, args)
        answers[name] = out
        _absent(f"MCP {name}", out)
        for found in _values(out, "task_embedding"):
            assert found in ([], None), f"MCP {name} carried an embedding"
    assert answers["recall"]["hit"] is True and answers["recall"]["pathway_id"] == pathway.id
    assert answers["find_pathway"]["hit"] is True
    ran = answers["run_plan"]
    assert ran["status"] == "succeeded" and len(ran["steps"]) == 3, ran
    # The run did use the commands as captured: its journal holds them.
    trace = floor["journal"].load_trace(floor["journal"].list_recent(limit=1)[0].id)
    assert COMMAND in trace.plan.model_dump_json()
    assert PROMPT not in trace.plan.model_dump_json()


@pytest.mark.parametrize("fmt", ["json", "skill", "md", "mermaid", "smtlib"])
def test_no_export_holds_a_canary_or_the_prompt_vector(floor, fmt):
    from opendaisugi.cli import app

    out = floor["tmp"] / f"out.{fmt}"
    res = runner.invoke(
        app,
        [
            "pathways",
            "export",
            floor["pathway"].id,
            str(out),
            "--format",
            fmt,
            "--data-dir",
            str(floor["dd"]),
        ],
    )
    assert res.exit_code == 0, res.output
    text = out.read_text()
    _absent(f"the {fmt} export", text)
    if fmt == "json":
        exported = json.loads(text)["pathway"]["task_embedding"]
        assert exported != floor["pathway"].task_embedding, "the prompt-drawn vector left the box"


def test_the_registry_bundle_holds_no_canary(floor):
    pytest.importorskip("cryptography")
    from opendaisugi.cli import app
    from opendaisugi.signing import generate_keypair

    tmp = floor["tmp"]
    priv, pub = generate_keypair()
    (tmp / "k").write_text(priv)
    (tmp / "k.pub").write_text(pub)
    repo = tmp / "repo"
    repo.mkdir()
    for args in (["init", "-q"], ["config", "user.email", "t@test"], ["config", "user.name", "t"]):
        subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True)
    (repo / "pathways").mkdir()
    res = runner.invoke(
        app,
        [
            "registry",
            "publish",
            floor["pathway"].id,
            "--repo-path",
            str(repo),
            "--private-key",
            str(tmp / "k"),
            "--public-key",
            str(tmp / "k.pub"),
            "--no-push",
            "--data-dir",
            str(floor["dd"]),
        ],
    )
    assert res.exit_code == 0, res.output
    for f in (repo / "pathways").iterdir():
        _absent("the registry bundle", f.read_text())
    log = subprocess.run(
        ["git", "-C", str(repo), "log", "-p"], capture_output=True, text=True
    ).stdout
    _absent("the registry's git history", log)


@pytest.mark.asyncio
async def test_no_remote_model_request_holds_a_canary(floor, monkeypatch):
    from opendaisugi import distiller as dist_mod
    from opendaisugi.distiller import Distiller
    from opendaisugi.pathway import PathwayMatch

    sent: list[str] = []

    class _Remote:
        class chat:  # noqa: N801
            class completions:  # noqa: N801
                @staticmethod
                async def create(**kw):
                    sent.append(json.dumps(kw.get("messages"), default=str))
                    raise RuntimeError("recorded, not sent")

    monkeypatch.setattr(dist_mod, "get_model_client", lambda model: _Remote())
    monkeypatch.setattr(dist_mod, "_model_is_local", lambda model, data_dir=None: False)
    monkeypatch.setattr(dist_mod, "_generalize_template", _REAL_GENERALIZE)
    d = Distiller(
        journal=floor["journal"],
        pathway_store=PathwayStore(floor["tmp"] / "fresh.db"),
        model="anthropic/claude-x",
        min_traces=3,
    )
    monkeypatch.setattr(d, "_embed_tasks", lambda tasks: np.ones((len(tasks), 4)))
    monkeypatch.setattr(d, "_embed_plan_structures", lambda sigs: np.ones((len(sigs), 4)))
    report = await d.tend()
    assert report.created == 0
    await dist_mod.adapt_plan(
        PathwayMatch(pathway=floor["pathway"], similarity=0.9),
        "file notes",
        model="anthropic/claude-x",
        z3_timeout_ms=500,
    )
    assert sent, "no remote request was made, so the test proved nothing"
    for i, body in enumerate(sent):
        _absent(f"remote request {i}", body)
