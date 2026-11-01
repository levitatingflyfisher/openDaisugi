"""Offline loopback tests for native Gemini :generateContent wire & router metering."""

from __future__ import annotations

import asyncio
import http.server
import json
import threading

import httpx
import pytest
from pydantic import BaseModel

from opendaisugi.llm_client import (
    ModelCallError,
    ModelClient,
    complete,
    qualify_model,
    read_reply,
    request_body,
    resolve_wire,
)
from opendaisugi.router_asgi import make_router_app
from opendaisugi.router_gemini import (
    GeminiUsageSniffer,
    extract_gemini_text,
    gemini_model_from_path,
    is_gemini_wire,
    normalize_gemini_usage,
    rewrite_gemini_model_path,
)
from opendaisugi.router_journal import RouterJournal
from opendaisugi.router_pipeline import Router


class _GeminiLoopback:
    def __init__(self, answers: list[tuple[int, str]]):
        self.answers = list(answers)
        self.requests: list[dict] = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def do_POST(self):  # noqa: N802
                n = int(self.headers.get("content-length", 0))
                body = self.rfile.read(n)
                outer.requests.append(
                    {
                        "path": self.path,
                        "headers": {k.lower(): v for k, v in self.headers.items()},
                        "body": body,
                    }
                )
                status, payload = outer.answers.pop(0)
                raw = payload.encode("utf-8")
                self.send_response(status)
                self.send_header("content-type", "application/json")
                self.send_header("content-length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def close(self) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()


def _gemini_resp(text: str, *, finish: str = "STOP", prompt_tok: int = 120, cand_tok: int = 30):
    return json.dumps(
        {
            "candidates": [
                {
                    "content": {"role": "model", "parts": [{"text": text}]},
                    "finishReason": finish,
                }
            ],
            "usageMetadata": {
                "promptTokenCount": prompt_tok,
                "candidatesTokenCount": cand_tok,
                "totalTokenCount": prompt_tok + cand_tok,
            },
            "modelVersion": "gemini-2.5-flash",
        }
    )


def test_resolve_wire_gemini_urls_and_headers():
    assert qualify_model("gemini", "gemini-2.5-flash") == "gemini/gemini-2.5-flash"
    assert qualify_model("gemini", "gemini/gemini-2.5-pro") == "gemini/gemini-2.5-pro"

    w = resolve_wire("gemini/gemini-2.5-flash", env={"GEMINI_API_KEY": "gk-secret"})
    assert w.kind == "gemini"
    assert w.model == "gemini-2.5-flash"
    assert (
        w.url
        == "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-flash:generateContent"
    )
    assert dict(w.headers)["x-goog-api-key"] == "gk-secret"

    w2 = resolve_wire("gemini/gemini-2.5-pro", base_url="http://127.0.0.1:9999/v1beta", env={})
    assert w2.url == "http://127.0.0.1:9999/v1beta/models/gemini-2.5-pro:generateContent"


def test_gemini_request_body_and_read_reply():
    w = resolve_wire("gemini/gemini-2.5-flash", env={})
    msgs = [
        {"role": "system", "content": "Be brief."},
        {"role": "user", "content": "Hi"},
        {"role": "assistant", "content": "Hello"},
        {"role": "user", "content": "Return JSON"},
    ]
    raw = request_body(w, msgs, max_tokens=256, temperature=0.2, json_object=True)
    body = json.loads(raw)
    assert body["systemInstruction"] == {"parts": [{"text": "Be brief."}]}
    assert body["contents"] == [
        {"role": "user", "parts": [{"text": "Hi"}]},
        {"role": "model", "parts": [{"text": "Hello"}]},
        {"role": "user", "parts": [{"text": "Return JSON"}]},
    ]
    assert body["generationConfig"] == {
        "maxOutputTokens": 256,
        "temperature": 0.2,
        "responseMimeType": "application/json",
    }

    r = read_reply(
        w, 200, _gemini_resp('{"ok":true}', finish="MAX_TOKENS", prompt_tok=10, cand_tok=5)
    )
    assert r.text == '{"ok":true}'
    assert r.cut is True
    assert r.stop == "MAX_TOKENS"
    assert (r.input_tokens, r.output_tokens, r.tokens) == (10, 5, 15)

    with pytest.raises(ModelCallError):
        read_reply(w, 200, '{"candidates": []}')


def test_gemini_loopback_complete_and_structured():
    class _Item(BaseModel):
        n: int

    srv = _GeminiLoopback([(200, _gemini_resp("pong")), (200, _gemini_resp('{"n": 7}'))])
    try:
        r = complete(
            "gemini/gemini-2.5-flash",
            [{"role": "user", "content": "ping"}],
            base_url=srv.url,
            api_key="gk-test",
            env={},
        )
        assert r.text == "pong"
        assert r.input_tokens == 120
        assert r.output_tokens == 30
        assert srv.requests[0]["path"] == "/v1beta/models/gemini-2.5-flash:generateContent"
        assert srv.requests[0]["headers"]["x-goog-api-key"] == "gk-test"

        client = ModelClient(env={"GEMINI_API_KEY": "gk-test"})
        item = asyncio.run(
            client.chat.completions.create(
                model="gemini/gemini-2.5-flash",
                messages=[{"role": "user", "content": "give n=7"}],
                response_model=_Item,
                base_url=srv.url,
                max_retries=0,
            )
        )
        assert item == _Item(n=7)
    finally:
        srv.close()


def test_router_gemini_helpers():
    assert is_gemini_wire("/v1beta/models/gemini-2.5-pro:generateContent")
    assert is_gemini_wire("/v1beta/models/gemini-2.5-flash:streamGenerateContent")
    assert not is_gemini_wire("/v1/messages")
    assert (
        gemini_model_from_path("/v1beta/models/gemini-2.5-pro:generateContent") == "gemini-2.5-pro"
    )
    assert (
        rewrite_gemini_model_path(
            "/v1beta/models/gemini-2.5-pro:generateContent", "gemini-2.5-flash"
        )
        == "/v1beta/models/gemini-2.5-flash:generateContent"
    )
    usage = normalize_gemini_usage(
        {
            "promptTokenCount": 1000,
            "candidatesTokenCount": 50,
            "cachedContentTokenCount": 400,
        }
    )
    assert usage == {
        "input_tokens": 600,
        "output_tokens": 50,
        "cache_read_input_tokens": 400,
        "cache_creation_input_tokens": 0,
    }
    assert extract_gemini_text(json.loads(_gemini_resp("hello"))) == "hello"

    sse = (
        b'data: {"candidates":[{"content":{"parts":[{"text":"Hel"}]}}]}\n\n'
        b'data: {"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],'
        b'"usageMetadata":{"promptTokenCount":200,"candidatesTokenCount":12,"cachedContentTokenCount":50},'
        b'"modelVersion":"gemini-2.5-flash"}\n\n'
    )
    sniffer = GeminiUsageSniffer()
    for i in range(0, len(sse), 13):
        sniffer.feed(sse[i : i + 13])
    assert sniffer.text == "Hello"
    assert sniffer.stop_reason == "end_turn"
    assert sniffer.usage == {
        "input_tokens": 150,
        "output_tokens": 12,
        "cache_read_input_tokens": 50,
        "cache_creation_input_tokens": 0,
    }


@pytest.mark.asyncio
async def test_router_asgi_meters_gemini_buffered_and_sse(tmp_path):
    journal = RouterJournal(path=tmp_path / "turns.jsonl")
    seen_paths: list[str] = []

    sse_payload = (
        b'data: {"candidates":[{"content":{"parts":[{"text":"Hi!"}]},"finishReason":"STOP"}],'
        b'"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":20,"cachedContentTokenCount":100}}\n\n'
    )

    def handler(request: httpx.Request) -> httpx.Response:
        seen_paths.append(request.url.path)
        if request.url.path.endswith(":streamGenerateContent"):
            return httpx.Response(
                200, headers={"content-type": "text/event-stream"}, content=sse_payload
            )
        return httpx.Response(200, content=_gemini_resp("ok", prompt_tok=300, cand_tok=15).encode())

    prices = {
        "gemini-2.5-pro": (1.25, 10.0),
        "gemini-2.5-flash": (0.15, 0.60),
    }
    gemini_router = Router(cheap_model="gemini-2.5-flash", journal=journal, prices=prices)
    app = make_router_app(
        Router(journal=journal),
        gemini_router=gemini_router,
        gemini_upstream_base_url="http://gemini-up",
        client=httpx.AsyncClient(transport=httpx.MockTransport(handler)),
    )

    body = {"contents": [{"role": "user", "parts": [{"text": "say hi please"}]}]}
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://gw") as cl:
        r1 = await cl.post(
            "/v1beta/models/gemini-2.5-pro:generateContent",
            content=json.dumps(body).encode(),
            headers={"content-type": "application/json"},
        )
        assert r1.status_code == 200
        r2 = await cl.post(
            "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
            content=json.dumps(body).encode(),
            headers={"content-type": "application/json"},
        )
        assert r2.status_code == 200

    # Easy prompt downgraded from gemini-2.5-pro -> gemini-2.5-flash in URL path!
    assert seen_paths == [
        "/v1beta/models/gemini-2.5-flash:generateContent",
        "/v1beta/models/gemini-2.5-flash:streamGenerateContent",
    ]
    records = journal.load()
    assert len(records) == 2
    assert records[0].downgraded is True
    assert records[0].model == "gemini-2.5-flash"
    assert records[0].input_tokens == 300
    assert records[0].output_tokens == 15
    assert records[1].input_tokens == 400  # 500 prompt - 100 cached
    assert records[1].cache_read_tokens == 100
    assert records[1].output_tokens == 20


@pytest.mark.asyncio
async def test_router_asgi_gemini_passthrough_meters_without_gemini_router(tmp_path):
    journal = RouterJournal(path=tmp_path / "turns.jsonl")
    seen_paths: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen_paths.append(request.url.path)
        return httpx.Response(
            200, content=_gemini_resp("done", prompt_tok=80, cand_tok=10).encode()
        )

    app = make_router_app(
        Router(journal=journal),
        upstream_base_url="http://single-up",
        client=httpx.AsyncClient(transport=httpx.MockTransport(handler)),
    )
    body = {"contents": [{"role": "user", "parts": [{"text": "say hi"}]}]}
    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://gw") as cl:
        resp = await cl.post(
            "/v1beta/models/gemini-2.5-flash:generateContent",
            content=json.dumps(body).encode(),
        )
        assert resp.status_code == 200

    assert seen_paths == ["/v1beta/models/gemini-2.5-flash:generateContent"]
    records = journal.load()
    assert len(records) == 1
    assert records[0].model == "gemini-2.5-flash"
    assert records[0].downgraded is False
    assert records[0].input_tokens == 80
    assert records[0].output_tokens == 10
