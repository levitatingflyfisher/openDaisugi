# Laws: coppice Web Studio and Action-DAG Builder

A law is a rule the build must always keep, written so a machine can check it.
The build session runs these checks and must not edit them. Only a lead or the owner changes laws.

| ID | Law | Check | Why |
|----|-----|-------|-----|
| L1 | Zero external CDN URLs: no `http://` or `https://` script, stylesheet, font, or `@import` references appear anywhere in `web-studio/build/`. | `web-studio/laws/l1_no_cdn.test.mjs` | 100% offline, self-contained, zero tracking or external failure modes |
| L2 | Every `.js` / `.mjs` file in `web-studio/build/` passes `node --check` with exit code 0 and contains no inline HTML script/style violations. | `web-studio/laws/l2_js_syntax.test.mjs` | Clean syntax and strict CSP compatibility |
| L3 | The DAG cycle detector deterministically rejects self-loops, 2-node cycles, multi-node cycles, and disconnected cycles, while accepting empty graphs, chains, diamonds, and multi-root DAGs. | `web-studio/laws/l3_dag_cycles.test.mjs` | Execution graphs must remain acyclic under interactive wiring and import |
| L4 | DAG JSON and YAML round-trip export and import preserve every node, edge, JIT tier, shadow-check state, and Z3 envelope bound without data loss. | `web-studio/laws/l4_dag_roundtrip.test.mjs` | Reliable `dag.v1` interoperability with `daisugi job` and `dagcompile` |
| L5 | The `coppice` state resolver enforces explicit state provenance: any pane with a missing, blank, or unrecognized source renders `unknown` with source `unknown` and never fakes `running` or `ok`. | `web-studio/laws/l5_state_provenance.test.mjs` | Holds the `VISION.md` provenance invariant and eliminates guessed agent states |
| L6 | Stylesheets define mobile responsive rules at `<= 640 px` and enforce `>= 44 px` touch targets for interactive buttons and navigation controls. | `web-studio/laws/l6_responsive_touch.test.mjs` | Phone-first usability at 390 px without cramped targets or horizontal scroll |

Run all laws:

```bash
node --test web-studio/laws/*.test.mjs
```
