# openDaisugi Liquid UI Add-On (`liquid.v1`)

A self-contained, zero-CDN add-on that turns ad-hoc operational problems into focused editorial surfaces bounded by explicit Z3 Warden envelopes.

Instead of letting a model output raw HTML, inline scripts, or card-soup templates, an agent emits a small typed `liquid.v1` JSON document composed from 12 editorial primitives. `liquid_compiler.py` validates every field, blocks XSS and external assets fail-closed, verifies every action against a declared Warden capability envelope, and compiles deterministic warm-paper HTML, CSS, and inline SVG.

## Package Layout

This directory has zero imports from parent packages and can move into a standalone repository as-is:

- `schema.json`: Draft 2020-12 JSON Schema for `liquid.v1`.
- `liquid_compiler.py`: Fail-closed validator, Warden action verifier, and deterministic HTML/SVG compiler.
- `liquid_editorial.css`: Butterick, Vignelli, and Tufte editorial stylesheet (`#faf8f3` warm paper, 2px/1px hanging rules, tabular numerals, 390px responsive, `>= 44px` tap targets).
- `liquid_runtime.js`: Strict-CSP (`script-src 'self'`) runtime for table sorting/filtering, checklists, copy/download, and Warden action receipts.
- `synthesize_liquid.py`: Prompt-to-Liquid-UI synthesizer supporting offline `--dry-run` and live `sprig --wire gemini`.
- `serve_liquid.py`: Local HTTP preview server (`/api/liquid/action`, `/api/liquid/synthesize`) and `--export-static` bundle builder.
- `demos/`: Four problem-driven `liquid.v1` surfaces (Release Readiness, Multi-Vendor Part Sourcing, Model Benchmark Workbench, Weekly Priority Brief).
- `test_liquid_ui.py`: Full security, envelope, determinism, synthesizer, and server test suite.

## 12 Editorial Primitives

| Primitive | Role |
|---|---|
| `masthead` | Hanging 2px rule, kicker, serif display headline, summary (`<= 64ch`), provenance metadata |
| `kpi_strip` | 2 to 5 hairline tabular numerals with zero boxes |
| `ledger_table` | Sortable, filterable ledger that reflows cleanly at 390px |
| `dual_chart` | Side-by-side inline Tufte SVGs (`sparkline`, `bar`, `sawtooth`) |
| `diff_view` | Escaped monospace policy/code diff with line numbers |
| `approval_gate` | Interactive Approve/Deny gate explicitly bound to a declared `warden_envelope` |
| `split_compare` | 2 to 3 structured option columns with hanging rules |
| `timeline` | Chronological milestone ledger with actor and status |
| `checklist` | Interactive verification list with live completion counter |
| `form_bar` | Typed action form validated against `args_schema` and `warden_envelope` |
| `callout_note` | Left-rule editorial note (`info`, `warn`, `proof`) |
| `artifact_preview` | Escaped code, config, or spoken digest with Copy and Download controls |

## Quick Start

Validate and compile a single surface:

```bash
python3 addons/liquid-ui/liquid_compiler.py addons/liquid-ui/demos/01_release_readiness.json --check
```

Synthesize a surface from a prompt offline (`$0`) or live via Gemini:

```bash
python3 addons/liquid-ui/synthesize_liquid.py --dry-run "Compare two inverter quotes under $900"
python3 addons/liquid-ui/synthesize_liquid.py --wire gemini --model gemini-4-neon "Triage failing nightly builds"
```

Run the interactive local workbench or export a static bundle:

```bash
python3 addons/liquid-ui/serve_liquid.py --port 8098
python3 addons/liquid-ui/serve_liquid.py --export-static /tmp/liquid-ui-preview
```

Run tests:

```bash
uv run pytest -q addons/liquid-ui/test_liquid_ui.py
```
