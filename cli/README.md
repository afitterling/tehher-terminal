# termctl CLI

Share the terminal you're sitting in front of with the iPhone app. Run it
inside any terminal and it prints a **join PIN**; enter that PIN in the app to
attach to *this exact* shell — the phone mirrors the output and can type into
it, while the local terminal keeps working normally.

This is the terminal-sharing counterpart to `termctl-agent`: the agent spawns
*new* shells on demand, whereas the CLI exposes the *one* live terminal it is
running in.

## Usage

```sh
termctl share              # share the current terminal ($SHELL)
termctl share -port 7700   # listen on a specific port (default 7682)
termctl share -- /bin/bash # share a specific shell instead of $SHELL
```

You'll see:

```
  ┌─────────────────────────────────────────────┐
  │  termctl — sharing this terminal              │
  │     JOIN PIN:  284234                         │
  │  Open the iPhone app, pick "<host> (terminal)"│
  │  and enter the PIN above to join.             │
  └─────────────────────────────────────────────┘
```

In the iPhone app: pick the **"<host> (terminal)"** entry that appears in the
machine list (Bonjour/mDNS), then enter the PIN in the pairing field. The shared
terminal shows up as a session you can open.

Exit the shell (`exit` / Ctrl-D) to stop sharing; the terminal is restored to
its normal state and attached phones are told the session closed.

## How it works

- Speaks the **same** wire protocol as `termctl-agent` (TLS WebSocket, JSON
  control frames + binary PTY data), so the iPhone app needs no changes.
  Shared packages (`protocol`, `certs`, `discovery`) live in the agent module
  and are wired in via the repo-root `go.work`.
- Advertises over mDNS as `_termctl._tcp` with instance name `"<host>
  (terminal)"` on port **7682** (the agent uses 7681) so both can run at once.
- The **join PIN** is fresh per run and lives only in memory: every `termctl
  share` requires re-pairing, and nothing is persisted. Tokens minted from a PIN
  are valid only for the lifetime of that share.
- Remote `resize`/`close` are ignored — the local terminal owns its own size and
  lifetime, so a phone can't shrink or kill the host shell.

## Build

```sh
# from the repo root (uses go.work)
cd cli && go build -o termctl ./cmd/termctl

# tests (pairing handshake, attach, remote input, broadcast)
go test ./...
```
