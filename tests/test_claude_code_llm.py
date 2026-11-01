"""Unit tests for claude_code_llm helpers."""

from __future__ import annotations

import asyncio
import json
import subprocess
from unittest.mock import AsyncMock, MagicMock, patch

import pytest
from pydantic import BaseModel

from opendaisugi.claude_code_llm import (
    ClaudeCodeInstructorClient,
    call_claude_p_async,
    call_claude_p_json_sync,
    call_claude_p_structured,
    call_claude_p_sync,
)
from opendaisugi.exceptions import EnvelopeGenerationError


@pytest.mark.asyncio
async def test_call_async_returns_stdout():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(b"hello world\n", b""))
    mock_proc.returncode = 0
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        result = await call_claude_p_async("prompt text", timeout_s=5.0)
    assert result == "hello world"


@pytest.mark.asyncio
async def test_call_async_missing_binary_raises():
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(side_effect=FileNotFoundError("no claude")),
    ):
        with pytest.raises(EnvelopeGenerationError, match="claude binary not found"):
            await call_claude_p_async("prompt", timeout_s=1.0)


@pytest.mark.asyncio
async def test_call_async_timeout_raises():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(side_effect=asyncio.TimeoutError)
    mock_proc.terminate = MagicMock()
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        with patch(
            "opendaisugi.claude_code_llm.asyncio.wait_for",
            AsyncMock(side_effect=asyncio.TimeoutError),
        ):
            with pytest.raises(asyncio.TimeoutError):
                await call_claude_p_async("prompt", timeout_s=0.01)
    mock_proc.terminate.assert_called_once()


@pytest.mark.asyncio
async def test_call_async_nonzero_exit_raises():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(b"", b"boom\n"))
    mock_proc.returncode = 2
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        with pytest.raises(EnvelopeGenerationError, match="exited 2"):
            await call_claude_p_async("prompt", timeout_s=5.0)


def test_call_sync_returns_stdout():
    fake = MagicMock(returncode=0, stdout="ok\n", stderr="")
    with patch("opendaisugi.claude_code_llm.subprocess.run", return_value=fake):
        out = call_claude_p_sync("prompt", timeout_s=5.0)
    assert out == "ok"


def test_call_sync_missing_binary_raises():
    with patch(
        "opendaisugi.claude_code_llm.subprocess.run",
        side_effect=FileNotFoundError("nope"),
    ):
        with pytest.raises(EnvelopeGenerationError, match="claude binary not found"):
            call_claude_p_sync("prompt", timeout_s=5.0)


def test_call_sync_timeout_raises():
    with patch(
        "opendaisugi.claude_code_llm.subprocess.run",
        side_effect=subprocess.TimeoutExpired(cmd="claude", timeout=5.0),
    ):
        with pytest.raises(EnvelopeGenerationError, match="timed out"):
            call_claude_p_sync("prompt", timeout_s=5.0)


def test_call_sync_nonzero_exit_raises():
    fake = MagicMock(returncode=3, stdout="", stderr="nope\n")
    with patch("opendaisugi.claude_code_llm.subprocess.run", return_value=fake):
        with pytest.raises(EnvelopeGenerationError, match="exited 3"):
            call_claude_p_sync("prompt", timeout_s=5.0)


def test_call_json_sync_extracts_first_object():
    fake = MagicMock(
        returncode=0,
        stdout='preamble {"k": 42, "v": "x"} trailing',
        stderr="",
    )
    with patch("opendaisugi.claude_code_llm.subprocess.run", return_value=fake):
        out = call_claude_p_json_sync("prompt", timeout_s=5.0)
    assert out == {"k": 42, "v": "x"}


def test_call_json_sync_raises_on_no_json():
    fake = MagicMock(returncode=0, stdout="no json here at all", stderr="")
    with patch("opendaisugi.claude_code_llm.subprocess.run", return_value=fake):
        with pytest.raises(EnvelopeGenerationError, match="no JSON"):
            call_claude_p_json_sync("prompt", timeout_s=5.0)


def test_call_json_sync_raises_on_invalid_json():
    fake = MagicMock(returncode=0, stdout="preamble { not valid } trailing", stderr="")
    with patch("opendaisugi.claude_code_llm.subprocess.run", return_value=fake):
        with pytest.raises(EnvelopeGenerationError, match="not valid JSON"):
            call_claude_p_json_sync("prompt", timeout_s=5.0)


class _Toy(BaseModel):
    a: int
    b: str


@pytest.mark.asyncio
async def test_call_structured_validates():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(b'{"a": 7, "b": "hi"}', b""))
    mock_proc.returncode = 0
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        out = await call_claude_p_structured("prompt", _Toy, timeout_s=5.0)
    assert out == _Toy(a=7, b="hi")


@pytest.mark.asyncio
async def test_call_structured_raises_on_validation_failure():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(b'{"a": "not-an-int", "b": "hi"}', b""))
    mock_proc.returncode = 0
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        with pytest.raises(EnvelopeGenerationError, match="_Toy"):
            await call_claude_p_structured("prompt", _Toy, timeout_s=5.0)


@pytest.mark.asyncio
async def test_instructor_shim_matches_signature():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(_envelope(b'{"a": 1, "b": "x"}'), b""))
    mock_proc.returncode = 0
    spawn = AsyncMock(return_value=mock_proc)
    with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
        client = ClaudeCodeInstructorClient()
        result = await client.chat.completions.create(
            model="haiku",
            response_model=_Toy,
            messages=[
                {"role": "system", "content": "you are a json emitter"},
                {"role": "user", "content": "emit"},
            ],
        )
    assert result == _Toy(a=1, b="x")
    assert spawn.await_args.args[-2:] == ("--output-format", "json")


@pytest.mark.asyncio
async def test_instructor_shim_without_response_model_returns_text():
    mock_proc = MagicMock()
    mock_proc.communicate = AsyncMock(return_value=(b"freeform text", b""))
    mock_proc.returncode = 0
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=mock_proc),
    ):
        client = ClaudeCodeInstructorClient()
        result = await client.chat.completions.create(
            model="haiku",
            messages=[{"role": "user", "content": "say hi"}],
        )
    assert result == "freeform text"


# --------------------- arg-injection + stdin guards (SGCM review) ---------------------


def test_sync_model_and_prompt_cannot_inject_flags(monkeypatch):
    import subprocess as _sp

    from opendaisugi.claude_code_llm import call_claude_p_sync

    captured = {}

    def fake_run(args, **kwargs):
        captured["args"] = args
        captured["input"] = kwargs.get("input")
        return _sp.CompletedProcess(args, 0, stdout="ok", stderr="")

    monkeypatch.setattr("subprocess.run", fake_run)
    # A malicious model/prompt starting with '-' must NOT become a claude flag.
    call_claude_p_sync("--dangerously-skip-permissions", model="--output-format", timeout_s=1)
    args = captured["args"]
    # model bound with '=' form (value can't be reparsed as a flag)
    assert "--model=--output-format" in args
    assert "--output-format" not in args  # never a bare token
    # prompt rides stdin — never an argv element, so it can't be reparsed as a flag
    assert captured["input"] == "--dangerously-skip-permissions"
    assert "--dangerously-skip-permissions" not in args


def test_sync_prompt_rides_stdin(monkeypatch):
    import subprocess as _sp

    from opendaisugi.claude_code_llm import call_claude_p_sync

    captured = {}
    monkeypatch.setattr(
        "subprocess.run",
        lambda args, **k: (
            captured.update(args=args, input=k.get("input"))
            or _sp.CompletedProcess(args, 0, stdout="x", stderr="")
        ),
    )
    call_claude_p_sync("hello", model=None, timeout_s=1)
    args = captured["args"]
    assert captured["input"] == "hello"  # prompt is fed on stdin
    assert "hello" not in args and "--" not in args  # never an argv positional


# --------------------- metered accounting (SGCM review) ---------------------


def test_metered_counts_all_token_kinds_including_cache(monkeypatch):
    import json as _json

    from opendaisugi.claude_code_llm import call_claude_p_metered

    envelope = {
        "result": "the answer",
        "total_cost_usd": 0.0126,
        "usage": {
            "input_tokens": 10,
            "output_tokens": 166,
            "cache_creation_input_tokens": 4800,
            "cache_read_input_tokens": 22011,
        },
    }
    monkeypatch.setattr(
        "opendaisugi.claude_code_llm.call_claude_p_sync", lambda *a, **k: _json.dumps(envelope)
    )
    text, meter = call_claude_p_metered("x", timeout_s=1)
    assert text == "the answer"
    assert meter["tokens"] == 10 + 166 + 4800 + 22011  # NOT just 176
    assert meter["cost_usd"] == 0.0126


def test_metered_raises_on_is_error(monkeypatch):
    import json as _json

    from opendaisugi.claude_code_llm import call_claude_p_metered
    from opendaisugi.exceptions import EnvelopeGenerationError

    envelope = {"result": "hit max turns", "is_error": True, "usage": {}}
    monkeypatch.setattr(
        "opendaisugi.claude_code_llm.call_claude_p_sync", lambda *a, **k: _json.dumps(envelope)
    )
    with pytest.raises(EnvelopeGenerationError):
        call_claude_p_metered("x", timeout_s=1)


# --------------------- metered JSON path (honest prose diagnostics) ---------------------


def test_json_metered_returns_body_and_meter(monkeypatch):
    import json as _json

    from opendaisugi.claude_code_llm import call_claude_p_json_metered

    envelope = {
        "result": 'preamble {"first_line": "# hi"} trailing',
        "total_cost_usd": 0.003,
        "usage": {"input_tokens": 5, "output_tokens": 7},
    }
    monkeypatch.setattr(
        "opendaisugi.claude_code_llm.call_claude_p_sync", lambda *a, **k: _json.dumps(envelope)
    )
    body, meter = call_claude_p_json_metered("x", timeout_s=1)
    assert body == {"first_line": "# hi"}
    assert meter["tokens"] == 12
    assert meter["cost_usd"] == 0.003


def test_json_metered_prose_reply_names_the_real_cause(monkeypatch):
    # A delegated model in the empty sandbox answers a tool-needing prompt with
    # apologetic prose. The old error blamed JSON formatting; the honest error
    # names the sandbox (no project files, no tools) and keeps the model's words.
    import json as _json

    from opendaisugi.claude_code_llm import call_claude_p_json_metered

    envelope = {
        "result": "The README.md file does not exist in the current directory.",
        "total_cost_usd": 0.002,
        "usage": {"input_tokens": 5, "output_tokens": 9},
    }
    monkeypatch.setattr(
        "opendaisugi.claude_code_llm.call_claude_p_sync", lambda *a, **k: _json.dumps(envelope)
    )
    with pytest.raises(EnvelopeGenerationError) as excinfo:
        call_claude_p_json_metered("read a file", timeout_s=1)
    msg = str(excinfo.value)
    assert "prose" in msg
    assert "no project files and no tools" in msg
    assert "README.md" in msg  # the model's own explanation is preserved


def test_json_metered_propagates_is_error(monkeypatch):
    import json as _json

    from opendaisugi.claude_code_llm import call_claude_p_json_metered

    envelope = {"result": "hit max turns", "is_error": True, "usage": {}}
    monkeypatch.setattr(
        "opendaisugi.claude_code_llm.call_claude_p_sync", lambda *a, **k: _json.dumps(envelope)
    )
    with pytest.raises(EnvelopeGenerationError, match="is_error"):
        call_claude_p_json_metered("x", timeout_s=1)


# --------------------- DAISUGI_CLAUDE_ARGS passthrough (issue: --dangerously-skip-permissions) ---


def test_build_args_merges_configured_claude_args(monkeypatch):
    from opendaisugi.claude_code_llm import _build_claude_args

    monkeypatch.setenv("DAISUGI_CLAUDE_ARGS", "--dangerously-skip-permissions")
    args = _build_claude_args("claude", "haiku", ())
    assert "--dangerously-skip-permissions" in args
    # injection-safe: model bound with =, and the prompt is no longer an argv
    # element at all (it rides stdin), so there's no positional to protect.
    assert "--model=haiku" in args
    assert "--" not in args  # no end-of-options separator needed without a positional


def test_build_args_shlex_splits_quoted_allowed_tools(monkeypatch):
    from opendaisugi.claude_code_llm import _build_claude_args

    monkeypatch.setenv("DAISUGI_CLAUDE_ARGS", '--allowedTools "Bash(ls:*) Read"')
    args = _build_claude_args("claude", None, ())
    assert "--allowedTools" in args
    assert "Bash(ls:*) Read" in args  # the quoted value stays one token


def test_build_args_no_env_is_noop(monkeypatch):
    from opendaisugi.claude_code_llm import _build_claude_args

    monkeypatch.delenv("DAISUGI_CLAUDE_ARGS", raising=False)
    args = _build_claude_args("claude", "haiku", ("--output-format", "json"))
    assert args == ["claude", "-p", "--model=haiku", "--output-format", "json"]


async def test_tier1_uses_safe_builder_and_configured_args(monkeypatch):
    # tier1 previously built args itself (prompt right after -p, --model space form);
    # it now routes through _build_claude_args → injection-safe + env flags merged.
    from unittest.mock import patch

    from opendaisugi.tier1 import ClaudeCodeTier1Provider

    monkeypatch.setenv("DAISUGI_CLAUDE_ARGS", "--dangerously-skip-permissions")
    captured = {}

    class _Proc:
        returncode = 0

        async def communicate(self, input=None):
            captured["input"] = input
            return (b"{}", b"")

        def terminate(self): ...
        def kill(self): ...
        async def wait(self):
            return 0

    async def fake_exec(*args, **kwargs):
        captured["args"] = list(args)
        return _Proc()

    with patch("asyncio.create_subprocess_exec", side_effect=fake_exec):
        await ClaudeCodeTier1Provider(model_flag="haiku").generate_envelope("t")
    a = captured["args"]
    assert "--dangerously-skip-permissions" in a
    assert "--model=haiku" in a  # = form, not the old ["--model","haiku"]
    assert "--" not in a  # prompt is no longer a positional
    assert captured["input"]  # the prompt rode stdin instead


# --------------------- E2BIG: a huge prompt must go via stdin, not argv ---------
# Regression: onboarding a large episode passed the whole prompt as an argv
# element; Linux MAX_ARG_STRLEN (~128KB per arg) made execve fail with
# [Errno 7] Argument list too long. The prompt must ride on stdin instead.

# ~300KB — comfortably past MAX_ARG_STRLEN (131072) so the old argv form E2BIGs.
_HUGE_PROMPT = "x" * 300_000


def _echo_stdin_stub(tmp_path):
    """A fake `claude` binary that ignores its args and echoes stdin verbatim."""
    stub = tmp_path / "fakeclaude"
    stub.write_text("#!/bin/sh\ncat\n")
    stub.chmod(0o755)
    return str(stub)


def test_sync_huge_prompt_rides_stdin_not_argv(tmp_path):
    out = call_claude_p_sync(
        _HUGE_PROMPT, binary=_echo_stdin_stub(tmp_path), model=None, timeout_s=15
    )
    assert out == _HUGE_PROMPT  # round-tripped through stdin; no E2BIG


async def test_async_huge_prompt_rides_stdin_not_argv(tmp_path):
    out = await call_claude_p_async(
        _HUGE_PROMPT, binary=_echo_stdin_stub(tmp_path), model=None, timeout_s=15
    )
    assert out == _HUGE_PROMPT


def _envelope(text: bytes, *, is_error: bool = False) -> bytes:
    """The reply as `claude -p --output-format json` wraps it."""
    return json.dumps({"type": "result", "is_error": is_error, "result": text.decode()}).encode()


def _proc(stdout: bytes) -> MagicMock:
    proc = MagicMock()
    proc.communicate = AsyncMock(return_value=(stdout, b""))
    proc.returncode = 0
    return proc


@pytest.mark.asyncio
async def test_call_structured_accepts_a_python_dict_literal():
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=_proc(b"{'a': 7, 'b': 'hi'}")),
    ):
        out = await call_claude_p_structured("prompt", _Toy, timeout_s=5.0)
    assert out == _Toy(a=7, b="hi")


@pytest.mark.asyncio
async def test_call_structured_still_refuses_prose():
    with patch(
        "opendaisugi.claude_code_llm.asyncio.create_subprocess_exec",
        AsyncMock(return_value=_proc(b"{a: __import__('os')}")),
    ):
        with pytest.raises(EnvelopeGenerationError, match="not valid JSON"):
            await call_claude_p_structured("prompt", _Toy, timeout_s=5.0)


@pytest.mark.asyncio
async def test_instructor_shim_retries_a_bad_reply_with_the_error():
    bad, good = _proc(_envelope(b'{"a": "x", "b": "hi"}')), _proc(_envelope(b'{"a": 3, "b": "hi"}'))
    spawn = AsyncMock(side_effect=[bad, good])
    with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
        client = ClaudeCodeInstructorClient()
        out = await client.chat.completions.create(
            model="haiku",
            messages=[{"role": "user", "content": "go"}],
            response_model=_Toy,
            max_retries=2,
        )
    assert out == _Toy(a=3, b="hi")
    assert spawn.await_count == 2
    retry_prompt = good.communicate.await_args.kwargs["input"].decode()
    assert "_Toy validation" in retry_prompt
    assert "go" in retry_prompt


@pytest.mark.asyncio
async def test_instructor_shim_stops_after_max_retries():
    spawn = AsyncMock(side_effect=[_proc(_envelope(b"no json here")) for _ in range(5)])
    with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
        client = ClaudeCodeInstructorClient()
        with pytest.raises(EnvelopeGenerationError):
            await client.chat.completions.create(
                model="haiku",
                messages=[{"role": "user", "content": "go"}],
                response_model=_Toy,
                max_retries=2,
            )
    assert spawn.await_count == 3


@pytest.mark.asyncio
async def test_instructor_shim_does_not_reask_an_is_error_reply():
    spawn = AsyncMock(
        side_effect=[_proc(_envelope(b"overloaded", is_error=True)) for _ in range(3)]
    )
    with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
        client = ClaudeCodeInstructorClient()
        with pytest.raises(EnvelopeGenerationError, match="is_error"):
            await client.chat.completions.create(
                model="haiku",
                messages=[{"role": "user", "content": "go"}],
                response_model=_Toy,
                max_retries=2,
            )
    assert spawn.await_count == 1


@pytest.mark.asyncio
async def test_instructor_shim_refuses_stdout_that_is_not_the_envelope():
    for out in (b'{"a": 1, "b": "x"}', b"plain text", b'{"type": "result", "result": 5}'):
        spawn = AsyncMock(return_value=_proc(out))
        with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
            client = ClaudeCodeInstructorClient()
            with pytest.raises(EnvelopeGenerationError, match="envelope"):
                await client.chat.completions.create(
                    model="haiku",
                    messages=[{"role": "user", "content": "go"}],
                    response_model=_Toy,
                    max_retries=2,
                )
        assert spawn.await_count == 1


# GD-16: NaN, Infinity or -Infinity anywhere in a model reply's numbers is
# schema-invalid, and takes the schema-invalid path (a re-ask, then the error).
_NAN_ENVELOPE_ERROR = (
    "claude -p output failed Envelope validation: 2 validation errors for Envelope\n"
    "permissions.velocity_limit\n"
    "  Input should be a finite number [type=finite_number, input_value=nan, input_type=float]\n"
    "    For further information visit https://errors.pydantic.dev/2.13/v/finite_number\n"
    "permissions.torque_limit\n"
    "  Input should be a finite number [type=finite_number, input_value=-inf, input_type=float]\n"
    "    For further information visit https://errors.pydantic.dev/2.13/v/finite_number"
)


@pytest.mark.parametrize(
    "text",
    [
        '{"task": "t", "generated_by": "g", "permissions": '
        '{"velocity_limit": NaN, "torque_limit": -Infinity}}',
        # a number too large for a float reads as an infinity
        '{"task": "t", "generated_by": "g", "permissions": '
        '{"velocity_limit": NaN, "torque_limit": -1e999}}',
    ],
)
def test_parse_structured_refuses_a_non_finite_number(text):
    from opendaisugi.claude_code_llm import _parse_structured
    from opendaisugi.models import Envelope

    with pytest.raises(EnvelopeGenerationError) as exc:
        _parse_structured(text, Envelope)
    assert str(exc.value) == _NAN_ENVELOPE_ERROR


def test_parse_structured_refuses_a_non_finite_number_in_any_typed_data():
    from opendaisugi.claude_code_llm import _parse_structured
    from opendaisugi.models import ActionPlan

    text = (
        '{"source": "s", "task": "t", "steps": [{"id": "a", "type": "shell", '
        '"command": "ls", "metadata": {"n": [1, Infinity]}}]}'
    )
    with pytest.raises(EnvelopeGenerationError) as exc:
        _parse_structured(text, ActionPlan)
    assert "steps.0.metadata.n.1\n  Input should be a finite number" in str(exc.value)
    assert "input_value=inf, input_type=float" in str(exc.value)


@pytest.mark.asyncio
async def test_instructor_shim_reasks_a_non_finite_reply():
    from opendaisugi.models import Envelope

    bad = _proc(
        _envelope(b'{"task": "t", "generated_by": "g", "permissions": {"velocity_limit": NaN}}')
    )
    good = _proc(
        _envelope(b'{"task": "t", "generated_by": "g", "permissions": {"velocity_limit": 2.5}}')
    )
    spawn = AsyncMock(side_effect=[bad, good])
    with patch("opendaisugi.claude_code_llm.asyncio.create_subprocess_exec", spawn):
        out = await ClaudeCodeInstructorClient().chat.completions.create(
            model="haiku",
            messages=[{"role": "user", "content": "go"}],
            response_model=Envelope,
            max_retries=1,
        )
    assert out.permissions.velocity_limit == 2.5
    retry_prompt = good.communicate.await_args.kwargs["input"].decode()
    assert "Input should be a finite number [type=finite_number, input_value=nan" in retry_prompt


# --- Pando: a call of ours is not the owner's chat -----------------------------


def _fake_claude(tmp_path):
    rec = tmp_path / "rec"
    bin_ = tmp_path / "claude"
    bin_.write_text(
        f'#!/bin/sh\necho "$@" > {rec}\necho "skip=$DAISUGI_PANDO_SKIP" >> {rec}\necho ok\n'
    )
    bin_.chmod(0o755)
    return str(bin_), rec


def test_sync_call_carries_the_pando_skip_marker(tmp_path, monkeypatch):
    monkeypatch.delenv("DAISUGI_PANDO_SKIPLIST", raising=False)
    binary, rec = _fake_claude(tmp_path)
    assert call_claude_p_sync("p", binary=binary, timeout_s=10) == "ok"
    text = rec.read_text()
    assert "skip=1" in text
    assert "--session-id" not in text  # the argv is unchanged without a skip list


async def test_async_call_carries_the_pando_skip_marker(tmp_path, monkeypatch):
    monkeypatch.delenv("DAISUGI_PANDO_SKIPLIST", raising=False)
    binary, rec = _fake_claude(tmp_path)
    assert await call_claude_p_async("p", binary=binary, timeout_s=10) == "ok"
    assert "skip=1" in rec.read_text()


def test_a_named_skip_list_gets_the_session_id_before_the_call(tmp_path, monkeypatch):
    binary, rec = _fake_claude(tmp_path)
    lst = tmp_path / "pando" / "skip.sessions"
    monkeypatch.setenv("DAISUGI_PANDO_SKIPLIST", str(lst))
    for _ in range(2):
        call_claude_p_sync("p", binary=binary, timeout_s=10)
    ids = lst.read_text().split()
    assert len(ids) == 2 and ids[0] != ids[1]
    assert f"--session-id {ids[1]}" in rec.read_text()


def test_the_skip_marker_reaches_a_call_with_its_own_env(tmp_path, monkeypatch):
    monkeypatch.delenv("DAISUGI_PANDO_SKIPLIST", raising=False)
    binary, rec = _fake_claude(tmp_path)
    call_claude_p_sync("p", binary=binary, timeout_s=10, env={"PATH": "/usr/bin:/bin"})
    assert "skip=1" in rec.read_text()


def test_neutral_cwd_is_stable_and_oneshot_strips_cold_prefix(tmp_path, monkeypatch):
    import opendaisugi.claude_code_llm as mod

    monkeypatch.delenv("DAISUGI_PANDO_SKIPLIST", raising=False)
    monkeypatch.delenv("DAISUGI_CLAUDE_ARGS", raising=False)
    monkeypatch.setattr(mod, "_NEUTRAL_CWD", None)
    d1 = mod._neutral_cwd()
    monkeypatch.setattr(mod, "_NEUTRAL_CWD", None)
    d2 = mod._neutral_cwd()
    assert d1 == d2
    assert "opendaisugi-claude-neutral-" in d1

    rec = tmp_path / "rec"
    bin_ = tmp_path / "claude"
    bin_.write_text(
        f'#!/bin/sh\necho "cwd=$(pwd)" > {rec}\necho "args=$*" >> {rec}\n'
        f'echo "skip=$DAISUGI_PANDO_SKIP" >> {rec}\necho ok\n'
    )
    bin_.chmod(0o755)
    assert call_claude_p_sync("p", binary=str(bin_), timeout_s=10) == "ok"
    text = rec.read_text()
    assert f"cwd={d1}" in text
    assert "--no-session-persistence" in text
    assert "--strict-mcp-config" in text
    assert '--mcp-config={"mcpServers":{}}' in text
    assert "skip=1" in text
