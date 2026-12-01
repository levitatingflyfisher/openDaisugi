"""The data directory rule, the same in Python, Go and Rust:

OPENDAISUGI_HOME when set; else $XDG_DATA_HOME/opendaisugi when
XDG_DATA_HOME is set and ~/.opendaisugi does not exist; else ~/.opendaisugi.
An existing install keeps its directory.
"""

from __future__ import annotations

from pathlib import Path

from opendaisugi.datahome import data_home, guarded_data_dirs


def test_neither_set_is_the_dot_directory(tmp_path):
    assert data_home({}, tmp_path) == tmp_path / ".opendaisugi"


def test_opendaisugi_home_wins(tmp_path):
    (tmp_path / ".opendaisugi").mkdir()
    env = {"OPENDAISUGI_HOME": str(tmp_path / "od"), "XDG_DATA_HOME": str(tmp_path / "x")}
    assert data_home(env, tmp_path) == tmp_path / "od"


def test_xdg_when_the_dot_directory_is_absent(tmp_path):
    env = {"XDG_DATA_HOME": str(tmp_path / "x")}
    assert data_home(env, tmp_path) == tmp_path / "x" / "opendaisugi"


def test_an_existing_dot_directory_keeps_working(tmp_path):
    (tmp_path / ".opendaisugi").mkdir()
    env = {"XDG_DATA_HOME": str(tmp_path / "x")}
    assert data_home(env, tmp_path) == tmp_path / ".opendaisugi"


def test_empty_values_count_as_unset(tmp_path):
    env = {"OPENDAISUGI_HOME": "", "XDG_DATA_HOME": ""}
    assert data_home(env, tmp_path) == tmp_path / ".opendaisugi"


def test_the_process_environment_is_the_default(monkeypatch, tmp_path):
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("OPENDAISUGI_HOME", str(tmp_path / "od"))
    assert data_home() == tmp_path / "od"


def test_the_guarded_set_holds_every_place_the_data_can_be(tmp_path):
    """The warden guards each directory the rule can pick, with no exists
    check, so a move of the data never leaves the warden's own state open."""
    env = {"OPENDAISUGI_HOME": str(tmp_path / "od"), "XDG_DATA_HOME": str(tmp_path / "x")}
    assert guarded_data_dirs(env, tmp_path) == [
        tmp_path / ".opendaisugi",
        tmp_path / "od",
        tmp_path / "x" / "opendaisugi",
    ]
    assert guarded_data_dirs({}, tmp_path) == [tmp_path / ".opendaisugi"]
    same = {"OPENDAISUGI_HOME": str(tmp_path / ".opendaisugi")}
    assert guarded_data_dirs(same, tmp_path) == [tmp_path / ".opendaisugi"]


def test_the_module_is_stdlib_only():
    """warden_client imports it on the hook's hot path."""
    src = (Path(__file__).resolve().parent.parent / "src/opendaisugi/datahome.py").read_text()
    imports = [ln for ln in src.splitlines() if ln.startswith(("import ", "from "))]
    assert all(
        ln.split()[1].split(".")[0] in {"__future__", "os", "pathlib", "collections"}
        for ln in imports
    ), imports


def test_a_leading_tilde_is_expanded(tmp_path):
    assert data_home({"OPENDAISUGI_HOME": "~/od"}, tmp_path) == tmp_path / "od"
    assert data_home({"OPENDAISUGI_HOME": "~"}, tmp_path) == tmp_path
    xdg = {"XDG_DATA_HOME": "~/x"}
    assert data_home(xdg, tmp_path) == tmp_path / "x" / "opendaisugi"


def test_a_value_that_is_not_absolute_is_ignored(tmp_path):
    """A relative value would move with the cwd, so the warden's state could
    land in an agent's workspace. It is ignored, as the XDG spec says."""
    for bad in ("od", "./od", "~user/od", "~od", ""):
        assert data_home({"OPENDAISUGI_HOME": bad}, tmp_path) == tmp_path / ".opendaisugi", bad
        assert data_home({"XDG_DATA_HOME": bad}, tmp_path) == tmp_path / ".opendaisugi", bad
    both = {"OPENDAISUGI_HOME": "od", "XDG_DATA_HOME": str(tmp_path / "x")}
    assert data_home(both, tmp_path) == tmp_path / "x" / "opendaisugi"


def test_the_guarded_set_holds_the_expanded_value_and_drops_relative_ones(tmp_path):
    env = {"OPENDAISUGI_HOME": "~/od", "XDG_DATA_HOME": "rel"}
    assert guarded_data_dirs(env, tmp_path) == [tmp_path / ".opendaisugi", tmp_path / "od"]


def test_coppice_data_home_ignores_whether_dot_dir_exists(tmp_path):
    """coppice never asks if ~/.opendaisugi exists (F11). The daisugi socket
    lookup must give the same answer: XDG set, XDG_RUNTIME_DIR unset."""
    from opendaisugi.datahome import coppice_data_home

    home = tmp_path / "h"
    (home / ".opendaisugi").mkdir(parents=True)
    xdg = tmp_path / "x"
    env = {"XDG_DATA_HOME": str(xdg)}
    assert coppice_data_home(env, home) == xdg / "opendaisugi"
    assert coppice_data_home({}, home) == home / ".opendaisugi"
    assert coppice_data_home({"OPENDAISUGI_HOME": "/o", **env}, home) == Path("/o")


def test_coppice_data_home_keeps_old_coppice_data(tmp_path):
    from opendaisugi.datahome import coppice_data_home

    home = tmp_path / "h"
    (home / ".opendaisugi" / "coppice").mkdir(parents=True)
    (home / ".opendaisugi" / "coppice" / "state").write_text("x")
    env = {"XDG_DATA_HOME": str(tmp_path / "x")}
    assert coppice_data_home(env, home) == home / ".opendaisugi"


STORE = "foreman"  # names-ok: the on-disk store name


def test_legacy_store_data_keeps_the_legacy_dir(tmp_path):
    from opendaisugi.datahome import coppice_data_home

    home = tmp_path
    (home / ".opendaisugi" / "coppice").mkdir(parents=True)  # empty, as an old install leaves it
    (home / ".opendaisugi" / STORE / "main").mkdir(parents=True)
    (home / ".opendaisugi" / STORE / "main" / "2026-10-01.jsonl").write_text("{}\n")
    xdg = tmp_path / "x"
    xdg.mkdir()
    assert coppice_data_home({"XDG_DATA_HOME": str(xdg)}, home) == home / ".opendaisugi"


def test_xdg_store_data_wins_over_legacy(tmp_path):
    from opendaisugi.datahome import coppice_data_home

    home = tmp_path
    (home / ".opendaisugi" / STORE / "main").mkdir(parents=True)
    (home / ".opendaisugi" / STORE / "main" / "a").write_text("x")
    xdg = tmp_path / "x"
    (xdg / "opendaisugi" / STORE / "main").mkdir(parents=True)
    (xdg / "opendaisugi" / STORE / "main" / "b").write_text("x")
    assert coppice_data_home({"XDG_DATA_HOME": str(xdg)}, home) == xdg / "opendaisugi"


def test_state_home_follows_xdg_and_ignores_relative(tmp_path):
    from opendaisugi.datahome import state_home

    assert state_home({}, tmp_path) == tmp_path / ".local" / "state"
    assert state_home({"XDG_STATE_HOME": str(tmp_path / "st")}, tmp_path) == tmp_path / "st"
    assert state_home({"XDG_STATE_HOME": "~/st"}, tmp_path) == tmp_path / "st"
    assert state_home({"XDG_STATE_HOME": "relative/st"}, tmp_path) == tmp_path / ".local" / "state"


def test_data_home_with_alias_honors_opendaisugi_home_first(tmp_path):
    from opendaisugi.datahome import data_home_with_alias

    env = {
        "OPENDAISUGI_HOME": str(tmp_path / "od"),
        "DAISUGI_DATA_DIR": str(tmp_path / "legacy"),
    }
    assert data_home_with_alias(env, tmp_path) == tmp_path / "od"
    assert (
        data_home_with_alias({"DAISUGI_DATA_DIR": str(tmp_path / "legacy")}, tmp_path)
        == tmp_path / "legacy"
    )
