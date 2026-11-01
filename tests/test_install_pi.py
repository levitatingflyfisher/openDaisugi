from __future__ import annotations

from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.install import install_harness_extension, uninstall_harness_extension


def test_installs_extension_file(tmp_path):
    modified = install_harness_extension("pi", home=tmp_path)
    dest = tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden"
    assert (dest / "index.ts").exists()
    assert modified  # something was written


def test_two_installs_are_idempotent_same_content(tmp_path):
    install_harness_extension("pi", home=tmp_path)
    dest = tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden"
    before = (dest / "index.ts").read_text()
    second = install_harness_extension("pi", home=tmp_path)
    after = (dest / "index.ts").read_text()
    assert before == after
    assert second == []  # nothing changed the second time


def test_install_replaces_a_planted_symlink_instead_of_writing_through_it(tmp_path):
    dest = tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden"
    dest.mkdir(parents=True)
    victim = tmp_path / "victim.txt"
    victim.write_text("keep me")
    (dest / "index.ts").symlink_to(victim)
    install_harness_extension("pi", home=tmp_path)
    assert not (dest / "index.ts").is_symlink()
    assert victim.read_text() == "keep me"


def test_uninstall_removes_the_directory(tmp_path):
    install_harness_extension("pi", home=tmp_path)
    dest = tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden"
    assert dest.exists()
    uninstall_harness_extension("pi", home=tmp_path)
    assert not dest.exists()


def test_uninstall_of_a_never_installed_harness_is_a_silent_no_op(tmp_path):
    assert uninstall_harness_extension("pi", home=tmp_path) == []


def test_cli_install_harness_pi_prints_the_honest_restart_and_mode_lines(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--yes"])
    assert result.exit_code == 0, result.output
    assert "Restart pi" in result.output or "/reload" in result.output
    assert "warden_mode: enforce" in result.output
    assert "will block" not in result.output  # false once no --mode travels on the wire
    assert (tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden" / "index.ts").exists()


def test_cli_install_unknown_harness_is_a_teaching_error(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    result = CliRunner().invoke(app, ["install", "--harness", "nope"])
    assert result.exit_code == 2
    assert "unknown harness" in result.output
    assert "pi" in result.output


def test_cli_install_harness_pi_uninstall(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    CliRunner().invoke(app, ["install", "--harness", "pi", "--yes"])
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--uninstall"])
    assert result.exit_code == 0, result.output
    assert not (tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden").exists()


def test_cli_install_harness_pi_dry_run_writes_nothing(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--dry-run"])
    assert result.exit_code == 0, result.output
    assert "would write" in result.output
    assert not (tmp_path / ".pi").exists()


def test_warden_check_format_help_names_pi():
    result = CliRunner().invoke(app, ["warden", "check", "--help"])
    assert result.exit_code == 0, result.output
    assert "pi" in result.output.split("--format", 1)[1][:200]


def test_cli_install_harness_pi_uninstall_dry_run_removes_nothing(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    CliRunner().invoke(app, ["install", "--harness", "pi", "--yes"])
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--uninstall", "--dry-run"])
    assert result.exit_code == 0, result.output
    assert "would remove" in result.output
    assert (tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden" / "index.ts").exists()


# -- the Pando memory extension, beside the warden's ------------------------

PANDO_SRC = (
    __import__("pathlib").Path(__file__).resolve().parent.parent
    / "src/opendaisugi/harness_pi/pando/index.ts"
)


def _pando(home):
    return home / ".pi" / "agent" / "extensions" / "pando-memory" / "index.ts"


def test_install_writes_the_pando_extension_with_the_absolute_daisugi(tmp_path, monkeypatch):
    import json

    monkeypatch.setattr("opendaisugi.install.daisugi_exe", lambda: "/opt/my bin/daisugi")
    written = install_harness_extension("pi", home=tmp_path)
    assert _pando(tmp_path) in written
    src = PANDO_SRC.read_text(encoding="utf-8")
    line = 'const DAISUGI = "daisugi";'
    assert src.count(line) == 1
    want = src.replace(line, f"const DAISUGI = {json.dumps('/opt/my bin/daisugi')};")
    assert _pando(tmp_path).read_text(encoding="utf-8") == want


def test_pando_extension_install_is_idempotent(tmp_path):
    install_harness_extension("pi", home=tmp_path)
    assert install_harness_extension("pi", home=tmp_path) == []


def test_pando_extension_is_rewritten_when_daisugi_moves(tmp_path, monkeypatch):
    monkeypatch.setattr("opendaisugi.install.daisugi_exe", lambda: "/a/daisugi")
    install_harness_extension("pi", home=tmp_path)
    monkeypatch.setattr("opendaisugi.install.daisugi_exe", lambda: "/b/daisugi")
    assert install_harness_extension("pi", home=tmp_path) == [_pando(tmp_path)]
    assert '"/b/daisugi"' in _pando(tmp_path).read_text(encoding="utf-8")


def test_pando_extension_never_writes_through_a_planted_symlink(tmp_path):
    _pando(tmp_path).parent.mkdir(parents=True)
    victim = tmp_path / "victim.txt"
    victim.write_text("keep me")
    _pando(tmp_path).symlink_to(victim)
    install_harness_extension("pi", home=tmp_path)
    assert not _pando(tmp_path).is_symlink()
    assert victim.read_text() == "keep me"


def test_uninstall_removes_the_pando_extension_too(tmp_path):
    install_harness_extension("pi", home=tmp_path)
    removed = uninstall_harness_extension("pi", home=tmp_path)
    assert _pando(tmp_path).parent in removed
    assert not _pando(tmp_path).parent.exists()


def test_harness_targets_name_both_pi_files(tmp_path):
    from opendaisugi.install import harness_extension_targets

    assert harness_extension_targets("pi", home=tmp_path) == [
        tmp_path / ".pi/agent/extensions/daisugi-warden/index.ts",
        _pando(tmp_path),
    ]


def test_cli_dry_run_names_both_pi_files(tmp_path, monkeypatch):
    monkeypatch.setattr("pathlib.Path.home", lambda: tmp_path)
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--dry-run"])
    assert result.exit_code == 0, result.output
    assert "daisugi-warden/index.ts" in result.output
    assert "pando-memory/index.ts" in result.output
    result = CliRunner().invoke(app, ["install", "--harness", "pi", "--uninstall", "--dry-run"])
    assert "pando-memory" in result.output
    assert not (tmp_path / ".pi").exists()


def test_pi_install_refuses_a_symlinked_extension_dir(tmp_path):
    """Security review, 14 Nov: a planted link at a parent dir would carry the
    extension somewhere else. Refused, as for OpenCode, and nothing is
    written through it."""
    import pytest

    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    _pando(tmp_path).parent.parent.mkdir(parents=True)
    _pando(tmp_path).parent.symlink_to(elsewhere)
    with pytest.raises(ValueError, match="is a symlink"):
        install_harness_extension("pi", home=tmp_path)
    assert list(elsewhere.iterdir()) == []
    assert not (tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden").exists()


def test_pi_install_refuses_a_symlinked_warden_dir(tmp_path):
    import pytest

    elsewhere = tmp_path / "elsewhere"
    elsewhere.mkdir()
    dest = tmp_path / ".pi" / "agent" / "extensions" / "daisugi-warden"
    dest.parent.mkdir(parents=True)
    dest.symlink_to(elsewhere)
    with pytest.raises(ValueError, match="daisugi-warden is a symlink"):
        install_harness_extension("pi", home=tmp_path)
    assert list(elsewhere.iterdir()) == []
