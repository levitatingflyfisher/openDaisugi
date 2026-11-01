# Share a GPU among several callers (allotment)

One graphics card holds one large model at a time. When several programs call local models
on the same card, each call can push the other's model out, and every push costs a cold load.
Allotment gives the card a ledger of leases: a caller asks for the card, waits its turn, uses
it, and gives it back.

- **Status:** built and tested against synthetic cases and a stub model server. A live trial
  on 2026-11-10 ran it on one real card (section 8). It has not been used on real work yet.
  The decision is
  [ADR-0031](../adr/0031-allotment-gpu-lease-ledger.md), Accepted.
- **What is checked, and how:** [the formal statement](../spec/allotment.md).
- **Only the Go `daisugi` has the `allotment` command.** The Python and Rust ones keep the
  config section and show the stage in `daisugi modules`, and that is all.

The ledger lives in the coppice server of the machine that owns the card. There is no new
daemon. A machine with no coppice server has no ledger of its own.

## 1. The four bands

Every lease has a band. A band says who may take the card from whom.

| Band | For | May take the card from | Gives the card up to | If the ledger does not answer |
|---|---|---|---|---|
| `interactive` | a person is waiting for the answer | `lead`, `scavenger`, `idle` | nobody | the call goes on with no lease |
| `lead` | long-running leads, and router turns | `scavenger`, `idle` | `interactive` | the call goes on with no lease |
| `scavenger` | background work that must finish some day, such as Pando's summarizer | `idle` | `interactive`, `lead` | the call does not start |
| `idle` | work that can wait for ever, such as a benchmark run again | nobody | all three above | the call does not start |

- Nobody takes the card from a holder of its own band. Callers of one band take turns in
  order.
- A higher band takes the card only when it is blocked: when the claim fits beside the
  holder, both run.
- A claim that names no band is `lead`, or its owner's ceiling when that is lower.
- A `scavenger` that has waited two hours gets the next free turn, for ten minutes. An `idle`
  claim has no such floor.

## 2. Turn it on

The section is in `~/.opendaisugi/config.yaml` (or the data home you use). Every key is
optional, and with no section at all the mode is `auto`.

```yaml
allotment:
  mode: auto              # auto | on | off
  backend: ollama         # the model server on this machine
  endpoint: http://127.0.0.1:11435
```

- `auto`: where there is a coppice server on this machine, or an `arbiter` is set, callers
  take leases. Where there is neither, nothing changes.
- `on`: callers expect a ledger. A ledger that does not answer is an outage, and the two
  lower bands then do not start.
- `off`: nobody takes a lease.

Check what the section says before you rely on it:

```bash
daisugi allotment config          # one line: mode, backend, endpoint, cards
daisugi allotment config --json   # the whole policy, every key with its value
```

A key the section does not know, a band outside the four, a backend this binary does not
know or a negative number is refused with one line that names it, for example:

```text
daisugi allotment: the allotment section: "boss" is not a band. The bands are interactive, lead, scavenger and idle. Nothing was changed.
```

The coppice server reads the section when its ledger starts and again every five minutes. A
section it cannot read never replaces the one in force.

## 3. Owners and what they may have

A lease belongs to an owner. The ledger works the owner out from the connection, so a caller
cannot name its way into a higher band.

| Owner | Who it is |
|---|---|
| `pane:<id>` | an agent in a coppice pane |
| `plugin:<name>` | a coppice plugin |
| `local` or `local:<name>` | a process of yours outside every pane; the name is the one it gave when it connected, such as `local:pando` |
| `token:<name>` | a caller on another machine, by the name of its web token |

Each owner has a **share** and a **ceiling**. The ceiling is the highest band it can hold. A
claim above the ceiling is lowered, not refused, and the reply says so. The rule for an
owner is the first of these that is set: its own entry, the entry of its kind, then share 1
and ceiling `lead`.

```yaml
allotment:
  owners:
    local:phone-interviewer: {share: 1, ceiling: interactive}
    local:pando: {share: 1, ceiling: scavenger}
    pane: {share: 1, ceiling: lead}
    token:laptop: {share: 1}
```

- **`interactive` is by entry only.** An owner reaches it when its entry says
  `ceiling: interactive`. You can also ask for it yourself with
  `daisugi allotment claim --band interactive` from a shell on the machine that is not in a
  coppice pane.
- **A larger share is a sooner turn,** not a larger slice. An owner that has used the card
  less than its share goes ahead of one that has used more, inside the same band.

## 4. See what is happening

```bash
daisugi allotment status          # the cards, who holds each, who waits
daisugi allotment status --json
daisugi allotment status --yields 10   # the last 10 yields: who had to yield, for whom, by which rule
daisugi allotment ads             # the cards of this machine's ledger, as JSON: free memory, loaded models, queue
daisugi modules                   # the allotment stage: ledger, peers, hooks
```

With no ledger on the machine, `status` says `No allotment arbiter on this machine.` and
exits 0. The Machines panel of coppice web shows the ledger of its own machine.

The ledger keeps its last 50 yields. `status --yields N` prints the last N, one line each:
the time, the lease that had to yield (owner, holder, band, kind, time held), the waiter that
caused it (owner, holder, band), and the rule: `preempted by a higher band`, `the hold rule,
past its limit of 30 m`, or `the host ran short of RAM`. The coppice server writes the same
line to its log for each yield.

The last line of `status` is the CPU: the cores, the load, and the share of the last ten
seconds in which some task waited for a CPU. The CPU is weighed, not queued: a pane's scope
has `CPUWeight` 100 and a heavy job run through `allotment run` has 20, so a pane stays quick
while jobs share what is left. Nothing crashes for want of CPU, so no job waits for it.

## 5. Run a job under a lease

Wrap a command. It waits for its turn, runs, and gives the card back when it ends:

```bash
daisugi allotment run --band lead --estimate 2400 -- python bench.py
daisugi allotment run --band idle -- python rerun_old_bench.py
```

| Option | Meaning |
|---|---|
| `--band B` | `interactive`, `lead`, `scavenger` or `idle`. Default `lead`; from a pane, `run` defaults to `scavenger`, so a test, build or install never pre-empts a model server's serving lease. A job that needs priority (a model run the owner waits on, GPU work that must go first) says `--band lead`. |
| `--holder H` | a label for the lease in `status`. Default: the command's name. |
| `--model M` | the model the job will load. The ledger prefers a waiter whose model is already loaded. |
| `--gpu G` | the card, where a machine has more than one. |
| `--vram-mb N` | how much of the card the job needs. |
| `--estimate S` | how long the job expects to hold the card, in seconds. |
| `--due-in S` | a deadline, in seconds from now. It counts in the order inside the band. |
| `--hold` | do not ask this job to give the card up to a waiter of its own band for the length of its estimate (`max_hold_s` when it gives none). |
| `--serve URL` | the command is a model server that answers on URL for as long as it runs. Its leases are serving: a waiter of its own band never asks them to yield; only a higher band does. A caller of URL makes no claim of its own. Status shows `SERVING`. ([ADR-0037](../adr/0037-allotment-serving-lease.md)) |
| `--ram SIZE` | claim memory (`5G`, `5000M`) on the memory card, and run the command in a systemd scope capped at that size. |
| `--ram auto` | claim the memory this kind of command needs, from its last runs (below). |

A run in a scope of its own reads the scope's memory peak, and tells the ledger at its end:
the kind of command, the peak, and whether it ended by itself, was killed at its cap, or was
stopped by a signal. A kind is one command shape: `go test`, `pytest` or `flutter build` with a
short hash of its targets and its repository, so `go test ./...` and `go test ./internal/x`
learn apart, and so do two repos. A new target gets the table's size the first time. `--ram auto` asks the ledger for
that kind's grant. Once three runs have ended by themselves, the grant is their largest peak
× 1.25 + 256 MB, rounded up to 256 MB. After a kill at the cap it is at least twice that cap.
With fewer runs it is the size measured for that kind, or 5G
([ADR-0035](../adr/0035-allotment-learned-grants.md)). `daisugi allotment grants` prints each
kind's runs, largest peak and grant. Only the kind's name and the numbers are kept, never the
command's arguments.

A model server that others call for hours runs under `--serve`:

```bash
daisugi allotment run --band scavenger --vram-mb 9000 --ram 16G --serve http://127.0.0.1:8091 -- llama-server --port 8091 ...
```

Without `--serve` the hold rule asks it to yield to the first waiter of its band once it has
held for `max_hold_s` (30 minutes), or for its estimate with `--hold`, and the waiter may be a
caller of that same server.

`run` cannot stop the calls of the command it wraps. When the lease is lost it says so once
and the command goes on. Use it for jobs that own their own pace.

A program that manages the lease itself uses three commands:

```bash
daisugi allotment claim --band lead --estimate 600   # prints: token 17
daisugi allotment renew 17                           # before the lease's time runs out
daisugi allotment release 17
```

A claim that must wait prints its place and how often to claim again. The ledger gives the
card to a waiter the moment it is free, and the waiter learns of it at its next claim. An
`interactive` or `lead` waiter claims again every 2 s; the two lower bands every `notice_s`.
A place is kept for `ttl_s` after the last claim.

## 6. What takes a lease with no work from you

These act only on a call whose address is the card's `endpoint`. A call to any other server
is left alone.

- **The router.** A turn that goes to the local model takes a `lead` lease for the length of
  the turn. It waits up to `router_wait_s` (default 20) for one. If none comes and the turn
  was sent to the local model to save cost, it runs on the model it first asked for. If the
  local model is what it asked for, the answer is 503 with `Retry-After: 20`. A stream that
  has started is never cut.
- **Pando's summarizer.** It is a `scavenger`, with the owner `local:pando`. With no lease it
  starts no model call and tries again at its next pass.
- **daisugi's own model calls** to that endpoint, from any command of the Go `daisugi`, take
  a `lead` lease.

When a `scavenger` or `idle` holder is asked to give the card up, its call in flight is
cancelled. **A `lead` is never cancelled.** A lead that is asked to yield finishes its call,
and the higher claim waits for it.

## 7. A second machine

Each machine arbitrates its own card.

- **A machine with a coppice server** keeps its own ledger and works with no network. To let
  its callers use other cards too, list the URL that coppice web answers on at each one:

  ```yaml
  allotment:
    peers: ["https://box.example.ts.net:8443"]
  ```

- **A machine with no coppice server** is a client of another machine's ledger:

  ```yaml
  allotment:
    arbiter: https://box.example.ts.net:8443
    arbiter_token_env: BOX_WEB_TOKEN     # the name of the variable that holds the token
  ```

A caller on another machine needs a web token of the machine that holds the card. The owner
of that machine makes it; see [Use the phone](phone.md) for how tokens are made and rotated.
The token's name is the owner the ledger sees: `token:<name>`.

The machine that holds the card guards it with three keys:

| Key | Default | Rule |
|---|---|---|
| `offered` | `true` | When false, every claim from another machine is refused with a reason. |
| `remote_ceiling` | `scavenger` | The highest band a `token:` owner can hold, whatever its entry says. |
| `min_ram_free_mb` | `4096` | Below this much free memory, a claim from another machine is refused and one that is held is asked to give the card up. Where free memory cannot be read, such claims are refused. |

**A card that peers use needs an address they can reach.** `endpoint` defaults to a loopback
address, which only the card's own machine can use. A holder on another machine that is told
to unload a model at a loopback address skips the unload and says so. So a machine that
offers its card sets `endpoint` to a tailnet address, has its model server listen there, and
uses the same address in its own agent profiles. One address for local and remote use is a
limit of what is built.

**How far a job may go** ([ADR-0032](../adr/0032-allotment-reach.md), proposed). Every place
has a privacy class, from the most private: `device` (this machine), `house` (another machine
of the household), `rented`, `cloud`. Every job has a reach, the least private class it may
run in. A job never runs past its reach, and nothing falls back to a place further out: a job
with no card inside its reach waits, or gets an error that says so.

```yaml
allotment:
  peers: ["https://box.example.ts.net:8443", "https://hired.example.ts.net:8443"]
  peer_places: {"https://hired.example.ts.net:8443": rented}   # a peer not listed is house
  place: house            # this machine's class toward its peers; rented on a hired machine
  owners:
    pane:w1:p9: {reach: device}   # this pane's jobs never leave the machine
```

- The default reach is `house`, which is what every job could do before reaches existed.
- An owner rule makes the reach more private, never less. A job can ask for less, not more.
- A peer's class comes from your config. Its ad can only make it look less private.
- The arbiter checks too: it refuses a claim from another machine whose reach does not include
  its own `place`.
- Built and tested on stand-ins. No `rented` or `cloud` place exists yet.

## 8. Timing keys

All in seconds, all in the `allotment` section. These defaults are estimates. None is
measured on real work. The readings under the table are from one trial.

| Key | Default | Meaning |
|---|---|---|
| `ttl_s` | 60 | a lease or a place in the queue ends this long after its last renew |
| `notice_s` | 5 | how often a `scavenger` or `idle` holder renews; a renew is how it learns it must yield |
| `grace_lead_s` | 60 | from the request to yield until a `lead` lease is revoked |
| `grace_scavenger_s` | 30 | the same for `scavenger` |
| `grace_idle_s` | 30 | the same for `idle` |
| `min_run_s` | 30 | a `scavenger` that has just started is safe from `lead` claims for this long |
| `max_hold_s` | 1800 | how long a holder keeps the card once a waiter of its own band exists |
| `max_declared_hold_s` | 7200 | the largest `--estimate` the ledger accepts; a larger one is lowered |
| `scavenger_floor_s` | 7200 | the wait after which a `scavenger` gets the next free turn |
| `scavenger_floor_window_s` | 600 | how long that turn is protected |
| `age_full_s` | 600 | the wait after which waiting counts in full in the order |
| `usage_half_life_s` | 14400 | how fast an owner's past use stops counting against it |
| `switch_cost_s` | 60 | the assumed cost of a model swap, until one is measured |
| `router_wait_s` | 20 | how long a router turn waits for a lease |

`weight_fairshare` and `weight_age` (default 1 each) set how much use and waiting count in
the order inside a band.

**What one trial read** (2026-11-10, one RTX 3080 with 10 GB, Ollama 0.40.7, models on a
spinning disk; single readings on this machine):

| Reading | A 12B model | A 7B model at a context of 20,000 |
|---|---|---|
| Cold load | 57 s | 49 s |
| Warm load | 3 to 7 s | 3 to 7 s |
| Unload | 0.2 s | 0.2 s |
| A dropped call until the card is idle | under 0.3 s | under 0.6 s |

- `switch_cost_s` (60) is close to a cold load and about ten times a warm one.
- A `scavenger` that was asked to yield gave the card up in under a second. One that ignored
  the request lost its lease after `grace_scavenger_s`.
- A waiting `lead` asked again every 20 s then, and started 10 and 15 s after the card was
  free. It now asks every 2 s. That interval is tested, not yet read on the card.

## 9. Limits

- **Without the door it is cooperative.** The ledger decides who should hold the card. It
  cannot stop a program that never asks: a caller that goes straight to the model server
  still evicts everyone else. The door (section 10) closes that for every call through the
  model server. A job that uses the card with no model server, such as a training script,
  must still claim by itself.
- **It is not a security boundary.** The owner guard keeps a caller from naming itself into a
  higher band. The door stops a call that forgot to claim. It does not stop a process of
  yours that looks for the model server's own port on purpose.
- **Revoking a lease does not free the card.** The card is free when the holder's call ends
  or is cancelled. A `lead` is never cancelled, so an `interactive` claim can wait for one
  lead call to end.
- **One model server is built:** Ollama. Another needs a backend in
  `clients/go/allotment`.
- **In `auto`, a crashed coppice server reads as "no ledger",** and callers go on with no
  lease. Set `mode: on` where that must be an outage.
- **Nothing here is measured on real work.** The cases are synthetic and the model server in
  the tests is a stub. The cancel, unload and load times of section 8 are single readings
  from one trial on one card.

## 10. The door: no model call without a lease

A caller that goes straight to the model server's port claims nothing. The server then loads
a model while the ledger has given the card to someone else. That happened on the reference
box on 10 November 2026: a large model loaded in the same seconds as a training job, and
the training job died.

The door is a small proxy. It takes the port the callers know. The model server moves to a
port that only the door uses.

```bash
# the model server now listens on 11436; callers keep using 11435
daisugi allotment door --upstream http://127.0.0.1:11436 --listen 127.0.0.1:11435
```

Callers change nothing. `endpoint` in the config stays the callers' port.

| A call | What the door does |
|---|---|
| can load a model (`/api/chat`, `/api/generate`, `/api/embed`, `/api/embeddings`, `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/responses`) and a live lease on the card runs that model | passes it. The router, Pando and a job under `allotment run --model` hold such a lease already. |
| can load a model and no lease runs it | claims for it (`--band`, default `lead`; the holder is `door/MODEL`; the size is the model's file and a quarter more, or the whole card when the size is not known or the model is larger than the card), waits up to `--wait` seconds (default `router_wait_s`), then passes it. The lease stays for its `ttl_s` after the call, so a chat does not claim again at every turn. |
| got no lease in time | answers 503 with `Retry-After: 5` and the command to wait in the queue. |
| loads nothing (any `GET`, `/api/show`, `/api/pull`, `/api/push`, `/api/create`, `/api/copy`, `/api/delete`, an unload with `keep_alive: 0`) | passes it with no claim. |
| is none of these | refuses it with 403: a call the door does not know could load a model unseen. |

- **A caller can name itself** with the header `X-Allotment-Holder: NAME`. The claim's holder
  is then `door:NAME/MODEL`. The name is a label. The owner of every door claim is `local:door`, so
  one `owners` rule sets the share and the highest band of all callers that do not claim.
- **With no ledger the door is closed.** While the coppice server is down, every model call
  gets 503. The hooks of section 6 fail open for `lead`; the door does not, because its whole
  job is that nothing loads unseen.
- **`daisugi allotment status` shows the door's claims** like any other. A model on the card
  that no lease accounts for is still listed under `unleased`: that is a caller that went
  around the door.
- **From a systemd socket unit** the door takes its socket from systemd when `--listen` is
  left out.

What the door does not do:

- It does not see a job that uses the card with no model server. That job claims with
  `daisugi allotment run`. One that did not is named by the card watch, below.
- It passes a call beside any live lease for the same model, whoever holds the lease. If that
  lease ends while the call still streams, the stream runs on for a moment with no lease.
- The size of a claim is the largest size the model was seen to take on the card. The door
  reads what is loaded every 30 s, so a model's measured size includes the contexts its
  callers used. A model that spilled to the CPU counts its whole size, so it claims the whole
  card. A model never seen loaded claims its file's size and a quarter more (three readings
  on the reference box: 1.03 to 1.22 times the file). A call with a larger context than any
  seen before can still take more than its claim, once.
- It does not hide the model server's new port. Any process of the same user can call that
  port on purpose. To make that impossible the kernel must refuse it; a rule for that is in
  the install notes of the reference box and is not tested.
- Built and tested against a stand-in model server and a stand-in ledger. It has not run in
  front of a real model server yet.

### The card watch: a card job that forgot to claim

Every 15 s the arbiter asks the card which processes hold memory on it (`nvidia-smi`). A
process that no lease covers gets one line on the floor, once, and stays in the notes of
`daisugi allotment status` while it runs:

```
A process on the graphics card holds no lease: python (pid 4242, 4100 MB) in pane Alder (w1:p7).
A card job claims with: daisugi allotment run -- COMMAND
```

- A process in a pane is covered by a lease of that pane. The pane is the pane scope of the
  process, or of the nearest process it descends from, so a job in a scope of its own
  counts for the pane that started it. Panes need `[memory] pane_scope = "on"` for this; with
  scopes off every process counts as outside every pane. No process's environment is read.
- A process outside every pane is covered by any lease whose owner is no pane.
- The model server's own processes are never named: what it loads is judged by model, by
  the door and by the `unleased` list.
- The watch names. It ends nothing.
- On a machine with no `nvidia-smi` it reads nothing.
- Tested on a stand-in card. The reader of the real card has a test that runs only when
  asked (`COPPICE_REAL_CARD_TEST=1`); on its one run the card held no process, so only the
  read itself was shown to work.

## 11. What each model used, and where the limit was hit

```bash
daisugi allotment tokens
```

It prints, for each model used in the last 7 days, what it used in the last 1 hour, 5 hours,
24 hours and 7 days: output tokens, cache writes, cache reads and replies. Then each limit hit
("You've reached your ... limit"), with what that limit's models had used in the 5 hours, 24
hours and 7 days before it. It reads the Claude Code transcripts under `~/.claude/projects`
(`--dir` for another folder), keeps the token counts of each reply, and never reads out any
text.

This is the meter of [ADR-0033](../adr/0033-allotment-token-limit.md), proposed. The card that
paces work against the limit is not built: first the hits must show the limit's window and
size. A model used outside Claude Code is not counted.


## 12. The call record: every model call a door passes

Each door writes one JSON line for each model call it passes
([ADR-0036](../adr/0036-call-record-and-improver.md), point 1). The improver reads this
record: `daisugi improve calls` ([improve.md](improve.md)) tries a repeated step on a smaller
model.

- **Where:** `DATA_HOME/calls/YYYY-MM.jsonl`, by the month of the call in UTC. The folder is
  0700 and each file 0600. It is never in a repo and never printed.
- **Each line holds:** `time`, `door` (`local` or the record door's name), `caller` (the
  `X-Allotment-Holder` name, or `door`), `peer` (the calling process's command name, when the
  door finds it), `route`, `model`, `template`, `request` (the body as sent), `output` (the
  answer's text, a stream joined), `tool_calls`, `stop`, `seconds`, `tokens_in` and
  `tokens_out` (when the model server reports them), `cache_read_tokens` and
  `cache_write_tokens` (the prompt cache, on the Anthropic Messages wire, where `tokens_in`
  leaves both out), `status`, `error` (the first 4 KiB of an answer of status 400 or above, or
  the error event of a stream that began with 200) and `truncated`. A call an applied
  improver rule sent on also holds `applied` (the rule's group) and `asked_model`, and `model`
  is the model that answered; a shadow of a rule holds `shadow` and, on the line that turned
  the rule off, `demoted`; a call that fell back to the original model holds `fallback`
  ([improve.md, section 6](improve.md#6-apply-list-revert)).
- **Never a key.** No header is recorded, and the query is left out. Every header value whose
  name speaks of a key, a token, a secret, auth or a cookie, and every query value, is also cut
  from the line, so an error answer that echoes a key does not leak it. A test sends a fake key
  in the Authorization header, an api-key header and the query, has the upstream echo it in a
  401, and checks that the record does not hold it. Another sends a fake key in `x-api-key`
  and a fake OAuth token as `Authorization: Bearer`, with `anthropic-version` and
  `anthropic-beta`, checks that the upstream gets each header unchanged, and that the record
  holds neither key.
- **The template** is the prompt with its data masked: the system text and the user text, in
  which a double-quoted run on one line becomes `"S"`, a UUID or a hex id (6 or more hex digits
  with a digit and a letter) becomes `H`, and a number becomes `0`. Its hash is the first 16
  hex digits of the SHA-256 of the two, joined by a NUL. The model is not part of it. A test
  shows that a renumbered input, with new ids, dates and quoted text, keeps its hash, and that
  a changed instruction does not. On the Messages wire the `system` may be a string or text
  blocks; Claude Code's attribution block (a first system block that starts
  `x-anthropic-billing-header:`, with a fingerprint that changes with each conversation) and
  `tool_result` parts are left out. A test shows the same template on the Messages wire, with
  the system as blocks, as on the chat wire.
- **A large body** is cut at 256 KiB, for the request and for the output each, and the cut is
  marked (`…[truncated: N of M bytes]`, and the field is named in `truncated`). 256 KiB is
  about 64,000 tokens of text, more than the context of the local models in use. What passes it
  is in practice a picture as base64.
- **The record never holds a call back.** The answer streams to the caller as it comes (a test
  checks that the first chunk arrives before the model server writes the last). The line is
  written from a queue after the call. A full queue or a failed write (a full disk) drops the
  line and counts it; `GET /allotment/door` on the door answers
  `{"recorded":N,"dropped":N,"last_error":"..."}`, and the door logs the first drop and every
  hundredth.
- **The calling process on TCP:** a TCP socket carries no peer credentials, so the door reads
  `/proc/net/tcp` for the caller's socket and then looks for the process that holds it. That
  works for a caller of the same user in the same network namespace, and is tested. A door in
  a network namespace of its own, or a caller of another user, gives no `peer`.
- **Not recorded:** a call the door refuses (no lease, an unknown route), an unload
  (`keep_alive: 0`), token counting (`/v1/messages/count_tokens`, which asks the model
  nothing) and every call that loads no model.

### A record door for a paid upstream

A record door is the same door with no card claim. It stands in front of an OpenAI- or
Anthropic-compatible upstream, such as a Bifrost-style gateway or `https://api.anthropic.com`,
on a port of its own on this machine. It passes every header of the caller to the upstream
untouched (`Authorization`, `x-api-key`, `anthropic-version`, `anthropic-beta` and the rest)
and records the call like the local door. The owner names it in `config.yaml`:

```yaml
allotment:
  record_doors:
    bifrost:
      upstream: https://bifrost.example.com/openai   # https, or http on this machine only
      listen: 127.0.0.1:11440                        # this machine only
```

```bash
daisugi allotment door --record bifrost
```

The caller then uses `http://127.0.0.1:11440` as its base URL, with its own key. A name is
lower-case letters, digits, dashes and underscores. The door passes the same routes as the
local door (`/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/responses`, the
Anthropic `/v1/messages` and `/v1/messages/count_tokens`, and Ollama's `/api/*` model calls),
any `GET` and any `HEAD`; it refuses the rest with 403. A stream passes event by event (a test
checks that the first Messages event arrives before the upstream writes the last).

### Claude Code and sprig through a record door

Claude Code sends its model calls to `ANTHROPIC_BASE_URL` when it is set: `POST
/v1/messages?beta=true`, optionally `/v1/messages/count_tokens`, a `HEAD /api/hello` warm-up
and, with model discovery on, `GET /v1/models`
([Claude Code gateway compatibility guide](https://code.claude.com/docs/en/llm-gateway-protocol)).
The door passes all four.

**What works, by Claude Code's docs (not yet tried on the box):**

- **API-key calls:** yes. `ANTHROPIC_API_KEY` goes in `x-api-key`, `ANTHROPIC_AUTH_TOKEN` in
  `Authorization: Bearer`; the door passes both
  ([Connect Claude Code to an LLM gateway](https://code.claude.com/docs/en/llm-gateway-connect)).
- **Subscription (claude.ai login) calls:** yes. With `ANTHROPIC_BASE_URL` set and no gateway
  credential, "requests still route through the gateway, but a saved claude.ai login remains
  the active credential"; the gateway must forward `Authorization` and the OAuth capability in
  `anthropic-beta`, or the calls fail with 401
  ([Other LLM gateways](https://code.claude.com/docs/en/llm-gateway#subscriptions-and-gateways)).
  The door forwards both unchanged. Remote Control is off while the base URL is not an
  Anthropic host.
- **`claude -p` and the interactive CLI:** the docs name one CLI that reads the environment
  and the settings files, with no split between the two. The one difference they name:
  an `ANTHROPIC_API_KEY` needs a one-time approval in an interactive session.
- **Not through the door:** the fast-mode check and the WebFetch domain check call
  `api.anthropic.com` directly, and so does background traffic (version checks, telemetry).
  They carry no prompt of the session.

The owner's opt-in step, one test command first:

```yaml
allotment:
  record_doors:
    anthropic:
      upstream: https://api.anthropic.com
      listen: 127.0.0.1:11441
```

```bash
daisugi allotment door --record anthropic &
ANTHROPIC_BASE_URL=http://127.0.0.1:11441 claude -p "Say hi."
daisugi calls --since 1h        # one line with door anthropic, route /v1/messages
```

Only after that, put `ANTHROPIC_BASE_URL` in the `env` block of the settings that the panes
read, and run the door as a user service so it is up before the panes. If Claude Code already
points at the daisugi router, give the router the door as its upstream instead
(`--upstream http://127.0.0.1:11441`); not tried.

**The risk:** the door is on the path of every model call. If it is down, Claude Code gets
"Connection refused" and retries with backoff, then fails; no call goes around it. To fall
back, unset `ANTHROPIC_BASE_URL` (or remove it from the settings `env` block) and start a new
session: the calls go to `api.anthropic.com` again, unrecorded. A door that cannot write the
record still passes every call (see above), so a full disk costs records, not calls.

**sprig's anthropic wire** takes its base URL from `--base-url` or `ANTHROPIC_BASE_URL`, which
a profile sets. Pointed at the record door, its turn is recorded; a test runs sprig's own
`APIModel` through a record door to a fake upstream and reads the line back, without the
key.

### Read it

```bash
daisugi calls                    # the last 7 days
daisugi calls --since 24h --json
```

```
calls since 2026-11-15T09:00:00Z: 212, 3 failed
CALLS  FAILED  SECONDS  CALLER  MODEL       TEMPLATE
  180       2  15120.4  pando   gemma3:12b  3f9a0c1d2e4b5a69
   32       1     96.0  door    qwen3:8b    7c21e0aa94b3d118
```

It prints counts, failures (status 400 and above, or no answer) and seconds by caller, model
and template hash, and never the text of a prompt or an answer. `--json` prints the same as
`{"since", "calls", "failed", "unreadable", "groups": [...]}`. It only reads; the warden
passes it.

### How long it is kept

`allotment.calls.keep_months` (default 3) is how many months stay in place, this month
included. Three months see a monthly job three times, the fewest the improver can judge a
template on, and keep chat text no longer than that. Each night the auto tend
(`daisugi hook auto-tend`) moves the older month files to `calls/aside-YYYY-MM-DD/`. Nothing is
deleted; the aside folders are the owner's to remove.

### Who bypasses the doors today

These calls are **not recorded**:

- **Claude Code (`claude -p` and every pane).** It calls Anthropic directly until the owner
  points `ANTHROPIC_BASE_URL` at a record door (see "Claude Code and sprig through a record
  door" above). The door passes the Messages route; the step is the owner's and is not taken.
- **A local llama-server on 8091, called directly by the Pando drain.** The local door
  cannot stand in front of it: the server's serving lease (ADR-0037) names no model, so the
  door would claim the card for each call at band `lead` and preempt the server's own
  `scavenger` lease. A record door can: it claims nothing. The change, for the owner to make,
  is to start llama-server on another port (say `--port 8092`) under the same
  `allotment run --serve http://127.0.0.1:8091 ...`, so callers of 8091 still skip their claim,
  and to run a record door with `upstream: http://127.0.0.1:8092` and
  `listen: 127.0.0.1:8091`. The drain's profile must use an OpenAI wire: llama-server's own
  `/completion` route is not in the door's table and would get 403. Not tried on the box.
- **Anything that falls back to Ollama's default port 11434.** The Go `ollama/` model with no
  base URL (`internal/llm/http.go`), the switchyard's default local upstream
  (`internal/switchyard/switchyard.go`), and the Python `llm_client` and `model_host` defaults
  all name 11434. The door is on 11435. If a model server answers on 11434, those calls go
  around every door.
- **Hermes.** Its model calls are not traced from this repo. Calls it sends to 11435 are
  recorded (as `door`, or its `X-Allotment-Holder` name); calls it makes with a paid key go
  around every door until its base URL is a record door.
- **The daisugi router's upstreams** (`daisugi router serve`), when they are not a door.
