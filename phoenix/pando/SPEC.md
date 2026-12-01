# Spec: pando

Source: `SEED.md`. One fact per line. Every line has an ID (`S1`..`S55`). Never reuse an ID.

## Architecture, Purity, and Parity Roles
S1. Pando is a pure library package with zero Z3 dependency, zero cgo dependency, zero daemon socket, and zero lens coupling: one canonical Go implementation synced with zero drift between `openDaisugi/clients/go/pando` and standalone `pando/internal/pando`, a frozen Rust twin (`clients/rust/pando`, guarded by `RX-1`), and a read-only Python oracle reader (`src/opendaisugi/pando/store.py`, `PandoStore`) under `ADR-0023` Option B (with `writer.py` scoped strictly to internal parity tests and `sprig_ref.py`, never exposed on the Python CLI).
S2. Go is the oracle for Pando (`PD-R-1`..`PD-R-21`); `clients/go/pando` and standalone `pando/internal/pando` stay synced with zero functional drift (including `agy_source`, `asof`, `move`, `segindex`, `graph_export`, `CommitJob`, flock `WriterLease`, `zoomLine` extractive fallback, typed `CallErrorKind`, `--pieces --json`, and `ViewData`/`ContextData`). Python `PandoStore` reads every valid store lock-free and refuses CLI writes with `the Python package reads pando stores; coppice or daisugi (Go or Rust) writes them.`
S3. The only external interface Pando accepts for compaction is a `Summarizer` (`Compress(ctx, msg, limit)`, `Merge(ctx, id, left, right, limit)`), filled by a provider-agnostic HTTP model client or an offline deterministic test fake.

## On-Disk Store Layout and Naming Rules
S10. Store root path is `<data home>/pando/<store>/` with directory mode `0700` and file mode `0600`.
S11. Reserved store names are `work` (default) and `home`; any valid store name matches `^[a-z][a-z0-9-]{0,31}$`.
S12. `--store all` is unconditionally refused with exact error `one store at a time: pando stores are separate on purpose.` and non-zero exit code (`1` or `2`).
S13. Every path component below `<data home>` (`pando`, `<store>`, `main`, `tree`, `view.json`, `store.json`, `import.json`, `lock`, `branches`, `children`, and daily `.jsonl` files) is checked with `O_NOFOLLOW` / `lstat`; any symbolic link is refused.
S14. A store directory holds: `main/YYYY-MM-DD.jsonl` (verbatim append-only message log), `tree/YYYY-MM-DD.jsonl` (append-only summary nodes), `view.json` (saved current view frontier), optional `store.json` (`{"mode":"chat"|"corpus"}`), optional `import.json`, and `lock`.

## Verbatim Log (`main/YYYY-MM-DD.jsonl`) and Self-Summary (`m.Line`)
S15. Each line in `main/YYYY-MM-DD.jsonl` is one UTF-8 JSON object terminated by `\n`: `{"i": <int64>, "kind": <str>, "text": <str>, "size": <int>, "date": "YYYY-MM-DDTHH:MM:SSZ"}` plus optional `act`, `src`, `chat`, `who`, and `line`.
S16. Allowed `kind` values are `user`, `steward`, `work`, `past`, `note`, `tool`; legacy `foreman` is normalized to `steward` on read and never refused; model thoughts are never logged.
S17. Message indices `i` are dense, zero-based integers (`0, 1, 2, ...`); messages exceeding `DefaultSplitBytes` (`32768` bytes) split across consecutive indices with `act` and `line` attached to the final chunk.
S18. `m.Line` self-summary bypass: if an agent reply ends with `<pando-line>...</pando-line>`, `ReplyLine(text)` extracts the last tag pair (trimmed) into `Message.Line`. During level-0 node preparation: if `len(m.Text) <= NodeBytes`, use `finish(m.Text, limit)` with zero model calls; else if `m.Line != "" && len(m.Line) <= NodeBytes`, use `finish(m.Line, limit)` with zero model calls; else queue a `Compress` model job.
S19. Readers skip an incomplete trailing line without a terminating `\n` so concurrent appends never corrupt lock-free reads.

## Binary Summary Tree (`tree/YYYY-MM-DD.jsonl`) and Merge Order
S20. A tree node is addressed by `NodeID{L, I}` where level `L` (`0..62`) covers `count = 2^L` messages starting at `first = I * 2^L` and ending at `last = first + count - 1`; its public name is `"<first>+<count>"` (e.g., `0+4`, `4+2`).
S21. `ParseName` / `NodeOf(id, n)` requires `id >= 0`, `n > 0`, `n & (n - 1) == 0` (power of two), `L <= 62`, and `id % n == 0`; invalid coordinates fail with root hints.
S22. Each line in `tree/YYYY-MM-DD.jsonl` is `{"l": <int>, "i": <int64>, "text": <str>, "size": <int>}` plus optional deterministic header `h` (UTC span, speakers, IDs) stored outside the `NodeBytes` (`512`) summary byte cap.
S23. For parent nodes (`L > 0`), if `joinLines(left, right)` fits within `NodeBytes` (`512`), the parent is written directly with zero model calls; otherwise a `Merge` job is issued. Clipping enforces valid UTF-8 and at most one `ClipMarker` per joined line.
S24. Exact merge priority (`MostDue`): among adjacent sibling pairs `(a, b)` in the view whose parent is built, pick the pair maximizing `(T - b.Last()) / 2^a.L` using overflow-free integer comparison (`dueCmp`), breaking ties in favor of the oldest (lowest view index) pair; `T` is total message count.
S25. `view.json` stores `{"count": <int64>, "lines": [[l, i], ...]}` atomically (`writeAtomic`), maintaining total rendered view bytes between `DefaultViewMin` (`65536`) and `DefaultViewMax` (`131072`); if `view.json` is missing or corrupt, it is rebuilt deterministically by replaying the tree.
S26. View line formatting (`_flat` / O42 sanitization): line breaks collapse to spaces, `|` is replaced with broken bar `¦` (`U+00A6`), and control characters plus the shared Unicode 15 format (`Cf`) ranges are stripped identically in Go, Rust, and Python; healthy unbuilt nodes in `view()` and `zoom(id, n)` return deterministic extractive previews (`[preview] ...`) instead of dead-ending on `(not summarized yet: zoom it)` (which remains the fallback when a corrupted tree line is skipped on read).

## Store Modes (`mode: chat | corpus`)
S30. `<store>/store.json` stores `{"mode":"chat"}` or `{"mode":"corpus"}`; absent, empty, or unknown values default to `chat`.
S31. `SetStoreMode` rejects any mode other than `chat` or `corpus` with `pando: unknown mode ...: use chat or corpus` and writes `store.json` atomically after `noLink` check.
S32. `mode: chat` uses conversation summarization prompts (decisions, actions, timelines); `mode: corpus` uses written-corpus prompts (theses, named frameworks, definitions, distinctions) and forces `ReadOnly = true` when opened by a harness (`OpenHarness`).

## Read Tools (`zoom`, `date`, `recall`) and MCP Server
S35. `zoom(id, n, offset?, size?)` returns verbatim `Message.Text` when `n == 1`, or the two child view lines `<first>+<count>|<flat-text>\n` when `n > 1`, paginated in UTF-8-safe slices of at most `ZOOM_PAGE_BYTES` (`32768` bytes); negative offset/size or offset past EOF raises an error.
S36. `date(id)` returns the exact UTC timestamp string (`YYYY-MM-DDTHH:MM:SSZ`) of message `id`, failing on out-of-range IDs.
S37. `recall(query, k?)` ranks view lines and raw messages via zero-model signed BLAKE2b lexical feature hashing (4096 dimensions) by default, returning node IDs and one-line summaries (never raw message dumps) so the caller zooms next.
S38. `daisugi pando serve --store NAME` exposes a stdio JSON-RPC 2.0 MCP server named `pando` with read-only tools `zoom`, `date`, and `recall` (no write tool; never colliding with `opendaisugi`'s `recall`).

## Locking (`flock`) and Concurrency
S40. Writers acquire a non-blocking exclusive advisory lock (`flock(LOCK_EX | LOCK_NB)`) on `<store>/lock`; short-lock `acquire()` polls every `5 ms` up to `LockWait` (`30 s` default) so brief concurrent writes serialize cleanly, then fails with `ErrLocked` (`another process has this pando store open`) and CLI exit code `1` if another writer stays stuck.
S41. Short-lock mode holds no lock between writes; each write acquires `lock`, reloads if `storeSig` changed, appends atomically, and releases `lock` immediately so hooks, follow services, and `tend` share one store safely. Background writers (`follow`, `tend`) hold cross-platform `flock` writer leases under `<store>/writers/*.lock` so `pando move` detects active writers without `/proc` scraping, and `tendOne`/`tendOneChat` commit completed summaries via `CommitJob` whenever the node and its inputs remain unchanged.
S42. Readers (`OpenReadOnly`, `PandoStore.open`, `zoom`, `date`, `recall`) never take `lock`.

## Flat Branches and Subagent Scope Rules
S45. Branches live flat at `<store>/branches/<label>/` (one level, `label` matching `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`), sharing the exact store layout (`main/`, `tree/`, `view.json`, `lock`) plus `branch.json` (`open` or `closed`).
S46. Subagent environment markers:
    - `DAISUGI_PANDO_SKIP=1`: worker mode; sees no view, logs nothing, records session on skip list.
    - `DAISUGI_PANDO_BRANCH=<label>`: scopes reads and writes strictly to that branch; `..`, `.`, symlinks, or missing branches fail closed and never fall back to the parent store.
    - `SPRIG_PANDO_PARENT=<.|branch>`: tree-child inheritance (`ADR-0038`); child sees both its parent's view and its own branch view, logs only to its own branch, and closes its branch on exit.
S47. `daisugi pando migrate` copies `main/`, `tree/`, `view.json`, and `import.json`, verifies byte-for-byte message count and view equality, and renames the old directory to `foreman.moved-<UTC>`; it never deletes source data, and re-running prints `already moved: <path>` and exits `0`.

## Fixed Parts (Not Regenerated)
S50. On-disk JSONL schemas (`main/`, `tree/`, `view.json`, `store.json`), O42 Unicode 15 `Cf` strip table, `due = (T - last) / 2^l` formula, `<pando-line>` tags, and `clients/fixtures/pando/` golden cases are fixed contracts.
S51. Standalone zero-lens-coupling rule: Pando core never references domain-specific philosophy lenses, editorial voices, or third-party cloud memory vendors.
