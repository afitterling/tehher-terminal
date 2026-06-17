# Termctl threat model

See [trust-boundaries.svg](diagrams/trust-boundaries.svg) for the visual.

## Assets to protect

| Asset | Why it matters |
|-------|----------------|
| The host shell | Authenticated access = **arbitrary code execution as the user**. This is the crown jewel. |
| Device tokens | A token is a permanent key to the shell (`tokens.json`, iOS Keychain). |
| TLS private key | Disclosure lets an attacker impersonate the agent. Stored `0600`. |
| Pinned fingerprint | The client's only defense against agent impersonation after first pair. |
| Session I/O | Keystrokes and output may contain secrets (passwords, tokens, file contents). |

## Trust boundaries

1. **Internet ↔ LAN** — **out of scope**. The agent must never be reachable from
   the internet. Remote access = VPN/Tailscale, which moves the attacker back
   outside this boundary.
2. **LAN ↔ agent** — the LAN is treated as **semi-hostile**. Other devices,
   guests, or a compromised router may be present. TLS + token defend here.
3. **Paired phone ↔ agent** — the phone is **trusted after pairing**. A stolen,
   unlocked phone with the app is equivalent to a logged-in session (mitigated
   by the iOS device passcode / Keychain).

## Attackers considered

| Attacker | Position | Defended by |
|----------|----------|-------------|
| Passive sniffer | On the LAN, reads traffic | TLS 1.2+ encryption |
| Active MITM (steady state) | On the LAN, intercepts | Cert pinning — forged cert ≠ pinned fp |
| Active MITM (**first pairing**) | On the LAN, before any pin exists | ⚠️ **Weak** — TOFU window; only an out-of-band fingerprint check would catch it |
| Unpaired LAN peer | Can discover + connect | Token gate; everything but `hello`/`pair` rejected |
| Pairing-code guesser | On the LAN during the pairing window | ⚠️ **Weak** — 6 digits, **no rate limiting** |
| Remote internet attacker | Off-LAN | LAN-only deployment (operational) |

## In scope

- Confidentiality + integrity of session traffic on the LAN.
- Preventing unpaired devices from opening a shell.
- Preventing agent impersonation **after** first pairing.

## Out of scope (today)

- A hostile LAN during the **very first** pairing (TOFU window).
- Internet exposure (explicitly unsupported).
- A compromised host OS or a malicious user who already has the agent's files.
- Stolen, unlocked phone (delegated to iOS device security).
- Mutual TLS / client-cert auth (not implemented; token-only).

## Key residual risks

1. **TOFU first-connect MITM** — no out-of-band verification UX; the user is not
   prompted to compare the fingerprint shown in the agent banner with the app.
2. **6-digit code brute-force** — 100k space, no throttling; trivially
   exhaustible on a fast LAN if the window stays open.
3. **Persistent tokens, no revocation UX** — a leaked token works until
   `tokens.json` is hand-edited.
4. **Broad protocol surface** — `create_session` accepts an optional `cmd`
   (`protocol.go`), unused by the iOS client but available to any authed client.

These are tracked with proposed fixes in [hardening.md](hardening.md).
