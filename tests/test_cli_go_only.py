"""The CLI cases marked go_only (ruling INS-5): install is built in Go only,
so the oracle comparison leaves those cases out and counts them apart."""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(REPO / "clients"))

import cli_cases  # noqa: E402 - a script directory, not a package


def _fixture() -> list[dict]:
    path = REPO / "clients/fixtures/cli/cases.jsonl"
    return [json.loads(ln) for ln in path.read_text(encoding="utf-8").splitlines() if ln.strip()]


def test_every_go_only_name_is_a_case_the_writer_builds():
    names = {c["name"] for c in cli_cases.build_cases() + cli_cases.build_rich_cases()}
    assert len(cli_cases.GO_ONLY) == 135
    assert cli_cases.GO_ONLY <= names


def test_the_writer_marks_the_go_only_cases_and_no_other():
    cases = cli_cases.marked(cli_cases.build_cases() + cli_cases.build_rich_cases())
    assert {c["name"] for c in cases if c.get("go_only")} == cli_cases.GO_ONLY


def test_the_fixture_marks_the_go_only_cases_and_no_other():
    assert {c["name"] for c in _fixture() if c.get("go_only")} == cli_cases.GO_ONLY


def test_a_go_only_case_is_an_install_case():
    # The ruling covers install (uninstall is one of its flags), a recipe,
    # which runs an install, and a case that runs an install first.
    for c in _fixture():
        if c.get("go_only"):
            runs = [c["argv"], *c.get("pre", [])]
            assert any(argv[0] in ("install", "recipe") for argv in runs), c["name"]


@pytest.fixture
def scratch():
    # The compare script wants a short scratch path (a case root has at most
    # 56 characters), so this is not under tmp_path.
    with tempfile.TemporaryDirectory(prefix="cg") as d:
        yield Path(d)


def _compare(tmp_path: Path, scratch: Path, case: dict) -> subprocess.CompletedProcess:
    cases = tmp_path / "cases.jsonl"
    cases.write_text(json.dumps(case) + "\n", encoding="utf-8")
    binary = tmp_path / "wrong"
    binary.write_text("#!/bin/sh\necho not what the oracle printed\nexit 7\n", encoding="utf-8")
    binary.chmod(0o755)
    env = {
        **os.environ,
        "DAISUGI_CLI_SCRATCH": str(scratch),
        "PYTHONPATH": str(REPO / "src"),
        "PYTHONDONTWRITEBYTECODE": "1",
    }
    return subprocess.run(
        [
            sys.executable,
            str(REPO / "clients/cli_compare.py"),
            "--binary",
            str(binary),
            "--cases",
            str(cases),
        ],
        capture_output=True,
        text=True,
        env=env,
        timeout=120,
    )


_CASE = {
    "kind": "cli",
    "v": 1,
    "name": "install something",
    "argv": ["install", "--dry-run"],
    "before": {},
    "expect": {"exit": 0, "stdout": "the oracle's text\n", "stderr": [], "tree": {}},
}


def test_the_compare_reports_a_binary_that_differs(tmp_path, scratch):
    r = _compare(tmp_path, scratch, _CASE)
    assert r.returncode == 1, r.stdout + r.stderr
    assert "DISAGREE" in r.stdout
    assert "1 cases: disagree=1" in r.stdout


def test_the_compare_leaves_a_go_only_case_out_and_counts_it_apart(tmp_path, scratch):
    r = _compare(tmp_path, scratch, {**_CASE, "go_only": True})
    assert r.returncode == 0, r.stdout + r.stderr
    assert "DISAGREE" not in r.stdout
    # Left out is not agreement: the count names it, and nothing was compared.
    assert "\n0 cases: \n" in r.stdout
    assert "go-only, left out and not compared (INS-5): 1" in r.stdout
