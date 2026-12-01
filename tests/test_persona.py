"""Unit tests for starter packs and SoulSpec/Hermes/Muse/GrokBot persona interop."""

from __future__ import annotations

import json
from pathlib import Path

from opendaisugi.persona import (
    create_persona,
    detect_format,
    export_persona,
    import_persona,
    init_pack,
)


def test_init_all_three_public_packs(tmp_path: Path) -> None:
    expected = {
        "software-factory": {
            "planner",
            "builder",
            "verifier",
            "systems-perf",
            "warden-auditor",
            "release-ops",
        },
        "research-lab": {
            "principal-investigator",
            "lab-scientist",
            "econometrics-analyst",
            "paper-scout",
            "skeptical-reviewer",
        },
        "craft-studio": {
            "design-director",
            "copy-editor",
            "product-strategist",
            "growth-lead",
            "ops-steward",
        },
    }
    for pack, slugs in expected.items():
        dest = tmp_path / pack
        installed = set(init_pack(pack, dest))
        assert installed == slugs
        for slug in slugs:
            assert (dest / slug / "SOUL.md").is_file()
            assert (dest / slug / "soul.json").is_file()
            assert (dest / slug / "AGENTS.md").is_file()


def test_roundtrip_soulspec_hermes_muse_grokbot(tmp_path: Path) -> None:
    pdir = tmp_path / "personas"
    create_persona(
        "lab-analyst",
        pdir,
        name="Lab Analyst",
        role="Bench Metrology",
        avatar="research-lab/lab-scientist",
        pando_store="research",
        profile="freehand",
        quote="Verify the units before trusting the simulation.",
    )
    assert (pdir / "lab-analyst" / "SOUL.md").is_file()
    soul = json.loads((pdir / "lab-analyst" / "soul.json").read_text(encoding="utf-8"))
    assert soul["sprig_profile"] == "freehand"
    assert soul["pando_store"] == "research"

    for fmt in ("soulspec", "hermes", "muse", "grokbot"):
        out_dir = tmp_path / f"export-{fmt}"
        export_persona("lab-analyst", pdir, fmt, out_dir)
        assert detect_format(out_dir) == fmt
        imp_slug, imp_dir = import_persona(out_dir, pdir, fmt="auto", slug=f"imp-{fmt}")
        assert imp_slug == f"imp-{fmt}"
        assert (imp_dir / "SOUL.md").is_file()
        assert (imp_dir / "soul.json").is_file()


def test_grokbot_import_quarantines_outbound_tools(tmp_path: Path) -> None:
    pdir = tmp_path / "personas"
    gb = tmp_path / "council.yaml"
    gb.write_text(
        "bot_name: Civic Monitor\n"
        "title: Public Agenda Tracker\n"
        "profile_description: Track municipal agendas and draft memos.\n"
        "integrations:\n"
        "  - rss_feed\n"
        "  - send_email\n"
        "  - submit_foia\n"
        "skills:\n"
        "  - summarize_agenda\n"
        "  - post_comment\n",
        encoding="utf-8",
    )
    slug, dest = import_persona(gb, pdir, fmt="auto")
    assert slug == "civic-monitor"
    env = json.loads((dest / "warden-envelope.json").read_text(encoding="utf-8"))
    assert env["invariants"][0]["type"] == "no_autonomous_outbound_send"
    blocked = {item["value"] for item in env["invariants"][0]["expr"]["pred"]["items"]}
    assert {"send_email", "submit_foia", "post_comment"} <= blocked


def test_a_persona_envelope_is_written_only_when_it_is_an_envelope(tmp_path: Path) -> None:
    """sprig enforces warden-envelope.json (warden check --narrow), so the
    writers make one only when asked, and only a real envelope. The Go twin
    is TestPersonaEnvelopeIsWrittenOnlyWhenItIsAnEnvelope."""
    import pytest

    from opendaisugi.persona import PERSONA_WARDEN_LINE

    dest = create_persona("plain", tmp_path, name="Plain", role="Clerk")
    assert not (dest / "warden-envelope.json").exists()
    assert "warden_envelope" not in json.loads((dest / "soul.json").read_text())
    assert PERSONA_WARDEN_LINE in (dest / "SOUL.md").read_text()

    for bad in (
        {"mode": "enforce", "allow_outbound_without_approval": False},
        {"permissions": "x"},
    ):
        with pytest.raises(ValueError, match="not an envelope"):
            create_persona("bad", tmp_path, name="Bad", role="Clerk", warden_envelope=bad)
        assert not (tmp_path / "bad").exists()

    good = {"generated_by": "t", "task": "t", "permissions": {"file_read": ["/w/docs/**"]}}
    dest = create_persona("docs", tmp_path, name="Docs", role="Clerk", warden_envelope=good)
    assert json.loads((dest / "warden-envelope.json").read_text())["permissions"]["file_read"] == [
        "/w/docs/**"
    ]
