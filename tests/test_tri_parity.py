"""Verification tests for the Daisugi Family BitterPhoenix Seed Suite and Tri-Language Laws."""

from __future__ import annotations

import json
import re
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
PHOENIX_DIR = REPO_ROOT / "phoenix"
PILLARS = ("daisugi-core", "pando", "coppice", "sprig")


def test_all_four_pillars_have_complete_bitter_phoenix_seeds() -> None:
    assert (PHOENIX_DIR / "README.md").is_file()
    assert (PHOENIX_DIR / "RUNS.md").is_file()
    for pillar in PILLARS:
        pdir = PHOENIX_DIR / pillar
        for fname in ("SEED.md", "SPEC.md", "LAWS.md"):
            fpath = pdir / fname
            assert fpath.is_file(), f"missing {fpath}"
            text = fpath.read_text(encoding="utf-8")
            assert len(text.strip()) > 300, f"{fpath} is unexpectedly thin"
        seed = (pdir / "SEED.md").read_text(encoding="utf-8")
        assert "## Raw" in seed and "## Distilled" in seed, (
            f"{pillar}/SEED.md missing Raw/Distilled sections"
        )
        spec = (pdir / "SPEC.md").read_text(encoding="utf-8")
        ids = re.findall(r"^S(\d+)\.", spec, flags=re.MULTILINE)
        assert len(ids) >= 15, f"{pillar}/SPEC.md has too few numbered spec lines ({len(ids)})"
        assert len(ids) == len(set(ids)), f"{pillar}/SPEC.md reused a spec ID"
        laws = (pdir / "LAWS.md").read_text(encoding="utf-8")
        law_ids = re.findall(r"^\|\s*L(\d+)\s*\|", laws, flags=re.MULTILINE)
        assert len(law_ids) >= 5, f"{pillar}/LAWS.md has fewer than 5 laws ({len(law_ids)})"
        assert len(law_ids) == len(set(law_ids)), f"{pillar}/LAWS.md reused a law ID"


def test_zero_em_dashes_in_phoenix_suite_and_runner() -> None:
    targets = [
        *sorted(PHOENIX_DIR.rglob("*.md")),
        *sorted(PHOENIX_DIR.rglob("*.json")),
        REPO_ROOT / "scripts" / "run_tri_parity.py",
    ]
    offenders: list[str] = []
    for path in targets:
        text = path.read_text(encoding="utf-8")
        if "\u2014" in text:
            offenders.append(str(path.relative_to(REPO_ROOT)))
    assert not offenders, f"em-dash found in: {offenders}"


def test_golden_tri_laws_fixture_structure() -> None:
    fixture_path = PHOENIX_DIR / "laws" / "golden_tri_laws.json"
    assert fixture_path.is_file()
    doc = json.loads(fixture_path.read_text(encoding="utf-8"))
    assert doc["schema_version"] == "tri-laws.v1"
    assert set(doc["pillars"].keys()) == set(PILLARS)
    all_ids: list[str] = []
    for pillar, pdata in doc["pillars"].items():
        assert (REPO_ROOT / pdata["seed"]).is_file()
        assert (REPO_ROOT / pdata["spec"]).is_file()
        assert (REPO_ROOT / pdata["laws"]).is_file()
        assert len(pdata["cases"]) >= 2, f"{pillar} needs at least 2 golden cases"
        for case in pdata["cases"]:
            all_ids.append(case["id"])
    assert len(all_ids) == len(set(all_ids)), "duplicate case IDs in golden_tri_laws.json"
    required_ids = {
        "core_z3_allow",
        "core_z3_deny",
        "core_fail_closed",
        "core_dag_cycle",
        "core_dag_v1_roundtrip",
        "pando_tree_zoom_date",
        "pando_mline_bypass",
        "pando_store_isolation",
        "pando_flock_isolation",
        "pando_store_mode",
        "coppice_unknown_provenance",
        "coppice_strict_csp_zero_cdn",
        "sprig_pando_store_none",
        "sprig_warden_fail_closed",
        "sprig_http_wire_loopback",
        "sprig_cli_exit_codes",
    }
    assert required_ids.issubset(set(all_ids))
