# Transport-layer encryption

How Termctl encrypts every byte on the wire between the iPhone app and the host
agent, and how the session keys are established. This is the "asymmetric key
exchange, then symmetric encryption" design — it is provided by **TLS**, not by
a hand-rolled layer.

> TL;DR: the connection is a TLS 1.2+ WebSocket. TLS does an **asymmetric**
> (public-key) handshake to agree a fresh **symmetric** session key, then
> encrypts all traffic — control JSON *and* PTY bytes — with that symmetric key
> under an AEAD cipher. We deliberately do **not** add a second encryption layer
> on top, because that would be redundant and weaker than the vetted TLS stack.

## 1. Why hybrid (asymmetric → symmetric)

Public-key crypto is slow and not built for bulk data; symmetric crypto is fast
but needs both sides to already share a key. Every modern secure transport
therefore does the same two-step "hybrid" dance, and so does Termctl:

1. **Asymmetric key agreement** establishes a shared secret over an untrusted
   network without either side having pre-shared it.
2. That secret is expanded into **symmetric** keys that encrypt the actual
   traffic for the life of the connection.

TLS is the standard, audited implementation of exactly this. Termctl uses it
rather than reinventing it.

## 2. The asymmetric step — key exchange

- The agent presents a **self-signed ECDSA P-256 certificate**
  (`agent/certs/certs.go:37`), generated once on first run and cached.
- During the TLS handshake the two sides perform an **ephemeral elliptic-curve
  Diffie–Hellman (ECDHE)** exchange. Each connection gets a brand-new ephemeral
  keypair, so the agreed secret is unique per connection and never reused.
- The server's signature over the handshake (using the cert's P-256 key) binds
  that ephemeral exchange to *this* agent's identity, so a passive attacker
  cannot substitute their own key.

**Forward secrecy:** because the DH keys are ephemeral and discarded after the
connection closes, recording the ciphertext today and stealing the cert's
private key later does **not** let an attacker decrypt past sessions.

## 3. The symmetric step — bulk encryption

- The ECDHE secret is run through the TLS key schedule (HKDF) to derive the
  symmetric session keys.
- All subsequent frames are encrypted and authenticated with an **AEAD** cipher
  negotiated in the handshake — AES-GCM or ChaCha20-Poly1305, both of which the
  Go `crypto/tls` server and Apple's Network.framework client support.
- AEAD gives three properties at once: **confidentiality** (can't read it),
  **integrity** (can't tamper without detection), and **per-record nonces**
  (can't replay or reorder records within the connection).

This covers *everything* the protocol sends — there is no plaintext side
channel. Both message kinds ride the same encrypted socket:

- **Control frames** — JSON text (`hello`, `pair`, `create_session`, …).
- **PTY data frames** — binary `[idLen][id][payload]` keystrokes and terminal
  output (`agent/protocol/protocol.go:102-120`).

## 4. Configuration in code

| Property | Value | Where |
|---|---|---|
| Minimum protocol | TLS 1.2 | `agent/cmd/termctl-agent/main.go:138` (`MinVersion: tls.VersionTLS12`) |
| Server key type | ECDSA P-256 | `agent/certs/certs.go:37` |
| Key exchange | ECDHE (ephemeral, forward-secret) | TLS stack default |
| Record cipher | AES-GCM / ChaCha20-Poly1305 (AEAD) | TLS stack default |
| Client TLS (iOS) | `NWProtocolTLS.Options` over Network.framework | `ios/Sources/AgentConnection.swift:47` |
| Client TLS (Go, `termctl-guest`) | `crypto/tls`, fingerprint check in `VerifyConnection` | `agent/cmd/termctl-guest/main.go` |

> Note on TLS 1.3: the agent sets only a *minimum* of TLS 1.2, so a 1.3-capable
> client (modern iOS is) will negotiate **TLS 1.3**, where ECDHE + AEAD are
> mandatory and the handshake itself is encrypted earlier. To *require* 1.3, set
> `MaxVersion`/`MinVersion: tls.VersionTLS13` in `main.go`.

## 5. What transport encryption does **not** do

TLS protects the channel, but a channel is only as trustworthy as the identity
on the other end. Two gaps live *outside* the encryption layer and are handled
(or not yet handled) elsewhere:

1. **Endpoint authentication on first contact.** The cert is self-signed, so the
   client pins its fingerprint **trust-on-first-use**
   (`ios/Sources/AgentConnection.swift:59-63`) unless the fingerprint came from
   the pairing QR. An active man-in-the-middle present at the very first
   non-QR pairing could substitute their own cert before any pin exists. The QR
   pin closes this; a PAKE would close it for the typed-code path too — see
   [how-it-works.md](how-it-works.md) §2 and [hardening.md](hardening.md).
   After the first pairing, pinning makes the channel strictly authenticated.
2. **Who is allowed to talk.** Encryption ≠ authorization. A paired device is
   authenticated separately by a 192-bit bearer token, a guest by password +
   short-lived token; see §3–5 of [how-it-works.md](how-it-works.md).

## 6. Through the relay

Remote clients reach the agent through an AWS API Gateway WebSocket relay
([specs/09-remote-tunnel.md](../../specs/09-remote-tunnel.md)). The relay
connection itself is TLS to AWS's certificate, but that TLS is **not** what
protects the session:

- The client wraps an opaque byte stream in relay text frames
  (`d<seq> <base64>`), and runs a **second, end-to-end TLS session** over that
  stream to the agent, verifying the agent's self-signed cert against the
  **pinned fingerprint** (`agent/internal/tunnel/client.go` `Dial` +
  `crypto/tls`).
- The agent hands each relayed stream to its normal TLS server
  (`agent/cmd/termctl-agent/main.go:154`), so the ECDHE + AEAD properties in
  §2–3 hold end to end. AWS (API Gateway, Lambda, CloudWatch) only ever handles
  TLS records.
- The relay can drop, delay or reorder frames. Reordering is repaired by
  per-direction sequence numbers before bytes reach TLS; anything else (a
  dropped, modified or injected record) makes TLS fail — it can't be turned
  into plaintext access.
- The relay **can** see metadata: host id, client IP, timing and volume.
- A client that connects through the relay **without** a pinned fingerprint
  would be exposed to a malicious relay presenting its own cert; therefore
  `termctl-guest` refuses `-relay` without `-fp`.

So: transport encryption (this doc) keeps the bytes private and tamper-proof;
**pinning + PAKE** answer "is this the right agent?"; **tokens** answer "is this
an allowed device?". All three together are the security model.

See also: [how-it-works.md](how-it-works.md) · [threat-model.md](threat-model.md)
· [hardening.md](hardening.md)
