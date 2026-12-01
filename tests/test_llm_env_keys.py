"""A key from the environment goes to the host it was meant for, and no other.

The Go and Rust clients test the same table (ruling LLM-4).
"""

import pytest

from opendaisugi.auto_tend import TendModel, model_env
from opendaisugi.llm_client import ModelCallError, Wire, read_reply, resolve_wire

KEYS = {
    "OPENAI_API_KEY": "o-key",
    "ANTHROPIC_API_KEY": "a-key",
    "GEMINI_API_KEY": "g-key",
}
WIRES = {
    "openai": ("OPENAI", "api.openai.com", "authorization", "Bearer o-key"),
    "anthropic": ("ANTHROPIC", "api.anthropic.com", "x-api-key", "a-key"),
    "gemini": ("GEMINI", "generativelanguage.googleapis.com", "x-goog-api-key", "g-key"),
}


def swap(text: str, host: str) -> str:
    return text.replace("api.openai.com", host).replace("API.OpenAI.com", host.upper())


@pytest.mark.parametrize("wire", WIRES)
@pytest.mark.parametrize(
    "call_base,env_base,held",
    [
        ("", "", ""),
        ("https://api.openai.com/v1", "", ""),
        ("HTTPS://API.OpenAI.com:443", "", ""),
        ("https://gw.example/v1", "", "gw.example"),
        ("https://gw.example:8443/v1", "", "gw.example:8443"),
        ("https://gw.example/v1", "https://gw.example/v1", "gw.example"),
        ("http://127.0.0.1:8080/v1", "", "127.0.0.1:8080"),
        ("http://api.openai.com/v1", "", "api.openai.com"),
        ("https://api.openai.com:8443/v1", "", "api.openai.com:8443"),
        ("https://api.openai.com.evil.example/v1", "", "api.openai.com.evil.example"),
        ("https://evil-api.openai.com/v1", "", "evil-api.openai.com"),
        ("https://api.openai.com./v1", "", "api.openai.com."),
        ("https://api.openai.com@evil.example/v1", "", "that address"),
        ("https://api.openai.com\\@evil.example/v1", "", "that address"),
        (" https://api.openai.com/v1", "", "that address"),
        ("https://api.openai.com\n", "", "that address"),
        ("", "https://gw.example/v1", ""),
        ("", "http://localhost:8080/v1", ""),
        ("", "http://127.0.0.1:8080", ""),
        ("", "http://[::1]:8080/v1", ""),
        ("", "http://gw.example/v1", "gw.example"),
        ("", "http://localhost.evil.example/v1", "localhost.evil.example"),
        ("", "http://127.0.0.1.evil.example/v1", "127.0.0.1.evil.example"),
        ("", "https://me@gw.example/v1", "that address"),
        ("", "gw.example/v1", "that address"),
    ],
)
def test_where_an_environment_key_goes(wire, call_base, env_base, held):
    prefix, provider, header, value = WIRES[wire]
    call_base, env_base, held = (swap(t, provider) for t in (call_base, env_base, held))
    for name in (f"{prefix}_API_BASE", f"{prefix}_BASE_URL"):
        env = {**KEYS, name: env_base}
        said = f"{prefix}_API_KEY is not sent to {held}: set key_env or api_key for that host"
        if held and wire == "anthropic":
            with pytest.raises(ModelCallError) as exc:
                resolve_wire("anthropic/m", base_url=call_base, env=env)
            assert str(exc.value) == said
        else:
            w = resolve_wire(f"{wire}/m", base_url=call_base, env=env)
            assert dict(w.headers).get(header) == (None if held else value)
            assert w.held == (said if held else "")
            assert not any(k in v for _, v in w.headers for k in KEYS.values() if k not in value)
        # A key named for the call goes wherever the call goes.
        w = resolve_wire(f"{wire}/m", base_url=call_base, api_key="named", env=env)
        assert "named" in dict(w.headers)[header] and w.held == ""


def test_the_auth_token_follows_the_same_rule():
    env = {"ANTHROPIC_AUTH_TOKEN": "t"}
    with pytest.raises(ModelCallError, match="^ANTHROPIC_AUTH_TOKEN is not sent to gw.example: "):
        resolve_wire("claude-x", base_url="https://gw.example", env=env)
    w = resolve_wire("claude-x", env={**env, "ANTHROPIC_BASE_URL": "https://gw.example"})
    assert dict(w.headers)["authorization"] == "Bearer t"


def test_a_key_never_follows_another_providers_address():
    env = {**KEYS, "ANTHROPIC_BASE_URL": "https://gw.example"}
    w = resolve_wire("openai/m", env=env)
    assert w.url == "https://api.openai.com/v1/chat/completions"
    w = resolve_wire("anthropic/m", env=env)
    assert w.url.startswith("https://gw.example/") and "o-key" not in str(w.headers)


def test_a_refused_call_says_which_key_was_held_back():
    w = resolve_wire("openai/m", base_url="https://gw.example/v1", env=KEYS)
    for status in (401, 403):
        with pytest.raises(ModelCallError) as exc:
            read_reply(w, status, "no")
        assert str(exc.value) == (
            f"the model server answered HTTP {status} (OPENAI_API_KEY is not sent to gw.example: "
            "set key_env or api_key for that host): no"
        )
    with pytest.raises(ModelCallError, match="^the model server answered HTTP 500: no$"):
        read_reply(w, 500, "no")
    with pytest.raises(ModelCallError, match="^the model server answered HTTP 401: no$"):
        read_reply(Wire("chat", "m", "https://gw.example", ()), 401, "no")


def test_auto_tend_does_not_pass_the_configs_address_off_as_the_environments():
    env = {**KEYS, **model_env(TendModel("openai/m", "https://box.example/v1", True, "llm host"))}
    w = resolve_wire("openai/m", env=env)
    assert w.url.startswith("https://box.example/") and "authorization" not in dict(w.headers)
    said = "OPENAI_API_KEY is not sent to box.example: set key_env or api_key for that host"
    with pytest.raises(ModelCallError, match=said):
        read_reply(w, 401, "no")
    # With no key to hold back, a refusal names none.
    del env["OPENAI_API_KEY"]
    assert resolve_wire("openai/m", env=env).held == ""
