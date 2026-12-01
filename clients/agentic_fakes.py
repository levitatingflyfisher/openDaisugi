"""The fakes of an agentic step's sub-agent, for the weave and K2 suites.

Importing this module patches garden_cases, as k2_cases and weave_cases
patch it: the fake `claude` becomes AGENTIC_CLAUDE, a reply spec may be
``agentic``, ``sprig`` or ``sprig_raw``, and a case's ``sprig`` entry
puts a sprig on PATH:

- ``"sprig": "fake"``: FAKE_SPRIG as ``sprig`` on the case's PATH;
- ``"sprig": "real"``: the real sprig binary given with ``--sprig BIN``
  (set_real_sprig), named to daisugi by DAISUGI_SPRIG. It talks to the
  fake `claude`, so no model runs.

Both suites import it, so a K2 case and a weave case run the same fakes.
"""

from __future__ import annotations

import os
import sys
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

import garden_cases  # noqa: E402 - sibling module, run as a script

# The fake `claude` of the agentic suites. A call without --settings is the
# garden suite's fake. A call with --settings is an agentic step's
# sub-agent: its key leaves out the settings value (it names a fresh
# warden root and the warden's own program, which differ run to run and side
# to side), its log entry holds the settings with the program and the root
# written as placeholders, the answer's tool calls are run through the
# settings' PreToolUse command as the host runs a hook, and the log entry
# holds each verdict and the envelopes registered in the warden root.
# The key reads the prompt with the case's HOME and any agentic warden root
# masked: a real sprig puts tool results that can name them in its prompt.
AGENTIC_CLAUDE = r"""#!{PYTHON}
import hashlib, json, os, re, shlex, subprocess, sys, time
argv = sys.argv[1:]
data = sys.stdin.buffer.read()
entry = {"kind": "claude"}
# The key variables it sees, by name only.
KEYISH = re.compile(r"^(ANTHROPIC_|OPENAI_|SPRIG_API|SPRIG_BACKEND$|SPRIG_MODEL$)|_KEY$|_TOKEN$")
seen_keys = sorted(k for k in os.environ if KEYISH.search(k))
key_argv = argv
if "--settings" in argv:
    i = argv.index("--settings")
    settings = json.loads(argv[i + 1])
    key_argv = argv[: i + 1] + ["<SETTINGS>"] + argv[i + 2 :]
    hook = settings["hooks"]["PreToolUse"][0]["hooks"][0]
    command = hook["command"]
    words = shlex.split(command[command.index(" --mode ") :])
    root = words[words.index("--root") + 1]
    norm = lambda s: re.sub(r"cmd-[0-9a-f]{16}", "cmd-{CMD}", s.replace(root, "{WARDENROOT}"))
    shown = json.loads(json.dumps(settings))
    h = shown["hooks"]["PreToolUse"][0]["hooks"][0]
    h["command"] = "<WARDEN>" + norm(command[command.index(" --mode ") :])
    entry["settings"] = shown
    entry["root_mode"] = oct(os.stat(root).st_mode & 0o777)
    entry["cwd"] = os.getcwd()
    entry["env_keys"] = seen_keys
kdata = data
if os.environ.get("HOME"):
    kdata = kdata.replace(os.environ["HOME"].encode(), b"{HOME}")
kdata = re.sub(rb"daisugi-agentic-[A-Za-z0-9_]+", b"daisugi-agentic-{X}", kdata)
key = hashlib.sha256(json.dumps(key_argv).encode() + b"\0" + kdata).hexdigest()
entry.update({"argv": key_argv, "stdin": data.decode("utf-8", "surrogateescape"), "key": key})
table = json.load(open(os.environ["FAKE_MODEL_TABLE"], encoding="utf-8"))
ans = table.get(key)
if ans is not None and "--settings" in argv:
    verdicts = []
    for call in ans.get("calls", []):
        payload = {
            "session_id": "sub-agent-1",
            "transcript_path": "",
            "cwd": os.getcwd(),
            "hook_event_name": "PreToolUse",
            "tool_name": call["tool_name"],
            "tool_input": call["tool_input"],
        }
        p = subprocess.run(["/bin/sh", "-c", command], input=json.dumps(payload).encode(),
                           capture_output=True, timeout=120)
        verdicts.append({"exit": p.returncode,
                         "stdout": norm(p.stdout.decode("utf-8", "replace")),
                         "stderr": norm(p.stderr.decode("utf-8", "replace"))})
    entry["verdicts"] = verdicts
    registered = {}
    d = os.path.join(root, "envelopes")
    if os.path.isdir(d):
        entry["envelopes_mode"] = oct(os.stat(d).st_mode & 0o777)
        for name in sorted(os.listdir(d)):
            f = os.path.join(d, name)
            registered[name] = {"mode": oct(os.stat(f).st_mode & 0o777),
                                "text": open(f, encoding="utf-8").read()}
    entry["registered"] = registered
with open(os.environ["FAKE_MODEL_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(entry) + "\n")
if ans is None:
    sys.stderr.write("fake claude: no recorded answer for " + key + "\n")
    sys.exit(97)
if ans.get("sleep"):
    time.sleep(ans["sleep"])
sys.stdout.write(ans.get("stdout", ""))
sys.stderr.write(ans.get("stderr", ""))
sys.exit(ans.get("exit", 0))
"""

# The fake `sprig` (kind A). Its log entry holds the argv with the warden
# program written <WARDEN> and the warden root {WARDENROOT}, the cwd, the sprig
# variables of its environment, the prompt on stdin, and the envelopes
# registered in the warden root. Each scripted tool call is sent to the
# --warden-cmd words as sprig sends it (sprig's tool name mapped to the
# host's, the input, the cwd, and the --session id unless the call names
# another), and the log entry holds each verdict. Then it prints the
# scripted --json reply and exits with the scripted code.
FAKE_SPRIG = r"""#!{PYTHON}
import hashlib, json, os, re, subprocess, sys, time
# What it holds on descriptors above 2, by size only: a key never shows.
fds = {}
for n in range(3, 12):
    try:
        os.fstat(n)
    except OSError:
        continue
    got = b""
    while True:
        b = os.read(n, 65536)
        if not b:
            break
        got += b
    fds[str(n)] = "<KEY:%d bytes>" % len(got)
argv = sys.argv[1:]
data = sys.stdin.buffer.read()
entry = {"kind": "sprig"}
words, root = [], None
shown = list(argv)
if "--warden-cmd" in argv:
    i = argv.index("--warden-cmd")
    words = argv[i + 1].split()
    if "--root" in words:
        root = words[words.index("--root") + 1]
    m = words.index("--mode") if "--mode" in words else len(words)
    shown[i + 1] = " ".join(["<WARDEN>"] + words[m:])
if "--tree-cmd" in argv:
    i = argv.index("--tree-cmd")
    tw = argv[i + 1].split()
    m = tw.index("run") + 1 if "run" in tw else len(tw)
    shown[i + 1] = " ".join(["<TREE>"] + tw[m:])
data_dir = os.path.dirname(root) if root else None
def norm(s):
    if root:
        s = s.replace(root, "{WARDENROOT}")
    if data_dir and os.path.basename(root) == "warden":
        s = s.replace(data_dir, "{TREEDIR}")
    for k, p in json.loads(os.environ.get("FAKE_PORTS", "{}")).items():
        s = re.sub(r"(?<![0-9])" + p + r"(?![0-9])", k, s)
    if os.environ.get("HOME"):
        s = s.replace(os.environ["HOME"], "{HOME}")
    s = re.sub(r"cmd-[0-9a-f]{16}", "cmd-{CMD}", s)
    return s
shown = [norm(a) for a in shown]
entry["argv"] = shown
entry["cwd"] = os.getcwd()
entry["env"] = {k: os.environ[k] for k in ("SPRIG_BACKEND", "SPRIG_MODEL") if k in os.environ}
KEYISH = re.compile(r"^(ANTHROPIC_|OPENAI_|SPRIG_API|SPRIG_BACKEND$|SPRIG_MODEL$)|_KEY$|_TOKEN$")
entry["env_keys"] = sorted(k for k in os.environ if KEYISH.search(k))
entry["fds"] = fds
if root:
    entry["root_mode"] = oct(os.stat(root).st_mode & 0o777)
key = hashlib.sha256(json.dumps(shown).encode() + b"\0" + data).hexdigest()
entry.update({"stdin": data.decode("utf-8", "surrogateescape"), "key": key})
table = json.load(open(os.environ["FAKE_MODEL_TABLE"], encoding="utf-8"))
ans = table.get(key)
if ans is not None and words:
    session = argv[argv.index("--session") + 1] if "--session" in argv else None
    names = {"read": "Read", "write": "Write", "edit": "Edit", "bash": "Bash"}
    verdicts = []
    for call in ans.get("calls", []):
        payload = {"tool_name": names.get(call["tool"], call["tool"]),
                   "tool_input": call["input"], "cwd": os.getcwd()}
        sid = call.get("session_id", session)
        if sid is not None:
            payload["session_id"] = sid
        p = subprocess.run(words, input=json.dumps(payload, sort_keys=True).encode(),
                           capture_output=True, timeout=120)
        verdicts.append({"exit": p.returncode,
                         "stdout": norm(p.stdout.decode("utf-8", "replace")),
                         "stderr": norm(p.stderr.decode("utf-8", "replace"))})
    entry["verdicts"] = verdicts
if root:
    registered = {}
    d = os.path.join(root, "envelopes")
    if os.path.isdir(d):
        entry["envelopes_mode"] = oct(os.stat(d).st_mode & 0o777)
        for name in sorted(os.listdir(d)):
            f = os.path.join(d, name)
            registered[name] = {"mode": oct(os.stat(f).st_mode & 0o777),
                                "text": open(f, encoding="utf-8").read()}
    entry["registered"] = registered
with open(os.environ["FAKE_MODEL_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(entry) + "\n")
if ans is None:
    sys.stderr.write("fake sprig: no recorded answer for " + key + "\n")
    sys.exit(97)
if ans.get("sleep"):
    time.sleep(ans["sleep"])
# A branch edits the files of its own worktree (its cwd) before it answers.
for rel, body in (ans.get("write") or {}).items():
    with open(rel, "w", encoding="utf-8") as f:
        f.write(body)
sys.stdout.write(ans.get("stdout", ""))
sys.stderr.write(ans.get("stderr", ""))
sys.exit(ans.get("exit", 0))
"""

garden_cases.FAKE_CLAUDE = AGENTIC_CLAUDE
_generic_make_answer = garden_cases.make_answer


def make_answer(spec: dict[str, Any]) -> tuple[str, dict[str, Any]]:
    """garden_cases.make_answer, and three more replies: ``agentic`` (the
    claude sub-agent's JSON result, with the tool calls it makes first),
    ``sprig`` (the --json reply of the fake sprig, a dict, with its tool
    calls) and ``sprig_raw`` (the fake sprig's stdout as it is)."""
    if "agentic" in spec:
        ans = {
            "stdout": garden_cases.claude_envelope(
                spec["agentic"], is_error=spec.get("is_error", False)
            )
        }
        ans["calls"] = spec.get("calls", [])
        return "claude", ans
    if "sprig" in spec or "sprig_raw" in spec:
        import json

        out = spec["sprig_raw"] if "sprig_raw" in spec else json.dumps(spec["sprig"])
        ans = {"stdout": out, "calls": spec.get("calls", [])}
        ans.update({k: spec[k] for k in ("stderr", "exit", "sleep", "write") if k in spec})
        return "sprig", ans
    return _generic_make_answer(spec)


garden_cases.make_answer = make_answer

_REAL_SPRIG: str | None = None


def set_real_sprig(path: str | None) -> None:
    """The real sprig binary the ``"sprig": "real"`` cases run."""
    global _REAL_SPRIG
    _REAL_SPRIG = str(Path(path).resolve()) if path else None


def has_real_sprig() -> bool:
    return _REAL_SPRIG is not None


_generic_invoke = garden_cases.invoke


def invoke(case: dict[str, Any], argv: list[str], env: dict[str, str], cwd: Path, work: Path):
    """garden_cases.invoke, with the case's sprig on PATH first. A case's
    ``delay_s`` waits that long first: a case that runs into the 30 s step
    timeout would otherwise end on the edge of the minute its times are
    rounded to."""
    if case.get("delay_s"):
        import time

        time.sleep(case["delay_s"])
    mode = case.get("sprig")
    if mode == "fake":
        fake = work / "bin" / "sprig"
        fake.write_text(FAKE_SPRIG.replace("{PYTHON}", sys.executable), encoding="utf-8")
        fake.chmod(0o755)
    elif mode == "real":
        if _REAL_SPRIG is None:
            raise SystemExit(f"{case['name']}: a real-sprig case needs --sprig BIN")
        env = {**env, "DAISUGI_SPRIG": _REAL_SPRIG}
    if not case.get("survivor_marker"):
        return _generic_invoke(case, argv, env, cwd, work)
    _become_subreaper()
    try:
        done = _generic_invoke(case, argv, env, cwd, work)
        # The kill (MX-R-13): count the processes this run started that
        # still run the marker, kill them by pid so a red run leaks nothing,
        # and write the count where the case's home snapshot shows it.
        n = _survivors(case["survivor_marker"])
        (work / "home" / ".survivors").write_text(f"{n}\n", encoding="utf-8")
    finally:
        # Later cases' orphans go back to the box's own reaper.
        _set_subreaper(False)
        _reap_orphans()
    return done


def _set_subreaper(on: bool) -> None:
    """Make this process the child subreaper for everything a case starts, or
    stop being it: while on, a grandchild that escapes its parent is
    reparented here, not to init, so the survivor count can stay inside this
    process's own tree."""
    import ctypes

    pr_set_child_subreaper = 36
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(pr_set_child_subreaper, 1 if on else 0, 0, 0, 0) != 0:
        raise SystemExit(
            "a survivor case needs PR_SET_CHILD_SUBREAPER (Linux) to keep its kill inside its own tree"
        )


def _become_subreaper() -> None:
    _set_subreaper(True)


def _reap_orphans() -> None:
    """Reap every child of this process that has exited: the orphans a
    survivor case left here. Cases run one at a time, so no other child's
    status is waited for meanwhile."""
    while True:
        try:
            pid, _ = os.waitpid(-1, os.WNOHANG)
        except ChildProcessError:
            return
        if pid == 0:
            return


def _descendants(root: int) -> list[int]:
    """The live (not zombie) processes under ``root``, by parent pid."""
    children: dict[int, list[int]] = {}
    for d in Path("/proc").iterdir():
        if not d.name.isdigit():
            continue
        try:
            fields = (d / "stat").read_text().rsplit(")", 1)[1].split()
        except OSError:
            continue
        if fields[0] != "Z":
            children.setdefault(int(fields[1]), []).append(int(d.name))
    out, todo = [], [root]
    while todo:
        for c in children.get(todo.pop(), []):
            out.append(c)
            todo.append(c)
    return out


def _survivors(marker: str, root: int | None = None) -> int:
    """Count the processes under ``root`` (this process) whose whole argv is
    the marker's words, and kill each by its exact pid. A process anywhere
    else on the box, or one whose argv only holds the marker, is never
    touched."""
    import signal
    import time

    root = os.getpid() if root is None else root
    want = marker.split()

    def find() -> list[int]:
        out = []
        for p in _descendants(root):
            try:
                argv = Path(f"/proc/{p}/cmdline").read_bytes().split(b"\0")
            except OSError:
                continue
            if argv and argv[-1] == b"":
                argv = argv[:-1]
            if [a.decode("utf-8", "surrogateescape") for a in argv] == want:
                out.append(p)
        return out

    end = time.monotonic() + 5
    pids = find()
    while pids and time.monotonic() < end:
        time.sleep(0.1)
        pids = find()
    for p in pids:
        try:
            os.kill(p, signal.SIGKILL)
        except OSError:
            continue
        try:
            os.waitpid(p, 0)  # reparented here by the subreaper: reap it
        except ChildProcessError:
            pass
    return len(pids)


garden_cases.invoke = invoke
