# Run a repeated job as a graph of steps

A job is work you do again and again: a nightly brief, a weekly report. `daisugi job` runs it
as a graph of steps. Each step is a script, one model call, or a question to a person. The
steps pass data as files in the job's own folder, and every run is recorded.

**Status.** Built in the Python `daisugi` and in the Go binary, and tested with fake models and
temp folders; the two give the same answers on the shared cases. The Rust binary does not carry
`daisugi job`. One real job, a daily news brief, validates and dry-runs under it. No job has run
nightly on it yet.

## The job folder

```
my-job/
  job.yaml         the steps
  envelope.yaml    what the job's scripts may do
  scripts/  prompts/  schemas/
  data/<date>/     what each run made
  runs/            the record of each run
```

## The job file

```yaml
name: my-job
steps:
  - id: fetch
    kind: script
    run: scripts/fetch.py {date}
    network: true
    dry_run: skip
    inputs:
      - sources.yaml
    outputs:
      - data/{date}/raw.jsonl

  - id: choose
    kind: llm
    depends_on: [fetch]
    foreach: data/{date}/parts/*.jsonl
    prompt: prompts/choose.md
    schema: schemas/chosen.schema.json
    outputs:
      - data/{date}/chosen/{stem}.json

  - id: approve
    kind: human
    depends_on: [choose]
    question: Send tonight's brief?
    outputs:
      - data/{date}/approved.json
```

Every path is relative to the job folder and must stay inside it. `{date}` is the run's date.
Write a path that holds `{date}` on its own line, as above: inside `[...]` YAML reads the brace
as something else.

| Key | Kinds | Meaning |
|---|---|---|
| `id`, `kind` | all | The step's name (lower-case letters, digits, hyphens) and `script`, `llm` or `human`. |
| `depends_on` | all | Steps that must be done first. |
| `inputs`, `outputs` | all | Files, folders (end with `/`) or patterns. An `llm` or `human` step has exactly one output. |
| `foreach` | script, llm | A pattern. The step runs once per matching file that is not empty. `{stem}` is the file's name without its extension; in `run`, `{file}` is its path. |
| `days` | all | The weekdays the step runs on (`mon` to `sun`). On other days it counts as done. |
| `run` | script | A program in the job folder, plus arguments. It runs from the job folder and must be executable. |
| `dry_run` | script | `flag`: the program takes `--dry-run`. `skip`: a dry run does not run it. |
| `network` | script | `true` when the program uses the network. The step runs only when the envelope has `network: true`. |
| `on_fail` | script | `redo`: an llm step this step depends on, directly or not. `from` (optional): a JSON file this step writes. See below. Not on a `foreach` step. |
| `prompt`, `schema` | llm | The prompt file and the JSON Schema file the answer must match. |
| `model` | llm | The model for this step. Without it, the run's profiles, else the `model` in `config.yaml`. |
| `profiles` | llm | Agent profiles from `config.yaml`'s `agent_profiles`, tried in order. Not with `model`. See below. |
| `captured` | llm | `true` when the inputs come from captured sessions. Only a local model may read them. |
| `tools` | llm | `search` gives the step a web search. On the claude-code backend the call is `claude -p` with its web search tool allowed. On the HTTP backend no search API is set up, so the step fails and says so. |
| `question` | human | What the person is asked. |
| `why`, `note` | all | For the reader. |

Beside `name` and `steps`, the file may have `description` and `given`: a list of files the
caller puts in place before a run, which no step has to make.

A key outside this list is a problem. The runner does only what it reads.

The schema may use `type`, `enum`, `const`, `properties`, `required`, `additionalProperties`,
`items`, `minItems`, `maxItems`, `minLength`, `maxLength`, `minimum`, `maximum` and `pattern`
(RE2). Any other keyword is a problem, so no answer passes a rule that nothing checked.

## The envelope

`envelope.yaml` is an ordinary envelope. Name each script in `shell_allowlist` by the path the
job file gives it:

```yaml
generated_by: hand
task: make the nightly brief
permissions:
  shell: true
  shell_allowlist:
    - scripts/fetch.py
  network: true
  max_execution_time_s: 600
```

A script the envelope names runs without a question. A script it does not name stops the run
before any step runs. `max_execution_time_s` is each script's time limit.

The verifier reads the command, not the script. What the script does inside is yours to read,
and `network: true` on a step is the job's own statement. To hold a job to its folder, run it
under [the fence](fence.md).

## The commands

```bash
daisugi job validate my-job
daisugi job run my-job                          # today's date
daisugi job run my-job --date 2026-11-16
daisugi job run my-job --date 2026-11-16-trial --dry-run
daisugi job run my-job --from check             # skip the steps before `check`
daisugi job run my-job --profile cc --fallback-profiles ag,box
daisugi job answer my-job 0003 --step approve --yes
daisugi job answer my-job 0003 --step approve --file answer.json
daisugi job runs my-job
```

- **validate** checks the file's shape, the graph (no cycle), that each input is made by an
  earlier step or is in the folder, that scripts, prompts and schemas exist, and that the
  envelope allows each script. Exit 0 with no problem, 1 with any.
- **run** takes the steps in graph order. A failed step blocks only the steps that depend on
  it. Exit 0 when the run succeeded or waits for an answer, 1 when a step failed, 2 when the
  job has a problem or the envelope refused a step.
- **A script step** is verified against the envelope and run under the supervisor. Its output
  goes to `runs/<run>/logs/<step>.log`. It fails when it exits non-zero or does not write an
  output it names.
- **An llm step** is one model call: the prompt file, then each input file under a line with
  its path. The answer must be JSON that matches the schema. An answer that does not match is
  kept in `runs/<run>/logs/<step>.answer.log` and asked again once, with the reason; a second
  bad answer fails the step and is not written.
- **A human step** leaves the run `waiting`, with the question in `runs/<run>/waiting.json`.
  `job answer` writes the answer to the step's output and goes on with the same run.
- **A dry run** makes no model call. An llm step's output is taken from a stand-in: a file
  already at the output's place. Give a dry run its own date, such as `2026-11-16-trial`, so
  its files stay apart.
- **runs** lists the runs with numbers only: steps done, failed and waiting, and the time.

## Profiles and fallback

An llm step can run on the agent profiles in `config.yaml`, the same table `sprig` and
`pando tend` use:

```yaml
agent_profiles:
  cc:  {wire: claude-code, model: sonnet}
  ag:  {wire: agy, model: gemini-3-flash}
  box: {wire: openai, model: qwen3-8b, base_url: http://127.0.0.1:8080/v1}
```

A step names its own list (`profiles: [cc, ag]`). Or the run names a list, with
`--profile cc --fallback-profiles ag,box`, for every step that names neither `model` nor
`profiles`. A run that waits for an answer keeps its profiles, so `job answer` goes on with
the same list.

The profiles are tried in order:

- A call that fails (an error, a time-out, a CLI that exits non-zero) moves on to the next
  profile. That profile is asked the plain prompt.
- An answer that does not match the schema does not move on. It is asked again once on the
  same profile, as above.
- A profile is passed over, with the reason, when:
  - config.yaml has no such profile, or its `key_env` is not set;
  - its wire cannot run a job step (`opencode`);
  - the step's inputs are `captured` and the profile is not a local model (a CLI wire never
    is);
  - the step asks for `search` and the wire is not claude-code.

The wires:

- **claude-code:** `claude -p --model=<model>` (haiku when the profile names none).
- **agy:** Antigravity CLI over its stream-json wire, in a private empty folder, with every
  action of its own tools denied. Only stream events known to carry no action pass; any tool
  event, tool block or unknown event fails the call. agy is switched off for now: agy offers
  its model tools that act outward, and no recorded turn proves that it denies them. A step on
  an agy profile fails with that reason and falls back to the next profile.
- **anthropic, openai:** one HTTP call to the profile's base URL with its key.

The step's entry in `run.json` records three things:
- `profile`: the profile that answered;
- `model`: its model;
- `tries`: each profile and what it came to (`ok`, `invalid`, `failed: <error>`,
  `skipped: <reason>`).

A failed call's text goes to `runs/<run>/logs/<step>.log`. The trace in the journal holds
none of this.

## A check that sends a step back

A script step with `on_fail` gets one second chance per run:

```yaml
  - id: check
    kind: script
    depends_on: [choose]
    run: scripts/check.py {date}
    outputs: [data/{date}/check.json]
    on_fail:
      redo: choose
      from: data/{date}/check.json
```

When the script exits non-zero, the runner reads `redo` in the `from` file: an object from an
item's stem to a list of reasons, such as `{"economics": ["numbers not in the fetched title or
summary: 0.4"]}`. It asks `choose` again for those items only, with the prompt it would build
and then the reasons and a request to answer again. With no `from`, or no `redo` in it, every
item is asked again, with no reasons. A stem that is not an item of the step is passed over. The
one retry for an answer that breaks the schema still holds inside each call. Then the script
runs once more, and its exit decides the step.

There is no redo when the script was refused, not approved, or failed without a non-zero exit,
and none in a dry run. The script's entry gets `redone` (the step and the stems) and
`redo_items` (each item's status and hashes). The trace carries those; the reasons stay in the
job folder.

## The record

Each run has a folder, `runs/<number>/`, with `run.json`: per step its kind, status, a hash of
its inputs and of its output, the exit code or the validation result, and the time it took.
The inputs and the output of each llm step are kept by hash in `runs/blobs/`.

The journal gets one trace per run, with the job's name, the same step entries and the origin
(`fenced: false` and the job's name, or a fenced caller's own origin). The trace holds hashes
and statuses. It holds no prompt, no input and no answer.
