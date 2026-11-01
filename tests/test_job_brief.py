"""The first real job, the daily brief, under `daisugi job`.

The brief's own folder (its sources, scripts, prompts and stored data) is
not in this repo. The job file and the envelope are, as a fixture. The test
that runs the scripts takes the folder from ``DAISUGI_BRIEF_JOB`` and is
skipped without it:

    DAISUGI_BRIEF_JOB=<the brief's job folder> pytest tests/test_job_brief.py
"""

from __future__ import annotations

import json
import os
import shutil
import sys
from pathlib import Path

import pytest

from opendaisugi.job.run import run_job
from opendaisugi.job.spec import load_job, step_order, validate_job
from tests._job_kit import envelope, options, script, write

FIXTURE = Path(__file__).parent / "fixtures" / "jobs" / "daily-brief"
TRIAL = "2026-11-16-dryrun"  # a Monday, so the weekly step is due


def test_the_briefs_job_file_reads_with_no_problem():
    job, problems = load_job(FIXTURE)
    assert problems == []
    assert job.name == "daily-brief"
    assert [(s.id, s.kind) for s in step_order(job)] == [
        ("fetch", "script"),
        ("filter", "script"),
        ("choose", "llm"),
        ("charts", "script"),
        ("trends", "llm"),
        ("check", "script"),
        ("format", "script"),
        ("post", "script"),
        ("collect-new-names", "script"),
        ("new-names", "human"),
    ]
    assert job.step("choose").foreach == "data/{date}/candidates/*.jsonl"
    assert job.step("trends").days == ["mon"]
    assert job.step("fetch").network and job.step("fetch").dry_run == "skip"


def test_a_step_that_uses_the_network_needs_an_envelope_that_allows_it(tmp_path):
    job = tmp_path / "net"
    script(job, "scripts/get.sh", "touch got\n")
    envelope(job, ["scripts/get.sh"])
    write(
        job / "job.yaml",
        "name: net\nsteps:\n  - id: get\n    kind: script\n    run: scripts/get.sh\n"
        "    network: true\n",
    )
    assert validate_job(job) == [
        "get: outside the envelope: the step uses the network and the envelope does not allow it"
    ]
    got = run_job(job, date="2026-11-16", dry_run=True, options=options(tmp_path))
    assert got.status == "rejected" and not (job / "got").exists()
    write(
        job / "envelope.yaml",
        "generated_by: test\ntask: t\npermissions:\n  shell: true\n"
        "  shell_allowlist: [scripts/get.sh]\n  network: true\n",
    )
    assert validate_job(job) == []
    assert run_job(job, date="2026-11-16", options=options(tmp_path)).status == "succeeded"


@pytest.fixture
def brief(tmp_path, monkeypatch):
    source = os.environ.get("DAISUGI_BRIEF_JOB")
    if not source:
        pytest.skip("DAISUGI_BRIEF_JOB does not name the brief's job folder")
    job = tmp_path / "daily-brief"
    shutil.copytree(source, job, ignore=shutil.ignore_patterns("__pycache__", "runs"))
    shutil.copy(FIXTURE / "job.yaml", job / "job.yaml")
    shutil.copy(FIXTURE / "envelope.yaml", job / "envelope.yaml")
    # The scripts start with `uv run --script`. A stand-in `uv` hands them
    # to this interpreter, so the test needs no network and no uv.
    shim = tmp_path / "bin" / "uv"
    write(
        shim,
        f'#!/bin/sh\n[ "$1" = run ] && shift\n[ "$1" = --script ] && shift\n'
        f'exec "{sys.executable}" "$@"\n',
        mode=0o755,
    )
    monkeypatch.setenv("PATH", f"{shim.parent}{os.pathsep}{os.environ['PATH']}")
    return job


def test_the_brief_job_validates(brief):
    assert validate_job(brief) == []


def test_the_brief_job_dry_runs_its_scripts_with_stand_ins_for_its_llm_steps(brief, tmp_path):
    def no_model(model, prompt, tools):
        raise AssertionError("a dry run makes no model call")

    before = (brief / f"data/{TRIAL}/raw.jsonl").read_bytes()
    stand_ins = sorted(p.stem for p in (brief / f"data/{TRIAL}/chosen").glob("*.json"))
    assert stand_ins, "the brief's dry-run data has stand-ins for the choose step"
    got = run_job(brief, date=TRIAL, dry_run=True, options=options(tmp_path, no_model))
    by = {s["step"]: s for s in got.steps}
    logs = {p.name: p.read_text() for p in (brief / "runs" / got.id / "logs").glob("*.log")}
    assert got.status == "waiting", (got, logs)
    # fetch and post would use the network: a dry run does not run them.
    assert by["fetch"]["status"] == "stand-in"
    assert (brief / f"data/{TRIAL}/raw.jsonl").read_bytes() == before
    assert by["post"]["status"] == "skipped"
    # The llm steps made no call: choose took its stand-ins, trends has none.
    choose = {i["item"]: i["status"] for i in by["choose"]["items"]}
    assert by["choose"]["status"] == "stand-in"
    assert {k for k, v in choose.items() if v == "stand-in"} == set(stand_ins)
    assert by["trends"]["status"] == "skipped"
    # Every other script ran, under the envelope, and passed.
    for step in ("filter", "charts", "check", "format", "collect-new-names"):
        assert by[step]["status"] == "ok" and by[step]["exit"] == 0, (step, by[step], logs)
    assert json.loads((brief / f"data/{TRIAL}/check.json").read_text())["pass"] is True
    assert (brief / f"data/{TRIAL}/brief.md").stat().st_size > 0
    # The run stops at the question to the owner.
    assert by["new-names"]["status"] == "waiting"
    waiting = json.loads((brief / "runs" / got.id / "waiting.json").read_text())
    assert waiting["steps"][0]["output"] == f"data/{TRIAL}/owner-answer.json"
