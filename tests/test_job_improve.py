"""Promotion and demotion: an llm step that repeats becomes a script, and a
promoted script that fails goes back. All of it is off unless
``self_improve`` is on."""

from __future__ import annotations

import json
import os
import subprocess

import yaml

from opendaisugi.job.improve import improve_job
from opendaisugi.job.run import load_runs, run_job
from opendaisugi.job.spec import validate_job
from tests._job_kit import (
    FakeModel,
    add_numbers,
    envelope,
    options,
    script,
    three_step_job,
)
from tests.test_job_run import foreach_job

DAYS = [f"2026-11-{d:02d}" for d in range(16, 30)]
META_MARK = "Write one Python script"
PROMOTED = "scripts/promoted/judge.py"

GOOD = """#!/usr/bin/env python3
import json, sys
out, numbers = sys.argv[1], sys.argv[2]
total = sum(int(w) for w in open(numbers).read().split())
json.dump({"total": total}, open(out, "w"))
"""
WRONG = GOOD.replace('"total": total', '"total": total + 1')


class Models(FakeModel):
    """The job's model and the meta-model in one: a prompt that asks for a
    script gets ``source``; any other gets the sum."""

    def __init__(self, source: str = GOOD):
        super().__init__(None)
        self.source = source
        self.meta_calls: list[str] = []

    def __call__(self, model, prompt, tools):
        if META_MARK in prompt:
            self.meta_calls.append(prompt)
            return json.dumps({"source": self.source})
        self.calls.append((model, prompt, tools))
        return json.dumps(add_numbers(prompt))


def ready_job(tmp_path, *, allow_promoted=True):
    job = three_step_job(tmp_path / "jobs")
    allow = ["scripts/gather.sh", "scripts/publish.sh"] + ([PROMOTED] if allow_promoted else [])
    envelope(job, allow)
    return job


def run_days(job, opts, days):
    out = []
    for day in days:
        got = run_job(job, date=day, options=opts)
        out.append(got)
    return out


def kind_of(job, step="judge"):
    doc = yaml.safe_load((job / "job.yaml").read_text())
    return next(s for s in doc["steps"] if s["id"] == step)


def test_with_the_setting_off_nothing_happens(tmp_path):
    job = ready_job(tmp_path)
    before = (job / "job.yaml").read_text()
    models = Models()
    opts = options(tmp_path, models)  # self_improve is false by default
    results = run_days(job, opts, DAYS[:6])
    assert all(r.status == "succeeded" and r.improve is None for r in results)
    report = improve_job(job, options=opts)
    assert report.off and report.lines == ["self_improve is off. Nothing was done."]
    assert models.meta_calls == []
    assert (job / "job.yaml").read_text() == before
    assert not (job / "scripts/promoted").exists()
    assert not (job.parent / "meta-convert").exists()
    assert not (job / "runs/improve.json").exists()
    assert len(models.calls) == 6


def test_after_five_same_runs_a_script_that_replays_is_swapped_in(tmp_path):
    job = ready_job(tmp_path)
    before = (job / "job.yaml").read_text()
    models = Models()
    opts = options(tmp_path, models, self_improve=True)
    early = run_days(job, opts, DAYS[:4])
    assert models.meta_calls == []
    assert early[-1].improve.lines == ["judge: 4 of the 5 runs it needs"]
    assert kind_of(job)["kind"] == "llm"

    fifth = run_days(job, opts, DAYS[4:5])[0]
    assert fifth.improve.promoted == ["judge"], fifth.improve.lines
    assert len(models.meta_calls) == 1
    step = kind_of(job)
    assert step["kind"] == "script"
    assert step["run"] == f"{PROMOTED} 'data/{{date}}/sum.json' 'data/{{date}}/numbers.txt'"
    assert step["promoted_from"] == {
        "prompt": "prompts/judge.md",
        "schema": "schemas/sum.schema.json",
        "at_run": "0005",
        "meta_run": "0001",
    }
    assert "prompt" not in step and "schema" not in step
    assert os.access(job / PROMOTED, os.X_OK) and (job / PROMOTED).read_text() == GOOD
    # Not a git repo: the revision before the swap is kept beside the file.
    assert (job / "job.yaml.1").read_text() == before
    assert validate_job(job) == []
    assert not (job / "runs/replay").exists(), "replay scratch is removed"

    # The meta-model saw the step's prompt, its schema and the stored pairs.
    asked = models.meta_calls[0]
    assert "Add the numbers. SECRET-PROMPT-TEXT" in asked
    assert '\\"total\\"' in asked or '"total"' in asked
    assert asked.count("3 4") >= 5

    # The promotion is a run of the meta-job, with its steps, and a trace.
    meta = job.parent / "meta-convert"
    assert validate_job(meta) == []
    runs = load_runs(meta)
    assert len(runs) == 1
    run = runs[0]
    assert run["job"] == "meta-convert" and run["purpose"] == "promotion"
    assert run["target"] == {"job": "demo", "step": "judge"}
    assert [(s["step"], s["kind"], s["status"]) for s in run["steps"]] == [
        ("write-script", "llm", "ok"),
        ("replay", "script", "ok"),
        ("swap", "script", "ok"),
    ]
    trace = yaml.safe_load(
        (tmp_path / "data-home/journal/traces" / f"{run['trace_id']}.yaml").read_text()
    )
    assert trace["job"] == "meta-convert" and trace["job_run"]["purpose"] == "promotion"
    assert trace["job_run"]["target"] == {"job": "demo", "step": "judge"}
    assert "import json" not in json.dumps(trace), "the trace holds no script text"

    # The next run uses the script: no model call, the same answer.
    sixth = run_days(job, opts, DAYS[5:6])[0]
    assert sixth.status == "succeeded"
    assert len(models.calls) == 5
    assert sixth.steps[1]["kind"] == "script" and sixth.steps[1]["validation"] == "ok"
    assert json.loads((job / f"data/{DAYS[5]}/sum.json").read_text()) == {"total": 7}


def test_a_script_that_fails_the_replay_is_not_swapped_in(tmp_path):
    job = ready_job(tmp_path)
    before = (job / "job.yaml").read_text()
    models = Models(WRONG)
    opts = options(tmp_path, models, self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.promoted == []
    assert fifth.improve.lines == [
        "judge: not promoted: the script's output differs from the stored one (run 0001)"
    ]
    assert (job / "job.yaml").read_text() == before
    assert not (job / PROMOTED).exists() and not (job / "job.yaml.1").exists()
    run = load_runs(job.parent / "meta-convert")[0]
    assert run["status"] == "failed"
    assert [(s["step"], s["status"]) for s in run["steps"]] == [
        ("write-script", "ok"),
        ("replay", "failed"),
        ("swap", "skipped"),
    ]
    # It is not tried again at once: the step needs five new runs first.
    later = run_days(job, opts, DAYS[5:9])
    assert len(models.meta_calls) == 1
    assert later[-1].improve.lines == ["judge: tried at run 0005; waits for 1 more run"]
    run_days(job, opts, DAYS[9:10])
    assert len(models.meta_calls) == 2


def test_a_script_the_envelope_does_not_allow_is_not_swapped_in(tmp_path):
    job = ready_job(tmp_path, allow_promoted=False)
    models = Models()
    opts = options(tmp_path, models, self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.promoted == []
    assert fifth.improve.lines == [
        f"judge: not promoted: the job's envelope does not allow {PROMOTED}; "
        "add it to shell_allowlist"
    ]
    assert kind_of(job)["kind"] == "llm" and not (job / PROMOTED).exists()
    # Checked before the meta-job runs: no model call, and no try counted,
    # so once the envelope allows it the next improve promotes (the brief,
    # 18 Nov).
    assert models.meta_calls == []
    envelope(job, ["scripts/gather.sh", "scripts/publish.sh", PROMOTED])
    assert improve_job(job, options=opts).promoted == ["judge"]


def test_a_promoted_script_that_fails_twice_is_demoted(tmp_path):
    job = ready_job(tmp_path)
    models = Models()
    opts = options(tmp_path, models, self_improve=True)
    run_days(job, opts, DAYS[:5])
    assert kind_of(job)["kind"] == "script"
    script(job, PROMOTED, "exit 1\n")  # the script stops working

    sixth = run_days(job, opts, DAYS[5:6])[0]
    assert sixth.status == "failed"
    assert sixth.improve.demoted == [] and kind_of(job)["kind"] == "script"
    assert sixth.improve.lines == ["judge: the promoted script failed in 1 run; 2 demote it"]

    seventh = run_days(job, opts, DAYS[6:7])[0]
    assert seventh.status == "failed" and seventh.improve.demoted == ["judge"]
    step = kind_of(job)
    assert step["kind"] == "llm"
    assert step["prompt"] == "prompts/judge.md" and step["schema"] == "schemas/sum.schema.json"
    assert "run" not in step and "promoted_from" not in step
    assert step["note"].endswith(f"{PROMOTED} failed in runs 0006 and 0007")
    assert step["note"].startswith("demoted on ")
    assert validate_job(job) == []
    assert (job / "job.yaml.2").exists()
    meta_runs = load_runs(job.parent / "meta-convert")
    assert [r["purpose"] for r in meta_runs] == ["promotion", "demotion"]
    assert [(s["step"], s["status"]) for s in meta_runs[1]["steps"]] == [("swap", "ok")]

    # The model answers again, and the step is not promoted again at once.
    eighth = run_days(job, opts, DAYS[7:8])[0]
    assert eighth.status == "succeeded" and len(models.calls) == 6
    assert len(models.meta_calls) == 1
    assert eighth.improve.lines == ["judge: tried at run 0007; waits for 4 more runs"]


def test_in_a_git_repo_the_swap_is_a_commit(tmp_path):
    job = ready_job(tmp_path)

    def git(*args):
        return subprocess.run(
            ["git", "-C", str(job), *args], check=True, capture_output=True, text=True
        ).stdout

    git("init", "-q")
    git("config", "user.name", "Test")
    git("config", "user.email", "test@example.invalid")
    git("config", "commit.gpgsign", "false")
    git("add", "job.yaml", "envelope.yaml", "scripts", "prompts", "schemas")
    git("commit", "-q", "-m", "the job")
    opts = options(tmp_path, Models(), self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.promoted == ["judge"]
    assert not (job / "job.yaml.1").exists()
    log = git("log", "--format=%s").splitlines()
    assert log[0] == "job demo: promote step judge to a script (replayed 5 runs)"
    changed = git("show", "--name-only", "--format=", "HEAD").split()
    assert sorted(changed) == ["job.yaml", PROMOTED]


def _bare_git(job, monkeypatch, tmp_path):
    """A repo with no identity anywhere: no global or system config."""
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", str(tmp_path / "no-global"))
    monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
    for v in (
        "GIT_AUTHOR_NAME",
        "GIT_AUTHOR_EMAIL",
        "GIT_COMMITTER_NAME",
        "GIT_COMMITTER_EMAIL",
        "EMAIL",
    ):
        monkeypatch.delenv(v, raising=False)

    def git(*args):
        return subprocess.run(
            ["git", "-C", str(job), *args], check=True, capture_output=True, text=True
        ).stdout

    git("init", "-q")
    git("config", "commit.gpgsign", "false")
    return git


def test_in_a_git_repo_with_no_identity_the_swap_is_still_a_commit(tmp_path, monkeypatch):
    # The brief, 18 Nov: the box has no git identity, so the swap's commit
    # failed and job.yaml.1 was kept. The runner passes the project's own
    # identity when the repo has none (the steward's ruling, 18 Nov).
    job = ready_job(tmp_path)
    git = _bare_git(job, monkeypatch, tmp_path)
    git("-c", "user.name=Seed", "-c", "user.email=seed@example.invalid", "add", ".")
    git(
        "-c",
        "user.name=Seed",
        "-c",
        "user.email=seed@example.invalid",
        "commit",
        "-q",
        "-m",
        "the job",
    )
    opts = options(tmp_path, Models(), self_improve=True)
    assert run_days(job, opts, DAYS[:5])[-1].improve.promoted == ["judge"]
    assert not (job / "job.yaml.1").exists()
    who = git("log", "-1", "--format=%an <%ae>|%s")
    assert who == (
        "OpenDaisugi Contributors <opendaisugi@users.noreply.github.com>"
        "|job demo: promote step judge to a script (replayed 5 runs)\n"
    )


def test_a_repo_with_its_own_identity_keeps_it(tmp_path, monkeypatch):
    job = ready_job(tmp_path)
    git = _bare_git(job, monkeypatch, tmp_path)
    git("config", "user.name", "Friend")
    git("config", "user.email", "friend@example.invalid")
    git("add", ".")
    git("commit", "-q", "-m", "the job")
    opts = options(tmp_path, Models(), self_improve=True)
    assert run_days(job, opts, DAYS[:5])[-1].improve.promoted == ["judge"]
    assert git("log", "-1", "--format=%an <%ae>") == "Friend <friend@example.invalid>\n"


def test_inputs_that_differ_each_night_are_promoted_when_a_script_explains_them(tmp_path):
    job = ready_job(tmp_path)
    # Each night's numbers differ: the day of the month and 1.
    script(
        job,
        "scripts/gather.sh",
        'mkdir -p "data/$1"\nprintf "%s 1\\n" "${1##*-}" > "data/$1/numbers.txt"\n',
    )
    models = Models()
    opts = options(tmp_path, models, self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.promoted == ["judge"], fifth.improve.lines
    sixth = run_days(job, opts, DAYS[5:6])[0]
    assert json.loads((job / f"data/{DAYS[5]}/sum.json").read_text()) == {"total": 22}
    assert sixth.status == "succeeded" and len(models.calls) == 5


def test_a_step_that_answers_one_input_two_ways_is_no_candidate(tmp_path):
    job = ready_job(tmp_path)
    flip = {"n": 0}

    def moody(prompt):
        if META_MARK in prompt:
            raise AssertionError("the meta-model must not be asked")
        flip["n"] += 1
        return {"total": 7 + flip["n"] % 2}

    opts = options(tmp_path, FakeModel(moody), self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.lines == ["judge: gave different outputs for the same input"]
    assert kind_of(job)["kind"] == "llm"


def test_runs_from_a_fenced_caller_are_not_promoted_by_an_unfenced_one(tmp_path):
    job = ready_job(tmp_path)
    models = Models()
    fenced = options(tmp_path, models, origin={"fenced": True, "pane": "p1"})
    run_days(job, fenced, DAYS[:5])
    report = improve_job(job, options=options(tmp_path, models, self_improve=True))
    assert report.lines == ["judge: not promoted: its runs came from a fenced caller"]
    assert models.meta_calls == [] and kind_of(job)["kind"] == "llm"


def test_a_foreach_step_is_promoted_to_a_foreach_script(tmp_path):
    job = foreach_job(tmp_path / "jobs")
    envelope(job, ["scripts/split.sh", "scripts/promoted/sum.py"])
    source = GOOD
    opts = options(tmp_path, Models(source), self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.promoted == ["sum"], fifth.improve.lines
    step = kind_of(job, "sum")
    assert step["kind"] == "script" and step["foreach"] == "data/{date}/parts/*.txt"
    assert step["run"] == "scripts/promoted/sum.py 'data/{date}/sums/{stem}.json' '{file}'"
    sixth = run_days(job, opts, DAYS[5:6])[0]
    assert sixth.status == "succeeded" and len(opts.model_call.calls) == 10
    assert json.loads((job / f"data/{DAYS[5]}/sums/b.json").read_text()) == {"total": 10}


def test_the_meta_job_keeps_its_own_runs_and_is_checked_by_the_same_rule(tmp_path):
    job = ready_job(tmp_path)
    models = Models(WRONG)
    opts = options(tmp_path, models, self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    meta = job.parent / "meta-convert"
    # The meta-job's own llm step has a stored record, as any job's has.
    entry = load_runs(meta)[0]["steps"][0]
    assert entry["step"] == "write-script" and len(entry["input_hash"]) == 64
    assert entry["inputs"] and entry["outputs"]
    for row in entry["inputs"] + entry["outputs"]:
        assert (meta / "runs/blobs" / row["sha256"]).is_file()
    # And the same check ran on it: one run is not five.
    assert fifth.improve.meta is not None
    assert fifth.improve.meta.lines == ["write-script: 1 of the 5 runs it needs"]


def test_a_meta_job_without_the_write_step_stops_the_promotion(tmp_path):
    job = ready_job(tmp_path)
    meta = job.parent / "meta-convert"
    three_step_job(job.parent, name="meta-convert")
    before = (meta / "job.yaml").read_text()
    opts = options(tmp_path, Models(), self_improve=True)
    fifth = run_days(job, opts, DAYS[:5])[-1]
    assert fifth.improve.lines == [
        "judge: not promoted: the meta-job in meta-convert has no llm step `write-script`"
    ]
    assert (meta / "job.yaml").read_text() == before


def test_a_meta_job_that_cannot_run_is_not_counted_as_a_try(tmp_path):
    # The brief, 18 Nov: a hand-written meta-convert folder with problems
    # stopped choose-hn's first promotion, and the stop counted as a failed
    # try, so the step waited 5 more runs. No meta run happened: nothing was
    # tried. Once the meta-job is fixed, the next improve promotes.
    import shutil

    job = ready_job(tmp_path)
    meta = job.parent / "meta-convert"
    three_step_job(job.parent, name="meta-convert")
    opts = options(tmp_path, Models(), self_improve=True)
    run_days(job, opts, DAYS[:5])
    shutil.rmtree(meta)
    got = improve_job(job, options=opts)
    assert got.promoted == ["judge"], got.lines
