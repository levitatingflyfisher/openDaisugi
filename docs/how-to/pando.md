# Use Pando R2, the conversation memory

Pando R2 keeps what was said. A verbatim log, a summary tree and a view sit in
one dir on disk. `daisugi pando` reads and writes it. No server needs to run.

## Where it lives

A store is the dir `<data home>/pando/<store>`. The data home is
`$OPENDAISUGI_HOME`, else the XDG data dir, else `~/.opendaisugi`.

There are two named stores: `work` (the default) and `home`. Any other name
that matches `[a-z][a-z0-9-]{0,31}` works too. Stores are separate on purpose.
Every command names one store with `--store NAME`. There is no `--store all`
and no search across stores. A `home` message cannot reach a `work` view,
because no code reads two stores at once.

Every command also takes `--data-dir DIR`, the data home that holds `pando/`.

## Read it

```sh
daisugi pando stores                    # the stores that exist
daisugi pando status                    # messages, nodes to build, messages not in the view yet, view size
daisugi pando log --day 2026-10-30      # one message per line
daisugi pando view                      # the summary lines a turn would see
daisugi pando zoom 0 4                  # open the node that starts at message 0 and holds 4
daisugi pando zoom 3 1                  # message 3, word for word
daisugi pando date 3                    # when message 3 was logged (UTC)
daisugi pando recall "sqlite index"     # ids and one line each; then zoom an id
```

A read command takes no lock. It sees every message a writer has already
synced, tended or not. The view is the last one a writer saved. Messages past
it are not in the view yet: `status` and `tend --dry-run` count them, and
`zoom ID 1`, `log`, `date` and `recall` read them word for word.
A store that does not exist gives `no store NAME at PATH` and exit 1.

These commands are for you, cron and your harness's MCP config. The warden
refuses `daisugi pando` (any verb) in a shell line that a pane agent or a
worker runs, and every read or write of a file under `pando/`. A worker never
reads the memory of its parent.

## Write it

```sh
daisugi pando append "we chose sqlite"          # a user message
daisugi pando append --kind note -  < note.txt  # standard input
daisugi pando tend                              # build the summary nodes that are missing
daisugi pando tend --dry-run                    # list them; no model call
daisugi pando tend --profile desk --max 200     # an agent profile, at most 200 model calls
daisugi pando tend --profile desk --wait        # a long run over a backlog (below)
daisugi pando pending                           # count the waiting nodes, per branch; no model call
```

One process writes a store at a time. A second writer gets
`another process has this pando store open` and exit 1.

`tend` asks a model for each missing node, one call at a time, oldest first.
It prints `nodes to build: N` before it starts. `--dry-run` prints it too.

`--profile NAME` picks an agent profile, for example a local model. With no
profile it runs Claude Code (`claude -p`, haiku). That is a paid call for each
node. A store you import old chats into can need thousands of them. So with no
`--profile`, `tend` stops when it would make more than 25 calls. It prints the
most calls it would make and does nothing else. Then pick one:

- `--profile NAME` to use an agent profile you chose.
- `--yes` to accept the default and pay for every call.

`tend` waits 120 seconds for one call. A slow model needs more: set `timeout_s` in its
agent profile (see [agent-profiles.md](agent-profiles.md)).

`--max N` makes at most N model calls this run, oldest first, across the store
and its child stores. Every call counts, and so does a re-ask. The question
asks for a line of about 3/4 of the limit (384 of 512 bytes, about 59 words at
6.5 bytes a word), with a `T` on the byte ruler at the target. A line up to the
limit plus 8 bytes is kept and cut to the limit. When the line is longer,
`tend` asks again, up to 5 calls for one node. A re-ask sends only the last
line, the target and the limit, with short rules to cut it; it does not send
the source again. A node
that runs out of calls keeps its shortest line so far, cut to the limit, or a
clipped copy of its source if there is none. A run with `--max 25` or less
never stops to ask. Run `tend` again for the rest.

While it runs, `tend` prints one line to stderr for each node it builds: the
level, the index, the seconds and the model calls so far. `-q` hides them. A
node is written to disk, and synced, the moment it is built, so a run you kill
loses only the node in flight. `daisugi pando status` shows the number of
clipped nodes.

When it ends, `tend` prints `built: N, fell back to clipped: M`. A clipped
node holds the start of its source text, behind `[clipped] `, instead of a
summary: the model gave no line for it. When M is more than 0, `tend` adds one
line that says why and how to fix it. The usual cause is a thinking model that
spends the whole reply on reasoning, so the reply has no text. A local model
gets no token cap and five minutes of wall time a call, so this is a paid
profile's trouble. A profile is local when its base URL is on this machine's
loopback (127.0.0.0/8, `::1` or `localhost`) on the chat wire, recorded by
`tiers setup` or not; the router's port and an Ollama cloud model stay paid.
For a paid profile, raise `max_tokens` in the agent profile (it is 1024 for a
paid profile that names none; see [agent-profiles.md](agent-profiles.md)) or
use a model that does not think. Setting `thinking: off` in the profile
also stops most thinking models from spending the reply on reasoning, and
makes each call much faster.
If the first 5 model calls of a run all fall back, `tend` stops with exit 1
and says so, so a model that cannot work fills the store with 5 clipped nodes
and not thousands.

### Headers

Every summary line carries a header that Pando makes from the source by rule,
never the model: the time span of its messages in UTC, the speakers, the chat,
and the ids and dates the text names (commit hex with a digit and a letter,
`board-NNNN`, `cmd-<hex>`, ISO dates and dates like `3 Dec`), each once, in
the order they first appear, at most 8, then `+N more`:

```
0+4|[11-12 21:00–22:14 · user, steward · chat 1a2b3c4d · ad687e9a board-0241 +2 more] the owner chose ...
```

The header sits beside the line, outside its 512-byte cap, so the model keeps
the whole budget for what happened and what was decided; the prompts ask for
only that. A parent's header is made again from every message under it. A leaf
that is its message word for word has none. Nodes built before headers have
none and read as before; nothing needs building again. `--redo-level 0` builds
every node again, headers included, if you want them on old nodes.

### A long run: `tend --wait`

A backlog of a thousand nodes on a local model is a day of calls. `tend
--wait` is made for it:

- It lets go of the store during each model call, so the hooks still save the
  chat.
- Before each call it waits in the allotment queue for the card, up to 10
  minutes, as a scavenger: Payments and other leads go first. Past the wait it
  stops with `the card stayed busy for 10m0s` and exit 1. It claims only for a
  profile on the allotment's `endpoint`, and not even then when a model server
  run with `allotment run --serve` holds or waits for the card on that
  endpoint: the server's lease stands for the card.
- A server that is loading its model (503 `Loading model`, Ollama's `loading
  model`) or not listening yet (connection refused) is waited for on the same
  node: 10 s, then 20 s, and so on up to 60 s steps, for up to 5 minutes. These
  waits are not model calls and not failures. Past 5 minutes the call fails.
- A call that fails or runs past its wall time delays its node and never
  clips it; the run goes on with the next branch. Two failures in a row end
  the run. A run that left a node for a failed call, or a store for a writer
  that kept it locked, ends with exit 1 and says so, so a service with
  `Restart=on-failure` starts it again.
- `--max N` caps its model calls (exit 0 at the cap).
- Ctrl-C or SIGTERM stops it cleanly, and its claim on the card is released.

It prints one line per node to stderr (`-q` hides them) and the counts at the
end, never chat text. `--keep-pairs` appends each model line and its source to
`<data home>/pando/pairs/<store>.jsonl` (mode 0600, chat text, never printed),
for a later distillation; at about 3 KB a node it is some 3 MB per 1,000
nodes.

### The night

`daisugi pando follow` only logs. The nightly auto tend (`daisugi hook
auto-tend`, from the `daisugi-tend` timer at 02:30) builds the summary nodes
after its distill stage: the pending nodes of the `work` store and its
branches, with the profile `daisugi pando profile` set, as a long run that
waits up to 30 minutes for the card. With no profile, or the paid `default`,
it skips the step with one line. It makes at most `pando.night_max_calls`
model calls a night (160 by default, about four hours at 90 seconds a call),
and the rest waits for the next night:

```yaml
pando:
  night_max_calls: 300
```

Its lines in the auto tend's log are counts only: `pando: built N nodes with
PROFILE (M model calls, F failed); P pending`, and why it stopped early.

### Try a profile

Try a profile before a long run, and to compare models:

```sh
daisugi pando tend --profile NAME --show-profile            # what the profile sends; no key, no call
daisugi pando tend --profile NAME --trial 1 --report r1.json # one node: the preflight
daisugi pando tend --profile NAME --trial 30 --report r30.json --pairs p30.json
```

A trial builds the profile's summarizer as `tend` does, asks it for up to N
waiting nodes (leaves first, then a few parents) and keeps the lines in
memory: the store is not written. The first node is a preflight. An empty
reply, a cut at the token limit, a timeout or a failed call stops the trial
at once with exit 1, and names the setup and the stop reason. The report
holds, per node, the seconds, the calls, the re-asks among them and their
seconds (`reasks`, `reask_seconds`), the stop reason (`stop`, `length`,
`empty`, `timeout`, `error`), the bytes against the cap, the ids, dates and
numbers of the source that the whole line (header and content) keeps, the same
for the content part alone (`content_ids`, ...), the header's bytes, the
source's bytes and what the model read of it after the code pre-pass
(`source_bytes`, `model_bytes`), and totals. The nodes a trial picks depend
only on the store, so the same trial run once for each profile (one model
server at a time) compares models on the same nodes.

Before the model reads a message, code cuts what a summary never needs: a
fenced block or a run of log lines longer than 10 lines keeps its first and
last 3 lines and an `[N lines cut]` line, and a long line said again in the
same message becomes one `[N repeated lines cut]` line. Prose is never cut. When the card is held, the trial waits for it in the allotment queue,
up to 10 minutes a node, and past that stops with `the card stayed busy`. `--pairs` holds the
first five lines, which are chat text: delete the file after. The report and
the pairs file must be outside the data home. The command prints numbers
only.

Build the clipped nodes again once the model is fixed:

```sh
daisugi pando tend --redo-clipped               # the same --max, --profile, --yes and --dry-run
```

It prints `nodes to build again: N` first. Then, oldest first, it asks the model
again for each clipped node, and for each node above one, because a parent's
line is made from its two children. A new line is added for a node; the tree
keeps the last line it holds for a node, so no file is cut. `--max` counts
model calls here too, and a run with the default model over 25 calls asks for
`--profile` or `--yes` first. A node that still comes back clipped is left as
it was. A parent may not be built again in the same run when `--max` stops it;
the next `--redo-clipped` finds it.

The 25-call limit counts the model calls the run can make, not the nodes. It
prints that count as `model calls: at most M`, under `nodes to build again`.
The count is an upper bound: a parent whose child is built again may need no
model call when the new lines fit together, and the plan cannot know that
before it runs.

A model never sees the `[clipped] ` marker. When a parent is made with a
model, both lines go to it without their markers, and a parent that falls back
to a clipped copy has one marker. A parent made by joining two lines has one
marker when either line is clipped.

To let a slower model write only the upper levels, or to compare two models on
the same nodes, build again by level:

```sh
daisugi pando tend --redo-level 2 --profile muse   # every node at level 2 and above
```

`--redo-level N` builds again every node at level N and above, lowest level
first, then oldest. Level 0 is the node of a single message. The run adds a
new line for each node, as `--redo-clipped` does, and takes the same `--max`,
`--profile`, `--yes` and `--dry-run`. With both flags, the run builds the
union of the two sets. A node whose new line is the same as the old one is
left.

A redo run that stops, on a failed call or on `--max`, goes on where it
stopped. It leaves a file `tree/redo.json` in the store. The file holds the
set the run picked, the `--profile` it used, and how many node lines the tree
held when it began. The next run with the same flags and the same profile skips
a node that has a newer line than that and whose line is not clipped. The
`nodes to build again` count shows only the nodes left. A run that goes through
every store removes the file. A run with other flags or another profile replaces
it and starts over. To start over with the same flags, delete `tree/redo.json`
first. A run for other flags or another profile that finds nothing to build
leaves the file as it is. A child store that is locked and skipped keeps its
file. A node whose new line equals the old one gets no newer line, so a
resumed run calls the model for it again.

The rule cannot tell a redo write from a write of the ordinary `tend`. A node
that `tend` builds after the file was written is skipped by the resumed redo.
To catch it, delete `tree/redo.json` and run the redo again.

The line count follows the order of the day files in `tree/`. The clock must
not be behind the newest one. Before a redo on a copied store, compare
`ls tree/ | tail -1` with `date -u +%F`.

Run it from cron on a box with no coppice.

A message is never out of sight. A tended view covers every message, with a
summary line if nothing finer fits. A message logged since the last `tend` is
not in the view yet, but every read command still finds it.

## Let a harness read it (MCP)

`daisugi pando serve --store work` is a stdio MCP server named `pando`. It has
read tools: `zoom(id, n, offset?, size?, child?, branch?)`, `date(id, branch?)`,
`recall(query, k?)` and `view()`. With `branch` the id is inside that branch
(see "Branches" below). With `child` (a worker's label, as its report names it)
the id and n are inside that worker's child store. Each call reads the store as it is then, so a
server that runs for days sees what was logged since it started. It has no write tool.

`daisugi install` registers it for you: in `~/.claude.json` for Claude Code, in
`config.toml` for Codex and in `config.yaml` for Hermes (the pando layer; see
"Keep it live" below). To register it by hand in one session, use
`claude --mcp-config pando.json` from your own shell:

```json
{"mcpServers": {"pando": {"command": "daisugi", "args": ["pando", "serve", "--store", "work"]}}}
```

The entry sits in the user config, so every Claude Code under that home starts
the server, a steward worker and a model call of daisugi's own included. Those
processes carry `DAISUGI_PANDO_SKIP=1`. The server then lists no tool and
answers every call with "The memory is closed to this process". A worker gets
no part of the household memory; it keeps only its own child store.

Its name is `pando`, so `mcp__pando__recall` does not meet the pathway tool
`mcp__opendaisugi__recall`.

## Keep it live

The pando layer of `daisugi install` is on by default (`--only pando` writes
only it; `--uninstall` takes it out). It writes four things:

- The MCP server `pando` (above), for Claude Code, Codex and Hermes.
- Four Claude Code hooks. `SessionStart` puts the view in the context of a new
  chat. `UserPromptSubmit`, `Stop` and `SessionEnd` log the chat. The three
  logging hooks run in the background, so a store that a model call holds never
  slows a prompt.
- A Hermes plugin, for the Hermes root and for each profile. It gives the view
  on every turn, because Hermes does not keep what a plugin adds to a turn. The
  text is the same bytes until the memory changes.
- A systemd user service, `daisugi-pando.service`, that runs `daisugi pando
  follow`. Install enables and starts it for your real home, and uninstall
  stops and disables it. `install --dry-run` says so and does nothing. A unit
  file that you wrote yourself is backed up first and never removed.

Set the agent profile that builds the summary nodes with `daisugi pando
profile NAME`. Follow only logs either way: with a profile it says once
`follow: logs only; summary nodes are built at night by the auto tend (pass
--tend to build them now)`, and the night builds them (see "The night" above).
With no profile it says the nodes wait for one. `follow --tend` builds them as
it goes.
`daisugi config show` does not list this profile yet.

### pi

pi keeps its sessions in a format of its own, so the hook cannot read a
transcript. Its memory is a pi extension of its own,
`~/.pi/agent/extensions/pando-memory/index.ts`, which
`daisugi install --harness pi` writes beside the warden's extension
(source: `src/opendaisugi/harness_pi/pando/index.ts`). It does three things:

- A new session reads `daisugi pando context`, and its first prompt carries
  that view once, as a stored message. A resumed or forked session has it
  already.
- At the end of each run it sends the run's user and assistant words to
  `daisugi pando hook` as a `Turn` event:
  `{"hook_event_name": "Turn", "harness": "pi", "session_id": ..., "cwd": ...,
  "messages": [{"role": "user", "text": ..., "at_ms": ...}]}`. The hook logs
  each message once (pi may end a run twice), and a reply keeps its own
  line. The turn goes where a Claude chat would: a worker logs nothing, and a
  lead's turn goes to its branch.
- It registers `daisugi pando serve` with pi's built-in MCP support, so
  `mcp__pando__recall`, `zoom`, `view` and `date` are tools in every session.

It runs in pi's own environment and working dir, so the branch and worker
markers a pane starts with reach the memory. A failed call costs the memory a
turn, never the chat. Any harness without a readable transcript can send the
same `Turn` event.

### Which chats enter the memory

Only chats that you (or your spouse, through Hermes) have with an agent
directly, and the steward. A worker the steward started, and a model call that
daisugi or coppice makes for its own work (the summarizer, the shell-history
split, envelope generation, the Python `claude -p` backend), are not your
chats. They carry `DAISUGI_PANDO_SKIP=1`. The hooks, the `context` verb and the
MCP server give them nothing, and nothing they say is logged.

A worker runs in the project, where your own chats run too, so the directory
cannot tell the two apart. The session id does. Two things put a worker's
session on the skip list, `<data home>/pando/skip.sessions` (one id or
transcript path per line, append only):

- Its own hooks. A hook that runs with the marker still reads its event, and
  adds the `session_id` and the `transcript_path` to the list. Follow, the
  importer and the hooks then drop that session.
- Its spawner. When coppice starts a worker it sets `DAISUGI_PANDO_SKIPLIST`
  to the list. Each `claude -p` call below it gets a fresh session id,
  writes the id to the list first and passes `--session-id`. The list holds
  the id before the transcript exists, so no poll can take its first line.

A pane that an agent creates is a worker too. When a pane, a plugin or an
unplaced peer asks the server for a pane (the Hermes steward starting a Claude
pane, say), the pane gets both variables in its environment, and they stay on
its layout record, so a resume or a restart keeps them. A Claude pane of this
kind starts with a minted `--session-id` that is on the list first. A pane that
you start from the floor, the phone or a plain terminal is your chat and is not
marked. One edge: if you type `coppice pane create` in a shell inside a coppice
pane, coppice sees a pane as the caller, and the new pane is marked.

Follow also skips any Claude Code session whose directory is under the coppice
data dir. A worker keeps nothing in the memory. A line that
follow logged before the session was listed stays in the log: the log only
grows. A hook adds a session to the list once, not on every turn. When a spawner names
its own list in `DAISUGI_PANDO_SKIPLIST` (coppice does so under a `--data-dir`
of its own), the hook lists the session there too.

Hermes `delegate_task` children are workers too. They are sessions in
`state.db` with `source = 'subagent'` (or a `_delegate_from` mark in
`model_config`), and follow and the importer log none of their rows. Known gap:
whether Hermes calls the plugin for a child's turns, and so gives the child the
view, is not checked yet. It needs one test on the box with a logging plugin on
a delegated task. Also, nothing here starts Hermes as an internal model call; if
that ever changes, the call needs the marker.

The steward is logged once. coppice writes nothing to the store for it: the
steward is a pane, and coppice's own chat mode was removed. A
steward in a pane on Hermes is logged by the live feed from Hermes' `state.db`. A Claude Code pane steward runs under the steward
dir, which follow reads: its own hooks log it, as an ordinary chat (user and
assistant lines, not steward lines), and follow dedups against them.

A harness that runs agy for its own work (a benchmark, a batch job) is not
your chat either, but agy keeps its transcripts where your own agy chats are.
Such a harness lists each request in `<agy brain>/.transcript-skip` before
agy starts: one line, `sha256:` and the hex SHA-256 of the request with every
run of white space made one space and the ends trimmed, never the words. The
agy source (follow and `import --from agy`) leaves out every conversation
whose first request is listed. The brain dir is `~/.gemini/antigravity-cli/brain`,
or `AGY_BRAIN_DIR`.

Subagent agy conversations (spawned by a parent agent) default to summary mode
(`--agy-subagents summary`): Pando ingests their `send_message` reports to the
parent (or substantive final replies), bounded to 4 KiB each, and skips raw
tool-use turns and `"Waiting for ..."` progress chatter. Pass
`--agy-subagents skip` to omit subagent conversations altogether, or
`--agy-subagents full` for the raw assistant turns.

### What a new chat sees

The view lists the tree lines. After them comes "Not in the view yet": the
newest 20 messages that have no node yet, word for word, 300 bytes each. They
come from every chat in the store, so a line that your spouse wrote in
Mattermost can reach the model of the next chat you start, and a Hermes
turn. That is the one-tree rule. It is also why a worker gets no view.

### sprig

sprig links the memory in process; it needs no hook and no MCP config
([ADR-0038](../adr/0038-sprig-carries-pando.md), proposed). Name the store:

```sh
sprig --pando-store work "what did we decide about the reader?"
export SPRIG_PANDO_STORE=work          # the default for every sprig run
```

- Every turn carries the store's view, before the system prompt: the
  same bytes on each turn of the run, so the anthropic wire's cache keeps
  it. One view is at most `pando.ContextMax` bytes (160 KiB).
- The model gets three read tools: `mcp__pando__recall`, `zoom` and
  `date`, the names of the `pando` server, so the warden judges them as
  that server's calls. A warden envelope lists `pando/recall`,
  `pando/zoom` and `pando/date` to let them run. There is no write tool.
  On the claude-code wire the prompt lists them and sprig runs them.
- The task is logged when the run starts, and the answer, with one line
  for each tool call, when it ends. Both are Turn events through the code
  of `daisugi pando hook`, so they go where a Claude chat would.
- sprig makes no model call for the memory. `tend` builds the summaries.
- A run with no store, or a worker, logs nowhere and says so once on
  stderr.

The `claude -p` call that sprig makes on the claude-code wire carries
`DAISUGI_PANDO_SKIP`: it is sprig's model call, not a chat, so your own
hooks give it no second view and log nothing of it.

**A tree of agents is a tree of conversations.** A sprig child that
`daisugi tree run` starts (or that sprig's `spawn` tool starts through it)
keeps its chat in the memory of whoever started it:

| The parent | The child logs into | The child sees |
|---|---|---|
| at the store's root | a branch `sprig.<session>`, closed when it ends | its branch's view and the store's |
| in a branch | that branch (branches stay one level) | the branch's view |
| a worker, or no store | nowhere | nothing |

A child on an agent profile that names `pando_store` logs at the root of
that store instead ([agent-profiles.md](agent-profiles.md)). daisugi's own
agentic steps and a fenced child stay workers.

Not wired: OpenCode and OpenClaw have no pando hooks or plugin. Codex gets the
MCP server only: install writes `[mcp_servers.pando]` to `~/.codex/config.toml` and no chat hook.

## Workers keep nothing

A short worker never touches the memory. Its hooks see
`DAISUGI_PANDO_SKIP`: they log nothing, push no view, and put the session on
the skip list so follow and the importer leave its transcript alone. A
worker's report reaches the memory only as part of the chat of whoever reads
it. There is no `children/` dir; `zoom` with `child` (or `--child`) answers
with one line that says so.

## Branches: long-running agents

The Python port lags the Go and Rust builds for branches; run the Go or the
Rust `daisugi` for them. Go coppice and coppice-rs set a lead's folder when
they start the lead.

A long-running agent, such as a project lead the steward starts, gets a
branch: its own part of the one tree. A branch is a store inside the store,
`<store>/branches/<label>/`, with the same layout. Branches are one level
deep: one per lead, and a branch never holds a branch. A name with a `/` is
refused. See [ADR-0029](../adr/0029-pando-branches.md).

    pando/work/
      main/  tree/  view.json            you and the steward
      branches/<lead>/
        main/  tree/  view.json  folder  branch.json

### Which chats go where

A branch is its lead's folder. `branches/<lead>/folder` holds one absolute
dir. A chat's branch is:

1. the marker, `DAISUGI_PANDO_BRANCH`, when its process carries one (coppice
   sets it on a lead pane);
2. else the branch whose folder holds the chat's working dir;
3. else the store.

| Who | Where its chat goes | What it sees |
|---|---|---|
| You, your spouse (Hermes), the steward | the store | the store and every branch |
| A lead (the marker, or a chat in its folder) | its branch | its branch only |
| A worker of a lead (`DAISUGI_PANDO_BRANCH` and `DAISUGI_PANDO_SKIP`) | nowhere | recall, zoom and date over the branch; no view |
| A worker with no branch (`DAISUGI_PANDO_SKIP`) | nowhere | nothing |

Set a branch and its folder:

```sh
daisugi pando branch payments --folder ~/code/Payments-worktrees/lead-payments
daisugi pando branch payments              # make or reopen it, folder unchanged
```

Two branches' folders never nest: a folder that is, holds or sits inside
another branch's folder is refused, so a chat has one branch. `branch` opens
a closed branch again, as a new lead does. A process with a marker cannot run
it. Hermes sessions have no folder, so every Hermes row goes to the store.

A branch's chat never goes into the log above it. The hooks and the follow
service use the folder; nothing writes a session map. A lead's pane should
start inside its folder: a marked chat outside it is logged into its branch
by its hooks, and into the store by the follow service.

### Read a branch

```sh
daisugi pando branches                         # every branch: name, state, messages, folder, newest line
daisugi pando view --branch payments            # the branch's own view
daisugi pando zoom 0 4 --branch payments        # a node inside a branch
daisugi pando recall "epub parser"             # the store and every branch; a hit in a branch reads payments:12+4
```

From the store, `recall` finds lines in every branch, and each hit names its
branch: `payments:12+4` is the node `12+4` of the branch `payments`. Zoom it
with `--branch payments` (or `branch: "payments"` in the MCP tool). Your view
(`context`, `view` and the steward's), ends with one line for each live branch: its label and the
summary of its newest root node.

A process in a branch sees its branch, never the store above it or another
branch. `branch` in its tools may name its own branch only. A bad, missing
or linked marker gives a closed server and no view. Its `daisugi pando`
refuses `stores`, `append`, `tend`, `import`, `migrate`, `follow`, `close`,
`branch` and `flatten`.

### Close a branch

```sh
daisugi pando close payments
```

A closed branch keeps every message, and `recall` from above still finds it.
The view above no longer names it. A branch is never deleted. A message or a
Hermes row goes into a closed branch and leaves it closed. Only `branch` (a
new lead) opens it again.

### Move an old store once: flatten

A store from before 14 Nov 2026 may hold branches inside branches,
`children/` dirs and the session map `branch.sessions`. `flatten` moves it
once:

```sh
daisugi pando flatten --dry-run     # what it would do; it writes nothing
daisugi pando flatten
```

- A branch inside a branch becomes a top-level branch: `payments/ui` is
  `payments.ui`. Its files move whole; nothing is renumbered or written again.
- `children/` and `branch.sessions`, at every level, go to
  `<store>/attic-<date>/` under their old paths. Nothing is deleted.
- A branch's folder comes from its dir routes in the old map when they name
  exactly one dir. Every branch left without one is listed, with the
  `branch` line that sets it.
- It prints the message count of the store and each branch before and
  after, and fails when they differ.
- It takes the lock of the store and of every branch, so it says `busy` and
  changes nothing while the follow service or a lead writes. Stop them first.
- A new name that is taken already is refused before anything moves.

### Move chats out of a store

Chats that are not yours can still reach a store, as a benchmark run through
agy did before its runner listed its requests. `move` takes them out whole
and deletes nothing:

```sh
daisugi pando move --chat 'agy:*' \
  --first-user-starts 'You are answering items' \
  --first-user-starts 'You are an expert evaluator' \
  --to bench --dry-run
```

- `--chat PATTERN` matches a chat id; `*` is any run of characters
  (`agy:*` is every agy chat). `--first-user-starts WORDS`, given once or
  more, keeps only chats whose first user message starts with WORDS, after
  its speaker tag (`agy user: `). A chat moves whole or not at all. Messages
  with no chat id never move.
- `--dry-run` prints counts only: chats, messages, by day (UTC) and by role,
  the messages kept, and the built nodes that would stay or be built again.
  It takes no lock and writes nothing.
- The move copies the chats to `--to` (made if new; never `work`), in order,
  with their kind, text, date, act and source. A message the target holds
  already is not copied again, so a move that stopped can run again.
- The source (`--from`, else `--store`, else `work`) gets a new log without
  them. Ids run 0, 1, 2 ... with no gap, so each kept message after the first
  moved one gets a new id; the rest of its line is the same bytes. Ids that
  old summary lines name past that point no longer match.
- A built node stays, at its new id with the same line and header, when no
  moved message is under it and its first message lands on a node boundary
  again. Every other node is pending: `pending` counts them, and the drain or
  the night builds them. Leaves always stay.
- The old `main/`, `tree/` and `view.json` go to
  `<store>/attic-DATE-move/`. The view is rebuilt from the tree, and a log
  file that had a tail index gets a new one.
- The moved chats go on the skip list, so follow, the hooks and an import
  never log them into the store again.
- It holds the store's lock from its first read to its last write, and
  refuses (`busy`, exit 1) while the lock is held or while `pando follow`,
  a `pando tend` or `hook auto-tend` runs on the store. Stop the follow
  service and the drain first, and start them after.
- Branches are not touched: it moves chats at the root of the store.

### A lead's clone

In a git repo, `spawn` with `long_running` starts the lead in a shared clone
of its own, `<repo>-worktrees/lead-<branch>`, on a branch of that name. Its
Claude project dir is its own, and its git never writes your repo. Bring its
work over from your own repo with `git fetch <clone>
lead-<branch>:lead-<branch>`; the spawn answer gives the line, and a later
clone of the same lead starts from that branch. A lead may start helpers:
`pane.create` with `long_running` from a lead's pane starts a long-running
helper on the lead's own branch, with no skip marker, so its chat is kept
there. Branches stay flat: a helper names no branch of its own. A worker,
or an agent with no branch, is refused. The clone's dir is the
branch's folder (`daisugi pando branches` shows it): every Claude session
whose working dir is under it, a `claude -p` the lead runs included, goes to
the branch. In a project that is not a git repo, the lead runs in the
project, the project is the branch's folder, and the spawn answer says so. A
clone that cannot be made (a dir in the way, a git error) refuses the spawn,
and so does a folder that nests with another branch's folder: a chat has one
branch.
Do not work in `<repo>-worktrees/lead-*` yourself. Run no git command inside
a lead's clone: its git config, hooks and aliases are the lead's, and git
would run them as you. The fetch above, run in your repo, runs nothing of the
clone's. A Claude chat you start inside the clone goes to the lead's branch,
not to your store, because its dir belongs to the branch.

### What the fence does with branches

The MCP scoping is a soft wall: a process that can read the files can read
past it. The Landlock fence is the hard wall. It shuts all of `pando/` to a
fenced agent. A fenced pane with a branch gets its branch dir read only
(`--allow`), so the kernel lets it read its branch and nothing else
of the memory: not the store's log or view, not a sibling branch, not a
listing of `branches/`. The fence cannot let a branch write, because the
data home is the warden's state. So a fenced agent's hooks only read, and the
follow service logs its chat from outside the fence.

The fence grants of `~/.claude` only Claude's config, `statsig` and the
login token, and of `~/.claude/projects` only the workspace's own dir. So a
fenced agent cannot read the Claude transcripts of your other projects, your
prompt history (`history.jsonl`), or other sessions' todos, plans and file
history. It can still read `~/.claude.json`.

What this does not cover:

- An unfenced agent can read every file of its user, the store above included.
- coppice starts long-running agents on Claude only.
- A fenced lead reads its repo's objects (its clone borrows them) and nothing
  else of your repo: not its config, hooks or refs.
- A sprig tree child has no MCP client; it reads its branch through
  sprig's own read tools (see "sprig" above).

## Bring old chats in

See [import-old-chats.md](import-old-chats.md). Add `--tend` (with `--profile`, `--max` and `--yes`) to build the summary nodes at once instead of running `tend` after. The same 25-call limit applies.

## Move the old coppice log

Before this change, coppice kept the log in `<data home>/foreman`. Run:

```sh
daisugi pando migrate
```

It copies `main/`, `tree/`, `view.json` and `import.json` to
`<data home>/pando/work`, opens the copy, checks it holds the same messages
and the same view, and then renames the old dir to `foreman.moved-<UTC stamp>`.
It deletes nothing. Stop coppice first: with the old dir open it says
`coppice has this chat open; stop it first` and copies nothing. A second run
says `already moved: PATH` and exits 0. The steward's own files stay in the
moved dir; coppice no longer reads them, since the chat mode that wrote them
was removed.

## Python

The Python package `opendaisugi.pando` reads stores and serves the same MCP
tools. It never writes. It does not read branches: for a process with
`DAISUGI_PANDO_BRANCH` or `DAISUGI_PANDO_SKIP` it serves no tool and its read
verbs exit 1. `daisugi pando append`, `tend`, `import` and `migrate`
in the Python CLI print that and exit 2; use the Go or Rust binary.
