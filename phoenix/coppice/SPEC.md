# Spec: coppice

Source: `SEED.md`. One fact per line. Every line has an ID (`S1`..`S55`). Never reuse an ID.

## Architecture and Implementation Roles
S1. `coppice` sits above `daisugi-core` (`ADR-0020`): Go `harness/coppice` is the primary floor implementation linking `clients/go/pando` and `clients/go/allotment`; Rust `harness/coppice-rs` is the frozen twin (`1,541` compare cases); Python has no floor server (`ADR-0030`).
S2. `coppice` never decides policy itself; it forwards tool checks to the Warden, persists pane layout and audit journals, enforces socket authorization, and renders the operator UI.

## Unix Socket Protocol (Version 1) and Role Authorization
S10. The server listens on one Unix domain socket (`0600`) inside a `0700` directory; `server.status` reports `"protocol": 1`.
S11. Every accepted connection checks peer UID (`SO_PEERCRED`); any mismatch or unreadable UID receives one `unauthorized` JSON error line and immediate socket close before reading any request.
S12. Kernel peer-PID and session placement (`SO_PEERCRED` + `/proc/<pid>/stat` field 22 start-time binding) classifies connections as `operator`, `pane`, or `plugin`; a `hello` message can only narrow rights (`role: "pane"`), never escalate a pane or unplaceable peer to `operator`.
S13. `agent.allow` from any `pane`, `plugin`, or unplaceable peer is unconditionally refused with `unauthorized` and `a pane can propose. It cannot allow.`; `agent.deny` from a pane is allowed only for the steward pane currently holding that exact ask.
S14. Operator-only verbs (`floor.chat`, `floor.talk`, `floor.steward`, `floor.machines`, `task.set_steward`, `agent.set_mode`, `agent.set_model`, `agent.set_route`, `agent.move`) return `unauthorized` to any pane, plugin, or unplaceable peer; named web tokens receive `the chat is for the owner's own sign-in.` on `floor.chat` and `pane.messages`.
S15. Pane sandboxing (`ADR-0034`) defaults to `sandbox = "auto"` (enables bubblewrap + Landlock fence when userns probe passes, warns explicitly otherwise); `sandbox = "on"` fails closed; `sandbox = "off"` disables bwrap; the steward session is never bubblewrapped (stays fenced).

## Honest State Provenance Law
S20. Every pane state object carries `{state, source, detail}`; valid sources are a closed set (`warden-hook`, `pane-poll`, `process`, `operator`, `adapter`, `unknown`).
S21. If a pane has a missing, null, blank, or unrecognized `source`, or if a detector/adapter fails to match, the state resolver forces `state = "unknown"` and `source = "unknown"` (or `source = null` in raw protocol row with `state = "unknown"`); it never guesses `running`, `working`, `idle`, or `ok`.
S22. A pane connection may call `pane.report_state` only for its own pane ID and never with `source: "operator"`.
S23. Ended panes appear in Recent with Resume metadata; restored panes lacking a recorded session ID or matching adapter start in state `unknown` with explicit diagnostic detail.

## Operator Console UI (Tab 1)
S30. The web console exposes exactly two top-level tabs: `Coppice Console` and `Action-DAG Studio`, replacing legacy multi-view toolbars, with zero terminal-only key hints (`ctrl-space` forbidden) and zero plain-text sign-in tokens rendered in settings.
S31. Desktop layout (`> 640 px`) uses a 2-pane split (Pane Roster on the left, Warden Approval Queue + Selected Pane Composer + Event/Journal Timeline on the right); mobile layout (`<= 640 px`, verified at `390 px`) uses a fixed bottom navigation bar, single-column stacked cards, zero horizontal overflow, and `>= 44 px x 44 px` touch targets on all controls.
S32. Pane Roster displays semantic role and workspace labels, harness badge (`claude`, `codex`, `agy`, `sprig`, `pi`, `opencode`), model label, token/cost meter (`$0 compiled` when served by compiled pathway/script), active Z3 envelope badge, and paired `(state, source)` provenance pill.
S33. Warden Approval Queue pins at the top with a live count badge and three single-line actions per card: `Approve`, `Deny`, and `Edit & Re-verify` (inline editor re-running deterministic envelope validation before allowing approval).
S34. Selected Pane Composer always names the exact target pane, displays delivery status, and offers an immediate `Send now` action; answering cards or switching filters preserves exact scroll position without thrash.
S35. Event/Journal Timeline provides filter chips (`All`, `Denied`, `Compiled $0`, `Waiting`) and shows timestamp, pane, action summary, verdict/JIT tier badge, Z3 clause, latency, and token/cost delta.

## Interactive Action-DAG Studio UI (Tab 2)
S40. The Studio renders an interactive pan/zoom/drag SVG + HTML5 DAG canvas with `Fit View`, topological `Auto-Layout`, 3 preloaded sample DAGs, and `+ New Empty DAG`.
S41. Node cards display label, step ID, 5-tier JIT badge (`Frontier LLM`, `Local LLM`, `CPU-ARC Script`, `Plain Script`, `Fused Script`, `Pathway`, or `Human approval`), Z3 envelope scope, latency, token cost, and shadow-check health bar.
S42. Edge wiring and DAG imports enforce instant deterministic cycle detection rejecting self-loops, 2-node cycles, multi-node cycles, and disconnected cycles with the exact cycle path while leaving the graph unchanged.
S43. Interactive compilation actions support: `Promote Down 1 Tier (CPU-ARC)`, `Fold Adjacent Scripts` (linear single-producer/single-consumer chains), `Simulate Miss -> Auto-Demote` (unfolding fused nodes and stepping upward on the JIT ladder), `Run DAG Walk` along topological generations, and live Baseline vs Compiled cost/token rollup.
S44. `Export / Import` supports lossless `dag.v1` JSON and YAML round-trip preserving every node, `depends_on` edge, JIT tier, Z3 envelope scope, stats, fusion records, prompt/script body, and layout coordinates, rejecting cyclic graphs, duplicate step IDs, or dangling dependencies.

## Strict CSP, Zero-CDN, and Security Headers
S50. Every HTTP response from `coppice` web server (including 404/405 refusals) sets:
    - `Content-Security-Policy: default-src 'self'; connect-src 'self'; img-src 'self'; script-src 'self'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`
    - `X-Content-Type-Options: nosniff`
    - `Referrer-Policy: no-referrer`
    - `Cache-Control: no-cache`
S51. Framed plugin/view responses tighten CSP to `frame-ancestors 'self'; sandbox allow-scripts`.
S52. Zero external CDN URLs (`http://` or `https://` `<script>`, `<link>`, `@import`, or font URLs), zero inline `<script>`, zero inline `<style>`, and zero inline `on*` event attributes are permitted anywhere in the shipped web bundle.

## Fixed Parts (Not Regenerated)
S55. `harness/coppice/PROTOCOL.md` (v1), `harness/coppice/testdata/protocol` corpus, exact CSP string, `dag.v1` schema, and `phoenix/laws/golden_tri_laws.json` are fixed contracts.
