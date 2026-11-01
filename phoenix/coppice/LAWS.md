# Laws: coppice

A law is a rule the build must always keep, written so a machine can check it.
The build session runs these checks and must not edit them. Only a lead or the owner changes laws.

| ID | Law | Check | Why |
|----|-----|-------|-----|
| L1 | Honest state provenance: any pane with missing, null, blank, or unrecognized source resolves to state `unknown` and never fakes `running` or `ok`, verified across Go (`harness/coppice`), Rust (`harness/coppice-rs`), and Web Studio (`web-studio/`). | `scripts/run_tri_parity.py` (`coppice_unknown_provenance`) | Enforces `VISION.md` provenance invariant and stops misleading pane states |
| L2 | Strict CSP and zero-CDN law: both Go and Rust `coppice` web servers emit the exact `default-src 'self' ... frame-ancestors 'none'` CSP header and `nosniff`/`no-referrer`, and shipped HTML/JS/CSS contain zero `http(s)://` CDN references and zero inline scripts/styles. | `scripts/run_tri_parity.py` (`coppice_strict_csp_zero_cdn`) | Protects operator sign-in token and guarantees 100% offline operation |
| L3 | Role authorization: `agent.allow` from any `pane`, `plugin`, or unplaceable connection is always refused with `unauthorized` (`a pane can propose. It cannot allow.`), while operator connections can allow/deny asks. | `harness/coppice/internal/server/agents_test.go`, `harness/coppice-rs/src/server/` | Prevents self-approval privilege escalation by supervised agents |
| L4 | Action-DAG cycle guard rejects self-loops, 2-node cycles, and multi-node cycles while accepting valid chains, diamonds, and multi-root DAGs. | `scripts/run_tri_parity.py` (`core_dag_cycle`) | Ensures visual and CLI action graphs stay acyclic |
| L5 | `dag.v1` JSON/YAML round-trip preserves all nodes, edges, JIT tiers, shadow-check stats, fusion records, and Z3 bounds without loss. | `scripts/run_tri_parity.py` (`core_dag_v1_roundtrip`) | Interoperability between `daisugi dag export-json` and Action-DAG Studio |
| L6 | Mobile responsive layout (`<= 640 px`) enforces `>= 44 px` touch targets and zero horizontal overflow while preserving full Operator Console and Studio workflows. | `harness/coppice/internal/web/static_test.go` | Keeps phone triage usable one-handed without jank |

Run the tri-language differential laws:

```bash
python3 scripts/run_tri_parity.py --pillar coppice
```

Run Go and Rust `coppice` tests directly:

```bash
(cd harness/coppice && go test -race -p 1 ./internal/server/... ./internal/web/...)
(cd harness/coppice-rs && cargo test)
```
