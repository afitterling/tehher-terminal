# Hardening — what to tackle

The crypto primitives are strong: ECDSA P-256, SHA-256, 192-bit tokens,
argon2id. The model now covers an owner plus sandboxed guests, reachable over
the LAN or through the relay. This is the prioritized gap list, with finished
items checked off. Each item notes the risk it closes (see
[threat-model.md](threat-model.md)).

## P0 — do these first

- [x] **Rate-limit pairing attempts.**
  - Per IP: 5 free tries, then a 30 s lockout doubling up to 1 h.
  - Globally: 30 free tries, then 10 s doubling up to 5 min. The global limit is
    deliberately loose, so one LAN peer can't lock everyone out for long.
  - Code: `agent/internal/auth/auth.go:152-153`, `Pair` at `auth.go:307`.
  - *Closes: pairing-code brute force.*
- [x] **Time-box the pairing window.** The code is valid for 15 minutes after
  start (`auth.go:175`) and for **one** successful pairing (`auth.go:321`). The
  admin opens a new 10-minute window with `POST /v1/pairing`.
- [x] **Out-of-band fingerprint confirmation, via QR.**
  - The macOS menu-bar host shows a `termctl://pair?…&fp=…&code=…` QR.
  - The iOS app scans it (`ios/Sources/QRScannerView.swift`, `PairingQR.swift`)
    and **pins that fingerprint before connecting** (`ios/Sources/Views.swift`
    `handleScan`).
  - The TLS verify block then rejects any certificate that doesn't match
    (`ios/Sources/AgentConnection.swift:49-64`).
  - *Closes: TOFU first-connect MITM* for the QR path. Plain LAN discovery still
    falls back to TOFU.
- [x] **Rate-limit guest logins.** Per IP and per username (5 free tries, then
  30 s doubling up to 1 h), argon2id, and a dummy-hash check for unknown users.
- [ ] **Constrain the owner's `create_session` `cmd`.** Any owner client can
  run an arbitrary command instead of a login shell. Remove it or allow-list it.
  (`agent/protocol/protocol.go:63`, `ptyhost.OwnerSpec`)
- [ ] **Anchor the audit chain off the machine.** Periodically sign the chain
  head and store it off-box (e.g. S3 Object Lock, spec 09 T3), so that a full
  rewrite by the host user is detectable.
- [ ] **Relay client authentication.** Short-lived connect tickets bound to a
  host id (spec 09 T1), so strangers can't open streams to the agent.
- [ ] **PAKE (deferred).** A pairing-code-authenticated key exchange (SPAKE2 /
  CPace) would close TOFU for the non-QR path. Deferred: there's no vetted PAKE
  for Swift/CryptoKit. The QR pin achieves the same goal with vetted
  primitives.

## P1 — strong improvements

- [x] **Token revocation.** `GET /v1/devices` and `DELETE /v1/devices/{id}`
  exist; tokens record last use and last IP, and guest tokens expire. Revoking
  ends live sessions (sweeper) and further messages on that connection.
  Remaining: the revoke UI in the macOS app, and forget/re-pair in iOS.
- [x] **Bind to a chosen interface.** The `bind` setting (`settings.json`,
  `main.go:136`). The default is still all interfaces.
- [ ] **Rootless Podman.** The default connection is
  `podman-machine-default-root` (`agent/internal/config/config.go:81`). The
  space itself is non-root with no capabilities; evaluate rootless in the VM.
- [ ] **Egress-only network policy for spaces.** `network: true` today is the
  full podman bridge, LAN and VM gateway included (spec 11 §6).
- [ ] **Command and file-access logging in spaces.** Only terminal recordings
  and a guest-editable bash history exist. The settings `sentinelImage`,
  `logFileReads` and `fileLogExclude` are unused (spec 11 P4).
- [ ] **Longer or higher-entropy pairing code** (e.g. 8 digits). Cheap now that
  rate limiting exists.
- [ ] **Agent-side confirmation for read-write mounts**, and an explicit
  deny-list entry for the Podman socket.
- [ ] **Canonicalise `sandboxRoot` / `auditDir`.** They're only checked
  lexically; mounts are symlink-resolved.

## P2 — defense in depth / hygiene

- [x] **Tokens hashed at rest.** SHA-256 in `tokens.json` v2; v1 plaintext is
  migrated on load (`auth.go:189-227`).
- [x] **Audit logging.** A hash-chained JSONL log with connections, auth,
  sessions and admin actions; guest session recordings; `audit verify`;
  `uappnd`; a single-writer lock. See spec 12.
- [x] **Idle timeouts and session caps for guests** (`guestIdleMinutes`,
  `maxSessionsPerSpace`). Not yet for owners.
- [ ] **Encrypt recordings at rest.** They contain passwords typed by guests.
- [ ] **Don't advertise the full fingerprint over mDNS** (send a short prefix,
  or nothing) so passive observers can't confirm the correct pin.
  (`agent/discovery/discovery.go:34`)
- [ ] **`termctl share` PIN has no rate limit** (`cli/internal/share/pin.go:44`).
- [ ] **Cert rotation story.** Define how a regenerated agent cert gets
  re-pinned.
- [ ] **Consider mutual TLS** (a client cert per device) as an alternative or
  second factor to the bearer token.
- [ ] **Relay hardening.** WAF (AWS WAF can't be attached directly to a
  WebSocket API, to our knowledge; see spec 09), per-host quotas, and a
  structured relay audit trail.
- [ ] **Clients without a pinned fingerprint must never use the relay.**
  `termctl-guest` enforces this (`-fp` is required); the iOS relay transport
  must do the same.

## Explicitly NOT goals

- Exposing the agent port to the internet. Remote access goes through the relay
  (end-to-end TLS) or a VPN.
- Protecting against the Mac's own user or malware running as them. The admin
  socket, the recordings and the audit folder are all theirs.

## Quick reference: where things live

| Concern | File |
|---------|------|
| Pairing, tokens, guest users, rate limits | `agent/internal/auth/auth.go`, `password.go`, `agent/internal/ratelimit/` |
| TLS cert generation, fingerprint | `agent/certs/certs.go` |
| Auth gating, roles, guest sessions, sweeper | `agent/internal/wsapi/wsapi.go` |
| Spaces (Podman), mount validation | `agent/internal/spaces/` |
| Audit chain, recordings, verify | `agent/internal/audit/` |
| Admin API (unix socket) | `agent/internal/adminapi/adminapi.go` |
| Settings | `agent/internal/config/config.go` |
| Relay tunnel (agent + client side) | `agent/internal/tunnel/`, `sst/relay/src/relay.ts`, `sst/sst.config.ts` |
| mDNS advertisement (TXT/fp) | `agent/discovery/discovery.go` |
| Shell/PTY execution | `agent/internal/ptyhost/ptyhost.go` |
| Bind address, routes, wiring | `agent/cmd/termctl-agent/main.go` |
| Cert pinning, token/keychain (iOS) | `ios/Sources/AgentConnection.swift`, `ios/Sources/Keychain.swift` |
