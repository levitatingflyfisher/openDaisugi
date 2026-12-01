"""The agent profiles an llm step runs on.

A step names an ordered list of profiles (``profiles``), or ``daisugi job
run --profile NAME --fallback-profiles A,B`` names one for every step that
names neither a model nor profiles. The first profile that can take the
step answers it. A profile is passed over, with the reason in the step's
``tries``, when:

- it is not in config.yaml's ``agent_profiles`` (or its key is not set);
- its wire cannot run a job step (``opencode``);
- the step's inputs come from captured sessions and the profile is not a
  local model (a CLI wire never is);
- the step asks for the ``search`` tool and the wire is not claude-code.

A call that fails (an error, a timeout, a CLI that exits non-zero) moves on
to the next profile. An answer that does not fit the schema does not: it is
asked again once on the same profile, as before, and then the step fails.

Wires:

- claude-code: ``claude -p --model=<model>`` (haiku when the profile names
  none), the prompt on stdin under a ``[user]`` line, as the configured
  claude-code client sends it. ``search`` allows Claude Code's web search.
- agy: Antigravity CLI over its stream-json wire in a private empty
  folder, hooks off and every permission denied; any tool event fails the
  call closed.
- anthropic, openai: one HTTP call with the profile's base URL and key.
"""

from __future__ import annotations

import asyncio
import json
import os
import shutil
import signal
import subprocess
import tempfile
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any

# The wire that gives a step the search tool.
SEARCH_WIRE = "claude-code"
# A wire with no job-step call.
NO_JOB_WIRES = ("opencode",)
# What agy may do on a job step: nothing but answer.
AGY_SETTINGS = '{"disableAllHooks":true,"permissions":{"deny":["*"]}}'
AGY_MAX_LINE = 16 << 20
# The model a claude-code profile that names none runs on.
CLAUDE_DEFAULT_MODEL = "haiku"

Call = Callable[[str, list[str]], str]


@dataclass
class Target:
    """A profile ready to take a step: its wire and model, whether its
    requests stay on this machine, and its call (prompt, tools) -> text."""

    name: str
    wire: str
    model: str
    local: bool
    call: Call


Resolver = Callable[[str], "tuple[Target | None, str]"]


def pass_over(target: Target, *, captured: bool, tools: list[str]) -> str | None:
    """Why a resolved profile cannot take this step, or None."""
    if captured and not target.local:
        return f"the inputs come from captured sessions and profile {target.name} is not local"
    if tools and target.wire != SEARCH_WIRE:
        return (
            f"the search tool needs the claude-code wire; profile {target.name} uses {target.wire}"
        )
    return None


def profile_list(names: list[str]) -> str | None:
    """Why a list of profile names is not one, or None."""
    from opendaisugi.agent_profiles import valid_name

    seen: set[str] = set()
    for n in names:
        if not valid_name(n):
            return f"profile name {n!r} is not valid (use 1 to 64 of A-Z a-z 0-9 . _ -)"
        if n in seen:
            return f"profile {n} is named twice"
        seen.add(n)
    return None


def configured_resolver(data_dir: Path, env: Mapping[str, str] | None = None) -> Resolver:
    """The resolver for a run: config.yaml's agent profiles in ``data_dir``,
    each key read once from ``env``."""
    from opendaisugi.agent_profiles import resolve
    from opendaisugi.config import _read_raw

    env = os.environ if env is None else env
    try:
        raw = _read_raw(Path(data_dir) / "config.yaml")
    except (OSError, ValueError):
        raw = {}
    table = resolve(raw.get("agent_profiles") if isinstance(raw, dict) else None, env)

    def resolver(name: str) -> tuple[Target | None, str]:
        profile, why = table.lookup(name)
        if profile is None:
            return None, why or f"no agent profile named '{name}'"
        return _target(name, profile, Path(data_dir), env), ""

    return resolver


def _target(name: str, p: Any, data_dir: Path, env: Mapping[str, str]) -> Target | None:
    from opendaisugi.llm_client import qualify_model, resolve_timeout

    model = p.model or ""
    timeout = float(p.timeout_s) if p.timeout_s is not None else resolve_timeout(None, env)
    if p.wire in NO_JOB_WIRES:

        def refuse(prompt: str, tools: list[str]) -> str:
            raise RuntimeError(f"the {p.wire} wire does not run job steps")

        return Target(name, p.wire, model, False, refuse)
    if p.wire == "claude-code":
        model = model or CLAUDE_DEFAULT_MODEL
        return Target(name, p.wire, model, False, lambda pr, t: claude_call(model, pr, t, timeout))
    if p.wire == "agy":
        return Target(name, p.wire, model, False, lambda pr, t: agy_call(model, pr, timeout, env))
    from opendaisugi.model_locality import wire_is_local

    wire_model = qualify_model(p.wire, model)
    local = wire_is_local(wire_model, base_url=p.base_url, data_dir=data_dir, env=env)

    def http(prompt: str, tools: list[str]) -> str:
        from opendaisugi.llm_client import complete

        reply = complete(
            wire_model,
            [{"role": "user", "content": prompt}],
            max_tokens=p.max_tokens,
            base_url=p.base_url,
            api_key=p.key,
            timeout=timeout,
            env=env,
        )
        return reply.text

    return Target(name, p.wire, model, local, http)


def claude_call(model: str, prompt: str, tools: list[str], timeout: float) -> str:
    """``claude -p --model=<model>``, as the claude-code client sends a
    plain call; with ``search``, Claude Code's web search allowed."""
    from opendaisugi.claude_code_llm import call_claude_p_async
    from opendaisugi.job.run import SEARCH_CLAUDE_ARGS

    return asyncio.run(
        call_claude_p_async(
            f"[user]\n{prompt}",
            timeout_s=timeout,
            model=model,
            extra_args=SEARCH_CLAUDE_ARGS if tools else (),
        )
    )


def agy_call(model: str, prompt: str, timeout: float, env: Mapping[str, str]) -> str:
    """One answer from Antigravity CLI over stream-json, in a private
    empty folder with hooks off and every permission denied."""
    from opendaisugi.claude_code_llm import _skip_env

    binary = shutil.which("agy", path=env.get("PATH"))
    if binary is None:
        raise RuntimeError("agy is not on PATH")
    args = [
        binary,
        "--mode",
        "plan",
        "--disable-slash-commands",
        f"--settings={AGY_SETTINGS}",
        "--input-format",
        "stream-json",
        "--output-format",
        "stream-json",
    ]
    if model:
        args.append(f"--model={model}")
    line = json.dumps({"event": "user", "message": {"role": "user", "content": prompt}})
    with tempfile.TemporaryDirectory(prefix="daisugi-job-agy-") as cwd:
        proc = subprocess.Popen(
            args,
            cwd=cwd,
            env=_skip_env(env),
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            start_new_session=True,
        )
        try:
            out, err = proc.communicate((line + "\n").encode("utf-8"), timeout=timeout)
        except subprocess.TimeoutExpired:
            os.killpg(proc.pid, signal.SIGKILL)
            proc.communicate()
            raise TimeoutError(f"agy took longer than {timeout:g} s") from None
    text, why = read_agy_stream(out.decode("utf-8", "replace"))
    if why is not None:
        tail = err.decode("utf-8", "replace").strip()[-400:]
        raise RuntimeError(f"agy failed: {why}" + (f" ({tail})" if tail else ""))
    return text


def read_agy_stream(out: str) -> tuple[str, str | None]:
    """The answer in agy's stream-json output, or why there is none."""
    for raw in out.split("\n"):
        if len(raw.encode("utf-8")) > AGY_MAX_LINE:
            return "", f"agy output line exceeded {AGY_MAX_LINE} bytes"
        line = raw.strip()
        if not line:
            continue
        try:
            ev = json.loads(line)
        except ValueError:
            return "", "agy stream-json gave invalid JSON"
        if not isinstance(ev, dict):
            return "", "agy stream-json gave invalid JSON"
        kind = ev.get("event")
        if kind is None:
            kind = ""
        if not isinstance(kind, str):
            # The binary reads the event as text; anything else does not parse.
            return "", "agy stream-json gave invalid JSON"
        if kind == "error":
            err = ev.get("error")
            raw = "" if err is None else json.dumps(err, ensure_ascii=False, separators=(",", ":"))
            return "", f"agy stream error: {raw}"
        if kind in ("tool_call", "tool_use", "tool_result", "action", "denied_action"):
            return "", f"agy emitted disallowed event {json.dumps(kind)}"
        if kind == "step_update":
            raw_type = str(ev.get("step_type") or "")
            # agy 1.1 nests a step's type and tool under step_update.
            nested = ev.get("step_update")
            if nested is not None and not (
                isinstance(nested, dict)
                and all(isinstance(nested.get(k, ""), str) for k in ("step_type", "tool_name"))
            ):
                return "", "agy stream-json gave invalid JSON"
            if isinstance(nested, dict):
                if nested.get("tool_name"):
                    return "", f"agy emitted a step with tool {json.dumps(nested['tool_name'])}"
                if nested.get("step_type"):
                    raw_type = nested["step_type"]
            st = raw_type.lower()
            if "tool" in st or "command" in st or "action" in st:
                return "", f"agy emitted disallowed step_type {json.dumps(raw_type)}"
            continue
        if kind in ("user", "assistant"):
            # The prompt echoed back, and the reply's text: read as nothing.
            continue
        if kind != "result":
            # Only the kinds above are known to carry no action. A new kind
            # may be a new tool event, so it fails the call closed.
            return "", f"agy emitted unknown event {json.dumps(kind)}"
        if kind == "result":
            res = ev.get("result")
            if not isinstance(res, dict):
                return "", "agy stream-json result event held no result"
            if res.get("denied_actions"):
                return "", "agy attempted a disabled built-in tool"
            if res.get("finished_reason"):
                return "", f"agy ended early ({res['finished_reason']})"
            if res.get("status") != "SUCCESS":
                return "", f"agy reported {res.get('status') or ''}: {res.get('error') or ''}"
            return str(res.get("response") or "").strip(), None
    return "", "agy exited before returning a result"
