"""The resident MCP service's tool behaviour for a fenced pane (the oracle).

A fenced pane cannot run ``daisugi mcp serve``: the server opens the stores
in the data folder, which the fence keeps shut. The resident service runs
outside every fence and serves the pane through coppice, which writes one
header line per connection naming the pane, its plan file and its
workspace from its own record (the interface of 15 Nov 2026, with five
security conditions).

The transport (the socket, the header read, the in-pane relay) is the Go
binary's: ``daisugi mcp serve --resident``. Applying a fence is Go and Rust
only. What a header caller's tools do is here as well as in Go, so the
behaviour has an oracle:

- run_plan verifies as today; each step then runs in a child,
  ``daisugi fence --plan-from <plan file> -- daisugi mcp fenced-step``, with
  the pane's workspace as cwd. The supervisor, its approval and the journal
  stay in the service. A pane runs one run_plan at a time. The trace
  carries ``origin = {"fenced": True, "pane": <id>}``, which taints any
  pathway distilled from it (``CompiledPathway.fenced_only``).
- spawn is refused: it reads a file as the service, outside the fence.
- verify_completed_step does not look at a path the pane's fence does not
  let it read.
"""

from __future__ import annotations

import json
import os
import stat
import subprocess
import threading
import unicodedata
from dataclasses import dataclass, field
from typing import Any, Callable

from opendaisugi.executor import ExecutorResult
from opendaisugi.fence import covers

HEADER_VERSION = 1
PLAN_FILE_VERSION = 1
MAX_PLAN_FILE = 4 << 20

ONE_RUN_REASON = "a run_plan for this pane is already running; a pane runs one run_plan at a time"
SPAWN_REFUSAL = (
    "spawn reads a file as the service, outside the pane's fence, "
    "so it is not served to a fenced pane"
)

_PLAN_KEYS = {"v", "input", "plan", "argv", "environ", "workspace", "sandbox"}
_HEADER_KEYS = {"v", "pane", "plan", "workspace"}
_READ_MODES = {"ro", "rw", "sock", "rw+unix"}


class HeaderError(ValueError):
    """A connection whose header or plan file the service does not take."""


def read_plan_file(path: str) -> dict[str, Any]:
    """Read and check a pane's plan file, as fence.ReadPlanFile does: only a
    0600 regular file of this uid (no symlink followed), version 1, with no
    unknown key, a workspace and no refusals."""
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC)
    except OSError as exc:
        if exc.errno == 40:  # ELOOP: a symlink
            raise HeaderError(f"the plan file {path} is not a regular file") from None
        try:
            st = os.lstat(path)
        except OSError:
            raise HeaderError(f"the plan file: {exc}") from None
        if stat.S_ISREG(st.st_mode) and stat.S_IMODE(st.st_mode) != 0o600:
            raise HeaderError(
                f"the plan file {path} has mode {stat.S_IMODE(st.st_mode):04o}, not 0600"
            ) from None
        raise HeaderError(f"the plan file: {exc}") from None
    with os.fdopen(fd, "rb") as f:
        st = os.fstat(f.fileno())
        if not stat.S_ISREG(st.st_mode):
            raise HeaderError(f"the plan file {path} is not a regular file")
        if stat.S_IMODE(st.st_mode) != 0o600:
            raise HeaderError(
                f"the plan file {path} has mode {stat.S_IMODE(st.st_mode):04o}, not 0600"
            )
        if st.st_uid != os.getuid():
            raise HeaderError(f"the plan file {path} is not owned by this user")
        body = f.read(MAX_PLAN_FILE + 1)
    if len(body) > MAX_PLAN_FILE:
        raise HeaderError(f"the plan file {path} is larger than {MAX_PLAN_FILE} bytes")
    try:
        pf = json.loads(body)
    except ValueError as exc:
        raise HeaderError(f"the file {path} is not a plan file: {exc}") from None
    if not isinstance(pf, dict) or set(pf) - _PLAN_KEYS:
        raise HeaderError(f"the file {path} is not a plan file")
    if pf.get("v") != PLAN_FILE_VERSION:
        raise HeaderError(
            f"the plan file {path} is version {pf.get('v')}; "
            f"this service reads version {PLAN_FILE_VERSION}"
        )
    if not pf.get("workspace"):
        raise HeaderError(f"the plan file {path} names no workspace")
    refusals = (pf.get("plan") or {}).get("refusals") or []
    if refusals:
        raise HeaderError(f"the plan in {path} has refusals: {refusals}")
    return pf


def _clean_abs(p: object) -> bool:
    return isinstance(p, str) and p.startswith("/") and os.path.normpath(p) == p


@dataclass(frozen=True)
class PaneCaller:
    """A connection's caller as coppice's header names it."""

    pane: str
    plan_path: str
    workspace: str
    plan: dict[str, Any] = field(repr=False)

    def origin(self) -> dict[str, Any]:
        return {"fenced": True, "pane": self.pane}

    def grants_read(self, path: str) -> bool:
        """Whether the pane's fence lets it read ``path``: a reading rule
        covers the path, its symlinks followed as far as they exist."""
        if not path.startswith("/"):
            return False
        real = os.path.realpath(path)
        for rule in (self.plan.get("plan") or {}).get("rules") or []:
            if rule.get("mode") in _READ_MODES and covers(rule.get("path", ""), real):
                return True
        return False


def parse_header(line: bytes | str) -> PaneCaller:
    """Read coppice's header line and the plan file it names."""
    try:
        h = json.loads(line)
    except ValueError as exc:
        raise HeaderError(f"the first line is not a header: {exc}") from None
    if not isinstance(h, dict) or set(h) - _HEADER_KEYS:
        raise HeaderError("the first line is not a header")
    if h.get("v") != HEADER_VERSION:
        raise HeaderError(
            f"a header of version {h.get('v')}; this service reads version {HEADER_VERSION}"
        )
    pane = h.get("pane")
    if (
        not isinstance(pane, str)
        or not pane
        or len(pane) > 256
        or any(unicodedata.category(ch) == "Cc" for ch in pane)
    ):
        raise HeaderError("the header names no plain pane id")
    for what in ("plan", "workspace"):
        if not _clean_abs(h.get(what)):
            raise HeaderError(f"the header's {what} is not an absolute clean path")
    pf = read_plan_file(h["plan"])
    return PaneCaller(pane=pane, plan_path=h["plan"], workspace=h["workspace"], plan=pf)


def fenced_argv(daisugi: str, plan_path: str) -> list[str]:
    """The child that runs one step of a fenced pane's run_plan."""
    return [daisugi, "fence", "--plan-from", plan_path, "--", daisugi, "mcp", "fenced-step"]


class PaneRuns:
    """The runs in progress, by pane: one at a time per pane."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._running: set[str] = set()

    def start(self, pane: str) -> bool:
        with self._lock:
            if pane in self._running:
                return False
            self._running.add(pane)
            return True

    def end(self, pane: str) -> None:
        with self._lock:
            self._running.discard(pane)


# How long past a step's own timeout the service waits for its child.
FENCED_GRACE_S = 15

Runner = Callable[[list[str], str, bytes, float, int], bytes]


def default_runner(
    argv: list[str], cwd: str, stdin: bytes, timeout_s: float, max_out: int
) -> bytes:
    """Run the fenced child and return its stdout. The kernel half of the
    fence is the Go binary's, so ``argv`` names it."""
    try:
        done = subprocess.run(
            argv, cwd=cwd, input=stdin, capture_output=True, timeout=timeout_s, check=False
        )
    except subprocess.TimeoutExpired:
        raise RuntimeError("it did not end in time") from None
    if done.returncode != 0:
        msg = done.stderr.decode(errors="replace").strip().splitlines()
        raise RuntimeError(f"exit status {done.returncode}: {msg[0] if msg else ''}")
    if len(done.stdout) > 2 * max_out + (1 << 20):
        raise RuntimeError("its answer is larger than the step's output allows")
    return done.stdout


_RESULT_KEYS = {
    "rc",
    "stdout",
    "duration_ms",
    "timed_out",
    "model",
    "tokens",
    "cost_usd",
    "reversibility",
    "reversal",
    "error",
}


def decode_step_result(body: bytes) -> ExecutorResult:
    """The fenced child's answer. It ran under the pane's fence, so it is
    data, checked for shape and nothing more."""
    from opendaisugi.models import ReversalHandle

    try:
        r = json.loads(body)
    except ValueError as exc:
        raise RuntimeError(f"the fenced step's answer does not read: {exc}") from None
    if not isinstance(r, dict) or set(r) - _RESULT_KEYS:
        raise RuntimeError("the fenced step's answer does not read")
    if r.get("error") is not None:
        raise RuntimeError(str(r["error"]))
    for k in ("rc", "stdout", "duration_ms", "timed_out"):
        if r.get(k) is None:
            raise RuntimeError("the fenced step's answer lacks a field")
    rev = r.get("reversal")
    return ExecutorResult(
        rc=int(r["rc"]),
        stdout=str(r["stdout"]),
        duration_ms=float(r["duration_ms"]),
        timed_out=bool(r["timed_out"]),
        model=r.get("model"),
        tokens=r.get("tokens"),
        cost_usd=r.get("cost_usd"),
        reversibility=r.get("reversibility"),
        reversal=ReversalHandle(**rev) if isinstance(rev, dict) else None,
    )


class FencedExecutor:
    """Runs one step kind of a fenced pane's run_plan in a child under the
    pane's fence. Only the step's effect is fenced: the supervisor, its
    verification and approval, and the journal stay in the service."""

    def __init__(
        self,
        kind: str,
        *,
        dry_run: bool,
        caller: PaneCaller,
        daisugi: str = "daisugi",
        runner: Runner | None = None,
    ) -> None:
        self.kind = kind
        self.dry_run = dry_run
        self.caller = caller
        self.daisugi = daisugi
        self.runner = runner or default_runner
        self._envelope: dict[str, Any] | None = None

    def configure_from_envelope(self, envelope) -> None:
        self._envelope = envelope.model_dump(mode="json")

    def run(self, step, *, timeout_s: int, max_output_bytes: int) -> ExecutorResult:
        req = {
            "v": 1,
            "kind": self.kind,
            "dry_run": self.dry_run,
            "step": step.model_dump(mode="json"),
            "envelope": self._envelope,
            "timeout_s": timeout_s,
            "max_output_bytes": max_output_bytes,
        }
        try:
            out = self.runner(
                fenced_argv(self.daisugi, self.caller.plan_path),
                self.caller.workspace,
                json.dumps(req).encode(),
                timeout_s + FENCED_GRACE_S,
                max_output_bytes,
            )
        except Exception as exc:
            raise RuntimeError(f"the fenced step did not run: {exc}") from None
        return decode_step_result(out)


def fenced_executors(
    kinds: list[str], *, dry_run: bool, caller: PaneCaller, runner: Runner | None = None
) -> dict[str, FencedExecutor]:
    return {k: FencedExecutor(k, dry_run=dry_run, caller=caller, runner=runner) for k in kinds}


def caller_may_read(caller: PaneCaller | None, envelope) -> None:
    """Refuse, for a fenced pane, a postcondition whose check would look at
    a path the pane's fence does not let it read."""
    if caller is None:
        return
    for pc in envelope.postconditions:
        if (
            not pc.enforce
            or pc.expr is not None
            or pc.type not in ("file_exists", "file_size_range")
        ):
            continue
        path = getattr(pc, "path", None)
        if path and not caller.grants_read(path):
            raise ValueError(
                f"postcondition '{pc.type}' names a path this pane's fence does not let it read"
            )
