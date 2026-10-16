---
status: in-progress
---

# Cloud Connect — Spec

Adds a second connection mode to the iPhone app: alongside **Local Connect**
(discover and pair with an agent on your LAN, as today), the app offers **Cloud
Connect** — a one-tap terminal against an agent we host. The same Cloud Connect
backend serves three jobs at once:

1. **App Review** — gives Apple's reviewer a fully working terminal with no Mac,
   no LAN, and no agent install. Closes the Guideline 2.1 testability gap.
2. **Try-before-you-host** — new users get a real shell in seconds, then learn
   they can run their own free agent for their own machines.
3. **Paid remote tier** — the basis for reaching a machine from anywhere (the
   product direction in [06-roadmap.md](06-roadmap.md) "Later").

> Decisions locked in:
> - **Two modes, one protocol.** Cloud Connect reuses the WSS + PTY protocol
>   from [05-protocol.md](05-protocol.md) unchanged. The *only* differences are
>   how the app gets an endpoint and how it authenticates.
> - **Ephemeral, isolated agents.** Each cloud session is a throwaway Docker
>   container running the existing `termctl-agent`, destroyed on disconnect or
>   after a hard TTL (default **10 minutes** for the free/demo tier).
> - **Hosting:** Hetzner Cloud (control plane + a pool of Docker hosts).
> - **Cloud transport trust is *stronger* than LAN.** Cloud endpoints use real
>   CA-signed TLS (Let's Encrypt), so the app does standard certificate
>   validation — no TOFU, no fingerprint pinning, no 6-digit pairing in cloud
>   mode.
> - This revises the "LAN-only, no cloud relay" decision in
>   [01-overview.md](01-overview.md): LAN stays the default and the privacy
>   anchor; cloud is opt-in.

## User experience

The machine list gains a header action:

```
 Terminals                                   [ Scan ]  [ ⚡ Cloud ]
 ───────────────────────────────────────────────────────────────
  laptopcomputer   Alex-MacBook            (LAN, discovered)
  server.rack      linux-box               (LAN, discovered)
 ───────────────────────────────────────────────────────────────
  ⚡ Cloud terminal — a sandbox shell, no setup        10 min free
```

1. Tap **⚡ Cloud terminal**.
2. The app calls our control plane; a container spins up (cold start ~1–3 s).
3. A live terminal appears — identical SwiftTerm view, same keys — running in
   the cloud sandbox. A banner shows the remaining time.
4. At the TTL (or on disconnect) the container is destroyed; the app shows
   "Session ended" with a "New cloud session" button.

Local Connect is unchanged: discover → pair (code or QR) → terminal.

## Architecture

```
 ┌─────────────────┐     1. POST /v1/cloud/sessions        ┌────────────────────────┐
 │  iPhone app     │ ───── (App Attest token) ───────────► │  Control Plane (api.)  │
 │                 │ ◄──── { wsURL, token, expiresAt } ──── │  - authn / attestation │
 │  SwiftTerm view │                                        │  - rate limit / quota  │
 └────────┬────────┘                                        │  - schedules container │
          │                                                 └───────────┬────────────┘
          │ 2. WSS (real TLS) + hello{token}                            │ docker run
          │                                                             ▼
          │                                  ┌──────────────────────────────────────┐
          │                                  │  Docker host (Hetzner)                │
          │       ┌──────────────────────┐   │  ┌────────────────────────────────┐  │
          └──────►│ Reverse proxy (Caddy)│──►│  │ ephemeral container            │  │
                  │  wildcard TLS, routes │   │  │  termctl-agent (preshared tok) │  │
                  │  sess-<id>.cloud.…    │   │  │   └─ /bin/bash (non-root)       │  │
                  └──────────────────────┘   │  │  TTL 10m · no host mounts       │  │
                                             │  └────────────────────────────────┘  │
                                             └──────────────────────────────────────┘
```

### Components

- **Control plane** (`api.termctl.app`): a small service that authenticates the
  app, enforces quota, schedules a container, and returns a connection blob. It
  never proxies terminal bytes.
- **Docker hosts:** Hetzner VMs (or a managed scheduler — Nomad/Kubernetes
  later) running the agent image from [`agent/Dockerfile`](../agent/Dockerfile).
- **Reverse proxy** (Caddy/Traefik): wildcard `*.cloud.termctl.app` with
  Let's Encrypt, routes each session's subdomain to its container, terminates
  TLS at the edge for the MVP.

## Connection blob & auth

`POST /v1/cloud/sessions` → 201:

```json
{
  "wsURL":     "wss://sess-7f3a91.cloud.termctl.app/ws",
  "token":     "<one-time 192-bit hex>",
  "expiresAt": "2026-06-18T02:40:00Z",
  "ttlSeconds": 600
}
```

- The control plane mints a per-session token and injects it into the container
  at launch (`TERMCTL_GRANT_TOKEN` env), so the agent accepts that token on
  `hello`. **No pairing code in cloud mode** — the app connects straight with
  `hello {token}` and is authed.
- The cert is CA-signed, so the app uses **standard TLS validation**; the
  custom verify block / fingerprint pin is bypassed for cloud endpoints.

### Required agent change (small)

Add a startup grant so the control plane can pre-authorize the session token:

- Read `TERMCTL_GRANT_TOKEN` (or `--grant-token`) on boot and insert it into the
  auth store as a valid device token. Everything else (`hello`, gating, PTY)
  is unchanged. (`agent/internal/auth`, `agent/cmd/termctl-agent`)

This is the *only* protocol-adjacent change; the wire format in
[05-protocol.md](05-protocol.md) is untouched.

## Session lifecycle & isolation

Each cloud session is hostile-by-default and disposable:

- **One container per session.** Image = `termctl-agent` + `bash`.
- **Non-root** user; **no host mounts**; read-only root FS where possible.
- **Resource caps:** CPU/memory/pids limits; disk quota.
- **Network egress policy:** restricted (no access to the control plane's
  internal network, metadata endpoints blocked).
- **Hard TTL:** killed at `expiresAt` (default 600 s). **Idle timeout** too
  (e.g. 120 s no I/O) to reclaim abandoned shells.
- **Destroyed** on WS close; no persistence between sessions.

## Security model

- **Transport:** real CA TLS end-to-end to the proxy; standard validation.
  *MVP caveat:* TLS terminates at the proxy, so the proxy host can see session
  bytes. Acceptable for a demo/sandbox. For the **paid privacy tier**, evolve to
  a **relay with end-to-end encryption** (agent ↔ phone keys the proxy can't
  read) — see Open questions.
- **No shell into our infrastructure.** The container is the blast radius:
  sandboxed, capped, egress-filtered, ephemeral. Treat every session as run by
  an attacker (because some will be).
- **Abuse control.** Require **App Attest / DeviceCheck** on the session request
  so only the genuine app can spawn containers; per-device rate limits and daily
  quota. Without this, the free tier becomes a crypto-miner buffet.
- **Privacy disclosure.** We now process user keystrokes server-side; update the
  App Store privacy labels and a short data-handling note.

## App Review story

With Cloud Connect, the reviewer needs nothing from us:

1. Install the app, tap **⚡ Cloud terminal**.
2. Get a working shell against our hosted sandbox in seconds.
3. App is demonstrably functional with no Mac, no LAN, no agent install.

Review notes: "Tap *Cloud terminal* on the first screen for a no-setup demo
session." Ensure the backend is provisioned and has capacity during review.

> The macOS/Linux agent is **not** part of this submission. It ships via
> Developer ID + notarization and is never seen by App Review. See
> [docs/security/README.md](../docs/security/README.md).

## Tiers (initial)

| Tier | Who | Limits |
|------|-----|--------|
| Demo/Free | anyone (App Attest) | 10-min sessions, N/day, shared pool |
| Local | anyone | unlimited, your own agent on your LAN — free forever |
| Cloud Pro (later) | subscribers (web billing) | longer/persistent sessions, remote-reach relay to *your* machines, E2E |

Billing happens on the **web**, not via IAP; the app only signs in to an
existing account (Guideline 3.1.3 multiplatform). See the monetization notes in
the project discussion.

## Non-goals (for v1 of this feature)

- Multi-user isolation *inside* one agent for Cloud Connect — still one shell
  per hosted agent. (The self-hosted agent now has guest spaces, `11`/`12`,
  which could be reused here.) Isolation
  is at the container boundary, one container per session.
- Persistent cloud workspaces / saved state — sessions are throwaway.
- End-to-end encryption past the proxy — deferred to the Pro relay.

## Milestones

### C0 — Dockerized agent (½ day) ✅ in progress
- `agent/Dockerfile` builds a runnable image; `--emit-status`/logs surface the
  pairing code. `docker run -p 7681:7681 termctl-agent:test`.

### C1 — Grant-token boot (½ day) ✅ done
- Implemented: `--grant-token` / `TERMCTL_GRANT_TOKEN` with `--grant-ttl`
  (default 10 min). The token is held in memory only and never written to
  `tokens.json`. The variable is removed from the environment before any
  shell starts. Test: `TestGrantToken` in `agent/internal/auth`.
- Agent accepts `TERMCTL_GRANT_TOKEN`; connect with a pre-issued token, no
  pairing. Integration test in `internal/wsapi`.

### C2 — Control plane MVP (2–3 days) — partial
- Exists in `cloud/controlplane`: a Docker Engine API client (create, start,
  remove, list, IP, byte counters, isolated bridge network), an in-memory
  quota limiter, and a Caddy admin-API route manager.
- Missing: App Attest verification, the session manager/reaper, the
  `POST /v1/cloud/sessions` HTTP API, `main`, the Caddyfile, and the deploy
  files.
- `POST /v1/cloud/sessions`: App Attest check → `docker run` with token + TTL →
  return the blob. Reaper kills expired/idle containers.
- Caddy wildcard TLS + per-session subdomain routing.

### C3 — App: Cloud Connect mode (2–3 days)
- "⚡ Cloud terminal" entry; call control plane; connect with standard TLS +
  token (skip TOFU/pairing for cloud endpoints); countdown banner; "session
  ended" state.

### C4 — Harden + ship for review (2–3 days)
- Rate limits, quotas, egress policy, resource caps, observability/alerting.
- Capacity test; submit with cloud demo as the review path.

### Later — Cloud Pro relay

> Update: the relay exists as `09-remote-tunnel.md` (AWS API Gateway WebSocket
> in eu-central-1, end-to-end TLS to the agent's pinned cert). It is separate
> from the Hetzner sandboxes described here.

- Outbound-tunnel relay so a subscriber reaches *their own* machine from
  anywhere, end-to-end encrypted past the relay. Web billing + account sign-in.

See also: [01-overview.md](01-overview.md) · [05-protocol.md](05-protocol.md) ·
[02-host-agent.md](02-host-agent.md) · [docs/security](../docs/security)
