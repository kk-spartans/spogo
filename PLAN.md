# spogo daemon plan (Linux)

## Goal

Make `spogo` fast by turning the expensive Spotify/session work into a long-lived per-user daemon.

- `spogo daemon` runs in the foreground (systemd manages it). No other daemon subcommands.
- Normal `spogo ...` commands try the daemon first over a Unix socket; if the daemon is not reachable, they fall back to the current direct (one-shot) behavior.
- Daemon keeps warm Spotify clients/sessions/caches in memory.
- Daemon logs playback state/events into a local SQLite DB (track changes, play/pause/resume, seek/scrub with distance, device/volume/shuffle/repeat/context/queue changes, etc.).
- Daemon captures current queue + queue source (playlist/album/artist/show/etc., or custom queue) and stores it in SQLite; all data exposed, with dedupe handled explicitly.
- Ship a Nix flake + Home Manager module (`programs.spogo.enable`) that installs the package and a user systemd service.

Linux-focused. No macOS/Windows daemon support required.

## Why it’s slow today (code reality)

- One-shot process: `cmd/spogo/main.go` -> `cli.New()`/Kong -> `app.NewContext()` -> lazy `ctx.Spotify()` -> command runs -> exit.
- `app.NewContext()` loads config (`internal/app/context_init.go`); `app.Context.Spotify()` builds a new engine-selected client per process (`internal/app/context_factory.go`).
- Web cookie auth fetches a web-player token on demand (`internal/spotify/token.go`); token is only cached in-memory inside `spotify.Client`.
- Connect path bootstraps per process/session: web token, `open.spotify.com` appServerConfig scrape (`clientVersion`, requires `sp_t`), client token POST, dealer websocket dial to get `connection_id` (then closes), device registration, connect-state PUT (`internal/spotify/connect_session.go`, `internal/spotify/connect_transport.go`).
- Pathfinder hash resolution may scrape open.spotify.com + JS bundles on miss (`internal/spotify/connect_hash.go`); hashes are disk-cached, but in-memory state is lost.
- `getConnectionID()` currently opens dealer websocket, reads one message, extracts `Spotify-Connection-Id`, and closes. There is no persistent event stream.

The daemon fixes this by keeping the built client/session/hash/route state alive.

## Non-goals / constraints

- No `spogo daemon start|stop|status|restart|logs|ping` commands. Systemd is the control plane (`systemctl --user ...`, `journalctl --user ...`).
- No TCP listener. Local Unix socket only.
- No secret logging (tokens/cookies/headers/auth URLs with tokens).
- Keep existing CLI behavior/output/exit codes when daemon is unavailable.
- Linux-first implementation; it’s fine to gate with `runtime.GOOS == "linux"` where needed, but prefer clean portable code unless it complicates things.

## UX / behavior

### Commands

- `spogo daemon`
  - Foreground long-lived process.
  - Flags/env (names can be finalized, but keep them minimal):
    - `--socket <path>` (default: `$XDG_RUNTIME_DIR/spogo/spogo.sock`, fallback `<config-dir>/run/spogo.sock`)
    - `--log-level <debug|info|warn|error>` (default `info`, logs to stderr/journald)
    - `--db <path>` (SQLite DB path; default e.g. `$XDG_STATE_HOME/spogo/events.db` or `~/.config/spogo/state.db`; parent dir created with safe perms)
    - `--events-interval <duration>` (poll reconciliation interval, default e.g. `5s`)
    - `--queue-poll-interval <duration>` (queue snapshot interval; default e.g. `15s`, or tied to event poll; queue is more expensive)
    - `--idle-exit <duration>` (optional; default `0` = never; probably not needed with systemd)
  - Creates socket dir `0700`, socket `0600`, refuses to run if socket path is unsafe.
  - Opens/creates SQLite DB with migrations on startup.

### Normal command routing

- For every command except `daemon` itself (and maybe `completion` if desired): try daemon RPC first.
- Fast-fail when daemon is absent:
  - connect timeout small (e.g. 50-100ms)
  - on connect error => fallback to current in-process path
- Optional escape hatch (no new daemon subcommands): `SPOGO_DAEMON=off` / `--no-daemon` forces direct mode; `SPOGO_DAEMON=on` forces daemon-only (error if unavailable). Default `auto`.
- Preserve stdout/stderr/exit code semantics exactly. Scripts must not notice daemon mode except speed.

## Architecture

### Package layout

Add:

- `internal/daemon/`
  - `paths.go` — socket/runtime/db path resolution
  - `protocol.go` — request/response types, framing
  - `server.go` — Unix listener, accept loop, request dispatch
  - `client.go` — CLI-side dial/call, streaming response handling
  - `manager.go` — warm client/session cache keyed by settings/profile
  - `watcher.go` — event watcher (dealer push + poll reconciliation), event diff/logging
- `internal/state/` (or `internal/daemon/state/`)
  - `db.go` — SQLite open/migrate/pragmas
  - `events.go` — insert/query helpers for events
  - `queue.go` — queue snapshot/context persistence
  - `models.go` — typed rows/models

Touch:

- `internal/cli/cli.go` — add `Daemon DaemonCmd \`cmd:"" help:"Run spogo daemon (foreground)."\`` (only this command; no subcommands)
- `internal/cli/` — new `daemon.go` for `DaemonCmd.Run`
- `cmd/spogo/main.go` — daemon auto-detect / fallback before local execution
- `internal/app/context.go` / `context_factory.go` / `context_init.go` — allow injecting/reusing a prebuilt `spotify.API` or a client factory; expose enough to rebuild on settings change
- `internal/spotify/connect_transport.go` / `connect_session.go` / `connect.go` — hooks for persistent dealer connection, reconnect, and event subscriptions/state updates (v2)
- `go.mod` — add a SQLite driver (`modernc.org/sqlite` preferred to keep CGO-less build easy for Nix; or `github.com/mattn/go-sqlite3` if CGO is acceptable)

## IPC design (v1 RPC, simple/robust)

Use Unix socket + NDJSON (one JSON object per line) both ways. Keep it boring.

### Request

```json
{
  "v": 1,
  "id": "uuid",
  "argv": ["status", "--json"],
  "timeout_ms": 10000,
  "stdout_tty": false,
  "stderr_tty": false,
  "no_daemon": false
}
```

Notes:
- Send original argv as the user gave it (minus program name). Daemon parses with the same Kong CLI tree so command semantics stay identical.
- Daemon must ignore/forbid recursive `daemon` invocation over RPC.
- Include output TTY hints only if needed; current output mode is already encoded by flags (`--json/--plain/--no-color`). Default to non-TTY-safe behavior over RPC.

### Response stream

```json
{"id":"uuid","type":"stdout","data":"..."}
{"id":"uuid","type":"stderr","data":"..."}
{"id":"uuid","type":"exit","code":0}
```

Error (daemon-side failure before command exec):

```json
{"id":"uuid","type":"error","message":"..."}
{"id":"uuid","type":"exit","code":1}
```

### Why this shape

- Preserves existing human/plain/json formatting and exit codes with minimal refactor.
- Avoids re-modeling every command’s payload.
- Easy fallback: if socket dial fails, run local.

### Implementation detail

- The daemon executes requests by constructing an app context and running Kong-dispatched command against in-memory writers (`bytes.Buffer` or pipe) per stream.
- For true streaming, use pipes/goroutines; buffering full output is acceptable v1 if simpler (spogo output is small).
- Ensure request context cancellation propagates when client disconnects.

## Warm client manager (main speed win)

### Key

Cache clients by a stable key built from:

- config path
- profile name
- engine
- auth
- market/language/device
- spotify client id / redirect uri (only relevant to oauth/web flows)
- output mode is NOT part of key (formatting is per request)

### Entry

```go
type entry struct {
    key string
    settings app.Settings
    profileCfg config.Profile
    client spotify.API
    createdAt time.Time
    lastUsed time.Time
    // mtime snapshots for invalidation
    configMTime time.Time
    cookieMTime time.Time
    oauthMTime  time.Time
    cacheMTime  time.Time
    mu sync.Mutex // serialize command execution per entry (safe default)
}
```

### Invalidation/rebuild

- On each request:
  - stat relevant files (`config.toml`, cookie file, oauth token file, connect cache file for profile) and compare mtimes/sizes.
  - if changed, drop/rebuild entry.
- On auth errors (401/403 from providers where refresh makes sense): force one refresh/rebuild attempt, then return error.
- On stale connect route command errors: existing connect code already invalidates route; keep that.
- Add idle eviction (optional, e.g. 30m) to avoid stale long-lived sessions; default can be off.

### Required refactor seam

Current `app.Context.Spotify()` always builds a new client. Add one of:

- `func (c *Context) SetSpotify(client spotify.API)` already exists; use it.
- `type SpotifyFactory func(*Context) (spotify.API, error)` and `NewContextWithFactory(...)` / `Context.spotifyFactory`.
- or make daemon construct `app.Context`, then `ctx.SetSpotify(manager.ClientFor(settings/profile))` before `kctx.Run(ctx)`.

Do the smallest clean seam. Don’t rewrite command handlers.

## v2: persistent dealer websocket + event watcher

This is the “go all in” part. Make push primary.

### Current code to understand/change

- `internal/spotify/connect_transport.go`
  - `getConnectionID()` dials `wss://dealer.spotify.com/?access_token=...`, reads first message, parses `headers["Spotify-Connection-Id"]`, closes.
  - `ensureConnectDevice()` uses that connection id for registration; registration TTL is 10 min.
  - `connectState()` PUTs connect-state and maps player/devices.
- `internal/spotify/connect_commands.go` maps playback/queue state from connect-state.
- `internal/spotify/connect_state_map.go` extracts player state (track URI/id/name/artists/album/duration/explicit, `is_paused`, position, shuffle/repeat, active device, volume).

### Dealer push design

Implement a persistent dealer loop owned by the daemon (per active connect session/profile entry).

Responsibilities:
- Keep one dealer websocket connection alive.
- Reconnect with exponential backoff + jitter on failure.
- Refresh access token when needed (reuse `connectSession.auth()` / token refresh path).
- On connect/reconnect:
  - obtain/refresh connection id
  - (re)register connect device as today
  - fetch initial connect-state snapshot (PUT) as baseline
- Read messages continuously.
- Handle ping/heartbeat messages if present (`type`/`name` varies; log raw message type names at debug).
- For messages that indicate cluster/player state changes (or any message containing relevant payload), either:
  - extract updated player state directly if shape is known, or
  - trigger a connect-state refresh (PUT) and diff snapshots.
- Emit events from snapshot diffs (below).

Be defensive:
- unknown message => debug log, no crash
- malformed payload => warn + continue
- reconnect on read/write errors

### Poll reconciliation (safety net)

Even with push primary, keep a low-frequency poll (default 5s) that fetches connect-state and diffs:

- catches missed dealer messages
- resyncs after reconnect
- makes “all in on v2” actually reliable

Push events and poll events must go through the same diff/emitter so duplicates are suppressed (same snapshot hash/no-op diff => no event).

### Watcher lifecycle

- Start watcher when daemon starts (or lazily on first successful connect client creation) for the active profile(s).
- Minimal viable behavior: watch the default/most-recently-used profile; optionally watch all profiles with valid cached auth/cookies.
- If no auth/cookies available, watcher sleeps/retries with backoff and logs at info/debug (not crash loop).

## SQLite event/store (primary)

Use SQLite as the source of truth for logged state. No JSONL requirement.

- Driver: prefer `modernc.org/sqlite` (CGO-less, easier Nix build) unless there’s a strong reason not to.
- Open pragmas: `WAL`, `synchronous=NORMAL` (or `FULL` if you want), `busy_timeout`, foreign keys on.
- Migrations on startup (simple `schema_version` table or `user_version` pragma).
- Store raw-ish payloads where useful (`json` columns) so "all data exposed" is real.

### Schema (suggested)

Keep it explicit. Adjust names if needed, but keep the data.

#### `events`

One row per detected event.

- `id` INTEGER PRIMARY KEY
- `ts` TEXT (RFC3339Nano UTC)
- `profile` TEXT
- `engine` TEXT
- `event_type` TEXT (`track.changed`, `playback.paused`, `playback.resumed`, `playback.seek`, `playback.progress`, `volume.changed`, `shuffle.changed`, `repeat.changed`, `device.changed`, `context.changed`, `queue.changed`, etc.)
- `source` TEXT (`dealer_push`, `poll`, `command`) — where we observed it
- `device_id` TEXT NULL
- `device_name` TEXT NULL
- `track_uri` TEXT NULL
- `track_id` TEXT NULL
- `track_name` TEXT NULL
- `track_artists` TEXT NULL (JSON array) / or normalized table; JSON is fine
- `album_name` TEXT NULL
- `album_uri` TEXT NULL
- `duration_ms` INTEGER NULL
- `position_ms` INTEGER NULL (position at event time)
- `from_position_ms` INTEGER NULL (seek)
- `to_position_ms` INTEGER NULL (seek)
- `seek_distance_ms` INTEGER NULL (signed: `to - from`)
- `seek_abs_ms` INTEGER NULL
- `from_value` TEXT NULL (JSON/scalar for volume/shuffle/repeat/device/context)
- `to_value` TEXT NULL
- `context_uri` TEXT NULL
- `context_type` TEXT NULL (`playlist`,`album`,`artist`,`show`,`collection`,`station`,`unknown`, etc.)
- `context_name` TEXT NULL (if known)
- `raw` TEXT NULL (JSON blob of source snapshot/message/diff; keep optional but useful for "all data exposed")

Indexes: `(ts)`, `(event_type, ts)`, `(track_uri, ts)`, `(profile, ts)`.

#### `playback_snapshots` (optional but useful)

Periodic/latest normalized snapshot for quick queries/debug.

- `id` INTEGER PRIMARY KEY
- `ts` TEXT
- `profile` TEXT
- `is_playing` INTEGER
- `shuffle` INTEGER NULL
- `repeat` TEXT NULL
- `volume_percent` INTEGER NULL
- `position_ms` INTEGER NULL
- `device_id/name/type`...
- `track_*` columns
- `context_*` columns
- `raw` TEXT (JSON)

#### `queue_snapshots`

One row per observed queue snapshot.

- `id` INTEGER PRIMARY KEY
- `ts` TEXT
- `profile` TEXT
- `source` TEXT (`dealer_push`/`poll`/`command`)
- `context_uri` TEXT NULL
- `context_type` TEXT NULL
- `context_name` TEXT NULL
- `context_url` TEXT NULL
- `current_track_uri` TEXT NULL
- `raw` TEXT NOT NULL (JSON full queue payload as seen/mapped; all data exposed)

#### `queue_items`

Expanded queue rows for querying. Store full order and also dedupe metadata.

- `id` INTEGER PRIMARY KEY
- `snapshot_id` INTEGER REFERENCES `queue_snapshots(id)`
- `ts` TEXT
- `profile` TEXT
- `position` INTEGER (0-based order in the queue as observed)
- `is_current` INTEGER
- `source_kind` TEXT (`context_next`, `explicit_queue`, `current`, `unknown`) when inferable
- `track_uri` TEXT NULL
- `track_id` TEXT NULL
- `track_name` TEXT NULL
- `track_artists` TEXT NULL (JSON)
- `album_name` TEXT NULL
- `duration_ms` INTEGER NULL
- `explicit` INTEGER NULL
- `raw` TEXT NULL (JSON per item)
- `dedupe_key` TEXT NULL (e.g. normalized `track_uri` or `uri+duration`; see below)

Indexes: `(snapshot_id, position)`, `(track_uri, ts)`, `(dedupe_key, ts)`.

## Queue capture (all data exposed)

User wants current queue exposed, including source (playlist/album/artist/etc). If queue is custom, include that queue but deduped. Want all data exposed.

### What to capture

- **Context/source** (where playback is coming from): context URI/type/name/URL when available.
  - from connect player state / mapped playback status: `context_uri`, metadata fields if present
  - from web playback status fallback (`client_playback.go` maps `context` too, if present in mapped status/model; extend model if needed)
- **Current track**.
- **Queue items** (next/up-next): from `Queue()` (`connectCommands.queue()` maps `next_tracks`, and `QueueAdd`/web queue endpoint gives queue). 
- **Prev/recently played** if connect-state exposes it (`prev_tracks`) — capture in raw snapshot; can also store rows with `source_kind='prev'` or separate table. Don’t drop it.

### Custom queue vs context queue

Spotify’s “queue” is messy:
- context playback gives next tracks from context
- manually queued tracks are “explicit queue” (user-added) and may appear differently depending on API

Plan:
- Store the full mapped queue as returned by `Queue()` in `queue_snapshots.raw` (all data exposed).
- Store expanded rows in `queue_items` preserving observed order.
- Mark `source_kind` when inferable:
  - if API/metadata distinguishes explicit queue entries, use `explicit_queue`
  - if they come from context/next tracks only, use `context_next`
  - if unknown, use `unknown` but still store rows
- “Dedupe custom queue”:
  - keep raw rows (never lose data)
  - compute `dedupe_key` (default `track_uri`; fallback `track_name+artists+duration_ms` if URI missing)
  - provide a deduped view/query in code (`SELECT ... GROUP BY dedupe_key` with min position) or a `queue_items_deduped` view in SQLite
  - if the source is an explicit/custom queue, emit/store a deduped list in snapshot metadata too (`raw` can contain both `items` and `items_deduped`)

This keeps full fidelity and also gives the user the deduped custom-queue view.

### When to snapshot queue

- On daemon startup (after first successful state fetch).
- On `track.changed` / `context.changed` events.
- On queue-related commands handled through daemon (`queue add`, maybe play).
- On periodic queue poll (lower frequency than playback poll, e.g. 15-30s) to catch external changes.
- Avoid hammering: debounce (e.g. no more than once per 2-3s unless forced).

## Event model (SQLite rows)

Minimum required events:

- `track.changed` — old/new track URI/ID/name/artists/album/duration, context
- `playback.paused` / `playback.resumed`
- `playback.seek` — includes `from_position_ms`, `to_position_ms`, `seek_distance_ms` (signed), `seek_abs_ms`, position at observation

Also emit/store (cheap from same diff):

- `volume.changed`
- `shuffle.changed`
- `repeat.changed`
- `device.changed`
- `context.changed`
- `queue.changed` (when queue snapshot fingerprint changes)

### Scrub/seek detection

Dealer/player-state updates won’t always label a seek explicitly. Detect by diffing snapshots:

- if track same and playing state same but `position_ms` jumps by more than `expected_delta + tolerance`
  - `expected_delta` ~= wall-clock delta since last snapshot (or 0 when paused)
  - tolerance e.g. 1500-3000ms
- emit `playback.seek` with:
  - `from_position_ms` = previous observed position (or previous expected position)
  - `to_position_ms` = new position
  - `seek_distance_ms` = `to_position_ms - from_position_ms` (signed; negative = scrubbed backward)
  - `seek_abs_ms` = abs(distance)

This catches manual scrubs forward/back and paused seeks.

### Dedupe/noise suppression

- Push and poll both feed the same diff engine.
- No-op diffs write nothing.
- Snapshot hash/fingerprint prevents duplicate queue snapshots/events when unchanged.
- Seek detection should ignore tiny drift; only real jumps.

## systemd integration (user-facing control plane)

No spogo subcommands for service control. Provide docs + HM module.

Example user unit (document this in README):

```ini
[Unit]
Description=spogo daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%h/.nix-profile/bin/spogo daemon --db %h/.local/state/spogo/events.db
Restart=on-failure
RestartSec=2
NoNewPrivileges=true
UMask=0077

[Install]
WantedBy=default.target
```

(Use the actual installed path in HM module; `%h/.nix-profile/bin/spogo` is just an example.)

Users manage with:
- `systemctl --user enable --now spogo`
- `systemctl --user status spogo`
- `journalctl --user -u spogo -f`

## Nix flake + Home Manager module

Add a flake that packages spogo and exposes an HM module.

### Files

- `flake.nix`
- `flake.lock` (generated)
- `nix/package.nix` (optional, can inline in flake)
- `nix/hm-module.nix` (or `modules/home-manager/spogo.nix`)

### Package

- Build Go module with `buildGoModule`.
- `pname = "spogo"; version = "0.3.1"` (or read from a single source; don’t overcomplicate).
- `src = ./.;`
- `vendorHash =` set to real hash (use `lib.fakeHash` during dev then fix).
- `ldflags` should set version/commit/date if the binary supports it (check `internal/cli/cli.go` version vars / main).
- CGO-less preferred (`modernc.org/sqlite` helps). If CGO ends up required, set build attrs accordingly.
- Install binary `spogo`.

### Flake outputs

- `packages.${system}.default = spogo;`
- `packages.${system}.spogo = spogo;`
- `apps.${system}.default = { type = "app"; program = ".../bin/spogo"; };`
- `homeManagerModules.default = import ./nix/hm-module.nix;`
- `homeManagerModules.spogo = self.homeManagerModules.default;`

Use `flake-utils` or plain each-system; either is fine. Keep it small.

### Home Manager module

`programs.spogo.enable` (bool).

Options (minimal):

- `programs.spogo.enable = mkEnableOption "spogo";`
- `programs.spogo.package = mkOption { type = types.package; default = pkgs.spogo or spogoPackage; ... };` (make usable both inside/outside flake cleanly)
- `programs.spogo.settings` or explicit options:
  - `socketPath` (default null => daemon uses default)
  - `dbPath` (default `${config.xdg.stateHome}/spogo/events.db` or `${config.xdg.configHome}/spogo/state.db`)
  - `eventsInterval` (default `"5s"`)
  - `queuePollInterval` (default `"15s"`)
  - `logLevel` (default `"info"`)
  - `extraArgs` (list of strings, default `[]`)
  - `environment` (attrsOf str, optional)

When enabled:

- `home.packages = [ cfg.package ];`
- `systemd.user.services.spogo = { ... }`
  - `Unit.Description = "spogo daemon";`
  - `Unit.After = [ "network-online.target" ];` (user units may not have network-online; `default.target`/no network dep is safer)
  - `Service.ExecStart = "${cfg.package}/bin/spogo daemon" + args;`
  - `Service.Restart = "on-failure";`
  - `Service.RestartSec = 2;`
  - `Service.Environment = [ ... ]` only as needed.
  - `Install.WantedBy = [ "default.target" ];`

The HM module should not create any `spogo daemon start` style wrappers. systemd only.

## Config/log/db paths

- Socket: `$XDG_RUNTIME_DIR/spogo/spogo.sock` (runtime dir is correct for sockets). Fallback: `~/.config/spogo/run/spogo.sock`.
- SQLite DB: default `$XDG_STATE_HOME/spogo/events.db` (fallback `~/.local/state/spogo/events.db` or `~/.config/spogo/state.db`).
- Ensure parent dirs exist with safe perms.
- DB is local-user data; no secrets stored. Still set file perms sensibly.

## Security

- Socket dir `0700`, socket `0600`; verify owner UID on accept (`SO_PEERCRED`) and reject others.
- No network exposure.
- Never log access tokens, cookies, client tokens, auth headers, or full dealer URLs with token query params.
- Do not store secrets in SQLite `raw` blobs. Raw blobs should contain playback/dealer state payloads only after redaction/filtering if needed.
- Reuse/redact patterns (`redactedDealerError` exists). Add tests for redaction.
- Daemon has same local-user trust boundary as running spogo directly, just longer-lived.

## Suggested implementation order

1. **Socket/RPC skeleton**
   - `internal/daemon` protocol/client/server.
   - `spogo daemon` command (foreground, listens, serves requests).
   - `main` tries daemon for non-daemon commands; falls back on dial failure.
   - `SPOGO_DAEMON=auto|on|off` / `--no-daemon`.

2. **Warm client reuse (speed)**
   - Manager keyed by settings/profile.
   - Inject cached `spotify.API` into `app.Context` for daemon-handled requests.
   - File mtime invalidation for config/cookies/oauth/cache.

3. **SQLite state store**
   - DB open/migrations/schema.
   - Event insert API.
   - Queue snapshot + queue item insert/query helpers (including dedupe key/view).

4. **Persistent dealer watcher (v2)**
   - Refactor dealer connect/read into reusable session/stream component.
   - Keep websocket alive, reconnect, resync state.
   - Snapshot diff -> SQLite events (`track.changed`, `playback.paused/resumed`, `playback.seek` with distance minimum).
   - Queue snapshot capture on changes/polls.
   - Poll reconciliation loop with dedupe.

5. **Nix packaging**
   - `flake.nix`, package, HM module, docs snippet.
   - Verify `nix build .#spogo` and module evaluation.

6. **Docs/tests/polish**
   - README: daemon usage, systemd example, DB schema/paths, event semantics.
   - `docs/spec.md` update for `spogo daemon` + env/flags.
   - Tests and race check.

## Tests / acceptance

### Automated

- `go test ./...` passes.
- `go test -race ./internal/daemon/...` (at least daemon package) passes.
- Unit tests:
  - protocol encode/decode NDJSON framing
  - client/server round-trip preserves stdout/stderr/exit code
  - daemon unavailable => fallback path works
  - `SPOGO_DAEMON=off` bypasses socket
  - manager cache hit/miss/invalidation
  - event diff emits track change/play/pause/seek and suppresses duplicates
  - seek detection stores signed distance + abs distance (forward/back/paused)
  - queue snapshot stores context source + full items + dedupe keys/view
  - no secret/token leakage in logs/errors/DB raw blobs
- Integration test with fake Spotify/connect servers:
  - first command warms session; second command reuses it (assert reduced auth/setup calls)
  - watcher emits DB events when fake state changes
  - queue snapshot rows are written with context and items

### Manual smoke

- `spogo daemon --db /tmp/spogo.db` runs.
- In another shell, `spogo status` is noticeably faster after warmup.
- `spogo play/pause/next/seek` works through daemon.
- Kill daemon: `spogo status` still works via fallback (slower).
- `sqlite3 /tmp/spogo.db 'select ts,event_type,track_name,from_position_ms,to_position_ms,seek_distance_ms from events order by id desc limit 20;'` shows real events.
- Queue data is inspectable: `sqlite3 /tmp/spogo.db 'select id,ts,context_type,context_uri,current_track_uri from queue_snapshots order by id desc limit 5;'`
- Queue items/dedupe inspectable: `sqlite3 /tmp/spogo.db 'select snapshot_id,position,source_kind,track_name,track_uri,dedupe_key from queue_items order by id desc limit 50;'`
- `nix build .#spogo` works; HM module enables user service.

## Notes / sharp edges

- Don’t break auth flows: `auth import/paste` are local and mutate files; daemon must notice via mtime invalidation.
- Don’t make `spogo daemon` require daemon socket client path (avoid recursion).
- Keep command parsing single-source-of-truth (Kong CLI). No separate RPC method per command.
- Dealer v2 is partially reverse-engineered territory: code must be tolerant and observable (debug logs), but never noisy by default.
- If push watcher can’t start (missing cookies/auth), daemon should still serve RPC commands that may work (and retry watcher).
- Linux-only assumptions are fine (Unix sockets, XDG runtime dir, `SO_PEERCRED`, systemd user units).
- "All data exposed" means raw JSON payloads/snapshots are stored (redacted as needed) alongside normalized columns. Don’t silently discard unknown fields from mapped state we care about; preserve raw.
