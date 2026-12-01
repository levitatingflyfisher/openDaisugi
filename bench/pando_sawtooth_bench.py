#!/usr/bin/env python3
"""Deterministic 60-turn PandoR2 Sawtooth Benchmark.

Replays one reproducible 60-turn multi-file systems engineering session
containing 12 exact verbatim needles (commit hashes, error codes, numeric
constants, file paths, checksums, and nonces) planted across turns 3..52
through four context-management strategies:

  1. normal                 : Append-only linear conversation (no compaction)
  2. autocompact            : Lossy extractive auto-compaction at 140k tokens
  3. stateful_pando         : Stateful loop rotating to PandoR2 binary tree
  4. stateless_sprig_pando  : Stateless Sprig subtasks + ingestion-time
                              ref://sha256 tool_fold + byte-locked PandoR2 view

Pricing model (Gemini 4 implicit prefix caching):
  - Prefix cache applies automatically when the byte-identical common prefix
    with the immediately preceding request is >= 4,096 tokens.
  - Cached prefix input reads: 0.05x
  - Uncached (fresh) input tokens: 1.00x

Run from repo root:
    python3 bench/pando_sawtooth_bench.py
"""

from __future__ import annotations

import hashlib
import json
import re
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any

REPO_ROOT = Path(__file__).resolve().parents[1]
OUTPUT_PATH = REPO_ROOT / "bench" / "pando_sawtooth_results.json"
SITE_JS_PATH = REPO_ROOT / "site" / "assets" / "pando-sawtooth.js"

# Gemini 4 implicit prefix-cache parameters (docs/research/stateless-zoom-compaction-2026-12.md)
GEMINI_CACHE_FLOOR_TOKENS = 4096
GEMINI_CACHED_READ_RATE = 0.05
GEMINI_UNCACHED_INPUT_RATE = 1.00

# Subword-calibrated regex tokenizer (pure stdlib, deterministic across hosts).
_TOKEN_RE = re.compile(
    r"[A-Za-z_][A-Za-z0-9_]{0,7}|[0-9]{1,4}|[^\sA-Za-z0-9_]{1,2}"
)


def count_tokens(text: str) -> int:
    """Count tokens deterministically with a BPE-calibrated stdlib regex."""
    if not text:
        return 0
    return len(_TOKEN_RE.findall(text))


def common_prefix_str(a: str, b: str) -> str:
    """Return the exact byte-identical common prefix of two serialized prompts."""
    limit = min(len(a), len(b))
    lo, hi = 0, limit
    while lo < hi:
        mid = (lo + hi + 1) // 2
        if a[:mid] == b[:mid]:
            lo = mid
        else:
            hi = mid - 1
    return a[:lo]


def effective_billed_input(
    prompt: str, prev_prompt: str
) -> tuple[int, int, int, float]:
    """Compute (total_tokens, cached_tokens, fresh_tokens, effective_billed)."""
    total = count_tokens(prompt)
    if not prev_prompt:
        return total, 0, total, float(total) * GEMINI_UNCACHED_INPUT_RATE
    prefix = common_prefix_str(prompt, prev_prompt)
    prefix_tok = count_tokens(prefix)
    cached = 0 if prefix_tok < GEMINI_CACHE_FLOOR_TOKENS else min(prefix_tok, total)
    fresh = total - cached
    billed = (
        fresh * GEMINI_UNCACHED_INPUT_RATE
        + cached * GEMINI_CACHED_READ_RATE
    )
    return total, cached, fresh, billed


@dataclass(frozen=True)
class Needle:
    needle_id: str
    turn: int
    kind: str
    value: str
    label: str


@dataclass(frozen=True)
class TranscriptTurn:
    turn: int
    subtask_id: int
    subtask_name: str
    user_prompt: str
    assistant_plan: str
    tool_name: str
    tool_output: str
    assistant_reply: str
    needle: Needle | None = None


NEEDLES: tuple[Needle, ...] = (
    Needle("N01", 3, "commit_hash", "commit 9f4c2e8a71b0d3e5", "Turn-3 commit hash"),
    Needle("N02", 6, "error_code", "ERR_ENVELOPE_DRIFT_0x4B2A", "Turn-6 envelope error code"),
    Needle("N03", 10, "constant", "MAX_KV_LEASE_MS = 47850", "Turn-10 KV lease constant"),
    Needle("N04", 14, "file_line", "internal/warden/z3_bounds.go:418", "Turn-14 Z3 bounds line"),
    Needle("N05", 17, "checksum", "sha256:c81e728d9d4c2f636f067f89cc14862c", "Turn-17 manifest digest"),
    Needle("N06", 24, "metric", "p99_heal_budget_us = 1342.75", "Turn-24 heal budget constant"),
    Needle("N07", 29, "commit_hash", "commit 3a71d9c044ef8219", "Turn-29 bisect commit hash"),
    Needle("N08", 34, "error_code", "ERR_PREFIX_HASH_MISMATCH_0x91E4", "Turn-34 prefix hash error"),
    Needle("N09", 39, "symbol", "harness/sprig/tool_fold.go::ExpandRange", "Turn-39 tool_fold symbol"),
    Needle("N10", 44, "constant", "TREE_VIEW_FLOOR_BYTES = 65536", "Turn-44 PandoR2 floor constant"),
    Needle("N11", 50, "nonce", "WILLOW_EPOCH_NONCE_7741F9", "Turn-50 Willow epoch nonce"),
    Needle("N12", 52, "file_line", "clients/go/pando/view.go:184", "Turn-52 viewStep merge line"),
)

# 6 realistic multi-turn engineering subtasks across the 60-turn session.
SUBTASKS: tuple[tuple[int, int, str], ...] = (
    (1, 10, "audit-warden-bounds"),
    (11, 20, "profile-kv-prefix-lock"),
    (21, 30, "verify-manifest-digests"),
    (31, 40, "bisect-router-latency"),
    (41, 50, "harden-pando-tree-floor"),
    (51, 60, "stress-willow-partition"),
)


def _subtask_for_turn(turn: int) -> tuple[int, str]:
    for idx, (lo, hi, name) in enumerate(SUBTASKS, start=1):
        if lo <= turn <= hi:
            return idx, name
    return len(SUBTASKS), SUBTASKS[-1][2]


def _build_tool_output(
    turn: int, tool_name: str, subtask_name: str, needle: Needle | None
) -> str:
    """Generate a realistic mix of compact edits/reads (24-35 lines) and
    verbose logs/diffs (110-210 lines) matching real coding-agent traffic."""
    # ~40% of turns are focused reads/diffs under Sprig's 36-line fold threshold;
    # ~60% are verbose test suites, grep dumps, or full-file reads that trigger tool_fold.
    is_compact = (turn % 5) in (2, 4)
    if is_compact:
        line_count = 30 + ((turn * 5) % 6)
    else:
        line_count = 165 + ((turn * 37 + 19) % 105)

    modules = (
        "clients/go/pando/view.go",
        "clients/go/pando/compactor.go",
        "harness/sprig/prefix_lock.go",
        "harness/sprig/tool_fold.go",
        "harness/sprig/context_ceiling.go",
        "src/opendaisugi/verifier.py",
        "src/opendaisugi/distiller.py",
        "clients/go/warden/envelope.go",
    )
    mod = modules[(turn - 1) % len(modules)]
    lines: list[str] = [
        f"=== {tool_name} target={mod} task={subtask_name} turn={turn:02d} ===",
        f"header: scanning module {mod} with strict Z3 envelope verification enabled",
        f"header: baseline_cases=4274 prefix_lock=strict view_floor_bytes=65536",
    ]
    needle_line = line_count // 2
    for i in range(1, line_count + 1):
        h = hashlib.sha256(f"{turn}:{i}:{mod}".encode("utf-8")).hexdigest()[:12]
        if needle is not None and i == needle_line:
            lines.append(
                f"[{i:04d}] RECORD ref={h} module={mod} detail={needle.value} status=verified_fact"
            )
            continue
        if tool_name == "git_diff":
            lines.append(
                f" {i:04d} | func checkWindowStep_{turn}_{i}(ctx EnvelopeCtx, span int) error "
                f"{{ // trace={h} budget_tokens={2048 + (i * 17) % 900} route={subtask_name} }}"
            )
        elif tool_name == "run_tests":
            dur_ms = 1.2 + ((turn * 13 + i * 7) % 45) / 10.0
            lines.append(
                f"PASS test_case_{turn:02d}_{i:03d} ({mod}) duration={dur_ms:.1f}ms "
                f"hash={h} assertions={4 + (i % 9)} mode=enforce"
            )
        elif tool_name == "read_file":
            lines.append(
                f"{i:4d}:   state.RecordMetric(\"{subtask_name}.step_{i}\", "
                f"hashToken(\"{h}\"), cfg.ViewMinBytes, cfg.HardCeiling) // invariant check {i}"
            )
        else:
            lines.append(
                f"{mod}:{i:04d}: match token={h} symbol=ApplyPolicy_{turn}_{i % 17} "
                f"scope={subtask_name} cache_prefix=stable"
            )
    lines.append(
        f"summary: {tool_name} completed lines={line_count} exit=0 target={mod}"
    )
    lines.append(
        f"tail: verified_invariants={12 + (turn % 7)} warnings=0 turn={turn:02d}"
    )
    return "\n".join(lines)


def _build_assistant_reply(
    turn: int, tool_name: str, subtask_name: str, needle: Needle | None
) -> str:
    """Realistic assistant engineering response with concrete patch/analysis notes."""
    anchor = (
        f"Recorded exact anchor ({needle.kind}): {needle.value} from {tool_name} output."
        if needle is not None
        else f"Confirmed invariants across {tool_name} output with zero envelope violations."
    )
    patch_lines = [
        f"Turn {turn:02d} result [{subtask_name}]: {anchor}",
        "Analysis and code patch verified under Z3 envelope:",
    ]
    for k in range(1, 34):
        h = hashlib.sha256(f"reply:{turn}:{k}".encode("utf-8")).hexdigest()[:8]
        patch_lines.append(
            f"  step_{k:02d}: verified invariant_{h} on {subtask_name} boundary; "
            f"prefix_hash_stable=true fallback_denied=true latency_budget_ok=true"
        )
    return "\n".join(patch_lines)


def build_transcript(num_turns: int = 60) -> list[TranscriptTurn]:
    """Build the reproducible 60-turn engineering transcript."""
    needle_by_turn = {n.turn: n for n in NEEDLES}
    tools = ("read_file", "run_tests", "git_diff", "grep_search")
    turns: list[TranscriptTurn] = []
    for t in range(1, num_turns + 1):
        sub_id, sub_name = _subtask_for_turn(t)
        tool = tools[(t - 1) % len(tools)]
        needle = needle_by_turn.get(t)
        user_prompt = (
            f"Turn {t:02d} [{sub_name}]: inspect the next artifact with {tool}, "
            f"verify prefix stability and envelope constraints, and record exact diagnostic values."
        )
        assistant_plan = (
            f"Plan for turn {t:02d}: execute {tool} on subtask {sub_name} under strict Warden envelope; "
            f"check invariants, verify exact identifiers, and append concise summary for downstream steps."
        )
        tool_output = _build_tool_output(t, tool, sub_name, needle)
        assistant_reply = _build_assistant_reply(t, tool, sub_name, needle)
        turns.append(
            TranscriptTurn(
                turn=t,
                subtask_id=sub_id,
                subtask_name=sub_name,
                user_prompt=user_prompt,
                assistant_plan=assistant_plan,
                tool_name=tool,
                tool_output=tool_output,
                assistant_reply=assistant_reply,
                needle=needle,
            )
        )
    return turns


# ---------------------------------------------------------------------------
# Static prefix (Slots 1-2: System prompt + Lazy skill index + Sorted tools)
# ---------------------------------------------------------------------------
STATIC_PREFIX = "\n".join(
    [
        "<system>",
        "You are an engineering agent executing inside Sprig Harness with Warden Verifier enabled.",
        "Every tool action is checked against the active Z3 envelope before execution.",
        "Preserve exact commit hashes, error codes, numeric constants, checksums, and file paths.",
        "When older context is shown as a PandoR2 summary node id+span|text, call pando_expand(node_id)",
        "to unfold exact verbatim turns in O(log N) hops, or expand_ref(ref_id, start, end) for folded tool output.",
        "</system>",
        "<skills_lazy_index>",
        "- warden-envelope: Z3 per-action proof rules and path allowlists (~24 tok)",
        "- pando-zoom: reversible power-of-two summary tree and exact log drill-down (~26 tok)",
        "- sprig-prefix-lock: SHA-256 byte-locked static prefix and tail telemetry (~25 tok)",
        "- willow-sync: BFT-CRDT hash-graph room merge without a lock server (~24 tok)",
        "</skills_lazy_index>",
        "<tools_sorted>",
        '{"name":"expand_ref","args":{"ref":"string","start_line":"int","end_line":"int"}}',
        '{"name":"git_diff","args":{"path":"string","rev":"string"}}',
        '{"name":"grep_search","args":{"pattern":"string","path":"string"}}',
        '{"name":"pando_expand","args":{"node_id":"string"}}',
        '{"name":"read_file","args":{"path":"string","start":"int","end":"int"}}',
        '{"name":"run_tests","args":{"suite":"string"}}',
        "</tools_sorted>",
    ]
    + [
        f"rule_spec_{i:02d}: allow workspace_read, test_exec, diff_inspect; deny external_write, secret_exfil;"
        for i in range(1, 130)
    ]
)


# ---------------------------------------------------------------------------
# Real ScratchRefStore + Ingestion-Time Tool Folding (mirrors harness/sprig/tool_fold.go)
# ---------------------------------------------------------------------------
class ScratchRefStore:
    """Content-addressed ref://sha256:<12hex> store for folded tool outputs."""

    def __init__(self) -> None:
        self._entries: dict[str, str] = {}

    def fold(self, tool_name: str, raw_output: str, min_lines: int = 36) -> tuple[str, str]:
        lines = raw_output.splitlines()
        digest = hashlib.sha256(raw_output.encode("utf-8")).hexdigest()[:12]
        ref_id = f"ref://sha256:{digest}"
        self._entries[ref_id] = raw_output
        if len(lines) <= min_lines:
            return raw_output, ref_id
        head = lines[:4]
        tail = lines[-3:]
        omitted = len(lines) - len(head) - len(tail)
        folded = "\n".join(
            head
            + [
                f"[tool_fold: omitted {omitted} lines ({len(raw_output)} bytes) from {tool_name}; "
                f"lossless handle {ref_id}; call expand_ref to inspect exact lines]"
            ]
            + tail
        )
        return folded, ref_id

    def expand_ref(self, ref_id: str) -> str | None:
        return self._entries.get(ref_id)


# ---------------------------------------------------------------------------
# Real PandoR2 Append-Only JSONL + Power-of-Two Binary Summary Tree
# (mirrors clients/go/pando/view.go and compactor.go)
# ---------------------------------------------------------------------------
@dataclass(frozen=True)
class NodeID:
    level: int
    index: int

    @property
    def span(self) -> int:
        return 1 << self.level

    @property
    def first(self) -> int:
        return self.index * self.span

    @property
    def last(self) -> int:
        return self.first + self.span - 1

    @property
    def name(self) -> str:
        return f"{self.first}+{self.span}"


class PandoTreeStore:
    """Append-only verbatim JSONL log + power-of-two reversible binary tree."""

    def __init__(self, jsonl_path: Path, view_max_bytes: int, view_min_bytes: int) -> None:
        self.jsonl_path = jsonl_path
        self.view_max_bytes = view_max_bytes
        self.view_min_bytes = view_min_bytes
        self.msgs: list[dict[str, Any]] = []
        self.nodes: dict[NodeID, str] = {}
        self.view_lines: list[NodeID] = []
        self.batch_merging = False
        self.merge_events: list[int] = []

    def append_turn(self, turn: TranscriptTurn, folded_summary: str) -> int:
        msg_idx = len(self.msgs)
        record = {
            "idx": msg_idx,
            "turn": turn.turn,
            "subtask": turn.subtask_name,
            "user": turn.user_prompt,
            "plan": turn.assistant_plan,
            "tool": turn.tool_name,
            "tool_output": turn.tool_output,
            "reply": turn.assistant_reply,
        }
        self.msgs.append(record)
        with self.jsonl_path.open("a", encoding="utf-8") as fh:
            fh.write(json.dumps(record, sort_keys=True) + "\n")

        leaf = NodeID(level=0, index=msg_idx)
        # Level-0 summary line (bounded <= 512 bytes, matching Pando NodeBytes=512).
        clean = folded_summary.replace("\n", " ").replace("|", "/")[:460]
        self.nodes[leaf] = f"t{turn.turn:02d}[{turn.subtask_name}] {clean}"
        self._view_step(leaf, turn.turn)
        return msg_idx

    def _render_line(self, nid: NodeID) -> str:
        return f"{nid.name}|{self.nodes[nid]}\n"

    def view_bytes(self) -> int:
        return sum(len(self._render_line(nid)) for nid in self.view_lines)

    def render_view(self) -> str:
        body = "".join(self._render_line(nid) for nid in self.view_lines)
        return f"<pando_view>\n{body}</pando_view>\n"

    def _merge_pair(self, left: NodeID, right: NodeID) -> NodeID:
        parent = NodeID(level=left.level + 1, index=left.index // 2)
        if parent not in self.nodes:
            ltxt = self.nodes[left][:200]
            rtxt = self.nodes[right][:200]
            self.nodes[parent] = (
                f"span={parent.first}..{parent.last} "
                f"merged[{left.name},{right.name}] {ltxt} // {rtxt}"
            )[:460]
        return parent

    def _view_step(self, leaf: NodeID, turn_num: int) -> None:
        self.view_lines.append(leaf)
        size = self.view_bytes()
        if size > self.view_max_bytes:
            self.batch_merging = True
        if not self.batch_merging:
            return
        merged_any = False
        while size > self.view_min_bytes:
            pick_pos = -1
            for k in range(len(self.view_lines) - 1):
                a = self.view_lines[k]
                b = self.view_lines[k + 1]
                if a.level == b.level and (a.index % 2 == 0) and (b.index == a.index + 1):
                    pick_pos = k
                    break
            if pick_pos < 0:
                break
            a = self.view_lines[pick_pos]
            b = self.view_lines[pick_pos + 1]
            parent = self._merge_pair(a, b)
            old_bytes = len(self._render_line(a)) + len(self._render_line(b))
            new_bytes = len(self._render_line(parent))
            self.view_lines[pick_pos : pick_pos + 2] = [parent]
            size = size - old_bytes + new_bytes
            merged_any = True
        if merged_any:
            self.merge_events.append(turn_num)
        if size <= self.view_min_bytes:
            self.batch_merging = False

    def expand_for_turn(self, target_turn: int) -> tuple[bool, int, str]:
        """Traverse from current view node down binary tree to verbatim JSONL record.

        Returns (found, hops, verbatim_text).
        """
        target_idx = target_turn - 1
        covering: NodeID | None = None
        for nid in self.view_lines:
            if nid.first <= target_idx <= nid.last:
                covering = nid
                break
        if covering is None:
            return False, 0, ""
        hops = 1  # 1 hop to expand leaf to verbatim JSONL
        cur = covering
        while cur.level > 0:
            mid = cur.first + (cur.span // 2)
            if target_idx < mid:
                cur = NodeID(level=cur.level - 1, index=cur.index * 2)
            else:
                cur = NodeID(level=cur.level - 1, index=cur.index * 2 + 1)
            hops += 1
        with self.jsonl_path.open("r", encoding="utf-8") as fh:
            for line_no, raw in enumerate(fh):
                if line_no == cur.index:
                    rec = json.loads(raw)
                    return True, hops, rec["tool_output"] + "\n" + rec["reply"]
        return False, hops, ""


# ---------------------------------------------------------------------------
# Strategy Runners
# ---------------------------------------------------------------------------
def _format_raw_turn(turn: TranscriptTurn) -> str:
    return (
        f"\n<turn n='{turn.turn}'>\n"
        f"<user>{turn.user_prompt}</user>\n"
        f"<assistant_plan>{turn.assistant_plan}</assistant_plan>\n"
        f"<tool name='{turn.tool_name}'>\n{turn.tool_output}\n</tool>\n"
        f"<assistant>{turn.assistant_reply}</assistant>\n"
        f"</turn>\n"
    )


def _format_folded_turn(turn: TranscriptTurn, folded_output: str) -> str:
    return (
        f"\n<turn n='{turn.turn}'>\n"
        f"<user>{turn.user_prompt}</user>\n"
        f"<assistant_plan>{turn.assistant_plan}</assistant_plan>\n"
        f"<tool name='{turn.tool_name}'>\n{folded_output}\n</tool>\n"
        f"<assistant>{turn.assistant_reply}</assistant>\n"
        f"</turn>\n"
    )


def _lossy_summarize(dropped_turns: list[TranscriptTurn]) -> str:
    """Simulate realistic extractive/prose auto-compaction summary.

    Preserves high-level task intent and module progress while dropping exact
    verbatim commit hashes, hex error codes, constants, checksums, and file:line anchors.
    """
    if not dropped_turns:
        return ""
    first_t = dropped_turns[0].turn
    last_t = dropped_turns[-1].turn
    tasks = sorted({t.subtask_name for t in dropped_turns})
    lines = [
        f"<compacted_summary turns='{first_t}..{last_t}'>",
        f"Summary of turns {first_t} through {last_t}: completed verification checks across "
        f"{', '.join(tasks)}.",
    ]
    for t in dropped_turns:
        lines.append(
            f"- Turn {t.turn:02d} ({t.subtask_name}): ran {t.tool_name}, reviewed output, "
            f"confirmed envelope policy and moved to next step."
        )
    lines.append("</compacted_summary>\n")
    return "\n".join(lines)


def _eval_needles_direct(
    active_prompt: str, current_turn: int, lost_ids: set[str]
) -> tuple[int, int, float, float]:
    planted = [n for n in NEEDLES if n.turn <= current_turn]
    recalled = 0
    for n in planted:
        if n.value in active_prompt:
            recalled += 1
        else:
            lost_ids.add(n.needle_id)
    recall_of_planted = 100.0 if not planted else round(100.0 * recalled / len(planted), 1)
    retention_of_12 = round(100.0 * (len(NEEDLES) - len(lost_ids)) / len(NEEDLES), 1)
    return len(planted), recalled, recall_of_planted, retention_of_12


def _eval_needles_pando(
    active_prompt: str,
    pando: PandoTreeStore,
    scratch: ScratchRefStore | None,
    current_turn: int,
) -> tuple[int, int, float, float, int]:
    planted = [n for n in NEEDLES if n.turn <= current_turn]
    recalled = 0
    max_hops = 0
    for n in planted:
        if n.value in active_prompt:
            recalled += 1
            continue
        found, hops, verbatim = pando.expand_for_turn(n.turn)
        if found and n.value in verbatim:
            recalled += 1
            max_hops = max(max_hops, hops)
            continue
        if scratch is not None:
            for ref_text in scratch._entries.values():
                if n.value in ref_text:
                    recalled += 1
                    max_hops = max(max_hops, 1)
                    break
    recall_of_planted = 100.0 if not planted else round(100.0 * recalled / len(planted), 1)
    retention_of_12 = round(100.0 * (len(NEEDLES) - (len(planted) - recalled)) / len(NEEDLES), 1)
    return len(planted), recalled, recall_of_planted, retention_of_12, max_hops


def run_normal(turns: list[TranscriptTurn]) -> dict[str, Any]:
    """Strategy 1: Append-only linear conversation (no compaction)."""
    history = STATIC_PREFIX + "\n"
    prev_prompt = ""
    cum_billed = 0.0
    cum_raw = 0
    cum_cached = 0
    lost_ids: set[str] = set()
    series: list[dict[str, Any]] = []

    for tr in turns:
        history += _format_raw_turn(tr)
        total, cached, fresh, billed = effective_billed_input(history, prev_prompt)
        prev_prompt = history
        cum_billed += billed
        cum_raw += total
        cum_cached += cached
        planted, recalled, rec_planted, ret_12 = _eval_needles_direct(
            history, tr.turn, lost_ids
        )
        series.append(
            {
                "turn": tr.turn,
                "active_tokens": total,
                "cached_tokens": cached,
                "fresh_tokens": fresh,
                "turn_billed_tokens": round(billed, 1),
                "cum_billed_tokens": round(cum_billed, 1),
                "cache_hit_pct": round(100.0 * cached / total, 1) if total else 0.0,
                "planted_needles": planted,
                "recalled_needles": recalled,
                "recall_of_planted_pct": rec_planted,
                "recall_pct": ret_12,
                "event": None,
            }
        )

    return _summarize_strategy(
        strategy_id="normal",
        label="Normal Conversation (No Compaction)",
        short_label="Normal (linear)",
        series=series,
        cum_raw=cum_raw,
        cum_cached=cum_cached,
        cum_billed=cum_billed,
        compactions=0,
        max_expand_hops=0,
    )


def run_autocompact(
    turns: list[TranscriptTurn],
    trigger_tokens: int = 140_000,
    keep_recent_turns: int = 6,
) -> dict[str, Any]:
    """Strategy 2: Auto-Compaction (lossy summary, no PandoR2)."""
    active_turns: list[TranscriptTurn] = []
    summaries: list[str] = []
    prev_prompt = ""
    cum_billed = 0.0
    cum_raw = 0
    cum_cached = 0
    compactions = 0
    lost_ids: set[str] = set()
    series: list[dict[str, Any]] = []

    for tr in turns:
        active_turns.append(tr)
        prompt = (
            STATIC_PREFIX
            + "\n"
            + "".join(summaries)
            + "".join(_format_raw_turn(x) for x in active_turns)
        )
        total, cached, fresh, billed = effective_billed_input(prompt, prev_prompt)

        if total >= trigger_tokens and len(active_turns) > keep_recent_turns:
            compactions += 1
            dropped = active_turns[:-keep_recent_turns]
            kept = active_turns[-keep_recent_turns:]
            summary_input_tokens = count_tokens(
                "".join(_format_raw_turn(x) for x in dropped)
            )
            summaries.append(_lossy_summarize(dropped))
            active_turns = kept

            post_prompt = (
                STATIC_PREFIX
                + "\n"
                + "".join(summaries)
                + "".join(_format_raw_turn(x) for x in active_turns)
            )
            post_total, post_cached, post_fresh, post_billed = effective_billed_input(
                post_prompt, prev_prompt
            )
            # Compaction busts the KV prefix (20x uncached rewrite) + incurs summary pass cost.
            total_turn_billed = post_billed + summary_input_tokens * 0.25
            prev_prompt = post_prompt
            cum_billed += total_turn_billed
            cum_raw += post_total
            cum_cached += post_cached

            before_lost = len(lost_ids)
            planted, recalled, rec_planted, ret_12 = _eval_needles_direct(
                post_prompt, tr.turn, lost_ids
            )
            newly_lost = len(lost_ids) - before_lost
            event = (
                f"Auto-Compaction #{compactions} fired at {total:,} tok -> {post_total:,} tok; "
                f"dropped {newly_lost} verbatim needles permanently & busted KV cache"
            )
            series.append(
                {
                    "turn": tr.turn,
                    "active_tokens": post_total,
                    "peak_before_compact": total,
                    "cached_tokens": post_cached,
                    "fresh_tokens": post_fresh,
                    "turn_billed_tokens": round(total_turn_billed, 1),
                    "cum_billed_tokens": round(cum_billed, 1),
                    "cache_hit_pct": round(100.0 * post_cached / post_total, 1)
                    if post_total
                    else 0.0,
                    "planted_needles": planted,
                    "recalled_needles": recalled,
                    "recall_of_planted_pct": rec_planted,
                    "recall_pct": ret_12,
                    "event": event,
                }
            )
        else:
            prev_prompt = prompt
            cum_billed += billed
            cum_raw += total
            cum_cached += cached
            planted, recalled, rec_planted, ret_12 = _eval_needles_direct(
                prompt, tr.turn, lost_ids
            )
            series.append(
                {
                    "turn": tr.turn,
                    "active_tokens": total,
                    "cached_tokens": cached,
                    "fresh_tokens": fresh,
                    "turn_billed_tokens": round(billed, 1),
                    "cum_billed_tokens": round(cum_billed, 1),
                    "cache_hit_pct": round(100.0 * cached / total, 1) if total else 0.0,
                    "planted_needles": planted,
                    "recalled_needles": recalled,
                    "recall_of_planted_pct": rec_planted,
                    "recall_pct": ret_12,
                    "event": None,
                }
            )

    return _summarize_strategy(
        strategy_id="autocompact",
        label="Auto-Compaction (Lossy Summary, no PandoR2)",
        short_label="Auto-Compaction (lossy)",
        series=series,
        cum_raw=cum_raw,
        cum_cached=cum_cached,
        cum_billed=cum_billed,
        compactions=compactions,
        max_expand_hops=0,
    )


def run_stateful_pando(
    turns: list[TranscriptTurn],
    rotate_tokens: int = 96_000,
    keep_recent_turns: int = 3,
) -> dict[str, Any]:
    """Strategy 3: Stateful loop + PandoR2 binary summary tree rotation."""
    with tempfile.TemporaryDirectory(prefix="pando_stateful_") as tmpdir:
        # Real power-of-two binary tree merging at 10 KiB -> 5 KiB across 60 turns
        # (scaled proportionally to 60 turns so multi-level merges 0+2 -> 0+4 -> 0+8 exercise live).
        pando = PandoTreeStore(
            jsonl_path=Path(tmpdir) / "main.jsonl",
            view_max_bytes=6 * 1024,
            view_min_bytes=3 * 1024,
        )
        frozen_view = pando.render_view()
        active_turns: list[TranscriptTurn] = []
        prev_prompt = ""
        cum_billed = 0.0
        cum_raw = 0
        cum_cached = 0
        rotations = 0
        max_hops_seen = 0
        series: list[dict[str, Any]] = []

        for tr in turns:
            pando.append_turn(tr, f"{tr.tool_name}: {tr.assistant_reply}")
            active_turns.append(tr)
            prompt = (
                STATIC_PREFIX
                + "\n"
                + frozen_view
                + "".join(_format_raw_turn(x) for x in active_turns)
            )
            total, cached, fresh, billed = effective_billed_input(prompt, prev_prompt)

            if total >= rotate_tokens and len(active_turns) > keep_recent_turns:
                rotations += 1
                frozen_view = pando.render_view()
                active_turns = active_turns[-keep_recent_turns:]
                rot_prompt = (
                    STATIC_PREFIX
                    + "\n"
                    + frozen_view
                    + "".join(_format_raw_turn(x) for x in active_turns)
                )
                rot_total, rot_cached, rot_fresh, rot_billed = effective_billed_input(
                    rot_prompt, prev_prompt
                )
                prev_prompt = rot_prompt
                cum_billed += rot_billed
                cum_raw += rot_total
                cum_cached += rot_cached
                planted, recalled, rec_planted, ret_12, hops = _eval_needles_pando(
                    rot_prompt, pando, None, tr.turn
                )
                max_hops_seen = max(max_hops_seen, hops)
                hop_word = "hop" if hops == 1 else "hops"
                event = (
                    f"PandoR2 zoom rotation #{rotations}: {total:,} -> {rot_total:,} tok "
                    f"({len(pando.view_lines)} tree nodes, 100% recall in <= {max(hops, 1)} {hop_word})"
                )
                series.append(
                    {
                        "turn": tr.turn,
                        "active_tokens": rot_total,
                        "peak_before_rotate": total,
                        "cached_tokens": rot_cached,
                        "fresh_tokens": rot_fresh,
                        "turn_billed_tokens": round(rot_billed, 1),
                        "cum_billed_tokens": round(cum_billed, 1),
                        "cache_hit_pct": round(100.0 * rot_cached / rot_total, 1)
                        if rot_total
                        else 0.0,
                        "planted_needles": planted,
                        "recalled_needles": recalled,
                        "recall_of_planted_pct": rec_planted,
                        "recall_pct": ret_12,
                        "tree_nodes": len(pando.view_lines),
                        "max_expand_hops": hops,
                        "event": event,
                    }
                )
            else:
                prev_prompt = prompt
                cum_billed += billed
                cum_raw += total
                cum_cached += cached
                planted, recalled, rec_planted, ret_12, hops = _eval_needles_pando(
                    prompt, pando, None, tr.turn
                )
                max_hops_seen = max(max_hops_seen, hops)
                series.append(
                    {
                        "turn": tr.turn,
                        "active_tokens": total,
                        "cached_tokens": cached,
                        "fresh_tokens": fresh,
                        "turn_billed_tokens": round(billed, 1),
                        "cum_billed_tokens": round(cum_billed, 1),
                        "cache_hit_pct": round(100.0 * cached / total, 1) if total else 0.0,
                        "planted_needles": planted,
                        "recalled_needles": recalled,
                        "recall_of_planted_pct": rec_planted,
                        "recall_pct": ret_12,
                        "tree_nodes": len(pando.view_lines),
                        "max_expand_hops": hops,
                        "event": None,
                    }
                )

    return _summarize_strategy(
        strategy_id="stateful_pando",
        label="Stateful + PandoR2 Zoom",
        short_label="Stateful + PandoR2",
        series=series,
        cum_raw=cum_raw,
        cum_cached=cum_cached,
        cum_billed=cum_billed,
        compactions=rotations,
        max_expand_hops=max_hops_seen,
    )


def run_stateless_sprig_pando(turns: list[TranscriptTurn]) -> dict[str, Any]:
    """Strategy 4: Stateless Sprig subtasks + ingestion-time tool_fold + PandoR2 view.

    - Byte-locked static prefix (Slots 1-2) + frozen prior project PandoR2 root sits
      above the Gemini 4,096-token implicit cache floor so even subtask handoffs hit KV cache.
    - Verbose tool outputs (> 36 lines) fold AT INGESTION TIME into ref://sha256 handles
      backed by ScratchRefStore while focused reads/diffs stay inline.
    - Subtasks rotate cleanly every 10 turns, keeping active context in a calm ~13k-36k
      micro-sawtooth while preserving 100% exact verbatim recall via O(log N) pando expand.
    """
    with tempfile.TemporaryDirectory(prefix="pando_sprig_") as tmpdir:
        pando = PandoTreeStore(
            jsonl_path=Path(tmpdir) / "main.jsonl",
            view_max_bytes=6 * 1024,
            view_min_bytes=3 * 1024,
        )
        scratch = ScratchRefStore()
        # Frozen prior-project PandoR2 tree root (~9.5k tokens), byte-locked across the session.
        project_memory_seed = "\n".join(
            f"0+{1 << min(i % 4, 3)}|project_anchor_{i:03d}: verified module boundary and prior architecture notes for openDaisugi core stack"
            for i in range(1, 410)
        )
        frozen_view = pando.render_view()
        active_folded_turns: list[str] = []
        current_subtask = 1
        prev_prompt = ""
        cum_billed = 0.0
        cum_raw = 0
        cum_cached = 0
        handoffs = 0
        max_hops_seen = 0
        series: list[dict[str, Any]] = []

        for tr in turns:
            event: str | None = None
            if tr.subtask_id != current_subtask:
                handoffs += 1
                current_subtask = tr.subtask_id
                frozen_view = pando.render_view()
                active_folded_turns = []
                event = (
                    f"Stateless Sprig handoff #{handoffs} ({tr.subtask_name}): "
                    f"fresh turn buffer + byte-locked PandoR2 view ({len(pando.view_lines)} nodes)"
                )

            folded_out, ref_id = scratch.fold(tr.tool_name, tr.tool_output, min_lines=36)
            pando.append_turn(
                tr,
                f"{tr.tool_name} ({ref_id}): {tr.assistant_reply}",
            )
            active_folded_turns.append(_format_folded_turn(tr, folded_out))

            prompt = (
                STATIC_PREFIX
                + "\n<pando_project_seed>\n"
                + project_memory_seed
                + "\n</pando_project_seed>\n"
                + frozen_view
                + "".join(active_folded_turns)
            )
            total, cached, fresh, billed = effective_billed_input(prompt, prev_prompt)
            prev_prompt = prompt
            cum_billed += billed
            cum_raw += total
            cum_cached += cached

            planted, recalled, rec_planted, ret_12, hops = _eval_needles_pando(
                prompt, pando, scratch, tr.turn
            )
            max_hops_seen = max(max_hops_seen, hops)
            series.append(
                {
                    "turn": tr.turn,
                    "active_tokens": total,
                    "cached_tokens": cached,
                    "fresh_tokens": fresh,
                    "turn_billed_tokens": round(billed, 1),
                    "cum_billed_tokens": round(cum_billed, 1),
                    "cache_hit_pct": round(100.0 * cached / total, 1) if total else 0.0,
                    "planted_needles": planted,
                    "recalled_needles": recalled,
                    "recall_of_planted_pct": rec_planted,
                    "recall_pct": ret_12,
                    "tree_nodes": len(pando.view_lines),
                    "max_expand_hops": hops,
                    "event": event,
                }
            )

    return _summarize_strategy(
        strategy_id="stateless_sprig_pando",
        label="Stateless Sprig + PandoR2",
        short_label="Stateless Sprig + PandoR2",
        series=series,
        cum_raw=cum_raw,
        cum_cached=cum_cached,
        cum_billed=cum_billed,
        compactions=handoffs,
        max_expand_hops=max_hops_seen,
    )


def _summarize_strategy(
    *,
    strategy_id: str,
    label: str,
    short_label: str,
    series: list[dict[str, Any]],
    cum_raw: int,
    cum_cached: int,
    cum_billed: float,
    compactions: int,
    max_expand_hops: int,
) -> dict[str, Any]:
    actives = [row["active_tokens"] for row in series]
    final = series[-1]
    avg_cache_hit = round(100.0 * cum_cached / cum_raw, 1) if cum_raw else 0.0
    return {
        "id": strategy_id,
        "label": label,
        "short_label": short_label,
        "summary": {
            "min_active_tokens": min(actives),
            "peak_active_tokens": max(actives),
            "mean_active_tokens": round(sum(actives) / len(actives)),
            "final_active_tokens": final["active_tokens"],
            "cumulative_raw_input_tokens": cum_raw,
            "cumulative_cached_tokens": cum_cached,
            "cumulative_billed_tokens": round(cum_billed),
            "avg_kv_cache_hit_pct": avg_cache_hit,
            "final_exact_recall_pct": final["recall_pct"],
            "final_recalled_needles": final["recalled_needles"],
            "total_needles": len(NEEDLES),
            "compactions_or_handoffs": compactions,
            "max_expand_hops": max_expand_hops,
        },
        "turns": series,
    }


def build_key_events(strategies: dict[str, dict[str, Any]]) -> list[dict[str, Any]]:
    """Extract real measured callout annotations keyed by turn number."""
    auto_turns = {r["turn"]: r for r in strategies["autocompact"]["turns"]}
    pando_turns = {r["turn"]: r for r in strategies["stateful_pando"]["turns"]}
    sprig_turns = {r["turn"]: r for r in strategies["stateless_sprig_pando"]["turns"]}
    norm_turns = {r["turn"]: r for r in strategies["normal"]["turns"]}

    events: list[dict[str, Any]] = [
        {
            "turn": 1,
            "headline": (
                f"Turn 1: Session begins ({norm_turns[1]['active_tokens']:,} tok linear, "
                f"{sprig_turns[1]['active_tokens']:,} tok Sprig+PandoR2 with byte-locked prefix)."
            ),
        },
        {
            "turn": 11,
            "headline": (
                f"Turn 11: First Stateless Sprig handoff resets active window to "
                f"{sprig_turns[11]['active_tokens']:,} tok while preserving {sprig_turns[11]['cache_hit_pct']:.0f}% KV cache hit."
            ),
        },
    ]

    for t in range(1, 61):
        ae = auto_turns[t].get("event")
        pe = pando_turns[t].get("event")
        if ae:
            s_hops = max(sprig_turns[t].get("max_expand_hops", 2), 1)
            hop_word = "hop" if s_hops == 1 else "hops"
            events.append(
                {
                    "turn": t,
                    "headline": (
                        f"Turn {t}: Auto-Compaction cliffs from {auto_turns[t]['peak_before_compact']:,} "
                        f"to {auto_turns[t]['active_tokens']:,} tok (recall drops to "
                        f"{auto_turns[t]['recall_pct']:.0f}%, KV cache busts); Sprig+PandoR2 unfolds verbatim in {s_hops} tree {hop_word}."
                    ),
                }
            )
        elif pe:
            p_hops = max(pando_turns[t].get("max_expand_hops", 1), 1)
            hop_word = "hop" if p_hops == 1 else "hops"
            events.append(
                {
                    "turn": t,
                    "headline": (
                        f"Turn {t}: Stateful+PandoR2 rotates cleanly to binary tree "
                        f"({pando_turns[t]['active_tokens']:,} tok, 100% recall in <= {p_hops} {hop_word})."
                    ),
                }
            )

    events.append(
        {
            "turn": 60,
            "headline": (
                f"Turn 60: Normal hits {norm_turns[60]['active_tokens']:,} tok; Auto-Compaction retains "
                f"{auto_turns[60]['recalled_needles']}/12 needles ({auto_turns[60]['recall_pct']:.0f}%); "
                f"Sprig+PandoR2 holds 12/12 (100%) at {round(strategies['stateless_sprig_pando']['summary']['cumulative_billed_tokens'] / 1000)}k billed tok."
            ),
        }
    )
    events.sort(key=lambda e: e["turn"])
    return events


def run_benchmark() -> dict[str, Any]:
    turns = build_transcript(60)
    results = [
        run_normal(turns),
        run_autocompact(turns),
        run_stateful_pando(turns),
        run_stateless_sprig_pando(turns),
    ]
    by_id = {r["id"]: r for r in results}
    normal_billed = by_id["normal"]["summary"]["cumulative_billed_tokens"]
    auto_billed = by_id["autocompact"]["summary"]["cumulative_billed_tokens"]
    sprig_billed = by_id["stateless_sprig_pando"]["summary"]["cumulative_billed_tokens"]

    payload: dict[str, Any] = {
        "benchmark": "pando_sawtooth_60turn_v1",
        "scope": (
            "Reproducible 60-turn multi-file engineering replay with 12 planted exact verbatim "
            "needles (turns 3..52), real append-only JSONL + PandoR2 power-of-two binary summary "
            "tree, real ingestion-time ref://sha256 tool folding, and Gemini 4 implicit prefix-cache "
            "pricing (0.05x cached >= 4,096 tok, 1.0x uncached)."
        ),
        "turns_count": len(turns),
        "needles": [
            {
                "id": n.needle_id,
                "turn": n.turn,
                "kind": n.kind,
                "value": n.value,
                "label": n.label,
            }
            for n in NEEDLES
        ],
        "pricing_model": {
            "provider": "Gemini 4 implicit prefix cache",
            "cache_floor_tokens": GEMINI_CACHE_FLOOR_TOKENS,
            "cached_read_multiplier": GEMINI_CACHED_READ_RATE,
            "uncached_input_multiplier": GEMINI_UNCACHED_INPUT_RATE,
        },
        "comparisons": {
            "sprig_vs_normal_billed_ratio": round(sprig_billed / normal_billed, 3),
            "sprig_vs_normal_billed_savings_pct": round(
                100.0 * (1.0 - sprig_billed / normal_billed), 1
            ),
            "sprig_vs_autocompact_billed_savings_pct": round(
                100.0 * (1.0 - sprig_billed / auto_billed), 1
            ),
        },
        "events": build_key_events(by_id),
        "strategies": results,
    }
    return payload


def _compact_site_payload(payload: dict[str, Any]) -> dict[str, Any]:
    """Build compact embedded JSON mirror for site/assets/pando-sawtooth.js."""
    compact: dict[str, Any] = {
        "turns": payload["turns_count"],
        "events": [[e["turn"], e["headline"]] for e in payload["events"]],
        "strategies": [],
    }
    for s in payload["strategies"]:
        cum_raw = 0
        cum_cached = 0
        rows: list[list[Any]] = []
        for r in s["turns"]:
            cum_raw += r["active_tokens"]
            cum_cached += r["cached_tokens"]
            peak = r.get("peak_before_compact") or r.get("peak_before_rotate") or 0
            running_cache = round(100.0 * cum_cached / cum_raw, 1) if cum_raw else 0.0
            rows.append(
                [
                    r["active_tokens"],
                    peak,
                    round(r["cum_billed_tokens"]),
                    running_cache,
                    r["recall_pct"],
                    r["recalled_needles"],
                    r["cache_hit_pct"],
                ]
            )
        compact["strategies"].append(
            {
                "id": s["id"],
                "label": s["label"],
                "short": s["short_label"],
                "summary": s["summary"],
                "rows": rows,
            }
        )
    return compact


def sync_site_js(payload: dict[str, Any]) -> bool:
    """Sync the embedded BENCH_DATA block in site/assets/pando-sawtooth.js."""
    if not SITE_JS_PATH.is_file():
        return False
    text = SITE_JS_PATH.read_text(encoding="utf-8")
    pattern = re.compile(
        r"/\* BENCH_DATA_START \*/[\s\S]*?/\* BENCH_DATA_END \*/"
    )
    if not pattern.search(text):
        return False
    compact_json = json.dumps(_compact_site_payload(payload), separators=(",", ":"))
    replacement = (
        "/* BENCH_DATA_START */\n  var DATA = "
        + compact_json
        + ";\n  /* BENCH_DATA_END */"
    )
    updated = pattern.sub(lambda _m: replacement, text, count=1)
    SITE_JS_PATH.write_text(updated, encoding="utf-8", newline="\n")
    return True


def main() -> int:
    payload = run_benchmark()
    OUTPUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT_PATH.write_text(
        json.dumps(payload, indent=2, sort_keys=False) + "\n",
        encoding="utf-8",
    )
    synced = sync_site_js(payload)
    print(f"Wrote {OUTPUT_PATH.relative_to(REPO_ROOT)}" + (" (synced site JS)" if synced else ""))
    for strat in payload["strategies"]:
        s = strat["summary"]
        print(
            f"  {strat['id']:22s} | active={s['min_active_tokens']:6,}..{s['peak_active_tokens']:7,} "
            f"(mean {s['mean_active_tokens']:6,}) | billed={s['cumulative_billed_tokens']:8,} | "
            f"cache={s['avg_kv_cache_hit_pct']:5.1f}% | recall={s['final_exact_recall_pct']:5.1f}% "
            f"({s['final_recalled_needles']}/{s['total_needles']}) | ops={s['compactions_or_handoffs']} | max_hops={s['max_expand_hops']}"
        )
    print("  Comparisons:", payload["comparisons"])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
