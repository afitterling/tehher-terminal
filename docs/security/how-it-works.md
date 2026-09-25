# How Termctl security works (as implemented)

A factual walkthrough of the mechanisms in the code today, with `file:line`
references. See [architecture.svg](diagrams/architecture.svg) and
[pairing-sequence.svg](diagrams/pairing-sequence.svg) for the visuals.

## 1. Transport — TLS

- The agent serves everything over TLS, **minimum TLS 1.2**
  (`agent/cmd/termctl-agent/main.go:138`, `MinVersion: tls.VersionTLS12`).
- The certificate is **self-signed, generated on first run** and cached
  (`agent/certs/certs.go:25-70`):
  - Key: **ECDSA P-256** (`certs.go:37`)
  - Serial: 128-bit random (`certs.go:44`)
  - Validity: **10 years** (`certs.go:47`)
  - SANs: hostname, `hostname.local`, and all local IPs (`certs.go:51-52`)
- The cert (PEM) and EC private key are plaintext files, both mode `0600`
  (`certs.go:64,67`), in the config folder (`~/Library/Application
  Support/termctl-agent`, or `$TERMCTL_CONFIG_DIR`, `main.go:278`).
- The fingerprint is the **SHA-256 of the DER cert**, uppercase hex
  (`certs.go:75-76`).
- The same TLS server also serves clients arriving through the relay
  (`main.go:154`, §9).

## 2. Trust — certificate pinning

- The iOS client verifies the server cert in a custom TLS verify block
  (`ios/Sources/AgentConnection.swift:49-64`). It computes the leaf cert's
  SHA-256 and compares it to the pinned value.
- **QR pairing** pins the fingerprint from the QR before connecting. Without a
  pin, the client **trusts on first use**: it stores the fingerprint and accepts
  (`AgentConnection.swift:61-62`). On every later connection it is **strict**:
  a mismatch rejects the connection (`AgentConnection.swift:59-60`).
- The pin lives in the **iOS Keychain** under `fp-<machine.id>`
  (`AgentConnection.swift:36, 172`).
- `termctl-guest` requires `-fp` whenever it uses the relay.
- The fingerprint is also advertised in the Bonjour TXT record
  (`agent/discovery/discovery.go:34`) and read by the client
  (`ios/Sources/Discovery.swift:45`). That is convenient, but see the threat
  model.

## 3. Owner pairing & tokens

- **Pairing code:** 6 digits from `crypto/rand` (`agent/internal/auth/auth.go:639`).
  - Valid for **15 minutes** after start (`auth.go:175`).
  - Valid for **one** successful pairing: it is cleared on success
    (`auth.go:321`).
  - `POST /v1/pairing` opens a new 10-minute window (`NewPairingCode`,
    `auth.go:178`).
- **Rate limits:** failed codes count per IP (5 free tries, then 30 s doubling
  up to 1 h) and globally (30 free tries, then 10 s doubling up to 5 min)
  (`auth.go:152-153`, `Pair` at `auth.go:307`).
- **Token:** 24 random bytes (192 bits), hex (`auth.go:647`).
- The code is compared in **constant time** (`auth.go:315`). Tokens are looked
  up by their SHA-256.
- Tokens persist in `tokens.json` **as SHA-256 hashes**. The file is v2 format,
  written atomically with mode `0600` (`auth.go:613-632`). Each record holds a
  public id (the first 12 hex chars of the hash), label, role, user, created,
  expires, last used and last IP. A v1 file with plaintext tokens is migrated on
  load (`auth.go:189-227`).
- On the phone, the token is stored in the **Keychain** under `token-<machine.id>`
  (`AgentConnection.swift:105, 149`).

## 4. Guest login

- Guests are created by the admin (`POST /v1/users`) and stored in `users.json`
  (`0600`).
- Passwords are **argon2id** (m=64 MiB, t=3, p=2), PHC-encoded
  (`auth/password.go:15-36`), and verified in constant time
  (`password.go:58`). The minimum length is 10 characters.
- `Login` (`auth.go:335`):
  - checks unknown usernames against a dummy hash (`auth.go:342`), so timing
    doesn't reveal which names exist;
  - rate-limits per IP and per username;
  - requires the user to be enabled and inside their access window;
  - mints a guest token that expires after `guestTokenTTLHours`, capped at
    `accessUntil`.
- Before a guest's first session they must accept the consent notice
  (`consent`). The accepted notice version is stored per user, and logged as
  `consent_ack`.

## 5. Authorization gating

- Per-connection identity `c.ident` (role, user, token id).
- Everything except `hello`, `pair` and `login` is rejected until authenticated
  (`agent/internal/wsapi/wsapi.go:202`, reply `"not authenticated"`). Binary
  stdin frames are **silently dropped** while unauthenticated (`wsapi.go:468`).
- **On every control message** after authentication, the token is re-checked
  (`wsapi.go:209`). A revoked or expired token, a disabled user or a closed
  access window ends the connection with `"access revoked"`.
- **Sweeper** (`Sweep`, `wsapi.go:83`, every 15 s from `main.go:113`, and after
  every admin change):
  - kills owner sessions whose token was revoked;
  - kills guest sessions whose token, user, window or grant is gone, or which
    are idle too long, or when guest access is switched off.
- A client can only drive sessions it opened on the same connection (`mine`,
  `wsapi.go:329`).
- **Owner** `create_session` → a host shell (§8). **Guest** `create_session` →
  only in a granted, existing space, after consent, under the per-space session
  cap, and only if recording starts (`wsapi.go:386-454`). A guest's `cmd` is
  ignored.
- See [auth-state.svg](diagrams/auth-state.svg) for the state machine.

## 6. Spaces (guest sandbox)

- `podman create` arguments (`agent/internal/spaces/driver.go:107`):
  - `--user space` (uid 1000);
  - `--cap-drop=ALL`, `--security-opt no-new-privileges`, `--read-only` root;
  - `/tmp` as a `nosuid,nodev` tmpfs;
  - pids/memory/CPU limits;
  - `--network none` unless enabled for the space;
  - the home folder `<sandboxRoot>/<id>/home` mounted rw;
  - admin mounts at `/mnt/<name>`, ro or rw.
- Every guest terminal is `podman --connection <c> exec -it --user space … /bin/bash -l`
  on a PTY (`driver.go:155`), tagged with `TERMCTL_SESSION` / `TERMCTL_SPACE`.
- Mount validation (`spaces.go:212`):
  - the path must be absolute and must exist, after resolving symlinks;
  - it must sit under `sharedPaths` (default `/Users`);
  - it can't be `/`, `/Users` or `$HOME`;
  - it may neither be inside nor contain `~/Library`, `~/.ssh`, `~/.gnupg`,
    `~/.config`, `~/.local`, `~/.aws`, `~/.kube`, `~/.docker`, the config folder
    or the audit folder.
- The image (embedded `spaces/image/Containerfile`) strips setuid/setgid bits
  and ships no `sudo`.

## 7. Audit log & recordings

- A hash-chained JSONL log (`agent/internal/audit/audit.go`):
  - each entry carries `prev` and a SHA-256 `hash` over its canonical JSON
    (`audit.go:131, 189`);
  - `Verify` (`audit.go:260`) finds edited, deleted, inserted or reordered
    lines;
  - the active file gets the macOS user append-only flag (`audit.go:184`,
    `flags_darwin.go:7`);
  - `Open` takes an exclusive `flock` so only one agent writes the chain
    (`audit.go:80`).
- Every guest session is recorded as asciicast v2 with input, output and
  resize events (`recorder.go:39`). The recording is gzipped on close, and its
  SHA-256 goes into `session_end` (`recorder.go:113`).
- `termctl-agent audit verify [DIR]` (`main.go:226`); daily retention pruning
  (`main.go:212`).
- Details and the event catalogue: `specs/12-guest-access-and-audit.md`.

## 8. Shell execution (owner)

- An owner session forks+execs `cmd` if given, otherwise a **login shell**
  (`$SHELL`, else `/bin/zsh` on macOS / `/bin/bash` on Linux), with `-l`, on a
  PTY in `$HOME` (`agent/internal/ptyhost/ptyhost.go:151-163`,
  `TERM=xterm-256color`).
- It runs **as the user who runs the agent**, with that user's full privileges
  and environment, **no sandbox**. Anyone with an owner token gets a real
  shell.

## 9. Relay tunnel

- Opt-in (`relayEnabled`, `relayURL`). The agent dials out to the AWS API
  Gateway WebSocket relay (`agent/internal/tunnel/tunnel.go`) with the host id
  and key from `relay.json` (`0600`, `tunnel.go:49`). The relay stores only
  `sha256(key)` and refuses a different key for a claimed host id with HTTP 403
  (`sst/relay/src/relay.ts:133`).
- Each relayed client becomes a virtual `net.Conn` served by the **same** TLS
  server (`main.go:147-156`). The client's TLS terminates at the agent, so the
  relay only sees ciphertext.
- Frames carry a per-direction sequence number and are reordered, because API
  Gateway doesn't preserve order (`tunnel.go:454`). Unread inbound data is
  capped at 8 MB per client (`tunnel.go:305`).
- `TagConn` (`wsapi.go:70`) marks relayed connections, so audit entries carry
  `via: "relay"` and the client IP the relay reported.

## 10. Admin API

- HTTP+JSON on a unix socket `<configDir>/admin.sock`, created mode `0600` in a
  `0700` folder (`agent/internal/adminapi/adminapi.go:62-70`). It is never on
  the network. Routes are at `adminapi.go:90-121`. Every change is logged with
  role `admin`.

## 11. Discovery

- Advertised as `_termctl._tcp` over mDNS/Bonjour (`discovery.go:16`), with TXT
  records `version`, `os` and `fp` (`discovery.go:31-35`).
- Discovery is unauthenticated by design. It only reveals that an agent exists;
  connecting still needs a token or login.

## 12. Network exposure

- Binds `<bind>:<port>` (default all interfaces, port **7681**;
  `main.go:136`). Don't port-forward; use the relay for remote access.
- Endpoints: the WebSocket at `/ws` and `/` (`main.go:124, 133`), and
  `/healthz` (`main.go:125`). `ReadHeaderTimeout` is 10 s.
- The WebSocket `Accept` uses `InsecureSkipVerify: true` (`wsapi.go:53`) to skip
  Origin checks. That's fine for native sockets (no Origin header); it's a
  caveat for any browser client.

For the residual risks in all of the above, see
[threat-model.md](threat-model.md) and [hardening.md](hardening.md).
