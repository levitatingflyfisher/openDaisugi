# tests/test_config_resolved.py
"""`daisugi config`: every setting, where it came from, nothing hidden."""

from __future__ import annotations

import json

from opendaisugi.config import (
    installed_hook_mode,
    resolved_config,
    unknown_config_keys,
)


def _by_key(fields):
    return {f.key: f for f in fields}


def test_file_values_are_marked_file_and_others_default(tmp_path):
    (tmp_path / "config.yaml").write_text("warden_mode: enforce\n")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert got["warden_mode"].value == "enforce" and got["warden_mode"].source == "file"
    assert got["z3_timeout_ms"].source == "default"


def test_missing_file_is_all_defaults(tmp_path):
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert all(f.source == "default" for f in got.values() if "(resolved)" not in f.key)


def test_backend_source_env_vs_auto(tmp_path):
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert got["llm_backend (resolved)"].source == "auto"
    got = _by_key(
        resolved_config(
            tmp_path / "config.yaml",
            home=tmp_path,
            cwd=tmp_path,
            env={"OPENDAISUGI_LLM_BACKEND": "api"},
        )
    )
    assert got["llm_backend (resolved)"].source == "env"
    assert got["llm_backend (resolved)"].value == "api"


def test_installed_hook_mode_reads_claude_settings(tmp_path):
    settings = tmp_path / ".claude" / "settings.json"
    settings.parent.mkdir()
    settings.write_text(
        json.dumps(
            {
                "hooks": {
                    "PreToolUse": [
                        {
                            "matcher": "*",
                            "hooks": [
                                {
                                    "type": "command",
                                    "command": "/py -m opendaisugi.warden --mode enforce --root /r",
                                }
                            ],
                        }
                    ]
                }
            }
        )
    )
    assert installed_hook_mode(settings) == "enforce"
    assert installed_hook_mode(tmp_path / "nope.json") is None
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert got["warden_mode (resolved)"].value == "enforce"
    assert got["warden_mode (resolved)"].source == "global"


def test_warden_mode_falls_back_to_file_then_default(tmp_path):
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert got["warden_mode (resolved)"].source == "default"
    (tmp_path / "config.yaml").write_text("warden_mode: enforce\n")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert got["warden_mode (resolved)"].source == "file"


def _write_hook(settings_path, mode):
    settings_path.parent.mkdir(parents=True, exist_ok=True)
    settings_path.write_text(
        json.dumps(
            {
                "hooks": {
                    "PreToolUse": [
                        {
                            "hooks": [
                                {
                                    "type": "command",
                                    "command": f"py -m opendaisugi.warden_client --mode {mode} --root /r",
                                }
                            ]
                        }
                    ]
                }
            }
        )
    )


def test_cwd_only_hook_reads_as_a_directory_hook_not_default(tmp_path):
    """A `daisugi start --enforce` hook with no global hook installed must not
    under-report as `default` — that would hide an active enforce warden."""
    home = tmp_path / "home"
    cwd = tmp_path / "proj"
    _write_hook(cwd / ".claude" / "settings.json", "enforce")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=home, cwd=cwd, env={}))
    assert got["warden_mode (resolved)"].value == "enforce"
    assert got["warden_mode (resolved)"].source == "project"


def test_global_only_hook_reads_as_global(tmp_path):
    home = tmp_path / "home"
    cwd = tmp_path / "proj"
    _write_hook(home / ".claude" / "settings.json", "audit")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=home, cwd=cwd, env={}))
    assert got["warden_mode (resolved)"].value == "audit"
    assert got["warden_mode (resolved)"].source == "global"


def test_both_hooks_present_reports_the_stricter_and_lists_both(tmp_path):
    home = tmp_path / "home"
    cwd = tmp_path / "proj"
    _write_hook(home / ".claude" / "settings.json", "audit")
    _write_hook(cwd / ".claude" / "settings.json", "enforce")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=home, cwd=cwd, env={}))
    # effective = the stricter of the two, never just one of them
    assert got["warden_mode (resolved)"].value == "enforce"
    assert got["warden_mode (resolved)"].source == "project+global"
    # each hook is still named individually
    assert got["warden_mode (project)"].value == "enforce"
    assert got["warden_mode (global)"].value == "audit"
    # and how they combine is spelled out, not left implicit
    assert "intersection" in got["warden_mode (coexistence)"].value


def test_a_global_audit_hook_cannot_soften_a_cwd_enforce_hook(tmp_path):
    """The opposite ordering — enforce must still win when it's the global one
    and the directory one is only audit."""
    home = tmp_path / "home"
    cwd = tmp_path / "proj"
    _write_hook(home / ".claude" / "settings.json", "enforce")
    _write_hook(cwd / ".claude" / "settings.json", "audit")
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=home, cwd=cwd, env={}))
    assert got["warden_mode (resolved)"].value == "enforce"


def test_a_deleted_cwd_falls_back_instead_of_crashing(tmp_path, monkeypatch):
    """Path.cwd() raises OSError if the launch directory was deleted out from
    under a still-running process — resolved_config must not crash over it."""

    def _raise():
        raise FileNotFoundError("cwd deleted")

    monkeypatch.setattr("pathlib.Path.cwd", _raise)
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, env={}))
    assert got["warden_mode (resolved)"].source == "default"


def test_unknown_keys_are_reported_not_hidden(tmp_path):
    (tmp_path / "config.yaml").write_text("warden_mode: audit\nbanana: 1\n")
    assert unknown_config_keys(tmp_path / "config.yaml") == ["banana"]


def test_unknown_keys_recurse_into_a_nested_group(tmp_path):
    (tmp_path / "config.yaml").write_text("floor:\n  backnd: tmux\n")
    assert unknown_config_keys(tmp_path / "config.yaml") == ["floor.backnd"]


def test_a_known_nested_key_is_not_reported(tmp_path):
    (tmp_path / "config.yaml").write_text("floor:\n  backend: tmux\n")
    assert unknown_config_keys(tmp_path / "config.yaml") == []


def test_unknown_keys_combine_top_level_and_nested(tmp_path):
    (tmp_path / "config.yaml").write_text("banana: 1\nfloor:\n  backnd: tmux\n")
    assert unknown_config_keys(tmp_path / "config.yaml") == ["banana", "floor.backnd"]


def test_a_nested_group_that_is_not_a_mapping_never_crashes(tmp_path):
    (tmp_path / "config.yaml").write_text("floor: not-a-mapping\n")
    assert unknown_config_keys(tmp_path / "config.yaml") == []


def test_the_allotment_section_is_known_and_shows_only_the_names_of_its_keys(tmp_path):
    """The Go binary reads the allotment section (ADR-0031). Here it is a
    known field, so it is no unknown key, and config shows its key names."""
    path = tmp_path / "config.yaml"
    path.write_text("allotment:\n  mode: on\n  owners:\n    local:pando: {ceiling: scavenger}\n")
    assert unknown_config_keys(path) == []
    got = _by_key(resolved_config(path, home=tmp_path, cwd=tmp_path, env={}))
    assert got["allotment"].value == "mode, owners" and got["allotment"].source == "file"


def test_no_allotment_section_shows_no_row(tmp_path):
    got = _by_key(resolved_config(tmp_path / "config.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert "allotment" not in got


def test_saving_the_config_keeps_the_allotment_section(tmp_path):
    """A field the model does not know is dropped when the config is saved.
    The section must survive a `daisugi config set`."""
    import yaml

    from opendaisugi.config import load_config, save_config

    path = tmp_path / "config.yaml"
    path.write_text("allotment:\n  mode: on\n  max_hold_s: 900\n")
    save_config(load_config(path), path)
    again = load_config(path)
    assert again.allotment == {"mode": True, "max_hold_s": 900}
    # With no section, nothing is written for it.
    bare = tmp_path / "bare.yaml"
    bare.write_text("warden_mode: audit\n")
    save_config(load_config(bare), bare)
    assert "allotment" not in yaml.safe_load(bare.read_text())


def test_the_pando_section_is_known_and_kept_on_save(tmp_path):
    """The Go binary reads the pando section (the night's cap on Pando's
    model calls). It is a known field: no unknown key, its key names show,
    and a save keeps it."""
    from opendaisugi.config import load_config, save_config

    path = tmp_path / "config.yaml"
    path.write_text("pando:\n  night_max_calls: 40\n")
    assert unknown_config_keys(path) == []
    got = _by_key(resolved_config(path, home=tmp_path, cwd=tmp_path, env={}))
    assert got["pando"].value == "night_max_calls" and got["pando"].source == "file"
    save_config(load_config(path), path)
    assert load_config(path).pando == {"night_max_calls": 40}
    bare = _by_key(resolved_config(tmp_path / "none.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert "pando" not in bare


def test_the_improve_section_is_known_and_kept_on_save(tmp_path):
    """The Go binary reads the improve section (the improver's ladder of
    agent profiles). It is a known field: no unknown key, its key names
    show, and a save keeps it."""
    from opendaisugi.config import load_config, save_config

    path = tmp_path / "config.yaml"
    path.write_text("improve:\n  ladder: [big, small]\n  min_calls: 30\n")
    assert unknown_config_keys(path) == []
    got = _by_key(resolved_config(path, home=tmp_path, cwd=tmp_path, env={}))
    assert got["improve"].value == "ladder, min_calls" and got["improve"].source == "file"
    save_config(load_config(path), path)
    assert load_config(path).improve == {"ladder": ["big", "small"], "min_calls": 30}
    bare = _by_key(resolved_config(tmp_path / "none.yaml", home=tmp_path, cwd=tmp_path, env={}))
    assert "improve" not in bare
