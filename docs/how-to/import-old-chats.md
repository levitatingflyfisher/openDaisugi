# Bring your old Claude Code and Codex chats into the memory

The memory (Pando R2, the `work` store) can know what you said in earlier
chats. It does this only if you choose: nothing is read before you run the
import.

Where the text goes: imported messages are summarized by the model that
builds the nodes, the one you pick for `daisugi pando tend`. If that model is a
remote one, your old text goes there. Choose with that in mind.

## Run the import

The importer is part of daisugi, so it works with no coppice running:

```sh
daisugi pando import --dry-run       # count them. No model call, no write.
daisugi pando import                 # queue and log every chat with new messages
daisugi pando tend                   # then build the summary nodes
```

`daisugi pando import` is in the Go and Rust daisugi, the ones the installer
puts on your path. The Python daisugi only reads a
store: its `daisugi pando` has no `import`, and says so.

`tend` with no `--profile` runs Claude Code, one paid call for each node. A
long history needs thousands of calls. Over 25 nodes, `tend` prints the count
and stops until you choose: `--profile NAME` (an agent profile, such as a local
model) or `--yes` (accept the default and pay). `--max N` builds at most N
nodes in one run, oldest first, so you can do a part and look at the cost. The
same applies to `import --tend`. If the model gives no text for some nodes,
`tend` counts them (`fell back to clipped: M`) and says why; see
[pando.md](pando.md) for `max_tokens` and `tend --redo-clipped`.

Options: `--from claude|codex|web|all`, `--dir PATH`, `--since 2026-01-01`, `--tools` (also tool
calls and their results; off by default), `--store NAME` (default `work`). A
model's thinking is never taken. `coppice steward import` still works and runs
the same code on the `work` store, with one difference: it leaves out a chat
whose folder a branch's route takes, because that chat logs into its branch.
Its dry run says how many chats it left out, and why.

## Chats in a folder: `--dir`

The importer reads `~/.claude/projects`. To read chats from another place,
for example sessions copied from another machine, name the folder:

```sh
daisugi pando import --dir ~/old-sessions --dry-run
daisugi pando import --dir ~/old-sessions
```

`--dir PATH` holds Claude Code chats in either form: project folders
(`PATH/<project>/<session>.jsonl`, the layout of `~/.claude/projects`) or
session `.jsonl` files straight in `PATH`. It replaces `~/.claude/projects`
for this run, and Codex chats are not read. Use it with `--from claude` or
with no `--from`; any other source is refused. Everything else works as with
the default folder: `--since`, `--tools`, `--map`, `--tend`, `--dry-run`.
Nothing is written to `~/.claude`.

A message is logged once, by its session id and its message id. A copied or
forked Codex rollout keeps its lines once.

## Chats from another machine: `--map`

A transcript names the project dir it ran in. On another machine that path is
different. `--map OLD=NEW` rewrites the front of that path, by path element, so
the same project gets the same name:

```sh
daisugi pando import --from claude --map /home/old=/home/new
```

It touches the project path only. It never changes message text.

## Chats from the claude.ai site

Export your data from the site and keep the zip on this machine. Then:

```sh
daisugi pando import --from web --web export.zip --propose chats.tsv
```

This writes `chats.tsv` and changes no store. Each line is
`key<TAB>store<TAB>reason<TAB>title`. Edit the second field to `work`, `home`
or `skip`. Then:

```sh
daisugi pando import --from web --web export.zip --accept chats.tsv
```

Only now do messages enter a store, each chat in the store its line names. A
web chat is keyed by its conversation `uuid` and each message by its own
`uuid`, so a run twice logs nothing twice. A line that says `all` is refused.

## Chats that were cut up and sorted first: `--pieces`

The sources above take a whole transcript. Sometimes you want only a part: one
project's share of a long chat that mixed several, with tool output and private
matters already taken out. Write that part as a pieces file and import it:

```sh
daisugi pando import --pieces payments.jsonl --branch payments --dry-run
daisugi pando import --pieces payments.jsonl --branch payments
daisugi pando tend --profile NAME
```

A pieces file is JSON Lines, one piece on each line:

```json
{"kind":"owner","ts":"2026-03-01T10:00:00Z","project":"payments","session":"a1b2","text":"which parser reads the epub"}
```

- `kind`: whose words these are. `owner`, `assistant` and `summary` are the
  usual ones; any lower-case word of letters, digits and dashes is taken.
- `ts`: when it was said, RFC 3339.
- `text`: the words. They are logged word for word.
- `project` (optional): a short name, on one line, at most 64 bytes.
- `session` (optional): a name for the chat the piece came from.

A field the file adds beyond these is not read. An empty line is skipped. Any
other bad line refuses the whole file and names the line, before anything is
written.

Each piece is logged as kind `past`, dated when it was said, oldest first. Its
text starts with `past <kind> in <project>: `. A piece is known by its
session, its time, its kind and its text. A file that you make again, with its
lines in another order, logs nothing twice, and a file that grew brings only
the new pieces.

`--branch PATH` puts the pieces into that branch of the store (see "Branches"
in [pando.md](pando.md)). The log above the branch takes nothing. `recall`
from the store finds the pieces and names the branch; an agent in the branch,
or in a branch above it, finds them too. A branch that does not exist is made,
open, so the view above shows one line for it. `daisugi pando close PATH`
takes that line off and keeps the pieces searchable. A closed branch stays
closed. With no `--branch` the pieces go into the store itself. `--branch`
goes with `--pieces` only: the other sources write the store.

`--dry-run` prints the count, the dates and how many pieces are over 512
bytes. Each of those needs a model call when the nodes are built. It writes
nothing. `--since DATE` leaves out older pieces. The import only logs: run
`daisugi pando tend` after it. When the follow service runs with a profile, it
builds the nodes of a branch in the background, one model call in each cycle,
with no `tend` from you.

The import logs at once and keeps no queue, so `coppice steward import
--status` does not show it. If another process holds the store or the branch
for more than 20 seconds, the import logs nothing and says so. Run it again.

This source is in the Go build only. `daisugi pando --help` does not list it
yet, and the Rust build refuses `--pieces` as an unknown option.

## Watch it

`coppice steward import` queues the chats, and the follow service logs the
queue. In a shell:

```sh
coppice steward import --status          # running, paused, done
coppice steward import --pause           # stops at the next message
coppice steward import --resume
```

## Run it again later

Coppice's own model calls are not old chats: a session that lives in coppice's
own dirs is left out. Run `daisugi pando import`
(or `coppice steward import`) again after new chats, or after a chat you
imported has grown. Only new messages come in:
each message has an id from its transcript, and a message in the log is never
logged twice. A chat imported once is not marked done for good: the next import
reads it again and takes the messages it has not logged.

If the follow service holds the store, the import waits up to 20 seconds for
it. Past that, the messages stay queued and the follow service logs them, 50 in
each cycle, while it runs. A Codex rollout that is copied or forked keeps its lines once: a
line is known by its session id and its own text. The counts of a dry run may
count such a copy twice; the log does not. Codex chats that an earlier
pre-release build imported are imported once more, because their message ids
changed.

## Where the old messages are

They are in the store as kind `past`, dated when you said them. An agent
with the Pando tools finds them like any other message, with `recall`, `zoom`
and `date`. `coppice steward log --day 2026-03-01` lists them.

Rulings: FM-R-71 to FM-R-92 in `clients/ADJUDICATIONS.md`.

## Chats from pi and OpenCode

`daisugi journal parse` reads these two formats for chats recorded before you
installed daisugi. Each run parses one session:

```sh
daisugi journal parse ~/.pi/agent/sessions/<project>/<session>.jsonl --format pi -o eps.yaml
daisugi journal parse ~/.local/share/opencode/storage/session/<project>/<id>.json --format opencode -o eps.yaml
daisugi journal ingest eps.yaml
```

pi writes one JSONL file per session (format version 3; see
`pi.dev/docs/latest/session-format`). OpenCode writes one JSON file per session,
message and part. The OpenCode command takes the session file and finds its
messages in the `storage/message` and `storage/part` trees beside it. The OpenCode
layout has changed between releases, and the current release may not write it.
That is not verified; a parse of a session without messages exits 2 with
`no OpenCode messages for session <id>`.
