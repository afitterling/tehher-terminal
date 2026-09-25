---
status: in-progress
---

# Build Roadmap

Ordered so you get something working end-to-end fast, then harden it. Each
milestone is independently demoable.

## M0 — Spike: bytes over a wire (½–1 day)

Goal: prove the core loop with throwaway code.

- Tiny Go agent: open a PTY running `$SHELL`, expose a **plain** WebSocket on
  `:7681`, pipe both ways. No auth, no TLS, no discovery.
- Test from a laptop browser with a 5-line `xterm.js` page (or `websocat`).
- ✅ Done when you can type `ls` in the browser and see output from the Mac.

## M1 — iPhone terminal to one hard-coded machine (2–3 days)

- New SwiftUI app. Add **SwiftTerm** via SPM.
- Hard-code the Mac's `ws://<ip>:7681`. Wire `TerminalView` ↔ WebSocket.
- Add the keyboard accessory bar (Esc/Ctrl/Tab/arrows) and `resize`.
- ✅ Done when you can run a real shell session from the phone.

## M2 — Discovery (1–2 days)

- Agent: advertise `_termctl._tcp` via mDNS with hostname + port.
- App: `NWBrowser` discovers machines → list screen → tap to connect.
- Add `Info.plist` keys (`NSLocalNetworkUsageDescription`, `NSBonjourServices`).
- ✅ Done when the app auto-lists machines with no IP typing.

## M3 — Multi-session + protocol (2–3 days)

- Implement the control/data protocol from `05-protocol.md`.
- `+` to spawn sessions; `list_sessions`; multiplex several terminals over one
  socket. ✔ Done — except "session list survives brief disconnects" (sessions
  still end with the connection).
- ✅ Done when one machine shows multiple live terminals.

## M4 — Security: TLS + pairing (2–3 days)

- Agent: self-signed cert on first run; pairing code flow; store device tokens;
  revoke command.
- App: TOFU cert pinning; pairing UI (code or QR); Keychain storage.
- ✅ Done when an un-paired phone is rejected and a paired one auto-connects.
- ✔ Done, plus: hashed tokens, time-boxed pairing window, rate limiting,
  revoke via the admin API.

## M5 — Daemonize + polish (1–2 days)

- `launchd`/`systemd` units so the agent runs at boot.
- Reconnect-on-resume, manual `host:port` fallback, error states, font/theme.
- ✅ Done when it survives reboots and Wi‑Fi blips without fuss.

## M6 — Guest spaces + audit (done in the agent)

- Podman spaces, guest users/grants/consent, hash-chained audit log, session
  recordings, admin API (`11`, `12`). Live-verified on podman 5.8.
- macOS host app (`08`) built: settings, spaces, users, devices, live
  sessions, audit + verify, replay.
- Remaining: iOS guest login, command/file-access logging, chain anchoring.

## M7 — Remote tunnel (T0 done)

- AWS API Gateway WebSocket relay in eu-central-1, agent tunnel, end-to-end
  TLS, `termctl-guest -relay` (`09`). Live-verified.
- Remaining: relay-side client auth, iOS relay transport, relay audit pipeline.

## M8 — macOS client app (planned)

- Mac target sharing the iOS client code: LAN + relay, owner + guest (`13`).
  Starts after the iOS guest/relay work lands.

## Later / optional

- Push notification when a command finishes (needs APNs → Developer Program).
- iPad split view, tabbed terminals.
- tmux attach mode (control terminals already open on the desktop).
- File transfer / `scp`-style helper.

## Effort summary

A working personal version (M0–M2) is a **long weekend**. The full,
secure, multi-machine app (through M5) is realistically **2–3 weeks** of
part-time work. No blockers, no exotic tech — the riskiest bits (terminal
emulation, discovery) are handled by SwiftTerm and `NWBrowser`.
