"""`daisugi job validate`: the job file, the graph and the files it names."""

from __future__ import annotations

import json
import os

import yaml

from opendaisugi.job.schema import check_schema, validate
from opendaisugi.job.spec import load_job, step_order, validate_job
from tests._job_kit import envelope, job_yaml, three_step_job, write


def test_a_good_job_has_no_problems(tmp_path):
    job = three_step_job(tmp_path)
    assert validate_job(job) == []
    spec, problems = load_job(job)
    assert problems == []
    assert spec.name == "demo"
    assert [s.id for s in step_order(spec)] == ["gather", "judge", "publish"]


def test_validate_catches_a_cycle(tmp_path):
    job = three_step_job(tmp_path)
    doc = yaml.safe_load((job / "job.yaml").read_text())
    doc["steps"][0]["depends_on"] = ["publish"]
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
    problems = validate_job(job)
    assert any("cycle among: gather, judge, publish" in p for p in problems), problems


def test_validate_catches_a_missing_input(tmp_path):
    job = three_step_job(tmp_path)
    doc = yaml.safe_load((job / "job.yaml").read_text())
    doc["steps"][2]["inputs"] = ["data/{date}/nobody-writes-this.json"]
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
    problems = validate_job(job)
    assert problems == [
        "publish: input data/{date}/nobody-writes-this.json is made by no earlier step "
        "and is not in the job folder"
    ]


def test_an_input_made_by_a_step_it_does_not_depend_on_is_missing(tmp_path):
    job = three_step_job(tmp_path)
    doc = yaml.safe_load((job / "job.yaml").read_text())
    doc["steps"][2]["depends_on"] = []
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
    assert any("publish: input data/{date}/sum.json" in p for p in validate_job(job))


def test_an_input_present_in_the_folder_is_fine(tmp_path):
    job = three_step_job(tmp_path)
    write(job / "sources.yaml", "a: 1\n")
    doc = yaml.safe_load((job / "job.yaml").read_text())
    doc["steps"][0]["inputs"] = ["sources.yaml", "data/*/sum.json", "data/*/other.txt"]
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
    problems = validate_job(job)
    # sources.yaml is present. data/*/sum.json reads earlier runs, and a
    # later step of the job makes it. Nothing makes other.txt.
    assert problems == [
        "gather: input data/*/other.txt is made by no earlier step and is not in the job folder"
    ]


def test_validate_catches_a_missing_script(tmp_path):
    job = three_step_job(tmp_path)
    (job / "scripts/gather.sh").unlink()
    assert validate_job(job) == ["gather: script not found: scripts/gather.sh"]


def test_validate_catches_a_script_that_cannot_run(tmp_path):
    job = three_step_job(tmp_path)
    os.chmod(job / "scripts/gather.sh", 0o644)
    assert validate_job(job) == ["gather: script is not executable: scripts/gather.sh"]


def test_validate_catches_a_missing_prompt_and_schema(tmp_path):
    job = three_step_job(tmp_path)
    (job / "prompts/judge.md").unlink()
    (job / "schemas/sum.schema.json").unlink()
    assert validate_job(job) == [
        "judge: prompt not found: prompts/judge.md",
        "judge: schema not found: schemas/sum.schema.json",
    ]


def test_validate_catches_the_shape(tmp_path):
    job = tmp_path / "j"
    envelope(job, [])
    job_yaml(
        job,
        [
            {"id": "a", "kind": "robot", "outputs": ["x"]},
            {"id": "a", "kind": "human", "question": "ok?", "outputs": ["y"]},
            {"id": "b", "kind": "human", "outputs": ["z"]},
            {"id": "c", "kind": "llm", "prompt": "p", "schema": "s", "outputs": ["../out"]},
            {"id": "d", "kind": "script", "run": "x.sh", "depends_on": ["nobody"], "color": 1},
            {"id": "Bad Id", "kind": "human", "question": "q", "outputs": ["w"]},
        ],
    )
    problems = validate_job(job)
    for want in (
        "a: unknown kind 'robot'",
        "step 2: the id 'a' is used twice",
        "b: a human step needs `question`",
        "c: the path ../out must stay inside the job folder",
        "d: depends on unknown step 'nobody'",
        "d: unknown key `color`",
        "step 6: the id 'Bad Id' must be lower-case letters, digits and hyphens",
    ):
        assert want in problems, (want, problems)


def test_a_job_needs_an_envelope(tmp_path):
    job = three_step_job(tmp_path)
    (job / "envelope.yaml").unlink()
    assert validate_job(job) == ["envelope.yaml is missing: a job runs only inside its envelope"]


def test_validate_names_a_script_outside_the_envelope(tmp_path):
    job = three_step_job(tmp_path)
    envelope(job, ["scripts/gather.sh"])
    problems = validate_job(job)
    assert len(problems) == 1 and problems[0].startswith("publish: outside the envelope:")


def test_foreach_needs_the_stem_in_its_output(tmp_path):
    job = three_step_job(tmp_path)
    doc = yaml.safe_load((job / "job.yaml").read_text())
    doc["steps"][1]["foreach"] = "data/{date}/*.txt"
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
    assert validate_job(job) == [
        "judge: a foreach step's outputs need {stem}, or each file would overwrite the last"
    ]


def test_a_schema_keyword_daisugi_does_not_check_is_a_problem(tmp_path):
    job = three_step_job(tmp_path)
    (job / "schemas/sum.schema.json").write_text(json.dumps({"type": "object", "oneOf": []}))
    assert validate_job(job) == [
        "judge: schema schemas/sum.schema.json: $: the keyword `oneOf` is not checked here"
    ]


def test_schema_subset():
    schema = {
        "type": "object",
        "additionalProperties": False,
        "required": ["section", "items"],
        "properties": {
            "section": {"enum": ["a", "b"]},
            "items": {
                "type": "array",
                "maxItems": 2,
                "items": {
                    "type": "object",
                    "required": ["url"],
                    "properties": {
                        "url": {"type": "string", "pattern": "^https://"},
                        "points": {"type": "integer", "minimum": 0},
                        "text": {"type": "string", "minLength": 1, "maxLength": 5},
                    },
                },
            },
        },
    }
    assert check_schema(schema) == []
    assert validate({"section": "a", "items": [{"url": "https://x", "points": 3}]}, schema) == []
    bad = {
        "section": "c",
        "extra": 1,
        "items": [{"url": "http://x", "points": -1, "text": ""}, {}, {"url": "https://y"}],
    }
    assert validate(bad, schema) == [
        "$.extra: not an allowed key",
        "$.section: not one of the allowed values",
        "$.items: more than 2 items",
        "$.items[0].url: does not match the pattern",
        "$.items[0].points: below the minimum 0",
        "$.items[0].text: shorter than 1",
        "$.items[1]: the key `url` is missing",
    ]
    assert validate([], schema) == ["$: not of type object"]
    assert validate(True, {"type": "integer"}) == ["$: not of type integer"]
    # A message names the place and the rule, never the value.
    assert "http://x" not in " ".join(validate(bad, schema))
