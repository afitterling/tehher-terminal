# How Termctl security works (as implemented)

Factual walkthrough of the mechanisms in the code today, with `file:line`
references. See [architecture.svg](diagrams/architecture.svg) and
[pairing-sequence.svg](diagrams/pairing-sequence.svg) for the visuals.

## 1. Transport — TLS

- The agent serves everything over TLS, **minimum TLS 1.2**
  (`agent/cmd/termctl-agent/main.go:67`, `MinVersion: tls.VersionTLS12`).
- The certificate is **self-signed, generated on first run** and cached
  (`agent/internal/certs/certs.go:25-70`):
  - Key: **ECDSA P-256** (`certs.go:37`)
  - Serial: 128-bit random (`certs.go:42`)
  - Validity: **10 years** (`certs.go:47`)
  - SANs: hostname, `hostname.local`, and all local IPs (`certs.go:51-52`)
- Cert (PEM) and EC private key are stored as plaintext files, key mode `0600`
  (`certs.go:26-27, 64-67`), under the platform config dir.
- The fingerprint is **SHA-256 of the DER cert**, uppercase hex (`certs.go:76-78`).

## 2. Trust — certificate pinning (TOFU)

- The iOS client verifies the server cert in a custom TLS verify block
  (`ios/Sources/AgentConnection.swift:38-58`): it computes the leaf cert's
  SHA-256 and compares to the pinned value.
- **Trust-on-first-use:** if nothing is pinned yet, it stores the fingerprint
  and accepts (`AgentConnection.swift:51-54`); on every later connection it is
  **strict** — a mismatch rejects the connection (`AgentConnection.swift:49-50`).
- The pin lives in the **iOS Keychain**, keyed `fp-<machine.id>`
  (`AgentConnection.swift:31, 141`).
- The fingerprint is also advertised in the Bonjour TXT record
  (`agent/internal/discovery/discovery.go:34`) and read by the client
  (`ios/Sources/Discovery.swift:45`) — convenient, but see the threat model.

## 3. Pairing & tokens

- **Pairing code:** 6 digits from `crypto/rand`
  (`agent/internal/auth/auth.go:107-113`); regenerated each agent start
  (`auth.go:43-47`).
- **Token:** 24 random bytes → **192 bits**, hex-encoded
  (`auth.go:115-120`).
- Codes and tokens are compared in **constant time** (`subtle.ConstantTimeCompare`,
  `auth.go:74` and `auth.go:62`).
- Tokens persist on the agent in `tokens.json` (map of token → device label),
  mode `0600` (`auth.go:29-31, 99-104`); they survive restarts.
- On the phone the token is stored in the **Keychain**, keyed `token-<machine.id>`
  (`AgentConnection.swift:116, 88`).

Flow (`agent/internal/wsapi/wsapi.go:84-100`):
1. Phone sends `hello {token?}`.
2. Valid token → `hello_ok` and the connection is authed (`wsapi.go:86-88`).
3. No/invalid token → `need_pairing` (`wsapi.go:90`); user types the code.
4. `pair {code}` → on match, mint+persist a token, reply `paired {token}`
   (`wsapi.go:93-100`).

## 4. Authorization gating

- Per-connection `authed` flag (`wsapi.go:47`).
- Everything except `hello` and `pair` is rejected until authed
  (`wsapi.go:79-82`, replies `"not authenticated"`).
- Binary stdin frames are **silently dropped** while unauthenticated
  (`wsapi.go:129-131`).
- See [auth-state.svg](diagrams/auth-state.svg) for the state machine.

## 5. Discovery

- Advertised as `_termctl._tcp` over mDNS/Bonjour
  (`discovery.go:16`), TXT records `version`, `os`, `fp`
  (`discovery.go:31-35`).
- Discovery is unauthenticated by design — it only reveals that an agent
  exists; connecting still needs the token.

## 6. Shell execution

- A session forks+execs a **login shell** (`$SHELL`, else `/bin/zsh` on macOS /
  `/bin/bash` on Linux) on a PTY (`agent/internal/ptyhost.go:73-84, 134-141`),
  `TERM=xterm-256color`.
- It runs **as the user who runs the agent**, with that user's full
  privileges and environment — **no sandbox**. The agent is the trust anchor;
  anyone who authenticates gets a real shell.

## 7. Network exposure

- Binds `:<port>` (default **7681**) on **all interfaces**
  (`main.go:65`). LAN-only is an **operational assumption**, not enforced in
  code — do not port-forward (`specs/04-prerequisites.md`).
- Endpoints: WebSocket at `/ws` and `/` (`main.go:53, 62`), `/healthz`
  (`main.go:54`).
- The WebSocket `Accept` uses `InsecureSkipVerify: true` (`wsapi.go:30`) to skip
  Origin checks — fine for native sockets (no Origin header), noted as a caveat
  for any browser/proxy client.

For the residual risks in all of the above, see
[threat-model.md](threat-model.md) and [hardening.md](hardening.md).
