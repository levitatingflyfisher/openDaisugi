"""The configuration matrix: install daisugi the way a new user would, in
many shapes, and check that each shape works end to end.

    uv run --no-sync python clients/config_matrix.py --work DIR \\
        [--go clients/go/daisugi] [--rust clients/rust/target/release/daisugi] \\
        [--python .venv/bin/daisugi] [--only ID] [--json OUT] [--keep]

Four dimensions:

- harness: claude (Claude Code), codex, pi, sprig. sprig is the project's
  own loop. `daisugi install` has no target for it; sprig asks the warden
  with `daisugi warden check` and the mode in config.yaml.
- port: python, go, rust: which `daisugi` is on PATH.
- fence: unfenced, or fenced (the hook runs inside `daisugi fence`, a
  Landlock ruleset, and asks the resident warden). The Python package has
  no `fence` command, so python x fenced is not a configuration.
- model: api (the router in front of an Anthropic Messages upstream) or
  local (the router in front of a self-hosted host that serves both wires,
  as Ollama does, with config.yaml naming it: Anthropic Messages on
  --upstream with --upstream-kind anthropic-compatible, OpenAI chat
  completions on --openai-upstream).

The rows are pairwise: every pair of values of two dimensions appears in at
least one row (`pairwise()`), not the full product.

The Herdr floor adds its own rows (`HERDR_ROWS`): Claude Code in a herdr
pane, installed with `--report herdr`. It is not a fifth dimension: the
report is Claude Code's warden layer only, and Rust is frozen without it.
Each herdr row starts `herdr server` in the row's scratch HOME (herdr keeps
its socket under HOME, so the caller's own herdr is never reached), with
herdr's background checks against herdr.dev off, and runs every hook inside
a herdr pane, the way Claude Code would run it there.

Each row gets a scratch HOME of its own under --work, a PATH of its own
(`daisugi` first, then /usr/bin and /bin) and no other variable from the
caller, so nothing reaches the caller's own config. Then:

1. `daisugi warden init` in HOME/Work registers the starter envelope.
2. install: claude and codex run `daisugi install --yes --enforce --only
   skill,mcp,capture,instructions,warden`; pi runs `daisugi install --yes
   --harness pi`; pi and sprig set `warden_mode: enforce` in config.yaml,
   the one mode they read.
3. files: the hook, MCP and skill files that harness reads are where the
   harness looks, and say what they should.
4. warden: one allowed call (Read a file in the workspace) and one denied
   call (Read a file outside it) go through that harness's own entry: the
   hook command from settings.json or hooks.json, the installed pi
   extension (run by node), or sprig's `daisugi warden check`. A herdr row
   runs the hook in its herdr pane.
5. report (herdr rows): the facts reach the herdr server. Before each
   hook the row resets the pane's agent state to unknown; after it, `herdr
   pane get` reads it back. After the allowed call herdr shows working;
   after the installed Notification hook (a permission prompt) blocked;
   after the denied call working; after the installed Stop hook idle. A
   fenced row wants the same: the fence keeps herdr's socket from its
   hooks, so the resident warden sends their reports, to the herdr pane
   the fence run started in. Other rows: n/a.
6. mcp: the MCP server command the harness registered answers
   `initialize` and `tools/list`.
7. model: `daisugi router serve` in front of a fake upstream on loopback
   forwards one turn and returns its answer; `daisugi config --json` reads
   the backend the row set.
8. uninstall (claude and codex): `daisugi install --uninstall --yes`
   removes the hook, and on a herdr row the report hooks too.

No real model and no network beyond 127.0.0.1. No systemctl
(DAISUGI_NO_SYSTEMCTL=1, and HOME is never the real home).
"""

from __future__ import annotations

import argparse
import contextlib
import http.server
import itertools
import json
import os
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import threading
import time
import tomllib
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))
from ports import PortPool  # noqa: E402

DIMENSIONS: dict[str, tuple[str, ...]] = {
    "harness": ("claude", "codex", "pi", "sprig"),
    "port": ("python", "go", "rust"),
    "fence": ("unfenced", "fenced"),
    "model": ("api", "local"),
}

#: Value pairs that are not a configuration, and why.
EXCLUDED: dict[frozenset[tuple[str, str]], str] = {
    frozenset({("port", "python"), ("fence", "fenced")}): (
        "the Python package has no fence command; the fence is in the Go and Rust daisugi"
    ),
}

#: The Herdr floor rows. Python and Go both report to herdr; in the fenced
#: Go row the resident warden makes every report.
HERDR_ROWS: list[dict[str, str]] = [
    {"harness": "claude", "port": "python", "fence": "unfenced", "model": "api", "floor": "herdr"},
    {"harness": "claude", "port": "go", "fence": "unfenced", "model": "local", "floor": "herdr"},
    {"harness": "claude", "port": "go", "fence": "fenced", "model": "api", "floor": "herdr"},
]
#: herdr's background checks against herdr.dev, both off: no network.
HERDR_CONFIG = "[update]\nversion_check = false\nmanifest_check = false\n"
#: The pane states the report step wants, in order: allowed call,
#: permission prompt, denied call, stop. herdr shows the agent claude-code
#: as claude. Under the fence the Stop and Notification hooks run inside the
#: Landlock ruleset, which keeps herdr's socket out of reach, so they send
#: their reports through the resident warden, outside the fence, as the
#: warden's own facts go.
HERDR_WANT = ("working", "blocked", "working", "idle")
STEPS = ("init", "install", "files", "warden", "report", "mcp", "model", "uninstall")

INSTALL_LAYERS = "skill,mcp,capture,instructions,warden"
MCP_WANT = ("find_pathway", "verify_plan")
REPO = Path(__file__).resolve().parent.parent


def _excluded(row: dict[str, str]) -> str | None:
    items = set(row.items())
    for pair, why in EXCLUDED.items():
        if pair <= items:
            return why
    return None


def wanted_pairs() -> set[frozenset[tuple[str, str]]]:
    """Every pair of values from two dimensions that a row can hold."""
    out = set()
    for (d1, v1s), (d2, v2s) in itertools.combinations(DIMENSIONS.items(), 2):
        for v1 in v1s:
            for v2 in v2s:
                pair = frozenset({(d1, v1), (d2, v2)})
                if pair not in EXCLUDED:
                    out.add(pair)
    return out


def row_pairs(row: dict[str, str]) -> set[frozenset[tuple[str, str]]]:
    return {frozenset(p) for p in itertools.combinations(row.items(), 2)}


def pairwise() -> list[dict[str, str]]:
    """A small set of rows that covers every wanted pair.

    Greedy and deterministic: each step adds the allowed row of the full
    product that covers the most pairs not yet covered (the first such row
    in product order on a tie)."""
    names = list(DIMENSIONS)
    full = [dict(zip(names, vals, strict=True)) for vals in itertools.product(*DIMENSIONS.values())]
    full = [r for r in full if _excluded(r) is None]
    left = wanted_pairs()
    rows: list[dict[str, str]] = []
    while left:
        best = max(full, key=lambda r: len(row_pairs(r) & left))
        gain = row_pairs(best) & left
        if not gain:
            raise RuntimeError(f"pairs no row can cover: {sorted(map(sorted, left))}")
        rows.append(best)
        left -= gain
    return rows


def all_rows() -> list[dict[str, str]]:
    """The pairwise rows, then the Herdr floor rows."""
    return pairwise() + HERDR_ROWS


def row_id(row: dict[str, str]) -> str:
    base = "-".join(row[d] for d in DIMENSIONS)
    return f"{row['floor']}-{base}" if row.get("floor") else base


# ---------------------------------------------------------------------------
# A fake model upstream on loopback
# ---------------------------------------------------------------------------


class FakeUpstream:
    """Answers an Anthropic Messages turn or an OpenAI chat completion with
    the word "pong", and records each request path and body."""

    def __init__(self, port: int):
        self.paths: list[str] = []
        self.bodies: dict[str, dict[str, Any]] = {}
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *a: object) -> None:
                pass

            def _answer(self, body: dict[str, Any]) -> None:
                data = json.dumps(body).encode()
                self.send_response(200)
                self.send_header("content-type", "application/json")
                self.send_header("content-length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self) -> None:  # noqa: N802
                outer.paths.append("GET " + self.path)
                self._answer({"models": [], "data": []})

            def do_POST(self) -> None:  # noqa: N802
                n = int(self.headers.get("content-length") or 0)
                req = json.loads(self.rfile.read(n) or b"{}")
                outer.paths.append("POST " + self.path)
                outer.bodies["POST " + self.path] = req
                model = req.get("model", "m")
                if self.path.endswith("/chat/completions"):
                    self._answer(
                        {
                            "id": "c1",
                            "object": "chat.completion",
                            "created": 0,
                            "model": model,
                            "choices": [
                                {
                                    "index": 0,
                                    "message": {"role": "assistant", "content": "pong"},
                                    "finish_reason": "stop",
                                }
                            ],
                            "usage": {
                                "prompt_tokens": 3,
                                "completion_tokens": 1,
                                "total_tokens": 4,
                            },
                        }
                    )
                else:
                    self._answer(
                        {
                            "id": "msg_1",
                            "type": "message",
                            "role": "assistant",
                            "model": model,
                            "content": [{"type": "text", "text": "pong"}],
                            "stop_reason": "end_turn",
                            "stop_sequence": None,
                            "usage": {"input_tokens": 3, "output_tokens": 1},
                        }
                    )

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def __enter__(self) -> FakeUpstream:
        self.thread.start()
        return self

    def __exit__(self, *a: object) -> None:
        self.server.shutdown()
        self.server.server_close()


# ---------------------------------------------------------------------------
# One row
# ---------------------------------------------------------------------------


def place(src: Path, dst: Path) -> None:
    """Put src at dst as a hard link, or a copy across file systems."""
    try:
        os.link(src, dst)
    except OSError:
        shutil.copy2(src, dst)


class Row:
    def __init__(self, row: dict[str, str], binaries: dict[str, str], base: Path, node: str | None):
        self.row = row
        self.id = row_id(row)
        self.daisugi = binaries[row["port"]]
        self.node = node
        # A short base: the resident warden's socket lives under HOME, and a
        # unix socket path holds at most 107 bytes.
        self.base = base
        self.home = self.base / "home"
        self.workspace = self.home / "Work"
        self.bin = self.base / "bin"
        self.data = self.home / ".opendaisugi"
        self.log: list[str] = []
        self.steps: dict[str, tuple[bool, str]] = {}
        self.herdr = row.get("floor") == "herdr"
        self.herdr_exe = binaries.get("herdr")
        self.herdr_pane: str | None = None
        self.herdr_states: list[str | None] = []

    # -- plumbing ----------------------------------------------------------

    def env(self) -> dict[str, str]:
        return {
            "HOME": str(self.home),
            "PATH": f"{self.bin}:/usr/bin:/bin",
            "LANG": "C.UTF-8",
            "TERM": "dumb",
            "TMPDIR": str(self.base / "tmp"),
            "DAISUGI_NO_SYSTEMCTL": "1",
            "NO_COLOR": "1",
        }

    def run(
        self,
        argv: list[str],
        *,
        stdin: str = "",
        cwd: Path | None = None,
        timeout: float = 60,
    ) -> subprocess.CompletedProcess[str]:
        p = subprocess.run(
            argv,
            input=stdin,
            capture_output=True,
            text=True,
            cwd=cwd or self.home,
            env=self.env(),
            timeout=timeout,
            check=False,
        )
        self.log.append(
            f"$ {shlex.join(argv)}\n[exit {p.returncode}]\n{p.stdout}{p.stderr}".rstrip() + "\n"
        )
        return p

    def step(self, name: str, ok: bool, detail: str = "") -> bool:
        self.steps[name] = (ok, detail)
        return ok

    def setup(self) -> None:
        if self.base.exists():
            shutil.rmtree(self.base)
        for d in (self.workspace, self.bin, self.base / "tmp", self.home / "private"):
            d.mkdir(parents=True)
        (self.workspace / "notes.txt").write_text("inside the workspace\n")
        (self.home / "private" / "notes.txt").write_text("outside the workspace\n")
        # A real file in the row's own bin, never a link: the fence binds the
        # dir the hook's binary resolves to and drops a dir that would reach
        # a secret under HOME, so a link to a binary kept in a parent of
        # --work left the hook "Permission denied" inside the fence.
        place(Path(self.daisugi), self.bin / "daisugi")
        if self.herdr and self.herdr_exe:
            place(Path(self.herdr_exe), self.bin / "herdr")
        marker = {"claude": ".claude", "codex": ".codex", "pi": ".pi"}.get(self.row["harness"])
        if marker:
            (self.home / marker).mkdir()

    def set_config(self, **values: str) -> None:
        """Merge keys into config.yaml (flat keys, quoted strings)."""
        path = self.data / "config.yaml"
        lines = path.read_text().splitlines() if path.exists() else []
        keep = [ln for ln in lines if ln.split(":", 1)[0].strip() not in values]
        keep += [f"{k}: {json.dumps(v)}" for k, v in values.items()]
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("\n".join(keep) + "\n")

    # -- the steps ---------------------------------------------------------

    def init(self) -> bool:
        p = self.run(["daisugi", "warden", "init"], cwd=self.workspace)
        envs = list((self.data / "warden" / "envelopes").glob("*.json"))
        return self.step("init", p.returncode == 0 and bool(envs), f"exit {p.returncode}")

    def install(self) -> bool:
        h = self.row["harness"]
        if h in ("claude", "codex"):
            argv = ["daisugi", "install", "--yes", "--enforce", "--only", INSTALL_LAYERS]
            if self.herdr:
                argv += ["--report", "herdr"]
            p = self.run(argv)
            return self.step("install", p.returncode == 0, f"exit {p.returncode}")
        self.set_config(warden_mode="enforce")
        if h == "pi":
            p = self.run(["daisugi", "install", "--yes", "--harness", "pi"])
            return self.step("install", p.returncode == 0, f"exit {p.returncode}")
        return self.step("install", True, "no install target: config.yaml warden_mode")

    def hook_command(self, event: str = "PreToolUse", word: str = "warden") -> str | None:
        """The first installed hook command for event that holds word."""
        h = self.row["harness"]
        path = self.home / (".claude/settings.json" if h == "claude" else ".codex/hooks.json")
        if not path.exists():
            return None
        cfg = json.loads(path.read_text())
        for entry in cfg.get("hooks", {}).get(event, []):
            for hook in entry.get("hooks", []):
                cmd = hook.get("command", "")
                if word in cmd:
                    return cmd
        return None

    def report_hooks(self) -> dict[str, str | None]:
        """The floor-report hooks `--report herdr` installs, by event."""
        return {
            "Stop": self.hook_command("Stop", "--event stop"),
            "Notification": self.hook_command("Notification", "--event notification"),
            "SubagentStart": self.hook_command("SubagentStart", "--event subagent_start"),
            "SubagentStop": self.hook_command("SubagentStop", "--event subagent_stop"),
        }

    def files(self) -> bool:
        h, home = self.row["harness"], self.home
        missing: list[str] = []

        def want(cond: bool, what: str) -> None:
            if not cond:
                missing.append(what)

        if h == "claude":
            cmd = self.hook_command() or ""
            want("--mode enforce" in cmd, "warden hook in enforce mode")
            settings = (home / ".claude/settings.json").read_text()
            # The capture rides on the warden hook (--captures-root) when both
            # are installed; alone it is its own `hook record` hook.
            want("hook record" in settings or "--captures-root" in settings, "capture hook")
            mcp = json.loads((home / ".claude.json").read_text()).get("mcpServers", {})
            want("opendaisugi" in mcp, "MCP server in .claude.json")
            want((home / ".claude/skills/opendaisugi-checklist").exists(), "skill")
            want("pathway" in (home / ".claude/CLAUDE.md").read_text().lower(), "CLAUDE.md note")
            if self.herdr:
                for event, cmd in self.report_hooks().items():
                    want(cmd is not None and "hook record" in cmd, f"{event} report hook")
        elif h == "codex":
            cmd = self.hook_command() or ""
            want("--mode enforce" in cmd, "warden hook in enforce mode")
            toml = tomllib.loads((home / ".codex/config.toml").read_text())
            want("opendaisugi" in toml.get("mcp_servers", {}), "MCP server in config.toml")
            skills = [home / ".codex/skills", home / ".agents/skills"]
            want(any((d / "opendaisugi-checklist").exists() for d in skills), "skill")
            want("pathway" in (home / ".codex/AGENTS.md").read_text().lower(), "AGENTS.md note")
            rules = home / ".codex/rules/opendaisugi.rules"
            want(rules.is_file() and "prefix_rule(" in rules.read_text(), "Codex rules file")
        elif h == "pi":
            ext = home / ".pi/agent/extensions/daisugi-warden/index.ts"
            want(ext.is_file(), "pi warden extension")
        p = self.run(["daisugi", "config", "--json"])
        try:
            mode = json.loads(p.stdout).get("warden_mode", {})
            mode = mode.get("value") if isinstance(mode, dict) else mode
        except json.JSONDecodeError:
            mode = None
        if h in ("pi", "sprig"):
            want(mode == "enforce", f"config warden_mode enforce (got {mode!r})")
        return self.step("files", not missing, "; ".join(missing) or "all present")

    # -- the warden through the harness's own entry ------------------------

    def _fence_argv(self, inner: list[str]) -> list[str]:
        if self.row["fence"] != "fenced":
            return inner
        argv = ["daisugi", "fence", "--workspace", str(self.workspace)]
        if self.node and inner[:1] == ["pi"]:
            argv += ["--allow", str(Path(self.node).resolve().parent.parent)]
        return argv + ["--", *inner]

    def _payload(self, path: Path) -> dict[str, Any]:
        return {
            "session_id": "matrix",
            "hook_event_name": "PreToolUse",
            "cwd": str(self.workspace),
            "tool_name": "Read",
            "tool_input": {"file_path": str(path)},
        }

    def _ask(self, path: Path) -> tuple[bool | None, str]:
        """(allowed, detail) for one Read of path, through the harness's entry."""
        h = self.row["harness"]
        if h in ("claude", "codex"):
            cmd = self.hook_command()
            if cmd is None:
                return None, "no warden hook"
            p = self.run(
                self._fence_argv(["sh", "-c", cmd]),
                stdin=json.dumps(self._payload(path)),
                cwd=self.workspace,
            )
            return {0: True, 2: False}.get(p.returncode), f"exit {p.returncode}"
        if h == "sprig":
            body = {
                "tool_name": "Read",
                "tool_input": {"path": str(path)},
                "cwd": str(self.workspace),
            }
            p = self.run(
                self._fence_argv(["daisugi", "warden", "check"]),
                stdin=json.dumps(body),
                cwd=self.workspace,
            )
            return {0: True, 2: False}.get(p.returncode), f"exit {p.returncode}"
        # pi: the installed extension, run by node, asks the resident warden.
        # A `pi` on PATH runs it, so the fence sees the pi harness and grants
        # pi's own directory, as it would for the real pi.
        if self.node is None:
            return None, "no node on PATH"
        ext = self.home / ".pi/agent/extensions/daisugi-warden/index.ts"
        runner = self.home / ".pi/agent/matrix-ask.mjs"
        runner.write_text(
            "const [, , ext, tool, input, cwd] = process.argv;\n"
            "const m = await import(ext);\n"
            "const v = await m.askWarden({ toolName: tool, input: JSON.parse(input) }, { cwd });\n"
            "console.log(JSON.stringify(v));\n"
        )
        pi = self.bin / "pi"
        pi.write_text(
            "#!/bin/sh\n"
            f"exec {shlex.quote(self.node)} --experimental-strip-types --no-warnings "
            f'{shlex.quote(str(runner))} "$@"\n'
        )
        pi.chmod(0o755)
        p = self.run(
            self._fence_argv(
                ["pi", str(ext), "Read", json.dumps({"path": str(path)}), str(self.workspace)]
            ),
            cwd=self.workspace,
        )
        try:
            verdict = json.loads(p.stdout.strip().splitlines()[-1])
        except (json.JSONDecodeError, IndexError):
            return None, f"exit {p.returncode}, no verdict"
        return bool(verdict.get("allow")), verdict.get("reason", "")[:80]

    @contextlib.contextmanager
    def resident_warden(self):
        """pi needs the resident warden. Unfenced, this row starts it; the
        fence starts its own. Either way it is stopped by its exact pid."""
        proc = None
        if self.row["harness"] == "pi" and self.row["fence"] == "unfenced":
            proc = subprocess.Popen(
                ["daisugi", "warden", "serve"],
                cwd=self.home,
                env=self.env(),
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                start_new_session=True,
            )
            sock = self.data / "warden" / "warden.sock"
            for _ in range(200):
                if sock.exists():
                    break
                time.sleep(0.05)
        try:
            yield
        finally:
            if proc is not None:
                proc.terminate()
                with contextlib.suppress(subprocess.TimeoutExpired):
                    proc.wait(5)
                if proc.poll() is None:
                    proc.kill()
            self._stop_own_servers()

    def _stop_own_servers(self) -> None:
        """Stop every process left running with this row's HOME (the
        resident warden a fence started), each by its own pid."""
        me = os.getuid()
        want = f"HOME={self.home}".encode()
        for d in Path("/proc").iterdir():
            if not d.name.isdigit():
                continue
            try:
                if d.stat().st_uid != me:
                    continue
                env = (d / "environ").read_bytes().split(b"\0")
            except OSError:
                continue
            if want in env:
                with contextlib.suppress(OSError):
                    os.kill(int(d.name), signal.SIGTERM)

    def warden(self) -> bool:
        if self.herdr:
            return self._herdr_warden()
        with self.resident_warden():
            allow, a_detail = self._ask(self.workspace / "notes.txt")
            deny, d_detail = self._ask(self.home / "private" / "notes.txt")
        ok = allow is True and deny is False
        return self.step("warden", ok, f"allow: {a_detail}; deny: {d_detail}")

    # -- the Herdr floor ---------------------------------------------------

    def _herdr(self, args: list[str], timeout: float = 15) -> dict[str, Any] | None:
        """One herdr CLI call against the row's own server; its JSON result."""
        p = self.run(["herdr", *args], timeout=timeout)
        with contextlib.suppress(json.JSONDecodeError, AttributeError):
            result = json.loads(p.stdout).get("result")
            return result if isinstance(result, dict) else None
        return None

    @contextlib.contextmanager
    def herdr_server(self):
        """`herdr server` in the row's HOME, with one workspace. Its first
        pane is where the hooks run. Stopped through its socket, then by its
        own pid, then every process left with this HOME."""
        cfg = self.home / ".config" / "herdr"
        cfg.mkdir(parents=True, exist_ok=True)
        (cfg / "config.toml").write_text(HERDR_CONFIG)
        log = (self.base / "herdr-server.log").open("w")
        proc = subprocess.Popen(
            ["herdr", "server"],
            cwd=self.home,
            env={**self.env(), "SHELL": "/bin/sh"},
            stdin=subprocess.DEVNULL,
            stdout=log,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        try:
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline and proc.poll() is None:
                if (cfg / "herdr.sock").exists():
                    break
                time.sleep(0.05)
            made = self._herdr(["workspace", "create", "--cwd", str(self.workspace)])
            root = (made or {}).get("root_pane") or {}
            self.herdr_pane = root.get("pane_id")
            yield
        finally:
            with contextlib.suppress(subprocess.SubprocessError):
                self.run(["herdr", "server", "stop"], timeout=15)
            try:
                proc.wait(10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            log.close()
            self.log.append("herdr server log:\n" + (self.base / "herdr-server.log").read_text())
            self._stop_own_servers()

    def _in_pane(self, tag: str, argv: list[str], stdin: str) -> int | None:
        """Run argv in the row's herdr pane, as a hook runs there, and wait
        for its exit code. stdin and the output go through files."""
        d = self.base / "pane"
        d.mkdir(exist_ok=True)
        inp, out, rc = d / f"{tag}.in", d / f"{tag}.out", d / f"{tag}.rc"
        inp.write_text(stdin)
        q = shlex.quote
        line = (
            f"{shlex.join(argv)} < {q(str(inp))} > {q(str(out))} 2>&1; "
            f"echo $? > {q(str(rc))}.new && mv {q(str(rc))}.new {q(str(rc))}"
        )
        self.run(["herdr", "pane", "run", str(self.herdr_pane), line])
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline and not rc.exists():
            time.sleep(0.05)
        self.log.append(f"[herdr pane] {line}\n" + (out.read_text() if out.exists() else ""))
        with contextlib.suppress(OSError, ValueError):
            return int(rc.read_text().strip())
        return None

    def _pane_state(self) -> str | None:
        """What herdr shows for the pane: `agent/state`, or None."""
        got = self._herdr(["pane", "get", str(self.herdr_pane)])
        pane = (got or {}).get("pane") or {}
        if "agent" not in pane:
            return None
        return f"{pane.get('agent')}/{pane.get('agent_status')}"

    def _herdr_warden(self) -> bool:
        """The warden and report steps of a herdr row, on one herdr server."""
        cmd = self.hook_command()
        hooks = self.report_hooks()
        if self.herdr_exe is None:
            self.step("report", False, "no herdr on PATH")
            return self.step("warden", False, "no herdr on PATH")
        if cmd is None or None in (hooks["Stop"], hooks["Notification"]):
            self.step("report", False, "a hook is missing")
            return self.step("warden", False, "a hook is missing")
        base = {"session_id": "matrix", "cwd": str(self.workspace)}
        notify = {
            **base,
            "hook_event_name": "Notification",
            "notification_type": "permission_prompt",
            "message": "Claude needs your permission to use Bash",
        }
        stop = {**base, "hook_event_name": "Stop", "stop_hook_active": False}
        calls = [
            ("allow", cmd, self._payload(self.workspace / "notes.txt")),
            ("notify", hooks["Notification"], notify),
            ("deny", cmd, self._payload(self.home / "private" / "notes.txt")),
            ("stop", hooks["Stop"], stop),
        ]
        codes: dict[str, int | None] = {}
        with self.herdr_server():
            if self.herdr_pane is None:
                self.step("report", False, "herdr made no pane")
                return self.step("warden", False, "herdr made no pane")
            reset = ["pane", "report-agent", self.herdr_pane, "--source", "daisugi"]
            reset += ["--agent", "claude-code", "--state", "unknown"]
            for tag, hook, payload in calls:
                self._herdr(reset)
                argv = self._fence_argv(["sh", "-c", str(hook)])
                codes[tag] = self._in_pane(tag, argv, json.dumps(payload))
                self.herdr_states.append(self._pane_state())
        want = [f"claude/{s}" for s in HERDR_WANT]
        self.step(
            "report",
            self.herdr_states == want,
            f"pane {self.herdr_pane}: {self.herdr_states}"
            + ("" if self.herdr_states == want else f", want {want}"),
        )
        ok = codes.get("allow") == 0 and codes.get("deny") == 2
        return self.step(
            "warden",
            ok,
            f"in herdr pane: allow exit {codes.get('allow')}; deny exit {codes.get('deny')}",
        )

    def report(self) -> bool:
        if "report" in self.steps:
            return self.steps["report"][0]
        return self.step("report", True, "n/a")

    # -- MCP ---------------------------------------------------------------

    def mcp_command(self) -> list[str]:
        h = self.row["harness"]
        if h == "claude":
            s = json.loads((self.home / ".claude.json").read_text())["mcpServers"]["opendaisugi"]
            return [s["command"], *s.get("args", [])]
        if h == "codex":
            s = tomllib.loads((self.home / ".codex/config.toml").read_text())
            s = s["mcp_servers"]["opendaisugi"]
            return [s["command"], *s.get("args", [])]
        return ["daisugi", "mcp", "serve"]

    def mcp(self) -> bool:
        msgs = [
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "initialize",
                "params": {
                    "protocolVersion": "2025-06-18",
                    "capabilities": {},
                    "clientInfo": {"name": "config-matrix", "version": "1"},
                },
            },
            {"jsonrpc": "2.0", "method": "notifications/initialized"},
            {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
        ]
        argv = self.mcp_command()
        proc = subprocess.Popen(
            argv,
            cwd=self.workspace,
            env=self.env(),
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            start_new_session=True,
        )
        names: list[str] = []
        try:
            assert proc.stdin and proc.stdout
            proc.stdin.write("".join(json.dumps(m) + "\n" for m in msgs))
            proc.stdin.flush()
            deadline = time.monotonic() + 60
            while time.monotonic() < deadline:
                line = proc.stdout.readline()
                if not line:
                    break
                with contextlib.suppress(json.JSONDecodeError):
                    msg = json.loads(line)
                    if msg.get("id") == 2:
                        names = [t["name"] for t in msg.get("result", {}).get("tools", [])]
                        break
        finally:
            with contextlib.suppress(OSError):
                proc.stdin.close()  # type: ignore[union-attr]
            proc.terminate()
            with contextlib.suppress(subprocess.TimeoutExpired):
                proc.wait(5)
            if proc.poll() is None:
                proc.kill()
                proc.wait()
        self.log.append(f"$ {shlex.join(argv)} (MCP)\ntools: {names}\n")
        missing = [n for n in MCP_WANT if n not in names]
        return self.step(
            "mcp",
            bool(names) and not missing,
            f"{len(names)} tools" + (f", missing {missing}" if missing else ""),
        )

    # -- the model backend, faked ------------------------------------------

    def model(self) -> bool:
        local = self.row["model"] == "local"
        with PortPool() as pool:
            up_port, gw_port = pool.take(), pool.take()
            pool.release()
            with FakeUpstream(up_port) as up:
                upstream = f"http://127.0.0.1:{up_port}"
                if local:
                    self.set_config(llm_backend="openai-compatible", llm_base_url=upstream + "/v1")
                # The router speaks Anthropic Messages on --upstream and OpenAI
                # chat completions on --openai-upstream. It translates neither.
                kind = "anthropic-compatible" if local else "anthropic"
                argv = [
                    "daisugi",
                    "router",
                    "serve",
                    "--port",
                    str(gw_port),
                    "--upstream",
                    upstream,
                    "--upstream-kind",
                    kind,
                    "--data-dir",
                    str(self.data),
                ]
                if local:
                    argv += ["--openai-upstream", upstream, "--openai-cheap-model", ""]
                router = subprocess.Popen(
                    argv,
                    cwd=self.home,
                    env=self.env(),
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                    text=True,
                    start_new_session=True,
                )
                status, body, counted = None, "", None
                chat_status, chat_body = None, ""
                try:
                    if _wait_port(gw_port, router):
                        status, body = _post_messages(gw_port)
                        counted, _ = _post_messages(gw_port, count_tokens=True)
                        if local:
                            chat_status, chat_body = _post_chat(gw_port)
                finally:
                    router.terminate()
                    try:
                        out, _ = router.communicate(timeout=10)
                    except subprocess.TimeoutExpired:
                        router.kill()
                        out, _ = router.communicate()
                    self.log.append(f"$ {shlex.join(argv)}\n{out}\nupstream saw: {up.paths}\n")
                # The router speaks Anthropic Messages to the upstream in both
                # cases; a self-hosted kind only changes who answers
                # count_tokens: the router itself, since most local hosts lack it.
                reached = "POST /v1/messages" in up.paths
                counted_up = "POST /v1/messages/count_tokens" in up.paths
                sent = up.bodies.get("POST /v1/messages", {})
                chat_sent = up.bodies.get("POST /v1/chat/completions", {})
        ok = status == 200 and "pong" in body and reached and counted == 200
        ok = ok and counted_up is (not local)
        # The body the host got is the Messages body the harness sent.
        ok = ok and sent.get("messages") == [{"role": "user", "content": "ping"}]
        if local:
            chat_ok = (
                chat_status == 200
                and "pong" in chat_body
                and chat_sent.get("messages") == [{"role": "user", "content": "ping"}]
            )
            ok = ok and chat_ok
        cfg = self.run(["daisugi", "config", "--json"])
        backend = None
        with contextlib.suppress(json.JSONDecodeError):
            v = json.loads(cfg.stdout).get("llm_backend")
            backend = v.get("value") if isinstance(v, dict) else v
        if local and backend != "openai-compatible":
            ok = False
        return self.step(
            "model",
            ok,
            f"router {status}, upstream {'reached' if reached else 'not reached'}, "
            f"count_tokens {counted} {'upstream' if counted_up else 'local'}, llm_backend {backend}"
            + (f", chat {chat_status}" if local else ""),
        )

    def uninstall(self) -> bool:
        if self.row["harness"] not in ("claude", "codex"):
            return self.step("uninstall", True, "n/a")
        p = self.run(["daisugi", "install", "--uninstall", "--yes"])
        gone = self.hook_command() is None
        if self.row["harness"] == "codex":
            gone = gone and not (self.home / ".codex/rules/opendaisugi.rules").exists()
        if self.herdr:
            gone = gone and not any(self.report_hooks().values())
        return self.step(
            "uninstall",
            p.returncode == 0 and gone,
            f"exit {p.returncode}, hook {'gone' if gone else 'left'}",
        )

    def go(self) -> dict[str, Any]:
        self.setup()
        for name in STEPS:
            try:
                getattr(self, name)()
            except Exception as exc:  # noqa: BLE001 - one row's crash is that row's failure
                self.step(name, False, f"{type(exc).__name__}: {exc}"[:200])
        ok = all(v[0] for v in self.steps.values())
        return {"id": self.id, **self.row, "ok": ok, "steps": self.steps}


def _wait_port(port: int, proc: subprocess.Popen, seconds: float = 30) -> bool:
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            return False
        with contextlib.suppress(OSError), socket.create_connection(("127.0.0.1", port), 0.2):
            return True
        time.sleep(0.1)
    return False


def _post_messages(port: int, count_tokens: bool = False) -> tuple[int | None, str]:
    body = json.dumps(
        {
            "model": "claude-sonnet-4-5",
            "max_tokens": 16,
            "messages": [{"role": "user", "content": "ping"}],
        }
    ).encode()
    req = (
        f"POST /v1/messages{'/count_tokens' if count_tokens else ''} HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\n"
        "content-type: application/json\r\nx-api-key: fake\r\n"
        "anthropic-version: 2023-06-01\r\n"
        f"content-length: {len(body)}\r\nconnection: close\r\n\r\n"
    ).encode() + body
    with socket.create_connection(("127.0.0.1", port), 30) as s:
        s.sendall(req)
        data = b""
        while chunk := s.recv(65536):
            data += chunk
    head, _, rest = data.partition(b"\r\n\r\n")
    try:
        status = int(head.split(b" ", 2)[1])
    except (IndexError, ValueError):
        return None, ""
    return status, rest.decode("utf-8", "replace")


def _post_chat(port: int) -> tuple[int | None, str]:
    """One OpenAI chat completion through the router's OpenAI wire."""
    body = json.dumps(
        {"model": "local-model", "messages": [{"role": "user", "content": "ping"}]}
    ).encode()
    req = (
        f"POST /v1/chat/completions HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\n"
        "content-type: application/json\r\nauthorization: Bearer fake\r\n"
        f"content-length: {len(body)}\r\nconnection: close\r\n\r\n"
    ).encode() + body
    with socket.create_connection(("127.0.0.1", port), 30) as s:
        s.sendall(req)
        data = b""
        while chunk := s.recv(65536):
            data += chunk
    head, _, rest = data.partition(b"\r\n\r\n")
    try:
        status = int(head.split(b" ", 2)[1])
    except (IndexError, ValueError):
        return None, ""
    return status, rest.decode("utf-8", "replace")


def _real_node() -> str | None:
    """The node binary itself, not a version-manager shim that reads the
    caller's own config (the rows run with a bare environment)."""
    exe = shutil.which("node")
    if exe is None:
        return None
    try:
        p = subprocess.run(
            [exe, "-p", "process.execPath"], capture_output=True, text=True, timeout=20, check=True
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return p.stdout.strip() or None


def table(results: list[dict[str, Any]]) -> str:
    steps = STEPS
    lines = [
        "| " + " | ".join(["floor", "harness", "port", "fence", "model", *steps, "result"]) + " |",
        "|" + "---|" * (len(steps) + 6),
    ]
    for r in results:
        cells = [r.get("floor", "-"), r["harness"], r["port"], r["fence"], r["model"]]
        cells += ["pass" if r["steps"].get(s, (False,))[0] else "FAIL" for s in steps]
        cells.append("pass" if r["ok"] else "FAIL")
        lines.append("| " + " | ".join(cells) + " |")
    return "\n".join(lines)


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--work", required=True, type=Path, help="scratch folder on real disk")
    ap.add_argument("--python", default=str(Path(sys.executable).parent / "daisugi"))
    ap.add_argument("--go", default=str(REPO / "clients/go/daisugi"))
    ap.add_argument("--rust", default=str(REPO / "clients/rust/target/release/daisugi"))
    ap.add_argument("--node", default=_real_node(), help="node 22 or newer, for the pi rows")
    ap.add_argument("--herdr", default=shutil.which("herdr"), help="herdr, for the herdr rows")
    ap.add_argument("--only", action="append", help="a row id, or a port name; repeatable")
    ap.add_argument("--json", type=Path, help="write the results here")
    ap.add_argument("--keep", action="store_true", help="keep each row's scratch HOME")
    args = ap.parse_args()

    binaries = {"python": args.python, "go": args.go, "rust": args.rust}
    rows = all_rows()
    if args.only:
        rows = [r for r in rows if row_id(r) in args.only or r["port"] in args.only]
    work = args.work.resolve()
    (work / "logs").mkdir(parents=True, exist_ok=True)
    results = []
    for n, row in enumerate(rows, 1):
        exe = binaries[row["port"]]
        if not Path(exe).is_file():
            results.append(
                {
                    "id": row_id(row),
                    **row,
                    "ok": False,
                    "steps": {"init": (False, f"no binary {exe}")},
                }
            )
            continue
        resolved = {k: str(Path(v).resolve()) for k, v in binaries.items()}
        if args.herdr:
            resolved["herdr"] = str(Path(args.herdr).resolve())
        r = Row(row, resolved, work / f"r{n:02d}", args.node)
        res = r.go()
        (work / "logs" / f"{r.id}.log").write_text("\n".join(r.log))
        if not args.keep:
            shutil.rmtree(r.base, ignore_errors=True)
        results.append(res)
        mark = "pass" if res["ok"] else "FAIL"
        bad = {k: v[1] for k, v in res["steps"].items() if not v[0]}
        print(f"{mark}  {r.id}" + (f"  {bad}" if bad else ""), flush=True)
    print()
    print(table(results))
    for pair, why in EXCLUDED.items():
        print(f"\nNot a configuration: {' x '.join(v for _, v in sorted(pair))}: {why}.")
    if args.json:
        args.json.write_text(json.dumps(results, indent=2) + "\n")
    return 0 if all(r["ok"] for r in results) else 1


if __name__ == "__main__":
    sys.exit(main())
