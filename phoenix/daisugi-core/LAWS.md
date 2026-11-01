# Laws: daisugi-core

A law is a rule the build must always keep, written so a machine can check it.
The build session runs these checks and must not edit them. Only a lead or the owner changes laws.

| ID | Law | Check | Why |
|----|-----|-------|-----|
| L1 | Benign plans inside declared `file_read` and `shell` allowlists return `ok: true` with zero violations across Python, Go, and Rust (`conform` v1 protocol). | `scripts/run_tri_parity.py` (`core_z3_allow`) | Pairs with deny laws so a build cannot pass by denying everything |
| L2 | Out-of-envelope shell commands, forbidden write redirects, and undeclared file accesses return `ok: false` with matching `(stage, step)` violations in Python, Go, and Rust. | `scripts/run_tri_parity.py` (`core_z3_deny`) | Core enforcement guarantee (`ADR-0001`, `ADR-0003`) |
| L3 | Malformed cases, unsupported conformance versions (`v > 1`), unknown kinds, and opaque invariants fail closed (error verdict or `ok: false`, never silent allow) in Python, Go, and Rust. | `scripts/run_tri_parity.py` (`core_fail_closed`) | Fail-closed default (`ADR-0001`); no port may be looser than the oracle |
| L4 | Cyclic action plans (2-node and self-loop) and duplicate/missing dependencies are deterministically rejected at stage `dag` across Python, Go, and Rust. | `scripts/run_tri_parity.py` (`core_dag_cycle`) | Acyclic execution graph guarantee prior to Z3 or runtime dispatch |
| L5 | `dag.v1` JSON documents round-trip losslessly across `schema_version`, nodes, edges, 5-tier metadata, `fusion_records`, and `metrics`, and reject cyclic or invalid `dag.v1` payloads. | `scripts/run_tri_parity.py` (`core_dag_v1_roundtrip`) | Stable interchange contract between `dagcompile` and Coppice Action-DAG Studio |
| L6 | `daisugi-core` (`src/opendaisugi/`, `clients/go/`, `clients/rust/`) imports nothing from `coppice` or `sprig`. | `tests/test_layer_boundary.py` | Enforces `ADR-0020` standalone library boundary |
| L7 | Standing hard-deny rules block writes to Warden state, `daisugi config`, `rank record`, and `pando/` even in `audit` mode; pinned `--session` ignores payload `session_id`. | `clients/warden_compare.py` (`SEC-3`, `SW-1`, `SW-17`) | Protects Warden integrity and session isolation |
| L8 | Tier 4 DAG fusion refuses closed without a Z3 parent envelope subsumption proof and unfolds reversibly on Simplex shadow-check misses. | `clients/go/internal/dagcompile/dagcompile_test.go` | Prevents unverified script fusion and guarantees safe deoptimization |

Run the tri-language differential laws:

```bash
python3 scripts/run_tri_parity.py --pillar daisugi-core
```

Run the full Python oracle and Go unit suites:

```bash
uv run pytest tests/test_layer_boundary.py -q
(cd clients/go && go test -p 1 ./internal/verify/... ./internal/warden/... ./internal/job/...)
```
