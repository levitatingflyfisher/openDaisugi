# Laws: pando

A law is a rule the build must always keep, written so a machine can check it.
The build session runs these checks and must not edit them. Only a lead or the owner changes laws.

| ID | Law | Check | Why |
|----|-----|-------|-----|
| L1 | Binary tree addressing (`first+count`) and `zoom(id, n)` / `date(id)` return exact verbatim messages (`n=1`) and formatted child lines (`n>1`, `|` escaped to `¦`) identically across Python, Go, and Rust on golden stores. | `scripts/run_tri_parity.py` (`pando_tree_zoom_date`) | Reversible recollection guarantee: verbatim history is never lost |
| L2 | `m.Line` self-summary bypass (`<pando-line>...</pando-line>`) extracts the last tag pair and builds level-0 nodes with zero model calls when `len(m.Line) <= 512` (falling back to model when oversize). | `scripts/run_tri_parity.py` (`pando_mline_bypass`) | Eliminates daytime summarization model loads while enforcing the 512-byte cap |
| L3 | Exclusive `flock` prevents two concurrent writers on the same store (`another process has this pando store open`, exit 1), while lock-free readers still read cleanly. | `scripts/run_tri_parity.py` (`pando_flock_isolation`) | Prevents log corruption without requiring a daemon |
| L4 | `--store all` and symbolic links inside any store path component are unconditionally refused across Python, Go, and Rust. | `scripts/run_tri_parity.py` (`pando_store_isolation`) | Physical directory separation of `work` and `home` (`PD-R-2`) |
| L5 | `store.json` mode validation accepts only `chat` and `corpus`, defaults missing/unknown to `chat`, and treats `corpus` stores as read-only in harnesses. | `scripts/run_tri_parity.py` (`pando_store_mode`) | Protects curated corpora from harness writes while separating chat vs corpus prompts |
| L6 | `MostDue` merge scheduling strictly follows `(T - last) / 2^l` with oldest-wins tie-breaking and overflow-free integer math, keeping `view.json` within `[ViewMin, ViewMax]`. | `clients/go/pando/order_test.go`, `clients/rust/pando/src/order.rs` | Deterministic logarithmic view compression across ports |
| L7 | Subagent scope enforcement: `DAISUGI_PANDO_SKIP=1` logs nowhere, invalid `DAISUGI_PANDO_BRANCH` (`..` or missing) fails closed without falling back to root, and Pando core imports zero Z3 and zero lens modules. | `clients/go/pando/branch_test.go`, `scripts/run_tri_parity.py` (`pando_zero_lens_coupling`) | Guarantees isolation (`ADR-0029`) and standalone purity (`PD-R-3`) |
| L8 | Under `ADR-0023` Option B, Python `opendaisugi.pando` opens every Go/Rust-written store read-only and refuses write verbs with the exact `READ_ONLY` message. | `scripts/run_tri_parity.py` (`pando_python_readonly`) | Preserves single-writer discipline while keeping Python MCP reads working |

Run the tri-language differential laws:

```bash
python3 scripts/run_tri_parity.py --pillar pando
```

Run the Go and Rust unit tests directly:

```bash
(cd clients/go && go test -p 1 ./pando/...)
(cd clients/rust/pando && cargo test)
```
