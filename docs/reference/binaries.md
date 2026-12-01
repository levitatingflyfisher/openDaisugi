# The binaries

Which commands each binary carries. `tests/test_agents_binary_table.py` reads the two `daisugi`
rows and fails when they drift from the dispatch lists in the Go and Rust sources.

| Binary | Language | What it carries |
|---|---|---|
| `daisugi` (Python) | Python | Everything: the warden, verify, pathways, garden, router, orchestrator, supervisor, MCP server, onboarding, dashboard. The oracle. |
| `daisugi` (Go) | Go | These top-level commands: `warden`, `viz`, `install`, `recipe`, `pathways`, `gardener`, `tend`, `hook`, `distill-repeats`, `router`, `graft`, `rank`, `tree`, `agent-profiles`, `route`, `config`, `status`, `journal`, `job`, `dag`, `pando`, `willow` (also `room`), `start`, `generate-envelope`, `run`, `weave`, `orchestrate`, `mcp`, `onboard`, `tiers`, `models`, `pack`, `lora`, `setup`, `modules`, `dashboard`, `metrics`, `registry`, `batch`, `release`, `voice`, `verify`, `backup`, `restore`, `allotment`, `calls`, `improve`, `persona`, `steward`. Inside them, `daisugi warden audit` and `daisugi warden replay` print `is not in this binary yet.`, as do `dashboard --tui` and `--serve`, `pathways import` of a skill file with front matter this binary does not read, and a few conformance-record forms. |
| `daisugi` (Rust) | Rust | The same top-level commands as the Go binary, without allotment, calls and improve, which are Go only (ADR-0031, ADR-0036): `warden`, `viz`, `install`, `recipe`, `pathways`, `gardener`, `tend`, `hook`, `distill-repeats`, `router`, `graft`, `rank`, `tree`, `agent-profiles`, `route`, `config`, `status`, `journal`, `pando`, `willow` (also `room`), `start`, `generate-envelope`, `run`, `weave`, `orchestrate`, `mcp`, `onboard`, `tiers`, `models`, `pack`, `lora`, `setup`, `modules`, `dashboard`, `metrics`, `registry`, `batch`, `release`, `voice`, `verify`, `backup`, `restore`. Inside them, `daisugi warden audit`, `dashboard --tui` and `--serve`, and a few conformance-record forms print `is not in this binary yet.` |
| `daisugi-warden` | Go and Rust | The hook contract alone. |
| `coppice` | Go | The floor. |
| `sprig` | Go | The loop, plus `sprig-hook`, `sprig-mcp` and `weave`. (grove is retired: coppice replaced it.) |

The Go and Rust binaries link real Z3 5.1.0 statically and parse shell with tree-sitter-bash, the
same grammar the oracle uses. Each links only glibc (the Rust one also `libgcc_s`). A command a
binary does not carry prints `<command> is not in this binary yet.` and exits 2. The Rust binary
is frozen (`clients/rust/README.md`): it does not carry `job` or `steward`, and it still answers
the retired `gate` verb and the retired `install` flags that the Python and Go binaries no longer
have.
