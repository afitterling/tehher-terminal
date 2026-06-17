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
- Keep it **LAN-only**: do not port-forward the agent to the internet. If you
  ever want remote-over-internet access, do it through a VPN / Tailscale, not
  by exposing the port.
