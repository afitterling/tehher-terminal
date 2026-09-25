# Running Termctl — agent + iPhone app

End-to-end steps to run the host agent and get the app onto your iPhone, plus
how the two were built/verified. The app and the Mac must be on the **same
Wi-Fi** (the agent is LAN-only by design).

---

## 1. Run the host agent (the Mac being controlled)

**Graphical option (recommended on macOS):** build the menu-bar app, which bundles
the agent and shows the pairing code, fingerprint, and a scannable QR in a popover —
no Terminal needed.

```bash
cd macos
make run            # generate, build, and launch the menu-bar host
make dmg            # or: build a drag-to-install TermctlHost.dmg
```

Scanning that QR in the iPhone app pins the host's exact certificate
fingerprint out-of-band (closing the trust-on-first-use window) and pre-fills
the pairing code — see [docs/security/transport-encryption.md](docs/security/transport-encryption.md).

**CLI option:**

```bash
cd agent
make run            # builds ./termctl-agent and starts it on :7681
```

New shell sessions always start in your home directory, regardless of where the
agent was launched from.

The banner prints a one-time-ish **pairing code** and the cert fingerprint:

```
termctl-agent running
  host:        MacBook-Air-2024.local
  listening:   wss://<this-machine>:7681/ws
  service:     _termctl._tcp (mDNS)
  fingerprint: FBF180D8…44E6D5
  PAIRING CODE: 662464   <- enter this in the iPhone app
```

- The pairing code is valid for the whole run; it changes each restart.
- Device tokens are persisted to
  `~/Library/Application Support/termctl-agent/tokens.json`, so a paired phone
  stays paired across restarts.
- Cross-compile for other machines: `make dist` →
  `dist/termctl-agent-{darwin,linux}-{arm64,amd64}`. Sample `launchd` /
  `systemd` units are in `agent/dist/`.

Stop it with `Ctrl-C` (or `pkill -f termctl-agent`).

---

## 2. Build & install the iPhone app

### Prerequisites (once)
- macOS + Xcode 26
- [`xcodegen`](https://github.com/yonaskolb/XcodeGen): `brew install xcodegen`
- Your Apple ID added to Xcode (Settings → Accounts). The project is wired to
  team **`Q2ZG8FQS59`** with automatic signing — change `DEVELOPMENT_TEAM` in
  `ios/project.yml` if you use a different team.

### Generate the Xcode project
```bash
cd ios
xcodegen generate          # creates Termctl.xcodeproj from project.yml
```

### Option A — install on a physical iPhone (CLI, no Xcode UI)
```bash
# Find your device id
xcrun devicectl list devices         # note the "connected" iPhone's UUID

# Release build, signed, with provisioning fetched automatically
xcodebuild -project Termctl.xcodeproj -scheme Termctl \
  -configuration Release \
  -destination 'platform=iOS,id=<DEVICE_UUID>' \
  -allowProvisioningUpdates \
  -derivedDataPath build \
  build

# Install the signed .app onto the unlocked phone
xcrun devicectl device install app --device <DEVICE_UUID> \
  build/Build/Products/Release-iphoneos/Termctl.app
```
First launch on the device: **Settings → General → VPN & Device Management →
trust "Apple Development: <you>"**. Then open Termctl.

### Option B — open in Xcode
```bash
open Termctl.xcodeproj      # pick your device, press ⌘R
```

### Option C — simulator sanity run (no signing)
```bash
xcodebuild -project Termctl.xcodeproj -scheme Termctl \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
  CODE_SIGNING_ALLOWED=NO build
```

---

## 3. Pair and use

1. Make sure the agent is running and the phone is on the same Wi-Fi.
2. Open **Termctl** → it lists discovered machines (e.g. `MacBook-Air-2024.local`).
3. Tap the machine → enter the **pairing code** from the agent banner (only the
   first time; after that the stored token auto-authenticates).
4. Tap **New Terminal** → a shell spawns on the Mac and you get a live terminal
   with the keyboard up. Type away; the function bar (esc/ctrl/arrows/…) is the
   row above the keyboard.

On first launch iOS asks for **Local Network** permission — required for Bonjour
discovery. Allow it.

---

## 4. Run the UI test (optional)

An XCUITest drives the real flow (discover → pair → new terminal → keyboard):

```bash
cd ios
# If the device is already paired it auto-authenticates; otherwise pass the code:
TERMCTL_PAIR_CODE=<code> xcodebuild test \
  -project Termctl.xcodeproj -scheme Termctl \
  -destination 'platform=iOS Simulator,name=iPhone 17 Pro'
```
(It skips the pairing leg gracefully if no token and no code are available.)

---

## Troubleshooting

| Symptom | Fix |
|---|---|
| App stuck on "Connecting…" | Agent not running, or different Wi-Fi. Confirm `make run` is up and `dns-sd -B _termctl._tcp` lists it. |
| No machines listed | Local Network permission denied — Settings → Termctl → Local Network. |
| "Untrusted Developer" on launch | Settings → General → VPN & Device Management → trust your dev cert. |
| **Simulator** shows only the function bar, no letter keys | The Mac's hardware keyboard is "connected" to the sim. Simulator menu → I/O → Keyboard → uncheck **Connect Hardware Keyboard** (⇧⌘K), or just type on the Mac keyboard. On a real iPhone the normal keyboard always appears. |
| `install` fails "device locked" | Unlock the iPhone and re-run the install. |
