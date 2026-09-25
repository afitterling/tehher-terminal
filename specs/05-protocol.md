---
status: implemented
---

# Wire Protocol (client ⇄ agent)

A small protocol over a single **TLS WebSocket** per machine. Two kinds of
frames:

- **Control frames** — JSON text frames (auth, session lifecycle, resize).
- **Data frames** — binary frames carrying raw PTY bytes, tagged with a
  session id.

One socket multiplexes several terminals by session id.

Source of truth: `agent/protocol/protocol.go` (types and fields) and
`agent/internal/wsapi/wsapi.go` (behaviour). The agent accepts the WebSocket
upgrade at **`/ws` and at `/`** (the iOS app connects to the Bonjour service
endpoint and can't set a path) — `agent/cmd/termctl-agent/main.go:124,133`.

## Transports

| Transport | How the client gets there | TLS |
|-----------|---------------------------|-----|
| **LAN** | Bonjour `_termctl._tcp` or host:port → `wss://host:7681/` | Agent's self-signed cert, pinned by SHA-256 fingerprint |
| **Relay** | `wss://<relay>?role=client&host=<hostId>`, then TLS *inside* the relayed messages ([Relay framing](#relay-framing)) | Same agent cert, same pin — the relay never holds keys |

Everything above the transport (control + data frames) is identical on both.

## Roles

A connection authenticates as one of two roles (`protocol.go:36-37`):

- **`owner`** — a device paired with the 6-digit code. Gets host shells as the
  Mac user.
- **`guest`** — a person the admin created, logging in with username and
  password. Only ever gets shells **inside the Podman spaces they were
  granted** ([11-sandbox-podman.md](11-sandbox-podman.md),
  [12-guest-access-and-audit.md](12-guest-access-and-audit.md)).

## Connection lifecycle

```
client                               agent
  │   TLS handshake (cert pinned) ──►  │
  │                                    │
  │ owner, returning:                  │
  │   {"type":"hello","token":…} ────► │
  │  ◄── {"type":"hello_ok","role":"owner"}   (or need_pairing)
  │ owner, first time:                 │
  │   {"type":"pair","code":"123456","label":"Alex's iPhone"} ─►
  │  ◄── {"type":"paired","token":…,"role":"owner"}
  │ guest:                             │
  │   {"type":"login","username":"bob","password":…,"label":…} ─►
  │  ◄── {"type":"logged_in","token":…,"role":"guest",
  │        "spaces":[{"id":"lab","name":"Lab"}],
  │        "notice":"This session is recorded…","needsConsent":true}
  │   {"type":"consent"} ───────────►  │   (once per notice version)
  │  ◄── {"type":"consent_ok"}         │
  │                                    │
  │   {"type":"list_sessions"} ──────► │
  │  ◄── {"type":"sessions","sessions":[…],"spaces":[…]}
  │   {"type":"create_session","cols":80,"rows":24,"space":"lab"} ─►
  │  ◄── {"type":"session_started","id":"s1","space":"lab"}
  │  ══ binary: [s1][stdin bytes] ══►  │   → PTY
  │  ◄═ binary: [s1][stdout bytes] ══  │   ← PTY
  │   {"type":"resize","id":"s1","cols":120,"rows":30} ─►
  │   {"type":"close","id":"s1"} ────► │
  │  ◄── {"type":"session_closed","id":"s1","exitCode":0,"reason":"…"}
```

A guest reconnecting sends `hello` with the token from `logged_in`; the reply
is `hello_ok` with the same guest fields (`welcome`, `wsapi.go:310`).

## Control messages (JSON)

| `type` | Direction | Fields |
|--------|-----------|--------|
| `hello` | →agent | `token` |
| `hello_ok` | →client | `serverVersion`, `role`, `relayToken?`; guests also `spaces`, `notice`, `needsConsent` |
| `need_pairing` | →client | — (also the reply to an unknown, revoked or expired token, guest tokens included) |
| `pair` | →agent | `code` (6 digits), `label?` (device name shown to the admin; default `iphone`) |
| `paired` | →client | `token`, `role` (`owner`), `serverVersion`, `relayToken?` |
| `login` | →agent | `username`, `password`, `label?` |
| `logged_in` | →client | `token`, `role` (`guest`), `serverVersion`, `spaces`, `notice`, `needsConsent`, `relayToken?` |
| `consent` | →agent | — (guest accepts the current recording notice) |
| `consent_ok` | →client | — |
| `list_sessions` | →agent | — |
| `sessions` | →client | `sessions: [{id, title, cols, rows, space?}]`; guests also `spaces` |
| `create_session` | →agent | `cols`, `rows`; owner: `cmd?`, `cwd?` (must be inside `allowedDirs`), `space?` (shell inside that space, always recorded); guest: `space` (required) |
| `session_started` | →client | `id`, `space?` |
| `resize` | →agent | `id`, `cols`, `rows` |
| `close` | →agent | `id` |
| `session_closed` | →client | `id`, `exitCode`, `reason?` |
| `error` | →client | `message` |

`SpaceInfo` is `{id, name}`; `SessionInfo` is `{id, title, cols, rows, space?}`
(`protocol.go:73-85`).

### Field encoding notes

- Optional fields are `omitempty` (`protocol.go:43-69`): **`exitCode: 0`,
  `cols/rows: 0` and `needsConsent: false` are left out**, so clients must treat
  a missing value as zero/false.
- Unknown message types are silently ignored (no `error`). A `consent` from an
  owner is ignored too.

## Rules the agent enforces

**Authentication gate** (`wsapi.go:202`): before a successful
`hello`/`pair`/`login`, every other control message gets
`error: "not authenticated"`, and binary frames are dropped (`wsapi.go:468`).

**Revocation while connected** (`wsapi.go:209`): after authentication the token
is re-checked on every control message. A token revoked or expired in the
meantime gets `error: "access revoked"` and the connection is closed.

**Owner `create_session`:** runs `cmd` if given, otherwise `$SHELL` (fallback
`/bin/zsh` on macOS, `/bin/bash` on Linux), always with `-l` appended, in
`$HOME` (`ptyhost.go:151-163`).

**Guest `create_session`** (`wsapi.go:386-454`) is refused with an `error` (and
a `session_denied` audit entry) unless all of these hold:

1. guest access is enabled on the host (`guestsEnabled`);
2. the token is still valid, and the user is enabled and inside their access
   window;
3. `space` is one of the user's granted spaces and still exists;
4. the user has accepted the current consent notice (`consent`);
5. fewer than `maxSessionsPerSpace` sessions are open in that space;
6. the space container starts, and the session recording can be started.

`cmd` is **ignored** for guests. The shell is `podman exec -it … /bin/bash -l`
inside the space's container (`spaces.ExecArgv`).

**Session scope:** `list_sessions` returns only the sessions opened **on this
connection**, and `resize`, `close` and data frames are only accepted for
those. Sessions end when the connection drops (`reason: "client disconnected"`).

**`session_closed.reason`** is set when the agent ended the session:
`closed by client`, `client disconnected`, `idle timeout`,
`space no longer granted`, `access revoked or expired`, `device revoked`,
`guest access disabled`, `terminated by admin`, `space stopped by admin`,
`space reconfigured by admin`, `space deleted by admin`, `agent shutting down`.

**Rate limits** (`auth.go:152-153`):
- failed `pair`, per IP: 5 free tries, then a lockout of 30 s doubling up to 1 h;
- failed `pair`, globally: 30 free, then 10 s doubling up to 5 min;
- failed `login`, per IP and per username: 5 free, then 30 s doubling up to 1 h.

A client that is rate-limited gets `error: "too many attempts, retry in Ns"`.

**Pairing window:** the code is valid for 15 minutes after the agent starts,
and for exactly one successful pairing. The admin opens a new 10-minute window
with `POST /v1/pairing` (`auth.go:175`, `auth.go:321`).

## Data frames (binary)

`[1-byte idLen][id][payload]` (`protocol.go:102-120`). The payload is raw PTY
bytes: keystrokes toward the agent, terminal output toward the client.

## Relay framing

Only used on the relay transport; see [09-remote-tunnel.md](09-remote-tunnel.md)
and `sst/relay/src/relay.ts`. The client's relay WebSocket carries **text**
frames that wrap an opaque byte stream. The client runs TLS over that stream,
pinning the agent's fingerprint, and runs the normal protocol above over TLS.

| Leg | Frames |
|-----|--------|
| client → relay | `d<seq> <base64>` data · `p` keepalive |
| relay → client | `d<seq> <base64>` data · `c` agent gone |
| relay → agent | `o<connId> <clientIp>` client connected · `d<connId> <seq> <base64>` · `c<connId>` client gone |
| agent → relay | `d<connId> <seq> <base64>` · `c<connId>` close that client · `p` keepalive |

- **Chunking:** payloads are split into 16 KB chunks before base64
  (`tunnel.go:40`), to stay under API Gateway's 32 KB frame limit.
- **Ordering:** API Gateway invokes one Lambda per message, concurrently, so
  frames can arrive out of order. `seq` starts at 1 per direction per client.
  Each end buffers and releases frames in order, and drops the stream on a
  duplicate, an old seq, or more than 512 pending frames (`tunnel.go:454`).
- **Keepalive:** both ends send `p` every 4 minutes, because API Gateway closes
  connections idle for 10 minutes.
- The agent records the client IP from `o…` in the audit log and tags the
  connection `via: "relay"`.

## Why this shape

- **One socket, multiplexed** = fewer connections, easy "list my terminals".
- **Binary for data** = no base64 on the LAN path; arbitrary control codes and
  UTF-8 pass through untouched.
- **JSON for control** = trivial to debug and extend.

## Relay access tokens

When the agent's relay is enabled, `paired`, `hello_ok` and `logged_in` carry
`relayToken`: a relay access token signed by the agent
([14](14-relay-auth-and-anchoring.md)). Clients send it as `&token=` when they
connect to the relay. A relayed client must authenticate as the token's
subject: a guest token only allows `login`/`hello` as that guest, and pairing
over the relay needs an owner token. Otherwise the agent replies with
`error "this relay access token belongs to someone else"` and closes the
connection.
