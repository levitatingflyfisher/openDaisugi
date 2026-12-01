# Canopy

Canopy is a zero-dependency web workspace and local daemon for `openDaisugi`, `sprig`, `pando`, and Willow rooms.

It runs on Python 3.12+ using only the standard library and pairs a three-pane stream interface (priority triage, Willow rooms, Pando memory, multimodal paste, voice read-aloud) with a procedural HTML5 Canvas Kyoto workshop floor.

## Quick start

Run in offline sandbox mode (zero API keys, zero network calls):

```bash
python3 isometric-canopy/canopy_daemon.py --dry-run --port 8096
```

Run against a live local workspace (`--warden` defaults to `audit`):

```bash
python3 isometric-canopy/canopy_daemon.py --root ~/workspace --port 8096 --warden enforce
```

Open `http://127.0.0.1:8096/` in a desktop or mobile browser.

## Security and remote access

- Loopback origins (`127.0.0.1`, `localhost`, `::1`) are allowed by default; wildcard `CORS *` is disabled. Pass `--allow-origin https://your-host` to allow an additional origin.
- Binding to any non-loopback `--host` automatically requires `Authorization: Bearer <token>` on `/api/*` and `/ws/v1/events` (set via `--token` or `CANOPY_TOKEN`, or auto-generated ephemerally when omitted).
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
