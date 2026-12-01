"""Run a job: its steps in graph order, the record, and the trace.

- A script step becomes a ShellStep. Every script step is verified against
  the job's envelope before anything runs, and each one again as it runs
  under the supervisor, from the job folder.
- An llm step is one model call per input (or per ``foreach`` file). The
  answer is checked against the step's schema and written to its output.
- A human step stops what depends on it. The run ends as ``waiting`` with
  the question in ``runs/<run id>/waiting.json``; ``answer_job`` goes on.
- A failed or waiting step blocks only the steps that depend on it.
- A script step with ``on_fail`` that exits non-zero sends its ``redo``
  llm step back once, for the items its ``from`` file names (else all of
  them), with the reasons added to the prompt, and then runs once more.
  The script's entry says what was redone (``redone``) and keeps the redo's
  items (``redo_items``). A dry run does no redo.

A dry run runs the scripts (with ``--dry-run`` where a step says the
program takes it, not at all where it says ``skip``) and makes no model
call: an llm step's output is taken from a stand-in, a file already at the
output's place.

The record of a run is ``runs/<run id>/run.json``. The inputs and outputs
of each llm step are kept by content hash in ``runs/blobs/`` so a later
promotion can replay them. The journal gets one trace per run, with hashes
and statuses only.
"""

from __future__ import annotations

import asyncio
import dataclasses
import datetime
import glob as globlib
import hashlib
import json
import os
import re
import signal
import subprocess
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable

from opendaisugi.job.schema import validate
from opendaisugi.job.spec import (
    DAYS,
    Job,
    Step,
    fill,
    load_job,
    read_envelope,
    read_schema,
    script_command,
    step_order,
    step_refusal,
    valid_date,
    validate_job,
)

RUNS = "runs"
BLOBS = "blobs"
RECORD = "run.json"
WAITING = "waiting.json"

# A step in one of these states lets the steps after it run.
DONE = ("ok", "skipped", "stand-in", "answered")
# A step in one of these states is not looked at again when a run goes on.
SETTLED = DONE + ("failed", "rejected", "waiting")

# The most input text one model call is given.
MAX_INPUT_BYTES = 4 * 1024 * 1024
# How much of a script's output the supervisor is handed back.
MAX_OUTPUT_BYTES = 64 * 1024

_RUN_ID = re.compile(r"^\d{4,}$")

ModelCall = Callable[[str, str, list[str]], str]


@dataclass
class RunOptions:
    """What a run needs from its caller.

    ``model_call(model, prompt, tools)`` returns the model's answer as
    text; None uses the configured client, which gives a step its tools
    (``search``) on the claude-code backend only. ``approval`` is the supervisor's
    approval strategy; None is the default one (allowlist, DAISUGI_APPROVE,
    a terminal prompt, else deny). ``data_dir`` holds the journal; None
    writes no trace. ``origin`` is a fenced caller's origin and
    ``executors`` its fenced executors: both carry through to every script
    step and to the trace. ``is_local(model)`` is the trace check's
    question; None asks ``model_locality``. ``self_improve`` is the config
    setting; when false, a run never looks at promotion. ``profiles`` is
    the agent profiles (``--profile`` then ``--fallback-profiles``) a step
    that names neither ``model`` nor ``profiles`` runs on; empty keeps the
    configured model. ``resolve_profile(name)`` is a profile ready to call,
    or why not; None reads config.yaml's agent profiles in ``data_dir``.
    """

    model_call: ModelCall | None = None
    default_model: str = ""
    approval: Any = None
    data_dir: Path | None = None
    origin: dict | None = None
    executors: dict | None = None
    is_local: Callable[[str], bool] | None = None
    self_improve: bool = False
    meta_dir: Path | None = None
    profiles: list[str] = field(default_factory=list)
    resolve_profile: Any = None


@dataclass
class RunResult:
    """What a run came to. ``status`` is succeeded, failed, waiting or
    rejected for a run that has a record, and invalid or refused (with
    ``problems``) for one that never started."""

    status: str
    id: str = ""
    job: str = ""
    date: str = ""
    dry_run: bool = False
    steps: list[dict] = field(default_factory=list)
    trace_id: str | None = None
    problems: list[str] = field(default_factory=list)
    improve: Any = None


# What `tools: [search]` allows on the claude-code backend: Claude Code's own
# web search tool, and nothing else.
SEARCH_CLAUDE_ARGS = ("--allowedTools", "WebSearch")
SEARCH_NEEDS_CLAUDE = (
    "the search tool needs the claude-code backend: no search API is set up for the HTTP backend"
)


def tool_refusal(model: str, tools: list[str]) -> str | None:
    """Why the configured client cannot give a step its tools, or None.

    The one tool is ``search``. On the claude-code backend it is
    ``claude -p`` with its web search tool allowed. The HTTP backend would
    need a search API to back a tool the model calls, and daisugi has no
    setting for one, so there the step is refused before a request is made.
    """
    if not tools:
        return None
    from opendaisugi.llm import resolve_backend

    try:
        backend = resolve_backend(model=model)
    except Exception:  # noqa: BLE001 - the call itself reports a backend that does not resolve
        return None
    return None if backend.strip() == "claude-code" else SEARCH_NEEDS_CLAUDE


def default_model_call(model: str, prompt: str, tools: list[str]) -> str:
    """One call to the configured model client. With ``tools`` (``search``)
    it is ``claude -p`` with its web search tool allowed, under the HTTP
    client's time limit, since a search takes longer than a plain call."""
    if tools:
        why = tool_refusal(model, tools)
        if why:
            raise RuntimeError(why)
        from opendaisugi.claude_code_llm import call_claude_p_async
        from opendaisugi.llm import preflight
        from opendaisugi.llm_client import resolve_timeout

        preflight(model=model)
        return asyncio.run(
            call_claude_p_async(
                f"[user]\n{prompt}",
                timeout_s=resolve_timeout(None),
                extra_args=SEARCH_CLAUDE_ARGS,
            )
        )
    from opendaisugi.llm import get_model_client

    client = get_model_client(model)
    reply = asyncio.run(
        client.chat.completions.create(model=model, messages=[{"role": "user", "content": prompt}])
    )
    return reply if isinstance(reply, str) else str(reply)


# --- small helpers ---------------------------------------------------------


def _now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _hash_json(value: Any) -> str:
    text = json.dumps(value, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
    return sha256_bytes(text.encode("utf-8"))


def write_json(path: Path, value: Any) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    text = json.dumps(value, indent=1, ensure_ascii=False, sort_keys=True) + "\n"
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(text, encoding="utf-8")
    os.replace(tmp, path)


def files_of(job_dir: Path, pattern: str) -> list[str]:
    """The files a filled-in input or output names, as sorted paths
    relative to the job folder: the file itself, each match of a pattern,
    and every file under a folder."""
    found: set[str] = set()
    for match in globlib.glob(str(job_dir / pattern)):
        p = Path(match)
        if p.is_dir():
            for sub in p.rglob("*"):
                if sub.is_file():
                    found.add(str(sub.relative_to(job_dir)))
        elif p.is_file():
            found.add(str(p.relative_to(job_dir)))
    return sorted(found)


def hash_files(job_dir: Path, paths: list[str], date: str) -> tuple[list[dict], str]:
    """Each file's path and SHA-256, and one hash over them all. In the
    one hash the run's date reads as {date}, so the same files on another
    night give the same hash."""
    rows = [{"path": p, "sha256": sha256_bytes((job_dir / p).read_bytes())} for p in paths]
    return rows, _hash_json([[r["path"].replace(date, "{date}"), r["sha256"]] for r in rows])


_FENCE = re.compile(r"```[A-Za-z0-9_-]*\n(.*?)\n```", re.S)


def parse_answer(text: str) -> tuple[Any, str | None]:
    """A model's answer as JSON: the whole text, else the first code fence
    in it, else the span from its first { to its last }, so prose a model
    puts around the JSON is left out."""
    body = text.strip()
    tries = [body]
    m = _FENCE.search(body)
    if m:
        tries.append(m.group(1))
    start, end = body.find("{"), body.rfind("}")
    if 0 <= start < end:
        tries.append(body[start : end + 1])
    for t in tries:
        try:
            return json.loads(t), None
        except ValueError:
            continue
    return None, "not JSON"


def canonical(value: Any) -> str:
    """The text an llm step's output file holds."""
    return json.dumps(value, indent=1, ensure_ascii=False, sort_keys=True) + "\n"


class JobShellExecutor:
    """Runs one script step from the job folder, with its output sent to a
    log file in the run's folder. The whole process group is ended on a
    timeout."""

    def __init__(self, cwd: Path, log: Path) -> None:
        self.cwd = cwd
        self.log = log

    def run(self, step, *, timeout_s: int, max_output_bytes: int):
        from opendaisugi.executor import ExecutorResult

        self.log.parent.mkdir(parents=True, exist_ok=True)
        start = time.monotonic()
        timed_out = False
        with self.log.open("wb") as out:
            proc = subprocess.Popen(
                step.command,
                shell=True,
                cwd=self.cwd,
                stdin=subprocess.DEVNULL,
                stdout=out,
                stderr=subprocess.STDOUT,
                start_new_session=True,
            )
            try:
                rc = proc.wait(timeout=timeout_s)
            except subprocess.TimeoutExpired:
                timed_out = True
                for sig in (signal.SIGTERM, signal.SIGKILL):
                    try:
                        os.killpg(proc.pid, sig)
                    except ProcessLookupError:
                        break
                    try:
                        proc.wait(timeout=2)
                        break
                    except subprocess.TimeoutExpired:
                        continue
                rc = proc.wait()
        size = self.log.stat().st_size
        with self.log.open("rb") as fh:
            fh.seek(max(0, size - min(max_output_bytes, MAX_OUTPUT_BYTES)))
            tail = fh.read().decode("utf-8", errors="replace")
        return ExecutorResult(
            rc=rc,
            stdout=tail,
            duration_ms=(time.monotonic() - start) * 1000.0,
            timed_out=timed_out,
        )


# --- the run ---------------------------------------------------------------


@dataclass
class _Run:
    """A run in progress."""

    job: Job
    envelope: Any
    options: RunOptions
    record: dict
    dir: Path
    shell_steps: list = field(default_factory=list)

    @property
    def date(self) -> str:
        return self.record["date"]

    @property
    def dry_run(self) -> bool:
        return self.record["dry_run"]

    def entry(self, step_id: str) -> dict | None:
        for e in self.record["steps"]:
            if e["step"] == step_id:
                return e
        return None

    def put(self, entry: dict) -> None:
        steps = self.record["steps"]
        for i, e in enumerate(steps):
            if e["step"] == entry["step"]:
                steps[i] = entry
                return
        steps.append(entry)


def runs_dir(job_dir: Path) -> Path:
    return Path(job_dir) / RUNS


def _new_run_dir(job_dir: Path) -> Path:
    base = runs_dir(job_dir)
    base.mkdir(parents=True, exist_ok=True)
    while True:
        taken = [int(p.name) for p in base.iterdir() if _RUN_ID.match(p.name)]
        path = base / f"{max(taken, default=0) + 1:04d}"
        try:
            path.mkdir()
            return path
        except FileExistsError:
            continue


def job_origin(job: str, origin: dict | None) -> dict:
    """The origin a job's trace carries: the caller's own (a fenced pane's
    mark stays as it is), or ``fenced: false`` for this box's own work,
    with the job's name."""
    base = dict(origin) if origin is not None else {"fenced": False}
    base["job"] = job
    return base


def start_run(
    job: Job, envelope: Any, options: RunOptions, *, date: str, dry_run: bool, extra: dict
) -> _Run:
    """Make the run's folder and its empty record."""
    path = _new_run_dir(job.dir)
    record = {
        "id": path.name,
        "job": job.name,
        "date": date,
        "dry_run": dry_run,
        "status": "running",
        "started_at": _now(),
        "ended_at": None,
        "origin": job_origin(job.name, options.origin),
        "trace_id": None,
        "steps": [],
    }
    record.update(extra)
    return _Run(job=job, envelope=envelope, options=options, record=record, dir=path)


def _invalid(problems: list[str], status: str = "invalid") -> RunResult:
    return RunResult(status=status, problems=problems)


def run_job(
    job_dir: Path | str,
    *,
    date: str | None = None,
    dry_run: bool = False,
    from_step: str | None = None,
    options: RunOptions | None = None,
) -> RunResult:
    """Run the job in ``job_dir`` for ``date`` (today when None)."""
    job_dir = Path(job_dir)
    options = options or RunOptions()
    if date is None:
        date = datetime.date.today().isoformat()
    if not valid_date(date):
        return _invalid([f"the date must be YYYY-MM-DD or YYYY-MM-DD-suffix, not {date!r}"])
    problems = validate_job(job_dir, envelope_check=False)
    if problems:
        return _invalid(problems)
    job, _ = load_job(job_dir)
    envelope, _ = read_envelope(job_dir)
    assert job is not None and envelope is not None
    if from_step is not None and job.step(from_step) is None:
        return _invalid([f"--from names no step: {from_step}"])
    extra: dict[str, Any] = {"from": from_step}
    if options.profiles:
        extra["profiles"] = list(options.profiles)
    run = start_run(job, envelope, options, date=date, dry_run=dry_run, extra=extra)
    rejected = _verify_all(run)
    if rejected:
        for entry in rejected:
            run.put(entry)
    else:
        _advance(run)
    return _then_improve(run, finish_run(run))


def answer_job(
    job_dir: Path | str,
    run_id: str,
    step_id: str,
    *,
    file: Path | str | None = None,
    yes: bool = False,
    options: RunOptions | None = None,
) -> RunResult:
    """Answer a waiting human step and go on with the run. The answer is
    the content of ``file``, or ``{"answer": "yes"}`` with ``yes``."""
    job_dir = Path(job_dir)
    options = options or RunOptions()
    if (file is None) == (not yes):
        return _invalid(["give the answer as a file, or say yes: one of the two"], "refused")
    path = runs_dir(job_dir) / run_id
    if not _RUN_ID.match(run_id) or not (path / RECORD).is_file():
        return _invalid([f"no run {run_id}"], "refused")
    problems = validate_job(job_dir, envelope_check=False)
    if problems:
        return _invalid(problems)
    job, _ = load_job(job_dir)
    envelope, _ = read_envelope(job_dir)
    assert job is not None and envelope is not None
    record = json.loads((path / RECORD).read_text(encoding="utf-8"))
    if isinstance(record.get("profiles"), list):
        # A run goes on with the profiles it started with.
        options = dataclasses.replace(options, profiles=[str(n) for n in record["profiles"]])
    run = _Run(job=job, envelope=envelope, options=options, record=record, dir=path)
    entry = run.entry(step_id)
    step = job.step(step_id)
    if entry is None or step is None or entry["status"] != "waiting":
        return _invalid([f"step {step_id} of run {run_id} is not waiting"], "refused")
    if file is not None:
        try:
            data = Path(file).read_bytes()
        except OSError:
            return _invalid([f"the answer file {file} cannot be read"], "refused")
    else:
        data = canonical({"answer": "yes"}).encode("utf-8")
    out = fill(step.outputs[0], date=run.date)
    target = job_dir / out
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(data)
    entry["status"] = "answered"
    entry["output_hash"] = sha256_bytes(data)
    rejected = _verify_all(run)
    if rejected:
        for e in rejected:
            run.put(e)
    else:
        _advance(run)
    return _then_improve(run, finish_run(run))


def _plan(job: Job, steps: list) -> Any:
    from opendaisugi.models import ActionPlan

    return ActionPlan(source="job", task=f"job {job.name}", steps=steps)


def _verify_all(run: _Run) -> list[dict]:
    """Verify every script step that has not run yet against the envelope,
    before any of them runs. Returns one rejected entry per refused step,
    or an empty list. The result is kept for the trace."""
    from opendaisugi.models import ShellStep
    from opendaisugi.verify import verify

    rejected: list[dict] = []
    checked = []
    for step in step_order(run.job):
        prior = run.entry(step.id)
        if step.kind != "script" or (prior and prior["status"] in SETTLED):
            continue
        command = script_command(step, date=run.date, stem="item", file="item", dry_run=run.dry_run)
        checked.append(ShellStep(id=step.id, command=command))
        why = step_refusal(run.job, step, run.envelope, command)
        if why:
            rejected.append(_entry(step, "rejected", reason=why))
    run.record["_verification"] = verify(_plan(run.job, checked), run.envelope)
    return rejected


def _entry(step: Step, status: str, **more: Any) -> dict:
    entry = {
        "step": step.id,
        "kind": step.kind,
        "status": status,
        "input_hash": None,
        "output_hash": None,
        "exit": None,
        "validation": None,
        "duration_ms": 0.0,
    }
    entry.update(more)
    return entry


def _advance(run: _Run) -> None:
    """Take each step in graph order once. A step whose dependencies are
    not all done is blocked, and looked at again if the run goes on."""
    order = step_order(run.job)
    before_from: set[str] = set()
    start = run.record.get("from")
    if start:
        for step in order:
            if step.id == start:
                break
            before_from.add(step.id)
    for step in order:
        prior = run.entry(step.id)
        if prior is not None and prior["status"] in SETTLED:
            continue
        if step.id in before_from:
            run.put(_entry(step, "skipped", reason="before --from"))
            continue
        states = [(run.entry(d) or {}).get("status") for d in step.depends_on]
        if any(s not in DONE for s in states):
            run.put(_entry(step, "blocked"))
            continue
        run.put(_run_step(run, step))
        _save(run)


def _holds_something(path: Path) -> bool:
    """A `when` file holds something: it exists and is not empty, and when
    it is JSON, it is not an empty list or mapping."""
    try:
        text = path.read_text(encoding="utf-8").strip()
    except OSError:
        return False
    if not text:
        return False
    try:
        return json.loads(text) not in ([], {}, None, "")
    except ValueError:
        return True


def _weekday(date: str) -> str:
    return DAYS[datetime.date.fromisoformat(date[:10]).weekday()]


def _run_step(run: _Run, step: Step) -> dict:
    day = _weekday(run.date)
    if step.days and day not in step.days:
        return _entry(step, "skipped", reason=f"does not run on {day}")
    if step.when:
        rel = fill(step.when, date=run.date)
        if not _holds_something(run.job.dir / rel):
            return _entry(step, "skipped", reason=f"nothing in {rel}")
    if step.kind == "human":
        return _entry(step, "waiting")
    if not step.foreach:
        return _run_item(run, step, stem="", file="")
    pattern = fill(step.foreach, date=run.date)
    files = [f for f in files_of(run.job.dir, pattern) if (run.job.dir / f).stat().st_size > 0]
    items = []
    for f in files:
        stem = Path(f).stem
        item = _run_item(run, step, stem=stem, file=f)
        item["item"] = stem
        item["file"] = f
        items.append(item)
        _save(run)
    return _fold(step, items)


def _fold(step: Step, items: list[dict]) -> dict:
    """One entry for a foreach step, from its items."""
    states = [i["status"] for i in items]
    if "failed" in states or "rejected" in states:
        status = "failed"
    elif "ok" in states:
        status = "ok"
    elif "stand-in" in states:
        status = "stand-in"
    else:
        status = "skipped"
    entry = _entry(
        step,
        status,
        duration_ms=round(sum(i["duration_ms"] for i in items), 1),
        input_hash=_hash_json([i["input_hash"] for i in items]),
        output_hash=_hash_json([i["output_hash"] for i in items]),
        items=items,
    )
    if not items:
        entry["reason"] = "no file to work on"
    for key in ("step", "kind"):
        for i in items:
            i.pop(key, None)
    return entry


def _run_item(run: _Run, step: Step, *, stem: str, file: str) -> dict:
    started = time.monotonic()
    if step.kind == "script":
        entry = _run_script(run, step, stem=stem, file=file)
        if step.redo and not run.dry_run and isinstance(entry["exit"], int) and entry["exit"] > 0:
            entry = _redo_and_again(run, step, entry)
    else:
        entry = run_llm(run, step, stem=stem, file=file)
    entry["duration_ms"] = round((time.monotonic() - started) * 1000.0, 1)
    return entry


def _outputs(step: Step, run: _Run, stem: str) -> list[str]:
    return [fill(o, date=run.date, stem=stem) for o in step.outputs]


def _missing_output(job_dir: Path, outputs: list[str]) -> str | None:
    for out in outputs:
        target = job_dir / out
        if not (target.is_dir() if out.endswith("/") else target.exists()):
            return out
    return None


def _input_files(run: _Run, step: Step, stem: str, file: str) -> list[str]:
    found: list[str] = [file] if file else []
    for pattern in step.inputs:
        for f in files_of(run.job.dir, fill(pattern, date=run.date, stem=stem)):
            if f not in found:
                found.append(f)
    return found


def _stand_in(run: _Run, step: Step, stem: str) -> dict:
    """A step a dry run does not run: its outputs are taken as they lie."""
    outputs = _outputs(step, run, stem)
    if outputs and _missing_output(run.job.dir, outputs) is None:
        files = [f for o in outputs for f in files_of(run.job.dir, o)]
        _, digest = hash_files(run.job.dir, files, run.date)
        return _entry(step, "stand-in", output_hash=digest, reason="dry run")
    return _entry(step, "skipped", reason="dry run, and no stand-in")


def run_command(
    run: _Run, shell_id: str, command: str, *, cwd: Path, log: Path
) -> tuple[str, int | None, str | None]:
    """Verify one command against the envelope and run it under the
    supervisor. Returns the status (ok, failed or rejected), the exit code
    and a reason."""
    from opendaisugi.models import ShellStep
    from opendaisugi.run_session import RunStatus
    from opendaisugi.supervisor import Supervisor

    shell = ShellStep(id=shell_id, command=command)
    executors = run.options.executors or {"shell": JobShellExecutor(cwd, log)}
    supervisor = Supervisor(
        executors=executors,
        approval=run.options.approval,
        journal=None,
        step_timeout_s=run.envelope.permissions.max_execution_time_s,
        max_output_bytes=MAX_OUTPUT_BYTES,
    )
    session = asyncio.run(supervisor.run(_plan(run.job, [shell]), run.envelope))
    if session.status == RunStatus.REJECTED:
        found = session.verification.violations
        return "rejected", None, found[0].message if found else "not proven"
    run.shell_steps.append(shell)
    outcome = session.steps[0] if session.steps else None
    if session.status == RunStatus.SUCCEEDED and outcome is not None:
        return "ok", outcome.rc, None
    if outcome is None:
        return "failed", None, "the step did not run"
    if outcome.approved_by == "denied" or outcome.rc is None:
        return "failed", None, "not approved" if outcome.approved_by == "denied" else "did not run"
    return "failed", outcome.rc, f"exit {outcome.rc}"


REDO_CLOSE = "Answer again, fixing it, with only the JSON the schema asks for.\n"


def redo_note(reasons: list[str]) -> str:
    """What a redone llm item is told after its prompt: the check's
    reasons, one a line, or that a check failed when there are none."""
    if not reasons:
        return f"\n\nA check failed on your last answer.\n{REDO_CLOSE}"
    lines = "".join(f"- {r}\n" for r in reasons)
    return f"\n\nA check failed on your last answer:\n{lines}{REDO_CLOSE}"


def redo_reasons(job_dir: Path, rel: str) -> dict[str, list[str]] | None:
    """The ``redo`` mapping of a failed script's file: item stem to the
    reasons. None when there is no file, no JSON, or no such mapping (then
    every item is redone)."""
    if not rel:
        return None
    try:
        doc = json.loads((job_dir / rel).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    redo = doc.get("redo") if isinstance(doc, dict) else None
    if not isinstance(redo, dict):
        return None
    out: dict[str, list[str]] = {}
    for stem, reasons in redo.items():
        if isinstance(reasons, list):
            out[stem] = [r for r in reasons if isinstance(r, str)]
        else:
            out[stem] = []
    return out


def _redo_and_again(run: _Run, step: Step, failed: dict) -> dict:
    """A script with ``on_fail`` exited non-zero: run its llm step again for
    the items named, then the script once more. Returns the script's entry:
    the second run's, with what was redone; or the first one as it was when
    there is nothing to redo."""
    target = run.job.step(step.redo)
    prior = run.entry(step.redo)
    if target is None or prior is None:
        return failed
    named = redo_reasons(run.job.dir, fill(step.redo_from, date=run.date))
    if target.foreach:
        if prior.get("reason") == "before --from":
            # A rerun from a later step: the items are those whose output is
            # on disk from the run before.
            pattern = fill(target.foreach, date=run.date)
            done = [
                (Path(f).stem, f)
                for f in files_of(run.job.dir, pattern)
                if _missing_output(run.job.dir, _outputs(target, run, Path(f).stem)) is None
            ]
        else:
            done = [
                (i["item"], i.get("file", ""))
                for i in prior.get("items") or []
                if i.get("status") == "ok"
            ]
        todo = [(stem, f) for stem, f in done if named is None or stem in named]
    else:
        ok = prior["status"] == "ok" or (
            prior.get("reason") == "before --from"
            and _missing_output(run.job.dir, _outputs(target, run, "")) is None
        )
        todo = [("", "")] if ok else []
    if not todo:
        failed["not_redone"] = f"no item of {target.id} to redo"
        return failed
    items = []
    for stem, file in todo:
        if target.foreach:
            reasons = (named or {}).get(stem, [])
        else:
            reasons = [r for rs in (named or {}).values() for r in rs]
        note = redo_note(reasons)
        started = time.monotonic()
        item = run_llm(run, target, stem=stem, file=file, note=note)
        item["duration_ms"] = round((time.monotonic() - started) * 1000.0, 1)
        item.pop("step", None)
        item.pop("kind", None)
        if target.foreach:
            item["item"] = stem
            item["file"] = file
        items.append(item)
        _save(run)
    entry = _run_script(run, step, stem="", file="", again=True)
    entry["redone"] = {"step": target.id, "items": [stem for stem, _ in todo if stem]}
    entry["redo_items"] = items
    return entry


def _run_script(run: _Run, step: Step, *, stem: str, file: str, again: bool = False) -> dict:
    if run.dry_run and step.dry_run == "skip":
        return _stand_in(run, step, stem)
    job_dir = run.job.dir
    inputs, input_hash = hash_files(job_dir, _input_files(run, step, stem, file), run.date)
    command = script_command(step, date=run.date, stem=stem, file=file, dry_run=run.dry_run)
    name = f"{step.id}.{stem}" if stem else step.id
    if again:
        name += ".again"
    outputs = _outputs(step, run, stem)
    for out in outputs:
        # The folder an output goes in is there before the script runs.
        (job_dir / out.rstrip("/")).parent.mkdir(parents=True, exist_ok=True)
    status, rc, reason = run_command(
        run, name, command, cwd=job_dir, log=run.dir / "logs" / f"{name}.log"
    )
    entry = _entry(step, status, exit=rc, input_hash=input_hash)
    if reason:
        entry["reason"] = reason
    if status != "ok":
        return entry
    missing = _missing_output(job_dir, outputs)
    if missing:
        entry.update(status="failed", reason=f"did not write {missing}")
        return entry
    files = [f for o in outputs for f in files_of(job_dir, o)]
    _, entry["output_hash"] = hash_files(job_dir, files, run.date)
    schema_rel = (step.promoted_from or {}).get("schema")
    if schema_rel:
        # A promoted script still answers to the schema its llm step had.
        entry["validation"] = _check_file(job_dir, outputs[0], schema_rel)
        if entry["validation"] != "ok":
            entry.update(status="failed", reason="the promoted script's output broke the schema")
    return entry


def _check_file(job_dir: Path, rel: str, schema_rel: str) -> str:
    schema, problems = read_schema(job_dir, schema_rel)
    if schema is None:
        return "invalid: " + problems[0]
    try:
        value = json.loads((job_dir / rel).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return "invalid: not JSON"
    found = validate(value, schema)
    return "ok" if not found else "invalid: " + found[0]


def store_blob(job_dir: Path, data: bytes) -> str:
    """Keep ``data`` under its hash in runs/blobs/. Returns the hash."""
    digest = sha256_bytes(data)
    path = runs_dir(job_dir) / BLOBS / digest
    if not path.exists():
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_name(path.name + ".tmp")
        tmp.write_bytes(data)
        os.replace(tmp, path)
    return digest


def read_blob(job_dir: Path, digest: str) -> bytes:
    return (runs_dir(job_dir) / BLOBS / digest).read_bytes()


def build_prompt(job_dir: Path, step: Step, files: list[str], *, date: str, stem: str) -> str:
    """The text one model call is given: the prompt file with {date} and
    {stem} filled in, then each input file under a line with its path."""
    text = (job_dir / step.prompt).read_text(encoding="utf-8")
    parts = [fill(text, date=date, stem=stem).rstrip("\n")]
    for f in files:
        body = (job_dir / f).read_bytes().decode("utf-8", errors="replace")
        parts.append(f"--- {f} ---\n{body.rstrip(chr(10))}")
    return "\n\n".join(parts) + "\n"


def _is_local(run: _Run, model: str) -> bool:
    if run.options.is_local is not None:
        return run.options.is_local(model)
    from opendaisugi.model_locality import model_is_local

    return model_is_local(model, data_dir=run.options.data_dir)


def run_llm(
    run: _Run, step: Step, *, stem: str, file: str, captured: bool | None = None, note: str = ""
) -> dict:
    if run.dry_run:
        return _stand_in(run, step, stem)
    job_dir = run.job.dir

    def failed(validation: str) -> dict:
        return _entry(step, "failed", validation=validation)

    for pattern in step.inputs:
        literal = fill(pattern, date=run.date, stem=stem)
        if not any(c in literal for c in "*?[") and not literal.endswith("/"):
            if not (job_dir / literal).is_file():
                return failed(f"refused: the input {literal} is missing")
    files = _input_files(run, step, stem, file)
    if sum((job_dir / f).stat().st_size for f in files) > MAX_INPUT_BYTES:
        return failed(f"refused: the inputs are larger than {MAX_INPUT_BYTES} bytes")
    schema, problems = read_schema(job_dir, step.schema)
    if schema is None:
        return failed("refused: " + problems[0])
    from opendaisugi.job.profiles import configured_resolver, pass_over

    is_captured = step.captured if captured is None else captured
    names = step.profiles or ([] if step.model else list(run.options.profiles))
    tries: list[dict] = []
    targets: list[Any] = []
    if names:
        resolve = run.options.resolve_profile
        if resolve is None:
            from opendaisugi.datahome import data_home

            resolve = configured_resolver(run.options.data_dir or data_home())
        for n in names:
            target, why = resolve(n)
            if target is not None:
                why = pass_over(target, captured=is_captured, tools=list(step.tools)) or ""
            if why:
                tries.append({"profile": n, "result": "skipped: " + why})
            else:
                targets.append(target)
        if not targets:
            entry = failed("refused: no profile named can take this step")
            entry["tries"] = tries
            return entry
        model = targets[0].model
    else:
        model = step.model or run.options.default_model
        if not model:
            return failed("refused: no model is configured")
        if is_captured and not _is_local(run, model):
            return failed(
                f"refused: the inputs come from captured sessions and {model} is not a local model"
            )
        if step.tools and run.options.model_call is None:
            why = tool_refusal(model, list(step.tools))
            if why:
                return failed("refused: " + why)
    inputs, files_hash = hash_files(job_dir, files, run.date)
    prompt_sha = store_blob(job_dir, (job_dir / step.prompt).read_bytes())
    schema_sha = store_blob(job_dir, (job_dir / step.schema).read_bytes())
    for row in inputs:
        store_blob(job_dir, (job_dir / row["path"]).read_bytes())
    entry = _entry(
        step,
        "failed",
        input_hash=_hash_json([prompt_sha, schema_sha, files_hash]),
        model=model,
        prompt_sha256=prompt_sha,
        schema_sha256=schema_sha,
        inputs=inputs,
    )
    if names:
        entry["profile"] = targets[0].name
        entry["tries"] = tries
    prompt = build_prompt(job_dir, step, files, date=run.date, stem=stem) + note
    call = run.options.model_call or default_model_call
    name = f"{step.id}.{stem}" if stem else step.id
    logs = run.dir / "logs"
    queue: list[Any] = targets or [None]
    asked = prompt
    attempt = 0
    while True:
        target = queue[0]
        try:
            if target is None:
                answer = call(model, asked, list(step.tools))
            else:
                answer = target.call(asked, list(step.tools))
        except Exception as exc:  # noqa: BLE001 - any failure of the call fails the step
            cls = exc.__class__.__name__
            logs.mkdir(parents=True, exist_ok=True)
            entry["validation"] = f"the model call failed: {cls}"
            if target is None:
                (logs / f"{name}.log").write_text(f"{cls}: {exc}\n", encoding="utf-8")
                return entry
            # A call that fails moves on to the next profile, asked afresh.
            with (logs / f"{name}.log").open("a", encoding="utf-8") as f:
                f.write(f"profile {target.name}: {cls}: {exc}\n")
            tries.append({"profile": target.name, "result": f"failed: {cls}"})
            queue.pop(0)
            if not queue:
                return entry
            entry.update(profile=queue[0].name, model=queue[0].model)
            entry.pop("retried", None)
            asked, attempt = prompt, 0
            continue
        value, bad = parse_answer(answer)
        if bad is None:
            found = validate(value, schema)
            bad = found[0] if found else None
        if bad is None:
            break
        # A bad answer is kept in the job folder's logs, never in the trace,
        # and asked again once with the reason.
        logs.mkdir(parents=True, exist_ok=True)
        with (logs / f"{name}.answer.log").open("a", encoding="utf-8") as f:
            f.write(f"--- answer {attempt + 1}: invalid: {bad}\n{answer}\n")
        entry["validation"] = "invalid: " + bad
        if attempt == 1:
            if target is not None:
                tries.append({"profile": target.name, "result": "invalid"})
            return entry
        attempt = 1
        entry["retried"] = "invalid: " + bad
        asked = (
            f"{prompt}\n\nYour last answer was invalid: {bad}. "
            "Answer again with only the JSON the schema asks for, and nothing else.\n"
        )
    if target is not None:
        tries.append({"profile": target.name, "result": "ok"})
    out = _outputs(step, run, stem)[0]
    data = canonical(value).encode("utf-8")
    target = job_dir / out
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(data)
    digest = store_blob(job_dir, data)
    entry.update(
        status="ok",
        validation="ok",
        output_hash=digest,
        outputs=[{"path": out, "sha256": digest}],
    )
    return entry


def _status(run: _Run) -> str:
    states = [e["status"] for e in run.record["steps"]]
    if "rejected" in states:
        return "rejected"
    if "failed" in states:
        return "failed"
    if "waiting" in states:
        return "waiting"
    return "succeeded"


def _save(run: _Run) -> None:
    record = {k: v for k, v in run.record.items() if not k.startswith("_")}
    write_json(run.dir / RECORD, record)


def trace_steps(steps: list[dict]) -> list[dict]:
    """A run's step entries as the trace carries them: kinds, hashes,
    statuses and durations. File paths and model names stay in the job
    folder's own record."""
    keep = (
        "step",
        "item",
        "kind",
        "status",
        "input_hash",
        "output_hash",
        "exit",
        "validation",
        "duration_ms",
        "reason",
    )
    out = []
    for e in steps:
        row = {k: e[k] for k in keep if k in e}
        if "items" in e:
            row["items"] = trace_steps(e["items"])
        if "redone" in e:
            # The step redone and the item stems: never the check's reasons.
            row["redone"] = {"step": e["redone"]["step"], "items": list(e["redone"]["items"])}
            row["redo_items"] = trace_steps(e.get("redo_items") or [])
        out.append(row)
    return out


def write_trace(run: _Run) -> None:
    """Write (or write again) the run's one trace in the journal."""
    if run.options.data_dir is None:
        return
    from opendaisugi.journal import Journal
    from opendaisugi.models import ShellStep
    from opendaisugi.verify import verify

    result = run.record.get("_verification")
    if result is None:
        result = verify(_plan(run.job, []), run.envelope)
    record = run.record
    body = {
        "id": record["id"],
        "date": record["date"],
        "dry_run": record["dry_run"],
        "status": record["status"],
        "steps": trace_steps(record["steps"]),
    }
    for key in ("purpose", "target"):
        if key in record:
            body[key] = record[key]
    journal = Journal(data_dir=Path(run.options.data_dir))
    try:
        record["trace_id"] = journal.log_job(
            job=run.job.name,
            run=body,
            envelope=run.envelope,
            plan=_plan(run.job, [ShellStep(**c) for c in record.get("commands", [])]),
            result=result,
            origin=record["origin"],
            trace_id=record.get("trace_id"),
        )
    finally:
        journal.close()


def finish_run(run: _Run) -> RunResult:
    record = run.record
    record["status"] = _status(run)
    record["ended_at"] = _now()
    waiting = [
        {
            "step": e["step"],
            "question": run.job.step(e["step"]).question,
            "output": fill(run.job.step(e["step"]).outputs[0], date=run.date),
        }
        for e in record["steps"]
        if e["status"] == "waiting"
    ]
    if waiting:
        write_json(run.dir / WAITING, {"run": record["id"], "steps": waiting})
    else:
        (run.dir / WAITING).unlink(missing_ok=True)
    # The script steps of the run so far, so a run that goes on later
    # writes its trace with all of them.
    record["commands"] = record.get("commands", []) + [
        {"id": s.id, "command": s.command} for s in run.shell_steps
    ]
    run.shell_steps = []
    write_trace(run)
    _save(run)
    result = RunResult(
        status=record["status"],
        id=record["id"],
        job=run.job.name,
        date=record["date"],
        dry_run=record["dry_run"],
        steps=record["steps"],
        trace_id=record["trace_id"],
    )
    return result


def _then_improve(run: _Run, result: RunResult) -> RunResult:
    """The check at the end of a run. It happens only when the setting is
    on, and never for a dry run or a run that still waits."""
    if not run.options.self_improve or result.dry_run:
        return result
    if result.status in ("succeeded", "failed"):
        from opendaisugi.job.improve import improve_job

        result.improve = improve_job(run.job.dir, options=run.options)
    return result


def load_runs(job_dir: Path | str) -> list[dict]:
    """Every run's record, oldest first."""
    base = runs_dir(Path(job_dir))
    out = []
    if base.is_dir():
        for p in sorted(base.iterdir(), key=lambda p: p.name.zfill(12)):
            if _RUN_ID.match(p.name) and (p / RECORD).is_file():
                try:
                    out.append(json.loads((p / RECORD).read_text(encoding="utf-8")))
                except ValueError:
                    continue
    return out


def list_runs(job_dir: Path | str) -> list[dict]:
    """The run list, numbers only: per run its id, date and status, and
    how many steps it has, how many are done, failed or waiting, and how
    long the steps took."""
    rows = []
    for record in load_runs(job_dir):
        steps = record.get("steps") or []
        states = [s.get("status") for s in steps]
        rows.append(
            {
                "id": record["id"],
                "date": record["date"],
                "status": record["status"],
                "dry_run": bool(record.get("dry_run")),
                "steps": len(steps),
                "ok": sum(1 for s in states if s in DONE),
                "failed": sum(1 for s in states if s in ("failed", "rejected")),
                "waiting": sum(1 for s in states if s == "waiting"),
                "duration_ms": round(sum(float(s.get("duration_ms") or 0) for s in steps), 1),
            }
        )
    return rows


__all__ = [
    "RunOptions",
    "RunResult",
    "answer_job",
    "list_runs",
    "load_runs",
    "run_job",
]
