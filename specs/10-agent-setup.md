---
status: implemented
---

# Agent Setup

A guided setup, with a UI, for installing and configuring `termctl-agent` on a
machine. It covers which **folders** the agent uses and exposes, network,
security, sandboxes and pairing. Today configuration means editing
`settings.json` or knowing the flags. This spec replaces that with a first-run
wizard plus a settings screen. Both sit on the existing admin API.

> Decisions to lock in:
> - **One source of truth:** `settings.json` (`agent/internal/config`). The UI
>   reads and writes it only through the admin API over the local unix socket
>   (`GET/PUT /v1/settings`, `agent/internal/adminapi`). The UI never edits the
>   file directly.
> - **Two front ends, same API:** the macOS menu-bar app
>   ([08-macos-app.md](08-macos-app.md)) on macOS, and `termctl setup` (an
>   interactive terminal UI in `cli/`) on Linux, headless machines and over SSH.
> - **Safe defaults.** Finishing the wizard with no changes gives a working,
>   LAN-only, secure agent.

## What exists today

- `settings.json` with defaults and `Validate()` (`agent/internal/config/config.go`),
  read and written only through `GET/PUT /v1/settings` on the admin socket.
  `PUT` returns `restartRequired` for port, bind, audit folder and relay changes.
- The sandbox root must sit under a shared path (checked lexically, symlinks are
  not resolved). Space mounts are symlink-resolved and checked against a deny-list
  (see [11](11-sandbox-podman.md)).
- Every settings change is written to the audit log as `settings_change` with
  the old and new values.
- `TERMCTL_CONFIG_DIR` overrides the config folder (useful for testing a second
  agent); `--admin-socket` overrides the socket path.
- Built since:
  - `ownerStartDir` / `allowedDirs` (`agent/internal/config/config.go`), and
    `cwd` on `create_session`, canonicalised and checked against the allowed
    folders (`allowedDir` in `agent/internal/wsapi/wsapi.go`).
  - Field-level validation (`config.ValidationError`): dangerous folders are
    refused (`/`, system folders, `/Users`, `~/Library`), paths are compared in
    canonical form, and the audit folder must not overlap the sandbox folder.
  - `POST /v1/settings/validate` (dry run) and `GET /v1/fs/list`
    (`agent/internal/adminapi/adminapi.go`). `PUT /v1/settings` returns the
    field errors.
  - The `termctl setup` TUI in `cli/internal/setup`: wizard, `--show`,
    `set key=value`.
- Not built: a first-run wizard in the macOS app. Its Settings window covers
  the same settings ([08](08-macos-app.md)).

## Folders the user can specify

| Setting | Purpose | Default | Exists today? |
|---------|---------|---------|---------------|
| **Start folder** (`ownerStartDir`) | Working directory for new owner shells | `$HOME` | Yes |
| **Per-session folder** | A client can pick the start folder when opening a terminal (`cwd`, from the allowed folders) | off | Yes (agent); client pickers pending |
| **Allowed folders** (`allowedDirs`) | Folders a client may choose as the start folder | `[ownerStartDir]` | Yes |
| **Sandbox root** (`sandboxRoot`) | Where each space's persistent home lives (`<root>/<space>/home`) | `~/TermctlSpaces` | Yes |
| **Shared paths** (`sharedPaths`) | Host paths the Podman machine can see; space mounts must be under them | `/Users` | Yes |
| **Space mounts** | Host folders exposed inside a space at `/mnt/<name>`, read-only or read-write | none | Yes (`spaces.Mount`) |
| **Audit folder** (`auditDir`) | Audit log and session recordings | `<configDir>` | Yes |
| **Config folder** | Where `settings.json`, keys, certs and the admin socket live | OS default | Flag/env only. The UI shows it and doesn't edit it. |

Validation, done in the agent so it can't be bypassed from any UI:

- Paths are resolved to absolute, canonical paths (symlinks resolved), must
  exist (or are created on confirm), and must be owned or readable by the agent user.
- Refuse obviously dangerous choices, or warn with an explicit confirm: `/`,
  system folders, the config folder, and the audit folder as a mount.
- Space mounts and the sandbox root must sit under a shared path (already
  enforced for spaces; the UI shows the reason inline).
- **A start folder is not a jail.** An owner shell runs as the host user and
  can `cd` anywhere. The UI says so plainly, and offers a **space** (Podman
  sandbox, [11-sandbox-podman.md](11-sandbox-podman.md)) when the user
  actually wants to confine a session to a folder.
- Every settings change is written to the audit log (who, old → new).

## Setup wizard (first run)

1. **Welcome.** Explains what the agent does and that it's LAN-only by default.
2. **Folders.** Start folder and allowed folders (native folder picker on macOS;
   path entry with tab-completion in the TUI).
3. **Network.** Port (default 7681) and bind interface (all interfaces or a
   chosen IP). Shows the firewall prompt the user should expect on macOS.
4. **Sandboxes (optional).** Detect Podman (`GET /v1/podman`). If present,
   offer to start the machine, build the space image, and set the sandbox root
   and shared paths. If absent, link to install instructions and let the user
   skip.
5. **Logging.** Audit folder, retention (default 90 days), whether to record
   owner sessions, and whether to log file reads.
6. **Remote access (optional).** "Reachable from anywhere" toggle: sets
   `relayEnabled` + `relayURL` ([09-remote-tunnel.md](09-remote-tunnel.md)).
   Off by default.
7. **Pair a phone.** QR + 6-digit code, the same as the menu-bar popover today.
8. **Summary.** Shows every choice, then Finish. Settings are applied through
   the admin API and the agent restarts only the parts that need it.

The wizard can be run again at any time. Afterwards the same sections appear as
tabs in **Settings**.

## Settings screen (after setup)

Tabs: **General** (folders, network) · **Sandboxes** (Podman health, spaces
list, mounts, limits) · **Users & devices** (users, paired devices, revoke) ·
**Sessions** (live sessions, kill) · **Audit** (query, verify chain, recordings)
· **Remote**. Each tab maps onto the existing `/v1/*` admin routes.

## Required agent changes

- Config: add `ownerStartDir` and `allowedDirs` to `Settings` with defaults and
  validation.
- PTY host: use `ownerStartDir` (or the requested `cwd` if it is under
  `allowedDirs`) instead of hard-coded `$HOME`.
- Protocol: optional `cwd` on `create_session` ([05-protocol.md](05-protocol.md)).
  The agent rejects paths that aren't allowed, with a clear error.
- Admin API: `GET /v1/settings/validate` (dry-run) so the UI can show errors
  before saving. Add `GET /v1/fs/list?path=` for the TUI folder browser,
  limited to directories.
- An audit event for every settings change (done: `settings_change`).

## Non-goals

- A web-based admin UI exposed on the network. Admin stays on the local socket.
- Editing the config folder location from the UI.

## Milestones

- **S1:** config fields + validation + audit events (done); PTY start folder
  (not yet).
- **S2:** macOS wizard + settings window (SwiftUI) over the admin socket.
- **S3:** `termctl setup` TUI for Linux/headless.
- **S4:** per-session folder picker on the phone (`cwd` on `create_session`).

See also: [02-host-agent.md](02-host-agent.md) · [08-macos-app.md](08-macos-app.md)
· [11-sandbox-podman.md](11-sandbox-podman.md) · [docs/security/hardening.md](../docs/security/hardening.md)
