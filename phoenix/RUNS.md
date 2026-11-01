# Runs

Regeneration ledger for the four Daisugi family BitterPhoenix pillars.

| Date | Pillar | Target | Spec commit | Laws | Table | Owner pick | Note |
|---|---|---|---|---|---|---|---|
| 2026-11-23 | daisugi-core | baseline (Python + Go + Rust) | baseline | see `tri_parity.json` | `phoenix/REPORT.md` | baseline | Initial BitterPhoenix seed extraction and tri-language differential audit |
| 2026-11-23 | pando | baseline (Go + Rust + Python RO) | baseline | see `tri_parity.json` | `phoenix/REPORT.md` | baseline | Initial seed; surfaced Rust missing `store.json` `mode: corpus` |
| 2026-11-23 | coppice | baseline (Go + Rust) | baseline | see `tri_parity.json` | `phoenix/REPORT.md` | baseline | Initial seed; strict CSP + honest `unknown` provenance verified |
| 2026-11-23 | sprig | baseline (Go + Rust) | baseline | see `tri_parity.json` | `phoenix/REPORT.md` | baseline | Initial seed; surfaced Go `master` `--pando-store none` bug and Rust missing `--pando-store` |
