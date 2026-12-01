# Stateless Gemini 4 Neon Daily Brief Recipe

A zero-daemon, Hermes-style morning brief runner for `openDaisugi`. It runs once, writes today's Markdown brief, optionally pipes into the local Kokoro two-host podcast generator, and exits cleanly with `0` lingering RAM.

## Pipeline

1. **Gather Pando summaries:** runs `daisugi pando --store work view` (bounded tail, no background listener).
2. **Gather active git pulse:** inspects recent commits across active repositories while excluding private/security/finance folders.
3. **Load sourcing rules:** reads `daily-brief-sources.md` so primary-source, paywall, and privacy rules stay enforced.
4. **Single-shot synthesis:** the default is the deterministic offline synthesizer, and nothing leaves the machine. A key in the environment does not change that. `--backend gemini-api` (REST, key sent in the `x-goog-api-key` header) or `--backend agy` sends the prompt to Google. A cloud prompt holds no Pando lines, and only the repos you name in the overlay's `cloud_repos` list (empty by default) whose remote is on github.com. A remote alone is not enough: a private repo can have a local backup remote.
5. **Atomic output & podcast handoff:** writes `~/.local/share/opendaisugi/briefs/daily/<YYYY-MM-DD>.md` (or the `out_dir` configured in `~/.opendaisugi/overlay/daily-brief-watchlist.json`) atomically and optionally runs `brief_to_podcast.py` (falling back to `--script-only` if local TTS is absent).

## Usage

```bash
# Deterministic local verification (zero network)
daisugi-daily-brief --date 2026-12-01

# Live Gemini 4 Neon shot + local podcast synthesis
GEMINI_API_KEY=... daisugi-daily-brief --backend gemini-api --podcast

# Single-shot via installed agy CLI
daisugi-daily-brief --backend agy --model gemini-4-neon
```

## User Systemd Timer (06:30 Daily)

Units are staged in `systemd/daisugi-daily-brief.service` and `systemd/daisugi-daily-brief.timer` (and mirrored to `~/.config/systemd/user/`).

Enable when ready:

```bash
systemctl --user daemon-reload
systemctl --user enable --now daisugi-daily-brief.timer
systemctl --user list-timers daisugi-daily-brief.timer
```
