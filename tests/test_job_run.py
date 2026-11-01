"""`daisugi job run | answer | runs`: the steps, the record and the trace."""

from __future__ import annotations

import json

import yaml

from opendaisugi.job.run import answer_job, list_runs, run_job
from tests._job_kit import (
    FakeModel,
    add_numbers,
    edit_job,
    envelope,
    options,
    script,
    three_step_job,
    write,
)

DAY = "2026-11-16"  # a Monday


def test_a_script_llm_script_job_gives_its_outputs(tmp_path):
    job = three_step_job(tmp_path)
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert [(s["step"], s["kind"], s["status"]) for s in got.steps] == [
        ("gather", "script", "ok"),
        ("judge", "llm", "ok"),
        ("publish", "script", "ok"),
    ]
    assert json.loads((job / f"data/{DAY}/sum.json").read_text()) == {"total": 7}
    assert json.loads((job / f"data/{DAY}/published.json").read_text()) == {"total": 7}
    assert len(model.calls) == 1
    used, prompt, tools = model.calls[0]
    assert used == "fake/model" and tools == []
    assert prompt.startswith("Add the numbers.") and prompt.rstrip().endswith("3 4")
    # The record in the job folder.
    record = json.loads((job / "runs" / got.id / "run.json").read_text())
    assert record["status"] == "succeeded" and record["date"] == DAY
    judge = record["steps"][1]
    assert judge["validation"] == "ok" and len(judge["input_hash"]) == 64
    assert record["steps"][0]["exit"] == 0


def test_an_answer_that_breaks_the_schema_fails_the_step_and_blocks_the_next(tmp_path):
    job = three_step_job(tmp_path)
    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel({"total": "seven"})))
    assert got.status == "failed"
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "ok"),
        ("judge", "failed"),
        ("publish", "blocked"),
    ]
    assert got.steps[1]["validation"] == "invalid: $.total: not of type integer"
    assert not (job / f"data/{DAY}/sum.json").exists()
    assert not (job / f"data/{DAY}/published.json").exists()


def test_an_answer_in_a_code_fence_is_read(tmp_path):
    job = three_step_job(tmp_path)
    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel('```json\n{"total": 7}\n```')))
    assert got.status == "succeeded"


def test_a_step_model_overrides_the_configured_one(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(model="fake/other"))
    model = FakeModel(add_numbers)
    run_job(job, date=DAY, options=options(tmp_path, model))
    assert model.calls[0][0] == "fake/other"


def human_job(tmp_path):
    job = three_step_job(tmp_path)

    def change(doc):
        doc["steps"].append(
            {
                "id": "approve",
                "kind": "human",
                "depends_on": ["judge"],
                "question": "Publish this sum?",
                "inputs": ["data/{date}/sum.json"],
                "outputs": ["data/{date}/approved.json"],
            }
        )
        doc["steps"][2]["depends_on"] = ["approve"]
        doc["steps"].append(doc["steps"].pop(2))

    edit_job(job, change)
    return job


def test_a_human_step_stops_the_run_as_waiting_and_an_answer_resumes_it(tmp_path):
    job = human_job(tmp_path)
    opts = options(tmp_path)
    got = run_job(job, date=DAY, options=opts)
    assert got.status == "waiting"
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "ok"),
        ("judge", "ok"),
        ("approve", "waiting"),
        ("publish", "blocked"),
    ]
    waiting = json.loads((job / "runs" / got.id / "waiting.json").read_text())
    assert waiting == {
        "run": got.id,
        "steps": [
            {
                "step": "approve",
                "question": "Publish this sum?",
                "output": f"data/{DAY}/approved.json",
            }
        ],
    }
    assert not (job / f"data/{DAY}/published.json").exists()

    done = answer_job(job, got.id, "approve", yes=True, options=opts)
    assert done.status == "succeeded" and done.id == got.id
    assert [(s["step"], s["status"]) for s in done.steps] == [
        ("gather", "ok"),
        ("judge", "ok"),
        ("approve", "answered"),
        ("publish", "ok"),
    ]
    assert json.loads((job / f"data/{DAY}/approved.json").read_text()) == {"answer": "yes"}
    assert (job / f"data/{DAY}/published.json").exists()
    assert not (job / "runs" / got.id / "waiting.json").exists()
    # The model was not asked again on the resume.
    assert len(opts.model_call.calls) == 1


def test_an_answer_from_a_file(tmp_path):
    job = human_job(tmp_path)
    opts = options(tmp_path)
    got = run_job(job, date=DAY, options=opts)
    answer = write(tmp_path / "answer.json", '{"answer": "no", "why": "wrong sum"}\n')
    done = answer_job(job, got.id, "approve", file=answer, options=opts)
    assert done.status == "succeeded"
    assert (job / f"data/{DAY}/approved.json").read_text() == answer.read_text()


def test_an_answer_to_a_step_that_is_not_waiting_is_refused(tmp_path):
    job = human_job(tmp_path)
    opts = options(tmp_path)
    got = run_job(job, date=DAY, options=opts)
    bad = answer_job(job, got.id, "judge", yes=True, options=opts)
    assert bad.status == "refused" and bad.problems == ["step judge of run 0001 is not waiting"]
    bad = answer_job(job, "0009", "approve", yes=True, options=opts)
    assert bad.status == "refused" and bad.problems == ["no run 0009"]


def test_a_script_step_outside_the_envelope_is_refused_before_anything_runs(tmp_path):
    job = three_step_job(tmp_path)
    # The envelope allows gather only; publish is outside it.
    envelope(job, ["scripts/gather.sh"])
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "rejected"
    assert not (job / "data").exists(), "no step may run in a rejected run"
    assert model.calls == []
    by = {s["step"]: s for s in got.steps}
    assert by["publish"]["status"] == "rejected"
    assert "not in allowlist" in by["publish"]["reason"]


def test_a_job_with_a_problem_does_not_run(tmp_path):
    job = three_step_job(tmp_path)
    (job / "scripts/gather.sh").unlink()
    got = run_job(job, date=DAY, options=options(tmp_path))
    assert got.status == "invalid"
    assert got.problems == ["gather: script not found: scripts/gather.sh"]
    assert not (job / "runs").exists()


def trace_of(tmp_path, trace_id):
    return yaml.safe_load((tmp_path / "data-home/journal/traces" / f"{trace_id}.yaml").read_text())


def test_the_trace_has_job_steps_and_origin_and_no_prompt_text(tmp_path):
    job = three_step_job(tmp_path)
    got = run_job(job, date=DAY, options=options(tmp_path))
    assert got.trace_id
    path = tmp_path / "data-home/journal/traces" / f"{got.trace_id}.yaml"
    text = path.read_text()
    trace = yaml.safe_load(text)
    assert trace["job"] == "demo"
    assert trace["origin"] == {"fenced": False, "job": "demo"}
    run = trace["job_run"]
    assert run["id"] == got.id and run["status"] == "succeeded" and run["date"] == DAY
    assert [(s["step"], s["kind"], s["status"]) for s in run["steps"]] == [
        ("gather", "script", "ok"),
        ("judge", "llm", "ok"),
        ("publish", "script", "ok"),
    ]
    for step in run["steps"]:
        assert set(step) >= {"input_hash", "output_hash", "duration_ms"}
        assert len(step["output_hash"]) == 64
    assert run["steps"][0]["exit"] == 0 and run["steps"][1]["validation"] == "ok"
    # Hashes only: no prompt text, no input text, no answer.
    assert "SECRET-PROMPT-TEXT" not in text and "Add the numbers" not in text
    assert "3 4" not in text and "total" not in text
    # The plan in the trace is the script steps as they ran.
    assert [s["command"] for s in trace["plan"]["steps"]] == [
        f"scripts/gather.sh {DAY}",
        f"scripts/publish.sh {DAY}",
    ]


def test_a_fenced_callers_origin_carries_through(tmp_path):
    from opendaisugi.journal import Journal, is_fenced_origin

    job = three_step_job(tmp_path)
    opts = options(tmp_path, origin={"fenced": True, "pane": "p7"})
    got = run_job(job, date=DAY, options=opts)
    trace = trace_of(tmp_path, got.trace_id)
    assert trace["origin"] == {"fenced": True, "pane": "p7", "job": "demo"}
    assert is_fenced_origin(trace["origin"])
    record = json.loads((job / "runs" / got.id / "run.json").read_text())
    assert record["origin"] == trace["origin"]
    # The journal reads it back as any trace, and does not hand it to the
    # distiller: a job's runs are grouped by the job's name, not by shape.
    journal = Journal(data_dir=tmp_path / "data-home")
    assert journal.load_trace(got.trace_id).origin == trace["origin"]
    assert journal.list_successful_traces() == []


def test_a_resumed_run_keeps_one_trace(tmp_path):
    job = human_job(tmp_path)
    opts = options(tmp_path)
    got = run_job(job, date=DAY, options=opts)
    assert trace_of(tmp_path, got.trace_id)["job_run"]["status"] == "waiting"
    done = answer_job(job, got.id, "approve", yes=True, options=opts)
    assert done.trace_id == got.trace_id
    assert trace_of(tmp_path, got.trace_id)["job_run"]["status"] == "succeeded"
    assert len(list((tmp_path / "data-home/journal/traces").iterdir())) == 1


def test_a_dry_run_skips_the_model_and_takes_a_stand_in(tmp_path):
    job = three_step_job(tmp_path)
    script(job, "scripts/send.sh", 'echo "$@" > "data/$1/send-args.txt"\n')
    script(job, "scripts/pay.sh", "touch paid\n")
    envelope(job, ["scripts/gather.sh", "scripts/publish.sh", "scripts/send.sh", "scripts/pay.sh"])

    def change(doc):
        doc["steps"].append(
            {
                "id": "send",
                "kind": "script",
                "depends_on": ["publish"],
                "run": "scripts/send.sh {date}",
                "dry_run": "flag",
            }
        )
        doc["steps"].append(
            {
                "id": "pay",
                "kind": "script",
                "depends_on": ["send"],
                "run": "scripts/pay.sh",
                "dry_run": "skip",
            }
        )

    edit_job(job, change)
    trial = DAY + "-dryrun"
    model = FakeModel(add_numbers)

    # No stand-in: the llm step is skipped, and what needs its output fails.
    got = run_job(job, date=trial, dry_run=True, options=options(tmp_path, model))
    assert model.calls == []
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "ok"),
        ("judge", "skipped"),
        ("publish", "failed"),
        ("send", "blocked"),
        ("pay", "blocked"),
    ]

    # With a stand-in at the output's place, the later scripts run.
    write(job / f"data/{trial}/sum.json", '{"total": 99}\n')
    got = run_job(job, date=trial, dry_run=True, options=options(tmp_path, model))
    assert model.calls == []
    assert got.status == "succeeded"
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "ok"),
        ("judge", "stand-in"),
        ("publish", "ok"),
        ("send", "ok"),
        ("pay", "skipped"),
    ]
    assert (job / f"data/{trial}/send-args.txt").read_text() == f"{trial} --dry-run\n"
    assert not (job / "paid").exists()
    record = json.loads((job / "runs" / got.id / "run.json").read_text())
    assert record["dry_run"] is True


def foreach_job(tmp_path):
    job = tmp_path / "per"
    script(
        job,
        "scripts/split.sh",
        'mkdir -p "data/$1/parts"\nprintf "1 2\\n" > "data/$1/parts/a.txt"\n'
        'printf "5 5\\n" > "data/$1/parts/b.txt"\n: > "data/$1/parts/empty.txt"\n',
    )
    write(job / "prompts/sum.md", "Add the numbers for {stem} on {date}. Keep {braces}.\n")
    write(job / "schemas/sum.schema.json", '{"type": "object", "required": ["total"]}')
    envelope(job, ["scripts/split.sh"])
    write(
        job / "job.yaml",
        yaml.safe_dump(
            {
                "name": "per",
                "steps": [
                    {
                        "id": "split",
                        "kind": "script",
                        "run": "scripts/split.sh {date}",
                        "outputs": ["data/{date}/parts/"],
                    },
                    {
                        "id": "sum",
                        "kind": "llm",
                        "depends_on": ["split"],
                        "foreach": "data/{date}/parts/*.txt",
                        "prompt": "prompts/sum.md",
                        "schema": "schemas/sum.schema.json",
                        "outputs": ["data/{date}/sums/{stem}.json"],
                    },
                ],
            },
            sort_keys=False,
        ),
    )
    return job


def test_a_foreach_step_asks_once_per_file_and_skips_an_empty_one(tmp_path):
    job = foreach_job(tmp_path)
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 2
    assert model.calls[0][1].startswith(f"Add the numbers for a on {DAY}. Keep {{braces}}.")
    assert json.loads((job / f"data/{DAY}/sums/a.json").read_text()) == {"total": 3}
    assert json.loads((job / f"data/{DAY}/sums/b.json").read_text()) == {"total": 10}
    assert not (job / f"data/{DAY}/sums/empty.json").exists()
    items = got.steps[1]["items"]
    assert [(i["item"], i["status"]) for i in items] == [("a", "ok"), ("b", "ok")]
    assert items[0]["input_hash"] != items[1]["input_hash"]


def test_a_step_runs_only_on_its_days(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(days=["tue"]))
    edit_job(
        job, lambda d: d["steps"][2].update(run="scripts/gather.sh {date}", inputs=[], outputs=[])
    )
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))  # a Monday
    assert model.calls == []
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "ok"),
        ("judge", "skipped"),
        ("publish", "ok"),  # a step not run today counts as done
    ]
    assert got.steps[1]["reason"] == "does not run on mon"
    got = run_job(job, date="2026-11-17", options=options(tmp_path, model))
    assert len(model.calls) == 1 and got.steps[1]["status"] == "ok"


def test_captured_inputs_need_a_local_model(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(captured=True))
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert model.calls == [], "a remote model must not see captured text"
    assert got.steps[1]["status"] == "failed"
    assert got.steps[1]["validation"] == (
        "refused: the inputs come from captured sessions and fake/model is not a local model"
    )
    # A model the box runs itself may read them.
    got = run_job(job, date=DAY, options=options(tmp_path, model, is_local=lambda m: True))
    assert len(model.calls) == 1 and got.status == "succeeded"


def test_from_starts_at_a_step(tmp_path):
    job = three_step_job(tmp_path)
    opts = options(tmp_path)
    run_job(job, date=DAY, options=opts)
    (job / f"data/{DAY}/published.json").unlink()
    got = run_job(job, date=DAY, from_step="publish", options=opts)
    assert [(s["step"], s["status"]) for s in got.steps] == [
        ("gather", "skipped"),
        ("judge", "skipped"),
        ("publish", "ok"),
    ]
    assert len(opts.model_call.calls) == 1
    bad = run_job(job, date=DAY, from_step="nobody", options=opts)
    assert bad.status == "invalid" and bad.problems == ["--from names no step: nobody"]


def test_a_bad_date_is_refused(tmp_path):
    job = three_step_job(tmp_path)
    bad = run_job(job, date="../x", options=options(tmp_path))
    assert bad.status == "invalid"
    assert bad.problems == ["the date must be YYYY-MM-DD or YYYY-MM-DD-suffix, not '../x'"]


def test_a_failing_script_fails_the_run_and_keeps_its_log(tmp_path):
    job = three_step_job(tmp_path)
    script(job, "scripts/gather.sh", "echo broken pipe\nexit 3\n")
    got = run_job(job, date=DAY, options=options(tmp_path))
    assert got.status == "failed"
    assert got.steps[0]["status"] == "failed" and got.steps[0]["exit"] == 3
    assert (job / "runs" / got.id / "logs/gather.log").read_text() == "broken pipe\n"
    assert "broken pipe" not in json.dumps(got.steps)


def test_a_script_that_does_not_write_its_output_fails(tmp_path):
    job = three_step_job(tmp_path)
    script(job, "scripts/gather.sh", "true\n")
    got = run_job(job, date=DAY, options=options(tmp_path))
    assert got.steps[0]["status"] == "failed"
    assert got.steps[0]["reason"] == f"did not write data/{DAY}/numbers.txt"


def test_runs_lists_numbers_only(tmp_path):
    job = human_job(tmp_path)
    opts = options(tmp_path)
    run_job(job, date=DAY, options=opts)
    run_job(job, date="2026-11-17", dry_run=True, options=opts)
    rows = list_runs(job)
    assert [(r["id"], r["date"], r["status"], r["dry_run"]) for r in rows] == [
        ("0001", DAY, "waiting", False),
        ("0002", "2026-11-17", "waiting", True),
    ]
    assert rows[0]["steps"] == 4 and rows[0]["ok"] == 2 and rows[0]["waiting"] == 1
    assert rows[0]["failed"] == 0 and isinstance(rows[0]["duration_ms"], float)
    assert set(rows[0]) == {
        "id",
        "date",
        "status",
        "dry_run",
        "steps",
        "ok",
        "failed",
        "waiting",
        "duration_ms",
    }


def test_a_step_with_when_runs_only_when_its_file_has_something(tmp_path):
    """`when` names a file; the step runs only when the file exists and is
    not empty (for JSON, not [] or {}). Otherwise it is skipped and counts as
    done, so a question is asked only when there is something to decide."""

    def run_with(case: str, content: str | None):
        job = three_step_job(tmp_path / case)
        edit_job(job, lambda d: d["steps"][1].update(when="data/{date}/news.json"))
        news = job / "data" / DAY / "news.json"
        news.parent.mkdir(parents=True, exist_ok=True)
        if content is not None:
            news.write_text(content)
        model = FakeModel(add_numbers)
        return run_job(job, date=DAY, options=options(tmp_path / case, model)), model

    for case, content in (("empty", ""), ("list", "[]"), ("map", "{}"), ("missing", None)):
        got, model = run_with(case, content)
        assert got.steps[1]["status"] == "skipped", case
        assert got.steps[1]["reason"] == f"nothing in data/{DAY}/news.json"
        assert model.calls == []
    got, model = run_with("something", '[{"name": "x"}]')
    assert got.steps[1]["status"] == "ok" and len(model.calls) == 1


# A bad answer is asked again once (the daily brief's first real run, 17 Nov:
# 3 of 10 sections gave prose around the JSON or a URL the schema refused).


def test_json_with_prose_around_it_is_read(tmp_path):
    job = three_step_job(tmp_path)
    said = 'Here is the total.\n\n```json\n{"total": 7}\n```\n\nI added 3 and 4.'
    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel(said)))
    assert got.status == "succeeded", got


def test_a_bad_answer_is_asked_again_once_with_the_reason(tmp_path):
    job = three_step_job(tmp_path)
    answers = iter(['{"total": "seven"}', '{"total": 7}'])
    model = FakeModel(lambda prompt: next(answers))
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 2
    again = model.calls[1][1]
    assert again.startswith(model.calls[0][1])
    assert "$.total: not of type integer" in again
    judge = got.steps[1]
    assert (
        judge["validation"] == "ok" and judge["retried"] == "invalid: $.total: not of type integer"
    )


def test_two_bad_answers_fail_the_step_and_both_are_kept_in_the_logs(tmp_path):
    job = three_step_job(tmp_path)
    model = FakeModel("I cannot add these.")
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "failed"
    assert len(model.calls) == 2
    assert got.steps[1]["validation"] == "invalid: not JSON"
    log = (job / "runs" / got.id / "logs" / "judge.answer.log").read_text()
    assert log.count("I cannot add these.") == 2


def test_the_trace_holds_no_answer_text(tmp_path):
    job = three_step_job(tmp_path)
    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel("SECRET-ANSWER-TEXT")))
    from opendaisugi.job.run import trace_steps

    assert "SECRET-ANSWER-TEXT" not in json.dumps(trace_steps(got.steps))
