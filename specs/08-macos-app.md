---
status: implemented
---

# macOS Host App ("Termctl Host") — agent with UI

## Goal

The admin console for the Mac being shared (the **host**). Connecting *to*
another machine is the job of the clients: [03-iphone-app.md](03-iphone-app.md)
and the macOS client [13-macos-client.md](13-macos-client.md).

It runs and supervises `termctl-agent`, lets the owner pair their phone, and
lets them open **spaces** (Podman sandboxes) for **guest users**, grant them,
and review the audit log and replay recorded guest sessions. It is the
UI for [10-agent-setup.md](10-agent-setup.md) (settings),
[11-sandbox-podman.md](11-sandbox-podman.md) (spaces) and
[12-guest-access-and-audit.md](12-guest-access-and-audit.md) (users and audit).

## How it talks to the agent

- It launches the bundled agent binary as a child process with `--emit-status`
  and reads the one-line `TERMCTL_STATUS {json}`: host, port, fingerprint,
  pairing code and `adminSocket` (`agent/cmd/termctl-agent/main.go`).
- Everything else goes through the **admin API**: HTTP+JSON over the unix
  socket `<configDir>/admin.sock` (mode `0600` in a `0700` folder), which only
  the Mac user can open. The routes are in `agent/internal/adminapi/adminapi.go`:
  - `/v1/status`, `/v1/pairing`, `/v1/settings`
  - `/v1/podman` and `/v1/podman/*`
  - `/v1/spaces` and `/v1/spaces/{id}` (plus `start`/`stop`)
  - `/v1/users` and `/v1/users/{name}` (plus `password`)
  - `/v1/devices`, `/v1/sessions`
  - `/v1/audit`, `/v1/audit/verify`, `/v1/recordings`
- The app never edits the agent's JSON files directly. The agent validates
  everything and writes an audit entry for every admin change.

## Scope

### Menu bar (built)
- Start/stop the agent, quit. The agent starts with the app and is launched
  with `--exit-with-parent`, so it also stops if the app crashes; quitting the
  app or SIGTERM stops it cleanly.
- Pairing code and the `termctl://pair?host&port&fp&code[&relay&hid]` QR,
  shown only while a pairing window is open, with a countdown. "New pairing
  code" (`POST /v1/pairing`) opens a 10-minute window (the startup code expires
  after 15 minutes and after one pairing).
- Remote (relay) online indicator; "Open Spaces & Audit…" and "Settings…".

### Settings window (⌘,) — built
Tabs backed by `GET/PUT /v1/settings`:
- **General:**
  - port and bind address;
  - launch at login (`SMAppService`);
  - guest access on/off (kill switch).
- **Sandbox:**
  - sandbox folder (`sandboxRoot`), chosen with an `NSOpenPanel`;
  - podman-shared paths;
  - default CPU/memory/pids/network limits.
- **Guests:** token lifetime, idle timeout, max sessions per space, and the
  consent notice text.
- **Logging:** audit folder, retention in days, record owner sessions.
- **Podman:**
  - binary path and connection name;
  - space image;
  - start the machine together with the agent.
- **Remote:** relay on/off, relay URL, and the host id and relay status from
  `/v1/status`.

The agent reports `restartRequired` when a change needs a restart (port, bind,
audit folder, relay), and the app offers to restart the agent.

### Spaces & audit window — built
Sidebar sections:
- **Spaces:** create or edit (id, name, image, limits, network toggle, mounts
  picked with `NSOpenPanel` plus a read-only/read-write toggle), start, stop,
  delete, reveal the home folder in Finder, and a live state badge. Mounts are
  read-only by default; switching one to read-write asks for confirmation.
- **Users:** create a user with a password, reset the password, enable or
  disable, grant spaces, set an access window (from/until), and a note.
- **Devices:** paired owner devices and guest tokens, with revoke.
- **Live:** active sessions (who, space, IP, started, idle) with a kill button.
- **Audit:**
  - filterable table (type, space, actor, text, time) with paging;
  - "Verify chain" button;
  - opening a `session_end` entry replays its recording.
- **Replay:** plays an asciicast recording from `/v1/recordings` in SwiftTerm's
  macOS `TerminalView`, with speed control.
- **Podman onboarding:**
  - detect `podman` and the machine state (`GET /v1/podman`);
  - offer to start the machine and build the space image;
  - explain rootful vs. rootless.

## Implementation

`macos/Sources/`: `UnixHTTP.swift` (POSIX unix-socket HTTP/1.1 client with
chunked + gzip), `AdminModels.swift` (Codable mirrors of the Go types),
`AdminClient.swift` (every `/v1` route), `AppModel.swift` (shared state, 3 s
status polling), `SettingsView.swift`, `AdminWindow.swift`, `SpacesView.swift`,
`UsersView.swift`, `AuditView.swift`, `ReplayView.swift`, plus the existing
`AgentController.swift`, `MenuContent.swift`, `QRCode.swift`.
`TERMCTL_ADMIN_SOCKET` overrides the socket path (and is passed to the bundled
agent) for testing with `TERMCTL_CONFIG_DIR`.

Verified: `make build` with zero errors/warnings; a smoke test of the real
client code against a test agent (status, pairing, settings round-trip on all
keys, podman health, spaces/users CRUD, devices, sessions, audit incl. chunked
responses, paging and verify, recordings 403 outside the folder); app launch
spawns the agent and SIGTERM stops both. Not yet verified: replay of a real
recording in the SwiftTerm view, and a click-through of every window.

Wanted agent changes: a recording path per live session in `/v1/sessions`;
a streaming/async `build-image` (today one request can block 15 min).

## Build

XcodeGen (`macos/project.yml`, macOS 13+, `LSUIElement`, hardened runtime, no
App Sandbox, because the app has to spawn the agent and podman). A post-build
script runs `go build` on the agent into `Contents/Resources`. There are
`make generate|build|run|dmg` targets.

## Open questions

- Should the app keep supervising the agent as a child, or install a
  LaunchAgent so the agent runs without the app?
- Notarisation and distribution (DMG vs. Mac App Store — the App Sandbox rules
  out the Store today).
- Should guest invites (host, fingerprint, relay host id, username) be shared
  as a QR or a link?
