# Add a GPU box to the floor

A second machine with a GPU can serve models for the whole floor. You do four
things on it, one profile on this box, and look at the Machines panel to see
it work. The panel only reads. It never starts, stops or edits anything on
any box.

## 1. Set up the box

Install Arch, Ubuntu, Fedora, or any Linux you like. Install Tailscale on it and join the
same tailnet as this box:

```sh
sudo tailscale up
```

Tailscale's console is where a machine is added and where the access rules
live. Coppice never changes either.

## 2. Run a model server on it

Run llama.cpp 1.x (v1.0.0 or later, below 2.0) or vLLM, and bind it to the
tailnet address only. An OpenAI-style server is the plainest choice:

```sh
llama-server -m ~/models/your-model.gguf --host "$(tailscale ip -4)" --port 8000
```

`--host 0.0.0.0` would also open the server on every other network the box
is on. Keep the Tailscale access rules tight. llama.cpp uses semantic
versions from v1.0.0 (build b12359), and a 2.0 marks a breaking change, so
move to it on purpose, not by habit.

## 3. Add a profile on this box

In `~/.opendaisugi/config.yaml`, give the server a name. The `base_url` host
is the box's MagicDNS name (the name in the Tailscale console) or its tailnet
address:

```yaml
agent_profiles:
  gpu:
    wire: openai
    base_url: http://gpu.tail1234.ts.net:8000/v1
    model: your-model
```

See [agent profiles](agent-profiles.md) for the fields, and
[run the steward on any model](steward-any-model.md) to put the steward there.

## 4. Look at Machines

Open the web floor and press Machines beside Settings (on a phone it rises as
a sheet). Each box on the tailnet has a row: an online dot, its name and
system, and under it each profile that points at it with the time a
connection takes, for example `gpu  gpu.tail1234.ts.net:8000  12 ms`. A box
that no profile points at says `No profile points here.`

A profile whose key variable is not set says `Key not set.`; export the
variable the profile names, then open Machines again.

If a profile says `No answer`, the box is up but the server is not: check
that the model server runs and listens on the tailnet address. If the box is
offline, its row says when it was last seen.

If Tailscale is not on this box or is not running, the panel says so in one
line, with the command to run.

The same facts are the `floor.machines` verb (see the coppice PROTOCOL, The
machines view). The check is one TCP connection to each profile's host and
port. It sends no request to the model server and never sends a key.

## 5. Qualify a model on the box

`daisugi tiers setup --endpoint http://box:11434/v1 --model gemma4` asks the
server once whether it is Ollama (`GET /api/tags`). On an Ollama host it sends
`reasoning_effort: none`, so a thinking model answers without thinking.
`--kind openai` sends the request as is. `--kind ollama` skips the question.

A probe that stops at the token limit is reported as `truncated`. The advice
is to turn thinking off at the server, or to raise its limit. Add `--wire` to
save the model as Tier-1. The saved `local_tier1.json` keeps `host_kind`, so
later Tier-1 calls send the same field.
