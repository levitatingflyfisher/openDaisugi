# Seed: pando

Written from `ADR-0023` (Pando R2 in daisugi), `ADR-0029` (Pando branches), `ADR-0038` (sprig carries Pando), and the standalone `pando` repository extraction. Agents may add to "Distilled" but never change "Raw".

## Raw

1. From `ADR-0023` (Pando R2):
   > Pando R2 (Reversible Recollections) follows Victor Taelin's UniiChat recipe: an append-only verbatim log (`main/YYYY-MM-DD.jsonl`), a binary summary tree built once and never rebuilt (`tree/YYYY-MM-DD.jsonl`, nodes of at most 512 bytes, named `first+count`), a view that is fine near now and coarse in the past (`view.json`, 64 to 128 KiB, the merge order `due = (T - last) / 2^l`), and the read tools `zoom(id, n)` and `date(id)`.
   > Stores are separate directories, never one store with a filter. The two named stores are `work` and `home`. There is no `--store all`, no union view, no cross-store zoom.

2. Owner ruling on branches (2026-11-06, amended 2026-11-14 and 2026-11-22):
   > The long runner memory should be visible to those above them, it should be part of the tree ... the worker can access everything below a certain point but not above it.
   > Branches are flat, one per lead and one level; a session's branch is its marker, else the branch whose folder holds its cwd, else the store; there are no `children/` and no session map for leads; a tree child sees its parent's view plus its own branch ("trees of conversations").

3. Owner ruling on self-summary (`summaryline.go`):
   > The model that is talking writes the bottom line for its own reply, at the end of the reply (`<pando-line>...</pando-line>`), so no model loads during the day to summarize it. The line becomes the reply's level-0 node; the merges above run in the nightly batch.

4. Owner ruling on standalone extraction (`#62`):
   > Pando is a lens-agnostic, standalone reversible memory engine. Zero lens coupling, zero domain-specific prompts baked into the storage core, zero Z3 dependency, zero third-party network lock-in. Two store modes: `chat` for conversations and `corpus` for written notes, essays, and Obsidian vaults.

## Distilled

What: A local-first, lossless, reversible hierarchical memory engine storing append-only verbatim JSONL logs paired with a power-of-two binary summary tree, bounded view, flat branches, lexical search, and read-only MCP tools.
For whom: Humans, coding agents, coppice stewards, sprig agent trees, and standalone note/corpus tools that need durable memory readable even when no daemon is running.
Why: Context windows are finite, lossy summaries destroy trust, and memory must outlive any single harness or UI while enforcing strict isolation between personal (`home`), business (`work`), and subagent scopes.

The owner asked for:
- Append-only verbatim logs (`main/YYYY-MM-DD.jsonl`) that are never rewritten or deleted.
- Immutable binary summary tree (`tree/YYYY-MM-DD.jsonl`) with nodes capped at 512 bytes, deterministic rule-generated headers (`h`), and `first+count` addressing.
- Exact integer merge scheduling `due = (T - last) / 2^l` without overflow, maintaining `view.json` between 64 KiB and 128 KiB.
- Two store modes via `store.json`: `mode: chat` (default) and `mode: corpus` (read-only in harnesses, thesis/framework preserving prompts).
- Zero-model self-summary bypass via `m.Line` (`<pando-line>...</pando-line>`) when `len(m.Line) <= NodeBytes`.
- Read tools `zoom(id, n, offset?, size?)`, `date(id)`, and `recall(query, k?)` (4096-dim signed BLAKE2b lexical hashing by default).
- Single-writer `flock` exclusivity on `<store>/lock` while readers remain lock-free and tolerate torn trailing lines.
- Strict store separation (refuse `--store all`, refuse symlinks anywhere inside store paths) and subagent scope rules (`DAISUGI_PANDO_SKIP`, `DAISUGI_PANDO_BRANCH`, `SPRIG_PANDO_PARENT`).
- Zero lens coupling and zero Z3 dependency in the Pando package/crate.

The owner does not want:
- A background daemon required just to read memory.
- Cross-store queries, `--store all`, or a single store with a filter column.
- Symlink traversal out of a store or branch directory.
- Domain-specific philosophy lenses or vendor-locked embedding APIs coupled into the Pando core.
- A Python writer racing on the store lock (under `ADR-0023` Option B, Go is the oracle, Rust is the write-capable twin, and Python is a read-only reader).

Open questions:
- Rust `clients/rust/pando` is frozen prior to `store.json` `mode: corpus` and `Harness` (`SPRIG_PANDO_PARENT`); reconcile when Rust unfreezes.
