---
status: implemented
---

# Prerequisites & Gotchas

## To build the iPhone app

- **A Mac** with the latest **Xcode**.
- **An Apple ID.** Two tiers:
  - *Free (Personal Team):* installs on your own iPhone, but the app **expires
    every 7 days** and must be re-signed/re-installed from Xcode. Fine for a
    personal tool.
  - *Apple Developer Program ($99/yr):* no 7-day expiry, supports push
    notifications, TestFlight. Recommended if you'll use this daily.
- Your iPhone in **Developer Mode** (Settings → Privacy & Security → Developer
  Mode), paired to the Mac for direct install.
- **Swift Package Manager** to pull in SwiftTerm.

## To run the host agent

- **Go toolchain** to build (or download a prebuilt binary you cross-compile).
  Node.js instead if you pick the Node path.
- Permission to run a long-lived background process (`launchd` on mac,
  `systemd` on linux).

## For guest sandboxes (spaces) — optional

- **Podman** (`brew install podman`) with a running machine
  (`podman machine init && podman machine start`). The agent uses the rootful
  connection `podman-machine-default-root` by default.
- The space image is built by the agent (`POST /v1/podman/build-image`, or the
  macOS app).
- The sandbox folder and any mounted folders must be under a path the Podman
  machine shares (default `/Users`).

## For access from outside the LAN — optional

- The relay is an SST app in `sst/` (`npx sst deploy --stage dev`), deployed to
  AWS eu-central-1; needs AWS credentials. Set `relayEnabled` + `relayURL` in
  the agent settings. See `09-remote-tunnel.md`.

## Network requirements

- All devices on the **same LAN / subnet / Wi‑Fi**.
- **mDNS/Bonjour must be allowed** on the network. Works on virtually all home
  routers. Can be blocked on:
  - Corporate / university networks with client isolation.
  - Guest Wi‑Fi (often blocks device-to-device traffic entirely).
  - Some mesh setups split 2.4/5GHz into segments that don't bridge mDNS.
  - **Fallback:** allow manual `host:port` entry in the app for when discovery
    fails.

## iOS-specific permissions (easy to forget)

- `NSLocalNetworkUsageDescription` in `Info.plist` — without it, **discovery
  silently returns nothing** on iOS 14+. This is the #1 thing people miss.
- `NSBonjourServices` array must list `_termctl._tcp`.

## Security reality check

- A paired phone can run **any command as your user** on that machine. This is
  a remote shell — treat the pairing list like SSH keys.
- Do not port-forward the agent to the internet. For remote access use the
  opt-in relay (end-to-end TLS to the pinned agent cert; `09-remote-tunnel.md`)
  or a VPN / Tailscale — never an exposed port.
- Guests get only a sandbox, but everything they type is recorded — tell them
  (the agent enforces a consent notice).
