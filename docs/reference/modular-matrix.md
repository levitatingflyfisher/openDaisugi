# openDaisugi Comprehensive Modular Compatibility Matrix

Generated: 2026-11-23T12:01:27Z  
Git commit: `b932ac3b50fc`  
Execution mode: 100% offline loopback (zero live cloud calls, zero real `claude` invocations).

## Executive Summary

| Suite | Result | Passed | Failed | Skipped | Elapsed |
|---|---|---:|---:|---:|---:|
| Python Modular Matrix (`tests/matrix/test_modular_matrix.py`) | **PROVED PASS** | 30 | 0 | 0 | 10.14s |
| Go Cross-Module Matrix (`clients/go/internal/matrix`, `-race -p 1`) | **PROVED PASS** | 15 | 0 | 0 | 2.56s |
| Layer Boundary Guard (`tests/test_layer_boundary.py`, ADR-0020) | **PROVED PASS** | 4 | 0 | 0 | 5.05s |
| Live `bwrap` Nested User Namespace Probe | **KNOWN SANDBOX LIMIT** | - | - | - | - |

Total automated cells verified: **45 passed** (30 Python + 15 Go test/subtest cells) plus **4** ADR-0020 layer boundary checks.

## Status Definitions

- **PROVED PASS**: Executed end-to-end against real openDaisugi Python and Go code with deterministic offline fixtures and verified assertions.
- **KNOWN SANDBOX LIMIT**: Host or container kernel restriction prevents live execution of an OS primitive (for example nested `CLONE_NEWUSER` for `bwrap`); static config, argv, and fail-closed guards are still proved.
- **REAL GAP / BUG FOUND**: Missing wire or module support verified by an executable reproduction test.

## Axis 1: Harnesses (5)

| Harness | Coverage | Status |
|---|---|---|
| `agy` wire (`stream-json`) | Profile validation, persistent NDJSON `sprig --wire agy`, warden enforcement, fail-closed on `denied_actions` | **PROVED PASS** |
| `sprig` | Real Go binary across OpenAI, Anthropic, `agy`, Pando chat/corpus, external MCP, allotment door, warden toggles | **PROVED PASS** |
| `codex`-shape | Scratch HOME install (`hooks.json`, `config.toml` MCP, `opendaisugi.rules`), PreToolUse hook allow/deny | **PROVED PASS** |
| `opencode`-shape | Plugin v1 (`server`) + v2 (`setup`) contract, `fmt=opencode` allow/deny, standing guard on `daisugi-warden.ts` in enforce and audit | **PROVED PASS** |
| `mock-claude` fixture | Scratch HOME `settings.json` + `.claude.json` install, PreToolUse hook allow/deny/fenced-fail-closed, zero real `claude` CLI calls | **PROVED PASS** |

## Axis 2: Model Wires (4)

| Model Wire | Endpoints and Streaming | Status | Notes |
|---|---|---|---|
| OpenAI-compat | `/v1/chat/completions` (JSON + SSE) | **PROVED PASS** | Python `llm_client` + `router_asgi`, Go `router.Server` + `allotment.Door` + `sprig` |
| Anthropic-compat | `/v1/messages` + `/v1/messages/count_tokens` (JSON + SSE) | **PROVED PASS** | Python `llm_client` + `router_asgi`, Go `router.Server` + `sprig` |
| Local `llama-server`-compat | Loopback `/v1/chat/completions` + `/v1/messages` (JSON + SSE, upstream 404 on `count_tokens`) | **PROVED PASS** | Router answers `count_tokens` locally (200) when `upstream_kind=anthropic-compatible`, `$0` local pricing |
| Gemini via OpenAI-compat or `agy` wire | `openai/gemini-2.5-flash` and `wire: agy` (`gemini-2.5-flash`) | **PROVED PASS** | Works end-to-end across Python and Go profiles, `llm_client`, and `sprig` |
| Gemini native wire (`/v1beta/models/...:generateContent`) | Native Gemini REST JSON + SSE (`contents` / `candidates` / `usageMetadata`) | **REAL GAP / BUG FOUND** | See Real Gaps Found below: `llm_client.resolve_wire('gemini/...')` raises error; `allotment.Door` rejects with HTTP 403 fail-closed (`does not know the call`); router passes fail-open without Gemini usage metering |

## Axis 3: Memory Systems (4 + Combined)

| Memory System | Behavior Verified | Status |
|---|---|---|
| `none` (stateless) | `--pando-store none` creates zero store files and exposes zero `mcp__pando__*` tools | **PROVED PASS** |
| `pando-chat` (`mode: chat`) | Logs new harness turns into `main/`, injects view, exposes `mcp__pando__recall/zoom/date`, Python read-only oracle parity | **PROVED PASS** |
| `pando-corpus` (`mode: corpus`) | Strictly read-only in harness (`ReadOnly == true`), zero writes to `main/` while view and recall stay available | **PROVED PASS** |
| `external-mcp-memory` | Real stdio JSON-RPC 2.0 semantic-memory MCP server mounted beside daisugi; warden `mcp_allowlist` gates each tool | **PROVED PASS** |
| `pando-chat + external-mcp` | Both Pando (`mcp__pando__recall`) and external semantic-memory (`mcp__mem__semantic_search`) offered simultaneously with zero collision | **PROVED PASS** |

## Axis 4: Module Feature-Flag Toggles (ON / OFF)

| Module | Mode / Toggle | Verified Behavior | Status |
|---|---|---|---|
| `warden` | `enforce` | Allows in-envelope calls (exit 0), denies out-of-envelope calls (exit 2), denies unreachable resident warden inside `DAISUGI_FENCED=1` (exit 2) | **PROVED PASS** |
| `warden` | `audit` | Allows ordinary out-of-envelope calls while writing `would_deny: true` to `audit/*.jsonl`; still denies standing rules (exit 2) | **PROVED PASS** |
| `warden` | `off` (`DISARMED` / `--warden=false`) | Bypasses envelope checks cleanly; `--warden=false` prints explicit off notice to stderr | **PROVED PASS** |
| `fence` | `on` (plan + sandbox wiring) | Python `fence.plan`/`fence.sandbox` and Go `fence.Plan`/`fence.Sandbox` emit Landlock + bwrap rules (`--unshare-user`, `--cap-drop ALL`, `.claude/.codex/.gemini` ro, secrets hidden) | **PROVED PASS** |
| `fence` | `on` (live `bwrap` execution) | Live execution probe: `outer container blocks nested userns: bwrap: Creating new namespace failed: Function not implemented` | **KNOWN SANDBOX LIMIT** |
| `fence` | `off` | Unfenced direct execution without `DAISUGI_FENCED` or sandbox wrapper | **PROVED PASS** |
| `router` | `rules` | Downgrades easy prompts to cheap/local model, keeps hard prompts on frontier model | **PROVED PASS** |
| `router` | `switchyard` (`external`) | Renders valid v1 TOML, rewrites request model to `route_id`, meters from `x-model-router-selected-model` header | **PROVED PASS** |
| `router` | `knn` | Similarity-weighted routing from SQLite `OutcomeStore` selects higher-scoring cheap model | **PROVED PASS** |
| `router` | `off` | Passthrough untouched under `tier-off` | **PROVED PASS** |
| `allotment` + CPU-ARC door | `on` | Synthesizes, verifies (10/10 sample + 10/10 variant), applies `$0` local script rule, serves non-shadow calls with zero upstream hits, records JSONL under `calls/` | **PROVED PASS** |
| `allotment` + CPU-ARC door | `off` | Direct upstream passthrough with zero door call records written | **PROVED PASS** |
| `garden` / pathways | `on` vs `off` | ON: stores and verifies proved pathway inside caller envelope ceiling and rejects narrower ceiling. OFF: `pathway_store=False` / matcher `none` disables lookup cleanly | **PROVED PASS** |
| `coppice` | `on` vs `off` | ON: `PaneStateEvent` source precedence, `done` restricted to `process`/`headless`, `blocked+warden` requires `Ask`, out-of-enum turns to `None` (`unknown` invariant), pane-prefix routing. OFF: standalone headless CLI, ADR-0020 zero upward imports | **PROVED PASS** |

## Known Sandbox Limits

1. **Live `bwrap` inside outer container userns**: `outer container blocks nested userns: bwrap: Creating new namespace failed: Function not implemented`. Static `fence.Plan`/`fence.Sandbox` generation, `callimprove.Sandbox.BwrapArgs()` fail-closed checks, and `DAISUGI_FENCED=1` resident-warden fail-closed tests all pass. In CPU-ARC tests, Go falls back to `python3 -I -S -E` with AST purity gate and rlimits only when the host blocks nested `CLONE_NEWUSER`; production `DefaultSandbox()` stays fail-closed (`RequireBwrap: true`).

## Real Cross-Module Bugs Caught and Fixed

1. **`sprig --pando-store none` silently created a literal `pando/none/` store and logged conversations into it** (`harness/sprig/cli.go`): The CLI help documents `--pando-store none` as logging nowhere, matching `--tools none`, but `cli.go` passed the literal string `"none"` straight to `pando.OpenHarness`, where `ValidStore("none")` is true. Fixed in `harness/sprig/cli.go` so `--pando-store none` (or `SPRIG_PANDO_STORE=none`) overrides profile/env store defaults, disables Pando cleanly, creates zero files under `pando/`, and prints `pando.NoStoreNotice`. Locked with regression test `TestPandoStoreNoneOverridesEnvAndLogsNowhere` in `harness/sprig/pando_test.go` and verified in both Python and Go matrix suites.

## Real Gaps Found

1. **Native Gemini REST wire (`/v1beta/models/<model>:generateContent` and `:streamGenerateContent`) is not yet wired across three modules:**
   - **`llm_client` (Python + Go)**: `resolve_wire('gemini/gemini-2.5-flash')` and Go `llm.ResolveWire` reject the `gemini/` prefix (`no model wire`). Today Gemini models work via OpenAI-compatible endpoints (`openai/gemini-2.5-flash`) or via the `agy` CLI wire (`wire: agy`).
   - **`allotment.Door` (Go)**: `clients/go/allotment/door.go` checks a fixed `modelCalls` path map that omits `/v1beta/models/...:generateContent`. A native Gemini POST fails closed with HTTP 403 (`the allotment door does not know the call POST /v1beta/models/...:generateContent, so it does not pass it`) and records 0 entries under `calls/`.
   - **`router` (`router_asgi.py` and `clients/go/internal/router/server.go`)**: Only `/chat/completions` and `/v1/messages` are parsed for routing and token usage. A native `/v1beta/models/...:generateContent` call passes through fail-open (preserving the turn) with unmeasured Gemini `usageMetadata`.
   - **Exact repro**: Run `pytest tests/matrix/test_modular_matrix.py -k test_wire_3_gemini_compat_supported_paths_and_native_gap -v` and `(cd clients/go && GOMEMLIMIT=1800MiB go test -race -p 1 -run TestMatrixMultiWireRouterAndAllotment/Gemini_Wire ./internal/matrix/...)`.

## Detailed Executed Matrix Cells

### Python Matrix Cells (`tests/matrix/test_modular_matrix.py`)

| Test Cell | Outcome |
|---|---|
| `tests/matrix/test_modular_matrix.py::TestAxis1Harnesses::test_harness_1_agy_stream_json_and_fail_closed_denied_action` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis1Harnesses::test_harness_2_sprig_end_to_end` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis1Harnesses::test_harness_3_codex_shape_install_and_hook` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis1Harnesses::test_harness_4_opencode_shape_plugin_and_standing_guard` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis1Harnesses::test_harness_5_mock_claude_hook_settings_fixture_no_real_claude` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_1_openai_compat_json_and_sse[False]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_1_openai_compat_json_and_sse[True]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_2_anthropic_compat_json_and_sse[False]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_2_anthropic_compat_json_and_sse[True]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_3_gemini_compat_supported_paths_and_native_gap` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_4_llama_server_local_compat_and_local_count_tokens[False]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis2ModelWires::test_wire_4_llama_server_local_compat_and_local_count_tokens[True]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis3MemorySystems::test_memory_1_none_stateless` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis3MemorySystems::test_memory_2_pando_chat_read_write_and_python_oracle_parity` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis3MemorySystems::test_memory_3_pando_corpus_strictly_read_only` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis3MemorySystems::test_memory_4_external_mcp_and_5_combined_with_pando` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_1_warden_enforce_audit_off_and_unreachable_fail_closed` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_2_fence_on_vs_off_wiring` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_3_router_rules_switchyard_knn_off` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_4_allotment_cpu_arc_door_on_vs_off` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_5_garden_pathways_on_vs_off` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::TestAxis4ModuleToggles::test_toggle_6_coppice_on_source_unknown_invariants_vs_off_headless` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[openai-none-enforce-rules]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[openai-pando-chat-audit-off]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[openai-pando-corpus-off-rules]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[anthropic-none-enforce-rules]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[anthropic-pando-chat-enforce-switchyard]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[llama-server-pando-corpus-audit-rules]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[agy-none-enforce-off]` | **PASSED** |
| `tests/matrix/test_modular_matrix.py::test_orthogonal_cross_axis_matrix[agy-pando-chat-off-off]` | **PASSED** |

### Go Cross-Module Matrix Cells (`clients/go/internal/matrix/matrix_test.go`)

| Test / Subtest | Outcome | Duration |
|---|---|---:|
| `TestMatrixMultiWireRouterAndAllotment` | **PASS** | 3.29s |
| `TestMatrixMultiWireRouterAndAllotment/RouterModes_Anthropic_And_OpenAI_JSON_And_SSE` | **PASS** | 0.08s |
| `TestMatrixMultiWireRouterAndAllotment/RouterModes_Anthropic_And_OpenAI_JSON_And_SSE/rules` | **PASS** | 0.02s |
| `TestMatrixMultiWireRouterAndAllotment/RouterModes_Anthropic_And_OpenAI_JSON_And_SSE/off` | **PASS** | 0.02s |
| `TestMatrixMultiWireRouterAndAllotment/RouterModes_Anthropic_And_OpenAI_JSON_And_SSE/switchyard` | **PASS** | 0.01s |
| `TestMatrixMultiWireRouterAndAllotment/RouterModes_Anthropic_And_OpenAI_JSON_And_SSE/knn` | **PASS** | 0.03s |
| `TestMatrixMultiWireRouterAndAllotment/LlamaServer_LocalCompat_CountTokens_And_SSE` | **PASS** | 0.01s |
| `TestMatrixMultiWireRouterAndAllotment/Allotment_CPU_ARC_Door_ON_vs_OFF` | **PASS** | 2.72s |
| `TestMatrixMultiWireRouterAndAllotment/Gemini_Wire_SupportedOpenAI_And_NativeGenerateContent_Gap` | **PASS** | 0.00s |
| `TestMatrixSprigCrossModuleComposition` | **PASS** | 5.33s |
| `TestMatrixSprigCrossModuleComposition/Sprig_Wires_OpenAI_Anthropic_Agy_With_WardenEnforce_Audit_Off_Unreachable` | **PASS** | 0.29s |
| `TestMatrixSprigCrossModuleComposition/MemorySystems_None_PandoChat_PandoCorpus_ExternalMCP_And_Combined` | **PASS** | 0.16s |
| `TestMatrixSprigCrossModuleComposition/Sprig_Through_AllotmentDoor_ON_vs_OFF` | **PASS** | 1.11s |
| `TestMatrixFenceAndWardenFailClosed` | **PASS** | 0.07s |
| `TestMatrixPathwaysAndCoppiceToggle` | **PASS** | 0.00s |

## Reproduction Commands

```bash
# Python comprehensive modular matrix
PYTHONPATH=src pytest tests/matrix/test_modular_matrix.py -v

# Go cross-module composition matrix with race detector
(cd clients/go && GOMEMLIMIT=1800MiB go test -race -p 1 -v ./internal/matrix/...)

# ADR-0020 layer boundary guard
PYTHONPATH=src pytest tests/test_layer_boundary.py -v

# Regenerate this report and JSON artifact
python3 scripts/run_modular_matrix.py
```
