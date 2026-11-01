# Laws: sprig

A law is a rule the build must always keep, written so a machine can check it.
The build session runs these checks and must not edit them. Only a lead or the owner changes laws.

| ID | Law | Check | Why |
|----|-----|-------|-----|
| L1 | `--pando-store none` overrides `$SPRIG_PANDO_STORE`, logs nowhere, creates no `pando/none` directory, mutates zero existing stores, and prints `NoStoreNotice` on stderr. | `scripts/run_tri_parity.py` (`sprig_pando_store_none`) | Catches opt-out regression where literal `"none"` created a store directory |
| L2 | `--readonly` and `mode: corpus` stores expose read-only Pando view + `recall`/`zoom`/`date` tools while mutating zero bytes on disk. | `harness/sprig/pando_test.go` (`TestCorpusStoreIsReadOnlyInSprig`) | Protects parent/corpus memory from unintended writes |
| L3 | Branch scoping (`DAISUGI_PANDO_BRANCH` + `SPRIG_PANDO_PARENT`) writes turns strictly into the child's branch while exposing both parent and branch views, and `DAISUGI_PANDO_SKIP=1` writes nowhere. | `harness/sprig/pando_test.go` | Enforces `ADR-0038` trees-of-conversations isolation |
| L4 | Every tool call passes the fail-closed Warden (`--warden=true` default); an unreachable, crashing, or denying Warden blocks tool execution and never executes the tool. | `scripts/run_tri_parity.py` (`sprig_warden_fail_closed`) | Holds `VISION.md` loop invariant: every tool call passes the warden |
| L5 | Provider-agnostic HTTP wires (`openai`, `anthropic`) execute a deterministic loopback turn with `--tools none`, emit clean stdout / `--json` output, refuse redirects, and scrub keys from subprocesses. | `scripts/run_tri_parity.py` (`sprig_http_wire_loopback`) | Pairs with safety laws so the loop still runs end-to-end on any OpenAI/Anthropic-compatible endpoint |
| L6 | Exit codes match exact CLI contract (`0` ok / `--version`, `1` runtime/no-task/`--resume`-without-`--session-dir`, `2` bad flag/wire/key-fd/spawn-wall). | `scripts/run_tri_parity.py` (`sprig_cli_exit_codes`) | Composable automation contract (`clig.dev`) |
| L7 | Self-summary hook (`<pando-line>...</pando-line>`) preserves agent-authored bottom-line summaries into `Message.Line` (`<= 512` bytes) for zero-model Pando indexing. | `scripts/run_tri_parity.py` (`pando_mline_bypass`) | Keeps daytime agent runs free of extra summarization model loads |

Run the tri-language differential laws:

```bash
python3 scripts/run_tri_parity.py --pillar sprig
```

Run Go and Rust `sprig` tests directly:

```bash
(cd harness/sprig && go test -race -p 1 ./...)
(cd harness/sprig-rs && cargo test)
```
