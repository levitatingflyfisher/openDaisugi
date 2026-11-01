"""The one-line notice when the warden is on and the fence is off (plan task 4)."""

from __future__ import annotations

import json
import re
from pathlib import Path

import pytest
from typer.testing import CliRunner

from opendaisugi.cli import app
from opendaisugi.fence_notice import (
    LINE,
    LINE_OFF,
    LINE_UNKNOWN,
    LINE_WARDEN_OFF,
    config_turns_fence_off,
    notice,
    unconfined,
)

runner = CliRunner()


def _arm(root: Path) -> None:
    (root / "envelopes").mkdir(parents=True)


def _config(home: Path, text: str) -> None:
    d = home / ".config" / "coppice"
    d.mkdir(parents=True, exist_ok=True)
    (d / "coppice.toml").write_text(text, encoding="utf-8")


@pytest.fixture
def home(tmp_path, monkeypatch):
    h = tmp_path / "home"
    h.mkdir()
    monkeypatch.setenv("HOME", str(h))
    monkeypatch.delenv("XDG_CONFIG_HOME", raising=False)
    monkeypatch.setenv("OPENDAISUGI_HOME", str(h / "data"))
    return h


@pytest.mark.parametrize(
    "text,want",
    [
        ('fence = "off"\n', True),
        ("fence = 'off'  # mine\n", True),
        ('fence = "auto"\n', False),
        ('fence = "on"\n', False),
        ("", False),
        ('[ui]\nfence = "off"\n', False),
        ('theme = "x"\nfence = "off"\n', True),
    ],
)
def test_only_a_top_level_fence_off_counts(tmp_path, text, want):
    p = tmp_path / "coppice.toml"
    p.write_text(text)
    assert config_turns_fence_off(p) is want


def test_a_missing_config_is_not_off(tmp_path):
    assert config_turns_fence_off(tmp_path / "none.toml") is False


def test_a_fence_off_is_unconfined_warden_on_or_off(home, tmp_path):
    # O43: the notice no longer waits for the warden; only its words change.
    from opendaisugi.fence_notice import unconfined_notice

    root = tmp_path / "warden"
    _config(home, 'fence = "off"\n')
    assert unconfined_notice(root) == LINE_OFF
    _arm(root)
    assert unconfined_notice(root) == LINE
    (root / "DISARMED").write_text("")
    assert unconfined_notice(root) == LINE_OFF
    assert unconfined(root)


def test_warden_status_says_files_are_not_confined(home):
    root = home / "data" / "warden"
    _arm(root)
    _config(home, 'fence = "off"\n')
    res = runner.invoke(app, ["warden", "status", "--root", str(root)])
    assert LINE in res.output
    j = runner.invoke(app, ["warden", "status", "--root", str(root), "--json"])
    assert json.loads(j.output.splitlines()[0])["unconfined"] is True


def test_warden_status_is_quiet_when_the_fence_is_not_off(home):
    root = home / "data" / "warden"
    _arm(root)
    _config(home, 'fence = "auto"\n')
    res = runner.invoke(app, ["warden", "status", "--root", str(root)])
    assert "Files are not confined" not in res.output
    j = runner.invoke(app, ["warden", "status", "--root", str(root), "--json"])
    assert "unconfined" not in json.loads(j.output.splitlines()[0])


def test_status_says_it_once(home):
    data = home / "data"
    _arm(data / "warden")
    _config(home, 'fence = "off"\n')
    res = runner.invoke(app, ["status", "--data-dir", str(data)])
    assert res.output.count("Files are not confined") == 1


# O43: the coppice floor shows a notice whenever agent work runs unfenced,
# warden on or off. The oracle holds the same texts and the same rule for
# the config's part; the Go server's constants must match it word for word.

_GO_FENCE = (
    Path(__file__).resolve().parents[1] / "harness" / "coppice" / "internal" / "server" / "fence.go"
)


def _go_const(name: str, path: Path = _GO_FENCE) -> str:
    """The value of a Go string constant made of quoted parts joined by +."""
    lines = path.read_text(encoding="utf-8").splitlines()
    start = next(i for i, ln in enumerate(lines) if ln.startswith(f"const {name} = "))
    parts = []
    for ln in lines[start:]:
        parts += [json.loads(q) for q in re.findall(r'"(?:[^"\\]|\\.)*"', ln)]
        if not ln.rstrip().endswith("+"):
            break
    return "".join(parts)


@pytest.mark.parametrize(
    "go_name,py_value",
    [
        ("UnconfinedLine", LINE),
        ("UnconfinedOffLine", LINE_OFF),
        ("UnconfinedWardenOffLine", LINE_WARDEN_OFF),
    ],
)
def test_the_go_server_holds_the_same_text(go_name, py_value):
    assert _go_const(go_name) == py_value


_GO_CLI = (
    Path(__file__).resolve().parents[1] / "clients" / "go" / "internal" / "cli" / "fencenotice.go"
)


@pytest.mark.parametrize(
    "go_name,py_value",
    [
        ("unconfinedLine", LINE),
        ("unconfinedLineOff", LINE_OFF),
        ("unconfinedLineWardenOff", LINE_WARDEN_OFF),
        ("unconfinedLineUnknown", LINE_UNKNOWN),
    ],
)
def test_the_go_cli_holds_the_same_text(go_name, py_value):
    assert _go_const(go_name, _GO_CLI) == py_value


@pytest.mark.parametrize(
    "mode,warden,want",
    [
        ("off", True, LINE),
        ("off", False, LINE_OFF),
        ("auto", False, LINE_WARDEN_OFF),
        ("", False, LINE_WARDEN_OFF),
        ("auto", True, ""),
        ("on", False, ""),
        ("on", True, ""),
    ],
)
def test_the_notice_shows_warden_on_or_off(mode, warden, want):
    assert notice(mode, warden) == want


# O43 follow-up: the status commands give the floor's notice, warden on or
# off, but only where coppice is in use (a coppice.toml exists), so a plain
# daisugi user is not told about a floor they do not run.


@pytest.mark.parametrize(
    "text,armed,want",
    [
        ('fence = "off"\n', True, LINE),
        ('fence = "off"\n', False, LINE_OFF),
        ('fence = "auto"\n', False, LINE_WARDEN_OFF),
        ("", False, LINE_WARDEN_OFF),
        ('fence = "auto"\n', True, None),
        ('fence = "on"\n', False, None),
        (None, False, None),
        (None, True, None),
    ],
)
def test_the_status_commands_give_the_floor_notice(home, text, armed, want):
    root = home / "data" / "warden"
    if armed:
        _arm(root)
    else:
        root.mkdir(parents=True)
    if text is not None:
        _config(home, text)
    for args in (
        ["warden", "status", "--root", str(root)],
        ["status", "--data-dir", str(home / "data")],
    ):
        res = runner.invoke(app, args)
        if want is None:
            assert "Files are not confined" not in res.output, args
        else:
            assert want in res.output, args
            assert res.output.count("Files are not confined") == 1, args
    j = runner.invoke(app, ["warden", "status", "--root", str(root), "--json"])
    body = json.loads(j.output.splitlines()[0])
    assert body.get("unconfined", False) is (want is not None)


# Security Low on 003217b3: the mode is read with a TOML parser, as coppice
# reads it, and a form or value that cannot be told prints a line of its
# own, warden on or off, never nothing.


@pytest.mark.parametrize(
    "text,armed,want",
    [
        ('"fence" = "off"\n', True, LINE),
        ("fence = 'off' # mine\n", False, LINE_OFF),
        ('[ui]\nfence = "off"\n', True, None),
        ('fence = "maybe"\n', True, LINE_UNKNOWN),
        ("fence = 3\n", False, LINE_UNKNOWN),
        ("fence = \n", True, LINE_UNKNOWN),
    ],
)
def test_the_fence_mode_is_read_as_toml(home, text, armed, want):
    from opendaisugi.fence_notice import unconfined_notice

    root = home / "data" / "warden"
    if armed:
        _arm(root)
    _config(home, text)
    assert unconfined_notice(root) == (want or "")
    res = runner.invoke(app, ["warden", "status", "--root", str(root)])
    if want:
        assert want in res.output
