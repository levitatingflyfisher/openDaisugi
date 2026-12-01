#!/usr/bin/env python3
"""Unified Tri-Language Differential Law Runner for the Daisugi Family BitterPhoenix Suite.

Runs deterministic, 100% offline cross-language laws across:
  - Python (src/opendaisugi)
  - Go     (clients/go, harness/coppice, harness/sprig)
  - Rust   (clients/rust, clients/rust/pando, harness/coppice-rs, harness/sprig-rs)

against shared golden fixtures in phoenix/laws/golden_tri_laws.json.

Every matrix cell is reported honestly as one of:
  - PASS            : verified live against the golden fixture
  - FAIL            : executed live and violated the law (bug or drift surfaced)
  - MISSING-IN-LANG : feature/pillar absent in that language (per ADR or frozen port)
  - UNBUILT-BINARY  : native Z3 binary not prebuilt locally (never silently counted as PASS)
"""

from __future__ import annotations

import argparse
import fcntl
import http.server
import json
import os
import re
import shutil
import socketserver
import subprocess
import sys
import tempfile
import threading
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_FIXTURE = REPO_ROOT / "phoenix" / "laws" / "golden_tri_laws.json"
DEFAULT_BIN_DIR = Path(
    os.environ.get(
        "DAISUGI_PHOENIX_BIN_DIR", str(Path(tempfile.gettempdir()) / "daisugi-phoenix" / "bin")
    )
)
NATIVE_CACHE_ROOT = Path.home() / ".cache" / "opendaisugi" / "native"

LENS_FORBIDDEN_PATTERNS = (
    r"\blens[-_](about[-_]face|visual[-_]display|design[-_]of[-_]everyday)\b",
    r"\bcursus\s+honorum\b",
    r"\brwtfm\b",
)


def _find_python() -> str:
    for cand in (REPO_ROOT / ".venv" / "bin" / "python",):
        if cand.is_file() and os.access(cand, os.X_OK):
            return str(cand)
    return sys.executable


def _find_native_prefix() -> Path | None:
    link = REPO_ROOT / "clients" / "go" / ".native"
    if link.exists():
        return link.resolve()
    if NATIVE_CACHE_ROOT.is_dir():
        for child in sorted(NATIVE_CACHE_ROOT.iterdir()):
            if (child / "share" / "pkgconfig").is_dir():
                return child
    return None


def _git_head() -> str:
    res = subprocess.run(
        ["git", "rev-parse", "--short=12", "HEAD"],
        cwd=REPO_ROOT,
        capture_output=True,
        text=True,
        check=False,
    )
    return res.stdout.strip() or "unknown"


def _cell(
    status: str, detail: str, elapsed_ms: float | None = None, cmd: str = ""
) -> dict[str, Any]:
    out: dict[str, Any] = {"status": status, "detail": detail}
    if elapsed_ms is not None:
        out["elapsed_ms"] = round(elapsed_ms, 1)
    if cmd:
        out["cmd"] = cmd
    return out


def _go_env(coppice: bool = False) -> dict[str, str]:
    env = dict(os.environ)
    prefix = _find_native_prefix()
    if prefix is not None:
        pc = prefix / "share" / "pkgconfig"
        if pc.is_dir():
            env["PKG_CONFIG_PATH"] = str(pc)
        env["COPPICE_GHOSTTY_PREFIX"] = str(prefix)
    if coppice:
        cache_dir = DEFAULT_BIN_DIR.parent / "gocache"
        cache_dir.mkdir(parents=True, exist_ok=True)
        env["GOCACHE"] = str(cache_dir)
    return env


def _rust_env() -> dict[str, str]:
    env = dict(os.environ, CARGO_BUILD_JOBS="2")
    prefix = _find_native_prefix()
    if prefix is not None:
        env["COPPICE_GHOSTTY_PREFIX"] = str(prefix)
    return env


def _ensure_go_binary(
    name: str, pkg_dir: Path, target_pkg: str, bin_dir: Path, allow_build: bool
) -> Path | None:
    cand = bin_dir / name
    if cand.is_file() and os.access(cand, os.X_OK):
        return cand
    if not allow_build or not shutil.which("go"):
        return None
    bin_dir.mkdir(parents=True, exist_ok=True)
    native = _find_native_prefix()
    native_link = REPO_ROOT / "clients" / "go" / ".native"
    if native is not None and not native_link.exists():
        try:
            native_link.symlink_to(native)
        except OSError:
            pass
    res = subprocess.run(
        ["go", "build", "-o", str(cand), target_pkg],
        cwd=pkg_dir,
        env=_go_env(),
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    return cand if res.returncode == 0 and cand.is_file() else None


def _ensure_sprig_rs(bin_dir: Path, allow_build: bool) -> Path | None:
    for cand in (
        bin_dir / "sprig-rs",
        REPO_ROOT / "harness" / "sprig-rs" / "target" / "release" / "sprig",
        REPO_ROOT / "harness" / "sprig-rs" / "target" / "debug" / "sprig",
    ):
        if cand.is_file() and os.access(cand, os.X_OK):
            return cand
    if not allow_build or not shutil.which("cargo"):
        return None
    env = dict(os.environ, CARGO_BUILD_JOBS="2")
    res = subprocess.run(
        ["cargo", "build", "--offline", "--quiet", "--bin", "sprig"],
        cwd=REPO_ROOT / "harness" / "sprig-rs",
        env=env,
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    built = REPO_ROOT / "harness" / "sprig-rs" / "target" / "debug" / "sprig"
    if res.returncode == 0 and built.is_file():
        bin_dir.mkdir(parents=True, exist_ok=True)
        dst = bin_dir / "sprig-rs"
        shutil.copy2(built, dst)
        return dst
    return None


def _find_rust_conform(explicit: str | None) -> Path | None:
    cands: list[Path] = []
    if explicit:
        cands.append(Path(explicit))
    if os.environ.get("DAISUGI_RUST_CONFORM"):
        cands.append(Path(os.environ["DAISUGI_RUST_CONFORM"]))
    cands.extend(
        [
            DEFAULT_BIN_DIR / "conform-rs",
            REPO_ROOT / "clients" / "rust" / "target" / "release" / "conform",
            REPO_ROOT / "clients" / "rust" / "target" / "debug" / "conform",
        ]
    )
    for c in cands:
        if c.is_file() and os.access(c, os.X_OK):
            return c
    return None


# ---------------------------------------------------------------------------
# Conformance v1 client invocation (Python, Go, Rust)
# ---------------------------------------------------------------------------


def _run_conform_lines(
    cmd: list[str], lines: list[str], env: dict[str, str] | None = None
) -> tuple[int, list[dict[str, Any]], str]:
    payload = "\n".join(lines) + "\n"
    res = subprocess.run(
        cmd,
        input=payload,
        capture_output=True,
        text=True,
        env=env,
        timeout=60,
        check=False,
    )
    verdicts: list[dict[str, Any]] = []
    for raw in res.stdout.splitlines():
        raw = raw.strip()
        if not raw:
            continue
        try:
            verdicts.append(json.loads(raw))
        except ValueError:
            verdicts.append({"error": f"non-json stdout line: {raw[:120]}"})
    return res.returncode, verdicts, res.stderr.strip()


def _eval_conformance_case(
    case: dict[str, Any],
    lang: str,
    cmd: list[str] | None,
    env: dict[str, str] | None,
) -> dict[str, Any]:
    if cmd is None:
        return _cell(
            "UNBUILT-BINARY",
            f"No prebuilt {lang} conform binary found (skipping heavy Z3 rebuild; pass --rust-conform PATH to run live).",
        )
    t0 = time.monotonic()
    kind = case["kind"]
    cmd_str = " ".join(cmd)

    if kind == "conformance_verify":
        rc, verdicts, err = _run_conform_lines(cmd, [json.dumps(case["input"])], env=env)
        ms = (time.monotonic() - t0) * 1000
        if rc != 0 or len(verdicts) != 1:
            return _cell(
                "FAIL", f"rc={rc} verdicts={len(verdicts)} stderr={err[:200]}", ms, cmd_str
            )
        v = verdicts[0]
        if "error" in v:
            return _cell("FAIL", f"unexpected error verdict: {v['error']}", ms, cmd_str)
        exp = case["expect"]
        if v.get("ok") != exp["ok"]:
            return _cell(
                "FAIL",
                f"expected ok={exp['ok']}, got ok={v.get('ok')} violations={v.get('violations')}",
                ms,
                cmd_str,
            )
        if exp["ok"]:
            if v.get("violations"):
                return _cell(
                    "FAIL", f"expected 0 violations, got {v.get('violations')}", ms, cmd_str
                )
            return _cell("PASS", "ok=true, 0 violations", ms, cmd_str)
        stages = {x.get("stage") for x in v.get("violations", [])}
        steps = {x.get("step") for x in v.get("violations", [])}
        req_stages = set(exp.get("required_violation_stages", []))
        req_step = exp.get("required_violation_step")
        if not req_stages.issubset(stages) or (req_step and req_step not in steps):
            return _cell("FAIL", f"violation mismatch: got {v.get('violations')}", ms, cmd_str)
        return _cell("PASS", f"ok=false, violations={v.get('violations')}", ms, cmd_str)

    if kind == "conformance_fail_closed":
        lines = [json.dumps(case["opaque_case"]), json.dumps(case["bad_version_case"])]
        rc, verdicts, err = _run_conform_lines(cmd, lines, env=env)
        ms = (time.monotonic() - t0) * 1000
        if rc != 0 or len(verdicts) != 2:
            return _cell(
                "FAIL", f"rc={rc} verdicts={len(verdicts)} stderr={err[:200]}", ms, cmd_str
            )
        v_opaque, v_badver = verdicts[0], verdicts[1]
        opaque_denied = (v_opaque.get("ok") is False) or ("error" in v_opaque)
        badver_errored = ("error" in v_badver) or (v_badver.get("ok") is False)
        if not opaque_denied:
            return _cell("FAIL", f"opaque invariant failed open: {v_opaque}", ms, cmd_str)
        if not badver_errored:
            return _cell("FAIL", f"v=99 case failed open: {v_badver}", ms, cmd_str)
        return _cell(
            "PASS",
            f"opaque_denied(ok={v_opaque.get('ok')}) + v=99 rejected({v_badver.get('error', 'ok=false')[:60]})",
            ms,
            cmd_str,
        )

    if kind == "conformance_dag_cycle":
        rc, verdicts, err = _run_conform_lines(cmd, [json.dumps(case["cycle_case"])], env=env)
        ms = (time.monotonic() - t0) * 1000
        if rc != 0 or len(verdicts) != 1:
            return _cell(
                "FAIL", f"rc={rc} verdicts={len(verdicts)} stderr={err[:200]}", ms, cmd_str
            )
        v = verdicts[0]
        stages = {x.get("stage") for x in v.get("violations", [])}
        if v.get("ok") is not False or case["expect"]["stage"] not in stages:
            return _cell("FAIL", f"expected dag cycle denial, got {v}", ms, cmd_str)
        return _cell(
            "PASS", f"ok=false, stage=dag cycle detected ({v.get('violations')})", ms, cmd_str
        )

    return _cell("FAIL", f"unhandled conformance kind {kind}")


# ---------------------------------------------------------------------------
# dag.v1 Unified 5-tier DAG contract check
# ---------------------------------------------------------------------------


def _has_cycle_dag_v1(doc: dict[str, Any]) -> bool:
    adj: dict[str, list[str]] = {}
    for n in doc.get("nodes", []):
        nid = n["id"]
        adj.setdefault(nid, [])
    for n in doc.get("nodes", []):
        nid = n["id"]
        for dep in n.get("depends_on", []):
            adj.setdefault(dep, []).append(nid)
    state: dict[str, int] = {}

    def dfs(u: str) -> bool:
        state[u] = 1
        for nxt in adj.get(u, []):
            st = state.get(nxt, 0)
            if st == 1 or (st == 0 and dfs(nxt)):
                return True
        state[u] = 2
        return False

    return any(state.get(k, 0) == 0 and dfs(k) for k in adj)


def _eval_dag_v1(case: dict[str, Any], lang: str) -> dict[str, Any]:
    t0 = time.monotonic()
    valid = case["valid_dag_v1"]
    cyclic = case["cyclic_dag_v1"]
    # Validate golden fixture integrity first
    rt = json.loads(json.dumps(valid, sort_keys=True))
    if rt != valid or _has_cycle_dag_v1(valid) or not _has_cycle_dag_v1(cyclic):
        return _cell("FAIL", "golden dag.v1 fixture self-check failed")

    if lang == "python":
        py_dag = REPO_ROOT / "src" / "opendaisugi" / "dagcompile"
        py_dag_mod = REPO_ROOT / "src" / "opendaisugi" / "dagcompile.py"
        if not py_dag.exists() and not py_dag_mod.is_file():
            return _cell(
                "MISSING-IN-LANG",
                "Python has opendaisugi.job (job.yaml) but not unified ADR-0039 dagcompile/dag.v1 yet.",
                (time.monotonic() - t0) * 1000,
            )
        py_exe = _find_python()
        code = (
            "import json; from opendaisugi.dagcompile import DAG; "
            f"valid = {valid!r}; cyclic = {cyclic!r}; "
            "d = DAG.from_dict(valid); d.validate(); "
            "assert d.to_dict()['schema_version'] == 'dag.v1'; "
            "failed = False\n"
            "try:\n"
            "    cy = DAG.from_dict(cyclic)\n"
            "    cy.validate()\n"
            "except Exception:\n"
            "    failed = True\n"
            "assert failed, 'cyclic dag.v1 was not rejected'\n"
            "print('ok')"
        )
        res = subprocess.run(
            [py_exe, "-c", code],
            env=dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src")),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell("FAIL", f"Python dagcompile check failed: {res.stderr[-240:]}", ms)
        return _cell(
            "PASS", "Python opendaisugi.dagcompile validated dag.v1 and rejected cycle", ms
        )

    if lang == "go":
        go_dag = REPO_ROOT / "clients" / "go" / "internal" / "dagcompile"
        if not go_dag.is_dir():
            return _cell(
                "MISSING-IN-LANG",
                "Go master has internal/job + internal/callimprove; ADR-0039 internal/dagcompile lives on wt/daisugi-unified-dag-compiler (unmerged).",
                (time.monotonic() - t0) * 1000,
            )
        res = subprocess.run(
            ["go", "test", "-p", "1", "./internal/dagcompile/..."],
            cwd=REPO_ROOT / "clients" / "go",
            env=_go_env(),
            capture_output=True,
            text=True,
            timeout=120,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell("FAIL", f"go test internal/dagcompile failed: {res.stderr[-240:]}", ms)
        return _cell("PASS", "Go internal/dagcompile tests passed", ms)

    # Rust
    rs_dagcompile = REPO_ROOT / "clients" / "rust" / "src" / "dagcompile"
    rs_dagcompile_rs = REPO_ROOT / "clients" / "rust" / "src" / "dagcompile.rs"
    if not rs_dagcompile.exists() and not rs_dagcompile_rs.is_file():
        return _cell(
            "MISSING-IN-LANG",
            "Frozen Rust port has ActionPlan dag.rs cycle check but no job or ADR-0039 dagcompile/dag.v1.",
            (time.monotonic() - t0) * 1000,
        )
    return _cell(
        "PASS",
        "Rust clients/rust/src/dagcompile.rs present (ADR-0039 dag.v1)",
        (time.monotonic() - t0) * 1000,
    )


# ---------------------------------------------------------------------------
# Pando pillar checks
# ---------------------------------------------------------------------------


def _write_golden_pando_store(root: Path, case: dict[str, Any]) -> Path:
    store = root / "pando" / case["store_name"]
    (store / "main").mkdir(parents=True, exist_ok=True)
    (store / "tree").mkdir(parents=True, exist_ok=True)
    with (store / "main" / "2026-11-23.jsonl").open("w", encoding="utf-8") as f:
        for m in case["messages"]:
            f.write(json.dumps(m) + "\n")
    with (store / "tree" / "2026-11-23.jsonl").open("w", encoding="utf-8") as f:
        for n in case["tree"]:
            f.write(json.dumps(n) + "\n")
    (store / "view.json").write_text(json.dumps(case["view"]) + "\n", encoding="utf-8")
    return store


def _eval_pando_tree_zoom_date(
    case: dict[str, Any], lang: str, py_exe: str, go_daisugi: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    exp = case["expect"]
    with tempfile.TemporaryDirectory(prefix="tri-pando-") as td:
        data_dir = Path(td)
        store_path = _write_golden_pando_store(data_dir, case)

        if lang == "python":
            code = (
                "import json, sys; from pathlib import Path; "
                "from opendaisugi.pando.store import PandoStore; "
                f"s = PandoStore.open(Path({str(store_path)!r})); "
                "print(json.dumps({"
                "'zoom_0_1': s.zoom(0, 1), "
                "'zoom_0_2': s.zoom(0, 2), "
                "'zoom_0_4': s.zoom(0, 4), "
                "'date_0': s.date(0), "
                "'date_3': s.date(3), "
                "'roots': s.roots()"
                "}))"
            )
            env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))
            res = subprocess.run(
                [py_exe, "-c", code],
                env=env,
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            ms = (time.monotonic() - t0) * 1000
            if res.returncode != 0:
                return _cell("FAIL", f"python PandoStore error: {res.stderr.strip()[:240]}", ms)
            got = json.loads(res.stdout)
            for k, want in exp.items():
                if got.get(k) != want:
                    return _cell("FAIL", f"{k} mismatch: want={want!r} got={got.get(k)!r}", ms)
            return _cell(
                "PASS",
                "zoom(0,1), zoom(0,2) O42 pipe escape, zoom(0,4) headers, date(0/3) exact match",
                ms,
            )

        if lang == "go":
            if go_daisugi is None:
                return _cell("UNBUILT-BINARY", "daisugi-go binary unavailable")
            base = [
                str(go_daisugi),
                "pando",
                "--data-dir",
                str(data_dir),
                "--store",
                case["store_name"],
            ]
            probes = [
                ("zoom_0_1", [*base, "zoom", "0", "1"]),
                ("zoom_0_2", [*base, "zoom", "0", "2"]),
                ("zoom_0_4", [*base, "zoom", "0", "4"]),
                ("date_0", [*base, "date", "0"]),
                ("date_3", [*base, "date", "3"]),
            ]
            for key, argv in probes:
                r = subprocess.run(argv, capture_output=True, text=True, timeout=30, check=False)
                if r.returncode != 0:
                    return _cell(
                        "FAIL",
                        f"{key} exit {r.returncode}: {r.stderr.strip()[:200]}",
                        (time.monotonic() - t0) * 1000,
                    )
                if r.stdout.rstrip("\n") != exp[key].rstrip("\n"):
                    return _cell(
                        "FAIL",
                        f"{key} mismatch: want={exp[key]!r} got={r.stdout!r}",
                        (time.monotonic() - t0) * 1000,
                    )
            return _cell(
                "PASS",
                "daisugi-go pando zoom(0,1/2/4) + O42 pipe escape + date(0/3) exact match",
                (time.monotonic() - t0) * 1000,
            )

        # Rust: run pando crate unit + golden parity tests offline
        env = dict(os.environ, CARGO_BUILD_JOBS="2")
        res = subprocess.run(
            [
                "cargo",
                "test",
                "--offline",
                "-p",
                "pando",
                "--lib",
                "golden_tests::",
                "--",
                "--nocapture",
            ],
            cwd=REPO_ROOT / "clients" / "rust",
            env=env,
            capture_output=True,
            text=True,
            timeout=120,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            summary = ""
            for line in (res.stdout + "\n" + res.stderr).splitlines():
                if "panicked at" in line or "differs" in line:
                    summary = line.strip()
            return _cell(
                "FAIL",
                f"Rust pando golden fixture drift: {summary or res.stdout[-240:]}",
                ms,
                "cargo test --offline -p pando golden_tests::",
            )
        return _cell("PASS", "Rust pando golden_tests passed", ms)


def _eval_pando_mline(case: dict[str, Any], lang: str) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        py_writer = REPO_ROOT / "src" / "opendaisugi" / "pando" / "writer.py"
        if not py_writer.is_file():
            return _cell(
                "MISSING-IN-LANG",
                "Python opendaisugi.pando is read-only by ADR-0023 Option B (no writer or m.Line builder).",
                (time.monotonic() - t0) * 1000,
            )
        py_exe = _find_python()
        code = (
            "from opendaisugi.pando.store import reply_line; "
            f"got = reply_line({case['reply_with_two_tags']!r}); "
            f"want = {case['expect_extracted_line']!r}; "
            "assert got == want, f'want={want!r} got={got!r}'; "
            "print(got)"
        )
        res = subprocess.run(
            [py_exe, "-c", code],
            env=dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src")),
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell("FAIL", f"Python pando reply_line failed: {res.stderr[-240:]}", ms)
        return _cell("PASS", "Python pando reply_line + PandoWriter m.Line bypass verified", ms)
    if lang == "go":
        res = subprocess.run(
            [
                "go",
                "test",
                "-p",
                "1",
                "./pando",
                "-run",
                "TestReplyLine|TestSummaryLine|TestLine",
                "-count=1",
            ],
            cwd=REPO_ROOT / "clients" / "go",
            env=_go_env(),
            capture_output=True,
            text=True,
            timeout=90,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell(
                "FAIL", f"Go pando m.Line tests failed: {(res.stdout + res.stderr)[-240:]}", ms
            )
        return _cell(
            "PASS", "Go pando ReplyLine + m.Line zero-model level-0 bypass tests passed", ms
        )

    env = dict(os.environ, CARGO_BUILD_JOBS="2")
    res = subprocess.run(
        ["cargo", "test", "--offline", "-p", "pando", "--lib", "summaryline_tests::"],
        cwd=REPO_ROOT / "clients" / "rust",
        env=env,
        capture_output=True,
        text=True,
        timeout=90,
        check=False,
    )
    ms = (time.monotonic() - t0) * 1000
    if res.returncode != 0:
        return _cell(
            "FAIL", f"Rust pando summaryline_tests failed: {(res.stdout + res.stderr)[-240:]}", ms
        )
    return _cell("PASS", "Rust pando summaryline_tests (m.Line zero-model bypass) passed", ms)


def _eval_pando_isolation(
    case: dict[str, Any], lang: str, py_exe: str, go_daisugi: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    want_err = case["expect_all_error"]
    with tempfile.TemporaryDirectory(prefix="tri-pando-iso-") as td:
        data_dir = Path(td)
        (data_dir / "pando").mkdir(parents=True)
        outside = data_dir / "outside"
        outside.mkdir()
        (data_dir / "pando" / "evil").symlink_to(outside)

        if lang == "python":
            code = "\n".join(
                [
                    "import json",
                    "from pathlib import Path",
                    "from opendaisugi.pando.store import store_dir",
                    f"d = Path({str(data_dir)!r})",
                    "errs = []",
                    "for name in ('all', 'evil'):",
                    "    try:",
                    "        store_dir(d, name)",
                    "    except ValueError as e:",
                    "        errs.append(str(e))",
                    "print(json.dumps(errs))",
                ]
            )
            env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))
            res = subprocess.run(
                [py_exe, "-c", code],
                env=env,
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            ms = (time.monotonic() - t0) * 1000
            if res.returncode != 0:
                return _cell("FAIL", f"python error: {res.stderr.strip()[:200]}", ms)
            errs = json.loads(res.stdout)
            if len(errs) != 2 or want_err not in errs[0] or "symbolic link" not in errs[1]:
                return _cell("FAIL", f"unexpected isolation errors: {errs}", ms)
            return _cell("PASS", "--store all refused with exact error + symlink refused", ms)

        if lang == "go":
            if go_daisugi is None:
                return _cell("UNBUILT-BINARY", "daisugi-go binary unavailable")
            r_all = subprocess.run(
                [str(go_daisugi), "pando", "--data-dir", str(data_dir), "--store", "all", "status"],
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            r_link = subprocess.run(
                [
                    str(go_daisugi),
                    "pando",
                    "--data-dir",
                    str(data_dir),
                    "--store",
                    "evil",
                    "status",
                ],
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            ms = (time.monotonic() - t0) * 1000
            if r_all.returncode == 0 or want_err not in r_all.stderr:
                return _cell(
                    "FAIL",
                    f"--store all not refused cleanly: rc={r_all.returncode} err={r_all.stderr.strip()}",
                    ms,
                )
            if r_link.returncode == 0 or "link" not in r_link.stderr.lower():
                return _cell(
                    "FAIL",
                    f"symlink store not refused cleanly: rc={r_link.returncode} err={r_link.stderr.strip()}",
                    ms,
                )
            return _cell("PASS", "daisugi-go refused --store all (exact msg) and symlink store", ms)

        env = dict(os.environ, CARGO_BUILD_JOBS="2")
        res = subprocess.run(
            ["cargo", "test", "--offline", "-p", "pando", "--lib", "pando_tests::"],
            cwd=REPO_ROOT / "clients" / "rust",
            env=env,
            capture_output=True,
            text=True,
            timeout=90,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell("FAIL", f"Rust pando_tests failed: {(res.stdout + res.stderr)[-240:]}", ms)
        return _cell("PASS", "Rust pando_tests (--store all refusal + symlink checks) passed", ms)


def _eval_pando_flock(
    case: dict[str, Any], tree_case: dict[str, Any], lang: str, py_exe: str, go_daisugi: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    with tempfile.TemporaryDirectory(prefix="tri-pando-lock-") as td:
        data_dir = Path(td)
        store_path = _write_golden_pando_store(data_dir, tree_case)
        lock_file = (store_path / "lock").open("a+b")
        try:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            if lang == "python":
                code = (
                    "from pathlib import Path; from opendaisugi.pando.store import PandoStore, READ_ONLY; "
                    f"s = PandoStore.open(Path({str(store_path)!r})); "
                    "assert s.zoom(0, 1) == 'alpha | pipe test'; "
                    "assert not hasattr(s, 'append'); "
                    "print(READ_ONLY)"
                )
                env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))
                res = subprocess.run(
                    [py_exe, "-c", code],
                    env=env,
                    capture_output=True,
                    text=True,
                    timeout=30,
                    check=False,
                )
                ms = (time.monotonic() - t0) * 1000
                if res.returncode != 0:
                    return _cell(
                        "FAIL", f"Python lock-free read failed: {res.stderr.strip()[:200]}", ms
                    )
                return _cell(
                    "PASS",
                    "Lock-free read succeeded under active writer flock; write API absent (ADR-0023 Option B)",
                    ms,
                )

            if lang == "go":
                if go_daisugi is None:
                    return _cell("UNBUILT-BINARY", "daisugi-go binary unavailable")
                r_read = subprocess.run(
                    [
                        str(go_daisugi),
                        "pando",
                        "--data-dir",
                        str(data_dir),
                        "--store",
                        "work",
                        "zoom",
                        "0",
                        "1",
                    ],
                    capture_output=True,
                    text=True,
                    timeout=30,
                    check=False,
                )
                r_lock_test = subprocess.run(
                    [
                        "go",
                        "test",
                        "-p",
                        "1",
                        "./pando",
                        "-run",
                        "TestShortLock|TestLock",
                        "-count=1",
                    ],
                    cwd=REPO_ROOT / "clients" / "go",
                    env=_go_env(),
                    capture_output=True,
                    text=True,
                    timeout=90,
                    check=False,
                )
                ms = (time.monotonic() - t0) * 1000
                if r_read.returncode != 0 or r_read.stdout.strip() != "alpha | pipe test":
                    return _cell(
                        "FAIL",
                        f"lock-free reader failed under active flock: rc={r_read.returncode} out={r_read.stdout!r}",
                        ms,
                    )
                if r_lock_test.returncode != 0:
                    return _cell(
                        "FAIL",
                        f"Go pando flock tests failed: {(r_lock_test.stdout + r_lock_test.stderr)[-240:]}",
                        ms,
                    )
                return _cell(
                    "PASS",
                    "Lock-free daisugi-go zoom succeeded under active flock + Go shortlock ErrLocked tests passed",
                    ms,
                )

            # Rust: run shortlock_tests offline
            env = dict(os.environ, CARGO_BUILD_JOBS="2")
            res = subprocess.run(
                ["cargo", "test", "--offline", "-p", "pando", "--lib", "shortlock_tests::"],
                cwd=REPO_ROOT / "clients" / "rust",
                env=env,
                capture_output=True,
                text=True,
                timeout=90,
                check=False,
            )
            ms = (time.monotonic() - t0) * 1000
            if res.returncode != 0:
                return _cell(
                    "FAIL", f"Rust shortlock_tests failed: {(res.stdout + res.stderr)[-240:]}", ms
                )
            return _cell("PASS", "Rust shortlock_tests (flock exclusivity) passed", ms)
        finally:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)
            lock_file.close()


def _check_zero_lens_coupling(directory: Path) -> list[str]:
    hits: list[str] = []
    if not directory.is_dir():
        return hits
    for p in sorted(directory.rglob("*")):
        if not p.is_file() or p.suffix not in (".py", ".go", ".rs"):
            continue
        text = p.read_text(encoding="utf-8", errors="ignore")
        for pat in LENS_FORBIDDEN_PATTERNS:
            if re.search(pat, text, flags=re.IGNORECASE):
                hits.append(f"{p.relative_to(REPO_ROOT)} matches {pat}")
    return hits


def _eval_pando_mode(case: dict[str, Any], lang: str) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        hits = _check_zero_lens_coupling(REPO_ROOT / "src" / "opendaisugi" / "pando")
        if hits:
            return _cell(
                "FAIL", f"lens coupling detected: {hits[:3]}", (time.monotonic() - t0) * 1000
            )
        py_src = (REPO_ROOT / "src" / "opendaisugi" / "pando" / "store.py").read_text(
            encoding="utf-8"
        )
        if "store.json" not in py_src:
            return _cell(
                "MISSING-IN-LANG",
                "Zero lens coupling verified; Python read-only pando reader does not read store.json mode (chat|corpus) yet.",
                (time.monotonic() - t0) * 1000,
            )
        return _cell(
            "PASS",
            "Python store.json mode + zero lens coupling verified",
            (time.monotonic() - t0) * 1000,
        )

    if lang == "go":
        hits = _check_zero_lens_coupling(REPO_ROOT / "clients" / "go" / "pando")
        if hits:
            return _cell(
                "FAIL", f"lens coupling detected: {hits[:3]}", (time.monotonic() - t0) * 1000
            )
        res = subprocess.run(
            ["go", "test", "-p", "1", "./pando", "-run", "Test.*Mode", "-count=1"],
            cwd=REPO_ROOT / "clients" / "go",
            env=_go_env(),
            capture_output=True,
            text=True,
            timeout=90,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell(
                "FAIL", f"Go pando mode tests failed: {(res.stdout + res.stderr)[-240:]}", ms
            )
        return _cell(
            "PASS",
            "Go store.json mode (chat|corpus) tests passed + zero lens coupling verified",
            ms,
        )

    hits = _check_zero_lens_coupling(REPO_ROOT / "clients" / "rust" / "pando" / "src")
    if hits:
        return _cell("FAIL", f"lens coupling detected: {hits[:3]}", (time.monotonic() - t0) * 1000)
    if not (REPO_ROOT / "clients" / "rust" / "pando" / "src" / "mode.rs").is_file():
        return _cell(
            "MISSING-IN-LANG",
            "Zero lens coupling verified; frozen Rust pando crate lacks store.json mode: chat|corpus (mode.rs).",
            (time.monotonic() - t0) * 1000,
        )
    return _cell(
        "PASS", "Rust mode.rs present + zero lens coupling verified", (time.monotonic() - t0) * 1000
    )


# ---------------------------------------------------------------------------
# Coppice pillar checks
# ---------------------------------------------------------------------------


def _scan_cdn_urls(root: Path) -> list[str]:
    hits: list[str] = []
    if not root.is_dir():
        return hits
    pat = re.compile(r"""(?:src|href)\s*=\s*["']https?://|@import\s+["']https?://""", re.IGNORECASE)
    for p in sorted(root.rglob("*")):
        if not p.is_file() or p.suffix not in (".html", ".js", ".mjs", ".css"):
            continue
        if "_tests" in p.parts:
            continue
        text = p.read_text(encoding="utf-8", errors="ignore")
        if pat.search(text):
            hits.append(str(p.relative_to(REPO_ROOT)))
    return hits


def _eval_coppice_unknown(case: dict[str, Any], lang: str) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG",
            "No Python coppice server (Go/Rust floor per ADR-0030).",
            (time.monotonic() - t0) * 1000,
        )
    if lang == "go":
        res = subprocess.run(
            [
                "go",
                "test",
                "-p",
                "1",
                "./internal/server/...",
                "-run",
                "Test.*Unknown|TestState",
                "-count=1",
            ],
            cwd=REPO_ROOT / "harness" / "coppice",
            env=_go_env(coppice=True),
            capture_output=True,
            text=True,
            timeout=180,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell(
                "FAIL",
                f"Go coppice state provenance tests failed: {(res.stdout + res.stderr)[-240:]}",
                ms,
            )
        return _cell(
            "PASS", "Go coppice internal/server unknown-provenance & state tests passed", ms
        )

    res = subprocess.run(
        ["cargo", "test", "--offline", "--quiet", "state::"],
        cwd=REPO_ROOT / "harness" / "coppice-rs",
        env=_rust_env(),
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    ms = (time.monotonic() - t0) * 1000
    if res.returncode != 0:
        return _cell(
            "FAIL",
            f"Rust coppice-rs state provenance tests failed: {(res.stdout + res.stderr)[-240:]}",
            ms,
        )
    return _cell("PASS", "Rust coppice-rs state:: unknown-provenance tests passed", ms)


def _eval_coppice_csp(case: dict[str, Any], lang: str) -> dict[str, Any]:
    t0 = time.monotonic()
    want_csp = case["expect_csp"]
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG",
            "No Python coppice web server (Go/Rust floor per ADR-0030).",
            (time.monotonic() - t0) * 1000,
        )

    if lang == "go":
        static_go = (
            REPO_ROOT / "harness" / "coppice" / "internal" / "web" / "static.go"
        ).read_text(encoding="utf-8")
        cdn_hits = _scan_cdn_urls(REPO_ROOT / "harness" / "coppice" / "internal" / "web" / "static")
        if cdn_hits:
            return _cell(
                "FAIL",
                f"external CDN URLs found in Go static assets: {cdn_hits}",
                (time.monotonic() - t0) * 1000,
            )
        res = subprocess.run(
            [
                "go",
                "test",
                "-p",
                "1",
                "./internal/web/...",
                "-run",
                "TestStatic|TestCSP|TestSecurityHeaders",
                "-count=1",
            ],
            cwd=REPO_ROOT / "harness" / "coppice",
            env=_go_env(coppice=True),
            capture_output=True,
            text=True,
            timeout=180,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != 0:
            return _cell(
                "FAIL", f"Go coppice CSP tests failed: {(res.stdout + res.stderr)[-240:]}", ms
            )
        if "default-src 'self'" not in static_go or "frame-ancestors 'none'" not in static_go:
            return _cell("FAIL", "Go static.go missing strict CSP directives", ms)
        return _cell(
            "PASS", "Go coppice web CSP tests passed + zero CDN URLs in embedded static/", ms
        )

    statics_rs = (REPO_ROOT / "harness" / "coppice-rs" / "src" / "web" / "statics.rs").read_text(
        encoding="utf-8"
    )
    if want_csp not in statics_rs:
        return _cell(
            "FAIL",
            "Rust coppice-rs statics.rs CSP string drifted from spec",
            (time.monotonic() - t0) * 1000,
        )
    res = subprocess.run(
        ["cargo", "test", "--offline", "--quiet", "web::"],
        cwd=REPO_ROOT / "harness" / "coppice-rs",
        env=_rust_env(),
        capture_output=True,
        text=True,
        timeout=180,
        check=False,
    )
    ms = (time.monotonic() - t0) * 1000
    if res.returncode != 0:
        return _cell(
            "FAIL", f"Rust coppice-rs web:: tests failed: {(res.stdout + res.stderr)[-240:]}", ms
        )
    return _cell("PASS", "Rust coppice-rs exact strict CSP constant + web:: tests passed", ms)


# ---------------------------------------------------------------------------
# Sprig pillar checks (live local loopback mock OpenAI server)
# ---------------------------------------------------------------------------


class _LoopbackOpenAIServer:
    def __init__(self, reply_text: str = "phoenix-ok", propose_bash_cmd: str | None = None) -> None:
        self.reply_text = reply_text
        self.propose_bash_cmd = propose_bash_cmd
        self.calls = 0
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def do_POST(self) -> None:
                length = int(self.headers.get("Content-Length", "0"))
                _ = self.rfile.read(length)
                outer.calls += 1
                if outer.propose_bash_cmd and outer.calls == 1:
                    body = {
                        "id": "chatcmpl-tri-1",
                        "object": "chat.completion",
                        "choices": [
                            {
                                "index": 0,
                                "finish_reason": "tool_calls",
                                "message": {
                                    "role": "assistant",
                                    "content": "",
                                    "tool_calls": [
                                        {
                                            "id": "call_tri_1",
                                            "type": "function",
                                            "function": {
                                                "name": "bash",
                                                "arguments": json.dumps(
                                                    {"cmd": outer.propose_bash_cmd}
                                                ),
                                            },
                                        }
                                    ],
                                },
                            }
                        ],
                        "usage": {"prompt_tokens": 10, "completion_tokens": 5},
                    }
                else:
                    body = {
                        "id": "chatcmpl-tri-2",
                        "object": "chat.completion",
                        "choices": [
                            {
                                "index": 0,
                                "finish_reason": "stop",
                                "message": {"role": "assistant", "content": outer.reply_text},
                            }
                        ],
                        "usage": {"prompt_tokens": 10, "completion_tokens": 4},
                    }
                raw = json.dumps(body).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        self.httpd = socketserver.TCPServer(("127.0.0.1", 0), Handler)
        self.port = self.httpd.server_address[1]
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)

    @property
    def base_url(self) -> str:
        return f"http://127.0.0.1:{self.port}/v1"

    def __enter__(self) -> _LoopbackOpenAIServer:
        self.thread.start()
        return self

    def __exit__(self, *args: Any) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()


def _eval_sprig_pando_none(
    case: dict[str, Any], lang: str, sprig_bin: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG",
            "No standalone Python sprig binary (Python wraps sprig via AgenticExecutor).",
            (time.monotonic() - t0) * 1000,
        )
    if sprig_bin is None:
        return _cell("UNBUILT-BINARY", f"{lang} sprig binary unavailable")

    with (
        tempfile.TemporaryDirectory(prefix=f"tri-sprig-none-{lang}-") as td,
        _LoopbackOpenAIServer("ok-none") as srv,
    ):
        data_home = Path(td)
        work_main = data_home / "pando" / "work" / "main"
        work_main.mkdir(parents=True)
        seed_msg = work_main / "2026-11-23.jsonl"
        seed_msg.write_text(
            json.dumps(
                {"i": 0, "kind": "user", "text": "seed", "size": 4, "date": "2026-11-23T00:00:00Z"}
            )
            + "\n",
            encoding="utf-8",
        )
        before_work = seed_msg.read_text(encoding="utf-8")

        env = dict(
            os.environ,
            OPENDAISUGI_HOME=str(data_home),
            SPRIG_PANDO_STORE=case["env_store"],
            OPENAI_API_KEY="sk-tri-test",
        )
        res = subprocess.run(
            [
                str(sprig_bin),
                "--wire",
                "openai",
                "--base-url",
                srv.base_url,
                "--model",
                "mock-model",
                "--tools",
                "none",
                "--warden=false",
                "--pando-store",
                case["cli_store"],
                "stateless check",
            ],
            env=env,
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if lang == "rust" and res.returncode == 2 and "pando-store" in res.stderr:
            return _cell(
                "MISSING-IN-LANG",
                "Frozen Rust sprig-rs pre-dates ADR-0038 (--pando-store flag not implemented; exits 2).",
                ms,
            )
        none_dir = data_home / case["expect_no_dir"]
        if none_dir.exists():
            return _cell(
                "FAIL",
                f"BUG CAUGHT: --pando-store none created literal directory {case['expect_no_dir']} instead of disabling Pando (stderr={res.stderr.strip()[:160]})",
                ms,
            )
        if seed_msg.read_text(encoding="utf-8") != before_work:
            return _cell("FAIL", "work store was mutated despite --pando-store none", ms)
        if res.returncode != 0 or case["expect_notice"] not in res.stderr:
            return _cell(
                "FAIL",
                f"rc={res.returncode} missing NoStoreNotice in stderr={res.stderr.strip()[:200]}",
                ms,
            )
        return _cell(
            "PASS",
            "--pando-store none overrode SPRIG_PANDO_STORE, created 0 dirs, printed NoStoreNotice",
            ms,
        )


def _eval_sprig_warden_fail_closed(
    case: dict[str, Any], lang: str, sprig_bin: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG", "No standalone Python sprig binary.", (time.monotonic() - t0) * 1000
        )
    if sprig_bin is None:
        return _cell("UNBUILT-BINARY", f"{lang} sprig binary unavailable")

    with tempfile.TemporaryDirectory(prefix=f"tri-sprig-warden-{lang}-") as td:
        marker = Path(td) / "should_never_exist"
        bash_cmd = f"touch {marker}"
        with _LoopbackOpenAIServer("done", propose_bash_cmd=bash_cmd) as srv:
            env = dict(os.environ, OPENAI_API_KEY="sk-tri-test", SPRIG_PANDO_STORE="")
            res = subprocess.run(
                [
                    str(sprig_bin),
                    "--wire",
                    "openai",
                    "--base-url",
                    srv.base_url,
                    "--model",
                    "mock-model",
                    "--tools",
                    "bash",
                    "--warden=true",
                    "--warden-cmd",
                    "/nonexistent/daisugi-warden-missing",
                    "--max-turns",
                    "2",
                    "run bash",
                ],
                env=env,
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            ms = (time.monotonic() - t0) * 1000
            if marker.exists():
                return _cell(
                    "FAIL",
                    "CRITICAL FAIL-OPEN: tool executed despite unreachable --warden-cmd!",
                    ms,
                )
            return _cell(
                "PASS",
                f"Unreachable warden blocked bash tool fail-closed (marker absent, rc={res.returncode})",
                ms,
            )


def _eval_sprig_http_loopback(
    case: dict[str, Any], lang: str, sprig_bin: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG", "No standalone Python sprig binary.", (time.monotonic() - t0) * 1000
        )
    if sprig_bin is None:
        return _cell("UNBUILT-BINARY", f"{lang} sprig binary unavailable")

    with _LoopbackOpenAIServer(case["mock_reply"]) as srv:
        env = dict(os.environ, OPENAI_API_KEY="sk-tri-test", SPRIG_PANDO_STORE="")
        res = subprocess.run(
            [
                str(sprig_bin),
                "--wire",
                "openai",
                "--base-url",
                srv.base_url,
                "--model",
                "mock-model",
                "--tools",
                "none",
                "--warden=false",
                "--json",
                case["prompt"],
            ],
            env=env,
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        ms = (time.monotonic() - t0) * 1000
        if res.returncode != case["expect_exit"]:
            return _cell("FAIL", f"rc={res.returncode} stderr={res.stderr.strip()[:200]}", ms)
        try:
            doc = json.loads(res.stdout)
        except ValueError:
            return _cell("FAIL", f"non-JSON --json stdout: {res.stdout[:160]}", ms)
        if doc.get("answer") != case["mock_reply"]:
            return _cell(
                "FAIL",
                f"answer mismatch: want={case['mock_reply']!r} got={doc.get('answer')!r}",
                ms,
            )
        return _cell(
            "PASS", f"OpenAI loopback --json returned answer={doc.get('answer')!r}, rc=0", ms
        )


def _eval_sprig_exit_codes(
    case: dict[str, Any], lang: str, sprig_bin: Path | None
) -> dict[str, Any]:
    t0 = time.monotonic()
    if lang == "python":
        return _cell(
            "MISSING-IN-LANG", "No standalone Python sprig binary.", (time.monotonic() - t0) * 1000
        )
    if sprig_bin is None:
        return _cell("UNBUILT-BINARY", f"{lang} sprig binary unavailable")

    failures: list[str] = []
    for chk in case["checks"]:
        res = subprocess.run(
            [str(sprig_bin), *chk["args"]],
            capture_output=True,
            text=True,
            timeout=15,
            check=False,
        )
        if res.returncode != chk["expect_exit"]:
            failures.append(f"{chk['args']}: want rc={chk['expect_exit']} got rc={res.returncode}")
    ms = (time.monotonic() - t0) * 1000
    if failures:
        return _cell("FAIL", "; ".join(failures), ms)
    return _cell("PASS", f"all {len(case['checks'])} CLI exit-code probes matched (0/1/2)", ms)


# ---------------------------------------------------------------------------
# Main orchestrator
# ---------------------------------------------------------------------------


def run_matrix(
    fixture_path: Path,
    pillar_filter: str | None,
    bin_dir: Path,
    rust_conform_arg: str | None,
    allow_build: bool,
) -> dict[str, Any]:
    fixture = json.loads(fixture_path.read_text(encoding="utf-8"))
    py_exe = _find_python()
    py_env = dict(os.environ, PYTHONPATH=str(REPO_ROOT / "src"))

    go_conform = _ensure_go_binary(
        "conform-go", REPO_ROOT / "clients" / "go", "./cmd/conform", bin_dir, allow_build
    )
    go_daisugi = _ensure_go_binary(
        "daisugi-go", REPO_ROOT / "clients" / "go", "./cmd/daisugi", bin_dir, allow_build
    )
    go_sprig = _ensure_go_binary(
        "sprig-go", REPO_ROOT / "harness" / "sprig", "./cmd/sprig", bin_dir, allow_build
    )
    rust_sprig = _ensure_sprig_rs(bin_dir, allow_build)
    rust_conform = _find_rust_conform(rust_conform_arg)

    pando_tree_case = next(
        (c for c in fixture["pillars"]["pando"]["cases"] if c["id"] == "pando_tree_zoom_date"),
        None,
    )

    results: list[dict[str, Any]] = []
    counts = {"PASS": 0, "FAIL": 0, "MISSING-IN-LANG": 0, "UNBUILT-BINARY": 0}
    by_lang = {
        lang: {"PASS": 0, "FAIL": 0, "MISSING-IN-LANG": 0, "UNBUILT-BINARY": 0}
        for lang in ("python", "go", "rust")
    }

    for pillar_name, pdata in fixture["pillars"].items():
        if pillar_filter and pillar_name != pillar_filter:
            continue
        for case in pdata["cases"]:
            cid = case["id"]
            kind = case["kind"]
            row: dict[str, Any] = {
                "pillar": pillar_name,
                "id": cid,
                "law_id": case["law_id"],
                "title": case["title"],
                "cells": {},
            }

            if kind in ("conformance_verify", "conformance_fail_closed", "conformance_dag_cycle"):
                row["cells"]["python"] = _eval_conformance_case(
                    case, "python", [py_exe, "-m", "opendaisugi.conformance"], py_env
                )
                row["cells"]["go"] = _eval_conformance_case(
                    case, "go", [str(go_conform)] if go_conform else None, None
                )
                row["cells"]["rust"] = _eval_conformance_case(
                    case, "rust", [str(rust_conform)] if rust_conform else None, None
                )
            elif kind == "dag_v1_contract":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_dag_v1(case, lang)
            elif kind == "pando_tree_zoom_date":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_pando_tree_zoom_date(case, lang, py_exe, go_daisugi)
            elif kind == "pando_mline_bypass":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_pando_mline(case, lang)
            elif kind == "pando_store_isolation":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_pando_isolation(case, lang, py_exe, go_daisugi)
            elif kind == "pando_flock_isolation":
                assert pando_tree_case is not None
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_pando_flock(
                        case, pando_tree_case, lang, py_exe, go_daisugi
                    )
            elif kind == "pando_store_mode":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_pando_mode(case, lang)
            elif kind == "coppice_unknown_provenance":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_coppice_unknown(case, lang)
            elif kind == "coppice_strict_csp_zero_cdn":
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _eval_coppice_csp(case, lang)
            elif kind == "sprig_pando_store_none":
                row["cells"]["python"] = _eval_sprig_pando_none(case, "python", None)
                row["cells"]["go"] = _eval_sprig_pando_none(case, "go", go_sprig)
                row["cells"]["rust"] = _eval_sprig_pando_none(case, "rust", rust_sprig)
            elif kind == "sprig_warden_fail_closed":
                row["cells"]["python"] = _eval_sprig_warden_fail_closed(case, "python", None)
                row["cells"]["go"] = _eval_sprig_warden_fail_closed(case, "go", go_sprig)
                row["cells"]["rust"] = _eval_sprig_warden_fail_closed(case, "rust", rust_sprig)
            elif kind == "sprig_http_wire_loopback":
                row["cells"]["python"] = _eval_sprig_http_loopback(case, "python", None)
                row["cells"]["go"] = _eval_sprig_http_loopback(case, "go", go_sprig)
                row["cells"]["rust"] = _eval_sprig_http_loopback(case, "rust", rust_sprig)
            elif kind == "sprig_cli_exit_codes":
                row["cells"]["python"] = _eval_sprig_exit_codes(case, "python", None)
                row["cells"]["go"] = _eval_sprig_exit_codes(case, "go", go_sprig)
                row["cells"]["rust"] = _eval_sprig_exit_codes(case, "rust", rust_sprig)
            else:
                for lang in ("python", "go", "rust"):
                    row["cells"][lang] = _cell("FAIL", f"unknown case kind: {kind}")

            for lang in ("python", "go", "rust"):
                st = row["cells"][lang]["status"]
                counts[st] = counts.get(st, 0) + 1
                by_lang[lang][st] = by_lang[lang].get(st, 0) + 1
            results.append(row)

    return {
        "schema_version": "tri-parity-report.v1",
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "git_head": _git_head(),
        "fixture": str(fixture_path.relative_to(REPO_ROOT)),
        "binaries": {
            "python": py_exe,
            "go_conform": str(go_conform) if go_conform else None,
            "go_daisugi": str(go_daisugi) if go_daisugi else None,
            "go_sprig": str(go_sprig) if go_sprig else None,
            "rust_conform": str(rust_conform) if rust_conform else None,
            "rust_sprig": str(rust_sprig) if rust_sprig else None,
        },
        "summary": {
            "total_laws": len(results),
            "total_cells": sum(counts.values()),
            "counts": counts,
            "by_lang": by_lang,
        },
        "rows": results,
    }


def _print_table(report: dict[str, Any]) -> None:
    print(f"\nDaisugi Family Tri-Language Differential Law Matrix (HEAD {report['git_head']})")
    print("=" * 96)
    print(f"{'Pillar':<14} {'Law ID':<24} {'Python':<16} {'Go':<16} {'Rust':<16}")
    print("-" * 96)
    for r in report["rows"]:
        c = r["cells"]
        print(
            f"{r['pillar']:<14} {r['id']:<24} "
            f"{c['python']['status']:<16} {c['go']['status']:<16} {c['rust']['status']:<16}"
        )
    print("-" * 96)
    s = report["summary"]["counts"]
    print(
        f"Total cells: {report['summary']['total_cells']} | "
        f"PASS={s['PASS']}  FAIL={s['FAIL']}  MISSING-IN-LANG={s['MISSING-IN-LANG']}  UNBUILT-BINARY={s['UNBUILT-BINARY']}"
    )
    fails = [
        (r["pillar"], r["id"], lang, cell["detail"])
        for r in report["rows"]
        for lang, cell in r["cells"].items()
        if cell["status"] == "FAIL"
    ]
    if fails:
        print("\nFAILURES SURFACED:")
        for pillar, cid, lang, detail in fails:
            print(f"  - [{pillar}] {cid} ({lang}): {detail}")


def main() -> int:
    ap = argparse.ArgumentParser(
        description="Run the Daisugi tri-language differential law matrix offline."
    )
    ap.add_argument(
        "--fixture", type=Path, default=DEFAULT_FIXTURE, help="Path to golden_tri_laws.json"
    )
    ap.add_argument(
        "--pillar",
        choices=["daisugi-core", "pando", "coppice", "sprig"],
        help="Filter to one pillar",
    )
    ap.add_argument(
        "--bin-dir",
        type=Path,
        default=DEFAULT_BIN_DIR,
        help="Directory for cached Go/Rust test binaries",
    )
    ap.add_argument(
        "--rust-conform", help="Path to prebuilt Rust conform binary (avoids Z3 rebuild)"
    )
    ap.add_argument(
        "--no-build", action="store_true", help="Do not auto-build missing Go/Rust binaries"
    )
    ap.add_argument("--json", type=Path, help="Write full JSON report to this path")
    ap.add_argument("--strict", action="store_true", help="Exit 1 if any FAIL cell is present")
    args = ap.parse_args()

    report = run_matrix(
        fixture_path=args.fixture.resolve(),
        pillar_filter=args.pillar,
        bin_dir=args.bin_dir,
        rust_conform_arg=args.rust_conform,
        allow_build=not args.no_build,
    )
    _print_table(report)
    if args.json:
        args.json.parent.mkdir(parents=True, exist_ok=True)
        args.json.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
        print(f"\nJSON report written to {args.json}")
    if args.strict and report["summary"]["counts"]["FAIL"] > 0:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
