"""Context parameters: the run's own context values in its paths, named.

"Write today's report" is the same job in every venture, but each lead's
run writes under its own workspace, with its own name and the day's date
in the file name. Envelope paths are absolute, so the intersection tend
makes over two leads' runs keeps no path at all. Before that intersection,
a local tend replaces each run's own recorded context values in its paths
with named parameters: ``{workspace}/reports/{lead}-night-{date}.md``.
(Kitayama's context-parameters plan, step 2.)

Only exact values the run itself recorded are lifted, and nothing is
guessed from what a path looks like:

- a path value (workspace, lead_memory_dir, home) only where it matches
  whole path segments, the longest value first, so ``{workspace}`` wins
  over ``{home}``;
- a label (lead, venture) or the run's date only inside a path, and only
  where it is a whole part of a segment: bounded by ``/``, ``-``, ``_`` or
  ``.``, or the ends; the rest of the name is left alone;
- ``{date}`` only for the run's own date.

The context is recorded once per captured session, at capture, beside the
capture as ``<session>.context.json``; a converted trace carries it, with
the run's date, in its journal body. It holds paths and a label, so it
stays in the local journal: the public view and every export see only the
lifted names.

Binding the parameters at run time is step 3 and is not built: a pathway
whose body holds a context parameter is not reused (``NEEDS_BINDING``).
"""

from __future__ import annotations

import json
import os
import re
from datetime import datetime
from pathlib import Path
from typing import Any

# The pane label coppice gives a lead's pane, from the pane's env.
LEAD_ENV = "COPPICE_PANE_LABEL"
CONTEXT_SUFFIX = ".context.json"
PATH_KEYS = ("workspace", "lead_memory_dir", "home")
LABEL_KEYS = ("lead", "venture")
NEEDS_BINDING = "context parameters need binding (step 3)"

PLACEHOLDER_RE = re.compile(r"\{(?:workspace|lead_memory_dir|home|lead|venture|date)\}")
_LABEL_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{2,63}")
_DATE_RE = re.compile(r"\d{4}-\d{2}-\d{2}")
# Characters a path is made of. A value matches only where the text around
# it is not one of these (or is a separator, for a part of a name).
_PATH_CHARS = frozenset("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-~+@%/")
_PART_SEPARATORS = frozenset("/-_.")


def _label(value: Any) -> str | None:
    """A label usable as a name part: 3 to 64 plain characters."""
    if isinstance(value, str) and _LABEL_RE.fullmatch(value):
        return value
    return None


def session_context(payload: dict[str, Any], env: dict[str, str] | None = None) -> dict[str, str]:
    """The context of the session a hook payload belongs to: workspace (the
    cwd, resolved), lead (the coppice pane label from the pane's env),
    venture (the first folder under ~/code in the workspace),
    lead_memory_dir (the session's own ~/.claude/projects/<name>) and home
    (from the password database, never $HOME). A value that cannot be had
    is left out."""
    from opendaisugi.userhome import user_home

    env = dict(os.environ) if env is None else env
    out: dict[str, str] = {}
    home = user_home()
    if home is not None and home != "/":
        out["home"] = home
    cwd = payload.get("cwd")
    if isinstance(cwd, str) and os.path.isabs(cwd):
        try:
            out["workspace"] = os.path.realpath(cwd)
        except (OSError, ValueError):
            pass
    lead = _label(env.get(LEAD_ENV))
    if lead is not None:
        out["lead"] = lead
    if home is not None and "workspace" in out:
        code = home.rstrip("/") + "/code/"
        ws = out["workspace"]
        if ws.startswith(code):
            first = ws[len(code) :].split("/", 1)[0]
            if first not in ("", ".", ".."):
                out["venture"] = first
    transcript = payload.get("transcript_path")
    if home is not None and isinstance(transcript, str) and os.path.isabs(transcript):
        projects = home.rstrip("/") + "/.claude/projects/"
        folder = os.path.dirname(os.path.normpath(transcript))
        name = folder[len(projects) :] if folder.startswith(projects) else ""
        if name and "/" not in name and name not in (".", ".."):
            out["lead_memory_dir"] = folder
    return out


def record_context_once(root: Path, session_id: str, payload: dict[str, Any]) -> None:
    """Write the session's context beside its capture, once: a session
    that has one keeps it. Never raises; a capture goes on without it."""
    path = root / f"{session_id}{CONTEXT_SUFFIX}"
    if path.exists():
        return
    try:
        ctx = session_context(payload)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    except (OSError, ValueError):
        return
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(json.dumps(ctx, sort_keys=True) + "\n")


def read_context(capture: Path) -> dict[str, str] | None:
    """The context recorded beside a capture, or None. Only string values
    are kept."""
    path = capture.with_name(capture.stem + CONTEXT_SUFFIX)
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if not isinstance(raw, dict):
        return None
    return {k: v for k, v in raw.items() if isinstance(k, str) and isinstance(v, str)}


def run_date(records: list[dict[str, Any]]) -> str | None:
    """The run's own date: the local date of its first call."""
    for r in records:
        at = r.get("captured_at")
        if isinstance(at, (int, float)) and not isinstance(at, bool):
            try:
                return datetime.fromtimestamp(at).strftime("%Y-%m-%d")
            except (OverflowError, OSError, ValueError):
                return None
    return None


# Lifting.


def _values(context: dict[str, Any]) -> tuple[list[tuple[str, str]], list[tuple[str, str]]]:
    """The path values and the name-part values to lift, longest first."""
    paths = []
    for k in PATH_KEYS:
        v = context.get(k)
        if isinstance(v, str) and v.startswith("/") and v.rstrip("/") and "{" not in v:
            paths.append((k, v.rstrip("/")))
    parts = []
    for k in LABEL_KEYS:
        v = _label(context.get(k))
        if v is not None:
            parts.append((k, v))
    d = context.get("date")
    if isinstance(d, str) and _DATE_RE.fullmatch(d):
        parts.append(("date", d))
    key = lambda kv: (-len(kv[1]), kv[0])  # noqa: E731
    return sorted(paths, key=key), sorted(parts, key=key)


def _lift_paths(text: str, paths: list[tuple[str, str]]) -> str:
    for name, value in paths:
        out = []
        i = 0
        while True:
            j = text.find(value, i)
            if j < 0:
                out.append(text[i:])
                break
            end = j + len(value)
            before_ok = j == 0 or text[j - 1] not in _PATH_CHARS
            after_ok = end == len(text) or text[end] == "/" or text[end] not in _PATH_CHARS
            if before_ok and after_ok:
                out.append(text[i:j] + "{" + name + "}")
            else:
                out.append(text[i:end])
            i = end
        text = "".join(out)
    return text


def _lift_parts(text: str, parts: list[tuple[str, str]]) -> str:
    """Lift name-part values inside path tokens only. A path token is a run
    of path characters that holds a ``/`` or follows a path parameter."""
    if not parts:
        return text
    out = []
    i = 0
    n = len(text)
    while i < n:
        m = PLACEHOLDER_RE.match(text, i)
        if m:
            out.append(m.group(0))
            i = m.end()
            continue
        if text[i] not in _PATH_CHARS:
            out.append(text[i])
            i += 1
            continue
        j = i
        while j < n and text[j] in _PATH_CHARS:
            j += 1
        token = text[i:j]
        after_path = bool(out) and any(out[-1] == "{" + k + "}" for k in PATH_KEYS)
        if "/" in token or after_path:
            token = _lift_token(token, parts)
        out.append(token)
        i = j
    return "".join(out)


def _lift_token(token: str, parts: list[tuple[str, str]]) -> str:
    for name, value in parts:
        pieces = []
        i = 0
        while True:
            j = token.find(value, i)
            if j < 0:
                pieces.append(token[i:])
                break
            end = j + len(value)
            before_ok = j == 0 or token[j - 1] in _PART_SEPARATORS
            after_ok = end == len(token) or token[end] in _PART_SEPARATORS
            if before_ok and after_ok:
                pieces.append(token[i:j] + "\x00" + name + "\x01")
            else:
                pieces.append(token[i:end])
            i = end
        token = "".join(pieces)
    return token.replace("\x00", "{").replace("\x01", "}")


def lift_text(text: str, context: dict[str, Any]) -> str:
    """``text`` with the run's own context values named (see the module)."""
    paths, parts = _values(context)
    if not paths and not parts:
        return text
    return _lift_parts(_lift_paths(text, paths), parts)


# The fields lifting touches: paths and commands. Everything else (ids,
# the result, an origin mark) is left as it is.
_ENVELOPE_LISTS = ("file_read", "file_write")
_STEP_FIELDS = ("command", "path")


def lift_record(record, context: dict[str, Any] | None = None):
    """A copy of a journal TraceRecord whose envelope paths and plan paths
    and commands carry context parameters; the record itself when it has
    no context."""
    import dataclasses

    ctx = context if context is not None else getattr(record, "context", None)
    if not ctx:
        return record
    perms = record.envelope.permissions
    lifted_perms = perms.model_copy(
        update={f: [lift_text(v, ctx) for v in getattr(perms, f)] for f in _ENVELOPE_LISTS},
        deep=True,
    )
    env = record.envelope.model_copy(update={"permissions": lifted_perms}, deep=True)
    plan = record.plan.model_copy(deep=True)
    for step in plan.steps:
        for f in _STEP_FIELDS:
            v = getattr(step, f, None)
            if isinstance(v, str):
                setattr(step, f, lift_text(v, ctx))
    return dataclasses.replace(record, envelope=env, plan=plan)


def needs_binding(pathway) -> bool:
    """Whether a pathway's body holds a context parameter, which only step
    3's binding can fill. Such a body is never run as it is."""
    text = pathway.plan_template.model_dump_json() + pathway.envelope.model_dump_json()
    return PLACEHOLDER_RE.search(text) is not None


# Binding (step 3).


def claude_project_dir(home: str, workspace: str) -> str:
    """The Claude Code memory folder of a workspace: ~/.claude/projects/
    and the workspace path with every character but a letter, a digit or
    ``-`` made ``-``, as Claude Code names it."""
    return home.rstrip("/") + "/.claude/projects/" + re.sub(r"[^A-Za-z0-9-]", "-", workspace)


def _environ(entries: Any) -> dict[str, str]:
    out: dict[str, str] = {}
    for e in entries if isinstance(entries, list) else []:
        if isinstance(e, str) and "=" in e:
            k, v = e.split("=", 1)
            out[k] = v
    return out


def caller_context(caller=None, env: dict[str, str] | None = None, cwd: str | None = None) -> dict:
    """The context a caller binds a lifted pathway with, never from its
    request. A fenced caller (the resident service's header caller): the
    workspace coppice's header names, when its plan file names the same, and
    the pane label in the plan file's environ. An unfenced caller (a process
    of its own): its cwd, resolved, and COPPICE_PANE_LABEL. Both: the home
    from the password database, the venture and memory folder of that
    workspace, and today's date. A value that cannot be had is left out."""
    from opendaisugi.userhome import user_home

    out: dict[str, str] = {"date": datetime.now().strftime("%Y-%m-%d")}
    home = user_home()
    if home is not None and home != "/":
        out["home"] = home
    workspace: str | None = None
    if caller is not None:
        plan = getattr(caller, "plan", None) or {}
        ws = getattr(caller, "workspace", None)
        if (
            isinstance(ws, str)
            and ws.startswith("/")
            and os.path.normpath(ws) == ws
            and plan.get("workspace") == ws
        ):
            workspace = ws
        lead = _label(_environ(plan.get("environ")).get(LEAD_ENV))
    else:
        env = dict(os.environ) if env is None else env
        try:
            where = os.getcwd() if cwd is None else cwd
            workspace = os.path.realpath(where) if os.path.isabs(where) else None
        except OSError:
            workspace = None
        lead = _label(env.get(LEAD_ENV))
    if workspace is not None:
        out["workspace"] = workspace
    if lead is not None:
        out["lead"] = lead
    if home is not None and workspace is not None:
        code = home.rstrip("/") + "/code/"
        if workspace.startswith(code):
            first = workspace[len(code) :].split("/", 1)[0]
            if first not in ("", ".", ".."):
                out["venture"] = first
        out["lead_memory_dir"] = claude_project_dir(home, workspace)
    return out


def _bindable(name: str, value: Any) -> bool:
    if not isinstance(value, str) or not value or "{" in value or "}" in value:
        return False
    if name in PATH_KEYS:
        return value.startswith("/") and os.path.normpath(value) == value
    if name == "date":
        return _DATE_RE.fullmatch(value) is not None
    return _label(value) is not None


class _Unbound(Exception):
    pass


def _bind_value(v: Any, context: dict[str, Any]) -> Any:
    if isinstance(v, str):

        def _one(m: re.Match) -> str:
            name = m.group(0)[1:-1]
            value = context.get(name)
            if not _bindable(name, value):
                raise _Unbound(name)
            return value

        return PLACEHOLDER_RE.sub(_one, v)
    if isinstance(v, list):
        return [_bind_value(x, context) for x in v]
    if isinstance(v, dict):
        return {k: _bind_value(x, context) for k, x in v.items()}
    return v


def bind_pathway(pathway, context: dict[str, Any]):
    """A copy of a lifted pathway with every context parameter bound from
    ``context``, or None when one cannot be bound (no reuse: the caller
    plans fresh). Every other field, the fenced_only mark among them, is
    kept. The caller verifies the bound plan against its own envelope."""
    data = pathway.model_dump(mode="json")
    try:
        for key in ("plan_template", "envelope", "parameters"):
            data[key] = _bind_value(data.get(key), context)
    except _Unbound:
        return None
    bound = type(pathway).model_validate(data)
    if needs_binding(bound):
        return None
    return bound
