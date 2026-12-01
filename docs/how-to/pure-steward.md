# Run the pure steward

The pure steward answers the floor without a long session. Each event (a lead's message, a
timer, an owner line) gets one fresh model call. The view is the memory: the call's system
prompt carries Pando's view of the whole chat, fine near now and coarse in the past, frozen
at 64 KiB, so the steward knows the shape of everything without having to search. The
system prompt stays the same bytes from one event to the next, so the prompt cache holds
it. The user turn, at most 24 KiB (about 16k tokens at the 1.5 bytes a token steward turns
were measured at), holds the view's lines added since the freeze, the threads and notes the
event needs, a recall, and the event. When the call ends, the runner writes the results back
and keeps nothing else in memory. Pando R2 is the memory of conversations; one SQLite file
holds the steward's working state.

**Status.** Built in the Go `daisugi` only, and tested with a fake model, a fake `claude`, a
fake `coppice` and a synthetic transcript. No real model call has run it yet, and it has not
replaced the steward. The spec and its laws are in
`clients/go/internal/steward/seed/` (SEED.md, SPEC.md, LAWS.md).

## What it saves, and where

Everything lives in one state folder, `<data home>/steward` unless you pass `--state DIR`:

```
steward.db     the inbox, the ledger, the notes, the replies, the call log and the view's freezes (SQLite)
config.json    optional; see below
runner.lock    held by the one runner
outbox/<to>/   every reply, as <event>-<n>.md, written before it is sent
shadow/        a shadow run's own store and drafts/
shape/<time>/  a shape run's one store (steward.db) and its zoom log (zoom.jsonl)
```

The summary line of each event goes into the Pando R2 store (`work` by default) as the
steward's reply, once per event.

## Send it a message

```bash
daisugi steward send --from cedar "Shipped 1a2b3c4, the epub fix."
daisugi steward send --from larch --request-id larch-0412 --file report.md
daisugi steward send --from timer --source timer "Morning: check the night's runs."
```

It prints `queued 7` once the event is on disk. The same `--request-id` again prints
`duplicate 7` and stores nothing. A message over 7 KiB is refused: write it to a file in the
workspace and send the path.

## Look at the state

```bash
daisugi steward inbox            # what still waits; --all shows every event and its status
daisugi steward ledger           # open threads, newest first; --all adds closed ones
daisugi steward ledger --json
```

## Run it

A real call needs a workspace and an envelope in `config.json`:

```json
{
  "model": "sonnet",
  "workspace": "/path/to/the/steward/folder",
  "envelope": "/path/to/steward-envelope.yaml",
  "rules": "/path/to/steward-rules.md",
  "panes": {"cedar": "Cedar (Payments)"}
}
```

| Key | Default | What it is |
|---|---|---|
| `model` | `sonnet` | the model of each call |
| `max_turns` | 4 | `--max-turns` of each call; a longer job belongs to a lead |
| `max_event_tokens` | 25000 | the most tokens an event's calls may count (input, cache writes and output; not cache reads, nor the system prompt's own cache write); over it, the call row is marked `over-budget` and one notice tells you |
| `timeout_s` | 900 | the time limit of each call |
| `tools` | `Bash Read Glob Grep Edit Write` | the call's tools; the envelope must grant each |
| `workspace`, `envelope` | none | where the call runs, and under which envelope |
| `rules` | built-in short rules | the steward's rules; at most 5 KiB less 64 bytes, never cut |
| `pando_store` | `work` | the Pando store the turn reads and the summary goes to |
| `coppice` | `coppice` | the binary that delivers replies |
| `panes` | `{}` | lead name to pane label; a lead not named is its own label |
| `recall_k`, `poll_s` | 8, 5 | recall hits in the turn; how often `serve` looks |
| `memory_dir` | none | an absolute folder of memory files (`NAME.md`) the call may open with `note-open` |
| `view_bytes` | 65536 | the frozen view's budget in the system prompt, 4 KiB to 1 MiB |
| `caps` | see below | the byte cap of each part: `frame` 3 KiB, `rules` 5 KiB, `event` 8 KiB, `ledger` 3 KiB, `notes` 1 KiB, `recall` 2.5 KiB, and `user`, the whole user turn, 24 KiB |
| `prices` | Sonnet's | dollars per million tokens for `steward cost`: `input` 3, `cache_write` 3.75, `cache_read` 0.30, `output` 15 |

An unknown key or a bad value stops every command with the reason.

```bash
daisugi steward run-once     # the oldest waiting event, then stop
daisugi steward serve        # every event as it comes; Ctrl-C ends it after the event at hand
```

One runner holds a state folder; a second is refused. The call is `claude -p` under the warden
in enforce mode, with the Pando skip marker set, so the turn is never logged as your chat. It
drops Claude Code's defaults: a short system prompt of its own that carries the rules, the
write-back contract and the frozen view, `--tools` with only the configured tools, and
`--strict-mcp-config` with one MCP server, Pando's lookup (`daisugi pando serve --lookup`),
which lists only `zoom` and `date`, so the call can open a vague view line or date it. The
envelope must grant both, or run-once and serve refuse to start:

```yaml
permissions:
  mcp_allowlist: [pando/zoom, pando/date]
```

## Open a memory file

A memory file's why and how-to-apply lines are where your sense lives, and the turn has no room
for every file. With `memory_dir` set, each live turn has a "Memory files" line that names the
command, and the call runs it when it needs one file in full:

```bash
daisugi steward note-open owner-voice --state /path/to/state   # prints <memory_dir>/owner-voice.md
```

NAME is a plain name (`A-Z a-z 0-9 . _ -`, never `.` or `..`, no `/`); `.md` is added. It
prints at most 8 KiB, and a longer file ends with the line `cut at 8 KiB of N bytes`. It only
reads: it writes, makes and locks nothing, and never makes the state folder (L20). A refused
name, or a config with no `memory_dir`, exits 2; a missing file exits 1.

The call reaches it through the Bash tool, so with `memory_dir` set, run-once and serve refuse
to start unless `tools` holds `Bash` and the envelope allows shell with `daisugi` in
`shell_allowlist`. The warden matches a shell command by its head only, so `daisugi` alone lets
every daisugi verb through. Pin the whole command with an invariant, with your state folder in
the regex (dots and other regex characters escaped; the command quotes a path that needs it):

```yaml
permissions:
  shell: true
  shell_allowlist: [daisugi]
invariants:
- type: note_open_only
  description: Bash runs only note-open.
  expr:
    op: forall_steps
    pred:
      op: implies
      a: {op: equals, path: type, value: shell}
      b: {op: matches, path: command, regex: '^daisugi steward note-open [A-Za-z0-9._][A-Za-z0-9._-]{0,127} --state /path/to/state$'}
```

With it, Bash runs note-open for your state folder and nothing else: no other daisugi verb, no
other folder, no chained command (`TestStewardLiveCallCanRunNoteOpenAndNothingElse`). If the
steward needs other shell commands, add each as another branch of the regex.

The shadow's draft has no tools, so a shadow turn has no Memory files line and inlines no file.

To give the steward the one-line facts of your memory files, import them as notes, each with the
file it came from. The turn shows a note's file, `n-7 <time> (file: owner-voice) <text>`, so
the call can open that file with note-open.

```bash
daisugi steward notes import facts.jsonl                          # {"text": "...", "source": "owner-voice"} a line
daisugi steward notes import facts.jsonl --state STATE/shadow     # the same notes for the shadow store
```

The whole file is checked first: a note over 280 bytes, a source that is not a plain file name,
or a line that is not such an object refuses the file, names each bad line, and adds nothing.
A note with the same text from the same file is added once. Notes imported into the shadow
store are there for every draft, as the memory the new steward starts with.

## What one event does

1. The runner takes the oldest waiting event.
2. It builds the turn. The system prompt is the rules, the write-back contract and the
   frozen view of the whole chat. The user turn is the view's lines added since the
   freeze, the threads that hold the event's ids and the sender's threads, the notes that
   hold its ids or share words with it, a Pando recall on its ids and words, and the event
   last. Every other thread and note is one count line. A commit id, cmd id, board number
   or quoted ruling in the event that the ledger or notes hold always reaches the turn word
   for word.
3. One call. The answer must end with a JSON block: replies, ledger operations, notes of at
   most 280 bytes, and one summary line. A call that fails, or whose block is not valid, is
   retried once with the reason. A second failure marks the event failed and queues a notice
   that tells you.
4. The block is stored and the ledger changed in one transaction. Then each reply goes to the
   outbox and to the lead's pane with `coppice pane send-text` (a reply to `owner` goes to
   `coppice floor note`). When coppice fails, the reply stays in the outbox and the reply row
   says why.
5. The summary line goes to Pando, and the event is done.

A runner that dies part way loses nothing: an event it left running is run again with the
attempts it had used, and one whose block was stored is finished without a new call or a
second reply.

## The frozen view

The view is frozen into the system prompt and kept in `steward.db`. It is frozen again only
when Pando merges lines below its fine end, when the lines added since pass 16 KiB, when
they no longer fit beside a long event, or when `view_bytes` changes. Between freezes every
call sends the same system bytes, and the cache serves them at a tenth of the input price.
Each freeze costs one cache write of the whole view. The cache also expires after a few
minutes without a call, and the next call writes it again.

Pando's own view can be larger than `view_bytes`. Then the longest lines are clipped first,
all to one length, so every line keeps its id and the start of its text and the whole chat
stays in sight. A line too vague to answer from is one `zoom` away.

## What it costs

```bash
daisugi steward cost            # each event's tokens and dollars, and the total
daisugi steward cost --json
daisugi steward cost --state STATE/shadow
```

Each call row keeps its uncached input, cache writes, cache reads and output apart. The
report prices them at `prices`. A call that reported no usage is named as not priced; it is
never counted as free.

## Compare it with the old steward (shadow)

```bash
daisugi steward shadow --transcript SESSION.jsonl --limit 20 --dry   # turns only, no call
daisugi steward shadow --transcript SESSION.jsonl --limit 20         # drafts, one call each
daisugi steward shadow --transcript SESSION.jsonl --limit 20 --view-bytes 32768 --dir STATE/shadow-32k
```

`--view-bytes` sets the view budget for the run and `--dir` its folder, so one rerun can try
32, 64 and 96 KiB side by side, and `steward cost --state DIR` prices each.

Shadow takes each `<cross-session-message>` the old steward received as an event, with the
reply that followed it and that reply's tokens. It keeps its own store under `state/shadow/`,
drafts replies into `state/shadow/drafts/`, never delivers and never writes to Pando. Each
draft reads Pando as of its own message's time: the view and recall hold only what was logged
before it, so a draft never reads the old steward's answer. A summary line that covers a later
message is not shown; the view shows the built lines below it that are wholly earlier. The ledger
and notes of a draft come only from the earlier shadow events. A draft
call has no tools and no MCP server (`claude -p --tools "" --strict-mcp-config`), so replaying real messages can never act on
them, and shadow needs no workspace or envelope. Each line
it prints gives the event's turn size or call tokens beside the old steward's tokens. Reading a
real session log needs its owner's leave.

For scoring a live run, `steward.Score(reply, expected)` gives the precision, recall and F1 of
the exact ids in a reply.

## Does it know the shape?

The view is meant to let the steward answer questions about older work (who ruled what,
what shipped when, what waits on whom) without searching. The shape run tests that:

```bash
daisugi steward shape --questions set.jsonl                       # at the config's view_bytes
daisugi steward shape --questions set.jsonl --view-bytes 98304 --dir STATE/shape-96k
daisugi steward shape --questions set.jsonl --view-bytes 32768,65536,98304 --max-dollars 5
```

Each line of the set is `{"q": "...", "expect": ["...", ...], "kind": "who-ruled"}`, with an
optional `"at"` (RFC 3339, one time for the whole set) and an optional `"source_ids": [N, ...]`,
the message ids that hold the answer. Every line is checked first. All questions run one
after another in one store, on one frozen view, so the system prompt is the same for each
and the prompt cache is written once a run. Each call is asked for a plain answer (no
write-back block, no ledger, notes or recall) and has Pando's zoom and date, read only, for
at most 30 turns (`--max-turns N`; a safety cap only, so a call zooms as far as it needs).
`--recall` gives the call Pando's recall as a third read-only tool (the lookup
server runs with `--lookup-recall`), to measure the steward with recall at hand.
The lookup server logs each call's tool, id and n to `zoom.jsonl` in the
run's folder, never the text. Nothing is delivered and nothing goes to Pando.

Each answer is scored by whether it holds the expected strings; an id or a lead name in the
answer that was not expected counts against precision. A question with source_ids was
"zoomed to the right place" when a zoom's range [id, id+n) held one of them. The run prints
each question's line, then by kind and in all: precision, recall and F1, the right-place
count, zoom calls per question, and the cost (input, cache write, cache read, output) at the
config's prices; `--json` prints the whole report. A failed question's line says why: how
`claude -p` ended, its JSON's `subtype`, `result` and `errors`, and the end of its stderr. A
failed call is priced from the usage in its JSON, like any other; only a call with no JSON
is "not priced", and each cost line counts those. Several `--view-bytes` sizes run one after
another, each in `<dir>/<size>`, with a cost line for each size and one in total.
`--max-dollars X` stops the exam before a question that could pass X: the cost so far plus the
dearest question so far, so a whole question never passes the cap, and says so;
`shadow --max-dollars X` does the same before each event. Write the questions and their answers
from the record, apart from the code under test.
