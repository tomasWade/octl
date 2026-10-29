# octl — opencode Session Manager

English | [中文](README.md)

[![CI](https://github.com/tomasWade/octl/actions/workflows/ci.yml/badge.svg)](https://github.com/tomasWade/octl/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A terminal TUI + daemon for browsing and managing your local [opencode](https://opencode.ai) **v2** sessions — real-time status, remote permission approval, favorites and daily digests. SQLite is only ever opened read-only.

octl gives you a single terminal view of every opencode session on your machine: what's running, what's waiting for a permission reply, what errored out, and what you actually got done today — and with v2 you can **approve waiting permissions remotely from octl**, so agents never sit idle waiting for you.

> **On opencode v1?** The v1-only line is frozen at [v1.0.0](https://github.com/tomasWade/octl/tree/v1.0.0) (doc snapshot in [docs/v1/](docs/v1/)). Since the v2 rewrite, this repo's main branch supports opencode v2 only (verified against v2.2.0).

## ✨ Features

- **📡 Direct feed from the opencode v2 shared server** — the daemon auto-discovers the local opencode background service (`service.json`) and subscribes to its live event stream: BUSY / IDLE / RETRY / ERROR / PERMISSION (waiting on a tool approval or an agent question) / ARCHIVED refresh in seconds — no plugins needed
- **🟡 Remote permission approval (new in v2)** — when an agent waits on a tool permission, press `a` in the TUI to approve (`once`) or `A` to reject, from anywhere; the agent resumes immediately
- **🖥 Terminal TUI console** — a project/session tree with multi-select batch delete / export, favorites (★ persisted), create / fork / send message — all routed through the daemon via the opencode CLI
- **📅 Daily raw digest** — `octl report` writes a mechanical fact layer on demand (active lines + user-message skeletons) for skills / agents to narrate (see a full consumer example in [examples/skills](examples/skills/六耳/SKILL.md)); the full history of deleted sessions is preserved by the shadow archive
- **🔒 Safe** — SQLite opened read-only via `?mode=ro`; deletions go through `opencode session delete` (v2 server cascades children natively), never direct DB writes

## 🚀 Quick Start

```bash
go install github.com/tomasWade/octl@latest
octl --daemon &                                     # start the daemon (ad-hoc; dies with this terminal — see "Keeping the daemon running")
octl                                                # open the TUI
```

Requirements: Go 1.25+ if you build via `go install` or from source (not needed for prebuilt binaries); existing opencode **v2** data on the machine (`~/.local/share/opencode/opencode.db`). `go install` puts `octl` into `$(go env GOPATH)/bin` (usually `~/go/bin`) — make sure that directory is on your `PATH`.

No opencode plugins are needed — the daemon subscribes directly to the opencode v2 shared server's event stream. When the server isn't running (nobody using opencode), the daemon degrades to a database snapshot mode; the TUI status bar shows the server connection state and live events resume automatically once opencode starts.

## 💬 Example Output

<details>
<summary><code>octl query snaps</code> — live status of every session</summary>

```text
🔵 BUSY  refactor auth module    myproj    13s  abc123def456...
🟢 IDLE  fix login timeout       myproj    14s  f9964bbacffe...
🟡 ASK   data migration script   myproj    5m   f8bc4b454ffe...
⚪ IDLE  write weekly report     other     2h   f8c16b5d2ffe...
```

</details>

<details>
<summary><code>octl query daily --json</code> — time-window activity aggregate (for scripts / skills)</summary>

```json
{
  "daily": {
    "projects": [
      {
        "name": "myproj",
        "newSessions": [{ "title": "add e2e tests", "timeCreated": 1757088000000 }],
        "activeSessions": [
          {
            "title": "refactor auth module",
            "msgCount": 42,
            "firstUserExcerpt": "Split the auth middleware into its own module, start with the dependencies…",
            "lastAssistantExcerpt": "Split complete, all tests pass…"
          }
        ],
        "archivedSessions": [],
        "sessionCostSum": 1.24
      }
    ],
    "zombies": [],
    "stuckStates": [{ "sessionId": "ses_f8bc4b454", "status": "PERMISSION" }]
  }
}
```

</details>

<details>
<summary><code>octl report</code> — the <code>daily/2026-09-05.raw.md</code> digest</summary>

```markdown
<!-- stats: {"from":1757068800000,"to":1757155200000,"projects":1,"active":6,"messages":87} -->
# 2026-09-05

## myproj

### refactor auth module (ses_abc123def)
- messages: 42 | window: 09:12–18:40 | cost: $1.24
- first: Split the auth middleware into its own module, start with the dependencies…
- last: Split complete, all tests pass…

#### User message skeleton
- 09:12 Split the auth middleware into its own module, start with the dependencies
- 10:40 Middleware split done, add e2e tests
- 16:05 CI broke one case, take a look
```

</details>

## ⚙️ How it works

octl has one **daemon** (the single data center: reads, state derivation, management ops) plus render-only clients (TUI / query / action CLIs) that receive complete `ViewMsg` pushes over a Unix socket.

```
opencode v2 shared server ──SSE events + REST──▶ octl daemon ◀──read-only── SQLite
                                                  │ ViewMsg (Unix socket)
                                          octl TUI │ octl query / report / delete / …
```

The daemon's live layer subscribes to the opencode v2 server's event stream (`session.execution.*`, `permission.*`, `form.*` — 21 whitelisted types); the content layer (session tree, messages, digest skeletons) reads the SQLite v2 schema read-only. The two complement each other: when the server is down, the content layer keeps working.

## Starting up

1. Start the daemon (foreground; supervise it with systemd/supervisor):

   ```bash
   octl --daemon
   ```

2. Start the TUI (default):

   ```bash
   octl
   ```

The TUI connects to `~/.local/share/octl/octl.sock`. If the daemon isn't running, the TUI shows `🔴 OFFLINE` and reconnects with exponential backoff (250ms first try, capped at 5s).

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--daemon` | `false` | Run the daemon service (foreground) |
| `--tui` | `false` | Run the TUI explicitly (default) |
| `--version` | `false` | Print version and exit |
| `--socket` | `~/.local/share/octl/octl.sock` | Unix socket path |
| `--refresh-time` | `5` | Deprecated; refresh is daemon-push driven |
| `--retention-days` | `180` | Shadow archive retention in days (`0` = keep forever) |

Subcommands: `query`, `report`, and the action commands `delete` / `create` / `fork` / `send` / `purge` (below).

## One-shot queries (octl query)

```bash
octl query snaps                          # live status of every session (supervisorctl-style table)
octl query sessions                       # project/session tree (with aggregated root status)
octl query messages <sessionId>           # conversation content; fuzzy session-id match
octl query daily                          # activity aggregate for a time window (default: today)
```

Add `--json` for machine-readable output. Exit codes: `0` success, `1` runtime error, `2` usage error; stdout carries results only.

**Fuzzy matching**: session-id arguments match as case-insensitive substrings (with or without the `ses_` prefix); a unique hit executes, multiple hits list candidates, zero hits fail.

**`--nums` message selector** (messages only, default `0`): `1`/`2` count from the head, `0` takes the last (default), `-1`/`-2` from the tail, `3-5`/`4--2` ranges (descending auto-swaps), `1,3,-1` comma lists, `all` for the full conversation; out-of-range indexes clamp.

**`daily` windows**: default is today (local calendar day); `--date 2026-09-04` for a single day (mutually exclusive with `--from/--to`); `--from` alone works (`--to` defaults to now); time formats `2026-09-04` / `2026-09-04T14:00` / `2026-09-04 14:00`.

## Action commands (octl delete / create / fork / send)

```bash
octl delete <sessionId>...        # delete sessions (batch, fuzzy match; v2 server cascades children)
octl create <message>             # create a session with an initial message
octl fork <sessionId> <message>   # fork a session with a new message
octl send <sessionId> <message>   # send a message to an existing session
```

- Batch deletes resolve every input first (any ambiguity fails the whole batch).
- TTY deletes confirm with `[y/N]`; `--yes` skips (non-TTY executes directly).
- `--dir` defaults to the current directory for `create`; for `fork`/`send` the daemon fills in the session's own working directory (v2's `opencode run` has no `--dir` flag — directories travel via the process working dir).
- `create`/`fork`/`send` return as soon as the process is started; watch progress with `octl query snaps`.

## Daily digest (octl report)

```bash
octl report                          # today (overwrite)
octl report --date 2026-09-04        # backfill a day
octl report --from 2026-09-01        # range window (file named after the start date)
```

Writes `<date>.raw.md` under `~/.local/share/octl/daily/` — a mechanical fact layer (per-session metadata + user-message skeletons + a machine-readable stats comment) for skills/agents to narrate. Deleted sessions remain fully readable via the shadow archive (`octl query messages` on a deleted line returns its full history marked `[deleted]`); `octl purge` is the only true-deletion exit (default retention 180 days).

## The daemon

The daemon listens on `~/.local/share/octl/octl.sock` and:

1. Full-syncs the SQLite database (v2 schema) at startup to derive initial states
2. Discovers the opencode v2 shared server (`~/.local/state/opencode/service.json`), subscribes to its SSE stream (21 whitelisted event types; high-frequency deltas excluded), and compensates BUSY/ASK states via the active-sessions and pending-permission APIs on (re)connect
3. Re-syncs the DB every 30 s as an event-loss safety net (PERMISSION/ERROR states are exempt from takeover)
4. Pushes complete `ViewMsg`s (projects / sessions / stats / favorites / serverOnline) to subscribers
5. Executes management actions (delete / export / create / fork / send / favorite / unfavorite / purge / permissionReply); favorites persist to `~/.local/share/octl/state.json`
6. Mirrors everything into the shadow archive (watermark increments + targeted reconciliation + deletion markers)

### Keeping the daemon running (systemd user service)

```bash
mkdir -p ~/.config/systemd/user
cp scripts/octl.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now octl
```

Logs: `journalctl --user -u octl -f`. Adjust `ExecStart` if the binary isn't in `~/go/bin`.

## Views & keys

| Key | View | Purpose |
|-----|------|---------|
| `1` | 📋 **Manage** | project/session tree with management ops |
| `2` | ⭐ **Favorites** | favorited sessions |
| `3` | ❓ **Help** | key reference |
| `Tab` / `Shift+Tab` | — | cycle views |

Manage keys: `j`/`k`/arrows move, `h`/`l` fold, `Space` multi-select, `d` delete, `e` export, `m` read conversation, `n` create/fork, `s` send, `f` favorite — and **`a` approves a waiting permission (`once`), `A` rejects it** (cursor on a 🟡 ASK session).

Status icons: 🔴 ERROR · 🟡 ASK (permission wait or agent question) · 🟠 RETRY · 🔵 BUSY · ⚪ IDLE · ◯ UNKNOWN · — ARCHIVED.

## Safety

| Property | Detail |
|----------|--------|
| Read-only DB | opened via `?mode=ro`; SQL writes rejected at the driver level |
| CLI deletions | via `opencode session delete` (server-side cascade) — never direct writes |
| Confirmations | destructive ops confirm before running |
| Loopback only | talks to `127.0.0.1` opencode server only; no external traffic |
| Source files untouched | project deletion clears DB rows only |

## Build & test

```bash
go build -o octl .
go test ./...    # full unit suite (temp SQLite + shared v2 fixtures)
```

## FAQ

**Why not opencode's built-in session list?** octl aggregates live status across *all* projects — which agents are stuck on permissions, which errored, which went idle — plus batch management, remote permission approval, and daily digests; the built-in view only covers the current instance and has no history.

**daemon logs "sse subscribe rejected: status 400"?** An opencode upgrade changed the event-type enum (e.g. `retry.scheduled` was renamed to `session.retry.scheduled` in v2.2). The error log prints the server's expected enum — update the `sseEventTypes` whitelist in `internal/daemon/occlient.go` accordingly.

## Known limitations

- The TUI needs the daemon; without it, only the offline banner shows.
- `--refresh-time` is accepted but inert; refresh is fully push-driven.
- Forks don't carry `parent_id` in v2 (`fork_session_id` instead); the tree renders forks as independent roots, matching the official semantics.
