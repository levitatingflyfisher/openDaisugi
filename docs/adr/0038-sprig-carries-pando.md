# ADR-0038: sprig carries the Pando memory, and a tree of agents is a tree of conversations

- **Status:** Accepted, 2026-11-22. Point 5 is the owner's ruling ("trees of
  conversations"); ADR-0029's "Forecloses" line is amended to match.
- **Date:** 2026-11-22
- **Builds on:** [ADR-0023](0023-pando-r2-in-daisugi.md) (Pando R2 in daisugi),
  [ADR-0029](0029-pando-branches.md) (branches, flat since 14 Nov).

## Context

The owner's order: wire Pando into sprig. The rule of Pando R2 is that the view is the
memory: every turn carries the store's fixed-size view, and the model zooms from it.
A Claude Code chat gets this from four hooks and the `pando` MCP server. sprig had
neither: no view, no tools, and `tree run` made every sprig child a worker
(`DAISUGI_PANDO_SKIP`), so a tree of sprig agents kept nothing.

## Decision

1. **In process.** sprig links the `pando` package (Go module `replace`, no cgo, no
   outside module). `--pando-store NAME`, else `SPRIG_PANDO_STORE`, names the store.
2. **The view in every turn.** The view goes before the system prompt: the same bytes on
   each turn of the run, so the anthropic wire's cache mark keeps it. One view is at
   most `pando.ContextMax` bytes (the view's top size, 128 KiB, plus 32 KiB for the newest
   messages and the branch lines).
3. **Three read tools.** `mcp__pando__recall`, `zoom` and `date`, the names of the
   `pando` server, so the warden judges them as that server's calls (an envelope lists
   `pando/recall` and so on). No write tool. On the claude-code wire the prompt lists
   them and sprig runs them.
4. **The turn goes through the hook path.** The task when the run starts, and the answer
   with one line per tool call when it ends, are Turn events through `HookStore`, the
   code of `daisugi pando hook`. No model call is added; `tend` builds the summaries.
5. **A tree child keeps its chat in its parent's memory.** `tree run` gives a sprig
   child a branch `sprig.<session>` of the parent's store when the parent is at the root,
   and the parent's own branch when it has one (branches stay one level). The child
   sees its branch's view and its parent's, and its tools read what it sees. The branch
   is closed when the child ends. **This changes ADR-0029's "forecloses a branch that
   sees its parent" for tree children only:** the parent's view is already in the
   parent's context, and the parent could put it in the child's task.
6. **Coworkers.** An agent profile may name `pando_store`, never `work` or `home`. A run
   on it logs at the root of that store and never into the parent's.
7. **No store, no memory.** A run with no store, or a worker, logs nowhere and says so
   once on stderr. daisugi's own agentic steps and a fenced child stay workers.

## Consequences

- **Buys:** a sprig run remembers and is remembered, on every wire, with no MCP config.
  A tree of agents shows up in the tree of conversations.
- **Costs:** up to two views a turn for a child (cached on the anthropic wire); a line on
  stderr for every run with no store; the frozen Rust sprig and Rust pando differ
  (PD-R-19 to PD-R-21).
- **Point 5, ruled 2026-11-22:** a tree child sees its parent's view plus its own branch.
