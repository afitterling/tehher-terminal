---
status: in-progress
---

# Relay Client Auth & Audit Anchoring (contracts)

Implements [09](09-remote-tunnel.md) **T1** (client auth at the relay,
revocation at the relay) and **T3** (off-machine anchoring of the agent's audit
chain head, see [12](12-guest-access-and-audit.md)). This file is the shared
contract between the agent (`agent/`), the relay and anchor API (`sst/`) and the
clients (`ios/`, macOS client, `termctl-guest`).

> Decisions:
> - **The agent is the authority.** It already knows its owner devices and
>   guests, so it signs relay access tokens itself with a per-host Ed25519
>   key. The relay only verifies signatures; no account system is needed for
>   T1. (Accounts/Cognito stay possible later for multi-machine listing.)
> - **One host signing key** (`<configDir>/host-sign.key`, 0600, Ed25519) with
>   domain-separated messages for relay tokens and audit anchors.
> - Relay auth is an **extra gate** in front of the unchanged end-to-end TLS +
>   agent auth. It stops strangers from reaching the agent at all.

## Host signing key

- Created on first use. Public key = 32 bytes, sent as unpadded base64url.
- `GET /v1/status` includes `signPublicKey`.

## Relay access tokens (T1)

Format: `<payloadB64>.<sigB64>` (both unpadded base64url).

- `payload` = JSON `{"v":1,"h":"<hostId>","s":"<subject>","iat":<unix seconds>,"exp":<unix seconds>,"n":"<random 8-byte hex>"}`
- `sig` = Ed25519 over the ASCII bytes `termctl-relay-access-v1.` + `payloadB64`.
- Subjects: `owner:<tokenId>` (a paired device) or `guest:<username>`.
- Expiry: owner tokens 365 days; guest tokens end at the user's
  `accessUntil`, or 30 days if unset.

### Agent ↔ relay

- The agent adds `&tpk=<publicKeyB64>` when it connects as `role=agent`. The
  relay stores it in the host row **only after** the host key check passed.
- New agent → relay frame: `r<subject> <exp> <nbf>` refuses that subject's
  tokens issued before `nbf` (`iat < nbf`), until `exp`. The relay stores
  `pk = rev#<hostId>#<subject>` with `nbf` and DynamoDB TTL `exp`, and drops
  that subject's live client connections. Conn rows record `subject`. Tokens
  issued later, for example a re-invite after a password reset, work without
  lifting the revocation. A frame without `nbf` means "refuse all".
- The agent sends `r` frames when an owner device is revoked, a guest is
  deleted or disabled, or a guest's password is reset. On every (re)connect
  it resends all revocations that haven't expired yet (kept in
  `<configDir>/relay-revocations.json`).

### Client → relay

- `role=client&host=<hostId>&token=<access token>`.
- The relay refuses (401) unless:
  - `payload.h == host`;
  - `exp` is in the future;
  - the signature verifies with the host's stored `tpk`;
  - the subject is not revoked for this token, i.e. no revocation item exists
    with `iat < nbf`. A token without `iat` counts as revoked whenever a
    revocation item exists.
- On success the conn row stores `subject`, and the `o` frame to the agent
  becomes `o<connId> <clientIp> <subject>`. The agent writes the subject into
  the audit log (`relaySubject`).

### Getting a token

- **Owner:**
  - `paired` includes `relayToken` when the relay is enabled.
  - A `hello` from an owner over the LAN refreshes it: `hello_ok.relayToken`
    is issued when the current one expires within 30 days, or always for
    simplicity.
- **Guest:**
  - `logged_in` includes `relayToken`.
  - The admin can also create an invite before the guest ever connects:
    `POST /v1/users/{name}/invite` returns
    `{"url": "termctl://join?host=<lan host>&port=<p>&fp=<fp>&relay=<relayURL>&hid=<hostId>&user=<name>&rt=<relayToken>", "relayToken": "...", "expires": "..."}`.
    The URL is URL-encoded and has no password; the admin shares the password
    separately.
- Protocol fields ([05](05-protocol.md)): `relayToken` (string) on
  `paired`, `hello_ok` and `logged_in`. The pairing QR (`termctl://pair`) may
  also carry `rt`.

## Audit anchoring (T3)

The agent periodically sends its chain head to an anchor API that stores it in
S3 with Object Lock (compliance mode). If the local log is later rewritten,
the anchored heads no longer match.

- Settings: `anchorURL` (for example
  `https://<id>.execute-api.eu-central-1.amazonaws.com`) and
  `anchorIntervalMinutes` (default 15). It requires the relay identity
  (`relay.json`), which is created on demand even if the tunnel is off.
- Anchor record: `{"hostId","seq","hash","ts","pubkey","sig"}`, where
  `sig` = Ed25519 over `termctl-anchor-v1\n<hostId>\n<seq>\n<hash>\n<ts>`
  (base64url), `ts` = RFC3339 UTC.
- `POST <anchorURL>/v1/anchors`:
  - Header `Authorization: Termctl <hostId>:<hostKey>`.
  - The API checks `sha256(hostKey)` against the relay's `host#<hostId>`
    `keyHash`, verifies `sig`, and pins `pubkey` on first use (`anchorkey#<hostId>`).
  - It writes `anchors/<hostId>/<seq 20-digit zero-padded>.json`.
  - Returns 201 `{"key": ...}`. 409 if that seq already exists with a
    different hash; that difference is itself evidence.
- `GET <anchorURL>/v1/anchors/<hostId>?after=<seq>&limit=<n≤500>` (same auth)
  returns `[{record}...]` ascending.
- Agent:
  - Pushes after every `session_end` and every interval, if the head moved.
  - Records `anchor_ok` / `anchor_fail` audit entries. It does not record an
    `anchor_ok` for its own anchor write, to avoid loops: it logs
    `anchor_fail` only when a push fails, and keeps the last anchored seq
    in memory and in `<configDir>/anchor-state.json`.
  - `termctl-agent audit verify --remote` fetches the anchors and checks that
    each anchored `(seq, hash)` exists in the local chain.
  - `POST /v1/audit/verify?remote=1` does the same for the Mac app.

## Grant token (07 C1)

- `--grant-token <hex>` or `TERMCTL_GRANT_TOKEN`: inserted at boot as an
  in-memory owner token labelled `grant`. It is not persisted and expires
  with `--grant-ttl` (default 10 minutes).

## Agent-setup contracts (10) used by the TUI and the Mac app

- Settings gain `ownerStartDir` (default `$HOME`) and `allowedDirs`
  (default `[ownerStartDir]`).
- `create_session.cwd` (owner only): it must be inside `allowedDirs` after
  canonicalising, otherwise `error "folder not allowed"`.
- `POST /v1/settings/validate`, body = `Settings`, returns
  `{"ok":bool,"errors":[{"field":"sandboxRoot","message":"..."}]}`.
  It never saves.
- `GET /v1/fs/list?path=<abs>` returns
  `{"path":"<canonical>","parent":"<canonical or empty>","entries":[{"name":"x","path":"/abs/x"}]}`.
  Directories only, no hidden entries unless `&hidden=1`.

## Spaces additions (11)

- `Limits.networkMode`: `none` | `egress` | `full`. The legacy
  `network: true` maps to `full`. `egress` uses the podman network
  `termctl-egress` (created on demand), and firewall rules inside the podman
  VM drop traffic from its subnet to RFC 1918, link-local, CGNAT and the VM
  gateway.
- `Space.ephemeral`: the home folder is a tmpfs, and the container is removed
  when its last session ends.
- Owner sessions may pass `space`: the shell runs in that space and is always
  recorded. Owners don't need the consent step.

## Implementation notes

- **Agent:**
  - `internal/hostkey` (key, tokens, anchor message)
  - `internal/relayauth` (issue, revoke, resend; the issued-at time is never
    before a revocation's not-before)
  - `internal/tunnel` (`tpk`, subject in the `o` frame, `r` frames)
  - `internal/wsapi` (`relayToken` in welcome replies, subject binding,
    `via`/`relaySubject` in audit data)
  - `internal/adminapi` (invite, revoke hooks)
  - `internal/anchor`, and `termctl-guest -join/-relay-token`
- **Relay and anchor API:** `sst/relay/src/{relay,crypto}.ts`,
  `sst/anchor/src/{core,anchor}.ts`.
- **Resolved details:**
  - the relay accepts `iat` up to 300 s in the future (clock skew);
  - revocations are capped at 400 days;
  - a repeated anchor POST with the same hash returns 200;
  - an anchor `ts` may be at most 10 min in the future;
  - when the agent disconnects, the relay sends `c` to every client and
    drops them.
- **Deploying:** the relay refuses every client of a host that hasn't
  registered a `tpk`, so agents older than this change can't accept relay
  clients once the new relay is deployed.
- **Not deployed yet:** `cd sst && npx sst deploy --stage dev` (needs approval).
