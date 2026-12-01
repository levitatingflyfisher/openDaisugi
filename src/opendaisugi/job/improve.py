"""Promotion and demotion: a job's llm step that repeats becomes a script.

Nothing here happens unless the ``self_improve`` setting is on.

The rule, per llm step:

- **Candidate.** The step has stored answers in ``N_RUNS`` runs, and in
  those runs it never gave two different outputs for one input. That covers
  a step that sees the same input every time, and a step whose output a
  plain function of its inputs explains.
- **Write.** One model call, the meta-job's ``write-script`` step, is given
  the step's prompt, its schema and the stored inputs and outputs.
- **Replay.** The script runs once per stored input, under the job's own
  envelope, in a scratch folder that holds only that run's stored inputs.
  Every output must equal the stored one.
- **Swap.** A new revision of job.yaml: the step's kind is ``script``, its
  ``run`` is the new script, and the llm settings are kept under
  ``promoted_from``. The revision is a commit when the job folder is in a
  git work tree; otherwise the file before it is kept as ``job.yaml.<n>``.
- **Demote.** A promoted script that fails in ``DEMOTE_AFTER`` runs goes
  back to its llm settings, with a note.

Every promotion attempt and every demotion is a run of the meta-job
(``meta-convert``, beside the job's folder), with its steps, and the
meta-job's own llm step is checked by this same rule. A step that was tried
and not promoted is tried again only after it has ``N_RUNS`` new runs, and
the wait doubles with each failed try.

Limits: one hand-built run teaches nothing. A step needs ``N_RUNS`` stored
runs before it can be promoted. A step that uses tools is never promoted.
"""

from __future__ import annotations

import datetime
import json
import os
import shlex
import shutil
import subprocess
import tempfile
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from opendaisugi.job.run import (
    RunOptions,
    _Run,
    finish_run,
    load_runs,
    read_blob,
    run_command,
    run_llm,
    runs_dir,
    sha256_bytes,
    start_run,
    write_json,
)
from opendaisugi.job.spec import (
    JOB_FILE,
    Job,
    Step,
    dump_job,
    fill,
    load_job,
    read_envelope,
    script_command,
    step_refusal,
    validate_job,
)

N_RUNS = 5
DEMOTE_AFTER = 2
META_NAME = "meta-convert"
WRITE_STEP = "write-script"
STATE_FILE = "improve.json"
PROMOTED_DIR = "scripts/promoted"

_LLM_KEYS = ("prompt", "schema", "model", "profiles", "tools", "captured")
_ASSETS = Path(__file__).resolve().parent / "meta"
_ASSET_FILES = (
    "job.yaml",
    "envelope.yaml",
    "prompts/write-script.md",
    "schemas/script.schema.json",
)


@dataclass
class ImproveReport:
    """What one check did. ``lines`` has one plain line per step that was
    looked at closely. ``meta`` is the same check on the meta-job, when
    this check made a meta-job run."""

    off: bool = False
    lines: list[str] = field(default_factory=list)
    promoted: list[str] = field(default_factory=list)
    demoted: list[str] = field(default_factory=list)
    meta: "ImproveReport | None" = None


def _plural(n: int, word: str) -> str:
    return f"{n} {word}" if n == 1 else f"{n} {word}s"


def meta_dir_for(job_dir: Path, options: RunOptions) -> Path:
    """The meta-job's folder: the one the caller names, else
    ``meta-convert`` beside the job's folder."""
    if options.meta_dir is not None:
        return Path(options.meta_dir)
    return Path(job_dir).resolve().parent / META_NAME


def seed_meta_job(meta_dir: Path) -> None:
    """Write the meta-job's own files into an empty place. A folder that
    already has a job.yaml is left as it is."""
    if (meta_dir / JOB_FILE).exists():
        return
    for rel in _ASSET_FILES:
        target = meta_dir / rel
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes((_ASSETS / rel).read_bytes())


def _load_state(job_dir: Path) -> dict:
    try:
        state = json.loads((runs_dir(job_dir) / STATE_FILE).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        state = {}
    if not isinstance(state.get("steps"), dict):
        state["steps"] = {}
    return state


def _attempts(state: dict, step_id: str) -> list[dict]:
    return state["steps"].setdefault(step_id, {"attempts": []})["attempts"]


def _entry_of(record: dict, step_id: str) -> dict | None:
    for e in record.get("steps") or []:
        if e.get("step") == step_id:
            return e
    return None


def _pairs_of(record: dict, step_id: str) -> list[dict]:
    """The stored (inputs, output) pairs one run has for an llm step."""
    entry = _entry_of(record, step_id)
    if entry is None or entry.get("kind") != "llm":
        return []
    items = entry["items"] if "items" in entry else [entry]
    out = []
    for item in items:
        if item.get("status") != "ok" or not item.get("outputs"):
            continue
        out.append(
            {
                "run": record["id"],
                "date": record["date"],
                "stem": item.get("item", ""),
                "file": item.get("file", ""),
                "inputs": item.get("inputs") or [],
                "outputs": item["outputs"],
                "input_hash": item["input_hash"],
                "output_hash": item["output_hash"],
                "prompt_sha256": item.get("prompt_sha256"),
                "schema_sha256": item.get("schema_sha256"),
                "fenced": (record.get("origin") or {}).get("fenced") is not False,
            }
        )
    return out


def improve_job(job_dir: Path | str, *, options: RunOptions, _inner: bool = False) -> ImproveReport:
    """Check one job: demote a promoted script that keeps failing, and try
    to promote each llm step that has repeated. Does nothing, and says so,
    when ``options.self_improve`` is false."""
    if not options.self_improve:
        return ImproveReport(off=True, lines=["self_improve is off. Nothing was done."])
    job_dir = Path(job_dir)
    report = ImproveReport()
    problems = validate_job(job_dir, envelope_check=False)
    if problems:
        report.lines = problems
        return report
    job, _ = load_job(job_dir)
    assert job is not None
    runs = [r for r in load_runs(job_dir) if not r.get("dry_run")]
    state = _load_state(job_dir)
    last_run = runs[-1]["id"] if runs else "0000"
    made_meta_run = False
    for step in list(job.steps):
        if step.kind == "script" and step.promoted_from is not None:
            made_meta_run |= _check_demotion(job, step, runs, state, last_run, options, report)
        elif step.kind == "llm":
            made_meta_run |= _check_promotion(job, step, runs, state, last_run, options, report)
        # A swap rewrote job.yaml: read it again for the next step.
        job, _ = load_job(job_dir)
        assert job is not None
    if state["steps"]:
        write_json(runs_dir(job_dir) / STATE_FILE, state)
    meta_dir = meta_dir_for(job_dir, options)
    if made_meta_run and not _inner and meta_dir.resolve() != job_dir.resolve():
        # The meta-job improves by the same rule.
        report.meta = improve_job(meta_dir, options=options, _inner=True)
    return report


# --- demotion --------------------------------------------------------------


def _check_demotion(
    job: Job,
    step: Step,
    runs: list[dict],
    state: dict,
    last_run: str,
    options: RunOptions,
    report: ImproveReport,
) -> bool:
    since = int(str((step.promoted_from or {}).get("at_run") or 0))
    failed = [
        r["id"]
        for r in runs
        if int(r["id"]) > since and (_entry_of(r, step.id) or {}).get("status") == "failed"
    ]
    if not failed:
        return False
    if len(failed) < DEMOTE_AFTER:
        report.lines.append(
            f"{step.id}: the promoted script failed in {_plural(len(failed), 'run')}; "
            f"{DEMOTE_AFTER} demote it"
        )
        return False
    program = shlex.split(step.run)[0]
    today = datetime.date.today().isoformat()
    note = f"demoted on {today}: {program} failed in runs {failed[-2]} and {failed[-1]}"
    raw = _raw_step(job, step.id)
    new: dict[str, Any] = {}
    for key, value in raw.items():
        if key in ("run", "dry_run", "promoted_from", "note"):
            continue
        new[key] = "llm" if key == "kind" else value
        if key == "kind":
            for k in _LLM_KEYS:
                if k in (step.promoted_from or {}):
                    new[k] = step.promoted_from[k]
    new["note"] = f"{raw['note']} {note}" if raw.get("note") else note
    how = _write_revision(
        job, step.id, new, [], f"job {job.name}: demote step {step.id} back to llm ({note})"
    )
    _attempts(state, step.id).append({"at_run": last_run, "ok": False, "reason": "demoted"})
    report.demoted.append(step.id)
    report.lines.append(f"{step.id}: demoted back to llm: {note} ({how})")
    meta = _open_meta(job, step, options, "demotion", last_run)
    if isinstance(meta, _Run):
        meta.put(_builtin("swap", "ok", output_hash=_file_hash(job.dir / JOB_FILE)))
        finish_run(meta)
        return True
    return False


# --- promotion -------------------------------------------------------------


def _check_promotion(
    job: Job,
    step: Step,
    runs: list[dict],
    state: dict,
    last_run: str,
    options: RunOptions,
    report: ImproveReport,
) -> bool:
    """Look at one llm step. Returns whether a meta-job run was made."""
    with_answers = [(r, _pairs_of(r, step.id)) for r in runs]
    with_answers = [(r, p) for r, p in with_answers if p]
    if not with_answers:
        return False
    attempts = _attempts(state, step.id)
    if len(with_answers) < N_RUNS:
        report.lines.append(f"{step.id}: {len(with_answers)} of the {N_RUNS} runs it needs")
        return False
    fails = 0
    for a in reversed(attempts):
        if a.get("ok"):
            break
        fails += 1
    if fails:
        tried_at = attempts[-1]["at_run"]
        new = sum(1 for r, _ in with_answers if int(r["id"]) > int(tried_at))
        need = N_RUNS * 2 ** (fails - 1)
        if new < need:
            report.lines.append(
                f"{step.id}: tried at run {tried_at}; waits for {_plural(need - new, 'more run')}"
            )
            return False
    if step.tools:
        report.lines.append(f"{step.id}: not promoted: a step that uses tools stays llm")
        return False
    if any(s.redo == step.id for s in job.steps):
        # A check sends it back on a fail: its answers are not a function of
        # its inputs alone, and a script cannot be asked again.
        report.lines.append(f"{step.id}: not promoted: a check's on_fail redoes it")
        return False
    pairs = [p for _, found in with_answers[-N_RUNS:] for p in found]
    seen: dict[str, str] = {}
    for p in pairs:
        if seen.setdefault(p["input_hash"], p["output_hash"]) != p["output_hash"]:
            report.lines.append(f"{step.id}: gave different outputs for the same input")
            return False
    fenced_caller = options.origin is not None and options.executors is not None
    if any(p["fenced"] for p in pairs) and not fenced_caller:
        report.lines.append(f"{step.id}: not promoted: its runs came from a fenced caller")
        return False

    def stop(reason: str, meta_run: str | None = None) -> None:
        attempts.append({"at_run": last_run, "ok": False, "reason": reason, "meta_run": meta_run})
        report.lines.append(f"{step.id}: not promoted: {reason}")

    program = f"{PROMOTED_DIR}/{step.id}.py"
    why = _envelope_refuses(job, step, program, pairs[-1])
    if why is not None:
        # Checked before the meta-job runs: a setup gap costs no model call
        # and is not counted as a try.
        report.lines.append(f"{step.id}: not promoted: {why}")
        return False
    meta = _open_meta(job, step, options, "promotion", last_run)
    if isinstance(meta, str):
        # The meta-job cannot run, so nothing was tried: no attempt is
        # counted, and the next improve tries again once it is fixed.
        report.lines.append(f"{step.id}: not promoted: {meta}")
        return False
    new_raw, run_line = _promoted_raw(job, step, program, last_run, meta.record["id"])
    source, reason = _write_script(job, step, pairs, run_line, meta)
    if source is None:
        meta.put(_builtin("replay", "skipped"))
        meta.put(_builtin("swap", "skipped"))
        finish_run(meta)
        stop(reason or "the model wrote no script", meta.record["id"])
        return True
    started = time.monotonic()
    replay_step = Step(id=step.id, kind="script", run=run_line, foreach=step.foreach)
    reason = replay(job, options, replay_step, program, source, pairs)
    took = round((time.monotonic() - started) * 1000.0, 1)
    source_hash = sha256_bytes(source.encode("utf-8"))
    if reason is not None:
        meta.put(_builtin("replay", "failed", input_hash=source_hash, duration_ms=took))
        meta.record["steps"][-1]["reason"] = reason
        meta.put(_builtin("swap", "skipped"))
        finish_run(meta)
        stop(reason, meta.record["id"])
        return True
    meta.put(
        _builtin(
            "replay",
            "ok",
            input_hash=source_hash,
            output_hash=_hash_text(json.dumps(sorted(p["output_hash"] for p in pairs))),
            duration_ms=took,
        )
    )
    target = job.dir / program
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(source, encoding="utf-8")
    os.chmod(target, 0o755)
    n = len({p["run"] for p in pairs})
    how = _write_revision(
        job,
        step.id,
        new_raw,
        [program],
        f"job {job.name}: promote step {step.id} to a script (replayed {_plural(n, 'run')})",
    )
    meta.put(
        _builtin("swap", "ok", input_hash=source_hash, output_hash=_file_hash(job.dir / JOB_FILE))
    )
    finish_run(meta)
    attempts.append({"at_run": last_run, "ok": True, "meta_run": meta.record["id"]})
    report.promoted.append(step.id)
    report.lines.append(f"{step.id}: promoted to {program}: replayed {_plural(n, 'run')} ({how})")
    return True


def _hash_text(text: str) -> str:
    return sha256_bytes(text.encode("utf-8"))


def _file_hash(path: Path) -> str:
    return sha256_bytes(path.read_bytes())


def _builtin(step_id: str, status: str, **more: Any) -> dict:
    """An entry for a step daisugi does itself in a meta-job run."""
    entry = {
        "step": step_id,
        "kind": "script",
        "builtin": True,
        "status": status,
        "input_hash": None,
        "output_hash": None,
        "exit": None,
        "validation": None,
        "duration_ms": 0.0,
    }
    entry.update(more)
    return entry


def _raw_step(job: Job, step_id: str) -> dict:
    return next(s for s in job.raw["steps"] if isinstance(s, dict) and s.get("id") == step_id)


def _promoted_raw(
    job: Job, step: Step, program: str, at_run: str, meta_run: str
) -> tuple[dict, str]:
    """The step's mapping after a promotion, and its ``run`` line: the
    script, the output, then (for a foreach step) the file, then the
    inputs as the job file writes them."""
    args = [step.outputs[0]] + (["{file}"] if step.foreach else []) + list(step.inputs)
    run_line = shlex.join([program] + args)
    raw = _raw_step(job, step.id)
    kept = {k: raw[k] for k in _LLM_KEYS if k in raw}
    new: dict[str, Any] = {}
    for key, value in raw.items():
        if key in _LLM_KEYS:
            continue
        new[key] = "script" if key == "kind" else value
        if key == "kind":
            new["run"] = run_line
    new["promoted_from"] = {**kept, "at_run": at_run, "meta_run": meta_run}
    return new, run_line


def _envelope_refuses(job: Job, step: Step, program: str, pair: dict) -> str | None:
    """Why the job's envelope would refuse the promoted script, or None."""
    envelope, bad = read_envelope(job.dir)
    if envelope is None:
        return bad
    _, run_line = _promoted_raw(job, step, program, "", "")
    replay_step = Step(id=step.id, kind="script", run=run_line, foreach=step.foreach)
    command = script_command(replay_step, date=pair["date"], stem=pair["stem"], file=pair["file"])
    if step_refusal(job, replay_step, envelope, command) is None:
        return None
    return f"the job's envelope does not allow {program}; add it to shell_allowlist"


def _open_meta(job: Job, step: Step, options: RunOptions, purpose: str, last_run: str):
    """Start a run of the meta-job for one step of ``job``. Returns the
    run, or a line that says why there is none."""
    meta_dir = meta_dir_for(job.dir, options)
    seed_meta_job(meta_dir)
    if validate_job(meta_dir, envelope_check=False):
        return f"the meta-job in {meta_dir.name} has problems; run `daisugi job validate` on it"
    meta_job, _ = load_job(meta_dir)
    envelope, _ = read_envelope(meta_dir)
    assert meta_job is not None and envelope is not None
    write = meta_job.step(WRITE_STEP)
    if write is None or write.kind != "llm" or not write.inputs or write.foreach:
        if purpose == "promotion":
            return f"the meta-job in {meta_dir.name} has no llm step `{WRITE_STEP}`"
    date = f"{datetime.date.today().isoformat()}-{job.name}-{step.id}-{last_run}"
    extra = {"purpose": purpose, "target": {"job": job.name, "step": step.id}}
    return start_run(meta_job, envelope, options, date=date, dry_run=False, extra=extra)


def _text(job_dir: Path, digest: str | None) -> str:
    if not digest:
        return ""
    return read_blob(job_dir, digest).decode("utf-8", errors="replace")


def _write_script(
    job: Job, step: Step, pairs: list[dict], run_line: str, meta: _Run
) -> tuple[str | None, str | None]:
    """Run the meta-job's write-script step for ``step``. Returns the
    script's source, or None and a reason."""
    write = meta.job.step(WRITE_STEP)
    assert write is not None
    first = pairs[-1]
    request = {
        "job": job.name,
        "step": step.id,
        "prompt": _text(job.dir, first["prompt_sha256"]),
        "schema": _text(job.dir, first["schema_sha256"]),
        "run": run_line,
        "inputs": (["{file}"] if step.foreach else []) + list(step.inputs),
        "runs": [
            {
                "date": p["date"],
                "item": p["stem"],
                "inputs": {r["path"]: _text(job.dir, r["sha256"]) for r in p["inputs"]},
                "output": _text(job.dir, p["outputs"][0]["sha256"]),
            }
            for p in pairs
        ],
    }
    write_json(meta.job.dir / fill(write.inputs[0], date=meta.date), request)
    started = time.monotonic()
    # The request carries the target step's inputs, so the target's
    # `captured` mark binds this call too.
    entry = run_llm(meta, write, stem="", file="", captured=step.captured or write.captured)
    entry["duration_ms"] = round((time.monotonic() - started) * 1000.0, 1)
    meta.put(entry)
    if entry["status"] != "ok":
        return None, f"the meta-job's {WRITE_STEP} step failed ({entry.get('validation')})"
    out = meta.job.dir / fill(write.outputs[0], date=meta.date)
    try:
        source = json.loads(out.read_text(encoding="utf-8")).get("source")
    except (OSError, ValueError, AttributeError):
        source = None
    if not isinstance(source, str) or not source.strip():
        return None, "the model wrote no script"
    return source, None


def replay(
    job: Job, options: RunOptions, step: Step, program: str, source: str, pairs: list[dict]
) -> str | None:
    """Run the script once per stored pair, each in a scratch folder that
    holds only that run's stored inputs, under the job's envelope. Returns
    None when every output equals the stored one, else the reason."""
    envelope, bad = read_envelope(job.dir)
    if envelope is None:
        return bad
    base = runs_dir(job.dir) / "replay"
    base.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(dir=base))
    ctx = _Run(job=job, envelope=envelope, options=options, record={}, dir=scratch)
    try:
        for n, pair in enumerate(pairs):
            root = scratch / f"{n:03d}"
            target = root / program
            target.parent.mkdir(parents=True)
            target.write_text(source, encoding="utf-8")
            os.chmod(target, 0o755)
            for row in pair["inputs"]:
                place = root / row["path"]
                place.parent.mkdir(parents=True, exist_ok=True)
                place.write_bytes(read_blob(job.dir, row["sha256"]))
            out = pair["outputs"][0]
            (root / out["path"]).parent.mkdir(parents=True, exist_ok=True)
            command = script_command(step, date=pair["date"], stem=pair["stem"], file=pair["file"])
            status, _, reason = run_command(
                ctx, f"replay-{n}", command, cwd=root, log=root / "replay.log"
            )
            if status == "rejected":
                return f"outside the envelope: {reason}"
            if status != "ok":
                return f"the script failed on the stored input of run {pair['run']} ({reason})"
            want = read_blob(job.dir, out["sha256"])
            try:
                got = (root / out["path"]).read_bytes()
            except OSError:
                return f"the script wrote no output (run {pair['run']})"
            if not _same_output(got, want):
                return f"the script's output differs from the stored one (run {pair['run']})"
        return None
    finally:
        shutil.rmtree(scratch, ignore_errors=True)
        try:
            base.rmdir()
        except OSError:
            pass


def _same_output(got: bytes, want: bytes) -> bool:
    """Equal as JSON values; the layout of the file does not count."""
    try:
        return json.loads(got) == json.loads(want)
    except ValueError:
        return got == want


# --- the job file's revisions ------------------------------------------------


def _in_git(job_dir: Path) -> bool:
    try:
        got = subprocess.run(
            ["git", "-C", str(job_dir), "rev-parse", "--is-inside-work-tree"],
            capture_output=True,
            text=True,
            timeout=30,
        )
    except (OSError, subprocess.SubprocessError):
        return False
    return got.returncode == 0 and got.stdout.strip() == "true"


GIT_NAME = "OpenDaisugi Contributors"
GIT_EMAIL = "opendaisugi@users.noreply.github.com"


def _identity_args(job_dir: Path) -> list[str]:
    """The project's git identity, for a repo that has none of its own. A
    repo's own name and email always win."""
    have = []
    for key in ("user.name", "user.email"):
        try:
            got = subprocess.run(
                ["git", "-C", str(job_dir), "config", key],
                capture_output=True,
                text=True,
                timeout=30,
            )
        except (OSError, subprocess.SubprocessError):
            return []
        have.append(got.returncode == 0 and bool(got.stdout.strip()))
    if all(have):
        return []
    return ["-c", f"user.name={GIT_NAME}", "-c", f"user.email={GIT_EMAIL}"]


def _write_revision(job: Job, step_id: str, new_raw: dict, paths: list[str], message: str) -> str:
    """Write job.yaml with one step replaced. In a git work tree the
    change is one commit of job.yaml and ``paths``; otherwise, or when the
    commit does not go through, the file before the change is kept as
    job.yaml.<n>. Returns a few words that say which."""
    path = job.dir / JOB_FILE
    before = path.read_bytes()
    steps = job.raw["steps"]
    for i, raw in enumerate(steps):
        if isinstance(raw, dict) and raw.get("id") == step_id:
            steps[i] = new_raw
    path.write_text(dump_job(job), encoding="utf-8")
    if _in_git(job.dir):
        names = [JOB_FILE] + paths
        git = ["git", "-C", str(job.dir)] + _identity_args(job.dir)
        try:
            added = subprocess.run(git + ["add", "--"] + names, capture_output=True, timeout=60)
            if added.returncode == 0:
                done = subprocess.run(
                    git + ["commit", "-q", "-m", message, "--"] + names,
                    capture_output=True,
                    timeout=60,
                )
                if done.returncode == 0:
                    return "committed"
        except (OSError, subprocess.SubprocessError):
            pass
    n = 1
    while (job.dir / f"{JOB_FILE}.{n}").exists():
        n += 1
    (job.dir / f"{JOB_FILE}.{n}").write_bytes(before)
    return f"the file before it is {JOB_FILE}.{n}"
