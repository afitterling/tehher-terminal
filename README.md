# Remote Control Terminal

Control the terminals on your computers from your iPhone, over your local
network only. Open the app, see every machine running the agent, tap one, spawn
a shell, and type — keystrokes go to the Mac/Linux box and output streams back.

```
iPhone (SwiftUI + SwiftTerm)  ──Bonjour discovery──►  Host agent (Go)
        │                                                   │
        └────────── TLS WebSocket (PTY bytes) ──────────────┘
```

Full design is in [`specs/`](specs/). This repo contains a working
implementation of both halves.

## Status — what's built and verified

| Piece | State |
|-------|-------|
| Go host agent | ✅ Builds; **end-to-end tested** (pairing → PTY → command → live output → resize → close) |
| Bonjour discovery | ✅ Advertised via the macOS Bonjour daemon; visible to `dns-sd` (and iOS `NWBrowser`) |
| TLS + pairing code auth | ✅ Self-signed cert, TOFU fingerprint, 6-digit pairing, persisted device tokens |
| iOS app | ✅ **Compiles** against SwiftTerm on the iOS 26.5 SDK (needs Xcode + your iPhone to install) |

## Repo layout

```
agent/    Go host daemon — install on every machine you want to control
ios/      SwiftUI iPhone app (generated into an Xcode project via xcodegen)
specs/    Architecture, protocol, prerequisites, roadmap
```

## Run the agent (the machine being controlled)

```bash
cd agent
make run          # builds and starts on :7681
```

It prints a banner with a **PAIRING CODE** — you'll type that into the app
once per device. Cross-compile for your other machines with `make dist`
(produces `dist/termctl-agent-{darwin,linux}-{arm64,amd64}`), and run it at
boot with the sample `launchd` / `systemd` units in `agent/dist/`.

## Build the iPhone app

Requirements: macOS + Xcode 26, an Apple ID, [`xcodegen`](https://github.com/yonaskolb/XcodeGen)
(`brew install xcodegen`).

```bash
cd ios
xcodegen generate          # creates Termctl.xcodeproj from project.yml
open Termctl.xcodeproj      # set your signing Team, then run on your iPhone
```

The app and agent must be on the **same Wi-Fi**. On first launch iOS will ask
for Local Network permission (required for discovery).

### Quick sanity build (no iPhone, no signing)

```bash
cd ios && xcodegen generate
xcodebuild -project Termctl.xcodeproj -scheme Termctl \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
  CODE_SIGNING_ALLOWED=NO build
```

## Security

LAN-only by design. The agent runs a real shell as your user, so pairing is
mandatory (it's the SSH-key equivalent). **Do not** port-forward the agent to
the internet — use a VPN / Tailscale if you ever need remote access. Details in
[`specs/04-prerequisites.md`](specs/04-prerequisites.md).

## What's intentionally left for later

- Re-attaching to a session after the phone disconnects (today a session is
  tied to its connection — fine for spawn-new-shell usage).
- Push notification when a long command finishes (needs the Apple Developer
  Program for APNs).
- tmux "attach to what's already open" mode.

See [`specs/06-roadmap.md`](specs/06-roadmap.md).
