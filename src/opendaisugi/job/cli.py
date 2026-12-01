"""``daisugi job``: validate, run, answer, runs and improve."""

from __future__ import annotations

import json
from pathlib import Path

import typer

job_app = typer.Typer(
    name="job",
    help="A repeated job as a graph of script, llm and human steps.",
    no_args_is_help=True,
)

_DIR = typer.Argument(..., help="The job folder: job.yaml, envelope.yaml and the job's files.")
_DATA = typer.Option(None, "--data-dir", help="The data home that holds the journal and config.")
_JSON = typer.Option(False, "--json", help="Print JSON.")


def _data(data_dir: Path | None) -> Path:
    if data_dir is not None:
        return Path(data_dir)
    from opendaisugi.datahome import data_home

    return Path(data_home())


def _options(data_dir: Path | None, meta: Path | None = None):
    """The run options of a command: the journal's place, and the model
    and the self_improve setting from config.yaml. Approval is the
    supervisor's default: a script the job's envelope names runs with no
    question, and anything else follows DAISUGI_APPROVE or the terminal."""
    from opendaisugi.config import load_config
    from opendaisugi.job.run import RunOptions

    data = _data(data_dir)
    config = load_config(data / "config.yaml")
    return RunOptions(
        default_model=config.model,
        data_dir=data,
        self_improve=config.self_improve,
        meta_dir=meta,
    )


def _print_improve(report, prefix: str = "") -> None:
    if report is None:
        return
    for line in report.lines:
        typer.echo(prefix + line)
    if report.meta is not None:
        _print_improve(report.meta, prefix="meta-convert: ")


def _print_run(job_dir: Path, result, as_json: bool) -> None:
    """Print a run and leave with its exit code: 0 succeeded or waiting,
    1 failed, 2 rejected or never started."""
    if result.status in ("invalid", "refused"):
        for line in result.problems:
            typer.echo(line)
        raise typer.Exit(code=2)
    if as_json:
        body = {
            "id": result.id,
            "job": result.job,
            "date": result.date,
            "dry_run": result.dry_run,
            "status": result.status,
            "trace_id": result.trace_id,
            "steps": result.steps,
        }
        typer.echo(json.dumps(body, indent=1, sort_keys=True))
    else:
        dry = " (dry run)" if result.dry_run else ""
        typer.echo(f"Run {result.id} of {result.job} for {result.date}{dry}: {result.status}")
        width = max((len(s["step"]) for s in result.steps), default=4)
        for s in result.steps:
            line = (
                f"  {s['step']:<{width}}  {s['kind']:<6}  {s['status']:<8}  {s['duration_ms']} ms"
            )
            why = s.get("reason") or (s["validation"] if s.get("status") == "failed" else None)
            typer.echo(line + (f"  ({why})" if why else ""))
            if "redone" in s:
                redone = s["redone"]
                on = f" for {', '.join(redone['items'])}" if redone["items"] else ""
                typer.echo(f"  {'':<{width}}  after a redo of {redone['step']}{on}")
        if result.status == "waiting":
            from opendaisugi.job.run import WAITING, runs_dir

            waiting = json.loads((runs_dir(job_dir) / result.id / WAITING).read_text())
            for w in waiting["steps"]:
                typer.echo(f"Waiting: {w['step']}: {w['question'].strip()}")
                typer.echo(
                    f"Answer: daisugi job answer {job_dir} {result.id} --step {w['step']} --yes"
                )
        _print_improve(result.improve)
    if result.status == "failed":
        raise typer.Exit(code=1)
    if result.status == "rejected":
        raise typer.Exit(code=2)


@job_app.command("validate")
def validate_cmd(job_dir: Path = _DIR) -> None:
    """Check a job folder: the file, the graph, the inputs, the scripts,
    the prompts, the schemas and the envelope.

    Exit codes: 0 no problem, 1 at least one.
    """
    from opendaisugi.job.spec import KINDS, load_job, step_order, validate_job

    problems = validate_job(job_dir)
    job, _ = load_job(job_dir)
    if job is not None and job.steps:
        counts = ", ".join(f"{sum(1 for s in job.steps if s.kind == k)} {k}" for k in KINDS)
        steps = "1 step" if len(job.steps) == 1 else f"{len(job.steps)} steps"
        typer.echo(f"{job.name or job_dir.name}: {steps} ({counts})")
        for n, step in enumerate(step_order(job), 1):
            typer.echo(f"  {n}. {step.id} ({step.kind})")
    for line in problems:
        typer.echo(f"  PROBLEM {line}")
    if problems:
        typer.echo("1 problem" if len(problems) == 1 else f"{len(problems)} problems")
        raise typer.Exit(code=1)
    typer.echo("OK")


@job_app.command("run")
def run_cmd(
    job_dir: Path = _DIR,
    date: str | None = typer.Option(
        None, "--date", help="The run's date, YYYY-MM-DD or YYYY-MM-DD-suffix. Default: today."
    ),
    dry_run: bool = typer.Option(
        False,
        "--dry-run",
        help="Run the scripts in their dry form and make no model call.",
    ),
    from_step: str | None = typer.Option(None, "--from", help="Start at this step."),
    profile: str | None = typer.Option(
        None,
        "--profile",
        help="The agent profile an llm step that names no model or profiles runs on.",
    ),
    fallback_profiles: str | None = typer.Option(
        None,
        "--fallback-profiles",
        help="Profiles to try in order, comma-separated, when the --profile call fails.",
    ),
    data_dir: Path | None = _DATA,
    json_output: bool = _JSON,
) -> None:
    """Run a job's steps in graph order.

    Exit codes: 0 succeeded or waiting for an answer, 1 failed, 2 refused.
    """
    import dataclasses

    from opendaisugi.job.profiles import profile_list
    from opendaisugi.job.run import run_job

    names = [profile] if profile is not None else []
    if fallback_profiles is not None:
        if profile is None:
            typer.echo("--fallback-profiles needs --profile")
            raise typer.Exit(code=2)
        names += [n.strip() for n in fallback_profiles.split(",")]
    bad = profile_list(names)
    if bad:
        typer.echo(bad)
        raise typer.Exit(code=2)
    result = run_job(
        job_dir,
        date=date,
        dry_run=dry_run,
        from_step=from_step,
        options=dataclasses.replace(_options(data_dir), profiles=names),
    )
    _print_run(job_dir, result, json_output)


@job_app.command("answer")
def answer_cmd(
    job_dir: Path = _DIR,
    run_id: str = typer.Argument(..., metavar="RUN", help="The run's number."),
    step: str = typer.Option(..., "--step", help="The waiting human step."),
    file: Path | None = typer.Option(None, "--file", help="A file that holds the answer."),
    yes: bool = typer.Option(False, "--yes", help="The answer is yes."),
    data_dir: Path | None = _DATA,
    json_output: bool = _JSON,
) -> None:
    """Answer a waiting human step and go on with the run."""
    from opendaisugi.job.run import answer_job

    result = answer_job(job_dir, run_id, step, file=file, yes=yes, options=_options(data_dir))
    _print_run(job_dir, result, json_output)


@job_app.command("runs")
def runs_cmd(
    job_dir: Path = _DIR,
    data_dir: Path | None = _DATA,
    json_output: bool = _JSON,
) -> None:
    """List a job's runs, numbers only."""
    from opendaisugi.job.run import list_runs

    rows = list_runs(job_dir)
    if json_output:
        typer.echo(json.dumps(rows, indent=1, sort_keys=True))
        return
    if not rows:
        typer.echo("(no runs)")
    for r in rows:
        dry = "  (dry run)" if r["dry_run"] else ""
        typer.echo(
            f"{r['id']}  {r['date']}  {r['status']}  {r['steps']} steps, {r['ok']} done, "
            f"{r['failed']} failed, {r['waiting']} waiting, {r['duration_ms']} ms{dry}"
        )


@job_app.command("improve", hidden=True)
def improve_cmd(
    job_dir: Path = _DIR,
    meta: Path | None = typer.Option(
        None, "--meta", help="The meta-job's folder. Default: meta-convert beside the job."
    ),
    data_dir: Path | None = _DATA,
) -> None:
    """Check a job's steps against its stored runs. Does nothing unless
    self_improve is on in config.yaml."""
    from opendaisugi.job.improve import improve_job

    report = improve_job(job_dir, options=_options(data_dir, meta))
    _print_improve(report)
    if not report.lines:
        typer.echo("Nothing to do.")
