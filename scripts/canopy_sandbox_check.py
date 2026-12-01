#!/usr/bin/env python3
"""Isolated cleanroom sandbox dry-run check for ``opendaisugi.unify_bridge``.

Runs completely offline in a temporary directory with zero network calls, zero
API keys, and zero mutations to the repository or ``$HOME``. Verifies all four
unified pillars plus live Go ``pando`` on-disk interop end-to-end:

1. Taelin hash-consed PandoR2 memory (O(1) fork, structural sharing, KV-cache prefix stability)
2. Willow multiplayer CRDT convergence across isolated desktop & phone peers
3. Daisugi smart router (1M Gemini-4-Neon native ceiling) + 0-token ``dag.v1`` Trace-JIT + JSONL
4. PriorityInbox P0/P1/P2 triage & phone read-aloud TTS digest
5. Live Go ``pando`` store (``main/`` + ``tree/``) & ``pando willow`` BFT room interop
"""

from __future__ import annotations

import argparse
import json
import sys
import tempfile
from pathlib import Path

# Allow running directly as `python3 scripts/canopy_sandbox_check.py` without editable install.
_REPO_ROOT = Path(__file__).resolve().parents[1]
_SRC_DIR = _REPO_ROOT / "src"
if str(_SRC_DIR) not in sys.path:
    sys.path.insert(0, str(_SRC_DIR))

from opendaisugi.unify_bridge import (  # noqa: E402
    CONTEXT_CEILING_GEMINI,
    DAG_SCHEMA_VERSION,
    Attachment,
    CanopyBridge,
    PandoBinaryBridge,
    WardenProof,
    compute_willow_bft_event_id,
    kv_prefix_overlap,
)


def run_sandbox_check(*, pando_bin: str | None = None) -> dict[str, object]:
    with tempfile.TemporaryDirectory(prefix="canopy_sandbox_") as tmp:
        tmp_dir = Path(tmp)
        desktop = CanopyBridge(
            peer_id="desktop",
            store_name="sandbox-work",
            wire="gemini",
            dry_run=True,
            min_verified_runs=3,
            pando_bin=pando_bin,
            max_future_skew_us=None,
        )
        phone = CanopyBridge(
            peer_id="phone",
            store_name="sandbox-work",
            wire="gemini",
            dry_run=True,
            min_verified_runs=3,
            pando_bin=pando_bin,
            max_future_skew_us=None,
        )

        # 1. Taelin PandoR2: pinned prefix, O(1) fork, structural sharing, KV prefix stability
        for idx in range(10):
            desktop.pando.put(
                f"/workspace/openDaisugi/pinned/law_{idx}",
                f"Architecture invariant {idx}: " + ("hash-consed prefix-stable memory " * 12),
                pinned=True,
                timestamp_us=10_000 + idx,
            )
        pool_before = desktop.pando.node_pool_size()
        desktop.pando.fork("root", "sandbox-branch")
        assert desktop.pando.node_pool_size() == pool_before, "fork must be O(1) zero-allocation"
        desktop.pando.put(
            "/workspace/openDaisugi/sandbox/note",
            "Branch-only experiment note",
            branch="sandbox-branch",
            timestamp_us=11_000,
        )
        sharing = desktop.pando.structural_sharing_stats("root", "sandbox-branch")
        assert sharing["sharing_ratio"] >= 0.55, f"low structural sharing: {sharing}"

        base_slice = desktop.pando.slice_for_budget(
            max_tokens=2048,
            prefix_paths=("/workspace/openDaisugi/pinned",),
        )
        prev_text = base_slice.rendered_text
        min_kv_overlap = 1.0
        for turn in range(1, 5):
            desktop.pando.put(
                f"/workspace/openDaisugi/turns/turn_{turn}",
                f"Turn {turn}: verify Willow sync and router latency.",
                timestamp_us=20_000 + turn,
            )
            cur_slice = desktop.pando.slice_for_budget(
                max_tokens=2048,
                prefix_paths=("/workspace/openDaisugi/pinned",),
                prev_prefix_text=prev_text,
            )
            assert cur_slice.prefix_hash == base_slice.prefix_hash, "KV prefix hash drifted!"
            min_kv_overlap = min(
                min_kv_overlap, kv_prefix_overlap(prev_text, cur_slice.rendered_text)
            )
            prev_text = cur_slice.rendered_text
        assert min_kv_overlap >= 0.85, f"KV prefix overlap dropped: {min_kv_overlap}"

        # 2. Smart router (native 1M Gemini-4-Neon ceiling) + Trace-JIT 0-token dag.v1 compilation
        assert desktop.router.context_ceiling == CONTEXT_CEILING_GEMINI
        long_plan = desktop.router.route("Long context synthesis", context_tokens=450_000)
        assert long_plan.needs_pando_handoff is False, "Neon 1M ceiling must not cap at 150k"

        clip = Attachment(
            id="att_sandbox_01",
            mime_type="image/png",
            filename="floor_preview.png",
            size_bytes=256,
            data_b64="iVBORw0KGgo=",
        )
        for i in range(3):
            turn_res = desktop.api_chat(
                "Check repo health on openDaisugi",
                room="#main",
                intent="check repo health",
                params={"repo": "openDaisugi"},
                attachments=(clip,) if i == 0 else (),
            )
            assert turn_res["ok"] is True

        compiled_turn = desktop.api_chat(
            "Check repo health on openDaisugi",
            room="#main",
            intent="check repo health",
            params={"repo": "openDaisugi"},
        )
        assert compiled_turn["usage"]["tier"] == "pathway", "4th call must hit 0-token pathway"
        assert compiled_turn["usage"]["input_tokens"] == 0
        assert compiled_turn["usage"]["est_cost_usd"] == 0.0
        pathways = desktop.compiler.list_pathways()
        assert len(pathways) == 1 and pathways[0].dag_v1["schema_version"] == DAG_SCHEMA_VERSION

        # 3. Willow multiplayer CRDT sync across desktop & phone peers
        phone.pando.put(
            "/workspace/openDaisugi/mobile/voice_memo",
            "Phone voice note: check Kyoto floor canvas on 390px.",
            subspace="phone",
            timestamp_us=25_000,
        )
        warden_item = phone.post_room_message(
            room="#main",
            author="warden",
            title="Approve cleanroom deploy",
            body="Warden asks approval to publish sandbox preview bundle.",
            kind="warden_ask",
            warden=WardenProof(
                mode="dryrun",
                verdict="ask",
                clause="deploy.preview",
                latency_ms=1.1,
                ask_id="ask_sandbox_1",
            ),
            timestamp_us=26_000,
        )
        phone.post_room_message(
            room="#swarm",
            author="peer:phone",
            title="Mobile ping",
            body="Is the voice read-aloud digest ready?",
            kind="chat",
            timestamp_us=26_500,
        )

        # 4. On-disk Go `pando` OptMem store + `pando willow` BFT room import interop
        go_store = tmp_dir / "go_pando" / "work"
        (go_store / "main").mkdir(parents=True)
        (go_store / "tree").mkdir(parents=True)
        (go_store / "main" / "2026-12-01.jsonl").write_text(
            json.dumps(
                {
                    "i": 0,
                    "kind": "note",
                    "text": "Imported from live Go pando store.",
                    "date": "2026-12-01T06:00:00Z",
                }
            )
            + "\n",
            encoding="utf-8",
        )
        (go_store / "tree" / "2026-12-01.jsonl").write_text(
            json.dumps({"l": 2, "i": 0, "text": "OptMem L2 summary node."}) + "\n",
            encoding="utf-8",
        )
        pando_import = PandoBinaryBridge.import_pando_store_dir(go_store, desktop.pando)
        assert pando_import == {"main_messages": 1, "tree_nodes": 1}

        go_room = tmp_dir / "go_rooms" / "team-sync"
        (go_room / "events").mkdir(parents=True)
        ev_payload = {"text": "Synced from Go pando willow.", "summary": "Go willow sync note"}
        ev_id = compute_willow_bft_event_id(
            room_id="team-sync",
            author="alice",
            kind="human",
            payload=ev_payload,
            parents=[],
            hlc_ms=1_765_780_000_000,
        )
        (go_room / "events" / f"{ev_id}.json").write_text(
            json.dumps(
                {
                    "event_id": ev_id,
                    "room_id": "team-sync",
                    "author": "alice",
                    "kind": "human",
                    "payload": ev_payload,
                    "parents": [],
                    "hlc_ms": 1_765_780_000_000,
                }
            ),
            encoding="utf-8",
        )
        willow_import = PandoBinaryBridge.import_willow_room_dir(go_room, desktop.willow)
        assert willow_import == {"imported": 1, "skipped": 0}

        sync_summary = desktop.sync_with_peer(phone)
        assert sync_summary["converged"] is True, f"peers did not converge: {sync_summary}"

        # 5. PriorityInbox triage + phone read-aloud digest + persistence check
        digest = desktop.inbox.read_aloud_digest(max_items=5, include_p2=False)
        assert warden_item.id in digest.item_ids
        assert "urgent" in digest.spoken_script.lower()

        triage_out = desktop.api_triage(warden_item.id, "approve", note="Cleanroom check ok")
        assert triage_out["item"]["status"] == "approved"
        assert triage_out["triage_counts"]["P0"] == 0

        state = desktop.api_state()
        saved_paths = desktop.save_state(tmp_dir / "out")
        jsonl_lines = [
            json.loads(line)
            for line in saved_paths["roofline_jsonl"]
            .read_text(encoding="utf-8")
            .strip()
            .splitlines()
        ]
        assert len(jsonl_lines) >= 3, "expected >=3 roofline JSONL records"

        return {
            "ok": True,
            "mode": state["mode"],
            "wire": state["wire"],
            "context_ceiling": state["router"]["context_ceiling"],
            "pando_root": state["pando"]["root_hash"],
            "pando_binary_available": state["pando"]["binary_available"],
            "pando_sharing_ratio": sharing["sharing_ratio"],
            "min_kv_prefix_overlap": round(min_kv_overlap, 4),
            "willow_converged": sync_summary["converged"],
            "go_pando_import": pando_import,
            "go_willow_import": willow_import,
            "compiled_pathways": state["router"]["compiled_pathways"],
            "pathway_turn_tokens": compiled_turn["usage"]["input_tokens"],
            "roofline_jsonl_records": len(jsonl_lines),
            "digest_seconds": digest.estimated_seconds,
            "triage_counts_after_approve": triage_out["triage_counts"],
        }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Cleanroom sandbox check for unify_bridge.")
    parser.add_argument(
        "--pando-bin",
        default=None,
        help="Optional path to standalone Go `pando` binary (defaults to PATH discovery).",
    )
    args = parser.parse_args(argv)
    report = run_sandbox_check(pando_bin=args.pando_bin)
    print(json.dumps(report, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
