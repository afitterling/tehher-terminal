# Termctl Security

Termctl runs a **real login shell** on your Mac/Linux box and exposes it to your
phone, over the local network or an optional relay. That is exactly as
dangerous as it sounds. The agent is this app's equivalent of an SSH daemon,
so its security model is the most important part of the project. Termctl can
also give **guests** a sandboxed shell in a Podman container and record
everything they do.

This folder documents how that model works today, what threats it defends
against, and what still needs hardening.

## Contents

| Doc | What it covers |
|-----|----------------|
| [how-it-works.md](how-it-works.md) | The implemented mechanisms, with `file:line` references: transport, pinning, pairing, tokens, guest login, authorization, spaces, audit, admin API, relay, discovery, shell execution. |
| [transport-encryption.md](transport-encryption.md) | How the wire is encrypted: the ECDHE key exchange and AEAD bulk encryption that TLS provides, including TLS carried through the relay. |
| [threat-model.md](threat-model.md) | Assets, trust boundaries, attackers, and what is in or out of scope. |
| [hardening.md](hardening.md) | The prioritized gap list: what's done and what to tackle next. |

## Diagrams

The source is Mermaid (`diagrams/*.mmd`); rendered SVGs sit next to each file.

| Diagram | File |
|---------|------|
| System architecture & where secrets live | [diagrams/architecture.svg](diagrams/architecture.svg) |
| Pairing + session handshake (sequence) | [diagrams/pairing-sequence.svg](diagrams/pairing-sequence.svg) |
| Trust boundaries & attacker positions | [diagrams/trust-boundaries.svg](diagrams/trust-boundaries.svg) |
| Per-connection auth state machine | [diagrams/auth-state.svg](diagrams/auth-state.svg) |

Re-render after editing a `.mmd`:

```bash
# needs @mermaid-js/mermaid-cli (mmdc) and a Chrome/Chromium
mmdc -i diagrams/architecture.mmd -o diagrams/architecture.svg -t dark -b transparent
```

## TL;DR of the posture

- **Transport:** TLS 1.2+ with a self-signed ECDSA P-256 cert. The client pins
  the cert's SHA-256 fingerprint, either from the QR code or trust-on-first-use.
  Over the relay, the same TLS runs end to end through AWS, so the relay only
  sees ciphertext.
- **Owner auth:** a 6-digit pairing code is exchanged for a 192-bit device
  token.
  - The code is valid for 15 minutes and for a single pairing.
  - Failed attempts are rate-limited per IP and globally.
  - Tokens are stored hashed.
- **Guest auth:** username + password (argon2id), rate-limited per IP and per
  username. The resulting token is short-lived (12 h by default).
- **Authorization:** everything except `hello`/`pair`/`login` needs a token,
  which is re-checked on every message. Revoking a token or changing a guest's
  grants ends their sessions within seconds.
- **Guests are sandboxed:** only inside Podman spaces (non-root, no
  capabilities, read-only root filesystem, no network by default, only the
  folders the admin mounts). They have to accept a recording notice first.
- **Audit:** a hash-chained, append-only JSONL log of connections, auth,
  sessions and admin actions, plus full recordings of every guest session.
  `termctl-agent audit verify` detects edits.
- **Admin:** only through a local unix socket (`0600`); never over the network.
- **Biggest open risks:**
  - the owner's shell is unconstrained;
  - the audit chain isn't anchored off the machine, so the host user could
    rewrite all of it;
  - there's no command or file-access logging inside spaces;
  - the relay does no client authentication yet.

  See [hardening.md](hardening.md).
