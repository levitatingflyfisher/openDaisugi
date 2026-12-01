# ADR-0039: Unified Self-Compiling DAG Engine (Gardener + Job Improve + CPU-ARC)

- **Status:** Accepted
- **Date:** 2026-11-23
- **Related:** ADR-0001 (fail-closed), ADR-0003 (envelope as contract), ADR-0008 (parameterized pathways), ADR-0011 (verifiable execution substrate), ADR-0036 (call record and CPU-ARC improver)

## Context

`VISION.md` describes openDaisugi as a single JIT compiler for AI agents: a frontier model executes first under a Z3-verified envelope, repeated work compiles down a tiered routing ladder, and failed proofs or drift deoptimize back up.

In practice, the compiler fractured into three disconnected islands:

1. **The Gardener (`src/opendaisugi/gardener/`, `clients/go/internal/garden/`)**: prunes stale/failing pathways and merges near-duplicate pathways in the pathway store, but only operates on tool traces. It has no visibility into job DAGs (`job.yaml`) or LLM steps.
2. **Job Improve (`clients/go/internal/job/improve.go`)**: promotes a job DAG's `llm` step to a script only when stored runs never gave two outputs for the same exact input hash, and relies on an exact-replay meta-job. Near-repeat LLM steps (changing ticket IDs, dates, counts, or quoted items) never promote via CPU-ARC parameterization, and adjacent script nodes never fuse.
3. **Call Improver (`clients/go/internal/callimprove/`, ADR-0036)**: implements provider-agnostic CPU-ARC parameterized script synthesis (`2(a)`), smaller-model replay (`2(b)`), plain script synthesis (`2(c)`), bubblewrap + Python AST purity sandboxing, and 1-in-N shadow demotion at the allotment door, but is disconnected from job DAGs and the pathway garden.

Maintaining three separate promotion, verification, and demotion pipelines breaks the single-compiler invariant: job steps miss near-repeat CPU-ARC compilation, compiled adjacent nodes pay repeated process/serialization overhead, and UI/studio tooling has no single graph representation of compilation state.

## Decision

Unify the gardener, job improver, and CPU-ARC call improver into **one self-compiling DAG engine** (`clients/go/internal/dagcompile/`) so every node (`llm`, `script`, `pathway`, `human`) compiles down one **5-tier JIT ladder** under **one Z3/warden envelope** and **one Simplex runtime supervisor**.

### 1. The Unified 5-Tier JIT Compilation Ladder

Every compilable DAG node progresses downward along one ordered ladder:

| Tier | `CompileTier` | Execution Cost | Verification Gate |
|---|---|---|---|
| Tier 0 | `frontier` | Frontier LLM tokens | Z3 envelope check on proposed actions |
| Tier 1 | `local_llm` | Smaller / local LLM tokens | Stored + held-out variant replay (100% structured / 90% prose) |
| Tier 2 | `cpu_arc` | $0 on regex/JSONPath fast path (optional tiny extractor fallback) | Purity gate + lexical/embedding lookup key + Draft-07 param schema + offline `bwrap` + AST sandbox at 100% on stored & held-out variants |
| Tier 3 | `plain_script` | $0 deterministic CPU execution | Purity gate + offline `bwrap` + AST sandbox at 100% on stored & held-out variants |
| Tier 4 | `fused_script` | $0 single-process compound script | Single-producer/single-consumer chain + Z3 envelope subsumption proof (`outer >= fused`) + purity gate + reversible fusion record |
| Gate | `human` | Non-compilable human approval | Always stays `human`; never compiled or fused |

### 2. Unified Node Compiler (`CompileNode` & `CompileDAG`)

`dagcompile.CompileNode(ctx, node, history, opts)` is the single promotion pipeline for job DAG steps, pathway nodes, and door call groups:

- **Determinism and near-repeat handling**: Identical inputs with conflicting outputs fail closed (`non-deterministic`). Distinct near-repeat inputs sharing a template (where old `job improve` stalled) flow directly into Tier 1 (`local_llm`) and Tier 2 (`cpu_arc`) parameterized script synthesis via any configured provider-agnostic HTTP-wire `callimprove.ModelClient`.
- **Mandatory sandbox and variant verification**: Every synthesized `cpu_arc` or `plain_script` must pass `callimprove.CheckScriptPurity`, SHA-256 integrity hashing, and offline `bwrap` + `python3 -I -S -E` AST-gated execution against BOTH stored inputs and masked/mutated held-out variants at a 100% pass bar. Each variant's expected answer is the node's own model's answer to it (`callimprove.LabelVariant`, `CompileOptions.Oracle`); with no profile that reaches that model, nothing is promoted.
- **Pathway bridge**: Pathway nodes from `internal/garden` / `internal/pathways` are validated for failure ratio and Z3 envelope subsumption before compiling into DAG script nodes.
- **`job improve` integration**: `clients/go/internal/job/improve.go` delegates near-repeat `llm` steps to `dagcompile.CompileNode` when unified compilation options are active, preserving existing exact-match `meta-convert` compatibility.

### 3. Z3-Verified DAG Fusion Optimizer (`FuseDAG` & `UnfoldNode`)

Tier 4 detects maximal linear chains of adjacent compiled script nodes (`plain_script` or pure-stdlib `cpu_arc`) connected by single-producer/single-consumer edges (out-degree 1 -> in-degree 1, no `on_fail` redo loop, no human gate):

- **Fail-closed Z3 envelope gate**: Fusion requires a non-nil parent Z3 envelope ceiling on the DAG. Every constituent node's contract envelope and the fused effective envelope are checked against the parent ceiling using `verify.CheckEnvelopeSubsumes` (plus `verify.Verify` on the fused action plan). If Z3 returns `sat` (counterexample), `unknown` (timeout), an error, or a missing ceiling, fusion refuses closed and records the exact rejection reason.
- **Zero-overhead compound script**: Approved chains fold into a single pure-stdlib Python `solve(params)` script that invokes each stage in memory without intermediate process spawns or disk round-trips, re-checked by `CheckScriptPurity` and SHA-256 hashed.
- **Reversible deoptimization**: Every fused node embeds a `FusionRecord` holding deep copies of `OriginalNodes`, `OriginalEdges`, and the Z3 proof summary. `UnfoldNode(dag, fusedNodeID)` restores the exact pre-fusion subgraph on demand.

### 4. Simplex Runtime Supervisor & Auto-Deoptimization

`dagcompile.Supervisor` wraps DAG execution with runtime assurance:

- **Compiled-first execution**: Runs compiled scripts after re-checking SHA-256 digest and static purity. For `cpu_arc` nodes, a low-similarity lookup miss passes through to the higher rung without counting a miss (matching ADR-0036).
- **1-in-N shadow checks**: Executes the first call and every N-th call (default `N = 20`) against the higher rung (`FallbackRunner`), comparing answers via `callimprove.CompareAnswers`.
- **Automatic deoptimization**: Any runtime sandbox error, output schema violation, or shadow miss is recorded in the node's sliding window (`Window = 10`). The instant misses exceed the allowed budget (`0` for structured at 100%, `1` for prose at 90%), the supervisor automatically deoptimizes:
  - If the node is `fused_script`, it first **unfolds** the compound node via `UnfoldNode` back into its original nodes.
  - It then **demotes** the offending node up one tier on the ladder (`plain_script -> cpu_arc -> local_llm -> frontier`), restoring its prior model/script state from `TierHistory`.

### 5. Shared Graph JSON Schema (`dag.v1`) for Interactive DAG Studio (#64)

`daisugi dag export-json` and `DAG.ExportJSON()` emit a canonical `dag.v1` JSON document consumed directly by the Interactive DAG Studio:

```json
{
  "schema_version": "dag.v1",
  "id": "dag-incident-triage",
  "name": "incident-triage",
  "source": "job",
  "envelope_id": "env-triage-strict",
  "nodes": [
    {
      "id": "extract",
      "label": "Extract Incident Fields",
      "kind": "llm",
      "tier": "cpu_arc",
      "tier_rank": 2,
      "tier_badge": "L2:CPU-ARC",
      "original_tier": "frontier",
      "model": "frontier-model",
      "envelope_id": "env-triage-strict",
      "fused": false,
      "inputs": [{"name": "raw_ticket", "type": "text", "path": "data/{date}/ticket.txt"}],
      "outputs": [{"name": "fields", "type": "json", "path": "data/{date}/fields.json"}],
      "depends_on": [],
      "stats": {
        "hits": 40,
        "misses": 0,
        "shadow_checks": 2,
        "shadow_passes": 2,
        "shadow_misses": 0,
        "fallbacks": 0,
        "tokens_saved": 48000,
        "savings_usd": 0.144
      }
    }
  ],
  "edges": [
    {
      "id": "extract->classify",
      "from": "extract",
      "to": "classify",
      "label": "data/{date}/fields.json",
      "artifact": "data/{date}/fields.json",
      "type": "json"
    }
  ],
  "fusion_records": [
    {
      "fused_node_id": "fused_classify_format",
      "original_node_ids": ["classify", "format"],
      "envelope_proof": "z3:subsumed",
      "fused_at": "2026-11-23T11:30:00Z"
    }
  ],
  "metrics": {
    "total_nodes": 3,
    "tier_counts": {"cpu_arc": 1, "fused_script": 1, "human": 1},
    "fused_node_count": 1,
    "total_hits": 80,
    "total_misses": 0,
    "total_shadow_checks": 4,
    "total_tokens_saved": 96000,
    "total_savings_usd": 0.288,
    "compilation_ratio": 0.667
  }
}
```

### 6. CLI Surface

- `daisugi dag inspect <PATH> [--json] [--dot] [--data-dir PATH]`
- `daisugi dag compile <PATH> [--no-fuse] [--dry-run] [--apply] [--min-runs N] [--builder PROFILE] [--extractor PROFILE] [--json] [--data-dir PATH]`
- `daisugi dag export-json <PATH> [--out FILE] [--fuse] [--data-dir PATH]`

## Consequences

**What it buys:**
- One compiler, one 5-tier ladder, one Z3 envelope proof boundary, and one Simplex deoptimization loop across jobs, pathways, and door calls.
- Near-repeat job LLM steps compile into $0 CPU-ARC scripts instead of stalling forever on exact-hash checks.
- Adjacent compiled script nodes fuse safely under Z3 subsumption proofs with guaranteed reversible unfolding on drift.
- Interactive DAG Studio (#64) renders live tier badges, edge labels, fusion records, and token/USD savings directly from `dag.v1`.

**What it costs:**
- Fusion is intentionally conservative: only single-producer/single-consumer linear chains of pure-stdlib scripts with a Z3-proven parent envelope fold. Diamond fan-in/fan-out subgraphs remain unfused until proven safe.
- Reversible fusion records add modest JSON metadata per fused node.

## Alternatives Considered

- **Keep three independent improvers and sync via files**: Rejected. Duplicate verification logic drifts over time and risks fail-open gaps between job steps and door scripts.
- **Fuse arbitrary subgraphs without Z3 subsumption**: Rejected. Violates ADR-0001 (fail-closed) and ADR-0003 (envelope as contract).
