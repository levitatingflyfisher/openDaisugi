---
name: daisugi-swarm
description: Run native multi-agent swarms directly on Sprig + PandoR2 + Willow shared rooms + Warden ownership fences with zero external host-CLI lock-in; lazy-loaded only when coordinating 2+ parallel workers.
---

# daisugi-swarm

Native openDaisugi multi-agent swarm orchestration using **Sprig** (`--wire gemini`), **PandoR2** hash-consed branches, **Willow** path-addressed CRDT board rooms, and **Warden-enforced deterministic hooks**, with zero external host-CLI lock-in.

This skill stays unloaded (only its 1-line frontmatter index lives in `sprig`'s prefix) until a coordinator explicitly calls `load_skill("daisugi-swarm")`.

## Why It Replaces Host-Locked Swarms

| Legacy Swarm Piece | openDaisugi Native Replacement | Guarantee |
|---|---|---|
| Proprietary message board | Willow room `/rooms/swarm-<id>/messages/<ts>-<worker>` | Offline-first CRDT; renders live in Canopy `/api/v1/swarm` |
| Shared prompt history bloat | PandoR2 `O(1)` Taelin branch (`sprig.<worker>`) | Worker inherits parent's fixed-size view (ADR-0038), keeps KV prefix stable |
| Honor-system file ownership | Warden envelope + `hooks.json` (`check-fence`) | Fail-closed exit `2` before any out-of-fence write runs |
| Idle polling burn | Event-driven `sprig` turn invocation on `@worker` mention | Zero tokens spent while a worker is idle |

## Tooling Layout (Stdlib Only, Zero Dependencies)

- `scripts/swarm_ctl.py`: Lightweight Willow-backed swarm board, worker roster, fail-closed pre-tool ownership fence hook (`check-fence`), and offline `--dry-run` simulator (`dryrun`).
- `hooks.json`: Deterministic `sprig --hooks-config` specification wiring `pre_tool` (`check-fence`) and `post_tool` (signed receipt logging).

## 5-Step Native Swarm Protocol

### 1. Initialize the Willow Swarm Room

Create the shared swarm room state directory (mirrored into Canopy via `/api/v1/swarm`):

```bash
python3 skills/daisugi-swarm/scripts/swarm_ctl.py init \
  --room "#swarm-unify" \
  --dir /tmp/daisugi-swarm-unify
```

### 2. Freeze Interfaces & Register Disjoint Worker Ownership

Never spawn two workers that can write the same file. Register each worker's strict ownership globs before launching its worktree:

```bash
python3 skills/daisugi-swarm/scripts/swarm_ctl.py register \
  --dir /tmp/daisugi-swarm-unify \
  --worker parser \
  --owns "src/parser/**,tests/test_parser.py" \
  --model gemini-4-neon

python3 skills/daisugi-swarm/scripts/swarm_ctl.py register \
  --dir /tmp/daisugi-swarm-unify \
  --worker verifier \
  --owns "tests/verify_*.py" \
  --model gemini-4-neon
```

Post any shared contract (schema, interface, CLI flag contract) to the Willow room first so every worker reads the same sequence number:

```bash
python3 skills/daisugi-swarm/scripts/swarm_ctl.py post \
  --dir /tmp/daisugi-swarm-unify \
  --agent coordinator \
  --text "@all [CONTRACT FROZEN] parser emits JSONL with keys id,ts,verdict"
```

### 3. Spawn Isolated Sprig Workers (`worktree` + Pando Branch + Warden Fence)

Give each editing worker its own git worktree (`git worktree add`) and launch `sprig` with:
- `--wire gemini --model gemini-4-neon --thinking-level high`
- `--pando-store work` (child branch inherits parent view, ADR-0038)
- `--max-context-tokens` defaults automatically by wire/model (`1000000` on `--wire gemini` for `gemini-4-neon`'s 1M window; `180000` on 200k-class Anthropic models), with optional `--soft-compact-tokens` (`0` = off by default)
- `--skill-dir skills/` (lazy skill index only)
- `--hooks-config skills/daisugi-swarm/hooks.json` (fail-closed `check-fence` on every write/edit)

```bash
DAISUGI_SWARM_DIR=/tmp/daisugi-swarm-unify \
DAISUGI_SWARM_WORKER=parser \
sprig --wire gemini \
  --model gemini-4-neon \
  --thinking-level high \
  --pando-store work \
  --skill-dir skills/ \
  --hooks-config skills/daisugi-swarm/hooks.json \
  --json \
  "Read room #swarm-unify seq #1, implement src/parser/, run tests, post [done] summary."
```

> **Fail-Closed Fence Guarantee:** If `parser` attempts to write or edit a file outside `src/parser/**` or `tests/test_parser.py` via file tools OR `bash`/`Bash` shell redirects, `tee`, `sed -i`, `mv`/`cp`/`rm`, or inline script writers (or attempts to touch `.git/` or secrets), `pre_tool` invokes `swarm_ctl.py check-fence`, which exits `2` and blocks execution before a single byte touches disk. For production swarms, always pair `hooks.json` with `daisugi warden` and `daisugi fence` (Landlock) for kernel-enforced filesystem isolation.

### 4. Coordinate Peer-to-Peer on the Willow Board

Workers post concise, actionable messages (`@verifier` for review, `@coordinator [done]` on completion). No greetings, no "acknowledging", no polling loops:

```bash
python3 skills/daisugi-swarm/scripts/swarm_ctl.py post \
  --dir /tmp/daisugi-swarm-unify \
  --agent parser \
  --text "@verifier parser implemented + 18/18 tests green; ready for audit"

python3 skills/daisugi-swarm/scripts/swarm_ctl.py read \
  --dir /tmp/daisugi-swarm-unify \
  --since 1
```

Each board entry conforms directly to the frozen `StreamItem` wire schema (`docs/architecture/GRAND_UNIFICATION_V1.md` §7.2), so Canopy's `Swarm` tab streams worker progress live over `/api/v1/swarm` and `/ws/v1/events`.

### 5. Integrate, Verify, Clean Up & Compile Traces

1. Inspect `swarm_ctl.py status --dir /tmp/daisugi-swarm-unify` until all workers report `done`.
2. Merge each verified worker worktree cleanly into the target branch, run the full test suite, and remove temporary worktrees (`git worktree remove`).
3. Feed verified multi-step tool traces into `daisugi tend` / `dagcompile` so repeated swarm chores compile down to `$0` pathways.

## Zero-Cost Offline Dry-Run

Test the complete swarm board, roster, ownership fence, and Canopy JSON contract offline with zero API keys:

```bash
python3 skills/daisugi-swarm/scripts/swarm_ctl.py dryrun \
  --dir /tmp/daisugi-swarm-demo \
  --task "Verify unified v1 endpoints"
```

## Resource & Safety Rules

- **Concurrency cap:** Never run more than **3 heavy build/test workers** concurrently on a single workstation (`GOMAXPROCS=4` for Go, `-Xmx2g` for Gradle).
- **Warden stays armed:** Never pass `--warden=false` in a multi-worker swarm.
- **No silent skips:** For tasks with `>= 3` required verification steps, pair with `opendaisugi-checklist` receipts.
