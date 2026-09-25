---
status: in-progress
---

# Guest Access & Audit Log

Lets the Mac's owner (the **admin**) give other people terminal access to a
sandbox on their Mac, and keeps a tamper-evident record of what they did.
Guests only ever run inside Podman **spaces**
([11-sandbox-podman.md](11-sandbox-podman.md)). They reach the Mac over the LAN
or through the relay ([09-remote-tunnel.md](09-remote-tunnel.md)). The admin
manages everything in the macOS app ([08-macos-app.md](08-macos-app.md))
through the local admin API.

## Guest users (`agent/internal/auth`)

- Stored in `users.json` (mode `0600`, written atomically) in the agent's
  config folder.
- **Username:** `^[a-z][a-z0-9._-]{1,31}$`. **Password:** at least 10
  characters, hashed with **argon2id** (m=64 MiB, t=3, p=2, 16-byte salt,
  PHC-encoded; `auth/password.go`). Unknown usernames are checked against a
  dummy hash, so timing doesn't reveal which names exist.
- **Grants:** `spaces[]`, the space ids the user may open. Deleting a space
  removes it from every grant.
- **Access window:** optional `accessFrom` / `accessUntil`, plus `disabled`
  and a free-text `note`.
- **Login** (`login` message, [05-protocol.md](05-protocol.md)):
  - mints a guest token valid for `guestTokenTTLHours` (default 12 h), capped
    at `accessUntil`;
  - failures are rate-limited per IP and per username (5 free tries, then a
    30 s lockout doubling up to 1 h).
- **Tokens** are stored as SHA-256 hashes in `tokens.json` (v2 format; a v1
  plaintext file is migrated on load) with id, label, role, user, created,
  expires, last used and last IP.
- **Revocation takes effect immediately.** Each of these ends a guest's access:
  - password reset;
  - deleting the user;
  - disabling them, or their access window closing;
  - removing a grant;
  - revoking a device (`DELETE /v1/devices/{id}`);
  - switching `guestsEnabled` off.

  The session sweeper (every 15 s and after every admin change) kills affected
  sessions with a `reason`, and the connection-level re-check refuses further
  control messages.
- **Limits:** `maxSessionsPerSpace` (default 4) and a guest idle timeout of
  `guestIdleMinutes` (default 30).

Admin routes: `GET/POST /v1/users`, `PUT/DELETE /v1/users/{name}`,
`POST /v1/users/{name}/password`, `GET /v1/devices`, `DELETE /v1/devices/{id}`,
`GET /v1/sessions`, `DELETE /v1/sessions/{id}`.

## Consent notice

- Before a guest's first session, the agent sends `notice` (setting
  `consentNotice`) with `needsConsent: true`. No session opens until the client
  sends `consent`.
- The agent stores the accepted **notice version**: the first 16 hex chars of
  the SHA-256 of the text. Changing the text requires fresh consent. The
  acceptance is logged as `consent_ack`, with the version and full text.
- The space image also prints a "this session is recorded" banner in every
  login shell.
- **GDPR:** recording another person's terminal is processing of personal data.
  Guests must be informed in advance, and the notice is that information. The
  admin is the controller. Keep retention proportionate (`retentionDays`) and
  document the purpose. This spec is not legal advice.
- The default notice text currently promises that "every file you access" is
  logged. File-access logging is **not implemented** (see below), so the text
  should be corrected or the feature built.

## What is recorded

| Recorded | How | Status |
|----------|-----|--------|
| Connections, auth (pair, login, failures, revocations), disconnects | Audit events with actor, role, IP, `via` (`lan` or `relay`) | done |
| Session start/end/denied/killed, with reason, exit code, duration | Audit events | done |
| Everything typed and displayed in a guest session | Full session recording (asciicast v2, input + output + resize) | done, always on for guests |
| Owner sessions | Recording if `recordOwnerSessions` is on | done (off by default) |
| Admin actions (settings, spaces, users, passwords, grants, revokes, image builds, pairing window) | Audit events, role `admin`, with old → new values where relevant | done |
| Shell history in the space | `~/.bash_history` with timestamps (best effort, guest-editable) | done |
| Every process started (command log independent of the terminal) | kernel-level exec logging | **not implemented** |
| File access inside the space | fanotify-style file logging | **not implemented** |

The settings `sentinelImage`, `logFileReads` and `fileLogExclude` exist but are
**currently unused**.

## Audit log format (`agent/internal/audit/audit.go`)

- **Location:** `<auditDir or configDir>/audit/audit-YYYY-MM-DD.jsonl` (UTC
  days), folder mode `0700`, files `0600`. Recordings are in
  `<auditDir or configDir>/recordings/<space>/`.
- **One JSON object per line** (`Entry`):

| Field | Meaning |
|-------|---------|
| `seq` | 1, 2, 3 … across all files |
| `ts` | RFC 3339 nano, UTC |
| `type` | event type (catalogue below) |
| `actor` | guest username, device label, `admin` or `agent` |
| `role` | `owner`, `guest`, `admin` or `system` |
| `space`, `session`, `ip` | when relevant |
| `data` | event-specific JSON |
| `prev` | hash of the previous entry (`000…0` for the first) |
| `hash` | SHA-256 over the entry's canonical JSON with `hash` empty |

- **Hash chain:** editing any field breaks that entry's hash. Deleting,
  inserting or reordering lines breaks the next `prev` or the `seq` sequence.
  The chain continues across daily files.
- **Verify:** `termctl-agent audit verify [DIR]` (exit code 1 if broken) or
  `POST /v1/audit/verify`. It reports the entry count, first/last seq, head
  hash, whether older files were pruned, and the first break (`file:line`, and
  the kind of problem).
- **Query:** `GET /v1/audit?type=a,b&space=&actor=&session=&q=&from=&to=&before=&limit=`
  returns entries newest first. `before=<seq>` pages; the default limit is 500,
  the maximum 5000.
- **Append-only flag:** on macOS the active file gets the user append-only flag
  (`chflags uappnd`), so it can't be rewritten or truncated without first
  clearing the flag.
- **Single writer:** `Open` takes an exclusive `flock` on `audit/.lock`. A
  second agent pointed at the same folder refuses to start, which prevents
  forked chains.
- **Retention:** daily prune of files older than `retentionDays` (default 90;
  0 = keep forever). It never prunes the active file and logs `audit_prune`.
  Verification after a prune reports `pruned: true`.
- **Failures:** an audit write error is printed to stderr (`AUDIT WRITE FAILED`)
  but doesn't kill the session. If a guest session's **recording** can't be
  started, the session is refused.

### Event types

| Source | Types |
|--------|-------|
| Agent (`main.go`) | `agent_start`, `agent_stop`, `audit_prune` |
| Connections (`wsapi.go`) | `connect`, `disconnect`, `auth_fail`, `auth_revoked`, `pair`, `pair_fail`, `login`, `login_fail`, `consent_ack` |
| Sessions (`wsapi.go`) | `session_start`, `session_end`, `session_denied` |
| Admin (`adminapi.go`) | `pairing_open`, `settings_change`, `image_build`, `space_create`, `space_update`, `space_delete`, `space_start`, `space_stop`, `user_create`, `user_update`, `user_delete`, `user_password`, `revoke`, `session_killed` |

`session_end.data` holds `exitCode`, `durationSec`, `reason?`, `recording`
(path), `recordingSha256`, `recordingBytes`, and `recordingError?`.

## Session recordings (`agent/internal/audit/recorder.go`)

- **asciicast v2:** a header (`version`, `width`, `height`, `timestamp`,
  `title`, `env.TERM`), then `[t, kind, data]` events: output, **input**
  (keystrokes, including any passwords typed into the guest shell) and resize
  (`"COLSxROWS"`).
- Multi-byte UTF-8 characters split across reads are carried over, not mangled.
- **On session end:** the file is gzipped to `…/<space>/<UTC time>-<session>.cast.gz`,
  and its SHA-256 and size go into `session_end`. That binds the recording to
  the hash chain: altering the recording is detectable.
- Served to the admin app with `GET /v1/recordings?path=` (only paths inside
  the recordings folder are allowed).

## Known limitations

- **The host user can rewrite the whole chain.** The chain proves that no single
  entry was altered, but someone with the admin's file access (or malware
  running as them) can clear `uappnd`, rewrite the log and recompute every
  hash. **External anchoring** detects that: signed chain heads are sent to
  S3 Object Lock and checked with `audit verify --remote`
  ([14](14-relay-auth-and-anchoring.md)). It only works when `anchorURL` is
  set, and it covers entries up to the last anchored head. The anchor API is
  built but not deployed yet.
- No append-only flag on Linux.
- Recordings contain secrets typed by guests. They are protected only by the
  audit folder's `0700` permissions and are not encrypted at rest.
- No kernel-level command or file-access log (see the table above).
- Terminal sessions don't survive a client disconnect, so a relay reconnect
  after the 2 h API Gateway limit starts a new session (and a new recording).

## Milestones

- **G1 (done):** users, grants, access windows, login, consent, token hashing,
  revocation, sweeper, audit chain, recordings, verify, retention, admin API.
- **G2 (done):** macOS users/devices/live/audit/replay UI ([08](08-macos-app.md)),
  plus invites and the reconstructed command list per session
  (`GET /v1/recordings/commands`). The macOS UI for these is in progress.
- **G3 (done):** iOS guest login and consent screen, including the relay and
  `termctl://join` invites.
- **G4:** chain-head anchoring off the machine is built (agent + anchor API,
  not deployed). Encrypted recordings: not done.
- **G5:** command and file-access logging ([11](11-sandbox-podman.md) P4).
