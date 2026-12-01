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
  folder, every action of its own tools denied; any tool event fails the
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
# The binary's pando.AgyLockedSettings, pinned by
# clients/fixtures/agy_stream/argv.json: each action of agy's own tools is
# denied, in the documented action(target) form (agy ignores a rule it
# cannot parse, so a bare "*" is not a seal), and no other key (agy exits
# on a setting it does not know).
AGY_SETTINGS = (
    '{"permissions":{"deny":["read_file(*)","write_file(*)","read_url(*)",'
    '"execute_url(*)","download_url(*)","command(*)","mcp(*)"]}}'
)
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


def agy_args(model: str) -> list[str]:
    """The argv after the binary, as the binary's pando.AgyArgs gives it."""
    args = [
        "--disable-slash-commands",
        f"--settings={AGY_SETTINGS}",
        "--input-format",
        "stream-json",
        "--output-format",
        "stream-json",
    ]
    if model:
        args.append(f"--model={model}")
    return args


def agy_call(model: str, prompt: str, timeout: float, env: Mapping[str, str]) -> str:
    """One answer from Antigravity CLI over stream-json, in a private
    empty folder with every action of its own tools denied."""
    from opendaisugi.claude_code_llm import _skip_env

    if AGY_HELD:
        raise RuntimeError(AGY_HELD_REASON)
    binary = shutil.which("agy", path=env.get("PATH"))
    if binary is None:
        raise RuntimeError("agy is not on PATH")
    args = [binary, *agy_args(model)]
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
    # agy opens its stream with one init line, which names the permission
    # mode. A result with no good init before it came from a turn whose mode
    # nobody saw, so it is refused (the binary's pando.AgyStream).
    opened = False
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
        kind, refusal = check_agy_event(ev)
        if kind is None:
            return "", "agy stream-json gave invalid JSON"
        if refusal:
            return "", f"agy emitted {refusal}"
        opened = opened or kind == "init"
        if kind == "result" and not opened:
            return "", "agy emitted a result with no init before it"
        if kind == "error":
            err = ev.get("error")
            raw = "" if err is None else json.dumps(err, ensure_ascii=False, separators=(",", ":"))
            return "", f"agy stream error: {raw}"
        if kind == "result":
            res = ev.get("result")
            if res is None:
                return "", "agy stream-json result event held no result"
            if (
                not isinstance(res, dict)
                or not all(
                    res.get(k) is None or isinstance(res.get(k), str)
                    for k in ("status", "response", "error", "finished_reason")
                )
                or not (
                    res.get("denied_actions") is None or isinstance(res["denied_actions"], list)
                )
            ):
                # The binary reads these as text; anything else does not parse.
                return "", "agy stream-json gave invalid JSON"
            if res.get("denied_actions"):
                return "", "agy attempted a disabled built-in tool"
            if res.get("finished_reason"):
                return "", f"agy ended early ({res['finished_reason']})"
            if res.get("status") != "SUCCESS":
                return "", f"agy reported {res.get('status') or ''}: {res.get('error') or ''}"
            return str(res.get("response") or "").strip(), None
    return "", "agy exited before returning a result"


# The one policy every agy stream reader applies to a line: this port, and
# the binary's pando and sprig readers (pando.AgyEventCheck). The shared
# table clients/fixtures/agy_stream/cases.json pins all three. Only kinds
# known to carry no action pass; a new kind may be a new tool event, so it
# fails closed. A tool block anywhere in a passing line fails it too.
# agy is switched off in every caller, as the binary's pando.AgyHeld: no
# deny rule is documented to cover the tools it offers that act outward. No
# setting or variable turns it on.
AGY_HELD = True
AGY_HELD_REASON = "agy is switched off: no recorded turn proves that agy denies its outward tools"

# The one mode a turn may run in (the binary's pando.AgyPermissionMode).
AGY_PERMISSION_MODE = "request-review"
AGY_QUIET_KINDS = frozenset({"init", "user", "assistant"})
# The step types a turn with no tool shows (recorded from agy 1.5.30). Any
# other fails closed: a step of one of agy's tools need not say "tool".
AGY_QUIET_STEP_TYPES = frozenset({"", "user_input", "agent_response"})
AGY_TOOL_EVENT_KINDS = frozenset(
    {"tool_call", "tool_use", "tool_result", "action", "denied_action"}
)
AGY_TOOL_KEYS = frozenset(
    {"tool_use", "tool_call", "tool_calls", "tool_result", "tool_name", "function_call"}
)
AGY_TOOL_TYPES = frozenset(
    {"tool_use", "tool_call", "tool_result", "function_call", "server_tool_use"}
)


def _text_or_none(v: object) -> bool:
    return v is None or isinstance(v, str)


def agy_step_type_is_action(step_type: str) -> bool:
    s = step_type.lower()
    return "tool" in s or "command" in s or "action" in s


def _holds_tool_block(v: object) -> bool:
    if isinstance(v, dict):
        for k, child in v.items():
            if k in AGY_TOOL_KEYS:
                return True
            if k == "type" and isinstance(child, str) and child in AGY_TOOL_TYPES:
                return True
            if _holds_tool_block(child):
                return True
    elif isinstance(v, list):
        return any(_holds_tool_block(child) for child in v)
    return False


def check_agy_event(ev: object) -> tuple[str | None, str]:
    """A line's kind, and a refusal that follows "agy emitted " when the
    line must fail the turn. The kind is None when the line is not of the
    shape the binary parses (it reads as invalid JSON)."""
    if not isinstance(ev, dict):
        return None, ""
    kind, flat = ev.get("event"), ev.get("step_type")
    nested = ev.get("step_update")
    if not (_text_or_none(kind) and _text_or_none(flat)):
        return None, ""
    if nested is not None and not (
        isinstance(nested, dict)
        and _text_or_none(nested.get("step_type"))
        and _text_or_none(nested.get("tool_name"))
    ):
        return None, ""
    kind = kind or ""
    init = ev.get("init")
    if init is not None and not (
        isinstance(init, dict) and _text_or_none(init.get("permission_mode"))
    ):
        return None, ""
    if kind in ("result", "error"):
        return kind, ""
    if kind in AGY_TOOL_EVENT_KINDS:
        return kind, f"disallowed event {json.dumps(kind)}"
    if kind == "step_update":
        nested = nested or {}
        if nested.get("tool_name"):
            return kind, f"a step with tool {json.dumps(nested['tool_name'])}"
        # The flat type and the nested one are both read; neither hides the other.
        types = (flat or "", nested.get("step_type") or "")
        for st in types:
            if agy_step_type_is_action(st):
                return kind, f"disallowed step_type {json.dumps(st)}"
        for st in types:
            if st not in AGY_QUIET_STEP_TYPES:
                return kind, f"unknown step_type {json.dumps(st)}"
    elif kind == "init":
        # The turn must run in the mode that asks before any tool: in a mode
        # that does not ask, a tool the deny rules do not name could run.
        mode = (init or {}).get("permission_mode") or ""
        if mode != AGY_PERMISSION_MODE:
            return kind, f"a turn in permission mode {json.dumps(mode)}"
    elif kind not in AGY_QUIET_KINDS:
        return kind, f"unknown event {json.dumps(kind)}"
    if _holds_tool_block(ev):
        return kind, f"a tool block in a {json.dumps(kind)} event"
    return kind, ""
