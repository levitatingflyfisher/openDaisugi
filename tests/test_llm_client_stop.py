"""A reply carries the stop reason the server gave, so a caller can tell a
line from an empty reply and from one cut at the token limit."""

from opendaisugi import llm_client


def _wire(kind="chat"):
    return llm_client.Wire(kind=kind, model="m", url="http://x/v1", headers=())


def test_the_chat_wire_reads_finish_reason():
    body = '{"choices":[{"message":{"content":"a line"},"finish_reason":"stop"}]}'
    r = llm_client.read_reply(_wire(), 200, body)
    assert (r.text, r.cut, r.stop) == ("a line", False, "stop")
    r = llm_client.read_reply(_wire(), 200, body.replace('"stop"', '"length"'))
    assert (r.cut, r.stop) == (True, "length")


def test_ollama_is_read_on_its_openai_route_so_finish_reason_holds():
    # daisugi posts an ollama/<m> model to /v1/chat/completions, whose reply
    # names finish_reason; the native done_reason never reaches read_reply.
    w = llm_client.resolve_wire("ollama/g", base_url="http://127.0.0.1:11434", env={})
    assert w.url.endswith("/v1/chat/completions")
    body = '{"choices":[{"message":{"content":""},"finish_reason":"length"}]}'
    assert llm_client.read_reply(w, 200, body).stop == "length"


def test_the_messages_wire_reads_stop_reason():
    body = '{"content":[{"type":"text","text":"x"}],"stop_reason":"max_tokens"}'
    r = llm_client.read_reply(_wire("messages"), 200, body)
    assert (r.cut, r.stop) == (True, "max_tokens")


def test_no_reason_or_a_reason_that_is_not_text_is_empty():
    r = llm_client.read_reply(_wire(), 200, '{"choices":[{"message":{"content":"x"}}]}')
    assert r.stop == ""
    r = llm_client.read_reply(
        _wire(), 200, '{"choices":[{"message":{"content":"x"},"finish_reason":3}]}'
    )
    assert r.stop == ""
