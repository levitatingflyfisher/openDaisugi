"""Synthetic stage-K2 cases: `daisugi run` (the supervisor: verify, per-step
verify, approval, the four executors, stage-2 postconditions, receipts,
integrity, the journal) and `daisugi orchestrate` (decomposition, sizing,
budgets, the task executor, synthesis, Tier-0 reuse), run through the
Python oracle.

    uv run --no-sync python clients/k2_cases.py [--out clients/fixtures/k2] [--only NAME]

Each case runs a command as garden_cases runs one: a scratch HOME, the fake
`claude` and the fake model server answering only exact request bytes, and
the exit code, stdout, stderr, the tree after and the model requests
recorded. A step that touches the world touches only the scratch HOME.

Three values differ run to run and are made stable here, on top of
garden_cases' normalization: a run's id (run_<hex8>), how long a step took
(duration_ms, and the "1.2 ms" a run prints), and a receipt's
evidence_hash, which is the SHA-256 of evidence holding duration_ms. The
hash is checked against its own row's evidence and recorded as
"{HASH OK}" or "{HASH BAD}". Every path, key and task is synthetic.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import sys
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parent))

import agentic_fakes  # noqa: E402 - the fake claude and sprig of an agentic step
import garden_cases  # noqa: E402 - sibling module, run as a script
from fixture_paths import fixed_root  # noqa: E402
from garden_cases import (  # noqa: E402
    PY_CLI,
    body_id,
    record_replies,
    run_case,
    write_jsonl,
)
from pathway_cases import REPO, lexical, pathway, put_row, row_spec  # noqa: E402

FIXTURE_DIR = REPO / "clients" / "fixtures" / "k2"
SCRATCH = Path(
    os.environ.get("DAISUGI_K2_SCRATCH") or Path.home() / "opendaisugi-scratch" / "k2" / "runs"
)
CASE_VERSION = 1
CONFIG = ".opendaisugi/config.yaml"
LEX = {CONFIG: {"text": "matcher_model: lexical\n"}}
KEY = {"ANTHROPIC_API_KEY": "sk-test-k2-000000000000"}
API = {**KEY, "OPENDAISUGI_LLM_BACKEND": "api"}
CC = {"OPENDAISUGI_LLM_BACKEND": "claude-code"}

# ---------------------------------------------------------------------------
# Normalization
# ---------------------------------------------------------------------------

garden_cases._MINTED.append((re.compile(r"\brun_[0-9a-f]{8}\b"), "run"))
_JSON_MS = re.compile(r'(\\"duration_ms\\": )-?[0-9][0-9.eE+-]*')
_TEXT_MS = re.compile(r"[0-9]+\.[0-9] ms\)")
_EVIDENCE_MS = re.compile(r'("duration_ms": )-?[0-9][0-9.eE+-]*')
_TOTAL_MS = re.compile(r'("total_duration_ms": \{"float": ")[^"]*(")')
_generic_normalize = garden_cases.normalize


def _receipts(result: dict[str, Any]) -> None:
    from opendaisugi.models import compute_evidence_hash

    for entry in (result.get("tree") or {}).values():
        tables = (entry.get("db") or {}).get("tables") or {}
        for row in tables.get("receipts", []):
            text = row.get("evidence_json")
            if not isinstance(text, str):
                continue
            try:
                good = compute_evidence_hash(json.loads(text)) == row.get("evidence_hash")
            except ValueError:
                good = False
            row["evidence_hash"] = "{HASH OK}" if good else "{HASH BAD}"
            row["evidence_json"] = _EVIDENCE_MS.sub(r'\1"{MS}"', text)


_WARN = re.compile(r"^.*?:\d+: (\w*Warning): (.*)$")


def _warnings(stderr: list[str]) -> list[str]:
    """Python prints a warning as `file:line: UserWarning: text` and the
    source line; keep `UserWarning: text` (the file is the oracle's)."""
    out: list[str] = []
    skip = False
    for line in stderr:
        if skip:
            skip = False
            if line.startswith("  "):
                continue
        m = _WARN.match(line)
        if m:
            out.append(f"{m.group(1)}: {m.group(2)}")
            skip = True
            continue
        out.append(line)
    return out


# A match starts only where a path can start, so a long run with no
# separator is scanned once, not once per character.
_AGENTIC_TMP = re.compile(r"(?<![^\s'\"\\])[^\s'\"\\]+/tmp/daisugi-agentic-[A-Za-z0-9_]+")
_AGENT_LIST = re.compile(r"(Invalid --agent '[^']+'; choose from )\[[^\]]+\]\.")


def normalize(result: dict[str, Any], home: str, t0: float) -> dict[str, Any]:
    _receipts(result)
    if isinstance(result.get("stderr"), list):
        result["stderr"] = _warnings(result["stderr"])
    result["stdout"] = _TEXT_MS.sub("{MS} ms)", result.get("stdout", ""))
    out = _generic_normalize(result, home, t0)
    text = json.dumps(out, ensure_ascii=True)
    text = _JSON_MS.sub(r"\1{MS}", text)
    text = _TOTAL_MS.sub(r"\1{MS}\2", text)
    text = _AGENTIC_TMP.sub("{AGENTIC_TMP}", text)
    text = _AGENT_LIST.sub(r"\1{AGENTS}.", text)
    return json.loads(text)


# run_case reads the module's normalize.
garden_cases.normalize = normalize
_generic_lay_out = garden_cases.lay_out


def lay_out(tree: dict[str, Any], home: Path, t0: float) -> None:
    """garden_cases.lay_out, plus "link" (symlink under {HOME}) and "sql"
    (SQLite statements run on a database once everything else is laid out)."""
    _generic_lay_out(
        {k: v for k, v in tree.items() if "link" not in v and "sql" not in v}, home, t0
    )
    for rel, spec in sorted(tree.items()):
        if "link" in spec:
            p = home / rel
            p.parent.mkdir(parents=True, exist_ok=True)
            os.symlink(spec["link"].replace("{HOME}", str(home)), p)
    if any("sql" in spec for spec in tree.values()):
        import sqlite3

        for rel, spec in sorted(tree.items()):
            if "sql" in spec:
                p = home / rel
                p.parent.mkdir(parents=True, exist_ok=True)
                con = sqlite3.connect(p)
                for stmt in spec["sql"]:
                    con.execute(garden_cases.fill_text(stmt, str(home), t0))
                con.commit()
                con.close()


garden_cases.lay_out = lay_out


def cmd_for(case: dict[str, Any], binary: str | None) -> list[str]:
    return PY_CLI if binary is None else [binary]


# ---------------------------------------------------------------------------
# Building blocks
# ---------------------------------------------------------------------------


def yml(obj: Any) -> dict[str, str]:
    """A file entry holding obj as YAML, as yaml.safe_dump writes it once
    {HOME} is filled in (a path in its place, so no quoting differs)."""
    import yaml

    stand_in = json.loads(json.dumps(obj).replace("{HOME}", "/HOMEDIR"))
    return {"text": yaml.safe_dump(stand_in, sort_keys=False).replace("/HOMEDIR", "{HOME}")}


def profiles_config(table: dict[str, dict[str, Any]], extra: str = "") -> dict[str, Any]:
    """config.yaml with an agent_profiles table. A base_url may name
    {PORT} or {DESK}: run_case writes the port once it is known."""
    lines = ["agent_profiles:"]
    for name, doc in table.items():
        lines.append(f"  {name}:")
        for k, v in doc.items():
            lines.append(f"    {k}: {json.dumps(v)}")
    return {CONFIG: {"text": extra + "\n".join(lines) + "\n"}}


def sentinel_key(name: str) -> str:
    """A case's sentinel key: it must never reach an output, a fixture,
    a ledger or a log; the fake model server logs it as {SENTINEL}."""
    return "sk-SENTINEL-" + name.replace(" ", "-")


def perm(**p: Any) -> dict[str, Any]:
    base: dict[str, Any] = {
        "file_read": [],
        "file_write": [],
        "network": False,
        "network_hosts": [],
        "shell": False,
        "shell_allowlist": [],
    }
    base.update(p)
    return base


def env_doc(i: int = 1, *, post=None, fallback=None, **p: Any) -> dict[str, Any]:
    d: dict[str, Any] = {
        "id": f"env_{i:08x}",
        "generated_by": "test",
        "task": f"task {i}",
        "permissions": perm(**p),
    }
    if post is not None:
        d["postconditions"] = post
    if fallback is not None:
        d["fallback"] = fallback
    return d


def plan_doc(steps: list[dict[str, Any]], i: int = 1) -> dict[str, Any]:
    return {"id": f"plan_{i:08x}", "source": "script", "task": f"task {i}", "steps": steps}


def sh(sid: str, cmd: str, deps=(), **kw) -> dict[str, Any]:
    return {"id": sid, "type": "shell", "command": cmd, "depends_on": list(deps), **kw}


def rd(sid: str, path: str, deps=(), **kw) -> dict[str, Any]:
    return {"id": sid, "type": "file_read", "path": path, "depends_on": list(deps), **kw}


def wr(sid: str, path: str, content: str, deps=(), **kw) -> dict[str, Any]:
    return {
        "id": sid,
        "type": "file_write",
        "path": path,
        "content": content,
        "depends_on": list(deps),
        **kw,
    }


def net(sid: str, url: str, deps=()) -> dict[str, Any]:
    return {"id": sid, "type": "network", "url": url, "depends_on": list(deps)}


def task(sid: str, prompt: str, deps=()) -> dict[str, Any]:
    return {"id": sid, "type": "task", "prompt": prompt, "depends_on": list(deps)}


W = "{HOME}/w"


def run_case_spec(
    name: str,
    steps: list[dict[str, Any]],
    envelope: dict[str, Any],
    *,
    flags=("--yes",),
    before=None,
    env=None,
    **kw,
) -> dict[str, Any]:
    tree: dict[str, Any] = {
        "p.yaml": yml(plan_doc(steps)),
        "e.yaml": yml(envelope),
        "w": {"dir": True},
    }
    tree.update(before or {})
    c: dict[str, Any] = {
        "kind": "cli",
        "name": name,
        "argv": ["run", "p.yaml", "-e", "e.yaml", *flags],
        "before": tree,
    }
    if env:
        c["env"] = env
    c.update(kw)
    return c


# ---------------------------------------------------------------------------
# `daisugi run`
# ---------------------------------------------------------------------------


def build_run_cases() -> list[dict[str, Any]]:
    C: list[dict[str, Any]] = []
    add = C.append
    echo = env_doc(shell=True, shell_allowlist=["echo", "false", "true", "printf"])
    rw = env_doc(file_read=[f"{W}/**"], file_write=[f"{W}/**"])
    # Shell.
    add(run_case_spec("run shell one step", [sh("s1", "echo hi")], echo))
    add(run_case_spec("run shell json", [sh("s1", "echo hi")], echo, flags=("--yes", "--json")))
    # PW-6: a data directory that holds '?': a plain file name to
    # Python's sqlite3 (the journal, the pathway store, the envelope cache).
    add(
        run_case_spec(
            "run data dir with a question mark",
            [sh("s1", "echo hi")],
            echo,
            flags=("--yes", "--data-dir", "{HOME}/d?x=1"),
        )
    )
    # PW-6: numbers past 64 bits in a plan and an envelope, kept as Python
    # keeps an int.
    big = 123456789012345678901234567890
    add(
        run_case_spec(
            "run big ints",
            [sh("s1", "echo hi", metadata={"n": big, "m": -big, "l": [big, 1]})],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                max_output_size_mb=big,
                post=[{"type": "file_size_range", "path": "w/none", "min": -big, "max": big}],
            ),
            flags=("--yes", "--json"),
        )
    )
    # PW-6: steps given as strings (JSON, then a Python literal), decoded as
    # coerce_step decodes them.
    add(
        run_case_spec(
            "run string steps",
            [
                json.dumps(sh("s1", "echo hi")),
                "{'id': 's2', 'type': 'shell', 'command': 'echo ' \"there\", "
                "'depends_on': ('s1',), 'metadata': {'n': 0x10}}",
            ],
            echo,
            flags=("--yes", "--json"),
        )
    )
    add(
        run_case_spec(
            "run shell two steps ordered",
            [sh("b", "echo second", deps=["a"]), sh("a", "echo first")],
            echo,
            flags=("--yes", "--json"),
        )
    )
    add(run_case_spec("run shell allowlist approves", [sh("s1", "echo hi")], echo, flags=()))
    add(
        run_case_spec(
            "run shell metachar not allowlisted", [sh("s1", "echo hi > x")], echo, flags=()
        )
    )
    add(
        run_case_spec(
            "run shell failed step", [sh("s1", "false"), sh("s2", "echo no", ["s1"])], echo
        )
    )
    add(
        run_case_spec(
            "run shell failed json",
            [sh("s1", "printf 'bad\\n'; false")],
            env_doc(
                shell=True, shell_allowlist=["printf", "false"], shell_allow_decomposition=True
            ),
            flags=("--yes", "--json"),
        )
    )
    add(
        run_case_spec(
            "run shell stderr merged",
            [sh("s1", "printf 'x' >&2")],
            env_doc(shell=True, shell_allowlist=["printf"], shell_allow_decomposition=True),
        )
    )
    add(
        run_case_spec(
            "run shell many lines",
            [sh("s1", "printf '1\\n2\\n3\\n4\\n5\\n6\\n7\\n'")],
            env_doc(shell=True, shell_allowlist=["printf"]),
        )
    )
    add(run_case_spec("run shell no output", [sh("s1", "true")], echo))
    add(run_case_spec("run shell non-ascii", [sh("s1", "echo héllo ☃")], echo))
    add(
        run_case_spec(
            "run shell control characters",
            [sh("s1", "printf '\\033[1mX\\033[0m\\tY\\r\\n'")],
            env_doc(shell=True, shell_allowlist=["printf"]),
            flags=("--yes", "--json"),
        )
    )
    add(
        run_case_spec(
            "run shell control characters text",
            [sh("s1", "printf '\\033[1mX\\033[0m\\tY\\r\\n'")],
            env_doc(shell=True, shell_allowlist=["printf"]),
        )
    )
    # Verify before run.
    add(run_case_spec("run rejected not allowlisted", [sh("s1", "rm -rf /work")], echo))
    add(
        run_case_spec(
            "run rejected json", [sh("s1", "rm -rf /work")], echo, flags=("--yes", "--json")
        )
    )
    add(run_case_spec("run rejected shell off", [sh("s1", "echo hi")], env_doc()))
    add(
        run_case_spec(
            "run rejected cycle", [sh("a", "echo a", ["b"]), sh("b", "echo b", ["a"])], echo
        )
    )
    add(run_case_spec("run rejected dangling dep", [sh("a", "echo a", ["zz"])], echo))
    add(
        run_case_spec(
            "run rejected read outside", [rd("s1", "/etc/hostname")], rw, flags=("--yes",)
        )
    )
    add(
        run_case_spec(
            "run rejected envelope inconsistent",
            [sh("s1", "echo hi")],
            env_doc(shell=False, shell_allowlist=["echo"]),
        )
    )
    # Approval.
    add(run_case_spec("run approval denied no tty", [rd("s1", f"{W}/a.txt")], rw, flags=()))
    add(
        run_case_spec(
            "run approval env never",
            [rd("s1", f"{W}/a.txt")],
            rw,
            flags=(),
            env={"DAISUGI_APPROVE": "never"},
        )
    )
    add(
        run_case_spec(
            "run approval env always",
            [rd("s1", f"{W}/a.txt")],
            rw,
            flags=(),
            env={"DAISUGI_APPROVE": " Always "},
            before={"w/a.txt": {"text": "one\n"}},
        )
    )
    add(
        run_case_spec(
            "run approval env interactive",
            [rd("s1", f"{W}/a.txt")],
            rw,
            flags=(),
            env={"DAISUGI_APPROVE": "interactive"},
        )
    )
    add(
        run_case_spec(
            "run approval env bogus",
            [rd("s1", f"{W}/a.txt")],
            rw,
            flags=(),
            env={"DAISUGI_APPROVE": "sometimes"},
        )
    )
    add(
        run_case_spec(
            "run approval env bogus json",
            [rd("s1", f"{W}/a.txt")],
            rw,
            flags=("--json",),
            env={"DAISUGI_APPROVE": "sometimes"},
        )
    )
    add(
        run_case_spec(
            "run yes over env never",
            [rd("s1", f"{W}/a.txt")],
            rw,
            env={"DAISUGI_APPROVE": "never"},
            before={"w/a.txt": {"text": "one\n"}},
        )
    )
    # file_read.
    add(
        run_case_spec(
            "run read ok",
            [rd("s1", f"{W}/a.txt")],
            rw,
            before={"w/a.txt": {"text": "line one\nline two\n"}},
        )
    )
    add(run_case_spec("run read missing", [rd("s1", f"{W}/none.txt")], rw))
    add(
        run_case_spec(
            "run read a directory", [rd("s1", f"{W}/d")], rw, before={"w/d": {"dir": True}}
        )
    )
    add(
        run_case_spec(
            "run read not utf8",
            [rd("s1", f"{W}/b.bin")],
            rw,
            flags=("--yes", "--json"),
            before={"w/b.bin": {"hex": "61ff62c3"}},
        )
    )
    add(
        run_case_spec(
            "run read symlink escape",
            [rd("s1", f"{W}/link")],
            rw,
            before={"w/link": {"link": "{HOME}/secret.txt"}, "secret.txt": {"text": "s\n"}},
        )
    )
    # file_write.
    add(run_case_spec("run write new file", [wr("s1", f"{W}/out/new.txt", "hello\n")], rw))
    add(
        run_case_spec(
            "run write overwrite",
            [wr("s1", f"{W}/a.txt", "new\n")],
            rw,
            before={"w/a.txt": {"text": "old\n"}},
        )
    )
    add(
        run_case_spec(
            "run write prior not utf8",
            [wr("s1", f"{W}/a.bin", "text")],
            rw,
            before={"w/a.bin": {"hex": "ff00ff"}},
        )
    )
    add(
        run_case_spec(
            "run write symlink target",
            [wr("s1", f"{W}/link", "x")],
            rw,
            before={"w/link": {"link": "{HOME}/w/real.txt"}, "w/real.txt": {"text": "r\n"}},
        )
    )
    add(
        run_case_spec(
            "run write then read",
            [wr("s1", f"{W}/a.txt", "abc"), rd("s2", f"{W}/a.txt", ["s1"])],
            rw,
            flags=("--yes", "--json"),
        )
    )
    add(run_case_spec("run write non-ascii content", [wr("s1", f"{W}/u.txt", "é☃\n")], rw))
    # network: a refused connection and a scheme verify refuses.
    add(
        run_case_spec(
            "run network refused",
            [net("s1", "http://127.0.0.1:9/x")],
            env_doc(network=True, network_hosts=["127.0.0.1"]),
        )
    )
    add(
        run_case_spec(
            "run network host not allowed",
            [net("s1", "http://example.invalid/x")],
            env_doc(network=True, network_hosts=["127.0.0.1"]),
        )
    )
    # Steps no executor runs.
    add(
        run_case_spec(
            "run task step has no executor",
            [task("t1", "say hi")],
            env_doc(),
        )
    )
    # Agentic steps (K2-7 retired): run carries the agentic executor, on
    # claude -p by default or on sprig with --agent sprig.
    g1 = {
        "id": "g1",
        "type": "agentic",
        "prompt": "fix it",
        "workspace": W,
        "tools": ["Read"],
        "depends_on": [],
    }
    g_env = env_doc(file_read=[f"{W}/**"])
    g_read = {"tool_name": "Read", "tool_input": {"file_path": f"{W}/a.txt"}}
    add(
        run_case_spec(
            "run agentic step runs",
            [g1],
            g_env,
            flags=("--yes", "--json"),
            before={"w/a.txt": {"text": "a\n"}},
            replies=[{"agentic": "fixed it", "calls": [g_read]}],
        )
    )
    add(
        run_case_spec(
            "run agentic step sprig",
            [g1],
            g_env,
            flags=("--yes", "--json", "--agent", "sprig"),
            before={"w/a.txt": {"text": "a\n"}},
            sprig="fake",
            replies=[
                {
                    "sprig": {"answer": "fixed it", "turns": 4, "model": "haiku", "usage": {}},
                    "calls": [{"tool": "read", "input": {"path": "a.txt"}}],
                }
            ],
        )
    )
    add(run_case_spec("run agentic dry run", [g1], g_env, flags=("--yes", "--json", "--dry-run")))
    # Agent profiles (mixed trees): a step names a profile; the child runs
    # on sprig on its wire, its key on descriptor 3.
    oai_table = {
        "oai": {"wire": "openai", "base_url": "http://127.0.0.1:{PORT}/v1", "key_env": "OAI_KEY"}
    }
    sk = sentinel_key("run agentic profile openai")
    add(
        run_case_spec(
            "run agentic profile openai",
            [{**g1, "profile": "oai", "preferred_model": "qwen3-coder"}],
            g_env,
            flags=("--yes", "--json"),
            before={"w/a.txt": {"text": "a\n"}, **profiles_config(oai_table)},
            env={"OAI_KEY": sk},
            sentinel=sk,
            sprig="fake",
            replies=[{"sprig": {"answer": "done", "turns": 2, "model_turns": 1, "usage": {}}}],
        )
    )
    add(
        run_case_spec(
            "run agentic profile unknown",
            [{**g1, "profile": "nope"}],
            g_env,
            flags=("--yes", "--json"),
            before=profiles_config(oai_table),
            sprig="fake",
        )
    )
    add(
        run_case_spec(
            "run agentic budget",
            [g1],
            g_env,
            flags=("--yes", "--json", "--agent", "sprig", "--tokens", "500", "--turns", "6"),
            sprig="fake",
            replies=[{"sprig": {"answer": "done", "turns": 2, "model_turns": 1, "usage": {}}}],
        )
    )
    add(
        run_case_spec(
            "run agentic budget bad",
            [g1],
            g_env,
            flags=("--yes", "--agent", "sprig", "--tokens", "-5"),
        )
    )
    add(
        run_case_spec(
            "run llm_check invariant",
            [sh("s1", "echo hi")],
            {
                **echo,
                "invariants": [
                    {
                        "type": "judge",
                        "description": "d",
                        "expr": {"op": "llm_check", "rule": "is it kind"},
                    }
                ],
            },
        )
    )
    # An llm_check asks the model once per verify: through `claude -p` (no
    # key, the fake claude on PATH), or through the HTTP backend.
    judge = {"type": "judge", "description": "d", "expr": {"op": "llm_check", "rule": "is it kind"}}
    yes = json.dumps({"satisfied": True, "rationale": "it is kind"})
    no = json.dumps({"satisfied": False, "rationale": "it is not"})
    for name, reply, extra in [
        ("holds", {"claude_raw": yes}, {}),
        ("not satisfied", {"claude_raw": no}, {}),
        ("dict literal", {"claude_raw": "{'satisfied': True, 'rationale': None}"}, {}),
        ("prose reply", {"claude_raw": "I think it is kind."}, {}),
        ("satisfied not bool", {"claude_raw": '{"satisfied": "no", "rationale": 3}'}, {}),
        ("claude fails", {"claude_raw": "", "stderr": "boom", "exit": 3}, {}),
        ("claude args", {"claude_raw": yes}, {"env": {"DAISUGI_CLAUDE_ARGS": "--verbose"}}),
    ]:
        add(
            run_case_spec(
                f"run llm_check invariant {name}",
                [sh("s1", "echo hi")],
                {**echo, "invariants": [judge]},
                replies=[reply],
                **extra,
            )
        )
    for name, reply, extra in [
        ("holds", {"http": yes}, {}),
        ("not satisfied", {"http": no}, {}),
        ("not json", {"http": "maybe"}, {}),
        ("list reply", {"http": "[1, 2]"}, {}),
        ("server error", {"http_status": 500, "body": '{"error": "x"}'}, {}),
        (
            "check model",
            {"http": yes},
            {"env": {**API, "OPENDAISUGI_LLM_CHECK_MODEL": "anthropic/claude-sonnet-4-5"}},
        ),
    ]:
        add(
            run_case_spec(
                f"run llm_check invariant api {name}",
                [sh("s1", "echo hi")],
                {**echo, "invariants": [judge]},
                replies=[reply],
                env=extra.get("env", API),
            )
        )
    add(
        run_case_spec(
            "run llm_check invariant api no key",
            [sh("s1", "echo hi")],
            {**echo, "invariants": [judge]},
            env={"OPENDAISUGI_LLM_BACKEND": "api"},
        )
    )
    add(
        run_case_spec(
            "run llm_check invariant nested",
            [sh("s1", "echo hi")],
            {
                **echo,
                "invariants": [
                    {
                        "type": "judge",
                        "description": "d",
                        "expr": {
                            "op": "and",
                            "children": [
                                {"op": "not", "child": {"op": "llm_check", "rule": "is it rude"}},
                                {
                                    "op": "forall_steps",
                                    "pred": {"op": "equals", "path": "type", "value": "shell"},
                                },
                            ],
                        },
                    }
                ],
            },
            replies=[{"claude_raw": no}],
        )
    )
    add(
        run_case_spec(
            "run llm_check invariant physical",
            [sh("s1", "echo hi")],
            {**echo, "stakes": "physical", "invariants": [judge]},
        )
    )
    add(
        run_case_spec(
            "run llm_check invariant not enforced",
            [sh("s1", "echo hi")],
            {**echo, "invariants": [{**judge, "enforce": False}]},
        )
    )
    # A postcondition that asks a model: once over the plan before the run,
    # once over each completed step (stage 2).
    post_judge = [{"type": "judge", "expr": {"op": "llm_check", "rule": "is the output kind"}}]
    for name, replies in [
        ("holds", [{"http": yes}, {"http": yes}]),
        ("stage2 not satisfied", [{"http": yes}, {"http": no}]),
        ("stage2 not json", [{"http": yes}, {"http": "maybe"}]),
        ("stage1 not satisfied", [{"http": no}]),
    ]:
        add(
            run_case_spec(
                f"run llm_check postcondition {name}",
                [sh("s1", "echo hi")],
                env_doc(shell=True, shell_allowlist=["echo"], post=post_judge),
                replies=replies,
                env=API,
            )
        )
    add(
        run_case_spec(
            "run llm_check postcondition two steps",
            [sh("s1", "echo one"), sh("s2", "echo two", ["s1"])],
            env_doc(shell=True, shell_allowlist=["echo"], post=post_judge),
            replies=[{"claude_raw": yes}, {"claude_raw": yes}, {"claude_raw": no}],
            flags=("--yes", "--json"),
        )
    )
    # Named definitions: no command builds an alias registry, so every
    # alias is unresolved, in the oracle's words.
    alias = {"op": "alias", "name": "no_secrets", "args": {}}
    add(
        run_case_spec(
            "run alias invariant",
            [sh("s1", "echo hi")],
            {**echo, "invariants": [{"type": "named", "description": "d", "expr": alias}]},
        )
    )
    add(
        run_case_spec(
            "run alias invariant nested",
            [sh("s1", "echo hi")],
            {
                **echo,
                "invariants": [
                    {"type": "named", "description": "d", "expr": {"op": "not", "child": alias}},
                ],
            },
        )
    )
    add(
        run_case_spec(
            "run alias postcondition",
            [sh("s1", "echo hi")],
            env_doc(shell=True, shell_allowlist=["echo"], post=[{"type": "named", "expr": alias}]),
        )
    )
    add(
        run_case_spec(
            "run alias postcondition nested",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                post=[{"type": "named", "expr": {"op": "or", "children": [alias]}}],
            ),
        )
    )
    add(
        run_case_spec(
            "run alias postcondition not enforced",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                post=[{"type": "named", "expr": alias, "enforce": False}],
            ),
        )
    )
    # Postcondition exprs stage 2 cannot read.
    add(
        run_case_spec(
            "run postcondition expr not a dict",
            [sh("s1", "echo hi")],
            env_doc(shell=True, shell_allowlist=["echo"], post=[{"type": "t", "expr": "x"}]),
        )
    )
    add(
        run_case_spec(
            "run postcondition expr does not parse",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True, shell_allowlist=["echo"], post=[{"type": "t", "expr": {"op": "zz"}}]
            ),
            # The oracle raises a ValidationError out of verify (K2-8).
            go_refuses=True,
        )
    )
    # Stage 2 and step postconditions.
    add(
        run_case_spec(
            "run stage2 exit code violated",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                post=[{"type": "exit_code", "expected": 1}],
            ),
        )
    )
    add(
        run_case_spec(
            "run stage2 exit code holds",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                post=[{"type": "exit_code", "expected": 0}],
            ),
        )
    )
    add(
        run_case_spec(
            "run stage2 file exists",
            [wr("s1", f"{W}/made.txt", "m")],
            env_doc(
                file_write=[f"{W}/**"],
                post=[{"type": "file_exists", "path": f"{W}/made.txt"}],
            ),
        )
    )
    add(
        run_case_spec(
            "run stage2 file missing",
            [wr("s1", f"{W}/made.txt", "m")],
            env_doc(
                file_write=[f"{W}/**"],
                post=[{"type": "file_exists", "path": f"{W}/other.txt"}],
            ),
            flags=("--yes", "--json"),
        )
    )
    add(
        run_case_spec(
            "run stage2 size range",
            [wr("s1", f"{W}/made.txt", "12345")],
            env_doc(
                file_write=[f"{W}/**"],
                post=[{"type": "file_size_range", "path": f"{W}/made.txt", "min": 1, "max": 3}],
            ),
        )
    )
    add(
        run_case_spec(
            "run stage2 not enforced",
            [sh("s1", "echo hi")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                post=[{"type": "exit_code", "expected": 3, "enforce": False}],
            ),
        )
    )
    add(
        run_case_spec(
            "run step postcondition path present",
            [sh("s1", "echo hi", postcondition={"type": "evidence", "path": "stdout"})],
            echo,
        )
    )
    add(
        run_case_spec(
            "run step postcondition path absent",
            [sh("s1", "echo hi", postcondition={"type": "evidence", "path": "nope"})],
            echo,
        )
    )
    add(
        run_case_spec(
            "run step postcondition no path",
            [sh("s1", "echo hi", postcondition={"type": "evidence"})],
            echo,
        )
    )
    # Dry run.
    add(
        run_case_spec(
            "run dry run",
            [sh("s1", "echo hi"), rd("s2", f"{W}/a.txt"), wr("s3", f"{W}/b.txt", "héllo")],
            env_doc(
                shell=True,
                shell_allowlist=["echo"],
                file_read=[f"{W}/**"],
                file_write=[f"{W}/**"],
            ),
            flags=("--dry-run", "--yes"),
        )
    )
    add(
        run_case_spec(
            "run dry run network",
            [net("s1", "http://127.0.0.1:9/x")],
            env_doc(network=True, network_hosts=["127.0.0.1"]),
            flags=("--dry-run", "--yes", "--json"),
        )
    )
    add(
        run_case_spec(
            "run dry run task", [task("t1", "hi")], env_doc(), flags=("--dry-run", "--yes")
        )
    )
    # Data dir.
    add(
        run_case_spec(
            "run data dir", [sh("s1", "echo hi")], echo, flags=("--yes", "--data-dir", "dd")
        )
    )
    # Reading the files.
    bad = {
        "p.yaml": yml(plan_doc([sh("s1", "echo hi")])),
        "w": {"dir": True},
    }
    add(
        {
            "kind": "cli",
            "name": "run envelope not yaml",
            "argv": ["run", "p.yaml", "-e", "e.yaml"],
            "before": {**bad, "e.yaml": {"text": "a: [\n"}},
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run envelope invalid",
            "argv": ["run", "p.yaml", "-e", "e.yaml"],
            "before": {**bad, "e.yaml": {"text": "generated_by: x\n"}},
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run envelope nan",
            "argv": ["run", "p.yaml", "-e", "e.yaml", "--yes"],
            "before": {
                **bad,
                "e.yaml": {
                    "text": "generated_by: x\ntask: t\npermissions:\n  shell: true\n"
                    "  shell_allowlist:\n  - echo\n  max_output_size_mb: .nan\n"
                },
            },
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run plan not yaml",
            "argv": ["run", "p.yaml", "-e", "e.yaml"],
            "before": {"p.yaml": {"text": "steps: {\n"}, "e.yaml": yml(echo)},
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run plan invalid step",
            "argv": ["run", "p.yaml", "-e", "e.yaml"],
            "before": {
                "p.yaml": yml(plan_doc([{"id": "s1", "type": "shell"}])),
                "e.yaml": yml(echo),
            },
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run plan missing",
            "argv": ["run", "nope.yaml", "-e", "e.yaml"],
            "before": {"e.yaml": yml(echo)},
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run envelope missing",
            "argv": ["run", "p.yaml", "-e", "nope.yaml"],
            "before": {"p.yaml": yml(plan_doc([sh("s1", "echo hi")]))},
        }
    )
    add(
        {
            "kind": "cli",
            "name": "run no envelope option",
            "argv": ["run", "p.yaml"],
            "before": {"p.yaml": yml(plan_doc([]))},
        }
    )
    add(run_case_spec("run empty plan", [], echo, flags=("--yes", "--json")))
    return C


# ---------------------------------------------------------------------------
# `daisugi orchestrate`
# ---------------------------------------------------------------------------


def decomposed(*steps: dict[str, Any]) -> str:
    return json.dumps({"steps": list(steps)})


def answer(text: str) -> str:
    return json.dumps({"answer": text})


def orch(
    name: str,
    prompt: str,
    *,
    envelope: dict[str, Any] | None = None,
    flags=(),
    env=None,
    replies=None,
    before=None,
    **kw,
) -> dict[str, Any]:
    tree: dict[str, Any] = dict(LEX)
    argv = ["orchestrate", prompt]
    if envelope is not None:
        tree["e.yaml"] = yml(envelope)
        argv += ["--envelope", "e.yaml"]
    tree.update(before or {})
    c: dict[str, Any] = {
        "kind": "cli",
        "name": name,
        "argv": argv + list(flags),
        "before": tree,
        "env": dict(API if env is None else env),
    }
    if replies:
        c["replies"] = replies
    c.update(kw)
    return c


def build_orchestrate_cases() -> list[dict[str, Any]]:
    C: list[dict[str, Any]] = []
    add = C.append
    P = "List three risks of the plan"
    none = env_doc()
    two = decomposed(
        {"id": "a", "type": "task", "prompt": "Name one risk"},
        {"id": "b", "type": "task", "prompt": "Name another risk", "depends_on": ["a"]},
    )
    # Decomposition, task steps and synthesis on the HTTP backend.
    add(
        orch(
            "orch api two tasks",
            P,
            envelope=none,
            replies=[
                {"http": two},
                {"http": "risk one"},
                {"http": "risk two"},
                {"http": answer("Risk one; risk two.")},
            ],
        )
    )
    add(
        orch(
            "orch api json",
            P,
            envelope=none,
            flags=("--json",),
            replies=[
                {"http": two},
                {"http": "risk one"},
                {"http": "risk two"},
                {"http": answer("Risk one; risk two.")},
            ],
        )
    )
    add(
        orch(
            "orch api cost",
            P,
            envelope=none,
            flags=("--cost",),
            replies=[
                {"http": two},
                {"http": "risk one"},
                {"http": "risk two"},
                {"http": answer("Both.")},
            ],
        )
    )
    add(
        orch(
            "orch api deterministic synthesis",
            P,
            envelope=none,
            flags=("--deterministic-synthesis",),
            replies=[{"http": two}, {"http": "risk one\n"}, {"http": "  "}],
        )
    )
    add(
        orch(
            "orch api synthesis empty answer",
            P,
            envelope=none,
            replies=[{"http": two}, {"http": "r1"}, {"http": "r2"}, {"http": answer("  ")}],
        )
    )
    add(
        orch(
            "orch api synthesis fails",
            P,
            envelope=none,
            replies=[
                {"http": two},
                {"http": "r1"},
                {"http": "r2"},
                {"http_status": 500, "body": "{}"},
            ],
        )
    )
    add(
        orch(
            "orch api synthesis reask",
            P,
            envelope=none,
            flags=("--json",),
            replies=[
                {"http": two},
                {"http": "r1"},
                {"http": "r2"},
                {"http": "no"},
                {"http": answer("ok")},
            ],
        )
    )
    # A hard subtask sizes to the frontier; a budget downgrades it.
    hard = decomposed(
        {"id": "h", "type": "task", "prompt": "Design the security architecture and prove it"}
    )
    add(
        orch(
            "orch sizing frontier",
            P,
            envelope=none,
            flags=("--json",),
            replies=[{"http": hard}, {"http": "done"}, {"http": answer("A.")}],
        )
    )
    add(
        orch(
            "orch budget downgrades",
            P,
            envelope=none,
            flags=("--budget", "3000"),
            replies=[{"http": hard}, {"http": "done"}, {"http": answer("A.")}],
        )
    )
    add(
        orch(
            "orch budget unaffordable not strict",
            P,
            envelope=none,
            flags=("--budget", "1000", "--json"),
            replies=[{"http": two}, {"http": "r1"}, {"http": "r2"}, {"http": answer("A.")}],
        )
    )
    add(
        orch(
            "orch budget strict stops",
            P,
            envelope=none,
            flags=("--budget", "1000", "--strict-budget"),
            replies=[{"http": two}],
        )
    )
    add(
        orch(
            "orch budget strict crossed",
            P,
            envelope=none,
            flags=("--budget", "2010", "--strict-budget", "--json"),
            replies=[{"http": two}, {"http": "r1"}, {"http": "r2"}],
        )
    )
    add(
        orch(
            "orch budget spent synth deterministic",
            P,
            envelope=none,
            flags=("--budget", "2019"),
            replies=[{"http": two}, {"http": "r1"}],
        )
    )
    add(
        orch(
            "orch fan-in raises difficulty",
            P,
            envelope=none,
            flags=("--json", "--deterministic-synthesis"),
            replies=[
                {
                    "http": decomposed(
                        {"id": "a", "type": "task", "prompt": "a"},
                        {"id": "b", "type": "task", "prompt": "b"},
                        {"id": "c", "type": "task", "prompt": "c"},
                        {"id": "d", "type": "task", "prompt": "d", "depends_on": ["a", "b", "c"]},
                    )
                },
                {"http": "1"},
                {"http": "2"},
                {"http": "3"},
                {"http": "4"},
            ],
        )
    )
    # A failed task step.
    add(
        orch(
            "orch task call fails",
            P,
            envelope=none,
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http_status": 500, "body": '{"error": "down"}'},
                {"http": answer("partial")},
            ],
        )
    )
    add(
        orch(
            "orch task call fails json",
            P,
            envelope=none,
            flags=("--json",),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http_status": 500, "body": '{"error": "down"}'},
                {"http": "second try"},
                {"http": answer("ok")},
            ],
        )
    )
    # Decomposition failures.
    add(orch("orch no steps", P, envelope=none, replies=[{"http": decomposed()}]))
    add(
        orch(
            "orch no steps json",
            P,
            envelope=none,
            flags=("--json",),
            replies=[{"http": decomposed()}],
        )
    )
    add(
        orch(
            "orch decomposition cycle",
            P,
            envelope=none,
            replies=[
                {
                    "http": decomposed(
                        {"id": "a", "type": "task", "prompt": "a", "depends_on": ["b"]},
                        {"id": "b", "type": "task", "prompt": "b", "depends_on": ["a"]},
                    )
                }
            ],
        )
    )
    add(
        orch(
            "orch decomposition out of policy",
            P,
            envelope=none,
            replies=[{"http": decomposed({"id": "a", "type": "shell", "command": "rm -rf /"})}],
        )
    )
    add(
        orch(
            "orch decomposition missing field",
            P,
            envelope=none,
            replies=[{"http": decomposed({"id": "a", "type": "shell"})}],
        )
    )
    add(
        orch(
            "orch decomposition bad type",
            P,
            envelope=none,
            replies=[
                {"http": decomposed({"id": "a", "type": "email"})},
                {"http": decomposed({"id": "a", "type": "email"})},
                {"http": decomposed({"id": "a", "type": "email"})},
            ],
        )
    )
    add(
        orch(
            "orch decomposition call fails",
            P,
            envelope=none,
            replies=[{"http_status": 500, "body": "{}"}],
        )
    )
    add(
        orch(
            "orch decomposition nan",
            P,
            envelope=none,
            replies=[
                {
                    "http": '{"steps": [{"id": "a", "type": "task", "prompt": "a", "skill_input": {"x": NaN}}]}'
                },
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
                {"http": answer("ok")},
            ],
        )
    )
    # Deterministic steps the model chose, run under the envelope.
    shenv = env_doc(shell=True, shell_allowlist=["echo"])
    add(
        orch(
            "orch shell steps",
            P,
            envelope=shenv,
            flags=("--deterministic-synthesis",),
            replies=[
                {
                    "http": decomposed(
                        {"id": "s", "type": "shell", "command": "echo risk"},
                        {"id": "t", "type": "shell", "command": "echo two", "depends_on": ["s"]},
                    )
                }
            ],
        )
    )
    add(
        orch(
            "orch shell step fails",
            P,
            envelope=env_doc(shell=True, shell_allowlist=["false"]),
            replies=[
                {"http": decomposed({"id": "s", "type": "shell", "command": "false"})},
                {"http": answer("nothing")},
            ],
        )
    )
    add(
        orch(
            "orch skill step no handler",
            P,
            envelope=none,
            replies=[
                {"http": decomposed({"id": "k", "type": "skill", "skill_id": "sum"})},
                {"http": answer("none")},
            ],
        )
    )
    add(
        orch(
            "orch mcp step no transport",
            P,
            envelope=env_doc(mcp_allowlist=["gh/*"]),
            replies=[
                {"http": decomposed({"id": "m", "type": "mcp", "server": "gh", "tool": "list"})},
                {"http": answer("none")},
            ],
        )
    )
    # The claude-code backend.
    add(
        orch(
            "orch claude-code two tasks",
            P,
            envelope=none,
            env=CC,
            flags=("--json", "--cost"),
            replies=[
                {"claude": two},
                {"claude": "risk one"},
                {"claude": "risk two"},
                {"claude": answer("Both risks.")},
            ],
        )
    )
    add(
        orch(
            "orch claude-code text",
            P,
            envelope=none,
            env=CC,
            flags=("--cost",),
            replies=[
                {"claude": two},
                {"claude": "risk one"},
                {"claude": "risk two"},
                {"claude": answer("Both risks.")},
            ],
        )
    )
    add(
        orch(
            "orch claude-code task is_error",
            P,
            envelope=none,
            env=CC,
            replies=[
                {"claude": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"claude_is_error": "overloaded"},
                {"claude": answer("x")},
            ],
        )
    )
    add(
        orch(
            "orch claude-code task not json",
            P,
            envelope=none,
            env=CC,
            flags=("--json",),
            replies=[
                {"claude": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"claude_raw": "plain words"},
                {"claude": answer("x")},
            ],
        )
    )
    add(
        orch(
            "orch claude-code task exits",
            P,
            envelope=none,
            env=CC,
            replies=[
                {"claude": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"claude_raw": "", "stderr": "boom", "exit": 3},
                {"claude": answer("x")},
            ],
        )
    )
    add(
        orch(
            "orch claude args forwarded",
            P,
            envelope=none,
            env={**CC, "DAISUGI_CLAUDE_ARGS": "--max-turns 2"},
            flags=("--deterministic-synthesis",),
            replies=[
                {"claude": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"claude": "r"},
            ],
        )
    )
    # No envelope given: one is generated first.
    add(
        orch(
            "orch generates envelope",
            P,
            flags=("--deterministic-synthesis",),
            replies=[
                {
                    "http": json.dumps(
                        {"generated_by": "m", "task": P, "permissions": perm(), "invariants": []}
                    )
                },
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    add(
        orch(
            "orch generated envelope fails",
            P,
            replies=[{"http_status": 500, "body": "{}"}],
        )
    )
    add(
        orch(
            "orch stakes low no default",
            P,
            flags=("--stakes", "low"),
        )
    )
    # Tier-0 reuse of a distilled pathway: decomposition skipped.
    T = "Run the tests and read the output"
    from opendaisugi.models import ActionPlan, ShellStep

    def with_local_db(*pws: Any) -> dict[str, Any]:
        from opendaisugi.pathway_local import _without_task_text

        stmts = [
            "CREATE TABLE IF NOT EXISTS pathway_local (id TEXT PRIMARY KEY, body TEXT NOT NULL)"
        ]
        for p in pws:
            body = _without_task_text(p).model_dump_json().replace("'", "''")
            stmts.append(f"INSERT INTO pathway_local (id, body) VALUES ('{p.id}', '{body}')")
        return {
            ".opendaisugi/pathways.db": {"db": {"rows": [row_spec(put_row(p)) for p in pws]}},
            ".opendaisugi/pathways_local.db": {"sql": stmts},
        }

    pw_plan = ActionPlan(
        id="plan_00000007",
        source="distiller",
        task=T,
        steps=[ShellStep(id="s1", command="echo reused")],
    )
    pw = pathway(7, T, lexical(T), pl=pw_plan)
    store = with_local_db(pw)
    add(
        orch(
            "orch tier0 reuse no model",
            T,
            envelope=env_doc(shell=True, shell_allowlist=["echo"]),
            flags=("--deterministic-synthesis", "--json"),
            before=store,
        )
    )
    add(
        orch(
            "orch tier0 reuse refused by envelope",
            T,
            envelope=none,
            flags=("--deterministic-synthesis",),
            before=store,
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    # A reused delegated pathway: the distiller salvages a divergent plan
    # into a template with an agentic leaf, and Tier-0 reuse runs it as is.
    TG = "Fix the failing parser test"
    from opendaisugi.models import AgenticStep

    g_plan = ActionPlan(
        id="plan_00000009",
        source="distiller",
        task=TG,
        steps=[AgenticStep(id="g1", prompt="fix the parser", workspace=W, tools=["Read"])],
    )
    g_store = {
        **with_local_db(pathway(9, TG, lexical(TG), pl=g_plan)),
        "w/a.txt": {"text": "a\n"},
    }
    g_read = {"tool_name": "Read", "tool_input": {"file_path": f"{W}/a.txt"}}
    add(
        orch(
            "orchestrate reuses delegated pathway",
            TG,
            envelope=env_doc(file_read=[f"{W}/**"]),
            flags=("--deterministic-synthesis", "--json"),
            before=g_store,
            replies=[{"agentic": "fixed the parser", "calls": [g_read]}],
        )
    )
    add(
        orch(
            "orchestrate reuses delegated pathway sprig",
            TG,
            envelope=env_doc(file_read=[f"{W}/**"]),
            flags=("--deterministic-synthesis", "--json", "--agent", "sprig"),
            before=g_store,
            sprig="fake",
            replies=[
                {
                    "sprig": {"answer": "fixed the parser", "turns": 4, "model": "haiku"},
                    "calls": [{"tool": "read", "input": {"path": "a.txt"}}],
                }
            ],
        )
    )
    stale = pathway(8, T, lexical(T), model="other-model", emb_version="1", pl=pw_plan)
    # K2-5: the store warns of stale embeddings (a UserWarning on stderr,
    # compared as "UserWarning: <text>"), under PYTHONWARNINGS as Python
    # reads it. "error" turns the warning into an exception the
    # orchestrator logs; the ports refuse that setting.
    for name, warnings, refuses in [
        ("orch stale embeddings warn", "ignore::UserWarning", False),
        ("orch stale embeddings warns", None, False),
        ("orch stale embeddings default filter", "default::UserWarning", False),
        ("orch stale embeddings all warnings", "default", True),
        ("orch stale embeddings message filter", "ignore:1 pathway", False),
        ("orch stale embeddings error filter", "error::UserWarning", True),
    ]:
        env = dict(API)
        if warnings is not None:
            env["PYTHONWARNINGS"] = warnings
        add(
            orch(
                name,
                T,
                envelope=env_doc(shell=True, shell_allowlist=["echo"]),
                flags=("--deterministic-synthesis",),
                before=with_local_db(pw, stale),
                env=env,
                replies=[
                    {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                    {"http": "r"},
                ],
                **({"go_refuses": True} if refuses else {}),
            )
        )
    add(
        orch(
            "orch llm_check postcondition",
            P,
            envelope=env_doc(
                post=[{"type": "judge", "expr": {"op": "llm_check", "rule": "is it kind"}}]
            ),
            flags=("--deterministic-synthesis",),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    yes = json.dumps({"satisfied": True, "rationale": "kind"})
    add(
        orch(
            "orch llm_check postcondition holds",
            P,
            envelope=env_doc(
                post=[{"type": "judge", "expr": {"op": "llm_check", "rule": "is it kind"}}]
            ),
            flags=("--deterministic-synthesis",),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": yes},
                {"http": yes},
                {"http": "r"},
                {"http": yes},
            ],
        )
    )
    add(
        orch(
            "orch llm_check invariant holds",
            P,
            envelope={
                **env_doc(),
                "invariants": [
                    {
                        "type": "judge",
                        "description": "d",
                        "expr": {"op": "llm_check", "rule": "is it kind"},
                    }
                ],
            },
            flags=("--deterministic-synthesis",),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": yes},
                {"http": yes},
                {"http": "r"},
            ],
        )
    )
    add(
        orch(
            "orch alias postcondition",
            P,
            envelope=env_doc(
                post=[{"type": "named", "expr": {"op": "alias", "name": "no_secrets", "args": {}}}]
            ),
            flags=("--deterministic-synthesis",),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
            ],
        )
    )
    # Refusals and options.
    add(orch("orch bad stakes", P, envelope=none, flags=("--stakes", "huge")))
    add(orch("orch bad llm", P, envelope=none, flags=("--llm", "gpt")))
    add(orch("orch llm renamed", P, envelope=none, flags=("--llm", "litellm")))
    add(orch("orch envelope missing", P, flags=("--envelope", "nope.yaml")))
    add(
        orch(
            "orch envelope not yaml",
            P,
            flags=("--envelope", "bad.yaml"),
            before={"bad.yaml": {"text": "x: [\n"}},
        )
    )
    add(orch("orch no key", P, envelope=none, env={"OPENDAISUGI_LLM_BACKEND": "api"}))
    add(
        orch(
            "orch no claude",
            P,
            envelope=none,
            env=CC,
            no_claude=True,
        )
    )
    add(
        orch(
            "orch max parallel",
            P,
            envelope=none,
            flags=("--max-parallel", "2", "--deterministic-synthesis"),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    # Parallel levels (K2-4): a level's independent task steps run at
    # once, so the model requests come in any order (unordered).
    wide = decomposed(
        {"id": "a", "type": "task", "prompt": "Name one risk"},
        {"id": "b", "type": "task", "prompt": "Name a cost"},
        {"id": "c", "type": "task", "prompt": "Name a delay"},
        {"id": "d", "type": "task", "prompt": "Rank them", "depends_on": ["a", "b", "c"]},
    )
    for name, flags in [
        ("orch max parallel wide", ("--max-parallel", "2", "--json")),
        ("orch max parallel wide text", ("--max-parallel", "3")),
        ("orch max parallel one", ("--max-parallel", "1", "--json")),
        ("orch max parallel budget", ("--max-parallel", "4", "--budget", "100000", "--json")),
    ]:
        add(
            orch(
                name,
                P,
                envelope=none,
                flags=flags,
                # The steps of a level run at once, so the first request to
                # arrive gets the first reply. Every step gets the same reply,
                # so the journal does not depend on which one came first.
                replies=[
                    {"http": wide},
                    {"http": "r"},
                    {"http": "r"},
                    {"http": "r"},
                    {"http": "r"},
                    {"http": answer("A.")},
                ],
                unordered=True,
            )
        )
    add(
        orch(
            "orch model flag",
            P,
            envelope=none,
            flags=("--model", "anthropic/claude-haiku-4-5", "--deterministic-synthesis"),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    add(
        orch(
            "orch data dir",
            P,
            envelope=none,
            flags=("--data-dir", "dd", "--deterministic-synthesis"),
            replies=[
                {"http": decomposed({"id": "a", "type": "task", "prompt": "a"})},
                {"http": "r"},
            ],
        )
    )
    return C


def all_cases() -> list[dict[str, Any]]:
    cases = build_run_cases() + build_orchestrate_cases()
    names = [c["name"] for c in cases]
    dup = {n for n in names if names.count(n) > 1}
    if dup:
        raise SystemExit(f"duplicate case names: {sorted(dup)}")
    return cases


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--out", type=Path, default=FIXTURE_DIR)
    ap.add_argument(
        "--only", help="run only cases whose name holds this text; print, write nothing"
    )
    ap.add_argument("--fresh", action="store_true", help="rerun every case")
    ap.add_argument("--sprig", help="the sprig binary the real-sprig cases run")
    args = ap.parse_args()
    agentic_fakes.set_real_sprig(args.sprig)
    out: Path = args.out
    out.mkdir(parents=True, exist_ok=True)
    SCRATCH.mkdir(parents=True, exist_ok=True)
    cases = all_cases()
    old: dict[str, dict[str, Any]] = {}
    if (out / "cases.jsonl").exists() and not args.fresh:
        for ln in (out / "cases.jsonl").read_text(encoding="utf-8").splitlines():
            if ln.strip():
                c = json.loads(ln)
                old[c["id"]] = c
    cache_path = SCRATCH / "gen-cache.jsonl"
    if cache_path.exists() and not args.fresh:
        for ln in cache_path.read_text(encoding="utf-8").splitlines():
            if ln.strip():
                c = json.loads(ln)
                old.setdefault(c["id"], c)
    for i, c in enumerate(cases):
        if args.only and args.only not in c["name"]:
            continue
        prev = old.get(body_id(c))
        if prev is not None and not args.only:
            c["expect"] = prev["expect"]
            if "model" in prev:
                c["model"] = prev["model"]
            continue
        work = fixed_root(SCRATCH, f"g/{i:04d}")
        if c.get("replies"):
            record_replies(c, work)
        c["expect"] = run_case(c, cmd_for(c, None), work)
        if c.get("sentinel") and c["sentinel"] in json.dumps(c["expect"]):
            raise SystemExit(f"{c['name']}: the sentinel key reached the fixture")
        if any(r.get("key_ok") is False for r in c["expect"]["requests"]):
            raise SystemExit(f"{c['name']}: the oracle sent a credential that is not the case's")
        if args.only:
            print(
                json.dumps({"name": c["name"], **c["expect"]}, indent=1, ensure_ascii=False)[:8000]
            )
        else:
            with cache_path.open("a", encoding="utf-8") as fh:
                rec = {"id": body_id(c), "expect": c["expect"]}
                if "model" in c:
                    rec["model"] = c["model"]
                fh.write(json.dumps(rec) + "\n")
            print(f"{i + 1:4d}/{len(cases)} exit={c['expect']['exit']} {c['name']}", flush=True)
    if args.only:
        return 0
    manifest = {"v": CASE_VERSION}
    manifest["cases.jsonl"] = write_jsonl(out / "cases.jsonl", cases)
    (out / "manifest.json").write_text(
        json.dumps(manifest, indent=1, sort_keys=True) + "\n", encoding="utf-8"
    )
    shutil.rmtree(SCRATCH / "g", ignore_errors=True)
    cache_path.unlink(missing_ok=True)
    from fixture_paths import leaks

    leaked = leaks()
    if leaked:
        raise SystemExit("a machine path reached the fixtures:\n" + "\n".join(leaked[:10]))
    print(f"wrote {len(cases)} cases to {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
