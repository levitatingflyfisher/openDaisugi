"""Tests for lightweight Python reference modules: sprig_ref and coppice_ref."""

from __future__ import annotations

import json

import pytest

from opendaisugi.coppice_ref import (
    SRC_HEADLESS,
    SRC_MANIFEST,
    SRC_OPERATOR,
    SRC_PROCESS,
    SRC_WARDEN,
    STATE_BLOCKED,
    STATE_DONE,
    STATE_IDLE,
    STATE_UNKNOWN,
    STATE_WORKING,
    Ask,
    PaneStateEvent,
    PaneStateStore,
    effective_pane_state,
    format_pane_prefix,
    merge_pane_state,
    parse_or_unknown,
    split_pane_prefix,
)
from opendaisugi.models import Envelope, Permission
from opendaisugi.pando import MODE_CORPUS, PandoStore, set_store_mode, store_dir
from opendaisugi.sprig_ref import (
    CLARIFY_NUDGE,
    NO_STORE_NOTICE,
    SprigAgent,
    SprigMessage,
    ToolCall,
    ToolEnvelopeChecker,
    Usage,
    resolve_pando_store,
)


class _ScriptedModel:
    def __init__(self, replies: list[SprigMessage]):
        self._replies = list(replies)
        self.seen: list[list[SprigMessage]] = []

    def next(self, history):
        self.seen.append(list(history))
        return self._replies.pop(0)


# ---------------------------------------------------------------------------
# sprig_ref tests
# ---------------------------------------------------------------------------


def test_sprig_pando_store_none_overrides_env_and_creates_zero_files(tmp_path):
    store, notice = resolve_pando_store(
        cli_store="none",
        profile_store="work",
        env={"SPRIG_PANDO_STORE": "home"},
    )
    assert store is None
    assert notice == NO_STORE_NOTICE

    model = _ScriptedModel([SprigMessage(role="assistant", text="done")])
    agent = SprigAgent(
        model,
        data_dir=tmp_path,
        pando_store="none",
        profile_pando_store="work",
        env={"SPRIG_PANDO_STORE": "work"},
    )
    res = agent.run("say hello")
    assert res.answer == "done"
    assert res.pando_logged is False
    assert not (tmp_path / "pando").exists()
    assert not any(k.startswith("mcp__pando__") for k in agent.tools)


def test_sprig_tool_envelope_check_and_self_summary_hook(tmp_path):
    env = Envelope(
        id="env-sprig",
        task="safe shell",
        generated_by="test",
        permissions=Permission(shell=True, shell_allowlist=["echo"]),
    )
    model = _ScriptedModel(
        [
            SprigMessage(
                role="assistant",
                calls=[ToolCall(name="bash", input={"cmd": "rm -rf /"})],
                usage=Usage(fresh=10, out=5),
            ),
            SprigMessage(
                role="assistant",
                calls=[ToolCall(name="bash", input={"cmd": "echo hi"})],
                usage=Usage(fresh=20, out=5),
            ),
            SprigMessage(
                role="assistant",
                text="All done.\n<pando-line>Ran echo hi after rm refusal</pando-line>",
                usage=Usage(fresh=15, out=10),
            ),
        ]
    )
    ran: list[str] = []
    agent = SprigAgent(
        model,
        tools={"bash": lambda inp: ran.append(inp["cmd"]) or "hi"},
        checker=ToolEnvelopeChecker(env),
        data_dir=tmp_path,
        pando_store="work",
    )
    res = agent.run("run command")
    assert ran == ["echo hi"]
    assert "blocked" in res.states
    assert res.states[-1] == "done"
    assert res.tokens_used == 65
    assert res.summary_line == "Ran echo hi after rm refusal"
    assert res.pando_logged is True
    assert any("REFUSED by the warden:" in m.text for m in res.history if m.role == "tool")

    s = PandoStore.open(store_dir(tmp_path, "work"))
    assert s.count == 2
    assert s.message(1).line == "Ran echo hi after rm refusal"


def test_sprig_corpus_store_stays_read_only_and_clarify_nudge(tmp_path):
    d = store_dir(tmp_path, "books")
    set_store_mode(d, MODE_CORPUS)

    model = _ScriptedModel(
        [
            SprigMessage(role="assistant", text="```sprig-tool\nbroken"),
            SprigMessage(role="assistant", text="Recovered final answer."),
        ]
    )
    agent = SprigAgent(model, data_dir=tmp_path, pando_store="books")
    res = agent.run("summarize")
    assert res.answer == "Recovered final answer."
    assert res.pando_logged is False
    assert any(m.text == CLARIFY_NUDGE for m in res.history)


def test_sprig_rejects_negative_tokens_and_enforces_token_cap():
    bad_model = _ScriptedModel([SprigMessage(role="assistant", text="ok", usage=Usage(fresh=-1))])
    with pytest.raises(ValueError, match="negative token count"):
        SprigAgent(bad_model).run("hi")

    cap_model = _ScriptedModel(
        [
            SprigMessage(role="assistant", calls=[ToolCall(name="noop")], usage=Usage(fresh=100)),
            SprigMessage(role="assistant", text="never reached"),
        ]
    )
    agent = SprigAgent(
        cap_model,
        tools={"noop": lambda _i: "ok"},
        warden_enabled=False,
        max_tokens=50,
    )
    with pytest.raises(RuntimeError, match="used 100 tokens of the 50 allowed"):
        agent.run("hi")


# ---------------------------------------------------------------------------
# coppice_ref tests
# ---------------------------------------------------------------------------


def test_coppice_provenance_law_unknown_when_source_missing_or_corrupt():
    store = PaneStateStore()
    # Unreported pane MUST resolve to "unknown", never "idle".
    assert store.resolve_state("w1:p1", now=100.0) == STATE_UNKNOWN

    # Corrupt / out-of-enum JSON parses fail-closed into "unknown".
    ev = parse_or_unknown(
        '{"state":"napping","source":"ouija","ts":1}', session_id="s1", harness="claude"
    )
    assert ev.state == STATE_UNKNOWN
    assert ev.source == SRC_HEADLESS

    # Ineligible "done" from manifest/warden/operator is rejected by from_json
    for src in (SRC_MANIFEST, SRC_WARDEN, SRC_OPERATOR):
        raw = json.dumps(
            {
                "v": 1,
                "ts": 1.0,
                "session_id": "s1",
                "harness": "sprig",
                "state": STATE_DONE,
                "source": src,
            }
        )
        with pytest.raises(ValueError, match="done"):
            PaneStateEvent.from_json(raw)

    # And defense-in-depth in merge_pane_state downgrades ineligible done -> unknown!
    bad_done = PaneStateEvent("s1", "sprig", STATE_DONE, SRC_MANIFEST, ts=10.0)
    merged = merge_pane_state(None, 0.0, bad_done, now=10.0)
    assert merged.state == STATE_UNKNOWN


def test_coppice_done_is_terminal_and_absorbs_later_events():
    store = PaneStateStore()
    done_ev = PaneStateEvent("s1", "sprig", STATE_DONE, SRC_PROCESS, ts=100.0)
    store.apply("w1:p1", done_ev, now=100.0)
    assert store.resolve_state("w1:p1", now=100.0) == STATE_DONE

    # Even operator working later cannot revive a dead process.
    later = PaneStateEvent("s1", "sprig", STATE_WORKING, SRC_OPERATOR, ts=200.0)
    merged, changed = store.apply("w1:p1", later, now=200.0)
    assert merged.state == STATE_DONE
    assert changed is False


def test_coppice_hold_window_uses_server_receive_clock_not_skewed_ts():
    """Parity with Go TestTheHoldWindowIgnoresASkewedEventTimestamp."""
    cur = PaneStateEvent("s1", "claude", STATE_WORKING, SRC_WARDEN, ts=9_999_999_999.0)
    incoming = PaneStateEvent("s1", "claude", STATE_IDLE, SRC_MANIFEST, ts=103.0)
    # Received at server clock 100.0; at now=103.0 (> 2.0s elapsed), manifest applies!
    assert merge_pane_state(cur, 100.0, incoming, now=103.0) == incoming
    # Within 2.0s of server receive clock (101.5 - 100.0 < 2.0), manifest is held back.
    assert merge_pane_state(cur, 100.0, incoming, now=101.5) == cur


def test_coppice_warden_blocked_hold_and_effective_deadline_expiry():
    ask = Ask(id="a1", tool="Bash", summary="rm -rf build", deadline=110.0)
    blocked = PaneStateEvent("s1", "claude", STATE_BLOCKED, SRC_WARDEN, ts=100.0, ask=ask)
    op_working = PaneStateEvent("s1", "claude", STATE_WORKING, SRC_OPERATOR, ts=105.0)
    # Operator cannot clear warden hold before deadline.
    assert merge_pane_state(blocked, 100.0, op_working, now=105.0) == blocked
    # After deadline, hold releases.
    assert merge_pane_state(blocked, 100.0, op_working, now=111.0) == op_working
    # Read-time effective_pane_state expires blocked -> working.
    eff = effective_pane_state(blocked, now=111.0)
    assert eff is not None and eff.state == STATE_WORKING and eff.ask is None
    assert eff.detail == "ask deadline passed"


def test_coppice_pane_prefix_helpers():
    prefixed = format_pane_prefix("0123456789abcdef", "w1:p2", "/v1/messages")
    assert prefixed == "/pane/0123456789abcdef/w1:p2/v1/messages"
    assert split_pane_prefix(prefixed) == ("0123456789abcdef", "w1:p2", "/v1/messages")
    assert split_pane_prefix("/v1/messages") == ("", "", "/v1/messages")
