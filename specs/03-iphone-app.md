---
status: implemented
---

# iPhone App (SwiftUI client)

A native iOS app built in Xcode. Three screens: **Discover → Sessions →
Terminal**.

## Key dependency: SwiftTerm

[`SwiftTerm`](https://github.com/migueldeicaza/SwiftTerm) is a mature,
MIT-licensed VT100/xterm terminal emulator for Swift with a ready-made
`TerminalView` (UIKit) you wrap in SwiftUI via `UIViewRepresentable`. It
handles escape sequences, colors, scrollback, and selection — so you are not
writing a terminal emulator. This is the single most important library in the
app.

## Screens

### 1. Discover (machine list)

- Use **`NWBrowser`** (Network framework) to browse for `_termctl._tcp` on the
  local domain. No manual IP entry needed.
- Show each result as a row: hostname, OS icon, online dot.
- Requires the **Local Network privacy permission** (`NSLocalNetworkUsageDescription`
  + `NSBonjourServices` listing `_termctl._tcp` in `Info.plist`). iOS will
  prompt the user once.

### 2. Sessions (per machine)

- On tap, resolve the chosen result to host+port and open the TLS WebSocket
  (`URLSessionWebSocketTask`, or `NWConnection` for finer TLS-pinning
  control).
- First time: run the **pairing** flow (enter 6-digit code, or scan QR).
- Show existing sessions on that machine + a `+` button to spawn a new shell.

### 3. Terminal

- Embed `SwiftTerm.TerminalView`.
- Feed incoming PTY bytes into the view; send the view's keystrokes back over
  the socket.
- Send a `resize` message whenever the view's `cols/rows` change (rotation,
  keyboard show/hide).
- Add an **accessory key bar** above the iOS keyboard for keys the soft
  keyboard lacks: `Esc`, `Tab`, `Ctrl`, arrows, `|`, `~`, `/`. (SwiftTerm has
  helpers for this.)

## Networking notes

- `URLSessionWebSocketTask` is simplest. For **certificate pinning** (TOFU)
  implement `urlSession(_:didReceive:completionHandler:)` and trust the cert
  fingerprint you stored at pairing time.
- Keep the socket alive in the foreground; on background, iOS suspends it.
  Planned: reconnect on resume. Note the agent currently **ends sessions when
  the connection drops**, so re-attaching needs agent support first.

## State & persistence

- Store paired machines (host, cert fingerprint, auth token) in the
  **Keychain**.
- Remember last-used sessions per machine for quick reconnect.

## Built (S4)

- **Guest login** with username and password: the mandatory recording-notice
  sheet, a "● Recorded" badge, and "Open <space>" for granted spaces.
  `session_closed` reasons appear in an alert.
- **Relay transport** (`ios/Sources/Relay/`): SwiftNIO-SSL TLS to the agent's
  pinned fingerprint, inside seq-numbered relay frames. It refuses to connect
  without a pinned fingerprint, and sends the relay access token (`relayToken`,
  Keychain `rtoken-<machine id>`).
- The **`termctl://join` invite** and `termctl://pair` links open the app
  (URL scheme). There is also manual "Add Remote Host…" entry.
- Unit tests (`ios/Tests`): relay framing/reordering, the WebSocket codec,
  the TLS pinning handshake, and link parsing (10/10).
- Not live-tested: the relay path against the deployed relay. Sessions
  through the relay end at API Gateway's 2-hour limit.

## Nice-to-haves (later)

- Push notification when a long command finishes (needs the agent to call back
  — out of scope for v1).
- Multiple terminals in tabs; split view on iPad.
- Font size / theme settings.
