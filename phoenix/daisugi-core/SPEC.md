# Spec: daisugi-core

Source: `SEED.md`. One fact per line. Every line has an ID (`S1`..`S64`). Never reuse an ID.

## Layer Boundary and Tri-Language Architecture
S1. `daisugi-core` is the lowest layer (`ADR-0020`): Python `src/opendaisugi/`, Go `clients/go/`, and Rust `clients/rust/` must never import `coppice`, `sprig`, or any UI/harness package.
S2. Python (`src/opendaisugi/`) is the verification oracle; Go (`clients/go/`) and Rust (`clients/rust/`) are independent native binaries linking Z3 5.1.0 statically and parsing shell commands with `tree-sitter-bash`.
S3. Cross-language determinism uses fixed step counts and byte/size caps, never wall-clock budgets, except where an explicit outer deadline forces fail-closed denial.
S4. Any command not carried by a port binary must print `<command> is not in this binary yet.` to stderr and exit with code `2`.
S5. Default data home resolves in strict order: `$OPENDAISUGI_HOME`, else `$XDG_DATA_HOME/opendaisugi`, else `$HOME/.opendaisugi`.

## Data Model, Predicate Algebra, and Z3 Envelope Verifier
S10. Every `ActionPlan` consists of ordered steps (`shell`, `file_read`, `file_write`, `network`, `mcp_call`, `agentic`, `task`, `human`, or custom typed steps) with unique `id` and `depends_on` list; `Envelope` carries `id`, `permissions`, `invariants`, `stakes`, optional `deadline`, `budgets`, and optional `parent`.
S11. `NaN` and `Infinity` are invalid everywhere in numeric envelope, plan, and budget fields; parsing must fail closed.
S12. `verify(plan, envelope, options)` executes in staged order: (1) DAG validation (duplicate step IDs short-circuit missing dependencies, which short-circuit cycle detection via original-orientation edge DFS); (2) permission and shell decomposition checks; (3) Z3 predicate-algebra checks via emitted SMT-LIB2 (`Z3_eval_smtlib2_string` or linked Z3 solver); (4) delegation subsumption (`edge_ok`).
S13. Shell commands are decomposed via `tree-sitter-bash` into ordered command heads, simple commands, literal redirects, and known command operand reads/writes (`cp`, `mv`, `tee`, `sed -i`, `dd of=`, `rm`, `tar`, `cat`, `grep -r`, `find`, `xargs`, and closed table entries); any unknown command write or unplaceable relative path after `cd` produces a violation.
S14. File-scope matching translates globs deterministically (`dialect.glob_regex`); directory trees require a covering `/**` glob, and relative paths resolve against the call's `cwd` (and `CLAUDE_PROJECT_DIR` when present: a write counts as inside the workspace only when inside both).
S15. Opaque invariants that no checker can evaluate always produce a violation at every stakes level, are refused by `warden register`, and never silently pass.
S16. A Z3 `unknown`, solver timeout, parse failure, unhandled step/permission type, or internal error fails closed with `ok: false` and a structured violation.
S17. Delegation and reuse obey strict subsumption (`CheckEnvelopeSubsumes` / `edge_ok`): child permissions, stakes, custom steps, deadlines, and budgets must stay inside the caller's envelope ceiling; solver model details are never leaked in violation messages.
S18. The conformance wire protocol (`docs/spec/conformance.md`, `v: 1`) reads one JSON case line per stdin (`kind: "verify"` or `kind: "decompose"`) and writes one JSON verdict line per stdout (`id`, `ok`, `violations` as `(stage, step)` pairs, optional `word_audit`, or `heads`/`commands`/`reads`/`writes`), emitting `{"id": ..., "error": ...}` on per-case errors without aborting the stream.

## Call-Time Warden and Standing Rules
S20. The Warden (`python -m opendaisugi.warden`, `daisugi-warden`, `daisugi warden check`) supports `--mode enforce|audit`, `--root DIR`, `--format claude|codex|pi|opencode|sprig`, and `--session ID`.
S21. Enforce mode is strictly fail-closed: unknown tools, malformed JSON payloads, payloads over `MaxPayloadBytes`, Z3 timeouts, or internal exceptions deny using the host format's deny contract.
S22. Audit mode records every evaluated decision and would-deny reason, returning allow except for standing hard-deny rules, which deny in every mode.
S23. Standing hard-deny rules unconditionally block: reads of protected secrets, writes to `daisugi` config (`config.yaml`) and OpenCode plugins, writes to Warden state (`warden/`, `router`, `journal`, `tree`, `weave`, `envelope_cache.db`), agent invocation of `daisugi rank record`, `daisugi warden disarm|arm|serve|register|init`, `daisugi install`, `daisugi graft install|remove`, `daisugi tree root|spawn|end|answer`, and agent shell writes to `pando/` stores.
S24. Session binding (`SEC-3`): a payload's `session_id` never selects an envelope; only an explicit `--session` CLI pin selects a registered envelope, and an unregistered pinned session fails closed instead of falling back to default.
S25. Operator-edited tool calls (`updatedInput`) must re-enter the full Warden pipeline before execution (`SEC-4`).
S26. Native Go and Rust `daisugi-warden` binaries execute verification inside a crash-guarded child process over a nonce-framed file descriptor (`fd 3`): any signal, panic, hang past deadline, or corrupted frame emits the host deny contract and never returns exit 0 allow.
S27. Host exit-code contracts: exit `0` carries JSON hook allow/deny/ask decisions for `STDOUT_BLOCK_FORMATS` (`claude` emits `hookSpecificOutput.permissionDecision` `"allow"|"deny"|"ask"`); `EXIT_CODE_FORMATS` return exit `2` on deny with refusal reason on stderr; CLI usage errors exit `2`.
S28. Resident Warden server (`daisugi warden serve`) listens on `<warden-root>/warden.sock` (`0600`), serves JSONL check requests for `pi` and `opencode` extensions, removes its socket on clean shutdown, and extensions fail closed with `"unreachable"` when no server answers.

## OS Fence and Sandbox
S30. `daisugi fence` enforces Linux Landlock path rules (`ro` and `rw`) and records a fence-run entry keyed by its own PID before execing the target command.
S31. `daisugi fence --sandbox` (`ADR-0034`) places bubblewrap (`bwrap`) in front of Landlock with isolated user, PID, IPC, and UTS namespaces, no capabilities, fresh `/proc`, `/dev`, and empty `/tmp`, plus a seccomp filter rejecting `io_uring`, keyrings, `bpf`, `perf_event_open`, `userfaultfd`, `kexec`, module loading, `open_by_handle_at`, and x32 syscalls with `EPERM` (killing foreign architectures).
S32. `<data home>/pando/` and `<data home>/warden/` are shut inside the fence by default; `--allow <dir>:rw` inside data home is refused, and a lead branch receives read-only `--allow <branch dir>` only.

## Allotment GPU Lease Ledger and Doors
S35. Allotment (`clients/go/allotment/`, `ADR-0031`, `ADR-0037`) implements a pure state machine `step : State x Event x Now -> State x [Effect]` with zero I/O and no wall-clock reads inside the core.
S36. Leases carry a monotonic fencing token across restarts, TTL, epoch, proven owner identity, yield kind (`interruptible`, `hold`, or `serve` with `serves` HTTP URL), and priority tuple `(band, bucket, laxity, affinity, arrival)` across four bands (`interactive`, `lead`, `scavenger`, `idle`).
S37. Serving leases (`allotment run --serve URL`) are skipped by same-band hold rules, preempted only by strictly higher bands or low host RAM (`min_ram_free_mb`), and the ledger retains the last 50 yield events.
S38. Allotment HTTP doors proxy model calls (`POST /v1/chat/completions`, `POST /v1/messages`), record structured call traces for `callimprove` (`ADR-0036`), and enforce token and lease budgets.

## Router, Garden, Pathways, and Signing
S40. The cache-aware sticky Router (`ADR-0015`) proxies Anthropic Messages and OpenAI chat completions (buffered and streamed), records `elapsed_ms`, enforces standing graft/redirect rules, and preserves byte-identical wire requests across Python, Go, and Rust.
S41. The Pathway store uses SQLite (`pathways.db`) with lexical feature hashing as default matcher (`ADR-0019`) and optional SHA-256-pinned `potion` embeddings (`ADR-0021`); MiniLM/INT8 remain Python-only and refused in Go/Rust.
S42. Pathway bundles, contracts, and release manifests are signed and verified with Ed25519 keys (`daisugi registry`, `daisugi release keygen|sign|verify`); registry git invocations scrub inherited `GIT_*` variables and forbid parent traversal.

## Unified 5-Tier Self-Compiling DAG Engine (`dagcompile`, `dag.v1`)
S50. Every compilable workflow (`job.yaml`, pathway graph, or door call group) compiles along one 5-tier JIT ladder (`ADR-0039`):
    - Tier 0 `frontier` (frontier LLM, Z3 action envelope check)
    - Tier 1 `local_llm` (smaller/local LLM, 100% structured / 90% prose held-out replay)
    - Tier 2 `cpu_arc` ($0 regex/JSONPath fast path + optional tiny extractor, Draft-07 param schema, pure-stdlib Python `solve(params)`, 100% stored + mutated held-out variants in offline `bwrap` + `python3 -I -S -E` AST sandbox)
    - Tier 3 `plain_script` ($0 deterministic CPU script, purity + SHA-256 digest + offline sandbox at 100%)
    - Tier 4 `fused_script` ($0 single-process compound script over maximal single-producer/single-consumer chains, proven via `verify.CheckEnvelopeSubsumes(outer >= fused)` + `verify.Verify`, with embedded reversible `FusionRecord`)
    - Non-compilable `human` approval step (never compiled or fused).
S51. Identical inputs with conflicting recorded outputs fail closed (`non-deterministic`) and never promote to `cpu_arc` or `plain_script`.
S52. Tier 4 fusion fails closed whenever the DAG lacks a parent Z3 envelope ceiling, Z3 returns `sat`/`unknown`/error, a chain contains a `human` approval step or `on_fail` redo loop, or any node has fan-out > 1 or fan-in > 1.
S53. The Simplex runtime supervisor runs 1-in-N shadow checks (default `N = 20`) against the higher tier over a sliding window (`Window = 10`); exceeding the miss budget (`0` for structured, `1` for prose) unfolds any `fused_script` via `UnfoldNode` and demotes the node one tier upward (`plain_script -> cpu_arc -> local_llm -> frontier`).
S54. Canonical `dag.v1` JSON schema requires top-level keys `schema_version` (`"dag.v1"`), `id`, `name`, `source`, `envelope_id`, `nodes` (each with `id`, `label`, `kind`, `tier`, `tier_rank`, `tier_badge`, `original_tier`, `envelope_id`, `fused`, `inputs`, `outputs`, `depends_on`, `stats`), `edges` (`id`, `from`, `to`, `label`, `artifact`, `type`), `fusion_records`, and `metrics`.
S55. CLI surface for unified DAGs: `daisugi dag inspect <PATH> [--json] [--dot]`, `daisugi dag compile <PATH> [--no-fuse] [--dry-run] [--apply] [--min-runs N] [--json]`, and `daisugi dag export-json <PATH> [--out FILE] [--fuse]`.

## Fixed Parts (Not Regenerated)
S60. `docs/spec/conformance.md` wire protocol (`v: 1`), `clients/fixtures/` golden corpora, `clients/ADJUDICATIONS.md`, `phoenix/laws/golden_tri_laws.json`, `dag.v1` JSON schema, and `tests/test_layer_boundary.py` are fixed contracts.
S61. The pinned native prefix (`clients/go/scripts/native.sh`: Z3 5.1.0, tree-sitter-bash, libghostty-vt) and Ed25519 key formats are fixed.
