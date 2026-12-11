---
title: Daemon
description: "Optional per-user daemon: warm Spotify clients, a Unix socket, and SQLite playback events."
---

# Daemon

`spogo daemon` is an optional long-lived per-user process. It keeps Spotify clients and the
Connect dealer websocket warm, so normal `spogo ...` commands skip auth and client setup, and it
records compact playback events into SQLite.

The daemon is foreground-only. systemd (or another supervisor) is the control plane; there are no
`start` / `stop` / `status` / `restart` subcommands.

## Running

```bash
spogo daemon
```

Flags:

| Flag | Env | Default | Purpose |
| --- | --- | --- | --- |
| `--socket <path>` | `SPOGO_SOCKET` | `$XDG_RUNTIME_DIR/spogo/spogo.sock` | Unix socket. |
| `--db <path>` | `SPOGO_DB` | `<config-dir>/spogo/events.db` | SQLite database, beside spogo's auth storage. |
| `--log-level <level>` | `SPOGO_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `--idle-exit <dur>` | `SPOGO_IDLE_EXIT` | `0` | Exit after this long with no clients. `0` disables. |

Normal commands route through the daemon automatically when its socket exists:

- `SPOGO_DAEMON=auto` (default): try the daemon, fall back to direct mode.
- `SPOGO_DAEMON=off` or `--no-daemon`: always run direct.
- `SPOGO_DAEMON=on`: require the daemon; fail if it is unreachable.

Auth, config, profiles, and output are identical in both modes. The daemon forwards argv,
executes the same Kong command tree, and returns the same stdout/stderr and exit codes.

The socket listener is local-only (Unix domain socket, owner UID checked via `SO_PEERCRED`).
There is no TCP listener.

## No polling

The daemon has no playback or queue timers. State changes are push-driven:

1. It keeps a persistent Spotify Connect dealer websocket open.
2. A dealer notification kicks one `connect-state` fetch, debounced to coalesce bursts.
3. A command routed through the daemon also kicks a fetch after it completes.
4. On startup or reconnect it performs one baseline fetch, then diffs subsequent pushes.

Engines without a dealer stream (for example `--engine web`) still log state whenever a command
runs, but receive no unsolicited updates. Nothing polls Spotify in the background.

## Database

The database lives next to spogo's config and cookies by default:
`~/.config/spogo/events.db` (or `$XDG_CONFIG_HOME/spogo/events.db`). It uses WAL mode and contains
three tables:

- `events` — discrete transitions: `track.changed`, `playback.resumed`, `playback.paused`,
  `playback.seek`, `volume.changed`, `shuffle.changed`, `repeat.changed`, `device.changed`,
  `context.changed`.
- `playback_snapshots` — compact state written only when the baseline is taken or an event fires:
  playing/paused, shuffle/repeat, volume, position, device identifiers, current track/context URIs.
- `queue_context` — written only when the current track or context changes: context URI/type/name/
  URL plus the current track URI.

Queue contents are never stored, and neither is data that can be fetched from Spotify later
(track/artist/album names, images, audio features, lyrics, listening history). Duplicate pushes
with unchanged state write nothing.

`playback.seek` uses a two-second tolerance. Some clients omit position in partial Connect pushes
(`position_as_of_timestamp` arrives as `0`); a missing position is treated as unknown, not a seek.

## systemd user service

```ini
# ~/.config/systemd/user/spogo.service
[Unit]
Description=spogo daemon

[Service]
Type=simple
ExecStart=%h/.nix-profile/bin/spogo daemon
Restart=on-failure
RestartSec=2
NoNewPrivileges=true
UMask=0077

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now spogo
systemctl --user status spogo
journalctl --user -u spogo -f
```

If no `--db` or `--socket` is passed, the daemon uses the defaults above.

## Nix flake and Home Manager

The repository ships a flake with `packages.<system>.spogo`, an overlay, and a Home Manager module.

```nix
{
  inputs.spogo.url = "github:kk-spartans/spogo";

  # Home Manager
  programs.spogo = {
    enable = true;
    # package = inputs.spogo.packages.${pkgs.system}.spogo;
    # dbPath = null;       # null uses <config-dir>/spogo/events.db
    # socketPath = null;   # null uses $XDG_RUNTIME_DIR/spogo/spogo.sock
    # logLevel = "info";
    # extraArgs = [];
    # environment = { };
  };
}
```

Import the module with `inputs.spogo.homeManagerModules.default`. It installs the package and a
`systemd.user.services.spogo` unit with `Restart=on-failure`. It does not create daemon control
wrappers.

Outside Home Manager:

```bash
nix build .#spogo
nix run .#spogo -- status
```
