import Foundation
import Network

/// Decoded contents of a termctl QR shown by the macOS host app:
///
///     termctl://pair?host=…&port=…&fp=…&code=…[&relay=<wss URL>&hid=<host id>&name=…]
///
/// Scanning this delivers the certificate fingerprint over an out-of-band
/// channel (screen → camera), which lets the phone pin the exact cert *before*
/// connecting and so closes the trust-on-first-use window.
///
/// `host`/`port` (LAN) and `code` (owner pairing) are optional when `relay` +
/// `hid` are present. Either may carry `rt`, a relay access token (specs/14).
///
/// Guest invites use the same parameters under `termctl://join`, plus `user`
/// (prefilled username) and `rt`; the guest then enters their password:
///
///     termctl://join?host=&port=&fp=&relay=&hid=&user=&rt=
struct PairingInfo {
    enum Kind { case pair, join }
    let kind: Kind
    let username: String?
    let relayToken: String?
    let host: String?
    let port: Int
    let fingerprint: String   // uppercase hex SHA-256, no colons
    let code: String?
    let machineID: String     // stable key for the Keychain pin + token
    let name: String
    let relay: RelayRoute?

    init?(url: URL) {
        guard url.scheme == "termctl", url.host == "pair" || url.host == "join",
              let comps = URLComponents(url: url, resolvingAgainstBaseURL: false),
              let items = comps.queryItems
        else { return nil }

        func q(_ name: String) -> String? { items.first { $0.name == name }?.value }

        func nonEmpty(_ name: String) -> String? { q(name).flatMap { $0.isEmpty ? nil : $0 } }

        guard let fp = nonEmpty("fp") else { return nil }
        self.kind = url.host == "join" ? .join : .pair
        self.username = nonEmpty("user")
        self.relayToken = nonEmpty("rt")
        let host = nonEmpty("host")
        if let relayURL = nonEmpty("relay"), let hid = nonEmpty("hid") {
            relay = RelayRoute(url: relayURL, hostID: hid)
        } else {
            relay = nil
        }
        // Need at least one way to reach the agent.
        guard host != nil || relay != nil else { return nil }

        self.host = host
        self.port = nonEmpty("port").flatMap(Int.init) ?? 7681
        self.fingerprint = fp.uppercased().replacingOccurrences(of: ":", with: "")
        self.code = nonEmpty("code")
        // Normalise to match the Bonjour instance name where possible, so a
        // later discovery-based connect reuses the same pin and token.
        if let host {
            self.machineID = host.hasSuffix(".local") ? String(host.dropLast(6)) : host
        } else {
            self.machineID = "relay-" + (relay?.hostID ?? "")
        }
        self.name = nonEmpty("name") ?? machineID
    }

    /// A connectable machine addressed directly by host:port (no Bonjour
    /// needed), or nil for a relay-only invite.
    var machine: DiscoveredMachine? {
        guard let host else { return nil }
        let endpoint = NWEndpoint.hostPort(
            host: NWEndpoint.Host(host),
            port: NWEndpoint.Port(rawValue: UInt16(port)) ?? 7681
        )
        return DiscoveredMachine(
            id: machineID, name: machineID, endpoint: endpoint,
            fingerprint: fingerprint, os: nil
        )
    }

    /// The remote (relay) entry for this agent, if the QR carried a route.
    var savedHost: SavedHost? {
        relay.map { SavedHost(id: machineID, name: name, route: $0) }
    }
}
