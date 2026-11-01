"""Helpers for the job tests: build a small job folder in a temp dir."""

from __future__ import annotations

import json
import os
from pathlib import Path

import yaml

SH = "#!/bin/sh\n"


def write(path: Path, text: str, *, mode: int | None = None) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")
    if mode is not None:
        os.chmod(path, mode)
    return path


def script(job: Path, rel: str, body: str) -> Path:
    return write(job / rel, SH + body, mode=0o755)


def envelope(job: Path, allow: list[str]) -> Path:
    doc = {
        "generated_by": "test",
        "task": "the job's scripts",
        "permissions": {"shell": bool(allow), "shell_allowlist": allow},
    }
    return write(job / "envelope.yaml", yaml.safe_dump(doc))


def job_yaml(job: Path, steps: list[dict], name: str = "demo") -> Path:
    return write(job / "job.yaml", yaml.safe_dump({"name": name, "steps": steps}, sort_keys=False))


OBJECT_SCHEMA = {
    "type": "object",
    "additionalProperties": False,
    "required": ["total"],
    "properties": {"total": {"type": "integer"}, "words": {"type": "array"}},
}


def three_step_job(tmp: Path, *, name: str = "demo") -> Path:
    """gather (script) -> judge (llm) -> publish (script)."""
    job = tmp / name
    script(
        job, "scripts/gather.sh", 'mkdir -p "data/$1"\nprintf "3 4\\n" > "data/$1/numbers.txt"\n'
    )
    script(
        job,
        "scripts/publish.sh",
        'cp "data/$1/sum.json" "data/$1/published.json"\n',
    )
    write(job / "prompts/judge.md", "Add the numbers. SECRET-PROMPT-TEXT\n")
    write(job / "schemas/sum.schema.json", json.dumps(OBJECT_SCHEMA))
    envelope(job, ["scripts/gather.sh", "scripts/publish.sh"])
    job_yaml(
        job,
        [
            {
                "id": "gather",
                "kind": "script",
                "run": "scripts/gather.sh {date}",
                "outputs": ["data/{date}/numbers.txt"],
            },
            {
                "id": "judge",
                "kind": "llm",
                "depends_on": ["gather"],
                "prompt": "prompts/judge.md",
                "schema": "schemas/sum.schema.json",
                "inputs": ["data/{date}/numbers.txt"],
                "outputs": ["data/{date}/sum.json"],
            },
            {
                "id": "publish",
                "kind": "script",
                "depends_on": ["judge"],
                "run": "scripts/publish.sh {date}",
                "inputs": ["data/{date}/sum.json"],
                "outputs": ["data/{date}/published.json"],
            },
        ],
        name=name,
    )
    return job


class FakeModel:
    """A model stand-in: answers from a function and keeps every call."""

    def __init__(self, answer):
        self.answer = answer
        self.calls: list[tuple[str, str, list[str]]] = []

    def __call__(self, model: str, prompt: str, tools: list[str]) -> str:
        self.calls.append((model, prompt, tools))
        out = self.answer(prompt) if callable(self.answer) else self.answer
        return out if isinstance(out, str) else json.dumps(out)


def add_numbers(prompt: str) -> dict:
    """The honest answer to the three-step job's judge prompt."""
    line = prompt.strip().splitlines()[-1]
    return {"total": sum(int(w) for w in line.split())}


def options(tmp: Path, model=None, **more):
    """Run options for a test: every step approved, a journal in the temp
    dir, and a fake model."""
    from opendaisugi.approval import CallbackStrategy
    from opendaisugi.job.run import RunOptions

    return RunOptions(
        model_call=model or FakeModel(add_numbers),
        default_model="fake/model",
        approval=CallbackStrategy(lambda step, env: True),
        data_dir=tmp / "data-home",
        **more,
    )


def edit_job(job: Path, change) -> None:
    """Apply ``change`` to the job file's mapping and write it back."""
    doc = yaml.safe_load((job / "job.yaml").read_text())
    change(doc)
    (job / "job.yaml").write_text(yaml.safe_dump(doc, sort_keys=False))
