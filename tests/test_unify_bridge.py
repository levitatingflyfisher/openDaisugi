"""Exhaustive unit and integration tests for ``opendaisugi.unify_bridge``.

Covers all four architectural pillars + frozen v1 wire contract compliance:
1. Taelin-inspired hash-consed PandoR2 memory (``TaelinPandoStore``)
2. Willow multiplayer room CRDT sync (``WillowRoomSync``)
3. Daisugi smart router + tiny roofline trace compiler (``UnifiedRouter``, ``TraceRooflineCompiler``)
4. Priority triage & phone read-aloud digest (``PriorityInbox``)
5. Unified ``CanopyBridge`` end-to-end flows and contract schemas
"""

from __future__ import annotations

import itertools
import json
import os
import stat
import subprocess
import sys
from pathlib import Path

import pytest

from opendaisugi.unify_bridge import (
    CONTEXT_CEILING_ANTHROPIC,
    CONTEXT_CEILING_DEFAULT,
    CONTEXT_CEILING_GEMINI,
    CONTEXT_CEILING_LOCAL,
    DAG_SCHEMA_VERSION,
    DEFAULT_FLASH_MODEL,
    DEFAULT_LOCAL_MODEL,
    DEFAULT_NEON_MODEL,
    Attachment,
    BudgetExceededError,
    CanopyBridge,
    ClockSkewError,
    PandoBinaryBridge,
    PandoEntry,
    PathValidationError,
    PathwayCompilationError,
    PriorityInbox,
    SprigTrace,
    StreamItem,
    TaelinPandoStore,
    TraceRooflineCompiler,
    UnifiedRouter,
    UnifyBridgeError,
    WardenProof,
    WillowRoomSync,
    classify_priority,
    compute_willow_bft_event_id,
    context_ceiling_for_wire,
    kv_prefix_overlap,
    make_spoken_brief,
    normalize_willow_path,
    verify_pathway_z3,
)

# ---------------------------------------------------------------------------
# 1. Taelin-Inspired Hash-Consed PandoR2 Memory Tests
# ---------------------------------------------------------------------------


class TestTaelinPandoStore:
    def test_path_validation_enforces_willow_bounds(self) -> None:
        assert normalize_willow_path("/") == ()
        assert normalize_willow_path("/workspace/openDaisugi/router") == (
            "workspace",
            "openDaisugi",
            "router",
        )
        for bad in (
            "workspace/no-leading-slash",
            "/workspace/../escape",
            "/workspace/./dot",
            "/workspace//empty",
            "/bad\x00null",
            "/" + "a" * 129,
            "/" + "/".join(["x"] * 33),
        ):
            with pytest.raises(PathValidationError):
                normalize_willow_path(bad)

    def test_hash_consing_and_o1_fork_structural_sharing(self) -> None:
        store = TaelinPandoStore("work", max_future_skew_us=None)
        for i in range(10):
            store.put(
                f"/workspace/repo_{i // 2}/topic_{i}",
                f"knowledge block {i}",
                timestamp_us=1_000 + i,
            )

        pool_before_fork = store.node_pool_size()
        root_before = store.root_hash("root")

        # O(1) fork & snapshot allocate zero new nodes.
        fork_root = store.fork("root", "experiment")
        snap_root = store.snapshot("root", name="v1")
        assert fork_root == root_before == snap_root
        assert store.node_pool_size() == pool_before_fork

        # Mutate a single leaf on "experiment" -> siblings remain structurally shared.
        store.put(
            "/workspace/repo_0/topic_0",
            "updated knowledge block 0",
            branch="experiment",
            timestamp_us=2_000,
        )
        assert store.root_hash("root") == root_before
        assert store.root_hash("experiment") != root_before

        stats = store.structural_sharing_stats("root", "experiment")
        assert stats["shared_nodes"] >= 10
        assert stats["sharing_ratio"] > 0.55

        # Diff pinpoints only the mutated path (skipping shared subtrees in O(1)).
        d = store.diff("root", "experiment")
        assert d == {
            "added": [],
            "removed": [],
            "changed": ["/workspace/repo_0/topic_0"],
        }

        # Restoring snapshot is O(1) and recovers exact root hash.
        store.restore_snapshot("v1", "experiment")
        assert store.root_hash("experiment") == root_before

    def test_identical_subtrees_built_independently_share_exact_hash(self) -> None:
        s1 = TaelinPandoStore("a", max_future_skew_us=None)
        s2 = TaelinPandoStore("b", max_future_skew_us=None)

        for path, payload, ts in (
            ("/workspace/openDaisugi/arch", "unified loop", 100),
            ("/workspace/openDaisugi/router", "flash and neon", 200),
        ):
            s1.put(path, payload, timestamp_us=ts)
        # Insert in reverse order into s2 -> hash-consed root must still be identical!
        for path, payload, ts in (
            ("/workspace/openDaisugi/router", "flash and neon", 200),
            ("/workspace/openDaisugi/arch", "unified loop", 100),
        ):
            s2.put(path, payload, timestamp_us=ts)

        assert s1.root_hash() == s2.root_hash()

    def test_willow_lww_tie_break_and_subspace_prefix_pruning(self) -> None:
        store = TaelinPandoStore("work", max_future_skew_us=None)
        # Same timestamp tie-break uses payload_digest (deterministic total order).
        e1 = PandoEntry.create("/workspace/r/k", "alpha", subspace="owner", timestamp_us=500)
        e2 = PandoEntry.create("/workspace/r/k", "beta", subspace="owner", timestamp_us=500)
        expected_winner = e1 if e1.is_newer_than(e2) else e2

        s_ab = TaelinPandoStore("ab", max_future_skew_us=None)
        s_ab.put_entry(e1)
        s_ab.put_entry(e2)
        s_ba = TaelinPandoStore("ba", max_future_skew_us=None)
        s_ba.put_entry(e2)
        s_ba.put_entry(e1)
        assert s_ab.root_hash() == s_ba.root_hash()
        got = s_ab.get("/workspace/r/k", subspace="owner")
        assert got is not None and got.entry_hash == expected_winner.entry_hash

        # Prefix pruning inside subspace "owner" must NOT touch subspace "peer:alice".
        store.put("/workspace/repo/a", "old owner leaf", subspace="owner", timestamp_us=100)
        store.put("/workspace/repo/b/deep", "newer owner leaf", subspace="owner", timestamp_us=300)
        store.put("/workspace/repo/a", "alice leaf", subspace="peer:alice", timestamp_us=50)

        # Write at prefix /workspace/repo at ts=200 in subspace "owner":
        # - prunes /workspace/repo/a (ts=100 < 200) in "owner"
        # - keeps /workspace/repo/b/deep (ts=300 > 200) in "owner"
        # - keeps /workspace/repo/a (ts=50) in "peer:alice"
        store.put("/workspace/repo", "prefix summary", subspace="owner", timestamp_us=200)

        assert store.get("/workspace/repo/a", subspace="owner") is None
        assert store.get("/workspace/repo/b/deep", subspace="owner") is not None
        assert store.get("/workspace/repo", subspace="owner") is not None
        alice = store.get("/workspace/repo/a", subspace="peer:alice")
        assert alice is not None and alice.payload == "alice leaf"

        # Explicit prefix pruning tombstone deletes everything older in subspace.
        store.prune_prefix("/workspace/repo", subspace="owner", timestamp_us=400)
        assert store.get("/workspace/repo", subspace="owner") is None
        assert store.get("/workspace/repo/b/deep", subspace="owner") is None
        assert store.get("/workspace/repo/a", subspace="peer:alice") is not None

    def test_willow_permutation_invariance_and_crdt_laws(self) -> None:
        entries = [
            PandoEntry.create("/workspace/r/topic", "old", subspace="owner", timestamp_us=100),
            PandoEntry.create("/workspace/r", "prefix", subspace="owner", timestamp_us=200),
            PandoEntry.create(
                "/workspace/r/topic/sub", "newest", subspace="owner", timestamp_us=300
            ),
            PandoEntry.create(
                "/workspace/r/topic", "peer-note", subspace="peer:bob", timestamp_us=150
            ),
        ]

        # Every insertion permutation converges to the exact same root hash.
        roots = set()
        for perm in itertools.permutations(entries):
            st = TaelinPandoStore("perm", max_future_skew_us=None)
            for ent in perm:
                st.put_entry(ent)
            roots.add(st.root_hash())
        assert len(roots) == 1

        # Commutativity, associativity, idempotence across 3 peer stores.
        a = TaelinPandoStore("a", max_future_skew_us=None)
        b = TaelinPandoStore("b", max_future_skew_us=None)
        c = TaelinPandoStore("c", max_future_skew_us=None)
        a.put_entry(entries[0])
        a.put_entry(entries[3])
        b.put_entry(entries[1])
        c.put_entry(entries[2])

        ab = TaelinPandoStore("ab", max_future_skew_us=None)
        ab.merge_store(a)
        ab.merge_store(b)
        ba = TaelinPandoStore("ba", max_future_skew_us=None)
        ba.merge_store(b)
        ba.merge_store(a)
        assert ab.root_hash() == ba.root_hash()  # Commutative

        abc_left = TaelinPandoStore("l", max_future_skew_us=None)
        abc_left.merge_store(ab)
        abc_left.merge_store(c)
        bc = TaelinPandoStore("bc", max_future_skew_us=None)
        bc.merge_store(b)
        bc.merge_store(c)
        abc_right = TaelinPandoStore("r", max_future_skew_us=None)
        abc_right.merge_store(a)
        abc_right.merge_store(bc)
        assert abc_left.root_hash() == abc_right.root_hash()  # Associative

        before_idem = abc_left.root_hash()
        abc_left.merge_store(abc_left)
        assert abc_left.root_hash() == before_idem  # Idempotent

    def test_clock_skew_safeguard_rejects_far_future_entry(self) -> None:
        store = TaelinPandoStore("work", max_future_skew_us=600_000_000)
        base_now = 1_700_000_000_000_000
        store.put(
            "/workspace/repo/ok",
            "within drift",
            timestamp_us=base_now + 60_000_000,
            reference_now_us=base_now,
        )
        with pytest.raises(ClockSkewError):
            store.put(
                "/workspace/repo/rogue",
                "far future rogue write",
                timestamp_us=base_now + 900_000_000,
                reference_now_us=base_now,
            )

    def test_slice_for_budget_preserves_kv_cache_prefix_across_turns(self) -> None:
        store = TaelinPandoStore("work", max_future_skew_us=None)
        # Seed large stable pinned workspace context (prefix tier).
        for idx in range(6):
            store.put(
                f"/workspace/openDaisugi/pinned/spec_{idx}",
                f"Invariant {idx}: " + ("deterministic verification rule " * 25),
                timestamp_us=1_000 + idx,
                pinned=True,
            )

        slice_t0 = store.slice_for_budget(
            max_tokens=2000,
            prefix_paths=("/workspace/openDaisugi/pinned",),
            query="router",
        )
        assert slice_t0.total_tokens <= 2000
        assert slice_t0.prefix_tokens > 0
        initial_prefix_hash = slice_t0.prefix_hash
        prev_text = slice_t0.rendered_text

        # Append 5 new conversation turns — stable prefix hash MUST remain 100% locked!
        overlaps: list[float] = []
        for turn in range(1, 6):
            store.put(
                f"/workspace/openDaisugi/turns/turn_{turn}",
                f"Turn {turn} discussion about router latency and KV cache.",
                timestamp_us=10_000 + turn,
            )
            sl = store.slice_for_budget(
                max_tokens=2000,
                prefix_paths=("/workspace/openDaisugi/pinned",),
                query="router",
                prev_prefix_text=prev_text,
            )
            assert sl.total_tokens <= 2000
            assert sl.prefix_hash == initial_prefix_hash
            assert sl.rendered_text.startswith(slice_t0.rendered_prefix)
            overlaps.append(kv_prefix_overlap(prev_text, sl.rendered_text))
            prev_text = sl.rendered_text

        # Every single turn reuses >85% of the prompt prefix!
        assert all(ov >= 0.85 for ov in overlaps)

    def test_slice_for_budget_summarizes_when_tight_and_persists_roundtrip(
        self, tmp_path: Path
    ) -> None:
        store = TaelinPandoStore("work", max_future_skew_us=None)
        store.put(
            "/workspace/openDaisugi/huge",
            "x " * 1200,
            summary="Concise one-line architectural summary",
            timestamp_us=500,
        )
        sl = store.slice_for_budget(max_tokens=120)
        assert sl.total_tokens <= 120
        assert sl.summarized_count == 1
        assert "Concise one-line architectural summary" in sl.rendered_text

        saved = store.save(tmp_path / "pando.json")
        reloaded = TaelinPandoStore.load(saved)
        assert reloaded.root_hash() == store.root_hash()


# ---------------------------------------------------------------------------
# 2. Willow Multiplayer Room Engine Tests
# ---------------------------------------------------------------------------


class TestWillowRoomSync:
    def test_singleplayer_and_multiplayer_share_identical_path_schema(self) -> None:
        solo = WillowRoomSync(peer_id="desktop", max_future_skew_us=None)
        e1 = solo.append(
            room="#main", author="operator", body="Run status check", timestamp_us=1_000
        )
        assert e1.path == "/rooms/main/messages/1000-operator"
        assert solo.rooms_summary() == [
            {"id": "#main", "unread": 1, "peers": 1, "kind": "singleplayer"}
        ]

        # Adding a remote peer upgrades the exact same room seamlessly to multiplayer.
        solo.append(
            room="#main",
            author="peer:alice",
            subspace="phone:peer:alice",
            body="Looks good from mobile!",
            timestamp_us=2_000,
        )
        summary = solo.rooms_summary()
        assert summary == [{"id": "#main", "unread": 2, "peers": 2, "kind": "multiplayer"}]

    def test_three_peer_crdt_laws_and_out_of_order_convergence(self) -> None:
        phone = WillowRoomSync(peer_id="phone", max_future_skew_us=None)
        desktop = WillowRoomSync(peer_id="desktop", max_future_skew_us=None)
        browser = WillowRoomSync(peer_id="browser", max_future_skew_us=None)

        phone.append(
            room="#family", author="peer:phone", body="On my way home", timestamp_us=10_000
        )
        phone.append(room="#main", author="peer:phone", body="Approve build?", timestamp_us=10_500)
        desktop.append(room="#main", author="sprig", body="Tests passed 100%", timestamp_us=10_200)
        desktop.append(
            room="#swarm", author="swarm:bridge", body="[done] merged", timestamp_us=10_600
        )
        browser.append(room="#main", author="operator", body="Shipped preview", timestamp_us=10_400)

        # Order 1: ((phone + desktop) + browser)
        p1 = WillowRoomSync("p1", max_future_skew_us=None)
        p1.merge(phone)
        p1.merge(desktop)
        p1.merge(browser)

        # Order 2: ((browser + phone) + desktop) + duplicate re-merges
        p2 = WillowRoomSync("p2", max_future_skew_us=None)
        p2.merge(browser)
        p2.merge(phone)
        p2.merge(desktop)
        p2.merge(phone)  # Idempotence check
        p2.merge(p2)

        assert p1.state_digest() == p2.state_digest()
        items_1 = p1.list_stream_items(room="#main")
        items_2 = p2.list_stream_items(room="#main")
        assert [i.id for i in items_1] == [i.id for i in items_2]
        assert [i.body for i in items_1] == [
            "Tests passed 100%",
            "Shipped preview",
            "Approve build?",
        ]

    def test_room_prefix_pruning_and_delta_persistence(self, tmp_path: Path) -> None:
        sync = WillowRoomSync(peer_id="desktop", max_future_skew_us=None)
        e_old = sync.append(
            room="#main",
            author="operator",
            subspace="desktop:operator",
            body="draft secret",
            timestamp_us=1_000,
        )
        sync.append(
            room="#main",
            author="peer:bob",
            subspace="phone:bob",
            body="bob message stays",
            timestamp_us=1_500,
        )
        # Prune operator's subspace messages under /rooms/main/messages at ts=2_000.
        sync.prune_prefix(
            room="#main",
            prefix_path="/rooms/main/messages",
            subspace="desktop:operator",
            timestamp_us=2_000,
        )
        live = sync.export_entries(room="#main")
        assert len(live) == 1
        assert live[0].author == "peer:bob"
        assert all(e.event_id != e_old.event_id for e in live)

        # Save & reload preserves exact CRDT state digest (including tombstone).
        saved = sync.save(tmp_path / "willow.json")
        reloaded = WillowRoomSync.load(saved)
        assert reloaded.state_digest() == sync.state_digest()

        # Re-ingesting the old pruned message is rejected by the persisted tombstone!
        accepted = reloaded.ingest([e_old])
        assert accepted == 0


# ---------------------------------------------------------------------------
# 3. Daisugi Smart Router + Tiny Roofline Trace Compiler Tests
# ---------------------------------------------------------------------------


class TestRouterAndTraceCompiler:
    def test_four_tier_ladder_and_thinking_levels(self) -> None:
        compiler = TraceRooflineCompiler(min_verified_runs=2)
        router = UnifiedRouter(compiler=compiler)

        # Tier 1: Local tiny model for trivial turns.
        r_local = router.route("ping status")
        assert r_local.tier == "local"
        assert r_local.model == DEFAULT_LOCAL_MODEL
        assert r_local.thinking_level == "low"
        assert r_local.est_cost_usd == 0.0

        # Tier 2: gemini-4-flash for moderate turns.
        r_flash = router.route("Write a short helper function to parse CSV rows and sort by date")
        assert r_flash.tier == "flash"
        assert r_flash.model == DEFAULT_FLASH_MODEL
        assert r_flash.thinking_level in ("low", "medium")

        # Tier 3: gemini-4-neon for complex architecture/proof/multimodal turns.
        r_neon = router.route(
            "Design the distributed CRDT consensus protocol and formal Z3 security proof "
            "with deadlock analysis and benchmark architecture for our compiler migration",
            tool_count=4,
        )
        assert r_neon.tier == "neon"
        assert r_neon.model == DEFAULT_NEON_MODEL
        assert r_neon.thinking_level in ("high", "xhigh")

        # Tier 0: Compile a repeated verified trace -> 0-token dag.v1 pathway wins!
        for i in range(2):
            compiler.record_trace(
                SprigTrace(
                    trace_id=f"tr_{i}",
                    intent="repo health check",
                    prompt="repo health check openDaisugi",
                    tool_calls=({"tool": "git", "op": "git status --short {{repo}}"},),
                    final_answer="Repo {{repo}} is clean on master.",
                    warden_verdict="allow",
                    verified=True,
                    tier="flash",
                    model=DEFAULT_FLASH_MODEL,
                    input_tokens=400,
                    output_tokens=60,
                    cached_tokens=300,
                    latency_ms=140.0,
                    params={"repo": "openDaisugi"},
                )
            )

        r_pw = router.route("repo health check")
        assert r_pw.tier == "pathway"
        assert r_pw.pathway_id is not None
        assert r_pw.est_input_tokens == 0
        assert r_pw.est_cost_usd == 0.0
        assert r_pw.thinking_level == "none"

        exec_out = compiler.execute_pathway(r_pw.pathway_id, params={"repo": "canopy"})
        assert exec_out["schema_version"] == DAG_SCHEMA_VERSION
        assert exec_out["tokens"] == 0
        assert exec_out["cost_usd"] == 0.0
        assert exec_out["answer"] == "Repo canopy is clean on master."

        with pytest.raises(PathwayCompilationError):
            compiler.execute_pathway(r_pw.pathway_id, params={})

    def test_kv_cache_stickiness_wire_aware_1m_ceiling_and_hard_budgets(self) -> None:
        # Wire/model-aware native ceilings (#325): 1M for Gemini Neon, 180k for Anthropic, 32k local.
        assert CONTEXT_CEILING_DEFAULT == 1_000_000
        assert context_ceiling_for_wire("gemini", "gemini-4-neon") == CONTEXT_CEILING_GEMINI
        assert context_ceiling_for_wire("anthropic", "claude-sonnet-4") == CONTEXT_CEILING_ANTHROPIC
        assert context_ceiling_for_wire("local", DEFAULT_LOCAL_MODEL) == CONTEXT_CEILING_LOCAL

        router = UnifiedRouter(wire="gemini", allow_local=False)
        assert router.context_ceiling == 1_000_000

        # KV-cache stickiness keeps warm neon tier when prefix >= 4096 tokens.
        r_sticky = router.route(
            "Summarize the diff in two bullets",
            cache_sticky_tier="neon",
            sticky_prefix_tokens=8_192,
            max_cost_usd=1.0,
        )
        assert r_sticky.tier == "neon"
        assert r_sticky.cache_sticky is True

        # Gemini-4-Neon is NEVER artificially capped at 150k!
        r_mid = router.route("Continue long context analysis", context_tokens=500_000)
        assert r_mid.needs_pando_handoff is False
        assert r_mid.soft_compact_advised is False

        # Exceeding native 1M ceiling flags Pando handoff cleanly.
        r_over_1m = router.route("Continue huge analysis", context_tokens=1_050_000)
        assert r_over_1m.needs_pando_handoff is True

        # Optional --soft-compact-tokens advises compaction without enforcing hard handoff.
        soft_router = UnifiedRouter(wire="gemini", soft_compact_tokens=250_000)
        r_soft = soft_router.route("Continue analysis", context_tokens=300_000)
        assert r_soft.needs_pando_handoff is False
        assert r_soft.soft_compact_advised is True

        # Hard budget ceiling downgrades neon -> flash, and fails closed if even flash exceeds budget.
        capped_router = UnifiedRouter(
            wire="gemini",
            session_max_cost_usd=0.0005,
            allow_local=False,
        )
        r_cap = capped_router.route(
            "Formal Z3 security proof and architecture audit",
            context_tokens=100,
            expected_output_tokens=200,
            max_cost_usd=0.0003,
        )
        assert r_cap.tier == "flash"
        assert r_cap.est_cost_usd <= 0.0003

        with pytest.raises(BudgetExceededError):
            capped_router.route(
                "Formal Z3 security proof and architecture audit",
                context_tokens=20_000,
                expected_output_tokens=5_000,
                max_cost_usd=0.00001,
            )

    def test_compiler_rejects_unverified_or_denied_and_exports_roofline_jsonl(
        self, tmp_path: Path
    ) -> None:
        compiler = TraceRooflineCompiler(min_verified_runs=2)

        # Denied & unverified traces must NEVER compile or enter distillation JSONL.
        for idx in range(3):
            assert (
                compiler.record_trace(
                    SprigTrace(
                        trace_id=f"bad_deny_{idx}",
                        intent="rm everything",
                        prompt="delete repo",
                        tool_calls=({"tool": "shell", "op": "rm -rf"},),
                        final_answer="denied",
                        warden_verdict="deny",
                        verified=True,
                    )
                )
                is None
            )
            assert (
                compiler.record_trace(
                    SprigTrace(
                        trace_id=f"bad_unver_{idx}",
                        intent="flaky build",
                        prompt="build",
                        tool_calls=({"tool": "shell", "op": "make"},),
                        final_answer="maybe",
                        warden_verdict="allow",
                        verified=False,
                    )
                )
                is None
            )
        assert compiler.list_pathways() == []
        assert compiler.export_roofline_jsonl() == ""

        # Record 2 verified traces -> compiles dag.v1 + exports roofline JSONL.
        pw = None
        for idx in range(2):
            pw = compiler.record_trace(
                SprigTrace(
                    trace_id=f"good_{idx}",
                    intent="run pytest bridge",
                    prompt="run pytest tests/test_unify_bridge.py",
                    tool_calls=({"tool": "shell", "op": "pytest tests/test_unify_bridge.py"},),
                    final_answer="All bridge tests passed.",
                    warden_verdict="allow",
                    verified=True,
                    tier="flash",
                    model=DEFAULT_FLASH_MODEL,
                    input_tokens=1_000,
                    output_tokens=120,
                    cached_tokens=850,
                    thought_tokens=80,
                    latency_ms=250.0,
                )
            )
        assert pw is not None
        assert pw.dag_v1["schema_version"] == DAG_SCHEMA_VERSION
        assert pw.compile_tier == "plain_script"

        out_file = tmp_path / "roofline.jsonl"
        raw_jsonl = compiler.export_roofline_jsonl(out_file)
        lines = [json.loads(line) for line in raw_jsonl.strip().splitlines()]
        assert len(lines) == 2
        for rec in lines:
            assert rec["schema"] == "roofline_trace.v1"
            assert rec["target_tier"] == "pathway"
            assert rec["roofline"]["cache_hit_ratio"] > 0.4
            assert rec["roofline"]["tokens_per_sec"] == 800.0


# ---------------------------------------------------------------------------
# 4. Priority Triage & Read-Aloud Digest Tests
# ---------------------------------------------------------------------------


class TestPriorityInbox:
    def test_priority_classification_and_spoken_brief_sanitization(self) -> None:
        assert (
            classify_priority(
                kind="warden_ask",
                author="warden",
                body="Allow git push?",
                warden=WardenProof(verdict="ask", ask_id="ask_1"),
            )
            == "P0"
        )
        assert classify_priority(kind="agent_result", author="sprig", body="Tests passed.") == "P1"
        assert (
            classify_priority(kind="pando_commit", author="system", body="Snapshot saved.") == "P2"
        )

        brief = make_spoken_brief(
            "Build **complete**",
            "Check https://example.com/run/99 and hash 0123456789abcdef0123456789abcdef.\n"
            "```python\nprint('secret')\n```\nAll 42 tests passed cleanly.",
            author="sprig",
            kind="agent_result",
        )
        assert "```" not in brief
        assert "https://" not in brief
        assert "0123456789abcdef" not in brief
        assert len(brief) <= 200
        assert brief.endswith((".", "!", "?", "…"))

    def test_triage_actions_snooze_unsnooze_and_read_aloud_digest(self) -> None:
        inbox = PriorityInbox()
        base_us = 1_750_000_000_000_000

        i_p2 = inbox.ingest(
            StreamItem(
                id="evt_p2",
                seq=0,
                ts="2026-12-01T06:00:00Z",
                room="#main",
                willow_path="/rooms/main/messages/1-system",
                repo="openDaisugi",
                author="system",
                kind="pando_commit",
                priority="P2",
                status="unread",
                title="Snapshot",
                body="Routine snapshot saved.",
                spoken_brief="",
            )
        )
        i_p0 = inbox.ingest(
            StreamItem(
                id="evt_p0",
                seq=0,
                ts="2026-12-01T06:01:00Z",
                room="#main",
                willow_path="/rooms/main/messages/2-warden",
                repo="openDaisugi",
                author="warden",
                kind="warden_ask",
                priority="P0",
                status="unread",
                title="Approve network fetch",
                body="Warden asks permission to fetch dependency checksum.",
                spoken_brief="",
                warden=WardenProof(
                    mode="enforce", verdict="ask", clause="net.fetch", ask_id="ask_9"
                ),
            )
        )
        i_p1 = inbox.ingest(
            StreamItem(
                id="evt_p1",
                seq=0,
                ts="2026-12-01T06:02:00Z",
                room="#swarm",
                willow_path="/rooms/swarm/messages/3-sprig",
                repo="openDaisugi",
                author="sprig",
                kind="agent_result",
                priority="P1",
                status="unread",
                title="Tests green",
                body="Sprig native Gemini tests passed 100 percent.",
                spoken_brief="",
            )
        )

        # Ranked order places P0 first, then P1, then P2.
        ranked = inbox.ranked_items()
        assert [it.id for it in ranked] == [i_p0.id, i_p1.id, i_p2.id]
        assert inbox.triage_counts() == {"P0": 1, "P1": 1, "P2": 1}

        # Phone read-aloud digest includes P0 & P1 by default (skips ambient P2).
        digest = inbox.read_aloud_digest(max_items=5, include_p2=False)
        assert digest.item_ids == (i_p0.id, i_p1.id)
        assert "1 urgent and 1 ready" in digest.spoken_script
        assert digest.estimated_seconds >= 2

        # Approve P0 warden ask -> verdict updates to allow, counts drop.
        approved = inbox.triage(i_p0.id, "approve", note="Verified checksum")
        assert approved.status == "approved"
        assert approved.warden.verdict == "allow"
        assert inbox.triage_counts() == {"P0": 0, "P1": 1, "P2": 1}

        # Snooze P1 for 15 minutes, verify unsnooze_due wakes it after 15m.
        inbox.triage(i_p1.id, "snooze", snooze_minutes=15, reference_now_us=base_us)
        assert inbox.triage_counts()["P1"] == 0
        assert inbox.unsnooze_due(reference_now_us=base_us + 10 * 60 * 1_000_000) == []
        woken = inbox.unsnooze_due(reference_now_us=base_us + 16 * 60 * 1_000_000)
        assert [w.id for w in woken] == [i_p1.id]
        assert inbox.triage_counts()["P1"] == 1


# ---------------------------------------------------------------------------
# 5. Unified CanopyBridge End-to-End & Frozen Contract (#324) Tests
# ---------------------------------------------------------------------------


class TestCanopyBridgeEndToEnd:
    def test_frozen_contract_endpoints_and_pathway_auto_compilation(self, tmp_path: Path) -> None:
        desktop = CanopyBridge(
            peer_id="desktop",
            dry_run=True,
            min_verified_runs=3,
            max_future_skew_us=None,
        )
        phone = CanopyBridge(
            peer_id="phone",
            dry_run=True,
            min_verified_runs=3,
            max_future_skew_us=None,
        )

        # Seed pinned spec on desktop.
        desktop.pando.put(
            "/workspace/openDaisugi/pinned/contract",
            "Frozen HTTP/WS v1 contract with 150k context ceiling and Willow rooms.",
            pinned=True,
            timestamp_us=1_000,
        )

        # Execute 3 repeated verified turns -> auto-compiles 0-token pathway!
        att = Attachment(
            id="att_clip01",
            mime_type="image/png",
            filename="screen.png",
            size_bytes=512,
            data_b64="iVBORw0KGgo=",
        )
        for i in range(3):
            res = desktop.api_chat(
                "Inspect build status for openDaisugi",
                room="#main",
                intent="inspect build status",
                params={"repo": "openDaisugi"},
                attachments=(att,) if i == 0 else (),
            )
            assert res["ok"] is True
            assert res["status"] == "done"
            assert "item" in res and "warden" in res and "usage" in res and "pando_hash" in res

        # 4th call hits the compiled 0-token dag.v1 pathway!
        res4 = desktop.api_chat(
            "Inspect build status for openDaisugi",
            room="#main",
            intent="inspect build status",
            params={"repo": "openDaisugi"},
        )
        assert res4["usage"]["tier"] == "pathway"
        assert res4["usage"]["input_tokens"] == 0
        assert res4["usage"]["est_cost_usd"] == 0.0

        # Phone posts an offline message + Warden ask, then syncs with desktop.
        ask_item = phone.post_room_message(
            room="#main",
            author="warden",
            title="Approve release tag",
            body="Warden asks approval to sign release tag.",
            kind="warden_ask",
            warden=WardenProof(mode="dryrun", verdict="ask", clause="git.tag", ask_id="ask_42"),
        )
        sync_res = desktop.sync_with_peer(phone)
        assert sync_res["converged"] is True

        # Check frozen GET /api/v1/state shape.
        state = desktop.api_state()
        for required_key in (
            "ok",
            "version",
            "dry_run",
            "mode",
            "wire",
            "default_model",
            "warden_mode",
            "host",
            "rooms",
            "repos",
            "pando",
            "router",
            "triage_counts",
        ):
            assert required_key in state
        assert state["version"] == "v1"
        assert state["default_model"] == DEFAULT_NEON_MODEL
        assert state["router"]["context_ceiling"] == 1_000_000
        assert state["router"]["compiled_pathways"] == 1
        assert state["triage_counts"]["P0"] == 1

        # Check frozen GET /api/v1/stream and POST /api/v1/triage shapes.
        stream = desktop.api_stream(room="#main", limit=20)
        assert stream["ok"] is True
        assert stream["head_seq"] >= 5
        assert stream["items"][0]["priority"] == "P0"

        triage_res = desktop.api_triage(ask_item.id, "approve", note="Approved on desktop")
        assert triage_res["ok"] is True
        assert triage_res["item"]["status"] == "approved"
        assert triage_res["triage_counts"]["P0"] == 0

        # Persist state cleanly inside tmp_path.
        files = desktop.save_state(tmp_path / "sandbox_state")
        assert files["pando"].is_file()
        assert files["willow"].is_file()
        assert files["roofline_jsonl"].is_file()
        assert len(files["roofline_jsonl"].read_text(encoding="utf-8").strip().splitlines()) >= 3


# ---------------------------------------------------------------------------
# 6. Go `pando` Binary & On-Disk OptMem / Willow Interop Tests (#327)
# ---------------------------------------------------------------------------


class TestPandoBinaryInterop:
    def test_import_live_pando_optmem_store_and_willow_room_with_tamper_check(
        self, tmp_path: Path
    ) -> None:
        # 1. Construct a genuine Go `pando` OptMem store on disk (`main/` + `tree/`).
        store_dir = tmp_path / "pando" / "work"
        (store_dir / "main").mkdir(parents=True)
        (store_dir / "tree").mkdir(parents=True)
        (store_dir / "main" / "2026-12-01.jsonl").write_text(
            json.dumps(
                {
                    "i": 0,
                    "kind": "user",
                    "text": "Keep Gemini 4 Neon at its native 1M context window.",
                    "size": 52,
                    "date": "2026-12-01T06:00:00Z",
                    "src": "sprig",
                    "line": "Native 1M Neon context window decision",
                }
            )
            + "\n",
            encoding="utf-8",
        )
        (store_dir / "tree" / "2026-12-01.jsonl").write_text(
            json.dumps(
                {
                    "l": 2,
                    "i": 0,
                    "text": "Power-of-two OptMem summary covering turns 0..3.",
                    "size": 50,
                    "h": "2026-12-01 | owner,sprig | 0..3",
                }
            )
            + "\n",
            encoding="utf-8",
        )

        pando_store = TaelinPandoStore("work", max_future_skew_us=None)
        counts = PandoBinaryBridge.import_pando_store_dir(store_dir, pando_store)
        assert counts == {"main_messages": 1, "tree_nodes": 1}
        m0 = pando_store.get("/workspace/work/main/2026-12-01/00000000")
        t0 = pando_store.get("/workspace/work/tree/L2/00000000")
        assert m0 is not None and "1M context window" in m0.payload
        assert t0 is not None and t0.pinned is True

        # 2. Construct a genuine Go `pando willow` BFT room on disk (`events/<24hex>.json`).
        room_dir = tmp_path / "rooms" / "team-sync"
        (room_dir / "events").mkdir(parents=True)
        payload = {"text": "Shipped Willow Go bridge.", "summary": "Willow Go bridge shipped"}
        ev_id = compute_willow_bft_event_id(
            room_id="team-sync",
            author="alice",
            kind="human",
            payload=payload,
            parents=[],
            hlc_ms=1_765_780_000_000,
        )
        ev_doc = {
            "event_id": ev_id,
            "room_id": "team-sync",
            "author": "alice",
            "kind": "human",
            "payload": payload,
            "parents": [],
            "hlc_ms": 1_765_780_000_000,
        }
        ev_file = room_dir / "events" / f"{ev_id}.json"
        ev_file.write_text(json.dumps(ev_doc), encoding="utf-8")

        willow_sync = WillowRoomSync(peer_id="desktop", max_future_skew_us=None)
        res = PandoBinaryBridge.import_willow_room_dir(room_dir, willow_sync)
        assert res == {"imported": 1, "skipped": 0}
        items = willow_sync.list_stream_items(room="#team-sync")
        assert len(items) == 1
        assert items[0].author == "alice"
        assert "Willow Go bridge" in items[0].body

        # Tampering with event payload must fail closed on hash verification!
        ev_doc["payload"]["text"] = "TAMPERED PAYLOAD"
        ev_file.write_text(json.dumps(ev_doc), encoding="utf-8")
        with pytest.raises(UnifyBridgeError, match="tampered pando willow event"):
            PandoBinaryBridge.import_willow_room_dir(room_dir, willow_sync)

    def test_pando_binary_cli_bridge_dispatch_with_shim(self, tmp_path: Path) -> None:
        # Missing binary degrades cleanly.
        missing = PandoBinaryBridge(pando_bin=tmp_path / "nonexistent-pando")
        assert missing.is_available() is False
        with pytest.raises(UnifyBridgeError):
            missing.willow_status("team-sync")

        # Executable shim simulates live `pando` binary on PATH / --pando-bin.
        shim = tmp_path / "pando"
        shim.write_text(
            "#!/usr/bin/env python3\n"
            "import json, sys\n"
            "print(json.dumps({'ok': True, 'argv': sys.argv[1:]}))\n",
            encoding="utf-8",
        )
        shim.chmod(shim.stat().st_mode | stat.S_IXUSR)

        cli = PandoBinaryBridge(pando_bin=shim, data_dir=tmp_path / "data", store_name="work")
        assert cli.is_available() is True
        post_res = cli.willow_post("team-sync", "Hello team", author="owner", summary="Greeting")
        assert post_res["ok"] is True
        assert post_res["json"]["argv"] == [
            "--data-dir",
            str(tmp_path / "data"),
            "--store",
            "work",
            "--json",
            "willow",
            "post",
            "team-sync",
            "Hello team",
            "--author",
            "owner",
            "--summary",
            "Greeting",
        ]

        sync_res = cli.willow_sync(
            "team-sync",
            transport="http",
            target="http://127.0.0.1:8097",
            token="tok_test",
        )
        assert sync_res["ok"] is True
        assert "--http" in sync_res["json"]["argv"]
        assert "--token" in sync_res["json"]["argv"]
        assert os.path.exists(shim)


# ---------------------------------------------------------------------------
# 7. Fail-Closed Z3 Pathway Verification & Swarm Bash Ownership Fence Tests
# ---------------------------------------------------------------------------


class TestZ3PathwayVerificationAndDryRunLabels:
    def test_dry_run_labels_proof_explicitly_and_uses_portable_repo_path(self) -> None:
        bridge = CanopyBridge(peer_id="desktop", dry_run=True, min_verified_runs=2)
        state = bridge.api_state()
        assert state["repos"][0]["path"] == "~/workspace/openDaisugi"
        res = bridge.api_chat("Inspect repo status", intent="inspect status")
        assert res["ok"] is True
        assert res["warden"]["mode"] == "dryrun"
        assert res["warden"]["clause"] == "simulated-dryrun"

    def test_live_pathway_fails_closed_without_envelope_and_with_restrictive_z3_envelope(
        self,
    ) -> None:
        from opendaisugi.models import Envelope, Permission

        bridge = CanopyBridge(peer_id="desktop", dry_run=False, min_verified_runs=2)
        for i in range(2):
            bridge.compiler.record_trace(
                SprigTrace(
                    trace_id=f"tr_git_{i}",
                    intent="git status check",
                    prompt="git status check",
                    tool_calls=({"tool": "shell", "op": "git status --short"},),
                    final_answer="Working tree clean.",
                    warden_verdict="allow",
                    verified=True,
                    tier="flash",
                    model=DEFAULT_FLASH_MODEL,
                    input_tokens=200,
                    output_tokens=20,
                )
            )

        # 1. Missing envelope -> strict fail-closed denial, pathway NOT executed.
        no_env_res = bridge.api_chat("git status check", intent="git status check")
        assert no_env_res["ok"] is False
        assert no_env_res["status"] == "denied"
        assert no_env_res["warden"]["mode"] == "enforce"
        assert no_env_res["warden"]["verdict"] == "deny"
        assert "missing_envelope" in no_env_res["warden"]["clause"]
        assert no_env_res["answer"] == ""

        # 2. Restrictive Z3 envelope (shell=False) -> real verify() denies execution.
        deny_env = Envelope(
            generated_by="test",
            task="read-only check",
            permissions=Permission(shell=False),
        )
        deny_res = bridge.api_chat(
            "git status check",
            intent="git status check",
            envelope=deny_env,
        )
        assert deny_res["ok"] is False
        assert deny_res["status"] == "denied"
        assert deny_res["warden"]["verdict"] == "deny"
        assert deny_res["warden"]["clause"].startswith("z3.deny.")

        # 3. Permitting Z3 envelope (shell=True, shell_allowlist=["git"]) -> real verify() allows!
        allow_env = Envelope(
            generated_by="test",
            task="git status check",
            permissions=Permission(shell=True, shell_allowlist=["git"]),
        )
        allow_res = bridge.api_chat(
            "git status check",
            intent="git status check",
            envelope=allow_env,
        )
        assert allow_res["ok"] is True
        assert allow_res["status"] == "done"
        assert allow_res["warden"]["mode"] == "enforce"
        assert allow_res["warden"]["verdict"] == "allow"
        assert allow_res["warden"]["clause"].startswith("z3.verified.")
        assert allow_res["usage"]["tier"] == "pathway"
        assert allow_res["usage"]["input_tokens"] == 0
        assert allow_res["answer"] == "Working tree clean."

    def test_verify_pathway_z3_rejects_impure_script_and_cyclic_dag(self) -> None:
        from opendaisugi.models import Envelope, Permission

        env = Envelope(
            generated_by="test",
            task="pure script check",
            permissions=Permission(shell=True, shell_allowlist=["git"]),
        )
        compiler = TraceRooflineCompiler(min_verified_runs=1)
        pw = compiler.record_trace(
            SprigTrace(
                trace_id="tr_1",
                intent="pure check",
                prompt="pure check",
                tool_calls=({"tool": "shell", "op": "git status"},),
                final_answer="ok",
                warden_verdict="allow",
                verified=True,
            )
        )
        assert pw is not None

        # Impure script (import os) must be rejected by dagcompile.check_script_purity.
        pw.dag_v1["script_source"] = "import os\ndef solve(params):\n    return os.getcwd()\n"
        impure_proof = verify_pathway_z3(pw, envelope=env)
        assert impure_proof.verdict == "deny"
        assert "purity_denied" in impure_proof.clause

        # Cyclic DAG must fail closed before verify().
        pw.dag_v1.pop("script_source", None)
        pw.dag_v1["edges"].append({"from": "emit_answer", "to": "step_1"})
        cyclic_proof = verify_pathway_z3(pw, envelope=env)
        assert cyclic_proof.verdict == "deny"
        assert "cyclic_or_invalid_dag" in cyclic_proof.clause


class TestSwarmOwnershipFenceBashHook:
    def test_hooks_json_and_bash_fence_block_unowned_writes_with_exit_2(
        self, tmp_path: Path
    ) -> None:
        repo_root = Path(__file__).resolve().parents[1]
        hooks_path = repo_root / "skills" / "daisugi-swarm" / "hooks.json"
        swarm_ctl = repo_root / "skills" / "daisugi-swarm" / "scripts" / "swarm_ctl.py"

        hooks = json.loads(hooks_path.read_text(encoding="utf-8"))
        fence_hook = hooks["hooks"]["pre_tool"][0]
        assert "bash" in fence_hook["match_tools"]
        assert "Bash" in fence_hook["match_tools"]

        swarm_dir = tmp_path / "swarm"
        subprocess.run(
            [sys.executable, str(swarm_ctl), "init", "--dir", str(swarm_dir), "--room", "#test"],
            check=True,
            capture_output=True,
            text=True,
        )
        subprocess.run(
            [
                sys.executable,
                str(swarm_ctl),
                "register",
                "--dir",
                str(swarm_dir),
                "--worker",
                "builder",
                "--owns",
                "src/opendaisugi/**",
            ],
            check=True,
            capture_output=True,
            text=True,
        )

        env = dict(os.environ)
        env["DAISUGI_SWARM_DIR"] = str(swarm_dir)
        env["DAISUGI_SWARM_WORKER"] = "builder"

        # Negative cases: bash writes targeting out-of-fence files MUST exit 2!
        denied_payloads = [
            {
                "tool": "bash",
                "input": {"command": "echo hacked > docs/architecture/GRAND_UNIFICATION_V1.md"},
            },
            {"tool": "Bash", "input": {"command": "echo x | tee README.md"}},
            {"tool": "bash", "input": {"command": "sed -i 's/a/b/' README.md"}},
            {
                "tool": "bash",
                "input": {"command": "python3 -c \"open('README.md','w').write('x')\""},
            },
        ]
        for payload in denied_payloads:
            proc = subprocess.run(
                [sys.executable, str(swarm_ctl), "check-fence", "--from-stdin"],
                input=json.dumps(payload),
                env=env,
                cwd=str(repo_root),
                capture_output=True,
                text=True,
            )
            assert proc.returncode == 2, (
                f"expected exit 2 for {payload}, got {proc.returncode}: {proc.stdout}"
            )
            body = json.loads(proc.stdout)
            assert body["verdict"] == "deny"

        # Positive cases: owned write redirect and read-only test command return exit 0.
        allowed_payloads = [
            {"tool": "bash", "input": {"command": "echo ok > src/opendaisugi/notes.txt"}},
            {"tool": "bash", "input": {"command": "pytest -q tests/test_unify_bridge.py"}},
        ]
        for payload in allowed_payloads:
            proc = subprocess.run(
                [sys.executable, str(swarm_ctl), "check-fence", "--from-stdin"],
                input=json.dumps(payload),
                env=env,
                cwd=str(repo_root),
                capture_output=True,
                text=True,
            )
            assert proc.returncode == 0, (
                f"expected exit 0 for {payload}, got {proc.returncode}: {proc.stdout}"
            )
            body = json.loads(proc.stdout)
            assert body["verdict"] == "allow"

        # Dry-run self-test passes with bash escape check green.
        dry = subprocess.run(
            [sys.executable, str(swarm_ctl), "dryrun", "--dir", str(tmp_path / "dry")],
            cwd=str(repo_root),
            capture_output=True,
            text=True,
            check=True,
        )
        dry_json = json.loads(dry.stdout)
        assert dry_json["fence_self_test"]["deny_bash_foreign"] is True
        assert dry_json["fence_self_test"]["allow_bash_owned"] is True
