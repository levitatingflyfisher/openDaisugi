# Canopy

Canopy is a zero-dependency web workspace and local daemon for `openDaisugi`, `sprig`, `pando`, and Willow rooms.

It runs on Python 3.12+ using only the standard library and pairs a three-pane stream interface (priority triage, Willow rooms, Pando memory, multimodal paste, voice read-aloud) with a procedural HTML5 Canvas Kyoto workshop floor.

## Quick start

Run in offline sandbox mode (zero API keys, zero network calls):

```bash
python3 isometric-canopy/canopy_daemon.py --dry-run --port 8096
```

Run against a live local workspace (live turns run with the warden enforcing):

```bash
python3 isometric-canopy/canopy_daemon.py --root ~/workspace --port 8096
```

Canopy finds the Pando store and the programs by itself. To name them:

```bash
python3 isometric-canopy/canopy_daemon.py \
  --root ~/workspace \
  --pando-dir ~/.opendaisugi \
  --daisugi-bin ~/.local/bin/daisugi \
  --sprig-bin ~/.local/bin/sprig \
  --port 8096
```

`--pando-dir` names the whole data home, so a worker's warden uses the rules in that folder too. In a folder with no rules, the warden denies every tool call.

The daemon prints a link that ends in `#token=…`. Open that link in a browser; the page keeps the token for later visits. That lasts until the daemon restarts, unless you set `CANOPY_TOKEN`.

## Security and remote access

- Every `/api/*` and `/ws/*` request needs the token: `Authorization: Bearer <token>`, or on a browser's WebSocket the subprotocol `canopy.token.<token in hex>`. Set a fixed one with `CANOPY_TOKEN` (or `--token`); otherwise each start makes a new one. The terminal shadow reads `CANOPY_TOKEN` too.
- Only the daemon's own page may call it, under the name it listens on or a loopback name. Pass `--allow-origin https://your-host` to add another. A page on another port of the same machine counts as another site.
- JSON requests must say `Content-Type: application/json`.
- Live turns run with the warden enforcing. A request may ask for a stricter mode than the daemon's `--warden`, never a weaker one. A harness that canopy cannot put under the warden (`codex`, `pi`, `omp`, `opencode`) runs only with `--warden audit` or `off`.
- A turn runs inside `--root`, and in `--root` itself when no folder is named. A lead whose workspace is elsewhere does not run.
- In demo mode no request starts a program: `/api/chat`, `--chat-cmd` and the steward routes answer 409. A daemon started with `--dry-run` never leaves demo mode.
- Off this machine, put the daemon behind TLS (Tailscale or a reverse proxy).
- Live `/api/v1/chat` fails closed if `sprig` is missing, provider API keys are unset, or Warden denies execution (never silently falling back to a canned allow response).
- Live `/api/v1/swarm` spawns real background `sprig` worker subprocesses across wires (`gemini`, `anthropic`, `openai`, `claude-code`, or `local` Ollama). Missing API keys, missing CLI binaries, non-zero exits, or Warden denials (`exit 3`) transition the worker immediately to `error` or `denied` and emit a `P0` stream alert with the exact error code (`missing_api_key`, `binary_not_found`, `warden_denied`, `quota_exceeded`), never failing silently.
- At most 4 workers run at once, and each is stopped after 15 minutes. A worker gets a short list of environment variables and the key of its own wire. A request cannot name a hooks file, or a `base_url` outside this machine that the daemon was not started with. Only `gemini` has a dry run; the other wires refuse one.
- An item shows the warden's verdict only when the warden checked something. Otherwise it says `unknown`.
- Simulated rounds and events run in sandbox mode only. The switch to sandbox mode stops every live worker.
- Live `/api/v1/triage` `approve` and `deny` actions fail closed unless backed by a verified Warden ask record.
- Live workspace and Pando status carry explicit provenance (`warden-hook`, `pane-poll`, `canopy-worker`, `pando-store`, `git`, `dryrun`, or `unknown`), never serving demo nodes in live mode.

## Canonical v1 API

- `GET /api/v1/state`: Workspace mode, rooms, real scanned git repos with provenance, live Pando tree and Willow rooms, router ceiling, and triage counts.
- `GET /api/v1/stream`: Unified stream items (JSON, or SSE when `sse=1` or `Accept: text/event-stream`).
- `POST /api/v1/chat`: Dispatches prompts and attachments to `sprig --wire <wire>` (live) or the deterministic `--dry-run` engine.
- `POST /api/v1/pando/import`: Imports a `jsonl` transcript or a folder of `claude` chats with `daisugi pando import`, and returns the count. The path must be inside `--root`, and links below it are not followed; a `jsonl` transcript can also come in the request.
- `POST /api/v1/multimodal` and `GET /api/v1/multimodal/<id>`: Base64 image/audio attachment upload and raw media preview.
- `POST /api/v1/triage`: Reprioritize, read, snooze, archive, approve, or deny stream items.
- `GET` / `POST /api/v1/swarm`: Live multi-wire worker spawning (`spawn`, `switch_wire`, `retry`, `kill` via process-group termination), blind evaluation leaderboard, and `#swarm` posts.
- `GET` / `POST /api/v1/dryrun`: Sandbox mode toggle and demo scenario injectors.
- `GET` / `POST /api/v1/notes`: Spatial pinboard notes in Focus view.
- `GET /ws/v1/events`: RFC 6455 WebSocket live event stream.

## Terminal shadow sync

Bidirectional focus sync (`/api/focus`) remains compatible with `coppice_shadow.py`:

```bash
python3 isometric-canopy/coppice_shadow.py --root ~/workspace --list
python3 isometric-canopy/coppice_shadow.py --root ~/workspace
```
