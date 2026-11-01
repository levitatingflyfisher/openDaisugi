"""The hook's entry: ask the resident warden, else run the warden in-process.

Stdlib only until the fallback, so the hot path is ~40 ms of Python startup
plus one socket round trip. Every failure of the server path (no socket,
refused, timeout, malformed reply, or a socket that isn't a private one we
trust) falls back to the real warden. There is no path from a broken or rogue
server to an allow.

Inside ``daisugi fence`` (``DAISUGI_FENCED`` set) the warden's state is read
only, so there is no in-process fallback: every call, an ask too, goes to
the resident warden, and a server that does not answer is a deny (FN-R-12).
"""

from __future__ import annotations

import base64
import contextlib
import json
import os
import socket
import stat
import struct
import sys
from collections.abc import Mapping
from pathlib import Path

from opendaisugi.datahome import data_home

SOCK_NAME = "warden.sock"
FENCED_ENV = "DAISUGI_FENCED"
_DEFAULT_ROOT = data_home() / "warden"
_SERVER_TIMEOUT_S = 5.0  # well under any host hook timeout, so the fallback still fits


def _root_from_argv(argv: list[str]) -> Path:
    for i, a in enumerate(argv):
        if a == "--root" and i + 1 < len(argv):
            return Path(argv[i + 1])
        if a.startswith("--root="):
            return Path(a.split("=", 1)[1])
    return _DEFAULT_ROOT


def _socket_is_trustworthy(sock_path: Path) -> bool:
    """A private (0600, owned by us, a real socket — never a symlink target
    we didn't verify) file at ``sock_path``.

    ``Path.exists()`` follows symlinks, so it is not used here: a rogue
    process could otherwise plant a symlink to a socket it controls and have
    the client trust it. ``os.lstat`` inspects the path entry itself.
    """
    try:
        st = os.lstat(sock_path)
    except OSError:
        return False
    if not stat.S_ISSOCK(st.st_mode):
        return False
    if st.st_uid != os.getuid():
        return False
    if stat.S_IMODE(st.st_mode) != 0o600:
        return False
    return True


# The record the resident warden writes beside its socket when it starts:
# its pid and the executable it runs. The hook trusts a server only
# when the peer of the socket is that process. The record is warden state,
# which only the operator writes.
RECORD_NAME = "resident.json"
_RECORD_MAX = 4096


def own_exe() -> str:
    """The executable this process runs, as /proc names it."""
    return os.readlink("/proc/self/exe")


def write_record(root: Path) -> Path:
    """Write this process's record into the warden root: pid and executable,
    0600, replaced whole, so a reader never sees half of one."""
    path = root / RECORD_NAME
    tmp = root / f".{RECORD_NAME}.{os.getpid()}"
    body = json.dumps({"pid": os.getpid(), "exe": own_exe()}) + "\n"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
    try:
        os.write(fd, body.encode())
    finally:
        os.close(fd)
    os.replace(tmp, path)
    return path


def remove_record(root: Path) -> None:
    """Remove the record when it is still this process's."""
    path = root / RECORD_NAME
    try:
        with open(path, "rb") as f:
            if json.loads(f.read(_RECORD_MAX)).get("pid") == os.getpid():
                path.unlink()
    except (OSError, ValueError, AttributeError):
        pass


def read_record(root: Path) -> tuple[int, str] | None:
    """The recorded resident warden's pid and executable, or None when there
    is no record we trust: missing, not a regular file of ours, not 0600, or
    not the right shape."""
    path = root / RECORD_NAME
    try:
        st = os.lstat(path)
        if not stat.S_ISREG(st.st_mode) or st.st_uid != os.getuid():
            return None
        if stat.S_IMODE(st.st_mode) & 0o077:
            return None
        with open(path, "rb") as f:
            doc = json.loads(f.read(_RECORD_MAX))
    except (OSError, ValueError):
        return None
    if not isinstance(doc, dict):
        return None
    pid, exe = doc.get("pid"), doc.get("exe")
    if type(pid) is not int or pid <= 0 or not isinstance(exe, str) or not exe:
        return None
    return pid, exe


def peer_is_recorded(conn: socket.socket, root: Path) -> bool:
    """True when the process at the other end of ``conn`` is the recorded
    resident warden: SO_PEERCRED's pid and uid, and that pid's executable,
    match the record. Any failure is False, so the caller falls back."""
    rec = read_record(root)
    if rec is None:
        return False
    try:
        raw = conn.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, struct.calcsize("3i"))
        pid, uid, _gid = struct.unpack("3i", raw)
        if uid != os.getuid():
            return False
        if pid == 0:
            # The peer is outside this process's pid namespace (the fence's
            # sandbox): the kernel shows no pid. No process inside the
            # sandbox can be such a peer, and the sandbox cannot start one
            # outside, so the record and the uid decide.
            return True
        if pid != rec[0]:
            return False
    except (OSError, struct.error, AttributeError):
        return False
    try:
        return os.readlink(f"/proc/{pid}/exe") == rec[1]
    except PermissionError:
        # Inside the fence the kernel does not let the hook read another
        # process's executable (Landlock's ptrace scope). There the pid and
        # the uid decide.
        return True
    except OSError:
        return False


def caller_pane_fields(env: Mapping[str, str]) -> dict[str, str]:
    """This caller's own coppice/Herdr pane identity, read from ITS OWN
    environment. This process runs as the actual hook subprocess inside
    whatever pane started it, so its environment IS the caller's identity.
    Carried as explicit request fields so the resident warden, a separate
    long-lived process with no pane environment of its own (warden_server.py's
    serve() drops COPPICE_SOCK/COPPICE_PANE/HERDR_PANE_ID/HERDR_PANE at
    start), can still report for THIS caller rather than for itself or for
    nobody. Empty when this caller has no pane identity to report: a bare
    COPPICE_PANE with no matching COPPICE_SOCK, or neither, sends nothing
    for coppice; report_state fails closed on an incomplete pair either way,
    this just avoids sending one.
    """
    fields: dict[str, str] = {}
    sock = env.get("COPPICE_SOCK")
    pane = env.get("COPPICE_PANE")
    if sock and pane:
        fields["coppice_sock"] = sock
        fields["coppice_pane"] = pane
    herdr_pane = env.get("HERDR_PANE_ID") or env.get("HERDR_PANE")
    if herdr_pane:
        fields["herdr_pane"] = herdr_pane
    # The coppice data directory this pane's server keeps its secrets in.
    # The resident warden guards it as it guards the default one. Only an
    # absolute path is sent, since coppice always sets one.
    data_dir = env.get("COPPICE_DATA_DIR")
    if data_dir and os.path.isabs(data_dir):
        fields["coppice_data_dir"] = data_dir
    return fields


def ask_server(
    sock_path: Path,
    argv: list[str],
    raw: bytes,
    *,
    timeout_s: float = _SERVER_TIMEOUT_S,
    caller_pane: Mapping[str, str] | None = None,
) -> dict | None:
    """One round trip. None on any failure; the caller then runs the warden itself.

    ``caller_pane`` (see ``caller_pane_fields``) rides on the request as
    extra top-level fields, read by warden_server.py's handler and forwarded
    to whatever report this call triggers server-side. Omitted, or given as
    an empty mapping, and the request carries none, same as before this
    existed.
    """
    if not _socket_is_trustworthy(sock_path):
        return None
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as s:
            s.settimeout(timeout_s)
            s.connect(str(sock_path))
            # Only the recorded resident warden is trusted. Anything else on
            # the socket (a stale server, a process that bound it) is not
            # asked: the caller decides in-process, or denies in a fence.
            if not peer_is_recorded(s, sock_path.parent):
                return None
            req: dict[str, object] = {
                "v": 1,
                # --root only found the socket; the server has its own root
                # and takes no path from a request (FN-R-21).
                "argv": _strip_path_flags(list(argv)),
                "stdin_b64": base64.b64encode(raw).decode(),
            }
            if caller_pane:
                req.update(caller_pane)
            s.sendall(json.dumps(req).encode() + b"\n")
            buf = b""
            while not buf.endswith(b"\n"):
                chunk = s.recv(65536)
                if not chunk:
                    return None
                buf += chunk
        reply = json.loads(buf)
        if not isinstance(reply, dict) or reply.get("v") != 1:
            return None
        if not all(k in reply for k in ("stdout", "stderr", "exit_code")):
            return None
        if not isinstance(reply["exit_code"], int):
            return None
        return reply
    except (OSError, ValueError):
        return None


def _has_ask_flag(argv: list[str]) -> bool:
    return any(a == "--ask" or a.startswith("--ask=") for a in argv)


def _has_flag(argv: list[str], flag: str) -> bool:
    return any(a == flag or a.startswith(flag + "=") for a in argv)


def _strip_path_flags(argv: list[str]) -> list[str]:
    """fence_runs.strip_path_flags, kept here so the hot path stays stdlib."""
    out: list[str] = []
    skip = False
    for a in argv:
        if skip:
            skip = False
        elif a in ("--root", "--captures-root"):
            skip = True
        elif not a.startswith(("--root=", "--captures-root=")):
            out.append(a)
    return out


def _arg_float(argv: list[str], flag: str, default: float) -> float:
    for i, a in enumerate(argv):
        v = argv[i + 1] if a == flag and i + 1 < len(argv) else None
        if a.startswith(flag + "="):
            v = a.split("=", 1)[1]
        if v is not None:
            try:
                return float(v)
            except ValueError:
                return default
    return default


def fenced_deadline_s(argv: list[str]) -> float:
    """How long a fenced hook waits for the server: the verify budget, the
    ask's too when it asks, and a margin."""
    budget = _arg_float(argv, "--verify-timeout", 10.0)
    if _has_ask_flag(argv):
        budget += max(_arg_float(argv, "--ask-timeout", 90.0), 0.0)
    return budget + 10.0


def _fenced_deny(argv: list[str], why: str) -> dict:
    import time

    from opendaisugi.warden import _deny, _fmt_from_argv, _outcome

    out = _outcome(
        _deny(
            "enforce",
            f"the fenced warden hook cannot reach the resident warden ({why}), so it denies. "
            "Start it with: daisugi warden serve",
            t0=time.monotonic(),
        ),
        _fmt_from_argv(argv),
    )
    return {"stdout": out.stdout, "stderr": out.stderr, "exit_code": out.exit_code}


@contextlib.contextmanager
def terminate_as_interrupt():
    """While a check runs, SIGTERM acts as SIGINT does: it raises
    ``KeyboardInterrupt`` in the main thread, which the caller turns into the
    mode's escape (a deny with exit 2 in enforce). Without it SIGTERM would
    end the process with no verdict, which a host reads as an allow. Stdlib
    only, so the hot path stays light."""
    import signal

    def _raise(signum, frame):  # noqa: ARG001
        raise KeyboardInterrupt

    try:
        old = signal.signal(signal.SIGTERM, _raise)
    except (ValueError, OSError):  # not the main thread
        yield
        return
    try:
        yield
    finally:
        signal.signal(signal.SIGTERM, old)


def mode_from_argv(argv: list[str]) -> str:
    """The ``--mode`` the hook command carries, else ``enforce``. Anything but
    ``audit`` reads as ``enforce``: an unknown mode must deny."""
    mode = "enforce"
    for i, a in enumerate(argv):
        if a == "--mode" and i + 1 < len(argv):
            mode = argv[i + 1]
        elif a.startswith("--mode="):
            mode = a.split("=", 1)[1]
    return "audit" if mode == "audit" else "enforce"


def main(argv: list[str] | None = None) -> int:
    """The installed hook entry. A signal at any point (waiting on the resident
    server, the in-process fallback, or before either) ends in the mode's
    verdict: the allow body in audit, a deny with exit 2 in enforce."""
    argv = list(sys.argv[1:] if argv is None else argv)
    mode = mode_from_argv(argv)
    try:
        with terminate_as_interrupt():
            return _main(argv)
    except SystemExit:
        raise
    except BaseException as exc:  # noqa: BLE001 - KeyboardInterrupt, or any escape: a verdict
        from opendaisugi.warden import _escape_outcome, _fmt_from_argv, _resolved_mode

        # The hook command may carry no --mode: the config and the watched-pane
        # marker decide, as they do for the check itself. argv stands when the
        # full mode cannot be read.
        try:
            mode = _resolved_mode(argv, mode)
        except BaseException:  # noqa: BLE001 - a second signal keeps the argv mode
            pass
        out = _escape_outcome(mode, exc, fmt=_fmt_from_argv(argv))
        return _emit({"stdout": out.stdout, "stderr": out.stderr, "exit_code": out.exit_code})


def _main(argv: list[str]) -> int:
    try:
        raw = sys.stdin.buffer.read()
    except Exception:  # noqa: BLE001
        raw = b""
    if os.environ.get(FENCED_ENV):
        sock = _root_from_argv(argv) / SOCK_NAME
        reply = ask_server(
            sock,
            argv,
            raw,
            timeout_s=fenced_deadline_s(argv),
            caller_pane=caller_pane_fields(os.environ),
        )
        if reply is None:
            reply = _fenced_deny(argv, f"no answer on {sock}")
        return _emit(reply)
    # --ask can legitimately block for up to --ask-timeout seconds waiting on
    # a present operator, so it always runs straight in-process — never
    # through the resident server. Going through the server first is a
    # double loss here: the round trip buys nothing when the request is
    # about to take up to --ask-timeout seconds anyway; _SERVER_TIMEOUT_S
    # (well under any NORMAL hook timeout, but far short of an ask) would
    # abandon the server's in-flight ask and pay import + a FRESH ask cycle
    # on top, which can bust the host's own outer hook timeout — and that
    # outer timeout fails OPEN; and the abandoned server thread would keep
    # polling the OLD nonce while this fallback's post_ask mints a new one,
    # so the operator's one real answer can be consumed and destroyed by the
    # stale server-side wait as a mismatch (a lost answer, not a security
    # hole — ask.py still denies — but a real usability break). One process,
    # one ask cycle, one nonce.
    # A captures root is fixed when the server starts, and a checkpoint
    # needs a workspace a fence run bound (FN-R-21): outside the fence the
    # warden runs those in-process, as it runs an ask.
    reply = (
        None
        if _has_ask_flag(argv)
        or _has_flag(argv, "--captures-root")
        or _has_flag(argv, "--checkpoints")
        else ask_server(
            _root_from_argv(argv) / SOCK_NAME,
            argv,
            raw,
            caller_pane=caller_pane_fields(os.environ),
        )
    )
    if reply is None:
        from opendaisugi.warden import run_argv  # the slow, correct path

        out = run_argv(argv, raw)
        reply = {"stdout": out.stdout, "stderr": out.stderr, "exit_code": out.exit_code}
    return _emit(reply)


def _emit(reply: dict) -> int:
    try:
        if reply["stdout"]:
            print(reply["stdout"])
        if reply["stderr"]:
            print(reply["stderr"], file=sys.stderr)
    except Exception:  # noqa: BLE001 — a broken stdout must not un-deny
        pass
    return int(reply["exit_code"])


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
