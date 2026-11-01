"""The configuration matrix (clients/config_matrix.py): the rows cover every
pair of values, and the rows of each port that is here pass end to end.

The Python rows always run: they need only this venv's daisugi (and node 22
or newer for the pi row, and herdr for the herdr rows). A Go or Rust row runs when its binary is built at
the path the script looks for, or is named by DAISUGI_MATRIX_GO or
DAISUGI_MATRIX_RUST. No real model, no network beyond 127.0.0.1.
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(REPO / "clients"))

import config_matrix as cm  # noqa: E402


def test_rows_cover_every_allowed_pair_and_no_excluded_one():
    rows = cm.pairwise()
    covered = set().union(*(cm.row_pairs(r) for r in rows))
    assert cm.wanted_pairs() <= covered
    assert all(cm._excluded(r) is None for r in rows)
    assert len({cm.row_id(r) for r in rows}) == len(rows)
    # Pairwise, not the product: 4 harnesses x 3 ports is the floor.
    assert len(rows) == 12


def test_the_herdr_rows_are_claude_code_on_python_and_go():
    """`--report herdr` is Claude Code's warden layer only. Python and Go
    report to herdr; Rust is frozen without it (HDR-1)."""
    rows = cm.HERDR_ROWS
    assert rows and all(r["floor"] == "herdr" and r["harness"] == "claude" for r in rows)
    assert {r["port"] for r in rows} == {"python", "go"}
    assert {r["fence"] for r in rows} == {"unfenced", "fenced"}
    ids = [cm.row_id(r) for r in cm.all_rows()]
    assert len(set(ids)) == len(ids)
    assert all(i.startswith("herdr-") for i in map(cm.row_id, rows))


def test_python_has_no_fence_row():
    assert not [r for r in cm.pairwise() if r["port"] == "python" and r["fence"] == "fenced"]


def _binary(env: str, default: Path) -> Path | None:
    path = Path(os.environ.get(env) or default)
    return path if path.is_file() else None


def test_matrix_rows_pass(tmp_path):
    ports = ["python"]
    argv = [sys.executable, str(REPO / "clients/config_matrix.py"), "--work", str(tmp_path)]
    go = _binary("DAISUGI_MATRIX_GO", REPO / "clients/go/daisugi")
    rust = _binary("DAISUGI_MATRIX_RUST", REPO / "clients/rust/target/release/daisugi")
    if go:
        ports.append("go")
        argv += ["--go", str(go)]
    if rust:
        ports.append("rust")
        argv += ["--rust", str(rust)]
    node = cm._real_node()
    rows = [r for r in cm.all_rows() if r["port"] in ports]
    if node is None:
        rows = [r for r in rows if r["harness"] != "pi"]
    if shutil.which("herdr") is None:
        rows = [r for r in rows if r.get("floor") != "herdr"]
    if not rows:
        pytest.skip("no rows to run")
    for r in rows:
        argv += ["--only", cm.row_id(r)]
    out = tmp_path / "results.json"
    p = subprocess.run(
        [*argv, "--json", str(out)], capture_output=True, text=True, timeout=1800, check=False
    )
    results = json.loads(out.read_text())
    failed = {
        r["id"]: {k: v for k, v in r["steps"].items() if not v[0]} for r in results if not r["ok"]
    }
    assert not failed, p.stdout + p.stderr
    assert {r["id"] for r in results} == {cm.row_id(r) for r in rows}


def test_fenced_row_with_the_binary_in_work(tmp_path):
    """A binary kept in --work itself must not fail the fenced warden step.

    The fence binds the dir the hook's binary resolves to, but drops a dir
    that would reach a secret under HOME. When the matrix linked bin/daisugi
    to a binary whose dir held the row's scratch HOME, the hook ran into
    "Permission denied" inside the fence (18 Nov 2026). The matrix puts a
    real file in each row's bin, so where the caller keeps it does not matter.
    """
    go = _binary("DAISUGI_MATRIX_GO", REPO / "clients/go/daisugi")
    if go is None:
        pytest.skip("no Go daisugi built")
    above = tmp_path / "daisugi"
    above.write_bytes(go.read_bytes())
    above.chmod(0o755)
    # --work is the binary's own dir, so that dir holds each row's HOME. (A
    # longer path would pass the 107-byte unix socket limit and fail closed.)
    work = tmp_path
    out = tmp_path / "results.json"
    row = "claude-go-fenced-local"
    p = subprocess.run(
        [
            sys.executable,
            str(REPO / "clients/config_matrix.py"),
            "--work",
            str(work),
            "--go",
            str(above),
            "--only",
            row,
            "--json",
            str(out),
        ],
        capture_output=True,
        text=True,
        timeout=600,
        check=False,
    )
    results = json.loads(out.read_text())
    assert [r["id"] for r in results] == [row]
    log = (work / "logs" / f"{row}.log").read_text()
    assert results[0]["ok"], p.stdout + log
