# Wire Protocol (phone ⇄ agent)

A small protocol over a single **TLS WebSocket** per machine. Two kinds of
frames:

- **Control frames** — JSON text frames (session lifecycle, resize, auth).
- **Data frames** — binary frames carrying raw PTY bytes, tagged with a
  session id.

Using one socket and multiplexing by `sessionId` lets one machine run several
terminals over one connection.

## Connection lifecycle

```
phone                                agent
  │   TLS handshake (cert pinned) ──►  │
  │   {"type":"hello", token?} ─────►  │
  │  ◄──── {"type":"hello_ok"} ───────│   (or {"type":"need_pairing"})
  │                                    │
  │   {"type":"pair","code":"123456"}─►│   (only first time)
  │  ◄──── {"type":"paired","token"}──│
  │                                    │
  │   {"type":"list_sessions"} ──────►│
  │  ◄──── {"type":"sessions",[...]} ─│
  │                                    │
  │   {"type":"create_session",       │
  │        "cols":80,"rows":24} ─────►│   fork+exec shell on a PTY
  │  ◄──── {"type":"session_started", │
  │        "id":"s1"} ────────────────│
  │                                    │
  │  ══ binary: [s1][stdin bytes] ══► │   → PTY
  │  ◄═ binary: [s1][stdout bytes] ══ │   ← PTY
  │                                    │
  │   {"type":"resize","id":"s1",     │
  │        "cols":120,"rows":30} ────►│   TIOCSWINSZ
  │   {"type":"close","id":"s1"} ────►│   kill child, free PTY
```

## Control messages (JSON)

| `type`            | Direction | Fields                                  |
|-------------------|-----------|-----------------------------------------|
| `hello`           | →agent    | `token?` (from prior pairing)           |
| `hello_ok`        | →phone    | `serverVersion`                         |
| `need_pairing`    | →phone    | —                                       |
| `pair`            | →agent    | `code` (6-digit shown on host)          |
| `paired`          | →phone    | `token` (store in Keychain)             |
| `list_sessions`   | →agent    | —                                       |
| `sessions`        | →phone    | `[{id, title, cols, rows}]`             |
| `create_session`  | →agent    | `cols`, `rows`, `cmd?` (default `$SHELL`)|
| `session_started` | →phone    | `id`                                    |
| `resize`          | →agent    | `id`, `cols`, `rows`                    |
| `close`           | →agent    | `id`                                    |
| `session_closed`  | →phone    | `id`, `exitCode`                        |
| `error`           | →phone    | `message`                               |

## Data frames (binary)

- First bytes = a short session id header (e.g. 1-byte length + id), remainder
  = raw PTY bytes. Keeps stdout/stdin un-decoded and fast.
- Alternative if you want to avoid binary framing: one WebSocket **per
  session** and send raw bytes with no header. Simpler, slightly more sockets.

## Why this shape

- **One socket / multiplex** = fewer connections, easy "list all my terminals."
- **Binary for data** = no base64 bloat, handles arbitrary control codes and
  UTF‑8 cleanly.
- **JSON for control** = trivial to debug and extend.
