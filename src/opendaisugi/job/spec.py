"""The job file: ``job.yaml`` read into plain records, and its checks.

A job folder holds ``job.yaml``, ``envelope.yaml`` and the files the steps
name. The format::

    name: daily-brief
    description: One news brief a night.
    steps:
      - id: fetch
        kind: script              # script | llm | human
        depends_on: []
        run: scripts/fetch.py {date}
        inputs: [sources.yaml]
        outputs: [data/{date}/raw.jsonl]

``given`` (optional, beside ``name``) lists the files the caller puts in
place before a run; no step has to make them.

Every path is relative to the job folder and stays inside it. ``{date}`` is
the run's date. In a ``foreach`` step, ``{stem}`` is the matched file's name
without its extension and, in ``run``, ``{file}`` is its path.

Per kind:

- script: ``run`` (a program in the job folder, plus arguments), an
  optional ``dry_run``: ``flag`` (the program takes ``--dry-run``) or
  ``skip`` (a dry run does not run it), and ``network: true`` when the
  program uses the network: such a step runs only when the envelope allows
  the network. The verifier cannot see inside a script, so this is the
  job's own statement; under a fence the fence decides. ``on_fail``
  (``redo``: an earlier llm step this step depends on, directly or not;
  ``from``: optional, a JSON file this step writes) sends that llm step back
  once when the script exits non-zero: for the items the file's ``redo``
  mapping names (item stem to reasons), else for every item. Then the
  script runs once more.
- llm: ``prompt`` (a file), ``schema`` (a JSON Schema file), one output, an
  optional ``model`` or ``profiles`` (agent profiles from config.yaml,
  tried in order: see ``opendaisugi.job.profiles``), ``tools`` and
  ``captured`` (true when the inputs come from captured sessions, so only
  a local model may read them).
- human: ``question`` and the one output the run waits for.

Any step may have ``foreach`` (a glob: the step runs once per matching file
that is not empty), ``days`` (the weekdays it runs on; on other days it
counts as done), ``when`` (a file; the step runs only when it exists and
holds something: not empty, and for JSON not ``[]`` or ``{}``; otherwise it
counts as done), ``why`` and ``note``. ``promoted_from`` is written by the
promotion (``improve``), never by hand.

A key outside this list is a problem: the runner does only what it reads.
"""

from __future__ import annotations

import datetime
import glob as globlib
import json
import os
import re
import shlex
from dataclasses import dataclass, field
from fnmatch import fnmatchcase
from pathlib import Path
from typing import Any

import yaml

from opendaisugi.job.schema import check_schema

JOB_FILE = "job.yaml"
ENVELOPE_FILE = "envelope.yaml"

KINDS = ("script", "llm", "human")
DAYS = ("mon", "tue", "wed", "thu", "fri", "sat", "sun")
TOOLS = ("search",)
DRY_RUN = ("flag", "skip")
ON_FAIL_KEYS = ("redo", "from")

JOB_KEYS = ("name", "description", "given", "steps")
COMMON_KEYS = (
    "id",
    "kind",
    "depends_on",
    "inputs",
    "outputs",
    "foreach",
    "days",
    "when",
    "why",
    "note",
    "promoted_from",
    "on_fail",
)
KIND_KEYS = {
    "script": ("run", "dry_run", "network"),
    "llm": ("prompt", "schema", "model", "profiles", "tools", "captured"),
    "human": ("question",),
}

_ID = re.compile(r"^[a-z0-9][a-z0-9-]*$")
_DATE = re.compile(r"^\d{4}-\d{2}-\d{2}(-[a-z0-9][a-z0-9-]*)?$")
_PLACE = re.compile(r"\{([^{}]*)\}")


@dataclass
class Step:
    """One step of a job, as the file states it."""

    id: str
    kind: str
    depends_on: list[str] = field(default_factory=list)
    inputs: list[str] = field(default_factory=list)
    outputs: list[str] = field(default_factory=list)
    foreach: str = ""
    days: list[str] = field(default_factory=list)
    when: str = ""
    # script
    run: str = ""
    dry_run: str = ""
    network: bool = False
    # on_fail: the llm step a non-zero exit sends back once, and the file
    # that names its items (empty: every item).
    redo: str = ""
    redo_from: str = ""
    # llm
    prompt: str = ""
    schema: str = ""
    model: str = ""
    profiles: list[str] = field(default_factory=list)
    tools: list[str] = field(default_factory=list)
    captured: bool = False
    # human
    question: str = ""
    # The llm settings a promoted script step came from, or None.
    promoted_from: dict[str, Any] | None = None


@dataclass
class Job:
    """A job: its folder, its name, its steps in file order, and the file's
    own mapping and leading comment lines (kept so a new revision can be
    written)."""

    dir: Path
    name: str
    steps: list[Step]
    raw: dict[str, Any]
    header: str = ""
    given: list[str] = field(default_factory=list)

    def step(self, step_id: str) -> Step | None:
        for s in self.steps:
            if s.id == step_id:
                return s
        return None


def valid_date(text: str) -> bool:
    """A run's date: YYYY-MM-DD, or that with a lower-case suffix
    (``2026-11-16-dryrun``), which keeps a trial's files apart."""
    if _DATE.match(text) is None:
        return False
    try:
        datetime.date.fromisoformat(text[:10])
    except ValueError:
        return False
    return True


def _str_list(value: Any) -> list[str] | None:
    if value is None:
        return []
    if isinstance(value, list) and all(isinstance(v, str) and v for v in value):
        return list(value)
    return None


def _path_problem(path: str, allowed: tuple[str, ...]) -> str | None:
    """Why ``path`` is not a path inside the job folder, or None."""
    if path.startswith(("/", "~")) or ".." in path.split("/"):
        return f"the path {path} must stay inside the job folder"
    for name in _PLACE.findall(path):
        if name not in allowed:
            return f"the path {path} uses {{{name}}}, which is not filled here"
    return None


def read_job_file(job_dir: Path) -> tuple[dict[str, Any] | None, str, list[str]]:
    """The mapping in job.yaml and the comment lines above it."""
    path = Path(job_dir) / JOB_FILE
    try:
        text = path.read_text(encoding="utf-8")
    except OSError:
        return None, "", [f"{JOB_FILE} is missing"]
    try:
        raw = yaml.safe_load(text)
    except yaml.YAMLError as exc:
        return None, "", [f"{JOB_FILE} is not YAML: {str(exc).splitlines()[0]}"]
    if not isinstance(raw, dict):
        return None, "", [f"{JOB_FILE} must be a mapping with `name` and `steps`"]
    head: list[str] = []
    for line in text.splitlines():
        if line.startswith("#") or not line.strip():
            head.append(line)
        else:
            break
    header = "\n".join(head).rstrip("\n")
    return raw, (header + "\n\n" if header.strip() else ""), []


def load_job(job_dir: Path | str) -> tuple[Job | None, list[str]]:
    """Read the job file and check its shape and its graph. The files it
    names are checked by ``validate_job``. Returns the job (None when the
    file cannot be read at all) and the problems."""
    job_dir = Path(job_dir)
    raw, header, problems = read_job_file(job_dir)
    if raw is None:
        return None, problems
    for key in raw:
        if key not in JOB_KEYS:
            problems.append(f"unknown key `{key}`")
    name = raw.get("name")
    if not isinstance(name, str) or not _ID.match(name):
        problems.append("`name` must be lower-case letters, digits and hyphens")
        name = ""
    items = raw.get("steps")
    if not isinstance(items, list) or not items:
        problems.append("`steps` must be a list with at least one step")
        items = []
    steps: list[Step] = []
    seen: set[str] = set()
    for n, item in enumerate(items, 1):
        step, found = _read_step(item, n, seen)
        problems += found
        if step is not None:
            steps.append(step)
    ids = {s.id for s in steps}
    for s in steps:
        for dep in s.depends_on:
            if dep not in ids:
                problems.append(f"{s.id}: depends on unknown step {dep!r}")
    given = _str_list(raw.get("given"))
    if given is None:
        problems.append("`given` must be a list of paths")
        given = []
    for path in given:
        bad = _path_problem(path, ("date",))
        if bad:
            problems.append(bad)
    job = Job(dir=job_dir, name=name, steps=steps, raw=raw, header=header, given=given)
    if not any("depends on unknown" in p for p in problems):
        _, left = _order(steps)
        if left:
            problems.append("cycle among: " + ", ".join(left))
        else:
            problems += _on_fail_problems(steps)
    return job, problems


def _read_step(item: Any, n: int, seen: set[str]) -> tuple[Step | None, list[str]]:
    if not isinstance(item, dict):
        return None, [f"step {n}: must be a mapping"]
    sid = item.get("id")
    if not isinstance(sid, str) or not _ID.match(sid):
        return None, [f"step {n}: the id {sid!r} must be lower-case letters, digits and hyphens"]
    if sid in seen:
        return None, [f"step {n}: the id {sid!r} is used twice"]
    seen.add(sid)
    kind = item.get("kind")
    if kind not in KINDS:
        return None, [f"{sid}: unknown kind {kind!r}"]
    out: list[str] = []
    allowed = COMMON_KEYS + KIND_KEYS[kind]
    for key in item:
        if key not in allowed:
            out.append(f"{sid}: unknown key `{key}`")
    step = Step(id=sid, kind=kind)
    for key in ("depends_on", "inputs", "outputs", "days", "tools", "profiles"):
        if key not in item:
            continue
        got = _str_list(item[key])
        if got is None:
            out.append(f"{sid}: `{key}` must be a list of names")
        else:
            setattr(step, key, got)
    for key in ("foreach", "when", "run", "dry_run", "prompt", "schema", "model", "question"):
        if key not in item:
            continue
        if not isinstance(item[key], str) or not item[key].strip():
            out.append(f"{sid}: `{key}` must be text")
        else:
            setattr(step, key, item[key].strip())
    for key in ("captured", "network"):
        if key not in item:
            continue
        if not isinstance(item[key], bool):
            out.append(f"{sid}: `{key}` must be true or false")
        else:
            setattr(step, key, item[key])
    if "on_fail" in item:
        out += _read_on_fail(item["on_fail"], step, kind)
    if "promoted_from" in item:
        if not isinstance(item["promoted_from"], dict) or kind != "script":
            out.append(f"{sid}: `promoted_from` belongs to a promoted script step")
        else:
            step.promoted_from = dict(item["promoted_from"])
    for day in step.days:
        if day not in DAYS:
            out.append(f"{sid}: unknown day {day!r} (use {', '.join(DAYS)})")
    for tool in step.tools:
        if tool not in TOOLS:
            out.append(f"{sid}: unknown tool {tool!r}")
    if step.dry_run and step.dry_run not in DRY_RUN:
        out.append(f"{sid}: `dry_run` is `flag` or `skip`")
    if kind == "script" and not step.run:
        out.append(f"{sid}: a script step needs `run`")
    if kind == "llm":
        for key in ("prompt", "schema"):
            if not getattr(step, key):
                out.append(f"{sid}: an llm step needs `{key}`")
        if "profiles" in item and not step.profiles and _str_list(item["profiles"]) is not None:
            out.append(f"{sid}: `profiles` names no profile")
        if step.model and step.profiles:
            out.append(f"{sid}: name a `model` or `profiles`, not both")
        if step.profiles:
            from opendaisugi.job.profiles import profile_list

            bad = profile_list(step.profiles)
            if bad:
                out.append(f"{sid}: {bad}")
    if kind == "human" and not step.question:
        out.append(f"{sid}: a human step needs `question`")
    if kind in ("llm", "human") and len(step.outputs) != 1:
        out.append(f"{sid}: a{'n' if kind == 'llm' else ''} {kind} step has exactly one output")
    if kind == "human" and step.foreach:
        out.append(f"{sid}: a human step has no `foreach`")
    places = ("date", "stem") if step.foreach else ("date",)
    paths = step.inputs + step.outputs + [step.prompt, step.schema]
    for path in [p for p in paths if p]:
        bad = _path_problem(path, places)
        if bad:
            out.append(f"{sid}: {bad}")
    for path in step.outputs:
        if any(c in path for c in "*?["):
            out.append(f"{sid}: the output {path} must be one path, not a pattern")
    if step.when:
        bad = _path_problem(step.when, ("date",))
        if bad:
            out.append(f"{sid}: `when` {bad}")
    if step.foreach:
        bad = _path_problem(step.foreach, ("date",))
        if bad:
            out.append(f"{sid}: {bad}")
        if step.outputs and not all("{stem}" in o for o in step.outputs):
            out.append(
                f"{sid}: a foreach step's outputs need {{stem}}, "
                "or each file would overwrite the last"
            )
    if step.run:
        try:
            words = shlex.split(step.run)
        except ValueError:
            words = []
        if not words:
            out.append(f"{sid}: `run` does not read as a command")
        else:
            bad = _path_problem(words[0], ())
            if bad:
                out.append(f"{sid}: {bad}")
            run_places = ("date", "stem", "file") if step.foreach else ("date",)
            for word in words[1:]:
                for name in _PLACE.findall(word):
                    if name not in run_places:
                        out.append(f"{sid}: `run` uses {{{name}}}, which is not filled here")
    return step, out


def _read_on_fail(value: Any, step: Step, kind: str) -> list[str]:
    """Read a step's ``on_fail`` into ``step.redo`` and ``step.redo_from``.
    Whether ``redo`` names an llm step this one depends on is checked once
    the graph is read."""
    sid = step.id
    if kind != "script":
        return [f"{sid}: `on_fail` belongs to a script step"]
    if not isinstance(value, dict) or not isinstance(value.get("redo"), str):
        return [f"{sid}: `on_fail` must be a mapping with `redo` and an optional `from`"]
    out = [f"{sid}: `on_fail` has an unknown key `{k}`" for k in value if k not in ON_FAIL_KEYS]
    step.redo = value["redo"].strip()
    if not step.redo:
        out.append(f"{sid}: `on_fail` must be a mapping with `redo` and an optional `from`")
    if "from" in value:
        src = value["from"]
        if not isinstance(src, str) or not src.strip():
            out.append(f"{sid}: `on_fail.from` must be text")
        else:
            step.redo_from = src.strip()
    if step.foreach:
        out.append(f"{sid}: a foreach step has no `on_fail`")
    return out


def _on_fail_problems(steps: list[Step]) -> list[str]:
    """The ``on_fail`` checks that need the whole graph: ``redo`` names an
    llm step this step depends on, directly or not, and ``from`` is one
    path this step writes."""
    by_id = {s.id: s for s in steps}
    out: list[str] = []
    for s in steps:
        if s.redo:
            seen: set[str] = set()
            todo = list(s.depends_on)
            while todo:
                dep = todo.pop()
                if dep not in seen and dep in by_id:
                    seen.add(dep)
                    todo += by_id[dep].depends_on
            target = by_id.get(s.redo)
            if s.redo not in seen or target is None or target.kind != "llm":
                out.append(
                    f"{s.id}: `on_fail.redo` must name an llm step this step depends on, "
                    "directly or not"
                )
        if s.redo_from:
            src = s.redo_from
            bad = _path_problem(src, ("date",))
            if bad:
                out.append(f"{s.id}: `on_fail.from` {bad}")
            elif any(c in src for c in "*?[") or src.endswith("/"):
                out.append(f"{s.id}: `on_fail.from` {src} must be one path, not a pattern")
            elif not any(_makes(o, src) for o in s.outputs):
                out.append(f"{s.id}: `on_fail.from` {src} must be a file this step writes")
    return out


def _order(steps: list[Step]) -> tuple[list[Step], list[str]]:
    """The steps in graph order: at each turn, the first step in file order
    whose dependencies are all placed. Also the ids left over (a cycle)."""
    placed: list[Step] = []
    done: set[str] = set()
    left = list(steps)
    while left:
        ready = next((s for s in left if all(d in done for d in s.depends_on)), None)
        if ready is None:
            break
        placed.append(ready)
        done.add(ready.id)
        left.remove(ready)
    return placed, [s.id for s in left]


def step_order(job: Job) -> list[Step]:
    """The job's steps in the order a run takes them."""
    return _order(job.steps)[0]


def ancestors(job: Job, step: Step) -> list[Step]:
    """Every step ``step`` depends on, directly or through another step."""
    seen: dict[str, Step] = {}
    todo = list(step.depends_on)
    while todo:
        dep = job.step(todo.pop())
        if dep is not None and dep.id not in seen:
            seen[dep.id] = dep
            todo += dep.depends_on
    return list(seen.values())


def _makes(output: str, wanted: str) -> bool:
    """Whether a step that writes ``output`` makes the input ``wanted``.
    Both are as written in the file, placeholders included."""
    if output == wanted or fnmatchcase(output, wanted):
        return True
    if wanted.endswith("/") and fnmatchcase(output, wanted + "*"):
        return True
    if output.endswith("/") and wanted.startswith(output):
        return True
    return "{stem}" in output and fnmatchcase(wanted, output.replace("{stem}", "*"))


def _present(job_dir: Path, path: str) -> bool:
    if "{" in path:
        return False
    return bool(globlib.glob(str(job_dir / path)))


def script_program(step: Step) -> str:
    """The program a script step runs: the first word of ``run``."""
    return shlex.split(step.run)[0]


def fill(text: str, *, date: str, stem: str = "", file: str = "") -> str:
    """``text`` with {date}, {stem} and {file} filled in."""
    return text.replace("{date}", date).replace("{stem}", stem).replace("{file}", file)


def script_command(
    step: Step, *, date: str, stem: str = "", file: str = "", dry_run: bool = False
) -> str:
    """The shell command of a script step: its ``run`` line with the
    placeholders filled, each word quoted, run from the job folder. The
    program keeps the path the file gives it, so the envelope can name the
    script itself. A dry run adds ``--dry-run`` when the step says the
    program takes it."""
    words = [fill(w, date=date, stem=stem, file=file) for w in shlex.split(step.run)]
    if "/" not in words[0]:
        words[0] = "./" + words[0]
    if dry_run and step.dry_run == "flag":
        words.append("--dry-run")
    return shlex.join(words)


def read_envelope(job_dir: Path):
    """The job's envelope, or a problem line."""
    from opendaisugi.models import Envelope

    path = Path(job_dir) / ENVELOPE_FILE
    try:
        raw = yaml.safe_load(path.read_text(encoding="utf-8"))
    except OSError:
        return None, f"{ENVELOPE_FILE} is missing: a job runs only inside its envelope"
    except yaml.YAMLError as exc:
        return None, f"{ENVELOPE_FILE} is not YAML: {str(exc).splitlines()[0]}"
    try:
        return Envelope.model_validate(raw), None
    except ValueError as exc:
        return None, f"{ENVELOPE_FILE} is not an envelope: {str(exc).splitlines()[0]}"


def read_schema(job_dir: Path, rel: str) -> tuple[dict | None, list[str]]:
    """A step's JSON Schema file and the problems in it."""
    try:
        schema = json.loads((Path(job_dir) / rel).read_text(encoding="utf-8"))
    except OSError:
        return None, [f"schema not found: {rel}"]
    except ValueError:
        return None, [f"schema {rel} is not JSON"]
    found = check_schema(schema)
    if found:
        return None, [f"schema {rel}: {p}" for p in found]
    return schema, []


def step_refusal(job: Job, step: Step, envelope, command: str) -> str | None:
    """Why the envelope does not allow a script step's command, or None."""
    from opendaisugi.models import ActionPlan, ShellStep
    from opendaisugi.verify import verify

    if step.network and not envelope.permissions.network:
        return "the step uses the network and the envelope does not allow it"
    plan = ActionPlan(
        source="job", task=f"job {job.name}", steps=[ShellStep(id=step.id, command=command)]
    )
    result = verify(plan, envelope)
    if result.ok:
        return None
    return result.violations[0].message if result.violations else "not proven"


def envelope_problems(job: Job, envelope, date: str = "2000-01-01") -> list[str]:
    """One line per script step the envelope does not allow."""
    out: list[str] = []
    for step in job.steps:
        if step.kind != "script":
            continue
        command = script_command(step, date=date, stem="item", file="item")
        why = step_refusal(job, step, envelope, command)
        if why:
            out.append(f"{step.id}: outside the envelope: {why}")
    return out


def validate_job(job_dir: Path | str, *, envelope_check: bool = True) -> list[str]:
    """Every problem in a job folder: the file's shape, the graph, each
    input (made by an earlier step, or in the folder), the scripts, the
    prompts, the schemas and the envelope. An empty list means the job can
    run. A run passes ``envelope_check=False`` and verifies the script steps
    itself, with the run's own date, so a refusal is recorded."""
    job_dir = Path(job_dir)
    job, problems = load_job(job_dir)
    if job is None:
        return problems
    every_output = [o for s in job.steps for o in s.outputs]
    for step in job.steps:
        earlier = [o for s in ancestors(job, step) for o in s.outputs]
        wanted = list(step.inputs) + ([step.foreach] if step.foreach else [])
        for path in wanted:
            # A pattern with no {date} reads what earlier runs left, so any
            # step of the job may be its maker.
            across_runs = "*" in path and "{date}" not in path
            makers = (every_output if across_runs else earlier) + job.given
            if any(_makes(o, path) for o in makers) or _present(job_dir, path):
                continue
            problems.append(
                f"{step.id}: input {path} is made by no earlier step and is not in the job folder"
            )
        if step.kind == "script" and step.run:
            try:
                program = script_program(step)
            except (ValueError, IndexError):
                continue
            target = job_dir / program
            if not target.is_file():
                problems.append(f"{step.id}: script not found: {program}")
            elif not os.access(target, os.X_OK):
                problems.append(f"{step.id}: script is not executable: {program}")
        if step.kind == "llm":
            if step.prompt and not (job_dir / step.prompt).is_file():
                problems.append(f"{step.id}: prompt not found: {step.prompt}")
            if step.schema:
                _, found = read_schema(job_dir, step.schema)
                problems += [f"{step.id}: {p}" for p in found]
    envelope, bad = read_envelope(job_dir)
    if bad:
        problems.append(bad)
    elif not problems and envelope_check:
        problems += envelope_problems(job, envelope)
    return problems


def dump_job(job: Job) -> str:
    """The text of a job file for ``job.raw``: the comment lines the file
    began with, then the mapping in its own key order."""
    body = yaml.safe_dump(job.raw, sort_keys=False, allow_unicode=True, width=100)
    return job.header + body
