---
status: implemented
---

# Remote Control Terminal — Spec

## Goal

From an iPhone app, discover every computer on my local network that is
running the host agent, open terminal sessions on them, see live output, and
type back — as if I were sitting at that machine's keyboard.

> Decisions locked in:
> - **iPhone app:** Native SwiftUI app (built in Xcode).
> - **Terminal model:** Spawn *new* shell sessions through the app (tap `+`
>   for a new terminal). Not attaching to pre-existing desktop windows.
> - **Scope:** Several machines (Macs + Linux). The app lists all of them.
> - **Network:** Local network (LAN) is the default and privacy anchor.
>   (Revised: an opt-in **Cloud Connect** mode — `07-cloud-connect.md` — and an
>   opt-in **remote tunnel** through an AWS relay — `09-remote-tunnel.md` — were
>   added later.)
> - **Users:** the owner pairs their own devices; the owner can also grant
>   **guests** access to Podman sandboxes ("spaces") on the Mac, with full
>   audit logging (`11-sandbox-podman.md`, `12-guest-access-and-audit.md`).

## Is it feasible?

Yes, fully. This is a standard architecture:

- The "see live output + type back" part is a **PTY (pseudo-terminal)** piped
  over a **WebSocket**. This is exactly what `ttyd`, VS Code's terminal,
  Termius, and Blink Shell do.
- The "list terminals on my local network automatically" part is **Bonjour /
  mDNS** service discovery — the same mechanism AirPlay, AirDrop, and printers
  use. Apple gives you first-class APIs for it on iOS (`NWBrowser`).
- A mature SwiftUI terminal-emulator library already exists
  (**SwiftTerm**), so you don't have to write a VT100 emulator.

No jailbreak, no private APIs. The only friction is Apple's code-signing for
installing on a physical iPhone (see `04-prerequisites.md`).

## The flow (what the user experiences)

1. Open the app on the iPhone (on the same Wi‑Fi).
2. App shows a list of computers found on the LAN ("Alex-MacBook",
   "linux-server", …), each advertised via Bonjour.
3. Tap a computer → see its open sessions, or tap `+` to spawn a new shell.
4. A live terminal appears (SwiftTerm). Output streams in real time.
5. Type on the iOS keyboard → keystrokes travel to the Mac's shell → output
   comes back. Resize, scrollback, Ctrl/Esc/arrow keys all work.

## High-level architecture

```
  ┌─────────────────────────┐         LAN (Wi-Fi)         ┌──────────────────────────┐
  │ iPhone / Mac client app │                             │  Mac / Linux machine     │
  │                         │                             │                          │
  │  ┌───────────────────┐  │   1. Bonjour discovery      │  ┌────────────────────┐  │
  │  │ Discovery         │◄─┼─────  _termctl._tcp  ───────┼─►│ Host Agent (daemon)│  │
  │  │ (NWBrowser)       │  │                             │  │                    │  │
  │  └───────────────────┘  │   2. WSS connect + pair     │  │  - mDNS advertise  │  │
  │  ┌───────────────────┐  │ ─────────────────────────►  │  │  - WebSocket server│  │
  │  │ Session list /    │  │                             │  │  - PTY spawner     │  │
  │  │ SwiftTerm view    │◄─┼──  3. PTY bytes (binary) ───┼─►│  - auth / pairing  │  │
  │  └───────────────────┘  │      keystrokes / resize    │  └─────────┬──────────┘  │
  └─────────────────────────┘                             │            │ fork+exec   │
                                                          │      ┌─────▼─────┐       │
                                                          │      │  shell    │       │
                                                          │      │ (zsh/bash)│       │
                                                          │      └───────────┘       │
                                                          └──────────────────────────┘
```

Pieces:

1. **Host Agent** — a small daemon you install on each computer you want to
   control. See `02-host-agent.md`.
2. **iPhone App** — the SwiftUI client. See `03-iphone-app.md`.
3. **macOS host app** — the agent with a UI: menu bar, settings, spaces,
   guests, audit and replay. See `08-macos-app.md`.
4. **macOS client app** — connect to a host from another Mac (shares code
   with the iPhone app). See `13-macos-client.md`.
5. **Relay** (optional) — AWS API Gateway WebSocket relay for access from
   outside the LAN. See `09-remote-tunnel.md`.
6. **CLIs** — `termctl share` (share the current terminal, `cli/`) and
   `termctl-guest` (guest client, `agent/cmd/termctl-guest`).

They speak a small protocol over a TLS WebSocket. See `05-protocol.md`.

## What you need (short version)

- A Mac with **Xcode** (to build the iOS app) + an **Apple ID** (free tier is
  enough for personal use; $99/yr Developer Program removes the 7‑day re-sign
  limit).
- The **host agent** running on each computer (a single binary — Go
  recommended, Node alternative).
- All devices on the **same LAN / Wi‑Fi** with mDNS allowed (most home
  networks; some corporate/guest networks block it) — or the optional relay.
- For guest sandboxes: **Podman** with a running `podman machine`.

Full list and gotchas in `04-prerequisites.md`.
