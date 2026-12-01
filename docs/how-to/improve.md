# Try a repeated model step on a smaller model or verified script

`daisugi improve calls` tends the call record that the allotment doors write
([allotment.md, section 12](allotment.md#12-the-call-record-every-model-call-a-door-passes)).
For a step that repeats, it can try either the next smaller model on the ladder
(point 2(b)) or a verified pure-stdlib Python script (points 2(a) and 2(c)) of
[ADR-0036](../adr/0036-call-record-and-improver.md). It is built and tested with fake
records and fake model servers. `daisugi improve calls` proposes and never applies;
the owner applies a proposal with `daisugi improve apply` (section 6).

## 1. Name the ladder and script profiles

The owner names the ladder in `config.yaml`. Each rung is an agent profile
([agent-profiles.md](agent-profiles.md)), the largest model first:

```yaml
improve:
  ladder: [big-profile, middle-profile, small-profile]
  min_calls: 20            # optional; the default is 20
  builder: big-profile     # optional; defaults to the top ladder rung
  extractor: small-profile # optional; defaults to the bottom ladder rung
```

- **The default is no ladder.** With none, `--kind model` lists the steps that repeat and tries
  nothing.
- **A smaller-model rung needs the `openai` wire and a `model`.** A rung with another wire, no
  model, or a missing profile is listed with the reason and never called.
- **Script synthesis is provider-agnostic.** `improve.builder` and `improve.extractor` accept
  any HTTP-wire agent profile (`openai` or `anthropic`) and call it through openDaisugi's
  client interface.
- **A step is matched to a rung by its model.** A group whose recorded model is a rung's
  `model` is tried on the rung below. With `--kind all`, a group on the lowest rung is tried
  as a local script instead.

## 2. Run it

```bash
daisugi improve calls                        # the last 7 days; smaller models, writes nothing
daisugi improve calls --kind script          # synthesize and verify local Python scripts (2(a)/2(c))
daisugi improve calls --kind all --propose   # smaller models along the ladder, scripts below it
daisugi improve calls --no-replay            # list the candidates and their rungs; call no model
daisugi improve calls --since 30d --json
daisugi improve calls --propose              # writes the proposals that passed, with self_improve on
```

| Option | What it does |
|---|---|
| `--since DURATION` | the window: `90m`, `24h`, `7d` (default `7d`) |
| `--min-calls N` | the candidate bar (default `improve.min_calls`, else 20) |
| `--max-groups N` | replay or synthesize at most N groups (default 5) |
| `--kind KIND` | `model` (default, 2(b)), `script` (2(a) and 2(c)), or `all` |
| `--builder PROFILE` | agent profile for script synthesis (default `improve.builder` or top rung) |
| `--extractor PROFILE` | small agent profile for fallback parameter extraction (default `improve.extractor` or bottom rung) |
| `--no-replay` | list the candidates and their rungs; call no model |
| `--propose` | write a proposal for each group that passed (only with `self_improve: true`) |
| `--json` | print the report as JSON |

The output has counts, hashes and scores only. It never shows the text of a prompt or an answer.

## 3. What it does

1. **Groups.** It reads `DATA_HOME/calls/*.jsonl` for the window and groups the calls by
   caller, template hash and model. **A candidate is a group with at least `min_calls`
   calls** (default 20). Twenty is enough for 10 calls to replay and 10 more to hold out. A
   step that repeats less than that in a week saves less than its own check costs (twenty
   replays). The improver's own replays (caller `improver`) are never a candidate.
2. **The sample.** It replays the group's 10 newest stored calls that answered in full
   (status 2xx, nothing cut, a JSON request). Each call is sent as stored, with only `model`
   changed to the rung's model, on the same route.
3. **The held-out variants.** It takes the next 10 older calls and changes their data the
   way the template hash masks it. In the user text, each number gets new digits. Each hex id
   and UUID gets new hex characters (a digit stays a digit and a letter stays a letter). Each
   double-quoted run gets new letters and digits. A token that every call of the group holds
   ("in 3 lines") is part of the prompt and stays. The system text never changes. A variant
   whose template hash is not the stored call's is dropped.

   **The expected answer is the group's own model's answer to the variant**, as CPU-ARC
   labels its variants. The improver sends each variant, model unchanged, to the profile that
   names the group's model: the ladder rung first, else the first openai-wire profile by name.
   Swapping the tokens in the stored answer would be a guess. It is wrong for a step that
   computes: "Pack 14 parts into boxes of 6" is 3 boxes, and its variant "Pack 81 parts" is
   14 boxes, not 3. It also passes a script that copies a number by chance.
   - A variant the model gives no answer to is counted in `variants_unlabelled` and left out.
   - With no profile that names the group's model, no variant can be labelled and the group
     cannot pass. A script group then skips before the builder is called.
   - The labels cost the group's model up to 10 calls. A group that fails its stored calls
     costs none: it is not labelled.
4. **The step's own check.**
   - **Structured** (a tool call, or a text that is JSON): the replay must give the same
     value. That means the same tool names and arguments and the same fields. Each leaf is an
     item, so precision and recall show how close a miss was.
   - **Prose:** the items are the ids, dates and numbers the stored answer names, read as
     the Pando trial reads them. A replay passes when it keeps at least 90% of them, at least
     80% of its own are the stored answer's, and its length is between half and twice the
     stored answer's. This check is weaker than the structured one: a summary can keep every
     id and still say something else.
5. **The bar.** A structured step must pass every stored call and every variant. A wrong field
   is a wrong answer for the caller, and today's exact promotion asks the same. A prose step
   must pass at least 90% of each set: CPU-ARC passes 91–98% of its variants. A group also
   needs at least 5 variants. With fewer, it is not shown to work on new data.
6. **The cost.** For each group, it reports the mean seconds of the stored calls and of the
   replays, and the seconds the window would have saved. It also reports the same for tokens
   in and out, where both sides report them.

## 4. What is written, and what is not

- **Without `--propose`,** or with `self_improve` off, nothing is written. The analysis is a
  read, and the warden passes it.
- **With `--propose` and `self_improve: true`,** each group that passed gets
  `DATA_HOME/improve/proposals/<group id>.json` (mode 0600). The file holds the group, the rung,
  the scores and the costs, and `"applied": false`. A newer run replaces it. The warden marks
  `--propose` as a write, like daisugi's other writes to the data home.
- **Nothing is applied here.** `daisugi improve apply` applies a proposal, at the door
  (section 6). The improver never applies one itself.

## 5. Where the replays go

The replays go to the rung's `base_url` with the header `X-Allotment-Holder: improver`, so a
door records them apart. When the rung is this machine's model server, each replay takes a
`scavenger` lease, as Pando's night does. A replay never takes the card from a lead. One
replay may take up to 5 minutes.

## 6. Apply, list, revert

```bash
daisugi improve list                 # each proposal and rule: proposed, applied, demoted, reverted
daisugi improve list --json
daisugi improve apply GROUP          # only with self_improve: true
daisugi improve revert GROUP
```

- **apply** checks that the proposal passed and that its profile still names the model it was
  verified on. Then it writes a rule to `DATA_HOME/improve/applied.json` (mode 0600) and marks
  the proposal `"applied": true`. With `self_improve` off it refuses and names the setting.
  The rule holds the group, the profile, its model and base URL, never a key.
- **revert** takes the rule out and marks the proposal `"reverted"`. It works with
  `self_improve` on or off: turning a rule off is always safe.
- **list** shows each rule's shadows: how many passed, the misses in the window, and how many
  the check allows.
- The warden marks `apply` and `revert` as writes, like daisugi's other writes to the data
  home, so a host that can ask, asks. `list` is a read.

### What the door does with a rule

Every allotment door (the local door and each record door) reads `applied.json`. It reads it
again when the file or `config.yaml` changes, at the next call, with no restart. **While
`self_improve` is off, no door follows any rule.**

A call whose caller, template hash and model match a rule that is on goes to the rule's model:

- **On the door's own server** (the profile's base URL is the door's upstream, or the door
  itself): only `model` in the body changes. Every header goes as it came. The local door
  claims the card for the rule's model.
- **On another server:** the call goes to the profile's base URL on the same route. The
  caller's keys were meant for the door's upstream, so every header that could hold a key is
  left out, and the profile's key (from its `key_env`, in the door's environment) goes as a
  bearer token. A profile with a key and an `http` base URL that is not this machine is
  refused at apply, and a door never sends a key there.
  The local door claims nothing for that call. When that server is another door, that door
  claims and records it, and applies no rule to it (header `X-Allotment-Applied`).

Streaming is unchanged: the caller gets each piece as the server sends it.

**A fallback keeps a working caller working.** When the small model cannot be reached, gives
no first byte within 5 minutes, or answers with a status of 500 or above, the door sends the
call once to the original model on its own path: the caller's own body and headers to the
door's upstream, and on the local door a claim for the original model (after it gives back the
small model's lease). The caller gets that answer. The record line holds `"fallback": reason`
and `model` is the original model. Each fallback counts as a miss in the rule's window, so a
small model that keeps failing is demoted. A 4xx goes back to the caller as it came: it is the
request's fault, not the model's. **Once the small model's answer has started to reach the
caller, there is no fallback:** an error in the middle of a stream stands. The record line
holds `"applied": GROUP`, `model` (the model that answered) and `asked_model` (the model the
caller asked for). No key is recorded on either path. `daisugi improve calls` leaves applied
calls out of its groups.

### Shadows and demotion

The door sends **the first applied call of a rule, and every 20th after it**, to the original
model as well (ADR-0036, point 4). The shadow runs in the background and never delays the
caller. It is the caller's own request, sent to the door's own upstream with the caller's
headers, named as the holder `improver`. On the local door it waits for a `scavenger` claim on
the original model, unless a live lease runs it already: a shadow never takes the card from a
lead. One shadow of a rule runs at a time, for at most 10 minutes.

Why one in twenty: it adds a twentieth of the original model's load, as background work. With a
window of ten shadows, a drift shows within about 200 calls.

The two answers are held against each other by the proposal's own check (section 3, point 4):
structured exact, or prose ids, dates and numbers kept plus length. A small model that answered
with an error is a miss. An original model that did not answer gives no verdict, and the next
applied call is shadowed instead.

**Demotion:** the rule keeps its last 10 checks, each a shadow's verdict or a fallback (a
miss). When their misses pass what the bar allows,
the rule is demoted: it stays in `applied.json` with `"state": "demoted"` and the reason, and
the door sends the group to the original model again from the next call. A structured rule
allows no miss. A prose rule (bar 90%) allows one miss in ten. The shadow's record line has
caller `improver`, `"applied": GROUP`, `"shadow": "pass"` or `"miss"`, and `"demoted"` on the
line that demoted the rule. The improver never counts a shadow as a candidate. `daisugi improve
list` shows the demotion. To try again, run `daisugi improve calls --propose` and apply the new
proposal.

## 7. Local script rules (ADR-0036 2(a) and 2(c))

With `--kind script` (or `--kind all` on the lowest ladder rung), the improver synthesizes
a local Python script instead of calling a smaller model:

1. **Determinism check.** If two stored calls in the group have the same prompt text and
   different answers, the group is skipped.
2. **Synthesis.** The configured builder profile receives up to 5 stored sample pairs (never
   the held-out calls) and emits a pure-stdlib Python `solve(params)` function plus optional
   typed parameter specifications (regex or JSONPath patterns, types, and numeric bounds).
   A script with named parameters gets form `parameterized-script` (2(a)) and an irreversible
   sparse lexical embedding lookup key over the masked template. A script that reads the user
   text directly with no parameters gets form `plain-script` (2(c)).
3. **Static purity and sandbox.** Both a Go check and a Python AST check reject any module
   outside the pure-stdlib allowlist, any private or dunder attribute access, and any call to
   `open`, `eval`, `exec`, `compile`, or `__import__`. Verification runs inside bubblewrap
   (`--unshare-all --unshare-user --unshare-net --disable-userns --cap-drop ALL --ro-bind /usr
   /usr --tmpfs /tmp`) wrapping `python3 -I -S -E` with an empty environment and hard wall, CPU, memory,
   file-size (0 bytes), and output caps. If `bwrap` is missing, execution fails closed.
4. **Verification bar.** A script proposal must pass **100%** of the 10 stored calls and
   **100%** of the held-out mutated variants (at least 5 variants), each labelled by the
   group's own model (section 3, step 3). With `--propose` and
   `self_improve: true`, the verified source is written to
   `DATA_HOME/improve/scripts/<group>.py` (mode 0600) and referenced by SHA-256 in the
   proposal JSON.
5. **At the allotment door.** After `daisugi improve apply GROUP`, the door re-verifies the
   script's SHA-256 and purity before every run and executes it locally on CPU with zero GPU
   lease and zero token cost. It synthesizes the wire response (JSON, SSE, or NDJSON) for
   `/v1/chat/completions`, `/v1/completions`, `/v1/responses`, `/v1/messages`, `/api/chat`,
   and `/api/generate`.
   - For `parameterized-script` rules, a request whose lookup similarity is below threshold
     passes through to the original model without counting a rule miss.
   - For a matched call, parameters are extracted by regex or JSONPath first (zero tokens),
     falling back to the configured small extractor profile if needed, then checked against
     JSON Schema Draft-07 bounds.
   - Any matched-call failure (extraction, schema, sandbox, timeout, or digest mismatch)
     falls back once to the original model (claiming a GPU lease on the local door if needed)
     and counts as a miss.
   - The first applied call and every 20th after it shadow the original model in the
     background. Because script rules have a 100% bar, any shadow miss or fallback demotes
     the rule.

## Known limits

- **An error in the middle of a stream** from a smaller model stands: the caller has part of
  the answer already, so there is no fallback.
- **No public benchmark run yet:** all verification so far ran against fake records and fake
  upstreams.
