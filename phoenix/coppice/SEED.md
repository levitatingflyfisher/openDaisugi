# Seed: coppice

Written from `VISION.md`, `harness/coppice/PROTOCOL.md`, `coppice-jank.md` (18 Nov 2026), `ADR-0020`, `ADR-0030`, `ADR-0034`, and the BitterPhoenix `coppice` Web Studio & Action-DAG Builder contract (`#64`). Agents may add to "Distilled" but never change "Raw".

## Raw

1. From `VISION.md` (Three parts):
   > **coppice** (the floor): panes, state, prompt, steer, phone, voice, steward. What must stay true: every state it shows has a source; `unknown` when none.

2. From `harness/coppice/PROTOCOL.md`:
   > The server listens on one unix socket (`0600` in a `0700` dir). On every accepted connection the server reads the peer uid. A peer whose uid is not the server's own uid gets `unauthorized` and the connection closes.
   > A pane can propose. It cannot allow. `agent.allow` from a pane is always refused. Only the operator names a steward, talks to the floor's steward, sets an agent's mode, model, or route, or reads another pane's messages.

3. From `coppice-jank.md` (18 Nov 2026):
   > - Approvals are hard to reach and phone sign-in is a chore.
   > - A message to an agent says "Queued until ready" and gets stuck with no "Send now" button.
   > - State words are wrong or contradict each other ("working" at prompt, "idle" while waiting on a person).
   > - First screen is warnings and jargon ("daisugi is off", cut-off fence text, "route ?", "model ?").
   > - Ten view buttons (Tree, Cards, Kanban, Colony, Shift log, Grid, Inbox, Status, Pando, Minimap), and none is the one he wants.
   > - Agents get names like "claude-myapp" and "claude-myapp-2" so you cannot tell them apart.
   > - Settings leaked the sign-in token in plain text.
   > - Web tile showed terminal key hints ("ctrl-space leaves").
   > - Phone page froze or jumped scroll after answering a card.

4. From Action-DAG Studio (`#64` / `ADR-0039`):
   > Pair the zero-jank Operator Console with an interactive Action-DAG Studio where the operator can inspect, wire, validate acyclicity, simulate 5-tier CPU-ARC promotion/fusion/deoptimization, and round-trip `dag.v1` JSON and YAML graphs, completely offline under strict CSP with zero CDN URLs.

## Distilled

What: The operator floor (`coppice` server + protocol v1 + zero-jank Operator Console and Action-DAG Studio web UI) that supervises live agent panes, routes Warden approvals, hosts Allotment and Pando integrations, and visualizes/edits self-compiling `dag.v1` graphs.
For whom: The household or team operator supervising local and remote coding agents from desktop or phone (390 px).
Why: The floor must never lie about agent state, must never let a pane approve its own actions, and must give one-tap access to Warden approvals and DAG compilation without jank or external cloud dependencies.

The owner asked for:
- Socket protocol v1 (`0600` unix socket in `0700` dir) with kernel peer-UID and peer-PID/session role placement (`operator`, `pane`, `plugin`).
- Honest state provenance law: every pane state carries an explicit source (`warden-hook`, `pane-poll`, `process`, `operator`, or `unknown`); missing, blank, or unrecognized source forces state `unknown` and source `unknown`, never faking `running` or `ok`.
- Direct Warden approval queue (`Approve`, `Deny`, `Edit & Re-verify` running full envelope checks again) pinned at the top of the Operator Console and reachable in one tap on phone.
- Two clean workspace tabs (`Coppice Console` and `Action-DAG Studio`), semantic pane names, direct `Send now` prompt composer, and zero scroll-jumping on updates.
- Interactive `dag.v1` Action-DAG Studio with cycle-detection guard, 5-tier JIT promotion/folding/deoptimization simulation, and lossless JSON/YAML round-trip import/export.
- Strict CSP (`default-src 'self'; connect-src 'self'; img-src 'self'; script-src 'self'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`) with zero external CDN URLs, zero inline scripts/styles, and zero leaked plain-text sign-in tokens.

The owner does not want:
- Ten fragmented view buttons or terminal key hints (`ctrl-space`) in the browser UI.
- Guessed pane states or panes able to call `agent.allow`, `floor.chat`, or `agent.set_mode`.
- External CDNs, fonts, trackers, or build-tool sprawl.
- Python reimplementation of the floor (under `ADR-0030`, Go `harness/coppice` is the floor oracle, `harness/coppice-rs` is the frozen Rust twin, and `web-studio/` is the offline vanilla ES-module UI).

Open questions:
- None blocking seed generation; Rust `harness/coppice-rs` remains frozen on four newer Go-only floor behaviors listed in `docs/feature-status.md`.
