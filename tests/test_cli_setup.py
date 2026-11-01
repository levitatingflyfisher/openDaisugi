"""CLI: `daisugi tiers setup` (hardware → recommendation → qualify/wire) + status local-model line."""

import json

from typer.testing import CliRunner

from opendaisugi.cli import app

runner = CliRunner()


def test_setup_help():
    res = runner.invoke(app, ["tiers", "setup", "--help"])
    assert res.exit_code == 0
    assert "setup" in res.output.lower()


def test_setup_detects_and_recommends(tmp_path):
    res = runner.invoke(app, ["tiers", "setup", "--data-dir", str(tmp_path)])
    assert res.exit_code == 0, res.output
    low = res.output.lower()
    assert "llamafile" in low  # recommends the onefile runtime
    assert "qualif" in low  # provisional-until-qualified guidance
    assert "ram" in low or "vram" in low or "budget" in low  # reported the hardware budget


def test_setup_json(tmp_path):
    res = runner.invoke(app, ["tiers", "setup", "--data-dir", str(tmp_path), "--json"])
    assert res.exit_code == 0, res.output
    data = json.loads(res.output)
    assert "hardware" in data and "recommendation" in data
    assert data["recommendation"]["provisional"] is True


def test_setup_endpoint_requires_model(tmp_path):
    res = runner.invoke(
        app,
        ["tiers", "setup", "--data-dir", str(tmp_path), "--endpoint", "http://localhost:8080/v1"],
    )
    assert res.exit_code != 0
    assert "model" in res.output.lower()


def test_setup_is_gone_from_top_level_and_suggests_tiers_setup():
    res = runner.invoke(app, ["setup"])
    assert res.exit_code != 0
    assert "tiers" in res.output


def test_status_shows_local_model_section(tmp_path):
    res = runner.invoke(app, ["status", "--data-dir", str(tmp_path)])
    assert res.exit_code == 0, res.output
    low = res.output.lower()
    assert "local model" in low or "hardware" in low


def test_setup_serves_llamafile_on_loopback_with_a_patched_version(tmp_path):
    # Security review: the printed command names its bind, so llamafile's
    # own default never decides who can reach the server, and it names the
    # first llamafile whose llama.cpp holds the b7824 fixes (0.10.0).
    res = runner.invoke(app, ["tiers", "setup", "--data-dir", str(tmp_path)])
    assert res.exit_code == 0
    assert "llamafile 0.10.0 or later" in res.output
    assert (
        "llamafile --server -m <model>.gguf --host 127.0.0.1 --port 8080 --nobrowser" in res.output
    )


def test_setup_pins_llama_cpp_to_1x_on_loopback(tmp_path):
    # Llama.cpp is semver from v1.0.0 (build b12359); a 2.0 is a
    # breaking change, so the printed pin moves only by a deliberate edit.
    res = runner.invoke(app, ["tiers", "setup", "--data-dir", str(tmp_path)])
    assert res.exit_code == 0
    assert "or llama.cpp 1.x (v1.0.0 or later, below 2.0):" in res.output
    assert "llama-server -m <model>.gguf --host 127.0.0.1 --port 8080" in res.output
