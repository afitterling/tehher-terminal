# Termctl threat model

See [trust-boundaries.svg](diagrams/trust-boundaries.svg) for the visual.

## Assets to protect

| Asset | Why it matters |
|-------|----------------|
| The host shell | Authenticated owner access = **arbitrary code execution as the user**. This is the crown jewel. |
| Owner device tokens | A long-lived key to the host shell. Stored as SHA-256 hashes in `tokens.json` (`0600`); plaintext only in the phone's Keychain. |
| Guest credentials | `users.json` (`0600`) holds argon2id password hashes; guest tokens are short-lived and stored hashed. |
| TLS private key | Disclosure lets an attacker impersonate the agent (on the LAN *and* through the relay). Stored `0600`. |
| Pinned fingerprint | The client's only defense against agent impersonation, including by the relay. |
| Session I/O | Keystrokes and output may contain secrets (passwords, tokens, file contents). |
| **Session recordings** | Contain everything guests typed, **including passwords typed in guest shells**. Stored gzipped in `<audit>/recordings/` (`0700` folder); not encrypted at rest. |
| **Audit log** | Evidence of who did what. Integrity matters more than secrecy. Hash-chained, `uappnd` on macOS, single writer. |
| **Admin socket** | `admin.sock` (`0600`): full control over settings, users, spaces and logs, for anything running as the Mac user. |
| **Relay host key** | `relay.json` (`0600`): whoever holds it can take over the host id at the relay. That gives them denial of service or interception of connection attempts, **but not** the ability to read TLS without the agent's key. |
| Relay metadata (AWS) | Host id, client IPs, connection times and message volume, visible to the relay operator and in CloudWatch. |
| Mounted host folders | Whatever the admin mounts into a space, read-only or read-write, is exposed to the guest. |

## Trust boundaries

1. **Internet ↔ agent.** The agent is never directly reachable from the
   internet (no port forwarding). Remote clients come through the **relay**,
   which is treated as **untrusted for confidentiality**: it only ever sees TLS
   records. It is trusted for availability only.
2. **LAN ↔ agent.** The LAN is treated as **semi-hostile**: other devices,
   guests or a compromised router may be present. TLS, pinning, tokens and rate
   limits defend here.
3. **Owner phone ↔ agent.** The phone is **trusted after pairing**. A stolen,
   unlocked phone with the app is equivalent to a logged-in session (mitigated
   by the iOS passcode and Keychain).
4. **Guest ↔ space container ↔ Podman VM ↔ host.** A guest is **untrusted**.
   They get a shell inside a container: `uid 1000`, all capabilities dropped,
   `no-new-privileges`, read-only root filesystem, pids/memory/CPU limits and
   `--network none` by default. On macOS the container runs inside the Podman
   machine VM, which is a second boundary. The guest can only reach the host
   through the admin's mounts, and through the network if enabled for the
   space.
5. **Local processes ↔ admin socket.** Anything running as the Mac user can use
   the admin API. That is the same trust as the user's own files.

## Attackers considered

| Attacker | Position | Defended by |
|----------|----------|-------------|
| Passive sniffer | On the LAN, or in AWS on the relay path | TLS 1.2+ end to end |
| Active MITM (steady state) | LAN, or a malicious relay | Cert pinning: a forged cert doesn't match the pinned fingerprint |
| Active MITM (**first pairing**) | On the LAN before any pin exists | QR pairing pins out of band. ⚠️ Plain discovery is still TOFU |
| Malicious relay | Controls the AWS relay | Can't read or inject (TLS). Can drop or delay, and see metadata. ⚠️ A client **without a pinned fingerprint** would be MITM-able (`termctl-guest` requires `-fp`) |
| Unpaired peer (LAN or relay) | Can connect | Token gate; only `hello`/`pair`/`login` accepted |
| Pairing-code guesser | During a pairing window | 15-minute window, one pairing per window, per-IP limit (5 free tries, then up to 1 h lockout) and a global limit (30 free tries, then up to 5 min) |
| Password guesser | Anywhere reachable | argon2id, per-IP and per-username limits, 10-character minimum |
| Malicious guest | Inside a space | Container hardening (boundary 4), recording, per-space session cap, idle timeout, instant revocation |
| Revoked user or device still connected | Existing connection | Re-check on every control message, plus a 15 s sweeper that kills sessions |
| Host user or malware with the admin's rights | Local | ⚠️ **Not defended:** can use the admin socket, read recordings, clear `uappnd` and rewrite the entire audit chain (no external anchor yet) |

## In scope

- Confidentiality and integrity of session traffic on the LAN and through the
  relay.
- Preventing unpaired or unauthenticated clients from opening a shell.
- Preventing agent impersonation after the first pin (and at first pairing via
  QR).
- Confining guests to their granted spaces, and recording what they do.
- Detecting edits to individual audit entries and recordings.

## Out of scope (today)

- A hostile LAN during the **very first** non-QR pairing (TOFU window).
- A compromised host OS, or a malicious process running as the Mac user.
- Container or VM escape vulnerabilities in Podman or the kernel (mitigated
  only by keeping Podman updated).
- A stolen, unlocked phone (delegated to iOS device security).
- Mutual TLS / client-certificate auth (not implemented; token-only).

## Key residual risks

1. **Owner `cmd` is unconstrained.** Any owner client can run an arbitrary
   command instead of a login shell (`protocol.go:63`).
2. **Audit chain not anchored.** The chain detects single edits, but anyone with
   the admin's rights can recompute it entirely.
3. **No command or file-access logging inside spaces.** Only the terminal
   recording and a guest-editable bash history exist.
4. **Relay has no client auth.** Anyone who knows a host id can open byte
   streams to the agent (TLS and login still gate access). There's no WAF.
5. **Rootful Podman connection by default**
   (`config.go:81`, `podman-machine-default-root`).
6. **Space `network: true` is full network** (LAN and VM gateway included);
   there is no egress-only policy.
7. **Full fingerprint advertised over mDNS** (`discovery.go:34`).
8. **Recordings unencrypted at rest.** They contain typed secrets.
9. **TOFU first-connect MITM** for the non-QR LAN path.

These are tracked with proposed fixes in [hardening.md](hardening.md).
