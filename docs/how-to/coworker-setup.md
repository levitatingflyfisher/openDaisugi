# Coworker setup

This guide sets up openDaisugi for a coworker on Linux. It works with any model provider: OpenAI, OpenRouter, Gemini OpenAI-compatible endpoints, local Ollama or llama-server or vLLM, Anthropic, `agy`, or `claude-code`.

## 1. Install the binaries

Choose one of two builds from a clone of the repository:

- **Core only (`daisugi` + `sprig`):** skips `libghostty-vt` and `coppice`. Use this when you only need the standalone `sprig` harness, Pando memory, the warden, and `daisugi fence`.
- **Full install (`daisugi` + `sprig` + `coppice`):** adds the `coppice` multiplexer for terminal and browser panes.

Preview the build plan without building anything:

```bash
INSTALL_DRY=1 scripts/install.sh --core-only
```

Run the build:

```bash
# Core only (skips libghostty-vt and coppice; --no-coppice is an alias)
scripts/install.sh --core-only

# Or full install (includes coppice)
scripts/install.sh
```

Both commands install binaries into `$XDG_BIN_HOME` or `~/.local/bin`. Make sure `~/.local/bin` is on your `PATH`.

Check which agent runtimes `daisugi install` sees on your machine (including `agy` and `sprig`):

```bash
daisugi install --dry-run
```

## 2. Configure a provider profile and default_profile

Every model backend uses a named entry in `agent_profiles` inside your openDaisugi `config.yaml` (under `$XDG_DATA_HOME/opendaisugi/config.yaml`, or `~/.opendaisugi/config.yaml` if that directory exists). Set `default_profile` so `daisugi pando tend` and child runs pick your profile by default.

Use the `sprig-coworker` recipe to write your profile, `default_profile`, private Pando store, and workspace warden envelope in one step. Omit `--yes` to preview first.

### OpenAI, OpenRouter, or Gemini (OpenAI-compatible HTTP)

```bash
# OpenAI
daisugi recipe apply sprig-coworker \
  --set profile=alice \
  --set wire=openai \
  --set base_url=https://api.openai.com/v1 \
  --set model=gpt-4.1-mini \
  --set key_env=OPENAI_API_KEY \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes

# OpenRouter
daisugi recipe apply sprig-coworker \
  --set profile=alice-or \
  --set wire=openai \
  --set base_url=https://openrouter.ai/api/v1 \
  --set model=openai/gpt-4.1-mini \
  --set key_env=OPENROUTER_API_KEY \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes

# Gemini OpenAI-compatible endpoint
daisugi recipe apply sprig-coworker \
  --set profile=alice-gemini \
  --set wire=openai \
  --set base_url=https://generativelanguage.googleapis.com/v1beta/openai \
  --set model=gemini-2.5-flash \
  --set key_env=GEMINI_API_KEY \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes
```

### Local llama-server, Ollama, or vLLM (no API key)

```bash
daisugi recipe apply sprig-coworker \
  --set profile=local \
  --set wire=openai \
  --set base_url=http://127.0.0.1:11434/v1 \
  --set model=qwen2.5-coder:14b \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes
```

### Anthropic API

```bash
daisugi recipe apply sprig-coworker \
  --set profile=alice-anthropic \
  --set wire=anthropic \
  --set model=claude-sonnet-4-5 \
  --set key_env=ANTHROPIC_API_KEY \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes
```

### Antigravity CLI (`agy`)

sprig's agy wire is switched off for now: agy offers its model tools that act outward, and no
recorded turn proves that it denies them. The profile below is accepted, but a run on it stops
and says so. Use another wire until then.

```bash
daisugi recipe apply sprig-coworker \
  --set profile=alice-agy \
  --set wire=agy \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes
```

### Claude Code CLI (`claude-code`)

```bash
daisugi recipe apply sprig-coworker \
  --set profile=alice-cc \
  --set wire=claude-code \
  --set pando_store=alice \
  --set workspace=~/work \
  --yes
```

CLI wires (`agy` and `claude-code`) use their own CLI login and reject `base_url` and `key_env`.

### Keep API keys out of config and unit files

Never put API keys in `config.yaml` or systemd unit files. Export the variable named by `key_env` in your shell, or store it in a private environment file for background systemd services:

```bash
mkdir -p ~/.config/opendaisugi
chmod 700 ~/.config/opendaisugi
cat > ~/.config/opendaisugi/env <<'EOF'
OPENAI_API_KEY=replace-with-your-key
EOF
chmod 600 ~/.config/opendaisugi/env
```

The systemd user units that `daisugi install` writes (`daisugi-pando.service` and `daisugi-tend.service`) include `EnvironmentFile=-%h/.config/opendaisugi/env`. If the file exists, systemd loads it; if not, the service starts without error.

## 3. Run sprig with your profile and private Pando store

Run `sprig` with your profile name:

```bash
sprig --profile alice "summarize the open TODOs in this repository"
```

When the profile sets `pando_store`, `sprig` logs to and reads from that private store automatically. You can also pass or override the store on the command line:

```bash
sprig --profile alice --pando-store alice "check the test layout"
```

Pass `--pando-store none` to run without memory logging. Profile stores may never be named `work` or `home`, which are reserved.

Inspect your private Pando store at any time:

```bash
daisugi pando --store alice status
daisugi pando --store alice view
```

To undo the recipe changes to `config.yaml` and the starter envelope:

```bash
daisugi recipe revert sprig-coworker --yes
```

## 4. Verify the warden and Landlock fence

Check that your workspace envelope is registered and active:

```bash
daisugi warden init --workspace ~/work
daisugi warden status
```

`sprig` checks every tool call through `daisugi warden check` by default (`--warden=true`).

Check Landlock kernel support and print the fence ruleset without starting a process:

```bash
daisugi fence --workspace ~/work --print
```

Run `sprig` inside the Landlock fence so the kernel blocks access to SSH keys, cloud credentials, Pando stores, and files outside your workspace:

```bash
daisugi fence --workspace ~/work -- sprig --profile alice "run the unit tests"
```

For full details on Landlock and bubblewrap sandboxing, see [Fence any harness with Landlock](fence.md).
