"""An llm step on agent profiles: tried in order, a failed call falls back,
captured inputs and the search tool pass over a profile that cannot take
them, and the record says which profile answered."""

from __future__ import annotations

import json
import stat

from typer.testing import CliRunner

from opendaisugi.job.profiles import Target, read_agy_stream
from opendaisugi.job.run import answer_job, run_job
from opendaisugi.job.spec import validate_job
from tests._job_kit import (
    FakeModel,
    add_numbers,
    edit_job,
    options,
    three_step_job,
    write,
)

DAY = "2026-11-16"


class Table:
    """A fake profile table: name -> (wire, local, answer or exception)."""

    def __init__(self, **rows):
        self.rows = rows
        self.calls: list[tuple[str, str, list[str]]] = []

    def __call__(self, name: str):
        if name not in self.rows:
            return None, f"no agent profile named '{name}'"
        wire, local, answer = self.rows[name]

        def call(prompt: str, tools: list[str]) -> str:
            self.calls.append((name, prompt, tools))
            if isinstance(answer, Exception):
                raise answer
            return json.dumps(add_numbers(prompt)) if answer is None else answer

        return Target(name, wire, f"{name}-model", local, call), ""


def run(tmp_path, job, table, model=None, **more):
    opts = options(tmp_path, model or FakeModel(add_numbers), resolve_profile=table, **more)
    return run_job(job, date=DAY, options=opts)


def test_a_step_runs_on_its_first_profile_and_records_it(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["first", "second"]))
    table = Table(first=("anthropic", False, None), second=("openai", False, None))
    model = FakeModel(add_numbers)
    got = run(tmp_path, job, table, model)
    assert got.status == "succeeded"
    assert [c[0] for c in table.calls] == ["first"] and model.calls == []
    judge = got.steps[1]
    assert judge["profile"] == "first" and judge["model"] == "first-model"
    assert judge["tries"] == [{"profile": "first", "result": "ok"}]


def test_a_failed_call_falls_back_to_the_next_profile(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["down", "up"]))
    table = Table(down=("agy", False, TimeoutError("slow")), up=("claude-code", False, None))
    got = run(tmp_path, job, table)
    assert got.status == "succeeded"
    judge = got.steps[1]
    assert judge["profile"] == "up" and judge["model"] == "up-model"
    assert judge["tries"] == [
        {"profile": "down", "result": "failed: TimeoutError"},
        {"profile": "up", "result": "ok"},
    ]
    log = (job / "runs" / got.id / "logs" / "judge.log").read_text()
    assert log == "profile down: TimeoutError: slow\n"
    # The fallback is asked the plain prompt, not a retry.
    assert "invalid" not in table.calls[1][1]


def test_every_profile_failing_fails_the_step(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["a", "b"]))
    table = Table(a=("openai", False, RuntimeError("x")), b=("agy", False, OSError("y")))
    got = run(tmp_path, job, table)
    judge = got.steps[1]
    assert judge["status"] == "failed" and judge["validation"] == "the model call failed: OSError"
    assert [t["result"] for t in judge["tries"]] == ["failed: RuntimeError", "failed: OSError"]
    assert got.steps[2]["status"] == "blocked"


def test_a_bad_answer_does_not_fall_back(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["a", "b"]))
    table = Table(a=("openai", False, '{"total": "seven"}'), b=("openai", False, None))
    got = run(tmp_path, job, table)
    judge = got.steps[1]
    assert judge["status"] == "failed" and judge["validation"].startswith("invalid:")
    assert [c[0] for c in table.calls] == ["a", "a"]
    assert judge["tries"] == [{"profile": "a", "result": "invalid"}]


def test_an_unknown_profile_is_passed_over(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["ghost", "real"]))
    got = run(tmp_path, job, Table(real=("openai", False, None)))
    assert got.status == "succeeded"
    assert got.steps[1]["tries"][0] == {
        "profile": "ghost",
        "result": "skipped: no agent profile named 'ghost'",
    }


def test_captured_inputs_skip_a_profile_that_is_not_local(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["cloud", "box"], captured=True))
    table = Table(cloud=("anthropic", False, None), box=("openai", True, None))
    got = run(tmp_path, job, table)
    assert [c[0] for c in table.calls] == ["box"], "the cloud profile must not see captured text"
    assert got.steps[1]["tries"][0]["result"] == (
        "skipped: the inputs come from captured sessions and profile cloud is not local"
    )


def test_no_profile_that_can_take_the_step_refuses_it_before_any_call(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["cloud"], captured=True))
    table = Table(cloud=("claude-code", False, None))
    got = run(tmp_path, job, table)
    judge = got.steps[1]
    assert table.calls == []
    assert judge["validation"] == "refused: no profile named can take this step"
    assert len(judge["tries"]) == 1


def test_search_skips_a_profile_off_the_claude_code_wire(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["a", "c"], tools=["search"]))
    table = Table(a=("agy", False, None), c=("claude-code", False, None))
    got = run(tmp_path, job, table)
    assert got.status == "succeeded"
    assert table.calls[0][0] == "c" and table.calls[0][2] == ["search"]
    assert got.steps[1]["tries"][0]["result"].startswith("skipped: the search tool needs")


def test_run_profiles_apply_to_a_step_that_names_neither_and_survive_an_answer(tmp_path):
    job = three_step_job(tmp_path)

    def ask_first(doc):
        doc["steps"].insert(
            1,
            {
                "id": "approve",
                "kind": "human",
                "depends_on": ["gather"],
                "question": "Add them?",
                "outputs": ["data/{date}/approved.json"],
            },
        )
        doc["steps"][2]["depends_on"] = ["approve"]

    edit_job(job, ask_first)
    table = Table(p=("openai", False, None))
    model = FakeModel(add_numbers)
    opts = options(tmp_path, model, resolve_profile=table, profiles=["p"])
    got = run_job(job, date=DAY, options=opts)
    assert got.status == "waiting"
    record = json.loads((job / "runs" / got.id / "run.json").read_text())
    assert record["profiles"] == ["p"]
    # The answer is given with no profiles: the run keeps its own.
    opts = options(tmp_path, model, resolve_profile=table)
    after = answer_job(job, got.id, "approve", yes=True, options=opts)
    assert after.status == "succeeded", after
    judge = next(s for s in after.steps if s["step"] == "judge")
    assert judge["profile"] == "p" and model.calls == []


def test_a_step_model_wins_over_run_profiles(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(model="fake/own"))
    table = Table(p=("openai", False, None))
    model = FakeModel(add_numbers)
    run(tmp_path, job, table, model, profiles=["p"])
    assert table.calls == [] and model.calls[0][0] == "fake/own"


def test_the_spec_checks_profiles(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["a"], model="m"))
    assert "judge: name a `model` or `profiles`, not both" in validate_job(job)
    edit_job(job, lambda d: (d["steps"][1].pop("model"), d["steps"][1].update(profiles=["a", "a"])))
    assert "judge: profile a is named twice" in validate_job(job)
    edit_job(job, lambda d: d["steps"][1].update(profiles=["no spaces"]))
    assert any("is not valid" in p for p in validate_job(job))
    edit_job(job, lambda d: d["steps"][1].update(profiles=[]))
    assert "judge: `profiles` names no profile" in validate_job(job)
    edit_job(job, lambda d: (d["steps"][1].pop("profiles"), d["steps"][0].update(profiles=["a"])))
    assert "gather: unknown key `profiles`" in validate_job(job)


def test_the_cli_reads_the_profile_flags(tmp_path):
    from opendaisugi.job.cli import job_app

    job = three_step_job(tmp_path)
    runner = CliRunner()
    got = runner.invoke(job_app, ["run", str(job), "--fallback-profiles", "a"])
    assert got.exit_code == 2 and "--fallback-profiles needs --profile" in got.output
    got = runner.invoke(job_app, ["run", str(job), "--profile", "a", "--fallback-profiles", "b,a"])
    assert got.exit_code == 2 and "profile a is named twice" in got.output


def test_the_configured_table_resolves_wires_and_locality(tmp_path):
    from opendaisugi.job.profiles import configured_resolver

    write(
        tmp_path / "config.yaml",
        "agent_profiles:\n"
        "  cc: {wire: claude-code}\n"
        "  ag: {wire: agy, model: gemini-x}\n"
        "  oc: {wire: opencode}\n"
        "  keyed: {wire: anthropic, model: claude-x, key_env: JOB_TEST_KEY}\n",
    )
    resolve = configured_resolver(tmp_path, env={"PATH": "/nowhere"})
    cc, _ = resolve("cc")
    assert cc.wire == "claude-code" and cc.model == "haiku" and not cc.local
    ag, _ = resolve("ag")
    assert ag.model == "gemini-x" and not ag.local
    try:
        ag.call("hi", [])
    except RuntimeError as exc:
        assert "agy is switched off" in str(exc)
    else:
        raise AssertionError("agy off PATH must fail the call")
    oc, _ = resolve("oc")
    try:
        oc.call("hi", [])
    except RuntimeError as exc:
        assert "does not run job steps" in str(exc)
    else:
        raise AssertionError("opencode must fail the call")
    none, why = resolve("keyed")
    assert none is None and "JOB_TEST_KEY" in why
    _, why = resolve("ghost")
    assert "no agent profile named 'ghost'" in why


def test_agy_is_held_and_starts_nothing(tmp_path):
    from opendaisugi.job.profiles import AGY_HELD_REASON, agy_call

    started = tmp_path / "started"
    fake = write(tmp_path / "bin" / "agy", f"#!/bin/sh\n: > {started}\n")
    fake.chmod(fake.stat().st_mode | stat.S_IXUSR)
    try:
        agy_call("", "add", 10, {"PATH": str(tmp_path / "bin")})
    except RuntimeError as exc:
        assert str(exc) == AGY_HELD_REASON
    else:
        raise AssertionError("agy must be refused")
    assert not started.exists()


def test_agy_runs_locked_down_and_its_stream_is_read(tmp_path, monkeypatch):
    from opendaisugi.job import profiles
    from opendaisugi.job.profiles import agy_args, agy_call

    monkeypatch.setattr(profiles, "AGY_HELD", False)
    bindir = tmp_path / "bin"
    seen = tmp_path / "argv"
    fake = write(
        bindir / "agy",
        "#!/bin/sh\n"
        f'printf "%s\\n" "$@" > {seen}\n'
        f"pwd >> {seen}\n"
        "cat > /dev/null\n"
        'echo \'{"event":"init","init":{"permission_mode":"request-review"}}\'\n'
        'echo \'{"event":"result","result":{"status":"SUCCESS","response":" {\\"total\\": 7} "}}\'\n',
    )
    fake.chmod(fake.stat().st_mode | stat.S_IXUSR)
    text = agy_call("gemini-x", "add", 10, {"PATH": str(bindir)})
    assert text == '{"total": 7}'
    argv = seen.read_text().splitlines()
    assert argv[:-1] == agy_args("gemini-x"), "the shared argv, and nothing else"
    assert "daisugi-job-agy-" in argv[-1], "agy runs in a private empty folder"


def test_the_agy_stream_reads_as_the_binary_does():
    """The cases the binary's reader is tested on: only the event kinds
    known to carry no action pass, and any other kind fails closed."""
    from pathlib import Path

    cases = json.loads(
        (
            Path(__file__).resolve().parent.parent / "clients/fixtures/agy_stream/cases.json"
        ).read_text()
    )
    assert cases
    for c in cases:
        text, why = read_agy_stream(c["stream"])
        assert (text, why or "") == (c["text"], c["error"]), c["name"]


def test_the_agy_stream_fails_closed():
    init = '{"event":"init","init":{"permission_mode":"request-review"}}\n'
    ok = '{"event":"result","result":{"status":"SUCCESS","response":"x"}}'
    assert read_agy_stream(init + ok) == ("x", None)
    assert read_agy_stream(ok)[1] == "agy emitted a result with no init before it"
    assert (
        read_agy_stream('{"event":"tool_call"}\n' + ok)[1]
        == 'agy emitted disallowed event "tool_call"'
    )
    denied = '{"event":"result","result":{"status":"SUCCESS","denied_actions":[1]}}'
    assert read_agy_stream(init + denied)[1] == "agy attempted a disabled built-in tool"
    assert read_agy_stream("not json")[1] == "agy stream-json gave invalid JSON"
    assert read_agy_stream("")[1] == "agy exited before returning a result"
    bad = '{"event":"result","result":{"status":"ERROR"}}'
    assert read_agy_stream(init + bad)[1] == "agy reported ERROR: "


def test_the_agy_argv_is_the_binary_argv():
    """Every agy caller passes one argv: the binary's pando.AgyArgs, which
    its own test pins to the same file."""
    from pathlib import Path

    from opendaisugi.job.profiles import AGY_HELD, AGY_HELD_REASON, agy_args

    want = json.loads(
        (
            Path(__file__).resolve().parent.parent / "clients/fixtures/agy_stream/argv.json"
        ).read_text()
    )
    assert agy_args(want["model"]) == want["argv"]
    assert agy_args("") == want["argv_no_model"]
    assert (AGY_HELD, AGY_HELD_REASON) == (want["held"], want["held_reason"])
