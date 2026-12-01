# Harness Context-Window Limits & Stateless Zoom-Compaction Policy (December 2026)

> **Date:** December 2026  
> **Owner:** `harness-compaction-study`  
> **Scope:** Cross-harness study of 2025-2026 context-length defaults, auto-compaction triggers, tool-result pruning, and prompt-cache economics across five production coding harnesses, followed by the wire/model-aware stateless zoom-compaction policy for **Sprig + Pando** (`harness/sprig` and `docs/architecture/GRAND_UNIFICATION_V1.md`).  
> **Builds on:** [harnesses-2026-09-28.md](harnesses-2026-09-28.md), [token-saving-landscape-2026-08.md](token-saving-landscape-2026-08.md), [token-saving-landscape-mapping.md](token-saving-landscape-mapping.md), [GRAND_UNIFICATION_V1.md](../architecture/GRAND_UNIFICATION_V1.md), [ADR-0038](../adr/0038-sprig-carries-pando.md), and [pando/README.md](../../../pando/README.md).

---

## Executive Verdict

Production coding harnesses in 2025-2026 still treat an agent session as a single growing linear transcript, then rescue it with an emergency lossy summary once utilization nears a ceiling. That pattern fails on three fronts at once:

1. **Context rot arrives far below the advertised window.** Non-lexical retrieval and multi-hop reasoning degrade sharply past 32K-128K tokens (Chroma 2025, NoLiMa, RULER). Because of this, Anthropic lowered Claude Code's default auto-compact threshold on 1M-context models to **400K tokens** (~367K trigger), and Google Antigravity auto-compacts Gemini 1M sessions into checkpoints well below 1M (commonly ~140K-256K).
2. **Retroactive compaction and mid-stream pruning break prompt caching.** Provider prompt caching is the single largest cost lever: cached reads cost **0.05x** on Gemini 4 (95% discount above 4,096 tokens, implicit, zero storage fee) and **0.10x** on Anthropic (90% discount, 1.25x 5-minute write). Rewriting or deleting earlier turns mid-session forces a full cache re-write downstream, which explains why aggressive tool-output compression cut tokens by 38.4% while *raising* billed cost by 6.8% in empirical measurement ([arXiv:2607.12161](https://arxiv.org/abs/2607.12161)).
3. **Hard artificial ceilings break legitimate single-shot frontier work.** Clamping `gemini-4-neon` (native 1,048,576-token window) to 150K or 400K rejects valid whole-repo audits, massive git diffs, and multi-image multimodal batches.

**The Sprig + Pando solution decouples working discipline from hard admission ceilings.** Instead of letting one linear chat bloat to 80% and then performing lossy surgery, Sprig runs **short, stateless, append-only task loops** anchored by a **frozen KV-locked prefix** (Pando logarithmic view + minimal system prompt + lazy skill index + sorted tool schemas), folds verbose tool outputs **at ingestion time** into content-addressed `ref://sha256:...` pointers with lossless `expand_ref`, and commits finished runs to **Pando's append-only verbatim log + power-of-two binary summary tree** (Taelin OptMem/OptChat lineage) with $O(\log N)$ reversible `zoom`. Routine turns stay razor-sharp in the **32K-64K** working band with near-100% static prefix cache hits, while **`gemini-4-neon` keeps its full `1,000,000`-token hard ceiling** for genuine large single-shot inputs and never loses a single byte of verbatim history.

---

## 1. Ground Truth from Prior Workshop Research

Four verified findings from openDaisugi's existing research constrain every compaction decision:

- **Harnesses win on cost, cache discipline, safety, and recovery, not loop complexity.** Across eleven production harnesses (arXiv:2609.00006; arXiv:2607.22585), changing the harness with the model held fixed moved tokens per solved task by **up to 40x** while pass rate moved only **0-8 percentage points** ([harnesses-2026-09-28.md](harnesses-2026-09-28.md)).
- **Caching beats every other token-saving lever.** Provider prompt caching delivers **90-95% discounts** on repeated prefixes and breaks even after 1-2 reads, beating model routing (~25-40% real production savings) and prompt compression ([token-saving-landscape-2026-08.md](token-saving-landscape-2026-08.md)). On Gemini 4 (`gemini-4-neon`), implicit caching applies automatically above **4,096 tokens** at **0.05x read** (95% off) with zero storage fee and a 5-minute minimum TTL (1.25x write surcharge on explicit/predicted write retention).
- **Fewer tokens can raise billed cost.** Aggressive mid-loop compression can add extra turns or bust warm caches, making total cost go up (`r = 0.15` correlation between token reduction and cost reduction in arXiv:2607.12161; RTK raised OpenCode/DeepSeek cost by 5% by inducing extra turns). The sole valid metric is **billed cost per verified solved task** with quality held constant ([token-saving-landscape-mapping.md](token-saving-landscape-mapping.md)).
- **Context pressure hurts small windows sharply and hurts large windows via attention dilution.** On a tight 20,480-token window (Yuj harness, arXiv:2608.26218), shortening old tool results lifted SWE-bench Verified fail-to-pass from 28% to 49%; at 262,144 tokens, raw pass-rate gain vanished (-0.3 pp). Yet long-context benchmarks show real silent drift: on NoLiMa, 11 of 13 frontier models fell below half their short-context accuracy by 32K tokens on non-lexical reasoning, and Chroma's 2025 "Context Rot" study measured monotonic quality drop as irrelevant tool noise accumulated.

---

## 2. Comparative Study of Five Production Harnesses (2025-2026)

Data below combines live local inspection of installed binaries (`claude 2.1.346`, `agy 1.5.30`, `pi 1.10.0` local `docs/compaction.md` and `docs/session-format.md`, `codex-cli 0.177.4`) with 2025-2026 official documentation and source audits.

### 2.1 Claude Code (`claude 2.1.346`)

- **Context-Length Defaults & 200K vs 1M Policy:**
  - Models with 200K windows compact once active context nears `200K - buffer` (~155K-167K).
  - For native 1M-context models (Opus 4.6/4.7, Sonnet 5/5.5, Haiku 5.5), Anthropic lowered the default auto-compact window to **400K tokens** (triggering near ~367K) to avoid reasoning degradation and latency spikes deep in the 1M window.
  - Users can raise or lower the ceiling explicitly via CLI `--autocompact <auto|tokens>` (verified on local `claude --help`: minimum `100k`), interactive `/autocompact 1m` or `/autocompact 500k`, `autoCompactWindow` config, `CLAUDE_CODE_AUTO_COMPACT_WINDOW`, or `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` (clamped by `Math.min`, so the percentage override can only trigger *earlier*, never later than the default limit).
- **Compaction Buffer & Output Reservation:**
  - Reserves an `AUTOCOMPACT_BUFFER` (~33K tokens in recent builds, down from ~45K historically) so the summarization call has space to complete without overflowing.
  - `CLAUDE_CODE_MAX_OUTPUT_TOKENS` (default ~32K) shares the same total window budget; inflating max output shrinks usable input headroom.
- **Microcompact (Dual-Path Tool-Result Clearing):**
  - **Warm-cache path:** Uses server-side `cache_edits` (Anthropic Context Editing API) to clear stale tool outputs inside the cached prefix without invalidating downstream KV cache blocks.
  - **Cold-cache path:** After idle TTL expiry, replaces old tool outputs locally with `[Old tool result content cleared]` stubs.
  - **Known failure mode:** Silent clearing of tool results can drop state fetched from MCP memory servers without notifying the model or user. Manual controls include `/context` (token breakdown), `/rewind` ("Summarize from here" / "Summarize up to here"), and `/clear`.
- **Prompt Caching:** Explicit `cache_control: {"type": "ephemeral"}` breakpoints on static system prompt, `CLAUDE.md`, tools, and rolling history (0.1x read, 1.25x 5-min write, 2x 1-hr write; min 1,024 tokens on Haiku, 2,048 on Sonnet/Opus). Reloads `CLAUDE.md` and active skills post-compaction.

### 2.2 Antigravity (`agy 1.5.30`)

- **Gemini 1M Window Handling & Auto-Compaction:**
  - Runs Gemini 1M-window models natively, yet proactively auto-compacts long sessions into **summary checkpoints** well before 1M (commonly reported around ~140K-256K depending on CLI/app build) to hold reasoning sharpness and latency steady.
- **Manual Compaction & Checkpoints:**
  - Interactive `/compact` (compact-and-stop) and `/compact <follow-up instructions>` (compact-and-continue) replace earlier turns with a checkpoint summary.
  - `/context` accounts for the **Checkpoint Buffer** separately from the active working grid so checkpoint overhead does not distort active usage percentages.
  - `/rewind` (or `/undo`) rolls back to earlier conversation states or checkpoints if compaction drops needed detail.
  - Offline disk maintenance (verified on local `agy conversations compact --help`): `agy conversations compact [--dry-run] [--undo] [--delete-backups]` shrinks idle saved conversations on disk while preserving pre-compact backups for rollback.
- **Prompt Caching & Persistent Wire:**
  - Relies on Gemini's automatic implicit prefix caching (95% discount above 4,096 tokens on Gemini 4).
  - In `sprig --wire agy`, Sprig keeps one persistent `--input-format stream-json --output-format stream-json` child process inside a deterministic 0700 neutral directory (`stableNeutralDir`), sending only incremental tool results across turns while locking out built-in `agy` tools via `--settings`.

### 2.3 Pi (`pi-coding-agent 1.10.0`, Mario Zechner / `earendil-works/pi`)

Verified directly from installed local documentation (`pi 1.10.0`, `docs/compaction.md` and `docs/session-format.md`):

- **Minimal Loop & Tree-Structured Sessions:**
  - Stores all session history in a single append-only JSONL file as a **parent-pointer tree** (`id`, `parentId`), never deleting abandoned branches. `/tree` jumps to any node and forks cleanly.
- **Exact Compaction Trigger & Tail Policy:**
  - Auto-compacts when `contextTokens > contextWindow - reserveTokens`.
  - Built-in defaults (`~/.pi/agent/settings.json` or `.pi/settings.json`):
    - `compaction.enabled = true`
    - `compaction.reserveTokens = 16384`
    - `compaction.keepRecentTokens = 20000`
  - **Per-model overrides (`compaction.modelOverrides`):** Keyed by exact `provider/modelId`. Official doc example sets `reserveTokens: 400000` on a 1M model so compaction fires at 600K while retaining 20K recent tokens.
  - **Cut-point discipline:** Walks backward to `keepRecentTokens`, cutting only at valid boundaries (user, assistant, bash execution, custom/branch-summary messages), **never** at a tool result. When a single user-message span exceeds `keepRecentTokens`, Pi generates two summaries (earlier history + turn prefix) and merges them.
  - **Overflow recovery:** Checks between turns (`prepareNextTurn`) and supports one automatic compact-and-retry attempt on provider overflow or early `stopReason: "length"`.
- **Structured Summary & Cache Hygiene:**
  - Emits fixed Markdown sections (`Goal`, `Constraints & Preferences`, `Progress`, `Key Decisions`, `Next Steps`, `Critical Context`) plus cumulative `<read-files>` and `<modified-files>` tags.
  - During serialization for summarization, thinking blocks are omitted and tool results are truncated to **2,000 characters**.
  - **Explicitly disables prompt-cache writes on one-off summarization requests** so throwaway summary calls never pay write surcharges.
  - On `/tree` branch switches, optionally writes a `BranchSummaryEntry` summarizing the abandoned branch from the deepest common ancestor.
- **Extension Hooks:** `session_before_compact`, `session_compact_failed`, and `session_before_tree` let TypeScript extensions cancel default compaction or supply custom summary engines.

### 2.4 OpenCode (`anomalyco/opencode`, TS/Go Harness)

- **Provider-Aware Overflow Check (`compaction.ts`):**
  - Computes `count = tokens.input + tokens.cache.read + tokens.output` against `usable = model.limit.context - Math.min(model.limit.output, OUTPUT_TOKEN_MAX)` (where `OUTPUT_TOKEN_MAX = 32_000`) minus configurable `compaction.reserved` (commonly `16384` in v1 syntax, or `buffer: "20%"` + `keep.tokens: 15000` in v2 syntax).
  - Supports `compaction.auto: true` and manual `/compact` or `/summarize`.
- **Two-Stage Pruning (`compaction.prune: true`):**
  - Before invoking a full LLM summary, `SessionCompaction.prune()` walks backward over tool outputs using two hardcoded constants:
    - `PRUNE_PROTECT = 40_000` (recent tool-output token window protected from pruning)
    - `PRUNE_MINIMUM = 20_000` (minimum reclaimable tokens required before mutating history)
  - Replaces older tool outputs in-place with `[Old tool result content cleared]`.
- **Documented Failure Modes (GitHub Issues `#16285`, `#21208`):**
  - Hardcoded `PRUNE_PROTECT = 40_000` prunes aggressively and prematurely on 1M-window models, discarding file contents from only a few turns earlier.
  - Self-hosted local models with small `max_tokens` (e.g., 4,096) fail with "compaction summary reached the output token limit" when summarizing near capacity.
  - In-place clearing of older tool results mutates the prompt prefix on providers without server-side `cache_edits`, invalidating downstream KV caches.

### 2.5 OpenAI Codex CLI (`codex-cli 0.177.4`)

- **Stateless Requests & Config-Driven Ceilings (`~/.codex/config.toml`):**
  - Sends stateless full-history requests (avoiding `previous_response_id`) to satisfy Zero Data Retention (ZDR), making exact prefix cache hits mandatory to keep cost linear instead of quadratic.
  - `model_context_window`: Catalog-driven per model (e.g., `272000` standard profile, scaling up for larger windows).
  - `effective_context_window_percent`: Default **`95`** (reserving 5% headroom against hard overflow).
  - `model_auto_compact_token_limit`: Default ~**90%** of usable input window; configurable directly in `config.toml` (with optional `model_auto_compact_token_limit_scope = "body_after_prefix"` to prevent repeat compaction loops).
  - `tool_output_token_limit`: Ingestion-time hard cap (commonly tuned around `8000` tokens) that truncates bulky shell/grep output *before* it enters conversation history.
- **Server-Side & Standalone Compaction (`/v1/responses/compact`):**
  - Supports both explicit `POST /v1/responses/compact` and inline `context_management` with `compact_threshold`.
  - Returns an **encrypted, opaque compaction item** that preserves latent model state in far fewer tokens than plain-text summarization.
  - **Tradeoff:** High compression density, but zero human inspectability, zero reversibility back to raw text via the item itself, and strict vendor lock-in (cannot be replayed across Gemini, Claude, or local models).
- **Prompt Caching:**
  - Automatic prefix caching (50-90% discount above 1,024 tokens; GPT-5.6+ adds 1.25x cache-write pricing).
  - Uses a conversation-scoped `prompt_cache_key` (derived from thread ID) for sticky routing and `configuration_update` items to alter reasoning effort mid-session without rewriting the cached history prefix.

### 2.6 Five-Harness Comparison Matrix

| Harness | Default Ceiling / Trigger | Tool-Output Control | Compaction Mechanism & Reversibility | Prompt-Cache Strategy | Primary Failure Mode |
|---|---|---|---|---|---|
| **Claude Code** (`2.1.346`) | 200K models: ~167K (~33K buffer); 1M models: **400K default** (~367K trigger), overrideable via `--autocompact` up to 1M | Dual-path **microcompact**: server `cache_edits` when warm, local stub clearing when cold | Lossy structured LLM summary + reload `CLAUDE.md`; `/rewind` can roll back in-session | Explicit `ephemeral` breakpoints (0.1x read / 1.25x write); warm `cache_edits` avoids bust | Silent amnesia of MCP tool results; 400K default artificially caps 1M reads unless overridden |
| **Antigravity (`agy` `1.5.30`)** | Native 1M Gemini window; auto-compacts into checkpoints early (~140K-256K reported) | Checkpoint buffer tracked separately in `/context`; disk compaction via `agy conversations compact` | Checkpoint summary (`/compact`, `/compact <msg>`); reversible via `/rewind` or `--undo` backups | Implicit Gemini prefix cache (0.05x read >= 4,096 tok); persistent `stream-json` | Auto-checkpointing fires early on long threads; opaque checkpoint prose cannot zoom selectively |
| **Pi** (`1.10.0`) | `contextWindow - 16,384` default; per-model `modelOverrides` (e.g. `reserveTokens: 400000` on 1M) | Truncates tool results to **2,000 chars** only during summary serialization (not live turns) | Tree JSONL (`CompactionEntry` + `BranchSummaryEntry`); keeps `20,000` recent tail; old nodes remain in JSONL but cannot be zoomed natively | Disables cache writes on one-off summary calls; static prefix preserved until compaction cut | Compaction still rewrites active prefix and invalidates downstream KV cache; live tool bloat unchecked until trigger |
| **OpenCode** | `context - min(output, 32K) - reserved` (16K or 20% buffer) | **Retroactive `prune()`**: protects `40,000` recent tokens, prunes if `>= 20,000` freed | Lossy LLM summary (`compaction.auto`) + in-place tool stub replacement | Provider-dependent; in-place `prune()` mutates earlier turns | Fixed 40K protect window drops recent context on 1M models; retroactive pruning busts non-Anthropic KV caches |
| **Codex CLI** (`0.177.4`) | `95%` effective window (`272K` typical profile); auto-compact ~`90%` (`model_auto_compact_token_limit`) | **Ingestion-time cap**: `tool_output_token_limit` (e.g. `8,000` tok) truncates before history entry | Server-side `/v1/responses/compact` produces **encrypted opaque compaction item** | Stateless ZDR resend + thread-scoped `prompt_cache_key` + `configuration_update` items | Opaque encrypted state is uninspectable, non-reversible, and vendor-locked; ingestion truncation is lossy |
| **Sprig + Pando (Target)** | **Hard ceiling = native window (`1,000,000` on `gemini-4-neon`)**; stateless working target **32K-64K** | **Ingestion-time lossless `tool_fold`** (`ref://sha256:...` + `expand_ref`) + visual `MM-ContextFold` | **Zero mid-run lossy rewrite**: frozen Pando logarithmic view + async power-of-two binary tree (`zoom`/`expand` to exact bytes) | **Byte-locked Slots 0-2** (`prefixGuard` SHA-256 + `SanitizeStaticPrefix`), strictly append-only Slot 3..N | Requires disciplined task boundaries and async `pando tend` hygiene so unbuilt nodes do not pile up |

---

## 3. Architectural Synthesis: Stateful Linear Compaction vs. Sprig + Pando Stateless Zoom-Compaction

### 3.1 Why Stateful Linear Compaction Has a Structural Ceiling

Every mainstream harness above inherits the same flaw: **it conflates durable memory with the active turn buffer.**

```text
STATEFUL LINEAR HARNESS (Claude Code / OpenCode / Codex / Pi default)
[System + Tools] -> [Turn 1..40 raw + noisy logs] --(hits 80-90%)--> [DESTRUCTIVE SUMMARY] -> [Turn 41..]
                          ^                                                ^
                 attention dilution                              prefix mutated: KV cache bust
                 + quadratic resend                              + irreversible fact/constraint loss
```

Even with server-side tricks (`cache_edits` or `/responses/compact`), a linear transcript faces an unsolvable tension:
- **Wait until 80-90% of 1M tokens** and you pay attention dilution, high prefill latency, and 400K-900K token resends on every minor tool step.
- **Compact early (e.g. every 40K-150K tokens)** and you repeatedly bust downstream KV caches, burn extra summary turns, compound "summary of a summary" drift (governance decay where constraints silently disappear), and reject legitimate 300K-800K single-shot inputs.

### 3.2 How Sprig + Pando Breaks the Tradeoff

Sprig + Pando splits context into **three orthogonal layers** with completely different lifecycles:

```text
SPRIG STATELESS LOOP + PANDO REVERSIBLE BINARY SUMMARY TREE
+-------------------------------------------------------------------------+
| LAYER 1: FROZEN KV-LOCKED PREFIX (Slots 0-2, SHA-256 asserted per turn) |
|  Slot 0: Pando Logarithmic View (64-128 KiB sawtooth, frozen for run)   |
|  Slot 1: Minimal System Prompt + Lazy Skill Index (~25 tok/skill)       |
|  Slot 2: Lexicographically Sorted, Compact Tool Schemas (incl. zoom,    |
|          recall, date, expand_ref)                                      |
+-------------------------------------------------------------------------+
| LAYER 2: APPEND-ONLY STATELESS TURN BUFFER (Slot 3..N, target 32K-64K)  |
|  - Never mutates earlier turns in place -> 100% monotonic KV hits       |
|  - Verbose tool output folded AT INGESTION -> ref://sha256:<12hex>      |
|  - Volatile metadata (FreeHandMeter, TurnMeta) appended STRICTLY AT TAIL|
|  - Hard ceiling stays 1,000,000 on gemini-4-neon for big 1-shot inputs  |
+-------------------------------------------------------------------------+
| LAYER 3: LOSSLESS VERBATIM LOG + BINARY SUMMARY TREE (PandoR2 + Willow) |
|  - main/YYYY-MM-DD.jsonl: append-only exact messages & tool summaries   |
|  - tree/YYYY-MM-DD.jsonl: power-of-two nodes (0+1, 0+2, 0+4, 0+8 ...)   |
|  - Async `pando tend` runs BETWEEN sessions on cheap/local model        |
|  - Any summary node unfolds reversibly via `mcp__pando__zoom` in O(logN)|
+-------------------------------------------------------------------------+
```

#### Property 1: Prefix-Stable KV Caching by Construction
In `harness/sprig`, four components already enforce prefix immutability:
1. **`pando.go` (ADR-0038):** Loads the store's rendered view (`<= pando.ContextMax`, 128 KiB view + 32 KiB recent tail = 160 KiB max, ~32K-40K tokens) **once at run start** into Slot 0. Because `pando tend` runs out-of-band between sessions, Slot 0 is byte-identical on turns `1..N`.
2. **`prefix_lock.go` & `prefix_stability.go`:** `SanitizeStaticPrefix` strips RFC3339 timestamps, UUIDs, PIDs, turn counters, and ephemeral `/tmp/...` paths from the static prefix and moves them via `SplitStaticDynamicPrompt` into a `[run-context]` tail block. `CompactExtraToolDefs` sorts MCP/extra tool schemas lexicographically. `stableNeutralDir()` eliminates random per-run working directory paths.
3. **`prefix_cache.go`:** `ComputePrefixHash(model, system, tools)` hashes Slots 0-2 with canonical JSON key sorting on every turn; `StrictPrefixAssert` fails closed with `ErrPrefixCacheDrift` if any code change introduces prefix drift.
4. **`freehand.go`:** Injects dynamic turn/budget telemetry (`[freehand-meter]`) strictly at the tail of tool results, never in the system header.

**Cache economics proof (why ingestion-time folding beats retroactive pruning):**
On `gemini-4-neon`, implicit cached input reads cost **0.05x** while fresh input costs **1.0x** (and predicted cache write is **1.25x**): a **20x-25x** penalty for invalidating a cached block. Suppose turn 12 has a 60K-token cached prefix and a retroactive pruner (OpenCode style) clears 15K tokens from turn 3:
- **Without retroactive rewrite (keep append-only):** Turns 13-16 pay `60K * 0.05 = 3K` effective tokens/turn = **12K** total.
- **With retroactive rewrite at turn 3:** Turn 13 busts the cache from turn 3 onward (~45K rewritten at `1.0x-1.25x` = **45K-56.25K** effective tokens), then turns 14-16 pay `45K * 0.05 = 2.25K`/turn. Total = **51.75K-63K**, which is **4.3x-5.25x MORE expensive** than doing nothing!
- **With Sprig's ingestion-time `tool_fold.go`:** That 15K-token noisy log is folded *before* turn 3 is ever sent to the model (shrinking to ~600 tokens of head + tail + hard errors + `ref://sha256:...`), so turns 4-16 pay `45.6K * 0.05 = 2.28K`/turn with **zero cache invalidations** AND **zero information loss** (the model calls `expand_ref` only if it needs an omitted line range).

#### Property 2: Reversible Logarithmic Zoom (Taelin OptMem/OptChat in Pando)
Unlike Claude Code's flat summary, Pi's linear `CompactionEntry`, or Codex's opaque encrypted blob, Pando (`internal/pando/view.go`, `chat.go`, `compactor.go`) implements Victor Taelin's reversible binary summary tree:
- **Exact source never dies:** Every user prompt, assistant reply, and tool summary appends verbatim to `main/YYYY-MM-DD.jsonl`.
- **Power-of-two hierarchical folding:** Level-0 nodes summarize individual messages (`<= 512` bytes, or zero-LLM via `<pando-line>` self-summaries in `sprig --pando-line ask`). Higher levels merge adjacent pairs (`0+2`, `0+4`, `0+8`, ...) asynchronously via `pando tend` using a cheap or local model, attaching deterministic rule-generated metadata headers (`H`: timestamps, speakers, chat IDs) outside the 512-byte cap so dates and identifiers never hallucinate away.
- **Sawtooth view bound:** When `ViewSize()` exceeds `DefaultViewMax` (`128 KiB`), `viewStep` batch-merges the oldest due pairs until `ViewSize() <= DefaultViewMin` (`64 KiB`). This guarantees **O(1) bounded memory footprint** regardless of whether a project has 50 messages or 500,000 messages, with recent messages shown at high resolution and older epochs compressed logarithmically.
- **On-demand lossless recovery:** If a summary node (`0+16|...`) mentions an old architectural decision, flag name, or error trace, Sprig calls `mcp__pando__zoom` (or `mcp__pando__recall` using Pando's zero-model 4096-dim BLAKE2b lexical index, or `mcp__pando__date`) to descend the tree back to exact verbatim bytes.

#### Property 3: Full 1M Frontier Headroom Without Paying the 1M Tax on Routine Turns
Decoupling the **working target** from the **hard ceiling** solves the 400K-vs-1M dilemma that Claude Code and OpenCode struggle with:
- **Routine multi-turn coding / swarm turns:** Stateless task invocations start with a fresh turn buffer + frozen Pando view (~8K-35K tokens) + lazy skills (~25 tokens/skill) + ingestion-time `tool_fold`. Typical turns complete inside **16K-64K tokens**, staying right inside the peak-accuracy band before NoLiMa/Context-Rot degradation begins.
- **Genuine big single-shot inputs on `gemini-4-neon`:** When an operator pastes a 300K-token git diff, attaches 12 full-resolution UI screenshots, or runs a whole-repo security audit, Sprig admits the entire input cleanly because `hard_context_ceiling = 1,000,000`. Once the run finishes, `logEnd` writes the concise answer + tool lines to Pando and drops the transient 300K working buffer so the *next* task starts back at ~20K tokens.
- **Long runaway loops:** If a single run drifts past `pando_zoom_fold_trigger` (e.g., `160,000` tokens on `gemini-4-neon`, emitting a non-blocking `soft_compact_advisory`), Sprig surfaces a clean rotation signal (`handoff` to Pando + fresh stateless turn) at the next task boundary rather than mutating the active KV prefix mid-loop. Only at `100%` of `hard_context_ceiling` does `checkContextCeiling` halt fail-closed and flush `BuildContextHandoff` to Pando.

#### Property 4: Multimodal Folding (`MM-ContextFold`) & Cache Nuance
Sprig already implements `FoldVisualHistory` (`context_fold.go`, based on MM-ContextFold `arXiv:2609.23121`) with `DefaultMMFoldAfter = 4`. One important cache interaction must be respected:
- Replacing an image part in turn `t` with a text marker at turn `t+4` **mutates message `t`**, which invalidates cached KV blocks from turn `t` onward.
- **Rule:**
  - On **small/medium windows (`<= 200K`) or local models**, keep `mm_fold_after = 4` (memory pressure dominates cache writes).
  - On **1M Gemini (`gemini-4-neon`) with 95% cache read discounts**, a 1,120-token image read from cache costs only `56` effective tokens/turn; folding it mid-session only pays off if subsequent text after it is small OR if total visual parts exceed a visual budget (`>= 8` images / `> 16K` visual tokens). Therefore, on `gemini-4-neon`, prefer `mm_fold_after = 12` (or fold at stateless session handoff) unless `EstimateVisualTokens(history) > 16_000`.

---

## 4. Recommended Wire & Model-Aware Configuration Table

Ready to wire directly into `harness/sprig/context_ceiling.go` (generalizing `DefaultContextCeilingFor` into `ContextPolicyFor(wire, model)`) and `docs/architecture/GRAND_UNIFICATION_V1.md` Section 3.2.

### 4.1 Parameter Definitions

| Parameter | Meaning & Wiring Target |
|---|---|
| `hard_context_ceiling` | Hard fail-closed single-turn context ceiling (`--max-context-tokens` / `Agent.ContextCeiling`). Emits `context_warning` at 80% and halts with Pando handoff at 100%. Never artificially caps native frontier single-shot capacity. |
| `stateless_working_target` | Ideal per-turn steady-state prompt budget (Pando view + system + active turns) where reasoning stays sharp and pre-rot. Used by Canopy/router telemetry, `FreeHandMeter`, and stateless lead configs (`view_bytes`). |
| `pando_zoom_fold_trigger` | Soft advisory threshold (`--soft-compact-tokens` + Pando `ViewMax`/`ViewMin` sawtooth bytes). Crossing it emits `soft_compact_advisory` to rotate cleanly into a fresh stateless Sprig session backed by Pando zoom at the next milestone, without aborting or busting mid-run KV cache. |
| `tool_output_spill_threshold` | Ingestion-time `ToolFoldOptions` trigger (`MinLines` / max inline bytes before spilling verbatim output to `ScratchRefStore` under `ref://sha256:...` with `expand_ref`, plus late-turn tightening). Applied strictly at append time so prior turns stay immutable. |
| `kv_prefix_lock` | Prefix-cache enforcement policy: `strict` (canonical SHA-256 `StrictPrefixAssert` + `SanitizeStaticPrefix` + sorted `CompactExtraToolDefs` + provider cache mode), `advisory` (log telemetry drift without failing), or `subprocess-neutral` (deterministic `stableNeutralDir` + persistent session where CLI owns wire framing). |

### 4.2 Exact Defaults Per Wire & Model Class

| Wire (`--wire`) | Model Class (Native Window) | `hard_context_ceiling` | `stateless_working_target` | `pando_zoom_fold_trigger` (Soft Advisory / Pando View) | `tool_output_spill_threshold` (Normal / Late Turn) | `kv_prefix_lock` |
|---|---|---|---|---|---|---|
| **`gemini`** *(default)* | **`gemini-4-neon`** (1,048,576) | **`1,000,000`** | `48,000` (band: 24K-64K) | `160,000` tok advisory (`0` if batch/audit); Pando `64-128 KiB` (`ViewMin`/`ViewMax`) | `36` lines / `8 KiB` (late >= turn 6 or >= 64K tok: `18` lines / `4 KiB`); `mm_fold_after = 12` (or `4` if visual > 16K) | **`strict`** (implicit cache >= 4,096 tok, 0.05x read; SHA-256 prefix lock on Slots 0-2) |
| **`gemini`** | **`gemini-4-flash`** (1,048,576) | **`1,000,000`** | `32,000` (band: 16K-48K) | `120,000` tok advisory; Pando `48-96 KiB` | `24` lines / `6 KiB` (late >= turn 4 or >= 40K tok: `14` lines / `3 KiB`); `mm_fold_after = 6` | **`strict`** (implicit cache >= 4,096 tok, 0.05x read; SHA-256 lock) |
| **`anthropic`** | **200K Claude** (`claude-sonnet-4-6`, `haiku-4-5`, 200,000) | **`180,000`** | `36,000` (band: 20K-50K) | `110,000` tok advisory; Pando `48-96 KiB` | `20` lines / `5 KiB` (late >= turn 3 or >= 32K tok: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`strict`** (explicit `ephemeral` breakpoints >= 2,048 tok, 0.1x read; SHA-256 lock) |
| **`anthropic`** | **1M Claude** (`opus-4-6/4-7`, `sonnet-5+`, 1,000,000) | **`950,000`** | `48,000` (band: 24K-64K) | `180,000` tok advisory (beats Claude Code's hard 400K cliff); Pando `64-128 KiB` | `32` lines / `8 KiB` (late >= turn 5 or >= 64K tok: `16` lines / `4 KiB`); `mm_fold_after = 8` | **`strict`** (explicit `ephemeral` breakpoints, 0.1x read; optional 1-hr TTL for long loops) |
| **`openai`** | **Frontier OpenAI / Codex** (272K-400K) | **`240,000`** (or `model_window - 32K`) | `36,000` (band: 20K-48K) | `120,000` tok advisory; Pando `48-96 KiB` | `20` lines / `6 KiB` (late >= turn 3 or >= 36K tok: `12` lines / `3 KiB`); `mm_fold_after = 4` | **`strict`** (automatic prefix cache >= 1,024 tok + stable session `prompt_cache_key`; SHA-256 lock) |
| **`openai`** (`--route local`) | **Local 32K-128K** (Ollama / llama.cpp / vLLM, e.g. Gemma 4 / Qwen3) | **`min(model_ctx - 8192, 64,000)`** (default `24,000` on 32K) | `12,000` (band: 6K-16K) | `16,000` tok advisory (or 65% of ceiling); Pando `16-32 KiB` | `14` lines / `3 KiB` (late >= turn 2 or >= 12K tok: `10` lines / `2 KiB`); `mm_fold_after = 2` | **`strict`** (critical for vLLM/llama.cpp KV prefix reuse; never rewrite prefix) |
| **`agy`** | **Antigravity CLI wire** (`stream-json`, Gemini 1M) | **`1,000,000`** | `48,000` | `140,000` tok advisory (rotates cleanly to Pando *before* `agy` auto-checkpoints); Pando `64-128 KiB` | `30` lines / `8 KiB` (late >= turn 5: `16` lines / `4 KiB`); `mm_fold_after = 8` | **`subprocess-neutral`** (`stableNeutralDir` + single persistent `stream-json` child + locked `--settings`) |
| **`claude-code`** | **Claude CLI wire** (`claude -p`, 200K / 1M) | **`180,000`** (200K) / **`360,000`** (1M default) | `32,000` | `100,000` tok advisory (rotates before CLI auto-compact); Pando `48-96 KiB` | `18` lines / `4 KiB` (late >= turn 3: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`subprocess-neutral`** (`stableNeutralDir` + `--allowedTools ""` + neutral env; no per-run `/tmp` path) |
| **`opencode`** | **OpenCode CLI wire** (`opencode run`) | **`150,000`** (provider-dependent) | `28,000` | `90,000` tok advisory (rotates before OpenCode's `PRUNE_PROTECT=40K` clobbers recent tools); Pando `32-64 KiB` | `18` lines / `4 KiB` (late >= turn 3: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`subprocess-neutral`** (`stableNeutralDir` + `opencodeLockedEnv` without `OPENCODE_PURE`) |

### 4.3 Rationale Behind Four Critical Numbers

1. **Why `hard_context_ceiling = 1,000,000` on `gemini-4-neon` (leaving 48,576 tokens of native headroom)?**
   - `gemini-4-neon` has a native `1,048,576`-token window. Reserving `48,576` tokens guarantees room for `MaxTokens` output (`8,192`-`32,768`) plus `thinking_level=high|xhigh` reasoning tokens and a clean handoff turn, while keeping the full 1M single-shot envelope open.
2. **Why `stateless_working_target = 48,000` on `gemini-4-neon` while `pando_zoom_fold_trigger = 160,000`?**
   - Pando's default view (`64-128 KiB`) sits around `16K-32K` tokens. Add minimal system prompt + lazy skill index (~1.5K tokens) + sorted tool schemas (~1.5K tokens) + 3-8 lean folded turns (~12K-25K tokens), and the healthy steady state lands at **32K-60K tokens**: well above Gemini 4's **4,096-token implicit cache floor** (so every turn gets the 95% read discount) and well below the degradation zone.
   - `160,000` tokens (`~16%` of 1M) is high enough that normal multi-file refactors or single big reads never trigger nagging advisories, yet low enough to catch runaway multi-turn loops before prefill latency climbs and attention dilutes. Because `soft_compact_advisory` is **non-blocking**, single-shot 500K audits still execute without interruption.
3. **Why `tool_output_spill_threshold` is turned ON by default (`--tool-fold=true`) instead of opt-in via `SPRIG_TOOL_FOLD`?**
   - Today in `harness/sprig/cli.go`, `--tool-fold` defaults to `false` unless `SPRIG_TOOL_FOLD=1` is exported. Turning it **on by default** with wire-scaled thresholds (`36` lines / `8 KiB` on Neon; `14` lines / `3 KiB` on local) captures the single biggest token savings (tool outputs are 70-80% of agent context) with **zero KV-cache invalidation** (folding happens at ingestion time) and **zero information loss** (`ScratchRefStore` + `expand_ref`).
   - Raising Neon's default from `18` lines to `36` lines / `8 KiB` prevents the RTK failure mode (arXiv:2607.12161) where overly aggressive folding forces extra `expand_ref` round-trips on normal 25-line compiler errors or small file reads.
4. **Why `pando_zoom_fold_trigger` on `agy` (`140K`), `claude-code` (`100K`), and `opencode` (`90K`) sits strictly below each host CLI's built-in compactor?**
   - When Sprig drives an external CLI wire, letting the underlying CLI fire its own lossy auto-compactor or retroactive `PRUNE_PROTECT=40K` pruner destroys Pando's lossless zoom guarantee. Rotating cleanly at Sprig's boundary hands state to Pando before the child CLI ever triggers opaque lossy compaction.

---

## 5. Direct Wiring Blueprint for `harness/sprig` and `GRAND_UNIFICATION_V1.md`

### 5.1 Go Struct to Drop Into `harness/sprig/context_ceiling.go`

Replace the single scalar `DefaultContextCeilingFor(wire, model)` with a structured policy resolver while keeping `DefaultContextCeilingFor` as a thin wrapper for backward compatibility:

```go
// ContextPolicy defines the wire- and model-aware stateless compaction policy
// for a single Sprig run.
type ContextPolicy struct {
	HardContextCeiling     int    // --max-context-tokens (fail-closed ceiling; 1M on gemini-4-neon)
	StatelessWorkingTarget int    // healthy steady-state budget for telemetry / FreeHandMeter
	PandoZoomFoldTrigger   int    // --soft-compact-tokens advisory rotation threshold (0 disables)
	PandoViewMinBytes      int    // Pando sawtooth lower bound (bytes)
	PandoViewMaxBytes      int    // Pando sawtooth upper bound (bytes)
	ToolSpillMinLines      int    // ingestion-time ToolFold MinLines (normal turns)
	ToolSpillLateMinLines  int    // ingestion-time ToolFold MinLines (late turns / high ctx)
	ToolSpillMaxBytes      int    // byte cap fallback for single-line minified blobs
	MMFoldAfter            int    // MM-ContextFold turn age (0 disables mid-run visual rewrite)
	KVPrefixLock           string // "strict" | "advisory" | "subprocess-neutral"
}

// ContextPolicyFor resolves the default policy for (wire, model).
// Explicit CLI flags (--max-context-tokens, --soft-compact-tokens, --mm-fold-after)
// and env vars (SPRIG_CONTEXT_CEILING, SPRIG_TOOL_FOLD) always override fields here.
func ContextPolicyFor(wire, model string) ContextPolicy {
	w := strings.ToLower(strings.TrimSpace(wire))
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case w == "gemini" || strings.Contains(m, "gemini"):
		if strings.Contains(m, "flash") {
			return ContextPolicy{
				HardContextCeiling:     1_000_000,
				StatelessWorkingTarget: 32_000,
				PandoZoomFoldTrigger:   120_000,
				PandoViewMinBytes:      48 << 10,
				PandoViewMaxBytes:      96 << 10,
				ToolSpillMinLines:      24,
				ToolSpillLateMinLines:  14,
				ToolSpillMaxBytes:      6 << 10,
				MMFoldAfter:            6,
				KVPrefixLock:           "strict",
			}
		}
		return ContextPolicy{
			HardContextCeiling:     1_000_000,
			StatelessWorkingTarget: 48_000,
			PandoZoomFoldTrigger:   160_000,
			PandoViewMinBytes:      64 << 10,
			PandoViewMaxBytes:      128 << 10,
			ToolSpillMinLines:      36,
			ToolSpillLateMinLines:  18,
			ToolSpillMaxBytes:      8 << 10,
			MMFoldAfter:            12,
			KVPrefixLock:           "strict",
		}
	case w == "anthropic" || (w != "claude-code" && strings.Contains(m, "claude")):
		if isClaude1MModel(m) {
			return ContextPolicy{
				HardContextCeiling:     950_000,
				StatelessWorkingTarget: 48_000,
				PandoZoomFoldTrigger:   180_000,
				PandoViewMinBytes:      64 << 10,
				PandoViewMaxBytes:      128 << 10,
				ToolSpillMinLines:      32,
				ToolSpillLateMinLines:  16,
				ToolSpillMaxBytes:      8 << 10,
				MMFoldAfter:            8,
				KVPrefixLock:           "strict",
			}
		}
		return ContextPolicy{
			HardContextCeiling:     180_000,
			StatelessWorkingTarget: 36_000,
			PandoZoomFoldTrigger:   110_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      20,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      5 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "strict",
		}
	case w == "agy":
		return ContextPolicy{
			HardContextCeiling:     1_000_000,
			StatelessWorkingTarget: 48_000,
			PandoZoomFoldTrigger:   140_000,
			PandoViewMinBytes:      64 << 10,
			PandoViewMaxBytes:      128 << 10,
			ToolSpillMinLines:      30,
			ToolSpillLateMinLines:  16,
			ToolSpillMaxBytes:      8 << 10,
			MMFoldAfter:            8,
			KVPrefixLock:           "subprocess-neutral",
		}
	case w == "claude-code":
		return ContextPolicy{
			HardContextCeiling:     180_000,
			StatelessWorkingTarget: 32_000,
			PandoZoomFoldTrigger:   100_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      18,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      4 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "subprocess-neutral",
		}
	case w == "opencode":
		return ContextPolicy{
			HardContextCeiling:     150_000,
			StatelessWorkingTarget: 28_000,
			PandoZoomFoldTrigger:   90_000,
			PandoViewMinBytes:      32 << 10,
			PandoViewMaxBytes:      64 << 10,
			ToolSpillMinLines:      18,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      4 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "subprocess-neutral",
		}
	default: // openai frontier or local (--route local overrides with smaller local window)
		return ContextPolicy{
			HardContextCeiling:     240_000,
			StatelessWorkingTarget: 36_000,
			PandoZoomFoldTrigger:   120_000,
			PandoViewMinBytes:      48 << 10,
			PandoViewMaxBytes:      96 << 10,
			ToolSpillMinLines:      20,
			ToolSpillLateMinLines:  12,
			ToolSpillMaxBytes:      6 << 10,
			MMFoldAfter:            4,
			KVPrefixLock:           "strict",
		}
	}
}
```

### 5.2 Five Concrete Engineering Deltas in `harness/sprig`

1. **Wire `ContextPolicyFor(wire, model)` into `cli.go` and `loop.go`:**
   - Default `Agent.ContextCeiling` from `policy.HardContextCeiling`.
   - Default `Agent.SoftCompactTokens` from `policy.PandoZoomFoldTrigger` when running interactive/stateless loops (keeping `--soft-compact-tokens 0` to silence advisories on intentional massive single-shot audits).
   - Enable `ToolFold` by default using `policy.ToolSpillMinLines` / `policy.ToolSpillLateMinLines`, plus add a byte-length guard (`ToolSpillMaxBytes`) in `tool_fold.go` so single-line minified JSON/base64 blobs (which have `len(lines) == 1`) also spill cleanly into `ScratchRefStore`.
2. **Enforce `StrictPrefixAssert = true` by default on direct API wires (`gemini`, `anthropic`, `openai`):**
   - Today `StrictPrefixAssert` exists on `GeminiModel`, `APIModel`, and `OpenAIModel`, but is opt-in. Making `kv_prefix_lock = "strict"` the default turns any accidental prompt-cache regression into an immediate unit-test and runtime failure rather than a silent 20x cost leak.
3. **Disable prompt-cache writes on async `pando tend` summarization calls (Pi discipline):**
   - Following Pi 1.10.0's verified rule, one-off `pando tend` compression/merge calls (`internal/pando/compactor.go`) should never request explicit cache creation or write surcharges; each node summary is a single-shot prompt over two child lines.
4. **Emit `expand_ref` + `pando zoom` telemetry in `TraceRooflineCompiler`:**
   - Track four counters per run in `harness_telemetry.go`: `prefix_cache_hit_pct`, `tool_fold_spill_count`, `expand_ref_calls`, and `pando_zoom_calls`.
   - **Calibration rule (from `token-saving-landscape-mapping.md` GR-6):** If `expand_ref_calls / tool_fold_spill_count > 0.35` on a wire, `ToolSpillMinLines` is too tight and is adding extra turns; raise the spill threshold rather than chasing raw token-count vanity metrics.
5. **Update `GRAND_UNIFICATION_V1.md` Section 3.2:**
   - Replace the prose bullet list under Section 3.2 with Section 4.2's wire/model configuration table and explicitly document the separation of `hard_context_ceiling` (1M on `gemini-4-neon`), `stateless_working_target` (48K), `pando_zoom_fold_trigger` (160K advisory + 64-128 KiB Pando sawtooth), `tool_output_spill_threshold` (ingestion-time lossless `expand_ref`), and `kv_prefix_lock` (`strict` SHA-256 on Slots 0-2).

---

## 6. Verification Checklist & Open Questions

Before promoting any threshold change in `harness/sprig` or `pando`, verify against four measurable gates:

1. **Billed Cost Per Verified Solved Task (GR-6):** Never judge a compaction change on raw token reduction alone; measure `fresh + 0.05*cached_read + 1.25*cache_write + out` (Gemini 4) or `fresh + 0.10*cached_read + 1.25*cache_write + out` (Anthropic) with task pass rate held constant.
2. **Prefix Drift Rate = 0%:** `PrefixTelemetry().PrefixCacheDrifts == 0` across multi-turn tool loops with Pando enabled, `tool_fold` enabled, and `FreeHandMeter` enabled.
3. **Zero Silent Constraint Loss:** Every rule in Slot 1 (`rules.md` / system prompt) and every folded output (`ref://sha256:...` or Pando node `id+span`) remains deterministically recoverable on turn `N` without re-reading external files from scratch.
4. **1M Single-Shot Admission Test:** `sprig --wire gemini --dry-run` accepts a 600K-token synthetic input on turn 1 without aborting, emits `soft_compact_advisory` at 160K, warns at 800K (80%), and halts with Pando handoff only at 1,000,000 (100%).

### Open Questions for Follow-Up Benchmarks
- **Optimal `ToolSpillMinLines` on `gemini-4-neon`:** Measure `expand_ref` callback rate and billed cost across 50 real openDaisugi tasks at `MinLines = {24, 36, 60}` to verify where ingestion-time folding minimizes *billed cost* rather than raw tokens.
- **Per-lead Pando `ViewMax` tuning in Canopy:** Stateless leads in `isometric-canopy/canopy_core/stateless_leads.py` currently default to `view_bytes = 24576` (~6K tokens). Benchmark whether 24 KiB vs 64 KiB vs 128 KiB maximizes recall precision per dollar on `gemini-4-neon` given its 4,096-token implicit cache floor and 0.05x cached read price.

---

## References

- Local workshop research: [harnesses-2026-09-28.md](harnesses-2026-09-28.md), [token-saving-landscape-2026-08.md](token-saving-landscape-2026-08.md), [token-saving-landscape-mapping.md](token-saving-landscape-mapping.md), [GRAND_UNIFICATION_V1.md](../architecture/GRAND_UNIFICATION_V1.md), [ADR-0038](../adr/0038-sprig-carries-pando.md).
- Local implementation files audited: [context_ceiling.go](../../harness/sprig/context_ceiling.go), [tool_fold.go](../../harness/sprig/tool_fold.go), [context_fold.go](../../harness/sprig/context_fold.go), [prefix_cache.go](../../harness/sprig/prefix_cache.go), [prefix_lock.go](../../harness/sprig/prefix_lock.go), [prefix_stability.go](../../harness/sprig/prefix_stability.go), [pando.go](../../harness/sprig/pando.go), [loop.go](../../harness/sprig/loop.go), [freehand.go](../../harness/sprig/freehand.go), [pando/internal/pando/view.go](../../../pando/internal/pando/view.go), [pando/internal/pando/chat.go](../../../pando/internal/pando/chat.go).
- Local installed harness binaries & docs inspected (Dec 2026): `claude 2.1.346` (`--help`), `agy 1.5.30` (`--help`, `conversations compact --help`), `pi 1.10.0` (`docs/compaction.md`, `docs/session-format.md`), `codex-cli 0.177.4` (`--help`).
- External primary sources: Anthropic Claude Code documentation (`code.claude.com`), Google Antigravity CLI/App documentation (`antigravity.google`), Google Gemini API Context Caching documentation (`ai.google.dev`), OpenAI Responses API & Codex CLI (`openai/codex`), OpenCode (`anomalyco/opencode` `compaction.ts`), Victor Taelin OptMem/OptChat/UniiChat, NoLiMa (arXiv:2502.05167), Chroma Context Rot (2025), MM-ContextFold (arXiv:2609.23121), Yuj Harness (arXiv:2608.26218), Tool-Output Compression Cost Study (arXiv:2607.12161), Agent Harness Architecture Survey (arXiv:2609.00006), Harness Cost Comparison (arXiv:2607.22585).
