# Termctl Security

Termctl runs a **real login shell** on your Mac/Linux box and exposes it to your
iPhone over the local network. That is exactly as dangerous as it sounds — the
agent is the SSH-daemon-equivalent for this app, so its security model is the
most important part of the project.

This folder documents how that model works today, what threats it defends
against, and what still needs hardening.

## Contents

| Doc | What it covers |
|-----|----------------|
| [how-it-works.md](how-it-works.md) | The implemented security mechanisms, with `file:line` references — transport, pinning, pairing, tokens, authz, discovery, shell execution. |
| [threat-model.md](threat-model.md) | Assets, trust boundaries, attackers, and what is in/out of scope. |
| [hardening.md](hardening.md) | The gap list: what to tackle to make this robust, prioritized. |

## Diagrams

Source is Mermaid (`diagrams/*.mmd`); rendered SVGs sit beside them.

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

- **Transport:** TLS 1.2+ with a self-signed ECDSA P-256 cert; the client pins
  the cert's SHA-256 fingerprint **trust-on-first-use**.
- **Auth:** a 6-digit pairing code (shown on the host) exchanges for a 192-bit
  device token; everything except `hello`/`pair` is gated behind that token.
- **Scope:** **LAN-only by design.** Never port-forward the agent; use a VPN /
  Tailscale for remote access.
- **Biggest open risks:** the TOFU window on first pair, and **no brute-force
  protection** on the 6-digit code. See [hardening.md](hardening.md).
