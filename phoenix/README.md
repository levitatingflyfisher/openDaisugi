# Daisugi Family BitterPhoenix Seed Suite

Burn the code, keep the seed, grow the family again.

Every pillar of the Daisugi family lives here as a self-contained BitterPhoenix seed (`SEED.md`, `SPEC.md`, `LAWS.md`) backed by shared, machine-executable cross-language law fixtures (`phoenix/laws/golden_tri_laws.json`) and a single offline differential runner (`scripts/run_tri_parity.py`).

## The Four Pillars

| Pillar | Seed Folder | Scope | Primary Oracle | Competing Ports |
|---|---|---|---|---|
| **1. daisugi-core** | [`phoenix/daisugi-core/`](daisugi-core/) | Z3 envelope verification, Warden fail-closed check, OS fence, Allotment doors, Router, Garden/Pathways, Unified 5-tier `dagcompile` (`dag.v1`) | Python (`src/opendaisugi/`) | Go (`clients/go/`), Rust (`clients/rust/`) |
| **2. pando** | [`phoenix/pando/`](pando/) | Reversible binary summary tree, append-only `main/` + `tree/` JSONL, `view.json`, `mode: chat\|corpus`, `m.Line` bypass, `zoom`/`date`/`recall`, `flock`, subagent scopes, zero lens coupling | Go (`clients/go/pando/`) | Rust (`clients/rust/pando/`), Python read-only (`src/opendaisugi/pando/`) |
| **3. coppice** | [`phoenix/coppice/`](coppice/) | Operator console, pane roster with honest `unknown` provenance law, Warden approval queue, Action-DAG Studio `dag.v1` round-trip, strict CSP zero-CDN law | Go (`harness/coppice/`) | Rust (`harness/coppice-rs/`), Offline Web Studio (`web-studio/`) |
| **4. sprig** | [`phoenix/sprig/`](sprig/) | Minimal agent loop, tool-envelope wiring, `--pando-store none\|readonly-parent\|branch:<name>` scoping, self-summary output hook, provider-agnostic HTTP wires | Go (`harness/sprig/`) | Rust (`harness/sprig-rs/`) |

## Fixed Contracts (Never Regenerated)

- Every `SEED.md`, `SPEC.md`, and `LAWS.md` under `phoenix/`
- Shared golden differential law suite: `phoenix/laws/golden_tri_laws.json`
- Differential runner: `scripts/run_tri_parity.py`
- Conformance wire protocol v1 (`docs/spec/conformance.md`), `coppice` socket protocol v1 (`harness/coppice/PROTOCOL.md`), Pando on-disk JSONL/view/store formats, and `dag.v1` JSON/YAML schema
- Ledger of regeneration runs: `phoenix/RUNS.md`

## Running the Tri-Language Differential Law Matrix

```bash
python3 scripts/run_tri_parity.py
python3 scripts/run_tri_parity.py --json out/tri_parity.json
python3 scripts/run_tri_parity.py --pillar pando
```

## Regenerating Any Pillar (Fresh Session Protocol)

Start a fresh agent session with zero prior chat history. Give it only:
1. `phoenix/<pillar>/SEED.md`
2. `phoenix/<pillar>/SPEC.md`
3. `phoenix/<pillar>/LAWS.md`
4. `phoenix/laws/golden_tri_laws.json`
5. `AGENTS.md`

Prompt:

> Build the `<pillar>` component described in `phoenix/<pillar>/SPEC.md` into a fresh target branch or `build-next/` folder. `SEED.md` says why. Every law in `phoenix/<pillar>/LAWS.md` must pass via `python3 scripts/run_tri_parity.py --pillar <pillar>`. Do not edit `LAWS.md`, `phoenix/laws/golden_tri_laws.json`, or `scripts/run_tri_parity.py`. Do not read any old build. When done, report each law as pass or fail with the exact command you ran.

Never replace a shipped implementation until (1) the lead runs `scripts/run_tri_parity.py` independently and verifies zero regressions, and (2) the owner reviews the design-differences table in `phoenix/RUNS.md` and approves the switch.
