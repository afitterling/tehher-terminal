---
status: implemented
---

# macOS Client App

A Mac app for **connecting to** a termctl host, the desktop counterpart of the
iPhone app ([03-iphone-app.md](03-iphone-app.md)). Not to be confused with the
host app ([08-macos-app.md](08-macos-app.md)), which runs on the Mac being
shared and administers it.

| App | Runs on | Role |
|-----|---------|------|
| Agent + host app (`agent/`, `macos/`) | the shared Mac | host, admin, audit |
| iOS client (`ios/`) | iPhone/iPad | owner or guest client |
| **macOS client** (this spec) | any other Mac | owner or guest client |
| `termctl-guest` CLI | any Mac/Linux terminal | guest client (exists) |

> Decisions to lock in:
> - **One codebase with the iOS client.** Add a macOS target to the iOS
>   XcodeGen project and share the protocol, connection (LAN and relay), host
>   store and SwiftUI screens. SwiftTerm has a native macOS `TerminalView`.
>   Platform differences stay in small `#if os(macOS)` files.
> - **Same behaviour as iOS:** owner pairing (code or QR from a file/camera),
>   guest login, the mandatory recording notice, "● Recorded" badge, spaces
>   list for guests, `session_closed` reasons, relay access with fingerprint
>   pinning.

## Features

- **Discover:** Bonjour browse (`NWBrowser`, `_termctl._tcp`) plus manual
  entry: host:port, or relay URL + host id, with the fingerprint.
- **Connect:** owner token or guest login, stored in the Keychain per host.
- **Terminal windows:** one window or tab per session (native macOS tabs),
  hardware keyboard, copy/paste, resize → `resize`, font size ⌘+/⌘−.
- **Guests:** open sessions only in granted spaces; the consent sheet appears
  before the first session.
- **Relay:** the same transport as iOS — TLS to the agent's pinned
  certificate inside the relay frames (`d<seq> <base64>`, reordered by seq);
  see [05-protocol.md](05-protocol.md) and [09-remote-tunnel.md](09-remote-tunnel.md).

## Non-goals

- Admin features (they live in the host app and are only reachable on the
  host's own admin socket).
- Being a host: a Mac that should be reachable runs the host app instead.

## Build

- XcodeGen: new target `TermctlMac` in `ios/project.yml` (or a sibling
  project referencing the shared sources), macOS 13+, App Sandbox with
  outgoing network client and local network entitlements, Bonjour keys in
  Info.plist.
- Starts once the iOS relay/guest work (S4) has landed, to avoid editing the
  same files in parallel.

## Implementation

- Target `TermctlMac` in `ios/project.yml`; macOS-only UI in `ios/MacSources/`:
  - `TermctlMacApp.swift`: main window, one window per session, font menu
  - `ConnectionStore.swift`: hosts, connections, `termctl://join` / `pair` handling
  - `MacRootView.swift`: sidebar, "Open Invite Link…", "Add Host…"
  - `MachineDetailView.swift`: sign-in, consent sheet, sessions, new-session sheet
  - `SessionWindow.swift`: SwiftTerm macOS terminal
- Shared with iOS: `Protocol.swift`, `AgentConnection.swift`, `Relay/*`,
  `SavedHosts.swift`, `PairingQR.swift`, `Keychain.swift`, `Discovery.swift`.
- Owners get "New Terminal" (⌘T) and "New Sandboxed Terminal or Folder…"
  (⇧⌘T), which send `space` / `cwd`.
- Build: `cd ios && xcodegen && xcodebuild -scheme TermctlMac -destination 'platform=macOS' -skipPackagePluginValidation build`.

## Verification

- It builds with zero errors and warnings (signed, App Sandbox). The iOS
  target still builds and its 10 unit tests pass.
- **Live test** (`ios/MacTests/LiveAgentTests.swift`, skipped unless the
  `TEST_RUNNER_TERMCTL_LIVE_AGENT*` variables are set): the app's real
  connection code ran against a real agent and a Podman space, over
  `localhost` and the LAN name:
  - a wrong password is refused;
  - guest login and consent work;
  - a session opens in the space, runs a command as user `space`, and closes.

  The agent's audit chain verified, and the recording contains the command.
- Opening an invite link in the app pins the host and connects.
- **Not verified:**
  - GUI interaction (typing, sheets, windows), because it can't be automated here;
  - the relay path from the Mac.
- **Known issues:**
  - Connecting to the literal `127.0.0.1` aborts, while `localhost` works.
  - macOS may show a Local Network permission prompt on first use.

## Milestones

- **C1 (done):** the macOS target builds with shared sources; LAN owner sessions.
- **C2 (done):** guest login, consent, spaces, recorded badge.
- **C3 (done, relay not live-tested from the Mac):** relay transport, manual
  host entry, invite links, one window per session.

See also: [01-overview.md](01-overview.md) · [03-iphone-app.md](03-iphone-app.md)
· [08-macos-app.md](08-macos-app.md)
