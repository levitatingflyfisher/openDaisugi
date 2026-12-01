# openDaisugi Grand Unification Architecture (`v1`)

> **Status:** Frozen Architecture & Wire Contract (`v1`, Board `#324`)  
> **Scope:** Unifies **Sprig**, **Canopy**, **PandoR2 + Taelin + Willow**, **Coppice**, and **Daisugi Warden / Router / `dagcompile`** into one post-`agy`, local-first daily driver calling **`gemini-4-neon`** directly over the official Gemini REST API.  
> **Builds on:** [`VISION.md`](../../VISION.md), [`OVERVIEW.md`](OVERVIEW.md), [ADR-0001](../adr/0001-fail-closed-default.md), [ADR-0020](../adr/0020-layer-floor-loop.md), [ADR-0038](../adr/0038-sprig-carries-pando.md), [ADR-0039](../adr/0039-unified-self-compiling-dag.md), and [Stateless Zoom-Compaction Policy](../research/stateless-zoom-compaction-2026-12.md).

---

## 1. Thesis: One Substrate, Zero `agy` Dependency

openDaisugi began as one sharp principle: **separate what is allowed from what is decided.** Over successive iterations, its pieces matured into strong but loosely coupled islands: a Z3 Warden in Python/Go/Rust, `sprig` as a minimal loop, `pando` for hierarchical memory, `dagcompile` for 5-tier JIT compilation, `coppice` for terminal supervision, and `isometric-canopy` as a visual floor. Meanwhile, daily multi-agent work still leaned on the external `agy` CLI and host-managed chat wrappers.

**openDaisugi v1** collapses those islands into a single coherent daily driver with four load-bearing properties:

1. **Direct Frontier Wire (`gemini-4-neon`), Zero `agy` Lock-In:** `sprig --wire gemini` speaks the official Gemini REST API directly (`v1beta/models/<model>:generateContent`) with `thinking_level`, native function calling, and multimodal `inlineData` (screenshots, photos, voice memos), while keeping `anthropic`, `openai`, `local`, and offline `--dry-run` wires first-class.
2. **One Data Model for Memory, Singleplayer, and Multiplayer:** Taelin-inspired hash-consed immutable context trees (`O(1)` branch/fork/diff) stored inside path-addressed **PandoR2** and synchronized via **Willow** path-prefix CRDTs. A solo chat, a phone-to-desktop handoff, a teammate's room, and an autonomous swarm board are all the exact same path-addressed log.
3. **Radical Token Discipline (Prefix-Stable KV Caching + Wire-Aware Context Ceiling + Lazy Skills):** A Pi/OMP-inspired stateless core loop keeps the prompt prefix byte-stable across turns (targeting up to `-87.55%` cached-input savings in synthetic dry-run benchmarks; live production traffic savings remain to be measured), loads skills lazily (name + one-line index only; full `SKILL.md` pulled on demand), enforces invariants through deterministic pre/post-tool Warden hooks instead of prompt bloat, and separates a **wire/model-aware hard context ceiling (`--max-context-tokens`)** (default `1,000,000` on `--wire gemini` for `gemini-4-neon`'s native 1,048,576-token window; `180,000` on 200k-class Anthropic models) from a **stateless working target** (`48,000` on `gemini-4-neon`) and an optional **`--soft-compact-tokens` advisory rotation trigger** (`160,000` recommended for Pando zoom rotation; `0` disables advisories for large single-shot audits).
4. **Joyful Non-CLI Daily Driver (Stream-First + Spatial Floor):** **Canopy** (desktop browser, mobile PWA, native Flutter Android APK, and Linux desktop launcher) puts a calm 3-pane priority stream (`P0/P1/P2`, read-aloud TTS, voice talk-back, Ctrl+V image paste) beside a living 2.5D Kyoto-Workshop isometric diorama and live Swarm/Kaggle board, with a built-in zero-cost `--dry-run` sandbox mode.

All seven invariants from [`VISION.md`](../../VISION.md) remain non-negotiable: **fail closed**, **verify before execute**, **caller envelope is the ceiling**, **independent provenance**, **layer isolation** (`daisugi` imports nothing above it), **port parity never looser than oracle**, and **verify actions, not understanding**.

---

## 2. Unified System Topology

```text
                        OPERATOR & TEAMMATES
     ┌───────────────────────┬────────────────────────┬────────────────────┐
     │ Desktop Browser       │ Phone APK / Mobile PWA │ Terminal / CLI     │
     │ (1440px 3-Pane + AAA) │ (390px 48dp Thumb Nav) │ (coppice / sprig)  │
     └───────────┬───────────┴────────────┬───────────┴─────────┬──────────┘
                 │   Frozen Wire Contract v1 (/api/v1/* + /ws/v1/events)
                 v                        v                     │
     ┌────────────────────────────────────────────────┐         │
     │          CANOPY DAEMON + COPPICE FLOOR         │         │
     │  - PriorityInbox (P0/P1/P2 + TTS spoken_brief) │         │
     │  - Multimodal Store (PNG/JPEG/WebP/WAV/OGG)    │         │
     │  - Live Event Bus (RFC 6455 WS + SSE fallback) │         │
     │  - Built-in --dry-run Sandbox Simulator ($0)   │         │
     └───────────────────────┬────────────────────────┘         │
                             │                                  │
           ┌─────────────────┴──────────────────┐               │
           v                                    v               v
┌──────────────────────────────┐     ┌─────────────────────────────────────┐
│ MEMORY & MULTIPLAYER ENGINE  │     │    SPRIG STATELESS HARNESS LOOP     │
│ (unify_bridge.py / pando)    │     │  sprig --wire gemini|anthropic|     │
│                              │     │        openai|local|dryrun          │
│ - Taelin Hash-Consed Trees   │<───>│  - Direct gemini-4-neon REST API    │
│   O(1) branch / fork / diff  │     │  - Prefix-Stable KV Cache (target)  │
│ - PandoR2 Path-Addressed     │     │  - Model-Aware Ceiling (1M Neon)    │
│   /workspace/<repo>/<topic>  │     │  - Lazy Skill Index + On-Demand Tool│
│ - Willow Path-Prefix CRDT    │     │  - Deterministic Pre/Post Hooks     │
│   /rooms/<room>/messages/... │     │  - Native inlineData Multimodal     │
└──────────────┬───────────────┘     └──────────────────┬──────────────────┘
               │                                        │
               │   Every tool call & write path         │ Model calls &
               │   checked before execution             │ verified traces
               v                                        v
┌──────────────────────────────────────────────────────────────────────────┐
│                 DAISUGI CORE (ADR-0020 ISOLATED KERNEL)                  │
│                                                                          │
│  [1] Z3 WARDEN VERIFIER (Go/Rust <10ms p50, fail-closed, Landlock fence) │
│  [2] UNIFIED ROUTER (Pathway $0 -> Local -> Flash -> gemini-4-neon)      │
│  [3] DAGCOMPILE 5-TIER JIT + ROOFLINE TRACE COMPILER (ADR-0039)          │
│      - Repeated verified traces -> 0-token dag.v1 / CPU-ARC pathways     │
│      - High-signal traces -> scrubbed JSONL tiny-model distillation pack │
└──────────────────────────────────────────────────────────────────────────┘
```

---

## 3. Pillar 1: Minimal Stateless Loop (`Sprig` + Pi/OMP Discipline)

Inspired by ultra-minimal harness loops (Pi / OMP), `sprig` keeps the agent execution kernel small, auditable, and strictly stateless between invocations:

### 3.1 Direct Native Gemini Wire (`--wire gemini`)
- **Endpoint:** `POST {base_url}/v1beta/models/{model}:generateContent` (default `https://generativelanguage.googleapis.com`, default model `gemini-4-neon`).
- **Authentication & Secret Hygiene:** Reads `GEMINI_API_KEY` (or `--key-fd N`). Child processes (`bash`, hooks, MCP servers, `daisugi warden check`) inherit a scrubbed environment stripped of `GEMINI_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `SPRIG_API_KEY`, and `--scrub-env` entries. Provider error bodies redact secrets as `[key]`.
- **Thinking & Native Tool Calling:** Passes `generationConfig.thinkingConfig.thinkingLevel` (mapped from `--thinking-level low|medium|high|xhigh`, default `high`), `systemInstruction`, and native `tools[0].functionDeclarations`. Tool calls arrive as `functionCall` parts, execute locally strictly behind `daisugi warden check`, and return as `functionResponse` parts.
- **Native Multimodal Input (`--attach <path>` / `--attach-b64 <mime>:<b64>`):** Encodes `image/png`, `image/jpeg`, `image/webp`, `audio/wav`, `audio/ogg`, `audio/mp3`, and `audio/m4a` directly as Gemini `inlineData` parts, eliminating external OCR glue when pasting screenshots or sending voice memos from Canopy.
- **Full Token Accounting:** Aggregates `promptTokenCount`, `candidatesTokenCount`, `cachedContentTokenCount`, and `thoughtsTokenCount` into the normalized `Usage` block.

### 3.2 Prefix-Stable KV Cache & Wire-Aware Stateless Zoom-Compaction Policy
Cache thrashing is the #1 hidden tax in agent loops. `sprig` enforces a strict immutable prefix order on every turn (targeting up to `-87.55%` cached-input savings in synthetic dry-run benchmarks; unmeasured on live production traffic, see [stateless-zoom-compaction-2026-12.md](../research/stateless-zoom-compaction-2026-12.md)):

| Prefix Slot | Contents | Mutability Within Run |
|---|---|---|
| **Slot 0** | Pando fixed-size view (`<= pando.ContextMax`, ADR-0038) | **Frozen** for the entire run |
| **Slot 1** | Base system prompt + Lazy Skill Index (`name: 1-line trigger`) | **Frozen** for the entire run |
| **Slot 2** | Sorted tool declarations (`read`, `write`, `edit`, `bash`, `load_skill`, `pando/*`) | **Frozen** for the entire run |
| **Slot 3..N** | Append-only turn history (`user`, `model`, `functionResponse`) | **Append-only** (never rewritten in-place) |

- **No Volatile Preamble:** Wall-clock timestamps, dynamic git status summaries, or rotating tool lists are never spliced into Slots 0-2.
- **Wire/Model-Aware Stateless Zoom-Compaction Policy:** Instead of clamping frontier models to a hard 150k ceiling or rewriting earlier turns in place (which busts prompt caches), `sprig` decouples the **hard single-turn ceiling (`--max-context-tokens`)** from the **stateless working target** and the **soft advisory Pando zoom-fold trigger (`--soft-compact-tokens`)**:

| Wire (`--wire`) | Model Class (Native Window) | `hard_context_ceiling` | `stateless_working_target` | `pando_zoom_fold_trigger` (Soft Advisory / Pando View) | `tool_output_spill_threshold` (Normal / Late Turn) | `kv_prefix_lock` |
|---|---|---|---|---|---|---|
| **`gemini`** *(default)* | **`gemini-4-neon`** (1,048,576) | **`1,000,000`** | `48,000` (band: 24K-64K) | `160,000` tok advisory (`0` disables for batch/audit); Pando `64-128 KiB` (`ViewMin`/`ViewMax`) | `36` lines / `8 KiB` (late >= turn 6 or >= 64K tok: `18` lines / `4 KiB`); `mm_fold_after = 12` (or `4` if visual > 16K) | **`strict`** (implicit cache >= 4,096 tok, 0.05x read; SHA-256 prefix lock on Slots 0-2) |
| **`gemini`** | **`gemini-4-flash`** (1,048,576) | **`1,000,000`** | `32,000` (band: 16K-48K) | `120,000` tok advisory; Pando `48-96 KiB` | `24` lines / `6 KiB` (late >= turn 4 or >= 40K tok: `14` lines / `3 KiB`); `mm_fold_after = 6` | **`strict`** (implicit cache >= 4,096 tok, 0.05x read; SHA-256 lock) |
| **`anthropic`** | **200K Claude** (`claude-sonnet-4-6`, `haiku-4-5`, 200,000) | **`180,000`** | `36,000` (band: 20K-50K) | `110,000` tok advisory; Pando `48-96 KiB` | `20` lines / `5 KiB` (late >= turn 3 or >= 32K tok: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`strict`** (explicit `ephemeral` breakpoints >= 2,048 tok, 0.1x read; SHA-256 lock) |
| **`anthropic`** | **1M Claude** (`opus-4-6/4-7`, `sonnet-5+`, 1,000,000) | **`950,000`** | `48,000` (band: 24K-64K) | `180,000` tok advisory; Pando `64-128 KiB` | `32` lines / `8 KiB` (late >= turn 5 or >= 64K tok: `16` lines / `4 KiB`); `mm_fold_after = 8` | **`strict`** (explicit `ephemeral` breakpoints, 0.1x read) |
| **`openai`** | **Frontier OpenAI / Codex** (272K-400K) | **`240,000`** (or `model_window - 32K`) | `36,000` (band: 20K-48K) | `120,000` tok advisory; Pando `48-96 KiB` | `20` lines / `6 KiB` (late >= turn 3 or >= 36K tok: `12` lines / `3 KiB`); `mm_fold_after = 4` | **`strict`** (automatic prefix cache >= 1,024 tok + stable session `prompt_cache_key`; SHA-256 lock) |
| **`openai`** (`--route local`) | **Local 32K-128K** (Ollama / llama.cpp / vLLM) | **`min(model_ctx - 8192, 64,000)`** (default `24,000` on 32K) | `12,000` (band: 6K-16K) | `16,000` tok advisory (or 65% of ceiling); Pando `16-32 KiB` | `14` lines / `3 KiB` (late >= turn 2 or >= 12K tok: `10` lines / `2 KiB`); `mm_fold_after = 2` | **`strict`** (vLLM/llama.cpp KV prefix reuse; never rewrite prefix) |
| **`agy`** | **Antigravity CLI wire** (`stream-json`, Gemini 1M) | **`1,000,000`** | `48,000` | `140,000` tok advisory (rotates cleanly to Pando before CLI auto-checkpoint); Pando `64-128 KiB` | `30` lines / `8 KiB` (late >= turn 5: `16` lines / `4 KiB`); `mm_fold_after = 8` | **`subprocess-neutral`** (`stableNeutralDir` + persistent `stream-json` child + locked `--settings`) |
| **`claude-code`** | **Claude CLI wire** (`claude -p`, 200K / 1M) | **`180,000`** (200K) / **`360,000`** (1M default) | `32,000` | `100,000` tok advisory (rotates before CLI auto-compact); Pando `48-96 KiB` | `18` lines / `4 KiB` (late >= turn 3: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`subprocess-neutral`** (`stableNeutralDir` + `--allowedTools ""` + neutral env) |
| **`opencode`** | **OpenCode CLI wire** (`opencode run`) | **`150,000`** (provider-dependent) | `28,000` | `90,000` tok advisory (rotates before CLI retroactive prune); Pando `32-64 KiB` | `18` lines / `4 KiB` (late >= turn 3: `12` lines / `2.5 KiB`); `mm_fold_after = 4` | **`subprocess-neutral`** (`stableNeutralDir` + locked env) |

- **Ceiling Handoff:** Crossing `--soft-compact-tokens` emits a non-blocking `soft_compact_advisory` so the caller can rotate cleanly to a fresh stateless session backed by Pando zoom at the next task boundary. Only at 100% of `--max-context-tokens` does `sprig` halt fail-closed, commit the branch state to PandoR2, and emit a `handoff` pointer (`pando_hash`).

### 3.3 Lazy-Loaded Skills & Deterministic Hooks
- **Zero Always-On Skill Bloat:** `--skill-dir <dir>` scans only YAML frontmatter (`name` + `description`) and places a compact index (~25 tokens/skill) into Slot 1. When a task matches a skill (for example `daisugi-swarm` or `daisugi-kaggle`), the model invokes `load_skill(name)` to pull the full `SKILL.md` into the active turn suffix, keeping unrelated sessions lean.
- **Deterministic Hooks (`--hooks-config <file>`):** Policy checks that should never depend on LLM memory run as deterministic `pre_tool` and `post_tool` hooks (in addition to `daisugi warden check`):
  - `pre_tool`: enforces worker file-ownership fences, frozen-holdout checksums, secret-redaction checks, and budget guards; non-zero exit (exit `2`) denies fail-closed before execution.
  - `post_tool`: appends cryptographic step receipts, emits Willow stream updates, and records roofline metrics.

### 3.4 First-Class Sandboxed Dry-Run (`--dry-run`)
`sprig --wire gemini --dry-run` routes requests to an in-process deterministic simulator requiring zero API keys and zero network access. It exercises real tool-call loops, Warden checks, multimodal attachment validation, lazy skill loading, and context-ceiling handoffs so CI and offline users can verify the full pipeline deterministically.

---

## 4. Pillar 2: Memory & Multiplayer (`PandoR2 + Taelin + Willow`)

Singleplayer context trees, cross-device sync, and multi-agent swarm boards are traditionally built as three incompatible databases. openDaisugi v1 unifies them into **one immutable, path-addressed, CRDT-synchronized tree**.

### 4.1 Taelin-Inspired Hash-Consed Context Trees (`TaelinPandoStore`)
Borrowing from structural sharing and interaction-net / functional DAG representations (Taelin):
- Every memory node, summary, turn, and branch snapshot is an **immutable content-addressed record**:
  `node_hash = sha256(canonical_json({kind, path, parents, ts, author, payload}))`
- **Structural Sharing (`O(1)` Fork & Branch):** Creating a child branch for a `sprig` sub-agent, a speculative refactor, or a Kaggle competitor duplicates only the root pointer, sharing 100% of unchanged parent subtrees in memory and on disk.
- **Fast Diff & Prefix-Stable Slicing:** Comparing two branches walks only differing hashes (`O(changed)`). `slice_for_budget(max_tokens)` emits a deterministic, lexicographically stable prefix view that preserves KV-cache alignment across turns and restarts.

### 4.2 Unified Path Namespace & Willow CRDT Semantics (`WillowRoomSync`)
Every artifact (whether durable repository memory, solo chat, phone voice note, or swarm board message) lives under one hierarchical Willow path tree:

| Path Prefix | Domain | Sync / Pruning Policy |
|---|---|---|
| `/workspace/<repo>/<topic>` | Durable PandoR2 repository knowledge & summaries | LWW per path, hierarchical rollup via `pando tend` |
| `/rooms/main/messages/<ts>-<author>` | Solo daily-driver stream (synced across desktop, browser, phone) | Append-only CRDT, newest-ts LWW on status/triage edits |
| `/rooms/<team>/messages/<ts>-<author>` | Multiplayer team / family shared stream | Identical CRDT log merged over LAN/Tailscale/relay |
| `/rooms/swarm-<id>/messages/<ts>-<worker>` | Native `daisugi-swarm` coordination board | Shared read, Warden-fenced per-worker write prefix |
| `/rooms/kaggle-<id>/round-<N>/<cand>` | `daisugi-kaggle` blind submissions & DQ reports | Frozen eval hash pinned; `.judge_key` excluded from room |

- **CRDT Convergence:** Syncing any two replicas (phone APK <-> desktop Canopy <-> teammate) applies deterministic LWW merge (`(ts, author, node_hash)` total order), guaranteeing **commutativity, associativity, and idempotency** offline-first without a central coordinator server.
- **Prefix Pruning & Capability Fences:** Forgetting a stale scratch branch or obsolete swarm run is a single Willow prefix prune (`/rooms/swarm-old/*`). The Warden enforces Meadowcap-style path prefixes so a worker granted `/rooms/swarm-42/messages/*` cannot forge entries in `/rooms/main/*` or mutate `/workspace/prod/*`.

---

## 5. Pillar 3: Daisugi Router + Tiny Roofline Trace Compiler

openDaisugi operates as a **JIT compiler for agent work** (ADR-0039), uniting dynamic routing with trace distillation:

### 5.1 Unified Routing & Escalation Ladder

| Tier | Route Target | Token Cost | Guard & Promotion Rule |
|---|---|---|---|
| **Tier 4** | `fused_script` (`dag.v1` fused chain) | `$0` | Z3 envelope subsumption proof + SHA-256 + `bwrap` AST purity |
| **Tier 3** | `plain_script` | `$0` | 100% pass on stored + mutated variants |
| **Tier 2** | `cpu_arc` parameterized script | `$0` | Draft-07 schema + lexical/embedding lookup + 1-in-N shadow check |
| **Tier 1** | Local tiny model (e.g., local Gemma4 / ONNX) | Local CPU/RAM | Replay-verified against higher rung; auto-demotes on drift |
| **Tier 0a** | Fast cloud (`gemini-4-flash`) | Low | Bounded execution of pre-verified plans & routine triage |
| **Tier 0b** | Frontier (`gemini-4-neon`, `thinking_level=high|xhigh`) | Frontier | Architecture, envelope authoring, hard debugging, escalation fallback |

- **Cheap-First / Frontier-Plan Discipline:** When a request matches a compiled `dag.v1` pathway or high-confidence local tier, the router executes locally without waking the frontier. Novel or high-stakes tasks route to `gemini-4-neon` to generate the envelope and plan, then delegate bounded leaf steps down the ladder.
- **Simplex Fail-Closed Deoptimization:** If a compiled script fails purity, triggers a shadow mismatch (1-in-20 check), or hits a Warden denial, the supervisor unfolds fused nodes and escalates up one tier cleanly, never silently passing bad output.

### 5.2 Tiny Roofline Trace Compiler (`TraceRooflineCompiler`)
Every verified `sprig` run appends a compact roofline record to the journal:
- **Metrics captured:** `tier`, `model`, `input_tokens`, `cached_tokens`, `output_tokens`, `thought_tokens`, `wall_ms`, `tokens_per_sec`, `warden_verdict`, `envelope_id`, `pando_hash`.
- **Two compilation outputs:**
  1. **Zero-Token Pathways (`dag.v1`):** Repeated verified tool-call sequences with identical/parameterizable structure compile into `dagcompile` nodes for `$0` execution.
  2. **Distillation JSONL Packs:** High-signal, Warden-verified reasoning traces export as secret-scrubbed JSONL (`{task, context_slice, plan, tool_trace, answer, roofline}`) ready to distill frontier `gemini-4-neon` capability into tiny local models.

---

## 6. Pillar 4: Stream-First + Spatial Floor UX (Canopy + Coppice + Mobile/Desktop)

Command-line proficiency should never be a prerequisite for supervising agents. openDaisugi v1 pairs a calm, high-signal typographic stream with a spatial workshop floor:

### 6.1 Desktop 3-Pane Stream-First Layout (`1440px`, Vignelli + Butterick Discipline)
Zero card-soup, zero heavy nested boxes, hairline rules, light and dark themes, zero external CDNs:

```text
┌──────────────┬──────────────────────────────────┬──────────────────────────────┐
│ LEFT RAIL    │ CENTER PRIORITY STREAM FEED      │ RIGHT WORK & SPATIAL PANE    │
│ (220px)      │ (Singleplayer + Multiplayer)     │ [ Focus | Floor | Swarm ]    │
│              │                                  │                              │
│ SPACES       │ [P0] Warden Ask: allow git push? │ Focus: Thread/diff reader +  │
│  openDaisugi │      [Approve] [Deny] [Speak]    │   Freehand spatial pinboard  │
│  pando       │ ──────────────────────────────── │                              │
│              │ [P1] sprig · gemini-4-neon       │ Floor: AAA 2.5D Painterly    │
│ WILLOW ROOMS │   Native wire tests 42/42 PASS   │   Kyoto-Workshop diorama:    │
│  #main   (2) │   [Z3: allow 3.1ms] [KV warm]    │   golden-hour sun, cast      │
│  #swarm  (5) │   [Read Aloud] [Reply] [P2]      │   shadows, pond ripples,     │
│  #family     │ ──────────────────────────────── │   live repo pavilions, 60fps │
│              │ [P2] Pando commit #8f3a2c        │   (IntersectionObserver)     │
│ TRIAGE       │                                  │                              │
│  Urgent  (1) │ ┌──────────────────────────────┐ │ Swarm: Live Willow board +   │
│  Ready   (3) │ │ Paste image (Ctrl+V), speak, │ │   Kaggle blind Candidate     │
│  Reading (5) │ │ or message gemini-4-neon...  │ │   A/B/C leaderboard          │
│              │ │ [Mic] [Attach] [TalkBack] [>]│ │                              │
│ [Dry-Run ON] │ └──────────────────────────────┘ │                              │
└──────────────┴──────────────────────────────────┴──────────────────────────────┘
```

### 6.2 Mobile Phone Ergonomics (`390px` PWA & Native Android APK)
Built strictly to `ergonomic-ux` principles:
- **48dp Bottom Thumb Navigation:** `Inbox` (`P0/P1/P2` + 1-tap `Read Aloud` TTS + `Approve/Snooze`), `Chat` (Clipboard image paste, Gallery/Share-Intent receiver -> `/api/v1/multimodal`, Push-to-Talk mic, Auto Talk-Back toggle), `Floor` (repos, active swarms, Pando branches, 1-tap link to AAA isometric canvas), and `Connect` (Tailscale/LAN host selector, pairing token, built-in offline **Sandbox Demo Mode**).
- **Zero Horizontal Overflow:** Single-column hairline lists, collapsible drawer on web, full dark/light parity.

---

## 7. §Contract: Frozen Wire Contract (`v1`)

> **Authoritative Schema (Frozen on Board `#324`).**  
> All four v1 implementations (`harness/sprig`, `isometric-canopy`, `src/opendaisugi/unify_bridge.py`, `apps/canopy-app`) bind directly to this schema. Legacy `/api/*` endpoints in `canopy_daemon.py` may remain as compatibility shims during migration, but all new clients target `/api/v1/*` and `/ws/v1/events`.

### 7.1 Transport, Auth, and Error Envelope
- **Default Base URL:** `http://127.0.0.1:8096` (or `https://<tailscale-host>:8096` off-loopback).
- **Content-Type:** `application/json; charset=utf-8` (except raw media reads on `GET /api/v1/multimodal/<id>` and SSE streams).
- **Authentication:** `Authorization: Bearer <token>` on every request, loopback and `--dry-run` included. A browser's WebSocket sends it as the subprotocol `canopy.token.<token in hex>` beside `canopy.v1`.
- **Standard Error Envelope (4xx / 5xx):**
  ```json
  {
    "ok": false,
    "error": {
      "code": "warden_denied",
      "message": "Tool call denied by Z3 envelope: write outside allowed workspace",
      "warden_verdict": "deny"
    }
  }
  ```
  (`warden_verdict` is `"deny"`, `"ask"`, or `null`.)

### 7.2 Shared Canonical Objects

#### `WardenProof`
```json
{
  "mode": "enforce",
  "verdict": "allow",
  "clause": "file_write(workspace/openDaisugi/**)",
  "latency_ms": 3.2,
  "ask_id": null
}
```
Enums: `mode` in `["enforce", "audit", "off", "dryrun"]`; `verdict` in `["allow", "deny", "ask"]`.

#### `Usage`
```json
{
  "input_tokens": 18420,
  "output_tokens": 612,
  "cached_tokens": 16125,
  "thought_tokens": 1240,
  "context_tokens": 19032,
  "context_ceiling": 1000000,
  "tier": "neon",
  "est_cost_usd": 0.0142
}
```
Enums: `tier` in `["pathway", "local", "flash", "neon"]`.

#### `Attachment`
```json
{
  "id": "att_01j9k8...",
  "mime_type": "image/png",
  "filename": "clip.png",
  "size_bytes": 48210,
  "data_b64": "<base64-payload-when-uploading>",
  "caption": null
}
```
Supported `mime_type` values: `image/png`, `image/jpeg`, `image/webp`, `audio/wav`, `audio/ogg`, `audio/mp3`, `audio/m4a`.

#### `StreamItem` (Unified Singleplayer + Willow Multiplayer + PriorityInbox Row)
```json
{
  "id": "evt_01j9k8...",
  "seq": 42,
  "ts": "2026-12-01T06:45:00Z",
  "room": "#main",
  "willow_path": "/rooms/main/messages/20261215T064500Z-sprig",
  "repo": "openDaisugi",
  "author": "sprig",
  "kind": "agent_result",
  "priority": "P1",
  "status": "unread",
  "title": "Native Gemini wire tests passing (42/42)",
  "body": "Completed `wire_gemini_test.go` with `-race` and `--dry-run` coverage.",
  "spoken_brief": "Sprig finished the native Gemini wire tests. All 42 race tests passed with zero denials.",
  "attachments": [],
  "warden": {
    "mode": "enforce",
    "verdict": "allow",
    "clause": "shell(go test)",
    "latency_ms": 3.1,
    "ask_id": null
  },
  "usage": {
    "input_tokens": 18420,
    "output_tokens": 612,
    "cached_tokens": 16125,
    "thought_tokens": 1240,
    "context_tokens": 19032,
    "context_ceiling": 1000000,
    "tier": "neon",
    "est_cost_usd": 0.0142
  },
  "pando_hash": "8f3a2c9d1b4e",
  "reply_to": null
}
```
Enums:
- `author`: `"sprig"`, `"operator"`, `"warden"`, `"peer:<name>"`, `"swarm:<worker>"`
- `kind`: `"chat"`, `"agent_result"`, `"warden_ask"`, `"swarm_post"`, `"kaggle_round"`, `"pando_commit"`, `"system"`
- `priority`: `"P0"`, `"P1"`, `"P2"`
- `status`: `"unread"`, `"read"`, `"snoozed"`, `"archived"`, `"approved"`, `"denied"`

---

### 7.3 Frozen HTTP Endpoints

#### 1. `GET /api/v1/state`
Snapshot of daemon mode, rooms, isometric floor repos, Pando root, router telemetry, and inbox counts. In `--dry-run` mode, `cache_hit_pct` is a synthetic simulator figure rather than measured live traffic.
```json
{
  "ok": true,
  "version": "v1",
  "dry_run": true,
  "mode": "dryrun",
  "wire": "gemini",
  "default_model": "gemini-4-neon",
  "warden_mode": "dryrun",
  "host": "kyoto-workstation",
  "rooms": [
    {"id": "#main", "unread": 1, "peers": 1, "kind": "singleplayer"},
    {"id": "#swarm", "unread": 3, "peers": 4, "kind": "swarm"},
    {"id": "#family", "unread": 0, "peers": 2, "kind": "multiplayer"}
  ],
  "repos": [
    {
      "id": "openDaisugi",
      "path": "~/workspace/openDaisugi",
      "branch": "master",
      "dirty": false,
      "active_agents": 1,
      "status": "working",
      "x": 0,
      "y": 0
    }
  ],
  "pando": {
    "store": "work",
    "root_hash": "8f3a2c9d1b4e",
    "nodes": 42,
    "branches": ["root", "sprig.session-1"]
  },
  "router": {
    "active_tier": "neon",
    "compiled_pathways": 12,
    "cache_hit_pct": 87.55,
    "context_ceiling": 1000000
  },
  "triage_counts": {"P0": 1, "P1": 3, "P2": 5}
}
```

#### 2. `GET /api/v1/stream`
Unified stream feed across singleplayer, multiplayer, and swarm rooms.
- **Query Params:** `room` (optional), `repo` (optional), `priority` (`P0|P1|P2`), `status` (`unread|all|archived`), `since` (int `seq`, default `0`), `limit` (int, default `50`), `sse` (`0|1`; `1` or `Accept: text/event-stream` opens a live SSE stream pushing `event: stream_item` frames).
- **JSON Response (`200`):**
  ```json
  {
    "ok": true,
    "head_seq": 42,
    "items": [ /* StreamItem[] ordered by seq ascending */ ]
  }
  ```

#### 3. `POST /api/v1/chat`
Dispatch a prompt (with optional multimodal attachments) to `sprig --wire gemini` (or configured wire / `--dry-run` engine) and commit the turn into PandoR2 + Willow.
- **Request:**
  ```json
  {
    "prompt": "Summarize the latest Warden audit log.",
    "room": "#main",
    "repo": "openDaisugi",
    "wire": "gemini",
    "model": "gemini-4-neon",
    "thinking_level": "high",
    "attachments": [],
    "attachment_ids": ["att_01j9k8..."],
    "talk_back": false,
    "dry_run": null,
    "async": false,
    "pando_branch": "root"
  }
  ```
- **Response (`200` sync, `202` async):**
  ```json
  {
    "ok": true,
    "job_id": "job_01j9k8...",
    "status": "done",
    "item": { /* StreamItem */ },
    "answer": "Zero false denials across 142 checked calls...",
    "spoken_brief": "Zero false denials across 142 calls.",
    "warden": { /* WardenProof */ },
    "usage": { /* Usage */ },
    "pando_hash": "9c4d1a7e2f0b"
  }
  ```

#### 4. `POST /api/v1/multimodal` (and `GET /api/v1/multimodal/<id>`)
Ingests clipboard-pasted screenshots, phone photos, or voice clips (`base64`) and optionally dispatches them straight into `/api/v1/chat`.
- **Request:**
  ```json
  {
    "mime_type": "image/png",
    "data_b64": "iVBORw0KGgo...",
    "filename": "paste.png",
    "room": "#main",
    "repo": "openDaisugi",
    "prompt": "Why is the bottom nav clipping on 390px?",
    "dispatch": false,
    "thinking_level": "high",
    "talk_back": false
  }
  ```
- **Response (`200`):**
  ```json
  {
    "ok": true,
    "attachment": {
      "id": "att_01j9k8...",
      "mime_type": "image/png",
      "filename": "paste.png",
      "size_bytes": 48210
    },
    "preview_url": "/api/v1/multimodal/att_01j9k8...",
    "chat_result": null
  }
  ```
- `GET /api/v1/multimodal/<id>` serves the raw binary bytes with `Content-Type: <mime_type>` and `Cache-Control: private, max-age=3600`.

#### 5. `POST /api/v1/triage`
Operator triage action for any `StreamItem` (priority change, read/archive/snooze, or Warden `approve`/`deny` decision).
- **Request:**
  ```json
  {
    "item_id": "evt_01j9k8...",
    "action": "approve",
    "priority": "P0",
    "snooze_minutes": 30,
    "note": "Approved scoped patch"
  }
  ```
  `action` enum: `reprioritize | read | unread | snooze | archive | approve | deny`.
- **Response (`200`):**
  ```json
  {
    "ok": true,
    "item": { /* updated StreamItem */ },
    "triage_counts": {"P0": 0, "P1": 2, "P2": 5}
  }
  ```

#### 6. `GET /api/v1/swarm` & `POST /api/v1/swarm`
Inspects and drives native `daisugi-swarm` Willow boards and `daisugi-kaggle` blind competitions.
- **`GET /api/v1/swarm?room=#swarm&since=0` Response (`200`):**
  ```json
  {
    "ok": true,
    "room": "#swarm",
    "workers": [
      {
        "name": "sprig-1",
        "state": "working",
        "model": "gemini-4-neon",
        "repo": "openDaisugi",
        "pando_hash": "8f3a2c9d1b4e",
        "last_seq": 10
      }
    ],
    "messages": [ /* StreamItem[] */ ],
    "kaggle": {
      "run_id": "kag_01j9k8",
      "round": 1,
      "max_rounds": 4,
      "win_threshold": 9.0,
      "status": "running",
      "leaderboard": [
        {
          "candidate": "Candidate A",
          "competitor": "hidden",
          "score": 9.2,
          "dq": false,
          "dq_reasons": [],
          "round": 1
        }
      ]
    }
  }
  ```
- **`POST /api/v1/swarm` Request:**
  ```json
  {
    "action": "post",
    "room": "#swarm",
    "text": "@sprig-1 check frozen holdout checksum",
    "name": "sprig-1",
    "brief": "Optional worker brief when action=spawn",
    "preset": "systems-code",
    "dry_run": true
  }
  ```
  `action` enum: `post | spawn | start_dryrun_swarm | start_kaggle | kill`.  
  **Response (`200`):** `{"ok": true, "seq": 43, "item": StreamItem, "swarm": { /* GET /api/v1/swarm shape */ }}`.

#### 7. `GET /api/v1/dryrun` & `POST /api/v1/dryrun`
Controls the zero-cost offline sandbox simulator.
- **`GET /api/v1/dryrun` Response (`200`):**
  ```json
  {
    "ok": true,
    "enabled": true,
    "scenario": "kyoto-workshop",
    "seeded_events": 12,
    "simulated_cache_saving_pct": 87.55,
    "zero_api_cost": true
  }
  ```
- **`POST /api/v1/dryrun` Request:**
  ```json
  {
    "enabled": true,
    "action": "inject_swarm_round"
  }
  ```
  `action` enum: `toggle | reset | seed_demo | inject_ask | inject_swarm_round | inject_multimodal`.  
  **Response (`200`):** `{"ok": true, "enabled": true, "emitted_seq": 44, "state": { /* GET /api/v1/state shape */ }}`.

#### 8. `GET /ws/v1/events` (RFC 6455 WebSocket + SSE Fallback)
Real-time duplex event stream for Canopy Web, Flutter APK, and Coppice clients. Clients unable to upgrade to WebSocket fall back cleanly to `GET /api/v1/stream?sse=1&since=<seq>`.
- **Server -> Client Frame:**
  ```json
  {
    "v": 1,
    "type": "stream_item",
    "seq": 42,
    "ts": "2026-12-01T06:45:00Z",
    "payload": { /* event-specific object */ }
  }
  ```
  `type` enum: `state_delta | stream_item | chat_token | chat_done | warden_ask | triage_update | swarm_update | kaggle_update | pando_commit | heartbeat`.
- **Client -> Server Frame:**
  ```json
  {
    "v": 1,
    "type": "subscribe",
    "rooms": ["#main", "#swarm"],
    "since": 0,
    "repo": "openDaisugi"
  }
  ```
  `type` enum: `subscribe | ping | focus`.

---

### 7.4 `sprig --wire gemini --json` CLI Alignment
When Canopy or `daisugi-swarm` invokes `sprig` as a subprocess, `--json` emits a single structured payload matching `harness/sprig/cli.go` (note that `turns` and `model_turns` are integer counts, while per-message entries live under `trace`):

```json
{
  "answer": "Implemented native Gemini REST wire with full inlineData support.",
  "model": "gemini-4-neon",
  "wire": "gemini",
  "thinking_level": "high",
  "dry_run": false,
  "turns": 4,
  "model_turns": 2,
  "usage": {
    "input_tokens": 14200,
    "output_tokens": 480,
    "cache_read_input_tokens": 12430,
    "thought_tokens": 960,
    "context_ceiling": 1000000
  },
  "warden": {
    "verdict": "allow",
    "checks": 4,
    "denies": 0
  },
  "trace": [
    {"role": "user", "text": "..."},
    {"role": "assistant", "text": "..."}
  ]
}
```
(`soft_compact_tokens` is included under `usage` when `--soft-compact-tokens > 0`; `hook_receipts` is included when deterministic hooks fire; `harness_telemetry` is included when `--telemetry`, `--tool-fold`, or `--pretriage` is active.)

---

## 8. Component Ownership & Post-`agy` Cutover

| Subsystem | Owned Path(s) | Responsibility |
|---|---|---|
| **Architecture & Lazy Skills** | `docs/architecture/GRAND_UNIFICATION_V1.md`, `skills/daisugi-swarm/`, `skills/daisugi-kaggle/` | Frozen v1 contract, native Willow swarm & frozen-holdout Kaggle skills + deterministic Warden hooks |
| **Native Gemini Loop** | `harness/sprig/` | Direct `gemini-4-neon` REST wire, `thinking_level`, `--attach` / `--attach-b64` multimodal, lazy skill loader, `--hooks-config`, wire-aware context ceiling (`1M` Neon / `180k` Anthropic) + `--soft-compact-tokens`, `--dry-run` |
| **Memory, CRDT & Router Bridge** | `src/opendaisugi/unify_bridge.py` (delegating live pathway checks to `opendaisugi.dagcompile` / `verify()`), `tests/test_unify_bridge.py`, `scripts/canopy_sandbox_check.py` | `TaelinPandoStore`, `WillowRoomSync`, `UnifiedRouter`, `TraceRooflineCompiler`, `PriorityInbox` (dry-run proofs explicitly labeled `mode="dryrun"`) |
| **Canopy Stream + AAA Floor** | `isometric-canopy/` | `/api/v1/*` + `/ws/v1/events` daemon (bearer-authenticated off loopback, fail-closed live `sprig` dispatch), 3-pane stream UI, multimodal paste, voice TTS/mic, painterly 2.5D Kyoto-Workshop diorama |
| **Mobile APK & Linux Desktop** | `apps/canopy-app/`, `packaging/install-canopy.sh` | Flutter Android release APK (`Inbox/Chat/Floor/Connect`), share-intent paste, push-to-talk, Linux desktop launcher |

### Three-Step Cutover off `agy`
1. **Verify offline first:** Boot `python3 isometric-canopy/canopy_daemon.py --dry-run --port 8096` and run `sprig --wire gemini --dry-run --skill-dir skills/ --json "check status"`. Confirm zero API keys, zero network calls, and full `/api/v1/*` + Warden round-trip.
2. **Switch live wire to direct Gemini REST:** Export `GEMINI_API_KEY` (or pass `--key-fd 3`) and run `sprig --wire gemini --model gemini-4-neon --thinking-level high --pando-store work`. No `agy` binary is invoked or required on `PATH`.
3. **Enable native swarms & competitions:** Load `skills/daisugi-swarm` or `skills/daisugi-kaggle` on demand through `--skill-dir skills/` with Warden-enforced hooks (`--hooks-config`), supervising all workers live inside Canopy's `Swarm` tab on desktop or phone.
