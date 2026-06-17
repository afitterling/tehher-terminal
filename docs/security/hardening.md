# Hardening — what to tackle

The current model is sound for a **LAN-only, single-user** tool, and the
crypto primitives are strong (ECDSA P-256, SHA-256, 192-bit tokens). This is the
prioritized gap list to make it robust. Each item notes the risk it closes
(see [threat-model.md](threat-model.md)).

## P0 — do these first

- [ ] **Rate-limit / lock out pairing attempts.** 6 digits with no throttle is
  brute-forceable in milliseconds on a LAN. Add per-connection and global
  attempt counters with exponential backoff, and stop accepting `pair` after N
  failures until the agent operator re-arms it.
  *Closes: pairing-code brute-force.* (`agent/internal/auth/auth.go` `Pair`)
- [ ] **Time-box the pairing window.** Only accept pairing for ~60s after start,
  or until the operator presses a key, instead of for the entire agent lifetime.
  *Closes: brute-force window, accidental long-open pairing.*
- [ ] **Out-of-band fingerprint confirmation.** On first connect, show the
  fingerprint in the app and ask the user to confirm it matches the agent
  banner before pinning. *Closes: TOFU first-connect MITM.*
  (`ios/Sources/AgentConnection.swift` verify block)

## P1 — strong improvements

- [ ] **Make the pairing code longer or higher-entropy** (e.g. 8 digits or a
  short word list) — cheap once rate-limiting exists, defense in depth.
- [ ] **Token revocation UX.** Surface paired devices and a "revoke" action
  (the agent already has `auth.Revoke`); let the app forget/re-pair. Consider
  token expiry / last-used tracking. *Closes: leaked-token persistence.*
- [ ] **Bind to chosen interfaces.** Default to the LAN interface(s) rather than
  `:7681` on all interfaces; add a `--bind` flag. *Reduces exposure surface.*
  (`agent/cmd/termctl-agent/main.go:65`)
- [ ] **Constrain `create_session`.** The optional `cmd` is unused by the iOS
  client; either remove it from the protocol or whitelist/validate it so an
  authed client can't run arbitrary one-shot commands by surprise.
  (`agent/internal/protocol/protocol.go`, `wsapi.go:106`)

## P2 — defense in depth / hygiene

- [ ] **Encrypt `tokens.json` at rest** or store via the OS keyring instead of a
  plaintext file (today it relies on `0600` + filesystem perms).
- [ ] **Don't advertise the full fingerprint over mDNS** (or advertise a short
  prefix only) so passive observers can't confirm the "correct" pin.
  (`agent/internal/discovery/discovery.go:34`)
- [ ] **Audit logging.** Log pair attempts, new device tokens, and session
  starts so the operator can notice abuse.
- [ ] **Cert rotation story.** Define how a regenerated agent cert is re-pinned
  (today a changed cert silently fails until the user clears the pin).
- [ ] **Consider mutual TLS** (client cert per device) as an alternative/2nd
  factor to the bearer token.
- [ ] **Idle/session timeouts** and a cap on concurrent sessions per device.

## Explicitly NOT goals

- Internet exposure — keep it LAN-only; remote = VPN/Tailscale.
- Multi-tenant / multi-user isolation — the agent intentionally grants a full
  shell as the operator's user.

## Quick reference: where things live

| Concern | File |
|---------|------|
| Pairing, tokens, constant-time compare | `agent/internal/auth/auth.go` |
| TLS cert generation, fingerprint | `agent/internal/certs/certs.go` |
| Auth gating, WebSocket accept | `agent/internal/wsapi/wsapi.go` |
| mDNS advertisement (TXT/fp) | `agent/internal/discovery/discovery.go` |
| Shell/PTY execution | `agent/internal/ptyhost/ptyhost.go` |
| Bind address / routes | `agent/cmd/termctl-agent/main.go` |
| Cert pinning, token/keychain | `ios/Sources/AgentConnection.swift`, `ios/Sources/Keychain.swift` |
