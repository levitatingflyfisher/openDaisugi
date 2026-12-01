"""agy is switched off in the standalone Python callers too: the canopy's turns
and the daily-brief recipe. Both are outside the opendaisugi package, so each
holds its own copy of the constant, and this file pins the copies to the one
the binary exports (clients/fixtures/agy_stream/argv.json)."""

import importlib.util
import json
import os
import sys
import urllib.request
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parent.parent


@pytest.fixture
def brief():
    path = ROOT / "recipes/daily-brief-neon/daily_brief_neon.py"
    spec = importlib.util.spec_from_file_location("daily_brief_neon_hold", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _canopy_modules():
    return {n for n in sys.modules if n.split(".")[0] == "canopy_core"}


def _drop_new_canopy_modules(before):
    """Forget only the canopy modules this file loaded. A module that was
    loaded before stays: a daemon another test file loaded still holds it,
    and a second copy would let that file patch a copy the daemon never uses."""
    for name in _canopy_modules() - before:
        del sys.modules[name]


@pytest.fixture
def canopy(monkeypatch):
    before = _canopy_modules()
    monkeypatch.syspath_prepend(str(ROOT / "isometric-canopy"))
    from canopy_core import harnesses, voice_chat

    yield harnesses, voice_chat
    _drop_new_canopy_modules(before)


def test_modules_loaded_before_are_kept(monkeypatch):
    monkeypatch.syspath_prepend(str(ROOT / "isometric-canopy"))
    import canopy_core.voice_chat as loaded

    before = _canopy_modules()
    sys.modules["canopy_core._added_by_this_test"] = sys.modules["canopy_core"]
    _drop_new_canopy_modules(before)
    assert sys.modules["canopy_core.voice_chat"] is loaded
    assert "canopy_core._added_by_this_test" not in sys.modules


@pytest.fixture
def fake_agy(tmp_path, monkeypatch):
    """A home and a PATH that hold one agent, agy, which leaves a mark."""
    bin_dir, mark = tmp_path / "bin", tmp_path / "started"
    bin_dir.mkdir()
    agy = bin_dir / "agy"
    agy.write_text(f"#!/bin/sh\n: > '{mark}'\necho reply\n")
    agy.chmod(0o755)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("PATH", str(bin_dir))
    return mark


def test_the_copies_say_what_the_binary_says(brief, canopy):
    want = json.loads((ROOT / "clients/fixtures/agy_stream/argv.json").read_text())
    for mod in (brief, canopy[0]):
        assert (mod.AGY_HELD, mod.AGY_HELD_REASON) == (want["held"], want["held_reason"])


def test_the_daily_brief_does_not_start_agy(brief, fake_agy, tmp_path, capsys):
    out = tmp_path / "briefs"
    argv = ["--backend", "agy", "--repos-root", str(tmp_path), "--out-dir", str(out)]
    assert brief.main(argv) == 1
    assert brief.AGY_HELD_REASON in capsys.readouterr().err
    with pytest.raises(RuntimeError, match="switched off"):
        brief.call_agy_oneshot("hi", "")
    assert not fake_agy.exists() and not out.exists()


def test_a_canopy_turn_does_not_start_agy(canopy, fake_agy, tmp_path):
    harnesses, _ = canopy
    assert "agy" not in harnesses.AUTO_PREFERENCE_ORDER
    hid, spec, _ = harnesses.resolve_harness("auto", home_dir=tmp_path)
    assert hid != "agy" and not harnesses.starts_agy(spec["binary"])
    ok, why, receipt = harnesses.run_stateless_turn(
        "hi", harness="agy", include_pando_view=False, home_dir=tmp_path, data_dir=tmp_path
    )
    assert not ok and why == harnesses.AGY_HELD_REASON and receipt["error"] == "harness_held"
    assert not fake_agy.exists()


def test_a_custom_canopy_harness_cannot_start_agy(canopy, fake_agy, tmp_path, monkeypatch):
    harnesses, _ = canopy
    mine = {
        "id": "mine",
        "label": "mine",
        "binary": str(fake_agy.parent / "bin" / "agy"),
        "argv": ["agy", "{prompt}"],
        "prompt_mode": "template",
    }
    monkeypatch.setattr(harnesses, "load_custom_harnesses", lambda **_: {"mine": mine})
    assert harnesses.resolve_harness("auto", home_dir=tmp_path)[0] != "mine"
    ok, why, _ = harnesses.run_stateless_turn(
        "hi", harness="mine", include_pando_view=False, home_dir=tmp_path, data_dir=tmp_path
    )
    assert not ok and why == harnesses.AGY_HELD_REASON
    assert not fake_agy.exists()


@pytest.mark.parametrize("session", ["conv-1234", "new"])
def test_the_canopy_sends_no_prompt_to_a_live_conversation(canopy, fake_agy, monkeypatch, session):
    _, voice_chat = canopy

    def no_request(*_a, **_k):
        raise AssertionError("the conversation service was asked")

    monkeypatch.setattr(urllib.request, "urlopen", no_request)
    env = dict(os.environ, ANTIGRAVITY_LS_ADDRESS="127.0.0.1:9", ANTIGRAVITY_CSRF_TOKEN="test-only")
    ok, _, receipt = voice_chat._forward_via_antigravity_ls(
        message="hi", repo_name="r", repo_path="", session_id=session, env=env
    )
    assert not ok and "switched off" in receipt["reason"]
    assert not fake_agy.exists()
