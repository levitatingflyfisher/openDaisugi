"""Captures from a fenced pane carry the fenced origin (security condition 3).

A fenced pane's warden hook asks the resident warden, which mirrors each
allowed call into its captures root. When the caller runs inside a live
fence run (fence_runs.bound_workspace), the record says so; converting the
session writes the trace with that origin, and a pathway distilled from it
is fenced_only. A mixed session counts as fenced, and so does a record whose
origin cannot be read.
"""

from __future__ import annotations

import json

import numpy as np
import pytest

from opendaisugi.hook import capture_origin, captures_to_trace, captures_to_traces
from opendaisugi.journal import Journal
from opendaisugi.models import Envelope, Permission
from opendaisugi.warden import register_envelope, resident_call, warden_and_contract

WS = "/work/proj"


def _check(tmp_path, workspace, session="s1", command="ls"):
    root = tmp_path / "warden"
    if not (root / "envelopes").exists():
        env = Envelope(
            generated_by="t", task="t", permissions=Permission(shell_allowlist=["ls", "find"])
        )
        register_envelope(env, root=root)
    payload = json.dumps(
        {"tool_name": "bash", "tool_input": {"command": command}, "session_id": session}
    ).encode()
    with resident_call(workspace=workspace):
        warden_and_contract(payload, root=root, fmt="pi", captures_root=root / "captures")
    return [
        json.loads(x) for x in (root / "captures" / f"{session}.jsonl").read_text().splitlines()
    ]


def test_a_capture_from_a_fenced_caller_is_stamped(tmp_path):
    (rec,) = _check(tmp_path, WS)
    assert rec["origin"] == {"fenced": True, "workspace": WS}
    assert list(rec)[-1] == "origin"


def test_a_capture_from_an_unfenced_caller_is_not(tmp_path):
    (rec,) = _check(tmp_path, None)
    assert "origin" not in rec


@pytest.mark.parametrize(
    "origins,want",
    [
        ([None, None], None),
        ([{"fenced": True, "workspace": WS}], {"fenced": True, "workspace": WS}),
        ([None, {"fenced": True, "workspace": WS}], {"fenced": True, "workspace": WS}),  # mixed
        (["odd"], {"fenced": True}),  # an origin that cannot be read
        ([{"workspace": 5}], {"fenced": True}),
        ([{"fenced": False}], None),
    ],
)
def test_the_session_origin(origins, want):
    recs = [{"step_type": "shell", "command": "ls"} for _ in origins]
    for r, o in zip(recs, origins, strict=True):
        if o is not None:
            r["origin"] = o
    assert capture_origin(recs) == want


def _session(tmp_path, origins):
    path = tmp_path / "s1.jsonl"
    lines = []
    for i, o in enumerate(origins):
        r = {
            "captured_at": 1.0 + i,
            "session_id": "s1",
            "tool_name": "bash",
            "step_type": "shell",
            "command": "find /tmp -name x",
        }
        if o is not None:
            r["origin"] = o
        lines.append(json.dumps(r))
    path.write_text("\n".join(lines) + "\n")
    return path


def test_conversion_carries_the_origin_into_the_trace(tmp_path):
    j = Journal(data_dir=tmp_path / "data")
    path = _session(tmp_path, [None, {"fenced": True, "workspace": WS}])
    tid = captures_to_trace(path, j)
    assert j.load_trace(tid).origin == {"fenced": True, "workspace": WS}
    (tid2,) = captures_to_traces(path, j)
    assert j.load_trace(tid2).origin == {"fenced": True, "workspace": WS}
    plain = _session(tmp_path, [None])
    assert j.load_trace(captures_to_trace(plain, j)).origin is None


@pytest.mark.asyncio
async def test_a_pathway_from_fenced_captures_is_fenced_only(tmp_path, monkeypatch):
    import opendaisugi.distiller as dist
    from opendaisugi.distiller import Distiller
    from opendaisugi.pathway_store import PathwayStore

    monkeypatch.setattr(dist, "_model_is_local", lambda model, data_dir=None: True)
    data = tmp_path / "data"
    j = Journal(data_dir=data)
    for i in range(3):
        sid = f"s{i}"
        for _ in range(2):
            _check(tmp_path, WS if i == 1 else None, session=sid, command="find /tmp -name x")
        captures_to_trace(
            tmp_path / "warden" / "captures" / f"{sid}.jsonl",
            j,
            task="find x in tmp",
        )
    store = PathwayStore(data / "pathways.db")
    d = Distiller(journal=j, pathway_store=store, model="m", min_traces=3)
    monkeypatch.setattr(d, "_embed_tasks", lambda t: np.ones((len(t), 4)))
    monkeypatch.setattr(d, "_embed_plan_structures", lambda s: np.ones((len(s), 4)))
    report = await d.tend()
    assert report.created == 1, report.warnings
    (p,) = store.list_all()
    assert p.fenced_only is True
