"""`on_fail`: a failed check sends an earlier llm step back once, for the
items the check names, and the check runs again."""

from __future__ import annotations

import json

import yaml

from opendaisugi.job.improve import improve_job
from opendaisugi.job.run import run_job, trace_steps
from opendaisugi.job.spec import validate_job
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
from tests.test_job_run import DAY, foreach_job, trace_of

NOTE = "A check failed on your last answer"
REASON = "the total 999 is wrong SECRET-REASON"
FIXED = (
    f"\n\n{NOTE}:\n- {REASON}\nAnswer again, fixing it, with only the JSON the schema asks for.\n"
)

# The check: a sum of 999 is wrong. It names the item in check.json's
# "redo" and exits 1.
CHECK = (
    'd="data/$1"\n'
    'bad=$(grep -l \'"total": 999\' "$d"/sums/*.json)\n'
    'if [ -z "$bad" ]; then echo \'{"pass": true}\' > "$d/check.json"; exit 0; fi\n'
    's=$(basename "$bad" .json)\n'
    'printf \'{"pass": false, "redo": {"%s": ["' + REASON + '"]}}\\n\' "$s" > "$d/check.json"\n'
    "exit 1\n"
)


def checked_job(tmp_path, *, on_fail=None, check=CHECK):
    """split (script) -> sum (llm, per part a and b) -> check (script)."""
    job = foreach_job(tmp_path)
    script(job, "scripts/check.sh", check)
    envelope(job, ["scripts/split.sh", "scripts/check.sh"])
    step = {
        "id": "check",
        "kind": "script",
        "depends_on": ["sum"],
        "run": "scripts/check.sh {date}",
        "inputs": ["data/{date}/sums/"],
        "outputs": ["data/{date}/check.json"],
    }
    step["on_fail"] = (
        on_fail if on_fail is not None else {"redo": "sum", "from": "data/{date}/check.json"}
    )
    edit_job(job, lambda d: d["steps"].append(step))
    return job


def wrong_for_b(prompt: str):
    """999 for part b, until the prompt says a check failed."""
    if "for b on" in prompt and NOTE not in prompt:
        return {"total": 999}
    return add_numbers(prompt.split("\n\n" + NOTE)[0])


def wrong_for_b_always(prompt: str):
    return {"total": 999} if "for b on" in prompt else add_numbers(prompt)


def test_a_failed_check_redoes_the_named_items_once_and_passes(tmp_path):
    job = checked_job(tmp_path)
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 3
    first_b, redo = model.calls[1][1], model.calls[2][1]
    assert "for b on" in first_b
    assert redo == first_b + FIXED
    assert json.loads((job / f"data/{DAY}/sums/b.json").read_text()) == {"total": 10}
    check = got.steps[2]
    assert check["step"] == "check" and check["status"] == "ok" and check["exit"] == 0
    assert check["redone"] == {"step": "sum", "items": ["b"]}
    items = check["redo_items"]
    assert [(i["item"], i["status"]) for i in items] == [("b", "ok")]
    assert len(items[0]["output_hash"]) == 64 and len(items[0]["input_hash"]) == 64
    assert "step" not in items[0] and "kind" not in items[0]
    # The sum step's own entry is the first answer, as it was.
    assert [(i["item"], i["status"]) for i in got.steps[1]["items"]] == [("a", "ok"), ("b", "ok")]
    # Both runs of the check keep their log.
    logs = job / "runs" / got.id / "logs"
    assert (logs / "check.log").exists() and (logs / "check.again.log").exists()
    record = json.loads((job / "runs" / got.id / "run.json").read_text())
    assert record["steps"][2]["redone"] == {"step": "sum", "items": ["b"]}


def test_a_check_that_fails_again_fails_the_step(tmp_path):
    job = checked_job(tmp_path)
    model = FakeModel(wrong_for_b_always)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "failed"
    assert len(model.calls) == 3, "one redo only"
    check = got.steps[2]
    assert check["status"] == "failed" and check["exit"] == 1 and check["reason"] == "exit 1"
    assert check["redone"] == {"step": "sum", "items": ["b"]}
    assert [(i["item"], i["status"]) for i in check["redo_items"]] == [("b", "ok")]


def test_without_from_every_item_is_redone_with_no_reasons(tmp_path):
    job = checked_job(tmp_path, on_fail={"redo": "sum"})
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 4
    plain = f"\n\n{NOTE}.\nAnswer again, fixing it, with only the JSON the schema asks for.\n"
    assert model.calls[2][1] == model.calls[0][1] + plain
    assert model.calls[3][1] == model.calls[1][1] + plain
    assert got.steps[2]["redone"] == {"step": "sum", "items": ["a", "b"]}


def test_a_from_file_with_no_redo_key_redoes_every_item(tmp_path):
    check = CHECK.replace('"redo": {"%s": ["' + REASON + '"]}', '"item": "%s"')
    job = checked_job(tmp_path, check=check)
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert got.steps[2]["redone"] == {"step": "sum", "items": ["a", "b"]}


def test_a_redo_that_names_no_item_of_the_step_redoes_nothing(tmp_path):
    job = checked_job(tmp_path, check=CHECK.replace('"redo": {"%s"', '"redo": {"zz%s"'))
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "failed"
    assert len(model.calls) == 2
    assert "redone" not in got.steps[2]


def test_a_redo_of_a_step_without_foreach(tmp_path):
    job = three_step_job(tmp_path)
    script(job, "scripts/check.sh", 'grep -q \'"total": 7\' "data/$1/sum.json"\n')
    envelope(job, ["scripts/gather.sh", "scripts/publish.sh", "scripts/check.sh"])
    edit_job(
        job,
        lambda d: d["steps"].append(
            {
                "id": "check",
                "kind": "script",
                "depends_on": ["judge"],
                "run": "scripts/check.sh {date}",
                "inputs": ["data/{date}/sum.json"],
                "on_fail": {"redo": "judge"},
            }
        ),
    )
    answers = iter([{"total": 8}, {"total": 7}])
    model = FakeModel(lambda prompt: next(answers))
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 2 and model.calls[1][1].startswith(model.calls[0][1] + "\n\n")
    check = got.steps[3]
    assert check["redone"] == {"step": "judge", "items": []}
    assert [(i["status"], "item" in i) for i in check["redo_items"]] == [("ok", False)]


def test_a_script_that_fails_without_a_nonzero_exit_is_not_redone(tmp_path):
    # Exit 0 with no output written: the step fails, but not by its exit.
    job = checked_job(tmp_path, check="exit 0\n")
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "failed"
    assert got.steps[2]["reason"] == f"did not write data/{DAY}/check.json"
    assert len(model.calls) == 2 and "redone" not in got.steps[2]


def test_a_script_that_is_not_approved_is_not_redone(tmp_path):
    from opendaisugi.approval import CallbackStrategy

    job = checked_job(tmp_path)
    model = FakeModel(wrong_for_b)
    opts = options(tmp_path, model)
    opts.approval = CallbackStrategy(lambda step, env: "check" not in step.command)
    got = run_job(job, date=DAY, options=opts)
    assert got.status == "failed"
    assert len(model.calls) == 2 and "redone" not in got.steps[2]


def test_a_dry_run_does_no_redo(tmp_path):
    job = checked_job(tmp_path)
    trial = DAY + "-dryrun"
    write(job / f"data/{trial}/sums/a.json", '{"total": 3}\n')
    write(job / f"data/{trial}/sums/b.json", '{\n "total": 999\n}\n')
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=trial, dry_run=True, options=options(tmp_path, model))
    assert got.status == "failed"
    assert model.calls == []
    assert got.steps[2]["exit"] == 1 and "redone" not in got.steps[2]


def test_the_trace_names_the_redo_but_holds_no_reason_prompt_or_answer(tmp_path):
    job = checked_job(tmp_path)
    write(job / "prompts/sum.md", "Add the numbers for {stem} on {date}. SECRET-PROMPT.\n")

    def answer(prompt):
        got = wrong_for_b(prompt)
        got["words"] = ["SECRET-ANSWER"]
        return got

    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel(answer)))
    assert got.status == "succeeded", got
    text = (tmp_path / "data-home/journal/traces" / f"{got.trace_id}.yaml").read_text()
    for secret in ("SECRET-REASON", "SECRET-PROMPT", "SECRET-ANSWER", NOTE):
        assert secret not in text, secret
    check = trace_of(tmp_path, got.trace_id)["job_run"]["steps"][2]
    assert check["redone"] == {"step": "sum", "items": ["b"]}
    assert [(i["item"], i["status"]) for i in check["redo_items"]] == [("b", "ok")]
    assert set(check["redo_items"][0]) <= {
        "item",
        "status",
        "input_hash",
        "output_hash",
        "exit",
        "validation",
        "duration_ms",
        "reason",
    }
    # The record's own redo items keep no prompt or answer text either.
    assert "SECRET" not in json.dumps(trace_steps(got.steps))
    # The second run of the check is in the trace's plan.
    trace = trace_of(tmp_path, got.trace_id)
    commands = [s["command"] for s in trace["plan"]["steps"]]
    assert commands.count(f"scripts/check.sh {DAY}") == 2


def test_validate_checks_on_fail(tmp_path):
    job = checked_job(tmp_path)
    assert validate_job(job) == []
    good = (job / "job.yaml").read_text()

    def bad(change):
        doc = yaml.safe_load(good)
        change(doc)
        (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
        return validate_job(job)

    def check_step(doc):
        return doc["steps"][2]

    assert bad(lambda d: check_step(d).update(on_fail={"redo": "split"})) == [
        "check: `on_fail.redo` must name an llm step this step depends on, directly or not"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"redo": "nobody"})) == [
        "check: `on_fail.redo` must name an llm step this step depends on, directly or not"
    ]
    assert bad(lambda d: check_step(d).update(on_fail="sum")) == [
        "check: `on_fail` must be a mapping with `redo` and an optional `from`"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"from": "data/{date}/check.json"})) == [
        "check: `on_fail` must be a mapping with `redo` and an optional `from`"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"redo": "sum", "again": 2})) == [
        "check: `on_fail` has an unknown key `again`"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"redo": "sum", "from": "../x.json"})) == [
        "check: `on_fail.from` the path ../x.json must stay inside the job folder"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"redo": "sum", "from": "data/*.json"})) == [
        "check: `on_fail.from` data/*.json must be one path, not a pattern"
    ]
    assert bad(lambda d: check_step(d).update(on_fail={"redo": "sum", "from": "other.json"})) == [
        "check: `on_fail.from` other.json must be a file this step writes"
    ]
    assert bad(lambda d: d["steps"][1].update(on_fail={"redo": "sum"})) == [
        "sum: `on_fail` belongs to a script step"
    ]
    assert bad(
        lambda d: check_step(d).update(
            foreach="data/{date}/sums/*.json",
            outputs=["data/{date}/checks/{stem}.json"],
            on_fail={"redo": "sum"},
        )
    ) == ["check: a foreach step has no `on_fail`"]


def test_a_step_a_check_redoes_is_not_promoted(tmp_path):
    job = checked_job(tmp_path, on_fail={"redo": "sum"})
    script(job, "scripts/check.sh", "echo '{}' > \"data/$1/check.json\"\n")
    model = FakeModel(add_numbers)
    for day in range(16, 22):
        got = run_job(job, date=f"2026-11-{day}", options=options(tmp_path, model))
        assert got.status == "succeeded", got
    report = improve_job(job, options=options(tmp_path, model, self_improve=True))
    assert report.promoted == []
    assert "sum: not promoted: a check's on_fail redoes it" in report.lines


def test_a_rerun_from_the_check_redoes_the_named_item_from_its_stored_output(tmp_path):
    # The brief's 17 Nov rerun with --from check: the llm step is skipped as
    # "before --from", yet its outputs are on disk, so the redo still runs.
    job = checked_job(tmp_path)
    first = run_job(job, date=DAY, options=options(tmp_path, FakeModel(wrong_for_b_always)))
    assert first.status == "failed"
    model = FakeModel(wrong_for_b)
    got = run_job(job, date=DAY, from_step="check", options=options(tmp_path, model))
    assert got.status == "succeeded", got
    assert len(model.calls) == 1 and "for b on" in model.calls[0][1]
    assert got.steps[2]["redone"] == {"step": "sum", "items": ["b"]}


def test_a_failed_check_with_nothing_to_redo_says_why(tmp_path):
    job = checked_job(tmp_path, check=CHECK.replace('"redo": {"%s"', '"redo": {"zz%s"'))
    got = run_job(job, date=DAY, options=options(tmp_path, FakeModel(wrong_for_b)))
    assert got.steps[2]["not_redone"] == "no item of sum to redo"
