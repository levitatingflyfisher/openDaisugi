# SPEC: the pure steward

Numbered lines (S1, S2, ...) so a law, a test or a design-differences table can point at
them. SEED.md says why. LAWS.md holds the checkable rules.

## The state folder

- S1. All state lives in one folder, the state folder: `<data home>/steward` unless
  `--state DIR` names another. It holds `steward.db` (SQLite, WAL, synchronous FULL),
  `config.json`, `runner.lock`, `outbox/` and, for shadow runs, `shadow/`.
- S2. `config.json` is optional. Its keys and defaults:

  | Key | Default | Meaning |
  |---|---|---|
  | `harness` | `auto` | CLI harness adapter: `auto`, `agy`, `claude`, `codex`, `pi`, `omp`, `opencode`, `sprig`, or `custom` |
  | `harness_argv` | `[]` | direct argv template for `harness: "custom"` (no shell) |
  | `warden_mode` | `enforce` | tri-state call-time warden mode: `off`, `audit`, or `enforce` |
  | `model` | `sonnet` (empty on non-Claude) | the model of each call; omitted when empty on non-Claude harnesses |
  | `max_turns` | 4 | `--max-turns` of each call; a longer job belongs to a lead |
  | `max_event_tokens` | 25000 | the most tokens an event's calls may count (S17a) |
  | `timeout_s` | 900 | the time limit of each call |
  | `tools` | `Bash Read Glob Grep Edit Write` | the call's tools, each also granted by the envelope |
  | `workspace` | none | the folder the call runs in (needed for a real call) |
  | `envelope` | none | the envelope file the call runs under (needed for a real call) |
  | `rules` | none | the file of the steward's rules; none means the built-in short rules |
  | `pando_store` | `work` | the Pando R2 store the turn reads and the summary goes to |
  | `coppice` | `coppice` | the coppice binary that delivers replies |
  | `panes` | `{}` | lead name to pane label or id; a lead not named is its own label |
  | `recall_k` | 8 | how many recall hits the turn asks for |
  | `poll_s` | 5 | how often `serve` looks at the inbox |
  | `caps` | see S20 | the byte cap of each part of the turn, and `user`, the user turn's |
  | `view_bytes` | 65536 | the frozen view's budget in the system prompt, 4 KiB to 1 MiB (S20c) |
  | `prices` | Sonnet's | dollars per million tokens: `input` 3, `cache_write` 3.75, `cache_read` 0.30, `output` 15 (S17b) |

  An unknown key, a bad value or a rules file over its cap is refused when the config is
  read, and nothing runs.

## The inbox (table `events`)

- S3. Columns: `id` (integer, grows), `request_id` (unique text), `source` (`lead`,
  `timer`, `owner`, or `steward` for the runner's own notices), `sender`, `body`,
  `created_at`, `status` (`queued`, `running`, `applied`, `done`, `failed`), `attempts`,
  `reason`, `writeback` (the valid block, once there is one), `updated_at`.
- S4. A send is committed to disk before the command prints its acknowledgement.
- S5. A send with a `request_id` that is already stored stores nothing and prints the id of
  the stored event with `duplicate`. A send without one gets a random request id.
- S6. A sender name is 1 to 32 of `a-z 0-9 -`, starting with a letter. A body is not empty
  and at most the event cap less 1 KiB (7 KiB by default); a longer body is refused, and
  the refusal says to write it to a file and send the path.
- S7. Events run oldest first (lowest id), one at a time. A runner holds `runner.lock`
  (an flock) for as long as it runs; a second runner is refused at once.
- S8. A runner that takes the lock first moves every `running` event back to `queued` (its
  runner died), keeping its attempts, and then finishes every `applied` event (S16).

## The ledger (tables `threads` and `thread_log`)

- S9. A thread: `id` (shown as `th-N`), `title` (at most 200 bytes), `lead`, `state`
  (`open`, `waiting-owner`, `waiting-lead`, `closed`), `next` (at most 400 bytes), `refs`
  (at most 20, each at most 300 bytes: commit ids, cmd ids, board numbers, and owner
  rulings written in double quotes), `created_at`, `updated_at`.
- S10. Only an applied write-back changes the ledger. Each change writes a `thread_log`
  row: thread, event id, op, the thread before and after (JSON).
- S11. `daisugi steward ledger` prints the threads that are not closed, newest first, one
  line each; `--all` adds closed ones; `--json` prints them as JSON.

## Notes (table `notes`)

- S12. A note is at most 280 bytes (OptMem). A longer note makes the write-back block
  invalid. Notes are kept with the event id that wrote them.

## The call

- S12a. `daisugi steward notes import FILE`: FILE is JSON lines, each
  `{"text": ..., "source": "<memory file name>"}` (a blank line is passed over). Every line is
  checked before the store is opened: a line that is not such an object, an empty text, a text
  over 280 bytes (L11) or a source that is not a note-open name (S35) refuses the whole file
  with exit 2, each bad line named, and nothing is written. Each note is stored with its
  source and event 0, in one transaction; a note with the same text and source is not added
  again. A note line in the turn names its source: `n-N <time> (file: <source>) <text>`.
  `--state <state>/shadow` imports into the shadow store; its notes are there for every draft.
- S13. One event, one fresh stateless `HarnessAdapter` call (`agy`, `claude`, `codex`,
  `pi`, `omp`, `opencode`, `sprig`, or `custom`), with the configured tools and `--max-turns`
  where supported, run through `supervise.Agentic` under the configured `warden_mode`
  (`off`, `audit`, or `enforce`; defaults to `enforce`). The prompt is the turn (S20).
  When `warden_mode` is `off`, an envelope and warden hook injection are not required.
  The harness, model, tools and optional envelope come from the config or CLI flags.
- S13a. The call drops Claude Code's own defaults: `--system-prompt` is a short steward line
  followed by the turn's system part (S20a), `--tools` names only the configured tools that
  the envelope grants, and `--strict-mcp-config` with one `--mcp-config` starts one MCP
  server: Pando's lookup (`daisugi pando --store S --data-dir D serve --lookup`, which lists
  zoom and date only; the server's own process has the Pando skip marker off, the call's has
  it on). `--allowedTools` adds `mcp__pando__zoom` and `mcp__pando__date`. run-once and serve
  refuse to start unless the envelope's `mcp_allowlist` grants `pando/zoom` and `pando/date`.
  The rest of the turn is the prompt. The shadow call has no tools and no MCP server; the
  shape call has the same lookup server, with `--zoom-log`, and those two tools only (S36). Every other caller of `supervise.Agentic` keeps the call as it was.
- S14. A call fails when it errors, or when its answer holds no valid write-back block
  (S17). The first failure is retried once, with the reason added at the end of the turn.
  The attempt count is written before each call, so a crash never buys a third call.
- S15. A second failure marks the event `failed` with the reason, and queues one notice
  event (source `steward`, sender `steward`) that names the event and the reason, so the
  steward tells the owner. A failed `steward` notice queues no further notice.
- S16. A valid block is applied in one transaction: the block is stored, the ledger ops
  and the notes are applied, the reply rows are written unsent, and the event becomes
  `applied`. Then each unsent reply is delivered and marked sent, the summary line goes to
  Pando with act `steward:<request_id>`, and the event becomes `done`.
- S17. Every call is logged in `calls`: event, attempt, model, start, duration, turn
  bytes, answer bytes, the four token counts when the call reports them (uncached input,
  cache writes, cache reads, output), the tokens the budget counts (S17a), outcome (`ok`,
  `call-failed`, `invalid`, `over-budget`) and reason. A store made before the four columns
  gets them, empty for its old rows.
- S17a. An event's calls may count at most `max_event_tokens` tokens in all. A call counts
  its uncached input, cache writes and output, not its cache reads, less the system
  prompt's own cache write up to one token for each system byte (a token is at least a
  byte). The frozen view is written to the cache on each freeze and each cache expiry, and
  its size is `view_bytes`, a config choice; what the event adds (its user turn, tool
  results, the answer) counts. The call that takes the event over has the outcome
  `over-budget` (when it was otherwise `ok`) or the over-budget sentence added to its
  reason. When the event ends, one notice event (source `steward`, request id
  `over-budget:<request_id>`) names the event and its tokens, so the steward tells the
  owner. A notice queues no notice of its own.
- S17b. `daisugi steward cost [--json]` prices every call at the config's `prices`: per
  event (sender, status, calls, the four counts, dollars) and in all. A call that reported no
  usage is counted as unknown and named, never priced at zero.

## The write-back block

- S18. The answer ends with one fenced block (```` ```json ````). The runner reads the last
  fenced block; with none, the whole answer, then the span from the first `{` to the last
  `}`. The block must match `writeback.schema.json`:
  `{"replies": [{"to", "text"}], "ledger": [{"op": "open|update|close", ...}],
  "notes": ["..."], "summary": "one line"}`. All four keys are required; lists may be
  empty.
- S19. Beyond the schema: `open` needs `title` and `lead` and no `id`; `update` and
  `close` need the `id` of a thread that exists; `close` sets the state `closed`; a note
  is at most 280 bytes; the summary is one line of at most 512 bytes; a reply goes to a
  lead name or `owner`. A block that breaks one of these is invalid with that reason.

## The turn

- S20. The turn has two parts. The system part, sent as the system prompt and cached:

  | Section | Cap | What it holds | How it is cut |
  |---|---|---|---|
  | frame | 3 KiB | the title line, the write-back contract and the Memory files line (S35) | never |
  | rules | 5 KiB | the steward's rules | never: a rules file over the cap is refused at config |
  | pando view | `view_bytes` (64 KiB) | the frozen view of the whole chat (S20c) | the longest lines clipped first |

  The user part, the prompt, at most the `user` cap (24 KiB, about 16k tokens at the 1.5
  bytes a token steward turns were measured at on 18 Nov 2026), a retry note included:

  | Section | Cap | What it holds | How it is cut |
  |---|---|---|---|
  | the fine end | what the rest leave | Pando's head paragraph (at most 1 KiB), the view's lines newer than the freeze, then the messages not in the view yet and the branches | newer lines never; the rest, its newest lines that fit |
  | ledger | 3 KiB | threads (S21a, S21b) | held first, then the sender's newest first; whole lines |
  | notes | 1 KiB | notes (S21a, S21b) | held first, then those close to the event's words, closest first; whole lines |
  | pando recall | 2.5 KiB | recall on the event's ids and words, k = `recall_k`; none in a shape run | the best hits that fit |
  | event | 8 KiB | id, source, sender, time, request id, who may be written to, body | never: a body over the cap is refused at send |

  Held lines (S23) are never cut. When the newer lines do not fit beside the other
  sections, recall gives way first, then the notes and the ledger, down to their headings,
  held lines and count lines; when they still do not fit, the view is frozen again (S20c).
- S20a. The system part is the same bytes for every event between freezes, so the prompt
  cache holds it from one event to the next. The event comes last.
- S20c. The view is the memory. Pando's view (fine near now, coarse in the past) is split
  into its head, its lines (`first+count|summary`) and the text after them. The lines are
  frozen: the freeze is stored in `freezes` (event, time, reason, budget, the lines word for
  word) and the system part shows the latest one. A turn freezes the view again when there
  is no freeze yet (`first`), when `view_bytes` changed (`budget`), when the frozen lines
  are no longer the view's first lines, as after a merge (`merge`), when the newer lines
  pass 16 KiB (`grown`), or when they do not fit the user part (`room`). A view that cannot
  be read keeps the stored freeze. The frozen lines fit the budget whole when they can;
  else every line is cut to one length, the most that fits, so short lines stay whole and
  every line keeps its id and the start of its text; when even 48 bytes a line do not fit,
  the oldest lines go and one line counts them. A shadow turn freezes the as-of view in the
  shadow's own store. The live turn says that zoom and date open a line.
- S21a. The turn holds what the event needs and counts the rest. The ledger shows the
  threads that hold the event's ids, then the sender's open threads; every other open
  thread is counted in one line (`(12 other open threads not shown; `daisugi steward ledger`
  lists them)`). The notes show the notes that hold the event's ids, then, only when the
  event names no id, those that share at least two of the event's words and at least two
  thirds of them (words of four or more letters or digits, less a short list of common
  ones), closest first (shared words over the words of both), then newest; every other note
  is counted in one line.
- S21b. A line shows what the event needs of its thread. A held thread with three refs or
  fewer, or one the event names by `th-N`, shows all its refs: a short thread is one piece
  of work. A longer held thread shows the refs that hold an event id, its quoted rulings (a
  ruling binds all the thread's work), and the refs of a kind the event's words ask for
  without naming one ("commit", "cmd", "command", "board", "brief"), then counts the rest
  (`(+4 refs not shown)`). The sender's own threads show their state and title and count
  their refs; their next step only when the event names no id.
- S21. An id in the event: a git commit id (7 to 40 hex digits as a word), `cmd-` and 16
  hex digits, `board-` and 4 digits, a thread `th-N`, and a quoted ruling: text of 8 to
  300 characters in double quotes (straight or curly).
- S22. A thread holds an event id when one of its refs is that id, or for a commit id when
  one is a prefix of the other, or when the id is the thread's own `th-N`. A thread holds a
  quoted ruling when a quoted ref contains it, or it contains the ref, ignoring case and
  runs of spaces. A note holds an id when its text holds it in the same ways.
- S23. Every thread and note that holds an event id is in the turn, as a whole line, with
  the held form of the id. When they do not all fit in the whole turn (S20), the turn is
  not built and the event fails with that reason (it never goes out with a held id
  missing).
- S24. When Pando cannot be read, the fine end and recall each hold one line that says so,
  the system part keeps the stored freeze, and the event goes on.
- S25. The same store and event give the same turn, byte for byte.

## Delivery

- S26. A reply is first written to `outbox/<to>/<event id>-<n>.md`. A reply to a lead then
  goes to the lead's pane with `coppice pane send-text <pane> <text>`; a reply to the owner
  with `coppice floor note <first line>`. When coppice fails, the reply stays in the outbox
  and its row says why. The reply row records how it went (`pane <label>`, `floor note`,
  or `outbox only: <why>`).

## The CLI

- S27. `daisugi steward send --from NAME [--request-id R] [--source lead|timer|owner]
  (TEXT | --file F)`: stores one event and prints `queued <id>` or `duplicate <id>`.
- S28. `daisugi steward inbox [--json] [--all]`: the events still to run (`queued`,
  `running`, `applied`), oldest first; with `--all`, every event with its status.
- S29. `daisugi steward ledger [--json] [--all]` (S11).
- S30. `daisugi steward run-once`: takes the lock, runs at most one event, prints its
  outcome. Exit 0 when it ran one or the inbox was empty, 1 when the event failed.
- S31. `daisugi steward serve`: takes the lock and runs events as they come, looking every
  `poll_s` seconds, until it is stopped (SIGINT or SIGTERM end it after the event at hand).
- S32. `daisugi steward shadow --transcript PATH [--limit N] [--dry] [--view-bytes N]
  [--dir DIR] [--max-dollars X]`: reads a Claude Code
  transcript (JSONL), takes every `<cross-session-message ...>` block in a user turn as an
  event (sender = its `from-name`, else its `from`; request id = the line's uuid and the
  block's place), with the reply that followed it and that reply's tokens, into
  `shadow/steward.db` (`--dir` names another folder; `--view-bytes` sets the view budget for
  the run). With `--dry` it builds each turn, keeps its freeze as a run would, prints the
  system and user bytes and whether the view was frozen again, and calls no model. Without it, each event gets a real call whose replies are drafts in
  `shadow/drafts/`; shadow never delivers and never writes to Pando. Each event is dated at
  its message, and its turn reads Pando as of that time (`pando.Scope.AsOf`): only messages
  logged wholly before it, and only summary lines whose every message is such a message. A
  shadow turn has no Memory files line (S35): its draft has no tools. The run prices its
  calls as S36 does and ends with `cost: $D, N calls, M not priced`; with `--max-dollars X`
  (above 0) it stops before the next event once that cost passes X, and says so.
- S33. Every command takes `--state DIR`.
- S35. `daisugi steward note-open NAME`: prints `<memory_dir>/NAME.md` (config key
  `memory_dir`, absolute; empty is none, exit 2). NAME matches `[A-Za-z0-9._-]{1,128}`, is not
  `.` or `..` and does not start with `-`; else exit 2. Only a regular file is opened, read
  only; a link, a folder or no file exits 1. At most 8 KiB is printed, cut at a whole
  character, then the line `cut at 8 KiB of N bytes`. It reads config.json and the file and
  writes, makes and locks nothing. With `memory_dir` set, a live turn's shared part has a
  "## Memory files" section naming `daisugi steward note-open NAME --state STATE`, and the live
  call needs the Bash tool and an envelope with shell on and `daisugi` in `shell_allowlist`.

- S36. `daisugi steward shape --questions FILE [--view-bytes N[,N...]] [--dir DIR]
  [--max-turns N] [--max-dollars X] [--json]`: FILE
  is JSON lines `{"q": ..., "expect": [strings], "kind": ..., "at": RFC 3339, "source_ids":
  [message ids]}` (kind, at and source_ids optional; the questions of a set share one at or
  none). Every line is checked first; a bad line refuses the set, each bad line named. The
  run's folder (default `<state>/shape/<UTC time>`) must be new or empty. All questions are
  owner events in one store (`steward.db`), asked one after another on one frozen view, so
  the system prompt is the same bytes for each and the prompt cache is written once a run.
  A shape turn is plain: it asks for a short answer in plain text in place of the
  write-back block, and has no recall, ledger or notes section. Its call is one call, with
  no retry; a failed call fails the question and queues no notice. No ledger, note or reply
  is written, so no answer reaches the next question. The call has Pando's read-only lookup
  (`pando serve --lookup --zoom-log <dir>/zoom.jsonl`, `--strict-mcp-config`,
  `--allowedTools mcp__pando__zoom mcp__pando__date`, `--max-turns N`) and no other tool.
  `--max-turns` is a safety cap only, 30 by default, from 1 to 1000.
  The server appends one JSON line per call, `{"tool", "id", "n", "offset", "size",
  "branch", "ok"}`, never the text it read. Nothing is delivered and nothing goes to Pando.
  The answer is scored by `ScoreTurn` against `expect` with the config's pane names as the
  roster. A question with source_ids is "zoomed to the right place" when a zoom of the main
  store (no branch) has a range [id, id+n) that holds one of them; one without is n/a. The
  run prints each question's line, then by kind and in all: answer precision, recall and F1,
  the right-place count over the questions with source_ids, zoom calls per question, date
  calls, and the cost at the config's prices, input, cache write, cache read and output
  apart, from the call rows.
- S36a. A call that fails keeps why in its call row's reason and on its question's line:
  how `claude -p` ended (exit code or timeout), its JSON result's `subtype`, `result` and
  `errors` (each its last 400 bytes), and the last 400 bytes of its stderr; no more of the
  call's text. `claude -p --output-format json` prints a result with `usage` even for a
  failed call (out of turns), so every call with that JSON is priced from its own usage,
  whatever its exit status. Only a call with no JSON is not priced; each cost line counts
  them: `cost at view N bytes: $D, C calls, M not priced`.
- S36b. `--view-bytes` may name several sizes, split by commas. Each runs in `<dir>/<size>`,
  one after another, each a fresh store; one size runs in `<dir>` itself. After the sizes
  comes `cost in total: ...`. `--max-dollars X` (0 is no cap) stops the exam before the next
  question, of any size, once the cost the report prints passes X, and prints `stopped
  before question I of Q: $D spent, past --max-dollars $X`; no later size runs. `--json`
  prints `{"sizes": [{"view_bytes", "dir", "report"}], "cost", "dollars", "priced",
  "not_priced", "stopped"}`.

## Scoring

- S34. `Score(reply, expected)` is the precision, recall and F1 of exact ids: the ids
  (S21) in the reply against the expected strings.
- S34a. `ScoreTurn(text, expected, roster, sender)` scores the per-event part of a turn (the
  ledger and notes sections) by kind: commit ids, cmd ids, board numbers, quoted rulings,
  names (a lead in the roster; never the sender, whom the event names), and any other
  expected string as a text. Each id, quoted ruling and roster name in the text that is not
  expected counts against precision; a text counts only when it is there. `TurnScore.Add`
  pools scores over a set.
