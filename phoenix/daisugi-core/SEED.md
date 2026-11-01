# Seed: daisugi-core

Written from `VISION.md`, `AGENTS.md`, `docs/adr/0001` through `0037`, `docs/spec/conformance.md`, and the unified self-compiling DAG contract (`ADR-0037`). Agents may add to "Distilled" but never change "Raw".

## Raw

1. From `VISION.md` (The one idea):
   > Separate what is allowed from what is decided. A black box decides: an LLM, a neural policy, a VLA. It is capable and useful, and it cannot be verified. What is allowed comes from a space of checkable calculations. The black box proposes; a checker disposes.
   > An LLM closes the verification loop not by becoming verifiable, but by generating verifiable constraints. The generated spec is checkable even though the process that generated it is not.

2. Owner ruling (2026-09-26):
   > The bots write the policy. No one learns an envelope language. Models write envelopes, rules and words. The proofs are mechanical. A human sets a ceiling and reviews.

3. Owner ruling on full parity (2026-09-26):
   > Python, Go and Rust ship as competing binaries that check each other for mistakes, correctness and speed. Python is the oracle. It writes golden cases, and each port must agree on every case and on seeded fuzz. A port never allows what the oracle denies; a case it cannot decide, it denies with a reason.

4. From `VISION.md` (The invariants):
   > 1. Fail closed. Unprovable means rejected. Undeclared means denied. A Z3 timeout or `unknown` denies at the warden.
   > 2. Verify before execute. No effect happens before its plan is proven inside its envelope. Each step is checked again at run time.
   > 3. The envelope is the authorization ceiling. Reused pathways, delegated skills and plans from outside are bounded by the caller's envelope, never their own.
   > 4. Independent provenance. Envelopes carry a more trusted parent and can only tighten.
   > 5. daisugi stays importable alone. The warden, verifier, journal and garden import nothing above them and run in any harness.
   > 6. A port is never looser than the oracle. Limits are step counts and size caps, not wall-clock budgets.
   > 7. Verify actions, not understanding.

5. From `ADR-0031` (Allotment) and `ADR-0037` (Unified Self-Compiling DAG):
   > The number of agents will grow faster than the hardware. A shared GPU plot is leased under fair rules with a waiting list and a pure state machine `step : State x Event x Now -> State x [Effect]`.
   > Unify the gardener, job improver, and CPU-ARC call improver into one self-compiling DAG engine (`dagcompile`) so every node (`llm`, `script`, `pathway`, `human`) compiles down one 5-tier JIT ladder under one Z3/warden envelope and one Simplex runtime supervisor.

## Distilled

What: The verifiable execution kernel of the Daisugi family: Z3 envelope verifier, fail-closed call-time Warden, OS fence (Landlock + bubblewrap + seccomp), Allotment GPU lease ledger and doors, cache-aware Router, Garden and signed Pathways, and the unified 5-tier self-compiling Action-DAG engine (`dag.v1`).
For whom: Any coding harness, local agent loop, household automation job, or robotics controller that runs untrusted model proposals against formal bounds.
Why: Make cheap, compiled, and parallel agent execution safe by proving every action stays inside a caller-owned ceiling before any side effect happens.

The owner asked for:
- Formal Z3 verification over a small, decidable predicate algebra and shell decomposition via `tree-sitter-bash`.
- Fail-closed call-time Warden hooks with crash-guarded child isolation, hard standing rules, and strict session pinning.
- OS-level confinement via Landlock (`daisugi fence`) plus bubblewrap user/PID/IPC/UTS namespaces and seccomp (`ADR-0034`).
- Cooperative, pure-state-machine Allotment GPU and memory leasing with fencing tokens and serving leases (`ADR-0031`, `ADR-0037`).
- Cache-aware sticky routing, SQLite pathway store with lexical and potion matchers, and Ed25519 signing.
- One 5-tier JIT compiler (`frontier` -> `local_llm` -> `cpu_arc` -> `plain_script` -> `fused_script`) emitting and consuming canonical `dag.v1` JSON/YAML graphs with Z3 subsumption checks and Simplex auto-deoptimization.
- Tri-language differential parity across Python (oracle), Go, and Rust.

The owner does not want:
- Fail-open fallbacks on solver timeouts, parse errors, unknown tools, or crashed verifiers.
- Any import from `coppice` or `sprig` inside `daisugi-core` (`ADR-0020`).
- Wall-clock budgets where cross-language agreement is required.
- Silent drops of opaque invariants or silent bypass of caller envelope ceilings.
- Disconnected promotion pipelines between `gardener`, `job improve`, and `callimprove`.

Open questions:
- None blocking seed generation; Rust remains frozen on newer Go-only stages (`allotment`, `dagcompile`) until promoted by the owner.
