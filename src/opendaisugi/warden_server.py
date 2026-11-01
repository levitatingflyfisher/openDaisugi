"""The resident warden: one process holds the verifier warm; the hook talks to it.

One cold warden call is ~0.7 s and ~98% of it is import. Verification itself is
0.6 to 4 ms. The server amortizes the import; the client (warden_client.py) can
only fall back to the in-process warden, never to allow.
"""

from __future__ import annotations

import base64
import errno
import json
import os
import socket
import socketserver
import struct
import threading
from pathlib import Path

SOCK_NAME = "warden.sock"

# The variables that tell a reporter which floor pane it runs in.
_PANE_ENV = ("COPPICE_SOCK", "COPPICE_PANE", "HERDR_PANE_ID", "HERDR_PANE")
_MAX_REQUEST = 4 * 1024 * 1024


def _str_or_none(v: object) -> str | None:
    return v if isinstance(v, str) else None


def _peer_pid(sock: socket.socket) -> int | None:
    """The real OS pid of the process on the other end of this connected
    AF_UNIX socket, via SO_PEERCRED. Never a value a request body could
    set. This is the one fact a caller cannot fake: it names whichever
    process the kernel actually accepted this connection from, which
    report_state then hands to coppice as ``peer_pids`` so coppice's own
    kernel-pid placement (not this process's say-so) decides which pane,
    if any, that pid really belongs to. None when the platform has no
    SO_PEERCRED (non-Linux); every caller here already treats an unknown
    peer_pid as "cannot authenticate the claim," never as "trust it."
    """
    try:
        creds = sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, struct.calcsize("3i"))
        pid, _uid, _gid = struct.unpack("3i", creds)
    except (OSError, AttributeError):
        return None
    return pid


def _path_refusal(argv: list[str], report: bool):
    """The deny for a request that names a path, in the caller's format."""
    from opendaisugi.fence_runs import PATH_REFUSAL

    if report:
        from opendaisugi._state_report import HookReportOutcome

        return HookReportOutcome("", f"daisugi hook report: {PATH_REFUSAL}", 1)
    import time

    from opendaisugi.warden import _deny, _fmt_from_argv, _outcome

    return _outcome(_deny("enforce", PATH_REFUSAL, t0=time.monotonic()), _fmt_from_argv(argv))


class _Handler(socketserver.StreamRequestHandler):
    def handle(self) -> None:
        from opendaisugi.warden import run_argv

        caller_peer_pid = _peer_pid(self.request)
        line = self.rfile.readline(_MAX_REQUEST)
        if self._herdr_report(line, caller_peer_pid):
            return
        try:
            req = json.loads(line)
            argv = [str(a) for a in req["argv"]]
            raw = base64.b64decode(req.get("stdin_b64", ""))
        except Exception:  # noqa: BLE001 — a bad request gets a deny, not a crash
            reply = {
                "v": 1,
                "stdout": "",
                "stderr": "openDaisugi warden: DENIED — bad request",
                "exit_code": 2,
            }
        else:
            # The caller's own pane identity, carried as explicit request
            # fields (warden_client.py, the pi extension and the OpenCode
            # plugin all send these off their own environment). This
            # process's environment never names a pane at all (see
            # serve()'s docstring), so these fields are the only way a
            # report this handler triggers can ever reach the caller's own
            # pane rather than nobody's. ``coppice_pane`` is still only a
            # claim, though: caller_peer_pid (above, read straight off
            # THIS connection, not the request body) is what lets
            # report_state ask coppice to check that claim against the
            # caller's real process ancestry rather than believing it.
            caller_sock = _str_or_none(req.get("coppice_sock"))
            caller_pane = _str_or_none(req.get("coppice_pane"))
            # The caller's coppice data directory. It can only add a
            # directory the hard-deny rules guard, never remove one.
            caller_data_dir = _str_or_none(req.get("coppice_data_dir"))
            from opendaisugi import fence_runs

            root: Path = self.server.warden_root  # type: ignore[attr-defined]
            # A fenced caller's herdr pane is the one its fence run
            # recorded, never the one its request claims.
            caller_herdr_pane = fence_runs.caller_herdr_pane(
                root, caller_peer_pid, _str_or_none(req.get("herdr_pane"))
            )
            captures: Path | None = self.server.captures_root  # type: ignore[attr-defined]
            report = argv[:2] == ["hook", "report"]
            words = argv[2:] if report else argv
            if fence_runs.names_a_path(words):
                # The server takes no path from a request (FN-R-21): its
                # root and captures root were fixed when it started.
                out = _path_refusal(words, report)
            elif report:
                from opendaisugi._state_report import hook_report_argv
                from opendaisugi.warden import _pane_free_env

                out = hook_report_argv(
                    ["--root", str(root), *words],
                    raw,
                    coppice_sock=caller_sock,
                    coppice_pane=caller_pane,
                    herdr_pane=caller_herdr_pane,
                    peer_pid=caller_peer_pid,
                    env=_pane_free_env(),
                    resident=True,
                )
            else:
                from opendaisugi.warden import resident_call

                with resident_call(
                    sock=caller_sock,
                    pane=caller_pane,
                    herdr_pane=caller_herdr_pane,
                    peer_pid=caller_peer_pid,
                    data_dir=caller_data_dir,
                    workspace=fence_runs.bound_workspace(root, caller_peer_pid),
                ):
                    fixed = ["--root", str(root)]
                    if captures is not None:
                        fixed += ["--captures-root", str(captures)]
                    out = run_argv([*fixed, *words], raw)
            reply = {"v": 1, "stdout": out.stdout, "stderr": out.stderr, "exit_code": out.exit_code}
        self.wfile.write(json.dumps(reply).encode() + b"\n")

    def _herdr_report(self, line: bytes, peer_pid: int | None) -> bool:
        """A fenced hook's herdr report (_state_report.resident_herdr_report):
        answered here, and True, when the request names ``herdr_report``.
        The pane must be the one the caller's fence run started in."""
        try:
            body = json.loads(line)
        except Exception:  # noqa: BLE001 — the warden path answers a bad line
            return False
        from opendaisugi._state_report import HERDR_REPORT_KEY, resident_herdr_report

        if not isinstance(body, dict) or HERDR_REPORT_KEY not in body:
            return False
        from opendaisugi import fence_runs
        from opendaisugi.warden import _pane_free_env

        root: Path = self.server.warden_root  # type: ignore[attr-defined]
        out = resident_herdr_report(
            body, fence_runs.bound_herdr_pane(root, peer_pid), _pane_free_env()
        )
        reply = {"v": 1, "stdout": out.stdout, "stderr": out.stderr, "exit_code": out.exit_code}
        self.wfile.write(json.dumps(reply).encode() + b"\n")
        return True


class WardenAlreadyServed(RuntimeError):
    """A live warden already answers on this socket; a second one must not
    take the path over."""


def probe(sock: Path, timeout: float = 1.0) -> str:
    """What is at the warden socket path: ``"none"``, ``"live"`` (a server
    accepts a connection, or its queue is full) or ``"stale"`` (something
    is there but nobody listens: the socket of a dead server, a regular
    file, a directory).

    The probe sends an empty request and reads the reply, so a Python
    server never writes to a client that already left.
    """
    if not sock.exists():
        return "none"
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(timeout)
    try:
        try:
            s.connect(str(sock))
        except (BlockingIOError, TimeoutError):
            return "live"
        except OSError as e:
            return "live" if e.errno in (errno.EAGAIN, errno.EWOULDBLOCK) else "stale"
        try:
            s.shutdown(socket.SHUT_WR)
            while s.recv(4096):
                pass
        except OSError:
            pass
        return "live"
    finally:
        s.close()


def _unlink_if_ours(sock: Path, inode: int) -> None:
    """Remove the socket this server bound, and never one another server
    bound at the same path since."""
    try:
        if os.lstat(sock).st_ino == inode:
            sock.unlink()
    except OSError:
        pass


class _Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    allow_reuse_address = True
    # The system's queue, as the ports use: with 5, a burst of clients
    # found it full and read the warden as unreachable, a deny.
    request_queue_size = socket.SOMAXCONN
    # A slow verdict (a future plan can block a warden call for up to 90s on an
    # operator) must not freeze every other session's fast calls — see
    # serve()'s docstring for the concurrency tradeoff this makes.
    daemon_threads = True


def serve(
    root: Path,
    *,
    captures_root: Path | None = None,
    ready: threading.Event | None = None,
    stop: threading.Event | None = None,
) -> None:
    """Serve warden verdicts on ``<root>/warden.sock`` until ``stop`` is set (or forever).

    ``root`` and ``captures_root`` are fixed here, by the trusted parent that
    starts the server. A request never names either (FN-R-21): the server
    puts its own in front of every call and denies a request that names one.

    Thread-per-connection (``ThreadingMixIn``): a later plan blocks a warden
    call for up to 90 s waiting on an operator, and a single-connection
    server would freeze every other session for that whole window. A stale
    socket file from a dead server is removed; a socket a live server
    answers on raises ``WardenAlreadyServed``. The socket is removed when
    the server stops, whatever stops it.

    ``z3_checks``/``predicate_z3``/``subsumption``/``vacuity`` call bare
    ``z3.Solver()`` — the process-wide default Z3 context — and Z3 releases
    the GIL for native work, so two handler threads inside Z3 at once is a
    genuine data race on shared native state, not merely a crash risk: it
    can produce a wrong, non-crashing verdict. ``z3_checks.Z3_SOLVE_LOCK``
    now serializes every AST-build-and-solve region reachable from
    ``verify()`` (the two ``z3_checks`` functions,
    ``predicate_z3.verify_predicate_z3`` including its ``compile_to_z3``
    call, ``subsumption``'s two solve sites, and ``vacuity``'s contradiction
    + tautology checks). Solves are 0.6-4 ms, so serializing them is free.

    That lock does not close a narrower race it surfaced: a guarded
    function's local Z3 objects are freed when its stack frame is torn
    down, which happens *after* the lock is released — so native ref-count
    decrements (``Z3_dec_ref``) can run off-lock. This is not confined to
    process exit: that off-lock decrement can fire during normal operation
    too, overlapping another thread's in-flight *locked* solve on the same
    shared context. What we actually observed — ``Z3_del_context`` spinning
    at process exit — is accumulated corruption from that overlap
    surfacing when the context finally tears down, not proof the overlap
    itself only happens at exit. The residual fail-open window this leaves
    is structurally bounded, not closed: ``verify()``'s ``allow`` is
    exactly ``violations == []``, so a race has to manufacture that precise
    empty state rather than corrupt arbitrary bookkeeping; violation lists
    are extend-only through the pipeline; the pure-Python Stage-1
    permission check (no Z3 involved) already denies most unsafe plans
    before any solve runs; ``enforce`` denies on any exception, and
    corrupted native state is a plausible way to raise one, not to quietly
    return "allow"; and on this server's own fail-closed fallback path, any
    anomaly routes to a fresh in-process warden on a single, uncontended Z3
    context — no concurrency there, so no version of this race. None of
    that makes the window zero. The airtight fix is a ``z3.Context()`` per
    thread, threaded through the verify pipeline — deferred as a known
    residual, not attempted here; see ADR-0017.
    """
    # This process serves every session, so it is no one pane. Started from
    # a shell inside a coppice or Herdr pane it inherits that pane's ids,
    # and every report it sent, a caller's `hook report` included, would
    # land on that pane as the pane's own. Without them it reports nowhere
    # from its own environment. _Handler.handle() instead forwards each
    # caller's own coppice_sock/coppice_pane/herdr_pane request fields, so
    # a report still lands, but only on the caller's own pane.
    for key in _PANE_ENV:
        os.environ.pop(key, None)
    root.mkdir(parents=True, exist_ok=True, mode=0o700)
    os.chmod(root, 0o700)  # mkdir's mode= is a no-op on a pre-existing dir
    sock = root / SOCK_NAME
    state = probe(sock)
    if state == "live":
        raise WardenAlreadyServed(str(sock))
    if state == "stale":
        sock.unlink()
    # The hook trusts only the process this record names. It is written
    # before the socket listens, so no client finds the socket live and the
    # record missing.
    from opendaisugi.warden_client import remove_record, write_record

    write_record(root)
    try:
        _serve_on(root, sock, captures_root, ready, stop)
    finally:
        remove_record(root)


def _serve_on(
    root: Path,
    sock: Path,
    captures_root: Path | None,
    ready: threading.Event | None,
    stop: threading.Event | None,
) -> None:
    with _Server(str(sock), _Handler) as srv:
        srv.warden_root = root  # type: ignore[attr-defined]
        srv.captures_root = captures_root  # type: ignore[attr-defined]
        inode = os.lstat(sock).st_ino
        try:
            os.chmod(sock, 0o600)
            srv.timeout = 0.2
            if ready is not None:
                ready.set()
            while stop is None or not stop.is_set():
                srv.handle_request()
        finally:
            # Ctrl-C and SIGTERM end here too: a socket left behind reads
            # as a running warden to the next `start`.
            _unlink_if_ours(sock, inode)
