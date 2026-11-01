"""Tools for llm steps: `tools: [search]` gives the step a web search.

On the claude-code backend the call is `claude -p` with its web search
tool allowed. On the HTTP backend there is no search API to call, so the
step fails with a plain reason before any request is made. No test here
reaches a model or the web: `claude` is a script that records its argv.
"""

from __future__ import annotations

import json
import os

from opendaisugi.job.run import RunOptions, default_model_call, run_job
from tests._job_kit import FakeModel, add_numbers, edit_job, options, three_step_job, write

DAY = "2026-11-16"


def fake_claude(tmp_path, monkeypatch, answer='{"total": 7}'):
    """A `claude` on PATH that writes its argv and stdin beside itself."""
    bin_dir = tmp_path / "bin"
    write(
        bin_dir / "claude",
        "#!/bin/sh\n"
        'here=$(dirname "$0")\n'
        'printf "%s\\n" "$@" > "$here/argv"\n'
        'cat > "$here/stdin"\n'
        f"echo '{answer}'\n",
        mode=0o755,
    )
    monkeypatch.setenv("PATH", f"{bin_dir}:{os.environ['PATH']}")
    monkeypatch.delenv("DAISUGI_CLAUDE_ARGS", raising=False)
    monkeypatch.delenv("ANTHROPIC_API_KEY", raising=False)
    monkeypatch.delenv("ANTHROPIC_AUTH_TOKEN", raising=False)
    monkeypatch.setenv("OPENDAISUGI_HOME", str(tmp_path / "data-home"))
    return bin_dir


def search_job(tmp_path):
    job = three_step_job(tmp_path)
    edit_job(job, lambda d: d["steps"][1].update(tools=["search"]))
    return job


def test_on_the_claude_code_backend_a_search_step_allows_the_web_search_tool(tmp_path, monkeypatch):
    bin_dir = fake_claude(tmp_path, monkeypatch)
    monkeypatch.setenv("OPENDAISUGI_LLM_BACKEND", "claude-code")
    got = default_model_call("fake/model", "Find it.\n", ["search"])
    assert got == '{"total": 7}'
    assert (bin_dir / "argv").read_text().split() == [
        "-p",
        "--model=haiku",
        "--no-session-persistence",
        "--allowedTools",
        "WebSearch",
    ]
    assert (bin_dir / "stdin").read_text() == "[user]\nFind it.\n"
    # A plain call allows no tool and strips ambient tools/MCP for cold-prefix isolation.
    default_model_call("fake/model", "Find it.\n", [])
    assert (bin_dir / "argv").read_text().splitlines() == [
        "-p",
        "--model=haiku",
        "--no-session-persistence",
        "--tools",
        "",
        "--strict-mcp-config",
        '--mcp-config={"mcpServers":{}}',
    ]


def test_a_search_step_runs_through_the_configured_client(tmp_path, monkeypatch):
    bin_dir = fake_claude(tmp_path, monkeypatch)
    monkeypatch.setenv("OPENDAISUGI_LLM_BACKEND", "claude-code")
    job = search_job(tmp_path)
    opts = options(tmp_path)
    opts.model_call = None
    got = run_job(job, date=DAY, options=opts)
    assert got.status == "succeeded", got.steps
    assert "--allowedTools" in (bin_dir / "argv").read_text()
    assert json.loads((job / f"data/{DAY}/sum.json").read_text()) == {"total": 7}


def test_on_the_http_backend_a_search_step_fails_with_a_plain_reason(tmp_path, monkeypatch):
    bin_dir = fake_claude(tmp_path, monkeypatch)
    monkeypatch.setenv("OPENDAISUGI_LLM_BACKEND", "api")
    job = search_job(tmp_path)
    opts = options(tmp_path)
    opts.model_call = None
    got = run_job(job, date=DAY, options=opts)
    assert got.status == "failed"
    assert got.steps[1]["validation"] == (
        "refused: the search tool needs the claude-code backend: "
        "no search API is set up for the HTTP backend"
    )
    assert not (bin_dir / "argv").exists(), "no call was made"
    assert not (job / f"data/{DAY}/sum.json").exists()
    from opendaisugi.job.run import tool_refusal

    assert tool_refusal("fake/model", []) is None
    # Called anyway, the client says the same thing and sends nothing.
    try:
        default_model_call("fake/model", "Find it.\n", ["search"])
    except RuntimeError as exc:
        assert "no search API is set up" in str(exc)
    else:
        raise AssertionError("the call went through")


def test_a_callers_own_model_call_is_handed_the_tools(tmp_path):
    job = search_job(tmp_path)
    model = FakeModel(add_numbers)
    got = run_job(job, date=DAY, options=options(tmp_path, model))
    assert got.status == "succeeded"
    assert model.calls[0][2] == ["search"]
    assert isinstance(RunOptions().model_call, type(None))
