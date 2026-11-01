"""The opendaisugi-checklist skill ships as package data, with its references,
so install can copy it after ``uv add opendaisugi``."""

from __future__ import annotations


def test_skill_dir_bundles_references():
    import importlib.resources as ir

    skill_dir = ir.files("opendaisugi").joinpath("skills", "opendaisugi-checklist")
    assert skill_dir.joinpath("SKILL.md").is_file()
    assert len(skill_dir.joinpath("SKILL.md").read_text(encoding="utf-8")) > 500
    refs = skill_dir.joinpath("references")
    assert refs.is_dir()
    names = {p.name for p in refs.iterdir()}
    assert "postconditions.md" in names
    assert "mcp-usage.md" in names
