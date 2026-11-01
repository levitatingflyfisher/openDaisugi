"""Whether a model is local is an allow-list (security distill-pointers
review, 15 Nov 2026): a model is local only when its requests go over the
chat wire, on the HTTP backend, to exactly the endpoint `daisugi tiers
setup` recorded: the Tier-1 endpoint (local_tier1.json) or the recorded
model host (config.yaml llm_base_url with llm_host_kind ollama or openai).
Scheme, host, port and path prefix must match. Nothing else counts: no
loopback guess, never the router's port, and an Ollama cloud model (a name
whose tag is "cloud" or ends in "-cloud") runs on ollama.com, so it is
remote even through the local daemon.
"""

from __future__ import annotations

import json
import os

import pytest

from opendaisugi.config import Config, save_config
from opendaisugi.model_locality import is_cloud_model, model_is_local, recorded_endpoints


def env(**kw) -> dict[str, str]:
    return {"OPENDAISUGI_LLM_BACKEND": "api", **kw}


def tier1(dd, base_url, kind="ollama", model="ollama/gemma"):
    dd.mkdir(parents=True, exist_ok=True)
    (dd / "local_tier1.json").write_text(
        json.dumps({"model": model, "base_url": base_url, "host_kind": kind})
    )


def test_with_no_recorded_endpoint_nothing_is_local(tmp_path):
    assert recorded_endpoints(tmp_path) == []
    for model, e in [
        ("ollama/gemma", env()),
        ("ollama/gemma", env(OLLAMA_API_BASE="http://127.0.0.1:11434")),
        ("openai/qwen", env(OPENAI_API_BASE="http://localhost:8080/v1")),
    ]:
        assert not model_is_local(model, env=e, data_dir=tmp_path)


def test_the_recorded_endpoint_is_local(tmp_path):
    tier1(tmp_path, "http://localhost:11434")
    assert model_is_local("ollama/gemma", env=env(), data_dir=tmp_path)
    assert model_is_local(
        "ollama/gemma", env=env(OLLAMA_API_BASE="http://localhost:11434/"), data_dir=tmp_path
    )
    tier1(tmp_path, "http://localhost:8080/v1", kind="openai", model="openai/qwen")
    assert model_is_local(
        "openai/qwen", base_url="http://localhost:8080/v1", env=env(), data_dir=tmp_path
    )


def test_the_recorded_model_host_is_local(tmp_path):
    save_config(
        Config(llm_base_url="http://lan-box:11434", llm_host_kind="ollama", llm_host_model="gemma"),
        tmp_path / "config.yaml",
    )
    assert recorded_endpoints(tmp_path) == ["http://lan-box:11434"]
    assert model_is_local(
        "ollama/gemma", env=env(OLLAMA_API_BASE="http://lan-box:11434"), data_dir=tmp_path
    )
    # A Messages-wire host is never recorded as local.
    save_config(
        Config(llm_base_url="http://lan-box:8090", llm_host_kind="anthropic"),
        tmp_path / "config.yaml",
    )
    assert recorded_endpoints(tmp_path) == []


def test_the_gateways_chat_url_is_remote(tmp_path):
    """Coppice points a pane's OPENAI_BASE_URL at the router, which serves
    OpenAI chat on loopback and forwards it upstream."""
    tier1(tmp_path, "http://localhost:11434")
    gateway = env(OPENAI_BASE_URL="http://127.0.0.1:8787/v1")
    assert not model_is_local("openai/gpt-x", env=gateway, data_dir=tmp_path)
    # Even recorded, the router's port never counts.
    tier1(tmp_path, "http://127.0.0.1:8787/v1", kind="openai", model="openai/gpt-x")
    assert recorded_endpoints(tmp_path) == []
    assert not model_is_local("openai/gpt-x", env=gateway, data_dir=tmp_path)


def test_an_unrecorded_loopback_port_is_remote(tmp_path):
    tier1(tmp_path, "http://localhost:11434")
    assert not model_is_local(
        "openai/qwen", env=env(OPENAI_API_BASE="http://localhost:8080/v1"), data_dir=tmp_path
    )
    assert not model_is_local(
        "ollama/gemma", env=env(OLLAMA_API_BASE="http://127.0.0.1:11434"), data_dir=tmp_path
    )


@pytest.mark.parametrize(
    "where",
    [
        "http://localhost:11435",  # another port
        "https://localhost:11434",  # another scheme
        "http://localhost:11434/other",  # another path
        "http://localhost.evil.com:11434",
        "http://user@localhost:11434",
    ],
)
def test_the_recorded_host_elsewhere_is_remote(tmp_path, where):
    tier1(tmp_path, "http://localhost:11434/v1")
    assert not model_is_local("ollama/gemma", env=env(OLLAMA_API_BASE=where), data_dir=tmp_path)


def test_a_path_prefix_matches_only_whole_segments(tmp_path):
    tier1(tmp_path, "http://localhost:8080/v1", kind="openai", model="openai/q")
    assert not model_is_local(
        "openai/q", env=env(OPENAI_API_BASE="http://localhost:8080/v1x"), data_dir=tmp_path
    )


def test_an_ollama_cloud_model_is_remote(tmp_path):
    """Ollama serves cloud models through the local daemon and runs them on
    ollama.com (ollama.com/blog/cloud-models: gpt-oss:120b-cloud)."""
    tier1(tmp_path, "http://localhost:11434")
    for name in ("gpt-oss:120b-cloud", "qwen3-coder:480b-cloud", "glm-4.6:cloud", "x:CLOUD"):
        assert is_cloud_model(name)
        assert not model_is_local("ollama/" + name, env=env(), data_dir=tmp_path)
    assert not is_cloud_model("gemma3:4b")
    assert not is_cloud_model("cloudy:7b")


def test_the_backend_and_wire_still_decide_first(tmp_path):
    tier1(tmp_path, "http://localhost:11434")
    assert not model_is_local(
        "ollama/gemma", env={"OPENDAISUGI_LLM_BACKEND": "claude-code"}, data_dir=tmp_path
    )
    assert not model_is_local("mystery-model", env=env(), data_dir=tmp_path)
    assert not model_is_local(
        "anthropic/claude-x",
        env=env(ANTHROPIC_API_KEY="k", ANTHROPIC_API_BASE="http://localhost:11434"),
        data_dir=tmp_path,
    )


@pytest.mark.parametrize("name", ["local_tier1.json", "config.yaml"])
def test_a_recorded_file_others_can_write_records_nothing(tmp_path, monkeypatch, name):
    """Security Low on the distill-pointers follow-up: a recorded file counts
    only when this user owns it and no group or other user can write it."""
    tier1(tmp_path, "http://localhost:11434")
    save_config(
        Config(llm_base_url="http://lan-box:11434", llm_host_kind="ollama"),
        tmp_path / "config.yaml",
    )
    want = {"local_tier1.json": "http://localhost:11434", "config.yaml": "http://lan-box:11434"}
    path = tmp_path / name
    for mode in (0o620, 0o602):
        path.chmod(mode)
        assert want[name] not in recorded_endpoints(tmp_path)
    path.chmod(0o644)
    assert want[name] in recorded_endpoints(tmp_path)
    real = os.getuid()
    monkeypatch.setattr("opendaisugi.model_locality.os.getuid", lambda: real + 1)
    assert recorded_endpoints(tmp_path) == []


def test_a_recorded_ollama_model_is_local_with_nothing_configured(tmp_path, monkeypatch):
    """The live box on 16 Nov: no backend set, no key, `claude` on PATH. The
    tend model ollama/phi4:14b at the recorded endpoint is served over HTTP,
    so it is local."""
    tier1(tmp_path, "http://localhost:11434/v1", model="phi4:14b")
    monkeypatch.delenv("OPENDAISUGI_LLM_BACKEND", raising=False)
    monkeypatch.delenv("ANTHROPIC_API_KEY", raising=False)
    monkeypatch.delenv("ANTHROPIC_AUTH_TOKEN", raising=False)
    monkeypatch.setattr(
        "shutil.which", lambda name: "/usr/bin/claude" if name == "claude" else None
    )
    assert model_is_local("ollama/phi4:14b", env={}, data_dir=tmp_path)
    # Named claude-code, the model goes through `claude -p`: remote.
    assert not model_is_local(
        "ollama/phi4:14b", env={"OPENDAISUGI_LLM_BACKEND": "claude-code"}, data_dir=tmp_path
    )
