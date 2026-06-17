# Host Agent (the daemon on each computer)

A small program you install on every Mac/Linux machine you want to control. It
does four things: advertise itself, accept connections, spawn PTYs, and
enforce auth.

## Recommended stack: Go (single static binary)

Go is the best fit for "several machines (Macs + Linux)" because it
cross-compiles to one self-contained binary per OS with no runtime to install.

| Concern              | Library                                            |
|----------------------|----------------------------------------------------|
| PTY (spawn shell)    | `github.com/creack/pty`                            |
| WebSocket            | `github.com/coder/websocket` (or `gorilla/websocket`) |
| mDNS / Bonjour       | `github.com/grandcat/zeroconf` or `hashicorp/mdns` |
| TLS                  | stdlib `crypto/tls` + self-signed cert at first run |

### Alternative: Node.js

If you'd rather stay in JS/TS: `node-pty` + `ws` + `bonjour-service`. Easier to
prototype, but needs Node installed on every host and `node-pty` compiles a
native module. Fine for one machine; Go scales better to many.

## Responsibilities

### 1. Advertise on the LAN (mDNS / Bonjour)

- Register service type **`_termctl._tcp`** on the local domain.
- Instance name = machine hostname (e.g. `Alex-MacBook`).
- TXT records: `version`, `os`, maybe `fingerprint` (TLS cert hash for
  trust-on-first-use pinning).
- The iPhone's `NWBrowser` will see this automatically.

### 2. Serve a TLS WebSocket

- Listen on a fixed-ish port (e.g. `:7681`), advertised in the mDNS record.
- **TLS even on LAN** — generate a self-signed cert on first launch, persist
  it. The phone pins it on first pairing (TOFU). This stops other devices on
  the Wi‑Fi from sniffing your sessions.
- Upgrade `/ws` to a WebSocket after auth.

### 3. Spawn & manage PTY sessions

- On a `create_session` message: `fork+exec` the user's shell
  (`$SHELL`, fallback `/bin/zsh` on mac, `/bin/bash` on linux) attached to a
  new PTY.
- Pipe PTY output → WebSocket (binary frames). Pipe WebSocket input → PTY.
- Handle `resize` (cols/rows) via `TIOCSWINSZ` (the `pty.Setsize` call).
- Track sessions in a map keyed by `sessionId` so one agent can run several
  terminals, and the session list survives a brief disconnect.
- Clean up the child process + PTY on close.

### 4. Auth / pairing

- First connection from a new phone requires a **pairing code** (6-digit
  shown in the agent's terminal/log, or a QR code the phone scans).
- On success, store the phone's identity/token so it reconnects without
  re-pairing.
- Without this, anyone on the Wi‑Fi could open a root-capable shell. Treat it
  as mandatory, not optional.

## Running it

- **macOS:** install as a `launchd` LaunchAgent so it starts at login.
- **Linux:** a `systemd` user service.
- Logs to stdout/file; prints the pairing code on first run.

## Security posture (LAN-only, but still)

- Bind to LAN interfaces only; never expose the port to the internet / no port
  forwarding.
- The shell runs as **your user** — anyone paired effectively *is* you on that
  box. Keep the pairing list short; add a "revoke device" command.
- Optional hardening later: restrict to a specific command, idle timeout,
  per-session audit log.
