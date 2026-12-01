# openDaisugi Family Roadmap (December 2026)

- **Category:** Core Platform
- **Role / Scope:** openDaisugi Core, dagcompile, pando, coppice, sprig & BitterPhoenix
- **Status:** Ready to Execute (Tri-Lang Parity Active)
- **Primary Repositories:** `openDaisugi` & standalone `pando`

> Verifiable execution substrate (Z3 warden, Landlock fence, allotment, unified dagcompile JIT, standalone pando memory, coppice floor, sprig loop) with Python/Go/Rust parity.

## 1. Current State & Milestones (2026-11-23)

- Merged Wave 1-4 branches and pruned obsolete worktrees/branches cleanly into `openDaisugi` (4,187/4,187 Go vs Python warden parity, 442 pytest + 61/63 Go pkg pass).
- Closed Warden Class A (45 false refusals), Oracle rescue & allotment folds (831/831 pass), model-agnostic agy wire + security fixes (800/800 pass), Pando SubStore tend + `--mode corpus` + `--readonly` (413/413 -race), CPU-ARC ADR-0036 (411/411 -race), and blank-HOME setup docs (969/969 pass).
- Built Unified Gardener + CPU-ARC Self-Compiling DAG Engine (`internal/dagcompile`, ADR-0039: 5-tier JIT ladder, real in-process Z3 fusion ceiling proof, Simplex auto-demotion, `dag.v1` JSON/YAML, 370/370 Go -race pass).
- Extracted standalone `pando` (0 external deps, 399/399 Go -race pass, bidirectional Obsidian `[[wikilink]]` sync, stdio MCP bridge, interactive graph viewer, 0 lens coupling) and launched 4-Way Lean Comparison Lab (OG 40.5k vs `pando-mini.py` ~250L vs `pando-mini.go` ~450L vs `pando-slim` ~1.4kL).
- Shipped BitterPhoenix `coppice` Browser Studio (10/10 Laws L1-L6), 45-Cell Modular Matrix (45/45 PASS, caught `sprig --pando-store none` bug), BitterPhoenix SEED/SPEC/LAWS for all 4 pillars + 48-cell Tri-Language runner, and Python Parity (313/313 pass, caught O42 ANSI/bidi bug + built `dagcompile.py` & native Gemini wire), with Go & Rust parity finishing.

## 2. P0 Immediate (Next 72 Hours to 7 Days)

- Complete running parity & lean-pando dispatches (Pando 4-way, Rust parity + golden `probes.json`/prompt drift fix, Go parity + native Gemini wire + sprig `m.Line` hook) and merge Wave 6B + Wave 7 branches cleanly into `openDaisugi/master`.
- Implement wire-aware stateless zoom-compaction defaults in `coppice`/`sprig` (replacing any hard 150k cap): keep native hard ceilings (`1,000,000` on `--wire gemini` / `gemini-4-neon`, `180,000` on 200k-class Anthropic models, `240,000` on frontier OpenAI), pair them with a `48,000`-token stateless working target and a `160,000`-token advisory `--soft-compact-tokens` Pando zoom rotation trigger (with `0` disabling advisories for large single-shot audits), keep `mcp-lean` (<6 KiB) and ingestion-time lossless `tool_fold` (`expand_ref`) enforced, and eliminate cold prefix thrash from throwaway neutral subprocess calls (`--strict-mcp-config`, deterministic neutral CWD, and `DAISUGI_PANDO_SKIP=1`; see [stateless-zoom-compaction-2026-12.md](research/stateless-zoom-compaction-2026-12.md)).
- Rename the public robot scene to civilian wording and re-render on master.
- Built (2026-12): `daisugi job run --profile`/`--fallback-profiles` and a step's `profiles`, on the claude-code, agy, anthropic and openai wires, with Python and Go parity cases ([how-to](how-to/jobs.md#profiles-and-fallback)).

## 3. P1 Next 2 Weeks (2026-11-23 to 2026-12-07)

- Run the 7-day dogfood week: install updated binaries, measure real warden false-deny rate in audit mode before enabling `--enforce`, measure allotment 20s shed fix and adaptive memory grants, and verify phone floor & real Codex/sprig adapters.
- Rotate the phone CA with strict name constraints (O32) via maintainer review.
- Adopt winner from Pando 4-Way Lean Lab and (pending maintainer approval) switch Pando L0-L2 drain to `gemma4-12b:q4_0` (~1.9s/node vs 227s/node on baseline small model, freeing ~105 GPU-hours).

## 4. P2 Quarter (Dec 2026 to Q1 2027)

- Cut first signed public OSS release (`daisugi release sign` + signed manifest + public release notes) positioning openDaisugi as the model-agnostic runtime-assurance & floor layer.
- Build Router Parts 1 to 3 (cheap-first verifier escalation, frontier-plan/cheap-execute, journal learning) + GEPA Pareto optimizer over graft rules/dialects + Stitch tree compression on held-out real envelopes.
- Finish dependency trims DS-4/DS-6/DS-7/DS-8, Imp warden adapter + tool outcome classes (`refused`/`not-sent`/`unknown` -> deed ledger), and 20x5 local distillation fidelity ruler.

## 5. Explicit Maintainer Approvals (Human-Only Decisions & Actions)

- Approve local binary install, phone CA rotation (O32), and cedar seal B.
- Approve Pando L0-L2 Gemma4 drain profile switch and `daisugi` router activation.
- Approve public release tag & history fold; rule on unholding `sprig`/`weave` where desired.

## 6. Exact Verification Criteria (Definition of Done)

- 48/48 cells in `run_tri_parity.py` pass across Python, Go (`-race`), and Rust with 0 disagreements; 45/45 modular matrix cells pass; warden check stays <10 ms p50 (Go/Rust).
- 7-day dogfood audit log reports measured false-deny rate, 0 healthy-job allotment kills, and measured billed-cost reduction on held-out tasks.
- Cleanroom blank-HOME verification run reaches first warden decision in <1 s with zero network calls and zero leaks.
