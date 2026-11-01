"""Tests for opendaisugi.config — Config model + load/save helpers."""

from pathlib import Path

import yaml

from opendaisugi.config import (
    Config,
    auto_tend_enabled,
    default_config,
    ensure_auto_tend_consent,
    load_config,
    save_config,
)


def test_auto_tend_defaults_to_unasked():
    # None = we haven't asked yet (distinct from an explicit no).
    assert Config().auto_tend is None


def test_auto_tend_enabled_only_when_consented_true():
    assert auto_tend_enabled(Config(auto_tend=True)) is True
    assert auto_tend_enabled(Config(auto_tend=False)) is False
    assert auto_tend_enabled(Config(auto_tend=None)) is False


def test_ensure_auto_tend_consent_asks_once_and_persists(tmp_path):
    path = tmp_path / "config.yaml"
    calls = {"n": 0}

    def ask() -> bool:
        calls["n"] += 1
        return True

    cfg = ensure_auto_tend_consent(load_config(path), ask, path=path)
    assert cfg.auto_tend is True
    assert calls["n"] == 1
    assert load_config(path).auto_tend is True  # persisted

    # Already answered → never asks again.
    cfg2 = ensure_auto_tend_consent(load_config(path), ask, path=path)
    assert calls["n"] == 1
    assert cfg2.auto_tend is True


def test_ensure_auto_tend_consent_records_a_decline(tmp_path):
    path = tmp_path / "config.yaml"
    cfg = ensure_auto_tend_consent(load_config(path), lambda: False, path=path)
    assert cfg.auto_tend is False
    assert load_config(path).auto_tend is False


def test_default_config_has_expected_defaults():
    cfg = default_config()
    assert cfg.model == "anthropic/claude-sonnet-4-20250514"
    assert cfg.max_task_chars == 4000
    assert cfg.z3_timeout_ms == 500
    assert cfg.data_dir == Path.home() / ".opendaisugi"


def test_config_accepts_overrides():
    cfg = Config(model="openai/gpt-4o", max_task_chars=2000)
    assert cfg.model == "openai/gpt-4o"
    assert cfg.max_task_chars == 2000
    # Unspecified fields keep defaults
    assert cfg.z3_timeout_ms == 500


def test_load_config_missing_file_returns_defaults(tmp_path):
    missing = tmp_path / "config.yaml"
    cfg = load_config(missing)
    assert cfg.model == "anthropic/claude-sonnet-4-20250514"
    assert cfg.max_task_chars == 4000


def test_load_config_reads_existing_yaml(tmp_path):
    path = tmp_path / "config.yaml"
    path.write_text(
        yaml.safe_dump(
            {
                "model": "openai/gpt-4o-mini",
                "max_task_chars": 1500,
                "z3_timeout_ms": 250,
            }
        )
    )
    cfg = load_config(path)
    assert cfg.model == "openai/gpt-4o-mini"
    assert cfg.max_task_chars == 1500
    assert cfg.z3_timeout_ms == 250


def test_load_config_ignores_unknown_keys(tmp_path):
    # Unknown keys must not crash — forward compat with v0.1 fields.
    path = tmp_path / "config.yaml"
    path.write_text(
        yaml.safe_dump(
            {
                "model": "anthropic/claude-sonnet-4-20250514",
                "future_v01_field": "ignore_me",
            }
        )
    )
    cfg = load_config(path)
    assert cfg.model == "anthropic/claude-sonnet-4-20250514"


def test_save_config_creates_parent_directory(tmp_path):
    path = tmp_path / "nested" / "dir" / "config.yaml"
    cfg = Config(model="anthropic/claude-haiku-4-5-20251001")
    save_config(cfg, path)
    assert path.exists()
    loaded = yaml.safe_load(path.read_text())
    assert loaded["model"] == "anthropic/claude-haiku-4-5-20251001"


def test_save_then_load_is_stable(tmp_path):
    path = tmp_path / "config.yaml"
    original = Config(model="openai/gpt-4o", max_task_chars=3000, z3_timeout_ms=750)
    save_config(original, path)
    loaded = load_config(path)
    assert loaded.model == original.model
    assert loaded.max_task_chars == original.max_task_chars
    assert loaded.z3_timeout_ms == original.z3_timeout_ms


def test_config_ignores_retired_runtime_supervision_fields(tmp_path):
    """v0.1.0 shipped four aspirational supervisor-config fields (step_timeout_s,
    execution_timeout_s, approval_policy, max_output_bytes) that were never
    wired through the Daisugi facade to the Supervisor. They were removed in
    v0.9.0. This test pins the forward-compat guarantee: a config.yaml written
    by v0.1–v0.8 still loads, thanks to load_config's unknown-key filtering."""
    path = tmp_path / "legacy.yaml"
    path.write_text(
        yaml.safe_dump(
            {
                "model": "anthropic/claude-sonnet-4-20250514",
                "max_task_chars": 4000,
                "z3_timeout_ms": 500,
                "data_dir": str(Path.home() / ".opendaisugi"),
                "step_timeout_s": 60,
                "execution_timeout_s": 1200,
                "approval_policy": "allowlist+env",
                "max_output_bytes": 5 * 1024 * 1024,
            }
        )
    )
    loaded = load_config(path)
    assert loaded.model == "anthropic/claude-sonnet-4-20250514"
    assert loaded.max_task_chars == 4000


def test_module_selection_knobs_have_current_behaviour_defaults():
    cfg = default_config()
    assert cfg.warden_mode == "audit"
    assert cfg.verifier_client == "python"
    assert cfg.matcher_model == "lexical"
    assert cfg.llm_backend is None, "None means auto-detect, so a saved default pins nothing"
    assert cfg.envelope_source == "evidence-inferred"
    assert cfg.pathway_store_backend == "sqlite"


def test_module_selection_knobs_round_trip_through_yaml(tmp_path):
    path = tmp_path / "config.yaml"
    save_config(
        Config(warden_mode="enforce", verifier_client="go", pathway_store_backend="git"),
        path,
    )
    cfg = load_config(path)
    assert cfg.warden_mode == "enforce"
    assert cfg.verifier_client == "go"
    assert cfg.pathway_store_backend == "git"
    # unspecified knobs keep defaults
    assert cfg.matcher_model == "lexical"


def test_voice_defaults_are_cpu_safe_and_cleanup_is_off():
    config = default_config()
    assert config.voice_engine == "faster-whisper"
    assert config.voice_device == "cpu"
    assert config.voice_cleanup is False
    assert config.voice_cleanup_model is None
    assert config.voice_server_url == "http://127.0.0.1:7477"


def test_voice_model_default_matches_the_pinned_faster_whisper_test_model():
    from opendaisugi.voice import pins

    assert default_config().voice_model == pins.FASTER_WHISPER_TEST_MODEL


def test_voice_config_roundtrips_through_yaml(tmp_path):
    path = tmp_path / "config.yaml"
    config = default_config().model_copy(
        update={"voice_cleanup": True, "voice_cleanup_model": "ollama/llama3.2:3b"}
    )
    save_config(config, path)
    loaded = load_config(path)
    assert loaded.voice_cleanup is True
    assert loaded.voice_cleanup_model == "ollama/llama3.2:3b"


def test_save_config_makes_the_data_folder_private(tmp_path: Path) -> None:
    """The data folder holds the commands as captured: a folder save_config
    makes is 0700. One already there keeps its mode."""
    from opendaisugi.config import Config, save_config

    new = tmp_path / "data" / "sub"
    save_config(Config(), new / "config.yaml")
    assert (tmp_path / "data").stat().st_mode & 0o777 == 0o700
    assert new.stat().st_mode & 0o777 == 0o700
    kept = tmp_path / "kept"
    kept.mkdir()
    kept.chmod(0o755)
    save_config(Config(), kept / "config.yaml")
    assert kept.stat().st_mode & 0o777 == 0o755
