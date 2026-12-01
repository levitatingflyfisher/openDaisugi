# Shared Willow CRDT rooms

`daisugi willow` runs a multi-human, multi-model shared room backed by a Willow Byzantine-fault-tolerant hash-graph CRDT (`daisugi room` remains available as a hidden compatibility alias). Every event and summary is one immutable content-addressed JSON file, so concurrent writes merge without conflicts.

You need no central SaaS server. Sync over a private GitHub repository, an SSH dev box, a shared directory, or a self-hosted `daisugi willow serve` persistent HTTP relay.

## 1. Start a room and invite coworkers in one Slack message (60 seconds)

Create an empty private Git repository (for example `git@github.com:your-org/team-rooms.git`).

**Coworker A** initializes the room, posts a message (human posts auto-derive their one-line summary automatically), syncs, and generates a copy-pasteable invite link:

```bash
daisugi willow init sprint-1
daisugi willow post sprint-1 --author alice "Let us review the warden envelope today."
daisugi willow sync sprint-1 --git git@github.com:your-org/team-rooms.git
daisugi willow invite sprint-1
```

`daisugi willow invite` prints a single `daisugi willow join "<uri>"` line you can paste into Slack.

What a command prints can end up in an agent's transcript, so a secret stays out of it:

- The room's saved token is left out of an invite, and the command says so. Add `--show-token` when the other person needs it to join.
- A login inside the remote's address, such as `https://user:password@host/repo.git`, is yours. No command prints it, and whoever joins needs their own. A sync hands it to git without putting it on a command line. If your git settings rewrite that host with `url.<base>.insteadOf`, for example from `https://github.com/` to ssh, git follows the rewrite and does not use this login. Percent-encode any `/`, `?`, `#` or `@` in it (`/` is `%2F`, `@` is `%40`); an address that has one of these in the wrong place, or a query string, is refused. A room whose saved address is refused still opens: `willow status` says so, and `willow sync` with a corrected address replaces it.

**Coworker B** pastes that one line to initialize, save the default remote, and pull the room:

```bash
daisugi willow join "willow://git/sprint-1?target=git%40github.com%3Ayour-org%2Fteam-rooms.git&branch=main"
```

After joining (or after any explicit `daisugi willow sync` with `--save`, the default), the remote is stored in `room.json` (with file mode `0600` whenever an HTTP `auth_token` is present). Coworkers then sync with no transport flags:

```bash
daisugi willow post sprint-1 --author bob \
  $'I added the regression tests.\n<summary>Added regression tests for room sync</summary>'
daisugi willow sync sprint-1
```

Because each event writes to `rooms/sprint-1/events/<event_id>.json`, concurrent pushes never collide. After both peers sync, `daisugi willow status sprint-1` prints the same bitwise-identical `digest` and `heads` on every machine.

## 2. Human auto-summary vs fail-closed bot/system summaries

Every stored and synced `human`, `bot_reply`, and `system` event on the wire carries a single-line trimmed `payload.summary` between `1` and `240` characters (internal `lease` events auto-generate one if omitted).

- **Human posts (`--kind human`, CLI default):** Zero friction. If you omit `--summary`, `<summary>...</summary>`, and trailing `Summary: ...`, Willow automatically synthesizes a clean `1..240`-char single-line summary from the first meaningful line of your text (collapsing whitespace, stripping leading markdown bullet/heading markers, and truncating at a word boundary with `...` if over 240 chars). If you DO pass an explicit `--summary` that is blank, multi-line, or over 240 chars, Willow still fails closed so malformed inputs are never mangled.
- **Bot and system posts (`--kind bot_reply`, `--kind system`):** Strictly fail-closed. Bots and system producers must supply a valid `1..240`-char single-line summary in one of three ways:

1. Explicit flag: `--summary "Concise one-line takeaway"`
2. Inline tag at the end of `<text>`: `<summary>Concise one-line takeaway</summary>` (stripped from `payload.text` and stored in `payload.summary`)
3. Trailing line at the end of `<text>`: `Summary: Concise one-line takeaway`

Bot/system posts without a valid `1..240`-char summary, or wire events synced without `payload.summary`, fail closed with a non-zero CLI exit code or HTTP `400 Bad Request` returning structured JSON:

```json
{
  "ok": false,
  "code": "missing_summary",
  "error": "missing required event summary",
  "hint": "Include --summary '...' or end the message with <summary>one-line summary</summary> (1-240 chars)."
}
```

## 3. Large blobs (`16 MiB`), smart `32 KiB` views, and lossless `show`

Events and HTTP sync payloads accept bodies up to **`16 MiB` (`16,777,216` bytes)** so humans and agents can attach full build logs, stack traces, diffs, or specs without losing data.

- `daisugi willow view` always caps output strictly to `<= 32,768` UTF-8 bytes by default (configurable via `--max-bytes`).
- Whenever an event's `text` exceeds `1,024` UTF-8 bytes (or when trimming older events to fit `max_bytes`), `view` keeps the author's required `summary` intact and swaps the bulky inline body for a compact pointer:
  `[blob: 14820 bytes; run 'daisugi willow show <room> <event_id>' for full text]`
- Retrieve the complete verbatim text (or full JSON) of any event or blob on demand with `show` (accepts a full 24-hex ID or unambiguous hex prefix):

```bash
daisugi willow show sprint-1 a1b2c3d4
daisugi willow show sprint-1 a1b2c3d4 --json
```

## 4. Sync over an SSH dev box (no Git repo needed)

If your team shares SSH access to a dev host, sync directly over `rsync` + `ssh`:

```bash
daisugi willow init sprint-1
daisugi willow post sprint-1 --author alice --summary "SSH sync check" "Syncing via SSH dev box."
daisugi willow sync sprint-1 --ssh alice@devbox.internal:/srv/willow
```

Every pulled file enters a temporary staging folder first and passes SHA-256 hash, summary, and causal `before(u)` checks before touching your local room.

## 5. Self-host a fast persistent HTTP relay

Run the built-in standard-library persistent HTTP relay on any machine (`WillowHttpServer` keeps the room resident in RAM behind `threading.RLock`, updates RAM and disk atomically on new valid events, and serves sub-millisecond delta syncs):

```bash
daisugi willow init sprint-1
daisugi willow serve sprint-1 --bind 127.0.0.1:8097 --auth-token "$ROOM_TOKEN"
```

Both `--auth-token` and `--token` are accepted on `serve`, `sync`, and `invite`. Sync from any peer on loopback, a tailnet, or over an SSH local port forward:

```bash
# Forward remote relay to localhost when the relay binds 127.0.0.1 only
ssh -N -L 8097:127.0.0.1:8097 alice@devbox.internal &

# Generate a 1-line invite or sync directly over HTTP
daisugi willow invite sprint-1 --http http://127.0.0.1:8097 --auth-token "$ROOM_TOKEN"
daisugi willow sync sprint-1 --http http://127.0.0.1:8097 --auth-token "$ROOM_TOKEN"
```

### Persistent HTTP wire spec (Python, Go, Rust)

When `--auth-token` / `--token` is set, every endpoint except `GET /health` requires `Authorization: Bearer <secret>` (otherwise HTTP `401`). Maximum request/response body size is `16,777,216` bytes (`16 MiB`, HTTP `413` above cap).

- `GET /health`: liveness check (`{"ok":true,"room_id":"..."}`).
- `GET /manifest`: lightweight room manifest (`< 1 KB` typical) used before delta sync so large blobs are never re-uploaded:
  ```json
  {"digest":"<64-hex>","event_ids":["<24-hex>"],"heads":["<24-hex>"],"room_id":"sprint-1","summary_ids":["<24-hex>"]}
  ```
- `POST /sync`: single-round-trip delta sync. Client computes `to_push = local_ids - remote_ids` from `GET /manifest` and sends:
  ```json
  {"events":[...],"have_events":["<24-hex>"],"have_summaries":["<24-hex>"],"summaries":[...]}
  ```
  Server atomically validates and persists new valid objects and responds with only the objects the client lacks:
  ```json
  {"accepted_events":1,"accepted_summaries":0,"digest":"<64-hex>","heads":["<24-hex>"],"missing_events":[...],"missing_summaries":[...],"ok":true,"rejected":[],"room_id":"sprint-1"}
  ```
- `GET /status`: room digest, heads, event count, summary count, quarantine count, and rejection count.
- `GET /view?format=json|md&max_bytes=32768`: bounded room view with smart blob compaction.
- `GET /events`: all delivered events in causal order plus all valid summaries (legacy compatibility).
- `GET /events/<event_id>`: single complete verbatim event JSON record by full ID or unambiguous prefix (`404` if missing, `409` if ambiguous).
- `POST /events`: accepts one event object, one summary object, or `{"events":[...],"summaries":[...]}` (legacy compatibility).

**Atomic LLM-error rejection:** Malformed JSON, unknown `kind`, empty `author`, missing/empty/`>240`-char `summary`, tampered `event_id`, invalid `before(u)` `reply_to`, or mismatched `room_id` return HTTP `400` with structured JSON `{"ok":false,"error":"...","code":"...","hint":"...","rejected":[...]}` without mutating server RAM or disk state.

## 6. Pipe a bounded room view into any model and check Pando detection

Pipe `daisugi willow view` straight into `sprig`, `claude -p`, Gemini, or a local model, asking the model to finish with `<summary>...</summary>`, then post the reply back:

```bash
# Pipe into sprig
daisugi willow view sprint-1 --format md | sprig "Summarize open blockers and next actions."

# Pipe into claude -p and post the reply back with inline <summary> tail
REPLY=$(daisugi willow view sprint-1 --format md | claude -p \
  "Answer Alice's last question concisely and end with <summary>one-line summary</summary>.")
daisugi willow post sprint-1 --author bot-claude --kind bot_reply --model claude "$REPLY"

# Inspect room state and history
daisugi willow status sprint-1 --json
daisugi willow log sprint-1 --limit 20
```

**Standalone Pando detection:** `daisugi willow init --json` and `daisugi willow status --json` include `"pando_detected": bool` and `"pando_stores": int` by checking `<data_dir>/pando/`. When no local Pando store is found, Willow prints a single note on `stderr` (never polluting `--json` `stdout`):

```text
note: no local pando store found (willow works standalone; run 'daisugi pando --help' to enable personal memory recall).
```

By default rooms live under `<data_dir>/rooms/<room_id>/` (honoring `OPENDAISUGI_HOME`, then `DAISUGI_DATA_DIR`, then `XDG_DATA_HOME/opendaisugi` or `~/.opendaisugi`). Pass `--root <dir>` on any subcommand to use a custom directory.

## 7. Opt-in MCP server (`daisugi willow mcp`)

For desktop, browser, or GUI MCP clients, Willow includes an opt-in, zero-dependency standard-library stdio JSON-RPC 2.0 MCP server. It is never auto-loaded into CLI or Sprig sessions and exposes only **4 focused tools** to keep tool context tiny:

1. `willow_view`: render a bounded (`<= 32 KiB` default) `markdown` or `json` room view (`{room?, max_bytes=32768, format="markdown"|"json"}`).
2. `willow_post`: append an event (`{room?, author, text, kind="bot_reply", summary?, model?, reply_to?}`). Defaults to `kind="bot_reply"` (strictly fail-closed on `summary`); `kind="human"` auto-derives a summary when omitted.
3. `willow_show`: fetch verbatim full text or JSON of any event or compacted blob by full 24-hex ID or `>= 4`-char hex prefix (`{room?, event_id, format="text"|"json"}`).
4. `willow_sync`: sync using the saved `room.json` remote (flagless) or explicit transport params (`{room?, remote_kind?, target?, branch?, auth_token?, save?}`).

Pass `--room <name>` to scope the server to a single default room (so tool calls can omit `room`), and optional `--root <dir>` for a custom rooms directory:

```bash
daisugi willow mcp --room sprint-1
```

Copy-paste MCP client configuration snippet:

```json
{
  "mcpServers": {
    "willow": {
      "command": "daisugi",
      "args": ["willow", "mcp", "--room", "sprint-1"]
    }
  }
}
```

## 8. On-disk layout, invite URI, and canonical hashing spec (Python, Go, Rust)

Every room uses one immutable file per object:

```text
<rooms_root>/<room_id>/
  room.json
  events/<event_id>.json
  summaries/<summary_id>.json
```

`room.json` holds `version`, `room_id`, `created_ms`, and an optional saved `remote`:

```json
{"created_ms":1700000000000,"remote":{"auth_token":"...","branch":"main","target":"http://127.0.0.1:8097","transport":"http"},"room_id":"sprint-1","version":1}
```

When `remote.auth_token` is present, `room.json` is written atomically with mode `0600`.

### Invite URI grammar (`willow://`)

```text
willow://<git|ssh|http|dir>/<room_id>?target=<percent-encoded>[&branch=<branch>][&token=<percent-encoded>]
```

Clients validate `<room_id>` against `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$` and apply the same transport safety guards on `target` and `branch` (refusing `ext::`, `fd::`, leading `-`, control characters, and `..` path traversal).

### Canonical JSON rule

All clients (Python, Go, and Rust) MUST serialize JSON with:

1. Object keys sorted lexicographically by Unicode code point (`sort_keys=True`).
2. Compact separators with no extra spaces (`separators=(",", ":")`).
3. Raw UTF-8 characters without ASCII `\uXXXX` escaping (`ensure_ascii=False`).
4. UTF-8 encoding of the resulting JSON string.

### Event ID (`RoomEvent`)

Hash the canonical JSON of the six fields below (with `parents` deduplicated and sorted ascending) and take the first 24 lowercase hex characters of SHA-256:

```json
{"author":"alice","hlc_ms":1700000000000,"kind":"human","parents":[],"payload":{"summary":"Short greeting","text":"hello"},"room_id":"sprint-1"}
```

```text
event_id = sha256(canonical_json(fields).encode("utf-8")).hexdigest()[:24]
```

Allowed `kind` values: `human`, `bot_reply`, `system`, `lease`. For `human`, `bot_reply`, and `system`, `payload.summary` must be a single-line trimmed string of `1..240` characters.

### Summary ID (`SummaryNode`)

Hash the canonical JSON of the seven fields below (with `span_hashes` deduplicated and sorted ascending) and take the first 24 lowercase hex characters of SHA-256:

```json
{"author":"bot-a","hlc_ms":1700000001000,"level":0,"model_id":"claude","room_id":"sprint-1","span_hashes":["..."],"summary_text":"..."}
```

```text
summary_id = sha256(canonical_json(fields).encode("utf-8")).hexdigest()[:24]
```

### BFT ingest checks and room digest

On every ingest (disk load, `--dir`, `--git`, `--ssh`, or `--http`), each replica enforces:

1. **Hash integrity:** Recomputed `event_id` (or `summary_id`) must equal the record's ID field and filename stem, and `room_id` must match the target room.
2. **Summary tail check:** `human`, `bot_reply`, and `system` events must carry a single-line trimmed `payload.summary` (`1..240` chars).
3. **Causal delivery:** Events with missing parents stay quarantined until all parents are delivered.
4. **Kleppmann `before(u)` validity:** If `payload.reply_to` is present (or `prompt_id` on a `lease` event), that hash must exist in the transitive causal ancestor cone `before(u)` of `u.parents`. Otherwise `u` is permanently rejected.
5. **Converged digest:** `sha256(canonical_json({"events": sorted_delivered_ids, "room_id": room_id, "summaries": sorted_summary_ids}))` (full 64-char lowercase hex).
