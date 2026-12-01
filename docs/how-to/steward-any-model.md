# Run the steward and its workers on any model

The steward is a pane, like any agent on the floor. It runs the harness you
pick, on the model that harness uses. Its workers run on any agent profile
you list: the Anthropic API, an OpenAI-style server on this machine or on
another, or Claude Code. This page shows both.

## 1. Pick the steward's harness

The steward is the harness named by the `harness` field of the
`floor.steward` request, or else the `default` harness in `coppice.toml`.
The first thing you say to the floor starts it.

```toml
default = "pi"

[harness.pi]
command = "pi"
args = []
```

The model is the harness's own setting: coppice starts the command you
wrote and gives it the steward's page. A harness that can take an MCP server
gets the steward's tools mounted; for any other, mount them by hand. See
[bring your own steward](bring-your-own-steward.md).

## 2. List the places for workers once

Profiles live in `config.yaml` (see [agent profiles](agent-profiles.md)). A
profile is a wire, an optional base URL, an optional model and, if the
server needs a key, the name of the variable that holds it:

```yaml
agent_profiles:
  cloud:                       # the Anthropic API
    wire: anthropic
    model: your-model-id
    key_env: ANTHROPIC_KEY_FOR_AGENTS
  desk:                        # an OpenAI-style server on a machine of your tailnet
    wire: openai
    base_url: http://desk.tail1234.ts.net:11434/v1
    model: llama3.3:70b
```

The key stays in your shell. coppice asks daisugi for the resolved table
when a worker starts, hands it to `daisugi tree run` on a pipe, and drops it
when the worker ends. It is never in an argument, a file or a note.

## 3. Send a worker there

The steward's `spawn` tool takes a `profile` and a `model`:

```
spawn(project: "payments", brief: "tidy the tests", profile: "desk")
```

An empty profile is Claude Code. `model` overrides the profile's own model.
The model never changes on its own: a worker whose server does not answer
ends with one line in its report, and the steward decides what to do next.

## 4. Mixed machines

One steward can send work to a model on this machine and another on the
tailnet. Nothing in coppice assumes a host: the base URL is the only
address.

## 5. What you see when it goes wrong

- A profile that is not in your table, or a server that does not answer: the
  worker's report says so in one line. coppice never retries by itself.
- A worker that runs past its cap (`[steward] worker_max_run_s`, 30 minutes
  by default) is stopped, and its report says that long work is a lead:
  spawn it with `long_running: true`.
