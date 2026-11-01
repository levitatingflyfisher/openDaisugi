"""`daisugi job`: the commands, their output and their exit codes."""

from __future__ import annotations

import json

import yaml
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.config import Config, load_config, save_config
from tests._job_kit import add_numbers, edit_job, three_step_job
from tests.test_job_improve import DAYS, GOOD, META_MARK, PROMOTED, ready_job
from tests.test_job_run import DAY, human_job

runner = CliRunner()


def fake_model(monkeypatch):
    calls = []

    def call(model, prompt, tools):
        calls.append(model)
        if META_MARK in prompt:
            return json.dumps({"source": GOOD})
        return json.dumps(add_numbers(prompt))

    monkeypatch.setattr("opendaisugi.job.run.default_model_call", call)
    return calls


def invoke(tmp_path, *args):
    return runner.invoke(app, ["job", *args, "--data-dir", str(tmp_path / "data-home")])


def test_self_improve_is_a_config_field_and_off_by_default(tmp_path):
    assert Config().self_improve is False
    assert load_config(tmp_path / "none.yaml").self_improve is False
    save_config(Config(), tmp_path / "config.yaml")
    assert yaml.safe_load((tmp_path / "config.yaml").read_text())["self_improve"] is False


def test_validate(tmp_path):
    job = three_step_job(tmp_path)
    got = runner.invoke(app, ["job", "validate", str(job)])
    assert got.exit_code == 0, got.output
    assert got.output.splitlines() == [
        "demo: 3 steps (2 script, 1 llm, 0 human)",
        "  1. gather (script)",
        "  2. judge (llm)",
        "  3. publish (script)",
        "OK",
    ]
    (job / "scripts/gather.sh").unlink()
    got = runner.invoke(app, ["job", "validate", str(job)])
    assert got.exit_code == 1
    assert got.output.splitlines()[-2:] == [
        "  PROBLEM gather: script not found: scripts/gather.sh",
        "1 problem",
    ]


def test_run_answer_and_runs(tmp_path, monkeypatch):
    calls = fake_model(monkeypatch)
    job = human_job(tmp_path)
    save_config(Config(model="fake/configured"), tmp_path / "data-home/config.yaml")
    got = invoke(tmp_path, "run", str(job), "--date", DAY)
    assert got.exit_code == 0, got.output
    lines = got.output.splitlines()
    assert lines[0] == f"Run 0001 of demo for {DAY}: waiting"
    assert [ln.split()[:3] for ln in lines[1:5]] == [
        ["gather", "script", "ok"],
        ["judge", "llm", "ok"],
        ["approve", "human", "waiting"],
        ["publish", "script", "blocked"],
    ]
    assert "Waiting: approve: Publish this sum?" in lines
    assert f"Answer: daisugi job answer {job} 0001 --step approve --yes" in lines
    assert calls == ["fake/configured"]

    got = invoke(tmp_path, "runs", str(job))
    assert got.exit_code == 0
    assert got.output.split()[:9] == [
        "0001",
        DAY,
        "waiting",
        "4",
        "steps,",
        "2",
        "done,",
        "0",
        "failed,",
    ]

    got = invoke(tmp_path, "answer", str(job), "0001", "--step", "approve", "--yes")
    assert got.exit_code == 0, got.output
    assert got.output.splitlines()[0] == f"Run 0001 of demo for {DAY}: succeeded"

    got = invoke(tmp_path, "runs", str(job), "--json")
    rows = json.loads(got.output)
    assert rows[0]["status"] == "succeeded" and rows[0]["steps"] == 4

    got = invoke(tmp_path, "answer", str(job), "0001", "--step", "approve", "--yes")
    assert got.exit_code == 2
    assert got.output.strip() == "step approve of run 0001 is not waiting"


def test_run_exit_codes(tmp_path, monkeypatch):
    fake_model(monkeypatch)
    job = three_step_job(tmp_path)
    save_config(Config(model="fake/configured"), tmp_path / "data-home/config.yaml")
    # A failing script: exit 1.
    got = invoke(tmp_path, "run", str(job), "--date", DAY, "--from", "publish")
    assert got.exit_code == 1, got.output
    assert got.output.splitlines()[0] == f"Run 0001 of demo for {DAY}: failed"
    # Outside the envelope: exit 2.
    edit_job(job, lambda d: d["steps"][0].update(run="scripts/publish.sh {date}"))
    (job / "envelope.yaml").write_text(
        yaml.safe_dump(
            {
                "generated_by": "t",
                "task": "t",
                "permissions": {"shell": True, "shell_allowlist": ["scripts/gather.sh"]},
            }
        )
    )
    got = invoke(tmp_path, "run", str(job), "--date", DAY)
    assert got.exit_code == 2, got.output
    assert got.output.splitlines()[0] == f"Run 0002 of demo for {DAY}: rejected"
    # Not a job: exit 2 and the problems.
    got = invoke(tmp_path, "run", str(tmp_path / "nowhere"))
    assert got.exit_code == 2 and "job.yaml is missing" in got.output


def test_improve_does_nothing_while_the_setting_is_off(tmp_path, monkeypatch):
    calls = fake_model(monkeypatch)
    job = ready_job(tmp_path)
    save_config(Config(model="fake/configured"), tmp_path / "data-home/config.yaml")
    for day in DAYS[:5]:
        assert invoke(tmp_path, "run", str(job), "--date", day).exit_code == 0
    before = (job / "job.yaml").read_text()
    got = invoke(tmp_path, "improve", str(job))
    assert got.exit_code == 0
    assert got.output.strip() == "self_improve is off. Nothing was done."
    assert (job / "job.yaml").read_text() == before and len(calls) == 5


def test_improve_promotes_when_the_setting_is_on(tmp_path, monkeypatch):
    calls = fake_model(monkeypatch)
    job = ready_job(tmp_path)
    save_config(Config(model="fake/configured"), tmp_path / "data-home/config.yaml")
    for day in DAYS[:5]:
        invoke(tmp_path, "run", str(job), "--date", day)
    save_config(
        Config(model="fake/configured", self_improve=True), tmp_path / "data-home/config.yaml"
    )
    got = invoke(tmp_path, "improve", str(job))
    assert got.exit_code == 0, got.output
    assert got.output.splitlines() == [
        f"judge: promoted to {PROMOTED}: replayed 5 runs (the file before it is job.yaml.1)",
        "meta-convert: write-script: 1 of the 5 runs it needs",
    ]
    assert len(calls) == 6
    # With the setting on, a run ends with the same check.
    got = invoke(tmp_path, "run", str(job), "--date", DAYS[5])
    assert got.exit_code == 0 and len(calls) == 6
