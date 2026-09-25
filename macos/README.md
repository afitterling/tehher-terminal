# Termctl Host — macOS menu-bar app

A graphical wrapper around `termctl-agent`. It lives in the menu bar, starts the
agent for you, and shows the **pairing code**, **certificate fingerprint**, and a
**scannable QR code** in a popover — no Terminal, no log-grepping.

The Go agent is compiled straight into the app bundle (`Contents/Resources/termctl-agent`),
so the `.app` is self-contained: double-click and it runs.

## Build & install

Needs `brew install xcodegen` and a Go toolchain on `PATH`.

```bash
cd macos
make run     # generate project, build, and launch the app
```

Other targets:

```bash
make build   # build TermctlHost.app (Release) into ./build/…
make dmg     # wrap the .app into TermctlHost.dmg — the drag-to-install image
make clean   # remove generated project + build output
```

`make dmg` produces the graphical installer: open `TermctlHost.dmg`, drag
**Termctl Host** to Applications, launch it, and click the menu-bar terminal
icon. The agent starts automatically.

## What it does

- Launches the bundled agent with `--emit-status`, which prints one
  `TERMCTL_STATUS {json}` line; the app parses it for the pairing code, host,
  port, and fingerprint (`AgentController.swift`).
- Renders a `termctl://pair?host=…&port=…&fp=…&code=…` QR so the phone can pin
  the **exact** fingerprint out-of-band — the foundation for closing the
  trust-on-first-use window (see `docs/security/transport-encryption.md`).
- Start/Stop the agent and Quit from the popover.

## Signing & distribution

The project is wired to team `Q2ZG8FQS59` with automatic signing (matching the
iOS app). Change `DEVELOPMENT_TEAM` in `project.yml` for your own team. To
distribute outside your machine, sign with a Developer ID and notarize the
`.app` before building the DMG.

## Notes

- `LSUIElement` is set, so there is no Dock icon — menu bar only.
- The app is **not** sandboxed: the agent spawns real login shells and binds a
  LAN port, neither of which is permitted under the App Sandbox.
