# AGENTS.md (web-studio)

## How this app is built (BitterPhoenix)

- `build/` is generated from `SEED.md`, `SPEC.md`, and `LAWS.md`. Change the spec, not the code.
- "Add detail" means a `SPEC.md` edit, then a fresh regeneration into `build/`.
- Never edit `LAWS.md` or `laws/` during a build session. Run them with:
  `node --test web-studio/laws/*.test.mjs`
- Every generated file in `build/` must have zero external CDN dependencies and comply with strict CSP (`script-src 'self'; style-src 'self'`).
- A regenerated build replaces the shipped surface only when every law passes and the owner has reviewed the design-differences table in `runs/`.
