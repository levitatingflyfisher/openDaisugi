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

The daemon prints a link that ends in `#token=…`. Open that link in a browser; the page keeps the token for later visits. That lasts until the daemon restarts, unless you set `CANOPY_TOKEN`.

## Security and remote access

- Every `/api/*` and `/ws/*` request needs the token: `Authorization: Bearer <token>`, or on a browser's WebSocket the subprotocol `canopy.token.<token in hex>`. Set a fixed one with `CANOPY_TOKEN` (or `--token`); otherwise each start makes a new one. The terminal shadow reads `CANOPY_TOKEN` too.
- Only the daemon's own page may call it, under the name it listens on or a loopback name. Pass `--allow-origin https://your-host` to add another. A page on another port of the same machine counts as another site.
- JSON requests must say `Content-Type: application/json`.
- Live turns run with the warden enforcing. A request may ask for a stricter mode than the daemon's `--warden`, never a weaker one. A harness that canopy cannot put under the warden (`codex`, `pi`, `omp`, `opencode`) runs only with `--warden audit` or `off`.
- A turn runs inside `--root`, and in `--root` itself when no folder is named. A lead whose workspace is elsewhere does not run.
- In demo mode no request starts a program: `/api/chat`, `--chat-cmd` and the steward routes answer 409. A daemon started with `--dry-run` never leaves demo mode.
- Off this machine, put the daemon behind TLS (Tailscale or a reverse proxy).
- Live `/api/v1/chat` fails closed if `sprig` is missing, `GEMINI_API_KEY` is unset, or Warden denies execution (never silently falling back to a canned allow response).
- Live `/api/v1/triage` `approve` and `deny` actions fail closed unless backed by a verified Warden ask record.
- Live workspace status carries explicit provenance (`warden-hook`, `pane-poll`, `dryrun`, or `unknown`).

## Canonical v1 API

- `GET /api/v1/state`: Workspace mode, rooms, repos with provenance, Pando tree, router ceiling, and triage counts.
- `GET /api/v1/stream`: Unified stream items (JSON, or SSE when `sse=1` or `Accept: text/event-stream`).
- `POST /api/v1/chat`: Dispatches prompts and attachments to `sprig --wire gemini` (live) or the deterministic `--dry-run` engine.
- `POST /api/v1/multimodal` and `GET /api/v1/multimodal/<id>`: Base64 image/audio attachment upload and raw media preview.
- `POST /api/v1/triage`: Reprioritize, read, snooze, archive, approve, or deny stream items.
- `GET` / `POST /api/v1/swarm`: Swarm worker status, blind evaluation leaderboard, and `#swarm` posts.
- `GET` / `POST /api/v1/dryrun`: Sandbox mode toggle and demo scenario injectors.
- `GET` / `POST /api/v1/notes`: Spatial pinboard notes in Focus view.
- `GET /ws/v1/events`: RFC 6455 WebSocket live event stream.

## Terminal shadow sync

Bidirectional focus sync (`/api/focus`) remains compatible with `coppice_shadow.py`:

```bash
python3 isometric-canopy/coppice_shadow.py --root ~/workspace --list
python3 isometric-canopy/coppice_shadow.py --root ~/workspace
```
