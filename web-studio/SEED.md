# Seed: coppice Web Studio and Action-DAG Builder

Written from the owner's coppice friction log (`coppice-jank.md`), `VISION.md`, and the ADR-0036 self-compiling DAG goals. Agents may add to "Distilled" but never alter "Raw".

## Raw

1. From `coppice-jank.md` (18 Nov 2026):
   - Approvals are hard to reach and phone sign-in is a chore.
   - A message to an agent says "Queued until ready" and gets stuck with no "Send now" button.
   - State words are wrong or contradict each other ("working" at prompt, "idle" while waiting on a person).
   - First screen is warnings and jargon ("daisugi is off", cut-off fence text, "route ?", "model ?").
   - Reading is cramped; names cut off to "claude-myapp..."; send button wraps over 3 lines.
   - Ten view buttons (Tree, Cards, Kanban, Colony, Shift log, Grid, Inbox, Status, Pando, Minimap), and none is the one he wants.
   - Agents get names like "claude-myapp" and "claude-myapp-2" so you cannot tell them apart.
   - Status view is empty while items need you.
   - Settings leaked the sign-in token in plain text.
   - Web tile showed terminal key hints ("ctrl-space leaves").
   - Phone page froze or jumped scroll after answering a card, and target recipient was unclear.

2. From `VISION.md`:
   - openDaisugi is a JIT compiler for AI agents: frontier LLM first, formal Z3 proof checks every action before it runs, repeated work compiles down to verified CPU-ARC or plain scripts for $0, and failed checks deoptimize fail-closed.
   - Invariant for coppice: every state it shows has a source; `unknown` when none.

3. Studio goal:
   - Rewrite the problematic `coppice` browser view from scratch with zero jank.
   - Pair it in one clean offline web app with an interactive Action-DAG Studio where the operator can view, inspect, modify, wire, validate, simulate JIT compilation/deoptimization, and import/export `dag.v1` action graphs (JSON and YAML).

## Distilled

What: A single offline web application with two tabs: the rewritten `coppice` Operator Console and the interactive Action-DAG Studio.
For whom: The openDaisugi operator managing live coding agents and self-compiling job DAGs from desktop or phone (390 px).
Why: The legacy `coppice` web view accumulated ten fragmented views, guessed states, cramped layout, and scroll jank. Meanwhile, self-compiling action graphs (`daisugi job`, ADR-0036 CPU-ARC promotion, Z3 envelopes) had no interactive visual builder or simulator.

The owner asked for:
- Clean 2-pane desktop and bottom-nav phone layout (44 px+ touch targets, zero scroll-jumping).
- Strict state provenance: every pane state shows its source (`warden-hook`, `pane-poll`, or `unknown`); missing source always renders `unknown`, never fakes `running` or `ok`.
- Direct Warden approval queue (Approve, Deny, Edit and Re-verify with exact Z3 clause and reason).
- Clean event and journal timeline with filter chips (`All`, `Denied`, `Compiled $0`, `Waiting`).
- Interactive pan/zoom/drag Action-DAG Studio with 3 realistic preloaded sample DAGs plus "+ New Empty DAG".
- Node cards showing JIT compilation tier pill, Z3 envelope icon, latency, token cost, and shadow-check health bar.
- Interactive editing: add nodes, drag nodes, wire/delete edges with instant cycle-detection guard, edit node properties, promote node down 1 tier (CPU-ARC), fold adjacent scripts, simulate miss with auto-demote, live cost/token rollup, and 1-click JSON/YAML (`dag.v1`) import/export.
- Zero external CDN dependencies and light + dark themes.

The owner does not want:
- Legacy `coppice` UI spaghetti copied over.
- Ten fragmented view buttons or terminal key hints on the web.
- Guessed agent states or plain-text secret tokens in the UI.
- External CDNs, fonts, trackers, or build-tool bloat.
