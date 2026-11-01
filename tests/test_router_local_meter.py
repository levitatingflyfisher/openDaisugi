"""The meter on real local traffic (the live run of 13 Nov 2026).

Two faults showed in the journal of pi -> router -> gpt-oss:20b behind a
loopback OpenAI-wire upstream:

1. Local turns were priced in dollars. A model with no price fell back to
   the $3/$15 guess, which is a cloud price. Behind a loopback upstream an
   unpriced model is one we run ourselves, so it prices at zero. A model the
   table does price keeps its price there (a local proxy to a provider still
   costs), and so does every turn behind a remote upstream. External mode
   keeps the fallback: its loopback upstream is Switchyard, which forwards
   to providers.
2. A streamed turn whose upstream ended without a usage chunk was logged as
   0 input and 0 output tokens. The journal now says the usage is unknown.
"""

from __future__ import annotations

import json

import httpx
import pytest

from opendaisugi.router_asgi import is_loopback_url, make_router_app
from opendaisugi.router_journal import RouterJournal
from opendaisugi.router_pipeline import Router

pytestmark = pytest.mark.asyncio

_USAGE_SSE = (
    b'data: {"choices":[{"delta":{"content":"done"},"index":0}]}\n\n'
    b'data: {"choices":[{"delta":{},"index":0,"finish_reason":"stop"}]}\n\n'
    b'data: {"choices":[],"usage":{"prompt_tokens":1122,"completion_tokens":339}}\n\n'
    b"data: [DONE]\n\n"
)

# What the live 0-token turn got: thinking deltas, then the stream ends with
# no finish_reason and no usage chunk (pi: "Stream ended without finish_reason").
_CUT_SSE = (
    b'data: {"choices":[{"delta":{"reasoning":"It seems the function call fails."},"index":0}]}\n\n'
)


def _chat(model: str, *, stream: bool = True) -> dict:
    return {
        "model": model,
        "messages": [{"role": "user", "content": "write fizz.py and run it"}],
        "stream": stream,
    }


async def _turn(tmp_path, *, base: str, sse: bytes, model: str = "gpt-oss:20b", router=None):
    journal = RouterJournal(path=tmp_path / "turns.jsonl")
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["url"] = str(request.url)
        return httpx.Response(200, headers={"content-type": "text/event-stream"}, content=sse)

    openai_router = router or Router(cheap_model="gpt-oss:20b")
    openai_router.journal = journal
    app = make_router_app(
        Router(),
        openai_router=openai_router,
        openai_upstream_base_url=base,
        client=httpx.AsyncClient(transport=httpx.MockTransport(handler)),
    )
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://gw"
    ) as client:
        await client.post("/v1/chat/completions", content=json.dumps(_chat(model)).encode())
    assert seen["url"].startswith(base)
    lines = (tmp_path / "turns.jsonl").read_text().splitlines()
    assert len(lines) == 1
    return json.loads(lines[0])


@pytest.mark.parametrize(
    "url",
    [
        "http://127.0.0.1:11435",
        "http://127.8.9.10:80/v1",
        "http://localhost:11434",
        "http://LocalHost",
        "http://[::1]:8080",
        "https://[::ffff:127.0.0.1]:1",
    ],
)
async def test_loopback_urls(url):
    assert is_loopback_url(url)


@pytest.mark.parametrize(
    "url",
    [
        "https://api.openai.com",
        "http://10.0.0.1:11434",
        "http://127.1:11434",
        "http://localhost.example.com",
        "http://[::2]:1",
        "not a url",
        "",
    ],
)
async def test_not_loopback_urls(url):
    assert not is_loopback_url(url)


async def test_an_unpriced_model_behind_a_loopback_upstream_costs_nothing(tmp_path):
    line = await _turn(tmp_path, base="http://127.0.0.1:11435", sse=_USAGE_SSE)
    assert line["model"] == "gpt-oss:20b"
    assert line["input_tokens"] == 1122
    assert line["actual_dollars"] == 0.0
    assert line["counterfactual_dollars"] == 0.0


async def test_an_unpriced_model_behind_a_remote_upstream_keeps_the_fallback(tmp_path):
    line = await _turn(tmp_path, base="https://openai-up.example", sse=_USAGE_SSE)
    assert line["actual_dollars"] == pytest.approx((1122 * 3.0 + 339 * 15.0) / 1e6)


async def test_a_priced_model_behind_a_loopback_upstream_keeps_its_price(tmp_path):
    router = Router(cheap_model="gpt-oss:20b", prices={"gpt-oss:20b": (1.0, 2.0)})
    line = await _turn(tmp_path, base="http://localhost:11435", sse=_USAGE_SSE, router=router)
    assert line["actual_dollars"] == pytest.approx((1122 * 1.0 + 339 * 2.0) / 1e6)


async def test_a_stream_with_no_usage_is_journaled_as_unknown(tmp_path):
    line = await _turn(tmp_path, base="http://127.0.0.1:11435", sse=_CUT_SSE)
    assert line["usage_unknown"] is True
    assert line["input_tokens"] == 0 and line["output_tokens"] == 0
    assert line["actual_dollars"] == 0.0


async def test_a_stream_with_usage_has_no_unknown_key(tmp_path):
    line = await _turn(tmp_path, base="http://127.0.0.1:11435", sse=_USAGE_SSE)
    assert "usage_unknown" not in line


async def test_the_unknown_flag_survives_a_journal_reload(tmp_path):
    await _turn(tmp_path, base="http://127.0.0.1:11435", sse=_CUT_SSE)
    rec = RouterJournal(path=tmp_path / "turns.jsonl").load()[0]
    assert rec.usage_unknown is True
