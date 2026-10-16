---
status: in-progress
---

# Remote Tunnel (reach this computer from anywhere via AWS)

Lets a client reach an agent on **your own machine** from outside the LAN
(mobile data, another network), through a relay running on AWS. This is the
"Later — Cloud Pro relay" item in [07-cloud-connect.md](07-cloud-connect.md).

> Decisions (locked in):
> - **Outbound only from the home machine.** The agent dials *out* to the
>   relay. No inbound ports, no port forwarding, no UPnP, no public IP.
> - **The relay is blind.** Clients run TLS *through* the relay to the agent's
>   own self-signed certificate, pinned by fingerprint. The relay routes
>   ciphertext and never holds session keys. A compromised relay can drop or
>   delay traffic, but can't read or inject keystrokes.
> - **Same security model as the LAN.** Relayed clients are handed to the
>   agent's normal TLS + WebSocket server, so pairing, guest login, roles,
>   spaces, rate limits and the audit log apply unchanged. The tunnel is
>   transport only, never a bypass.
> - **Opt-in per machine.** `relayEnabled` is off by default. LAN stays the
>   default ([01-overview.md](01-overview.md)).
> - **Hosting:** AWS API Gateway **WebSocket API + Lambda + DynamoDB** in
>   **eu-central-1** (Frankfurt, for latency from Germany). It is part of the
>   SST app `tether` (whose home region is us-east-1), through a per-resource
>   `aws.Provider` override (`sst/sst.config.ts`).

## Status

- **T0 done and verified live.** The `dev` stage is deployed at
  `wss://suzjpjmk61.execute-api.eu-central-1.amazonaws.com/$default`. A guest
  session through AWS worked end to end: login, consent, a shell in a Podman
  space, and a `seq 1 5000 | md5sum` output matching the local checksum.
- The first live run found that API Gateway delivers frames **out of order**
  (TLS `bad record MAC`). Sequence numbers and reordering fixed it; see below.

## Architecture

```
  client (anywhere)            AWS eu-central-1 (SST app "tether")          home machine (behind NAT)
 ┌────────────────┐  wss   ┌──────────────────────────────────────┐  wss   ┌──────────────────────┐
 │ termctl-guest  │ ─────► │ API Gateway WebSocket API "Relay"    │ ◄───── │ termctl-agent        │
 │ (iOS: planned) │        │  $connect / $disconnect / $default   │ (out-  │  internal/tunnel     │
 │                │        │   → Lambda (relay/src/relay.ts)      │ bound) │  → same TLS+WS server │
 │ TLS to pinned  │ ◄══════ TLS records, base64 in text frames ══════════► │  pinned self-signed  │
 │ agent cert     │        │ DynamoDB "RelayTable" (hosts, conns) │        │  cert                │
 └────────────────┘        └──────────────────────────────────────┘        └──────────────────────┘
```

### Components

- **Relay API:** `sst.aws.ApiGatewayWebSocket("Relay")` with three routes that
  all go to one Lambda module, `sst/relay/src/relay.ts` (Node, arm64, 256 MB):
  - `connect` validates and registers the connection;
  - `message` forwards frames with `PostToConnection`;
  - `disconnect` cleans up.

  Stage throttling is 200 requests/s with a burst of 400, to cap the cost of
  abuse (`sst.config.ts:51-52`).
- **Registry:** `sst.aws.Dynamo("RelayTable")`, one table keyed by `pk`:
  - `host#<hostId>` → `{keyHash, agentConn, agentSince}`
  - `conn#<connId>` → `{role, hostId, expires}`. `expires` is a TTL attribute
    set to 3 h, because API Gateway cuts connections at 2 h.
- **Agent tunnel client:** `agent/internal/tunnel`. It keeps one outbound
  WebSocket open with reconnect and backoff (1 s → 60 s). Each relayed client
  becomes a virtual `net.Conn` handed to `http.Server.ServeTLS` on the agent's
  normal handler (`agent/cmd/termctl-agent/main.go:147-156`).
- **Client:** `termctl-guest -relay <url> -hostid <id> -fp <sha256>`
  (`agent/cmd/termctl-guest`). `-fp` is **mandatory** with `-relay`, so the
  relay can't impersonate the agent. The iOS relay transport is not built yet.

## Identity & trust

1. **Host identity.** On first enable, the agent creates `relay.json` (mode
   `0600`) in its config folder with a random 16-char `hostId` and a 256-bit
   `key` (`tunnel.go:49`).
2. **Agent → relay.** `?role=agent&host=<hostId>&key=<key>`. The first agent to
   use a host id claims it: the relay stores `sha256(key)`. Later connections
   must present a key with the same hash (constant-time compare), or they get
   HTTP 403 (`relay.ts:133`). A new agent connection replaces and drops the old
   one.
3. **Client → relay.** `?role=client&host=<hostId>`. The relay returns 404 if
   the host is unknown or its agent is offline. **There is no relay-level
   client authentication yet.** Anyone who knows a host id can open a byte
   stream to that agent, and the agent's TLS, pairing, login and rate limits
   are the gate.
4. **End to end.** The client does a TLS handshake with the agent over the
   stream and checks the leaf certificate's SHA-256 against the pinned
   fingerprint. That fingerprint comes from the macOS app, QR or admin; it is
   not trust-on-first-use over the relay. Everything, including the protocol in
   [05-protocol.md](05-protocol.md), runs inside that TLS session. This uses
   the same vetted TLS stack as the LAN path
   ([transport-encryption.md](../docs/security/transport-encryption.md)),
   instead of a separate Noise layer.

## Wire format

Full table in [05-protocol.md § Relay framing](05-protocol.md#relay-framing).
In short:
- text frames `d<seq> <base64>` (client leg) and `d<connId> <seq> <base64>`
  (agent leg);
- `o<connId> <ip>` when a client connects, `c…` when one closes;
- `p` keepalives.

The relay forwards everything after the connection id as-is. It never decodes
payloads.

## API Gateway limits and how they're handled

| Limit | Handling |
|-------|----------|
| 2 h maximum connection duration | Agent reconnects automatically. Client sessions end at 2 h, and the client reconnects and opens a new session. Terminal sessions don't survive a reconnect today. |
| 10 min idle timeout | Keepalive `p` from both ends every 4 min |
| 32 KB frame size (128 KB message) | 16 KB chunks before base64 (`tunnel.go:40`) |
| No ordering guarantee (one Lambda per message, concurrent) | Per-direction `seq` and a reorder buffer at both ends (max 512 pending) |
| Per-message pricing, and a Lambda call per keystroke | Stage throttling; per-container caches in the Lambda (connection 60 s, host 10 s) to skip DynamoDB reads |
| Latency | One Lambda hop per frame. Acceptable for interactive shells in the live test; not measured under load |

If these limits bite (long sessions, bulk output, cost), the planned fallback
is a Fargate/NLB relay doing raw TLS passthrough. The agent-side tunnel
abstraction stays the same.

## Auditability

What exists today:
- **Agent side:** every connection that arrives through the relay is logged in
  the agent's hash-chained audit log with `via: "relay"` and the client IP the
  relay reported. Login, pairing, sessions and admin actions are logged exactly
  as on the LAN ([12-guest-access-and-audit.md](12-guest-access-and-audit.md)).
- **AWS side:** only the defaults are in place. API Gateway and Lambda write to
  CloudWatch Logs, and the account's CloudTrail records infrastructure changes.
  The relay emits **no** structured audit events of its own yet.

Not done yet (see milestones):
- structured relay events (connect, disconnect, auth failures, bytes) with
  retention;
- anchoring the agent's audit **chain head** to an S3 bucket with Object Lock,
  so a rewritten local chain becomes detectable.

## Privacy

- Terminal content never leaves the machine unencrypted and is never stored in
  AWS. The relay only sees TLS records.
- The relay does see metadata: host id, client IP, connection times and
  message volume. State this in the privacy policy.

## Non-goals (v1)

- Peer-to-peer or NAT hole punching: the relay is always in the path.
- A browser client.

## Milestones

- **T0 — Relay (done):** API Gateway + Lambda + DynamoDB in eu-central-1,
  agent tunnel client, `termctl-guest -relay`, end-to-end TLS, seq/reorder, and
  a live test.
- **T1 — Client auth at the relay (built, not yet deployed):**
  - Instead of accounts, the agent signs Ed25519 relay access tokens itself
    (`agent/internal/hostkey`, `agent/internal/relayauth`) and registers its
    public key (`tpk`) with the relay.
  - The relay refuses clients without a valid, unrevoked token
    (`sst/relay/src/crypto.ts`, `relay.ts`).
  - Revocation uses not-before semantics (`r<subject> <exp> <nbf>`) and is
    resent on every reconnect.
  - A relayed client can only authenticate as its token's subject.
  - Owners get tokens in `paired`/`hello_ok`, guests in `logged_in`, and
    invites via `POST /v1/users/{name}/invite`.
  - Contract: [14](14-relay-auth-and-anchoring.md). Accounts/Cognito remain
    optional, for listing several machines.
- **T2 — iOS relay transport (done in the app, not live-tested):** Network.framework can't layer TLS over a
  custom stream, so this needs a user-space TLS (e.g. SwiftNIO-SSL) over the
  relay WebSocket, plus the "Reachable from anywhere" toggle and host id in the
  pairing QR.
- **T3 — Audit pipeline (built, not yet deployed):**
  - JSON relay events in CloudWatch.
  - An anchor API (`sst/anchor`) writes the agent's signed chain heads to an
    S3 bucket with Object Lock: COMPLIANCE 365 d in production, GOVERNANCE 1 d
    elsewhere.
  - Agent: `agent/internal/anchor` pushes after every session and every
    interval. `termctl-agent audit verify --remote` / `POST /v1/audit/verify?remote=1`
    detects a rewritten log; a test proves that a full, internally consistent
    rewrite is caught.
  - Alarms: relay denial spikes and anchor conflicts → SNS topic
    `TermctlAlerts` (no subscription yet).
  - Not done: a new-country/ASN alarm.
- **T4 — macOS UX:** relay toggle, status (`GET /v1/status` → `relay`), and
  host id in [08-macos-app.md](08-macos-app.md).
- **T5 — Harden:** quotas per host, a load test, and a threat-model update.
  Decide on Fargate if the API Gateway limits bite.

## Open questions

- **WAF:** AWS WAF can't be attached directly to an API Gateway *WebSocket*
  API, as far as we know (it supports REST APIs). Confirm this, and decide
  whether stage throttling plus T1 tickets are enough, or whether a CloudFront
  front is needed.
- Multi-region vs. Frankfurt only.
- Pricing tier and bandwidth limits (Cloud Pro, per [07](07-cloud-connect.md)).
- Consolidate the Hetzner Cloud Connect sandboxes and this AWS relay on one
  provider?
- Default retention for relay metadata.

See also: [05-protocol.md](05-protocol.md) · [07-cloud-connect.md](07-cloud-connect.md)
· [08-macos-app.md](08-macos-app.md) · [docs/security](../docs/security)
