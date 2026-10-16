---
status: implemented
---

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
| mDNS / Bonjour       | `github.com/brutella/dnssd` (used)                 |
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
  terminals. (Planned, not built: sessions surviving a brief disconnect —
  today a session ends when its connection drops.)
- Clean up the child process + PTY on close.

### 4. Auth / pairing

- First connection from a new phone requires a **pairing code** (6-digit
  shown in the agent's terminal/log, or a QR code the phone scans).
- On success, store the phone's identity/token so it reconnects without
  re-pairing. Tokens are stored hashed (SHA-256) in `tokens.json`.
- The code is valid for 15 minutes after start and for one pairing; the admin
  opens a new 10-minute window from the macOS app (`POST /v1/pairing`).
  Failed attempts are rate-limited per IP and globally.
- Guests log in with username + password instead
  (`12-guest-access-and-audit.md`).
- Without this, anyone on the Wi‑Fi could open a root-capable shell. Treat it
  as mandatory, not optional.

## Running it

- **macOS:** install as a `launchd` LaunchAgent so it starts at login.
- **Linux:** a `systemd` user service.
- Logs to stdout/file; prints the pairing code on start. The macOS app runs it
  as a child process (`--emit-status`). `TERMCTL_CONFIG_DIR` overrides the
  config folder.

### 5. Admin API, spaces, audit, relay

- A local **admin API** on a unix socket (`<configDir>/admin.sock`, `0600`) for
  the macOS app: settings, pairing window, Podman, spaces, users, devices
  (revoke), live sessions (kill), audit query/verify, recordings.
- **Spaces:** guest sessions run in Podman containers (`11-sandbox-podman.md`).
- **Audit log:** hash-chained JSONL + session recordings
  (`12-guest-access-and-audit.md`); `termctl-agent audit verify`.
- **Relay tunnel** (opt-in): outbound connection to the AWS relay
  (`09-remote-tunnel.md`).

## Security posture

- Never port-forward the agent; for remote access use the relay (end-to-end
  TLS to the pinned agent cert) or a VPN. `bind` restricts the listen address.
- An **owner** shell runs as **your user** — anyone paired effectively *is* you
  on that box. Revoke devices from the macOS app / admin API.
- **Guests** never get a host shell — only a sandboxed space, always recorded.
- Open items: constrain the owner's optional `cmd`, idle timeout for owner
  sessions (guests have one). See `docs/security/hardening.md`.
