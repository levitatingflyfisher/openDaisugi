"""Auto-tend is part of the default install.

The install promises it. The Go install asks one plain question (default yes) and sets up a
nightly timer; install is built in Go only (INS-5), so its tests are
there. The run turns
captures into traces, then tends on a local model only, unless the person
said an explicit yes to paid Claude. It is staged: a dry pass that calls no
model, then the tend; and a run that kept nothing stops the next runs until
new traces arrive.
"""

from __future__ import annotations

import json
import os
from pathlib import Path

from typer.testing import CliRunner

from opendaisugi import auto_tend
from opendaisugi.auto_tend import TendModel, tend_model
from opendaisugi.cli import app
from opendaisugi.config import Config, save_config
from opendaisugi.local_setup import write_tier1_config

runner = CliRunner()


def _cap(root: Path, sid: str, prompt: str | None = None) -> None:
    """A captured session as the hook writes it: shell records only. With a
    prompt, the records name a Claude transcript that holds it, so the
    session converts to a trace with that task."""
    root.mkdir(parents=True, exist_ok=True)
    rows = [
        {
            "captured_at": 1.0,
            "session_id": sid,
            "tool_name": "Bash",
            "step_type": "shell",
            "command": "ls",
        },
        {
            "captured_at": 2.0,
            "session_id": sid,
            "tool_name": "Bash",
            "step_type": "shell",
            "command": "pwd",
        },
    ]
    if prompt is not None:
        # A transcript is read only under ~/.claude/projects (O42).
        t = Path(os.environ["HOME"]) / ".claude" / "projects" / "p" / f"{sid}.jsonl"
        t.parent.mkdir(parents=True, exist_ok=True)
        row = {"type": "user", "timestamp": "1970-01-01T00:00:00Z", "message": {"content": prompt}}
        t.write_text(json.dumps(row) + "\n")
        for r in rows:
            r["transcript_path"] = str(t)
    (root / f"{sid}.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))


# --- which model the background tend may use ------------------------------


def test_no_local_model_and_no_paid_yes_is_no_model(tmp_path):
    assert tend_model(Config(auto_tend=True), tmp_path) is None


def test_the_tiers_setup_model_is_the_local_model(tmp_path):
    write_tier1_config(
        tmp_path,
        model="ollama/qwen3:4b",
        base_url="http://127.0.0.1:11434",
        host_kind="ollama",
    )
    got = tend_model(Config(auto_tend=True), tmp_path)
    assert got == TendModel("ollama/qwen3:4b", "http://127.0.0.1:11434", True, "tiers setup")


def test_a_recorded_ollama_host_is_a_local_model(tmp_path):
    cfg = Config(
        auto_tend=True,
        llm_base_url="http://10.0.0.5:11434",
        llm_host_kind="ollama",
        llm_host_model="qwen3:8b",
    )
    # `tiers setup --remote` records the host in the data dir's config.
    save_config(cfg, tmp_path / "config.yaml")
    assert tend_model(cfg, tmp_path) == TendModel(
        "ollama/qwen3:8b", "http://10.0.0.5:11434", True, "llm host"
    )


def test_an_anthropic_host_is_not_local(tmp_path):
    cfg = Config(
        auto_tend=True, llm_base_url="http://x", llm_host_kind="anthropic", llm_host_model="m"
    )
    assert tend_model(cfg, tmp_path) is None


def test_a_paid_tier1_model_needs_the_paid_yes(tmp_path):
    (tmp_path / "local_tier1.json").write_text(
        json.dumps(
            {"model": "anthropic/claude-haiku-4-5", "base_url": None, "host_kind": "anthropic"}
        )
    )
    assert tend_model(Config(auto_tend=True), tmp_path) is None
    got = tend_model(Config(auto_tend=True, auto_tend_paid=True), tmp_path)
    assert got is not None and got.local is False


def test_the_named_model_comes_first(tmp_path):
    _record(tmp_path, "ollama/a", "http://localhost:11434", "ollama")
    got = tend_model(Config(auto_tend=True, auto_tend_model="ollama/b"), tmp_path)
    assert got == TendModel("ollama/b", None, True, "auto_tend_model")


def test_an_openai_wire_is_local_only_at_its_recorded_endpoint(tmp_path):
    assert tend_model(Config(auto_tend=True, auto_tend_model="openai/m"), tmp_path) is None
    cfg = Config(
        auto_tend=True, auto_tend_model="openai/m", llm_base_url="http://127.0.0.1:8080/v1"
    )
    # A loopback URL alone is not local: only what `tiers setup` recorded.
    assert tend_model(cfg, tmp_path) is None
    _record(tmp_path, "openai/m", "http://127.0.0.1:8080/v1", "openai")
    assert tend_model(cfg, tmp_path) == TendModel(
        "openai/m", "http://127.0.0.1:8080/v1", True, "auto_tend_model"
    )


def test_paid_yes_with_no_local_model_is_the_default_paid_model(tmp_path):
    got = tend_model(Config(auto_tend=True, auto_tend_paid=True), tmp_path)
    assert got == TendModel(auto_tend.PAID_MODEL, None, False, "paid")


def test_a_local_run_pins_its_backend_and_its_host(tmp_path):
    env = auto_tend.model_env(TendModel("ollama/q", "http://h:11434", True, "x"))
    assert env == {"OPENDAISUGI_LLM_BACKEND": "api", "OLLAMA_API_BASE": "http://h:11434"}
    env = auto_tend.model_env(TendModel("openai/m", "http://h:8080/v1", True, "x"))
    assert env == {
        "OPENDAISUGI_LLM_BACKEND": "api",
        "OPENAI_API_BASE": "http://h:8080/v1",
        "OPENDAISUGI_OPENAI_BASE_FROM_CONFIG": "1",
    }
    assert auto_tend.model_env(TendModel("anthropic/x", None, False, "paid")) == {}


# --- the staged run --------------------------------------------------------


class _Tends:
    """Records each tend the command makes, and what the environment was."""

    def __init__(self, monkeypatch, candidates=1, kept=1):
        self.calls: list[dict] = []
        self.candidates = candidates
        self.kept = kept
        monkeypatch.setattr(auto_tend, "dry_pass", self._dry)
        monkeypatch.setattr(auto_tend, "full_pass", self._full)

    def _dry(self, data_dir, choice):
        self.calls.append({"stage": "dry", "model": choice.model})
        return self.candidates

    def _full(self, data_dir, choice):
        self.calls.append(
            {
                "stage": "tend",
                "model": choice.model,
                "backend": os.environ.get("OPENDAISUGI_LLM_BACKEND"),
            }
        )
        return auto_tend.Outcome(created=self.kept, updated=0, skipped=0)


def _run(data: Path, *more: str):
    return runner.invoke(app, ["hook", "auto-tend", "--data-dir", str(data), *more])


def _record(data: Path, model: str, base_url: str, kind: str) -> None:
    """What `daisugi tiers setup --endpoint ... --wire` records."""
    write_tier1_config(data, model=model, base_url=base_url, host_kind=kind)


def _local(data: Path) -> None:
    save_config(Config(auto_tend=True, auto_tend_model="ollama/q"), data / "config.yaml")
    _record(data, "ollama/q", "http://localhost:11434", "ollama")


def test_with_no_local_model_captures_become_traces_and_tend_waits(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch)
    save_config(Config(auto_tend=True), tmp_path / "config.yaml")
    _cap(tmp_path / "captures", "s1")
    res = _run(tmp_path)
    assert res.exit_code == 0, res.output
    assert "converted 1 sessions" in res.output
    assert "tend waits: no local model is set up" in res.output
    assert tends.calls == []


def test_a_local_run_is_a_dry_pass_then_a_tend_on_the_local_model(tmp_path, monkeypatch):
    monkeypatch.setenv("OPENDAISUGI_LLM_BACKEND", "claude-code")
    tends = _Tends(monkeypatch)
    _local(tmp_path)
    _cap(tmp_path / "captures", "s1")
    res = _run(tmp_path)
    assert res.exit_code == 0, res.output
    assert [c["stage"] for c in tends.calls] == ["dry", "tend"]
    assert tends.calls[1] == {"stage": "tend", "model": "ollama/q", "backend": "api"}
    assert "dry run: 1 group(s) to distil" in res.output
    assert "tend: created=1 updated=0 skipped=0" in res.output
    # The pin is for the tend only.
    assert os.environ["OPENDAISUGI_LLM_BACKEND"] == "claude-code"


def test_a_dry_pass_with_nothing_to_distil_calls_no_model(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch, candidates=0)
    _local(tmp_path)
    _cap(tmp_path / "captures", "s1")
    res = _run(tmp_path)
    assert res.exit_code == 0, res.output
    assert [c["stage"] for c in tends.calls] == ["dry"]
    assert "dry run: nothing to distil" in res.output


def test_a_run_that_kept_nothing_stops_the_next_until_new_traces(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch, kept=0)
    _local(tmp_path)
    _cap(tmp_path / "captures", "s1")
    assert _run(tmp_path).exit_code == 0
    assert [c["stage"] for c in tends.calls] == ["dry", "tend"]
    tends.calls.clear()
    res = _run(tmp_path, "--min-interval", "0")
    assert res.exit_code == 0, res.output
    assert tends.calls == []
    assert "tend skipped: no new traces since a run that kept nothing" in res.output
    _cap(tmp_path / "captures", "s2")
    assert _run(tmp_path, "--min-interval", "0").exit_code == 0
    assert [c["stage"] for c in tends.calls] == ["dry", "tend"]


def test_a_run_that_kept_something_does_not_stop_the_next(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch, kept=1)
    _local(tmp_path)
    _cap(tmp_path / "captures", "s1")
    assert _run(tmp_path).exit_code == 0
    tends.calls.clear()
    assert _run(tmp_path, "--min-interval", "0").exit_code == 0
    assert [c["stage"] for c in tends.calls] == ["dry", "tend"]


def test_force_never_spends_paid_claude_without_the_yes(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch)
    _cap(tmp_path / "captures", "s1")
    res = _run(tmp_path, "--force")
    assert res.exit_code == 0, res.output
    assert tends.calls == []
    assert "tend waits: no local model is set up" in res.output


def test_skip_distill_converts_only(tmp_path, monkeypatch):
    tends = _Tends(monkeypatch)
    _local(tmp_path)
    _cap(tmp_path / "captures", "s1")
    res = _run(tmp_path, "--skip-distill")
    assert res.exit_code == 0, res.output
    assert tends.calls == []


# --- the dry pass is model-free ---------------------------------------------


def test_the_dry_pass_counts_groups_and_calls_no_model(tmp_path, monkeypatch):
    from opendaisugi import distiller

    def no_model(*a, **k):
        raise AssertionError("the dry pass called a model")

    monkeypatch.setattr(distiller, "get_model_client", no_model)
    monkeypatch.setenv("HOME", str(tmp_path))
    # The transcript check and the view take the home from the password database.
    monkeypatch.setattr("opendaisugi.userhome._lookup", lambda: str(tmp_path))
    save_config(Config(auto_tend=True, matcher_model="lexical"), tmp_path / "config.yaml")
    _record(tmp_path, "ollama/q", "http://localhost:11434", "ollama")
    for i in range(3):
        _cap(tmp_path / "captures", f"s{i}", prompt=f"list the work folder {i}")
    assert _run(tmp_path, "--skip-distill").exit_code == 0
    n = auto_tend.dry_pass(tmp_path, TendModel("ollama/q", None, True, "x"))
    assert n == 1
    assert not (tmp_path / "pathways.db").exists() or auto_tend._pathway_count(tmp_path) == 0


# --- one way to tend in the background ---------------------------------------


def test_the_capture_hook_no_longer_starts_a_tend(tmp_path, monkeypatch):
    import opendaisugi.hook as hook

    assert not hasattr(hook, "maybe_trigger_background_tend")
    assert not hasattr(hook, "_spawn_detached_auto_tend")


def test_the_resident_warden_mirrors_a_call_and_starts_nothing(tmp_path, monkeypatch):
    import subprocess

    from opendaisugi.models import Envelope, Permission
    from opendaisugi.warden import register_envelope, warden_and_contract

    def no_process(*a, **k):
        raise AssertionError("the warden started a process")

    monkeypatch.setattr(subprocess, "Popen", no_process)
    data = tmp_path / "d"
    data.mkdir()
    save_config(Config(auto_tend=True), data / "config.yaml")
    env = Envelope(generated_by="test", task="t", permissions=Permission(shell_allowlist=["ls"]))
    register_envelope(env, root=data / "warden")
    payload = json.dumps(
        {"tool_name": "bash", "tool_input": {"command": "ls"}, "session_id": "s1"}
    ).encode()
    warden_and_contract(
        payload, root=data / "warden", fmt="pi", captures_root=data / "warden" / "captures"
    )
    assert (data / "warden" / "captures" / "s1.jsonl").is_file()
    assert not (data / ".hook-record-tend-trigger").exists()
