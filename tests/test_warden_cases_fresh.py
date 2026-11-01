"""A warden fix cannot land in one client only.

The shared warden cases (clients/fixtures/warden/cases.jsonl) are what the
Go and Rust wardens are compared against in CI. They are written by the
Python oracle, and their manifest records a hash of the oracle's rule
modules. When a rule changes in Python, this test fails until the cases are
written again; the Go and Rust compares then fail until both ports carry the
change. On 9 November three warden fixes landed in Python only and the
installed Go warden never got them; this is the check that would have said
so.
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "clients"))

import warden_cases  # noqa: E402


def test_the_shared_warden_cases_were_written_by_this_oracle():
    manifest = json.loads((ROOT / "clients/fixtures/warden/cases.manifest.json").read_text())
    assert manifest.get("oracle_sha256") == warden_cases.oracle_digest(), (
        "the warden's Python rules changed since clients/fixtures/warden/cases.jsonl was written. "
        "Run: uv run --no-sync python clients/warden_cases.py. Then the Go and Rust compares "
        "(clients/warden_compare.py) show what the ports owe."
    )


def test_every_rule_module_is_in_the_oracle_list():
    src = ROOT / "src" / "opendaisugi"
    rules = {p.name for p in src.glob("*_rule.py")}
    missing = rules - set(warden_cases.WARDEN_ORACLE)
    assert not missing, f"name these rule modules in warden_cases.WARDEN_ORACLE: {sorted(missing)}"
