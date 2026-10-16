import Foundation
import Network

/// A host in the sidebar: found on the LAN, added by hand (host:port), or
/// reached through the relay. The same agent can appear more than once; the
/// entries share the Keychain pin and tokens via `DiscoveredMachine.keyID`.
enum SidebarItem: Hashable, Codable {
    case lan(String)
    case manual(String)
    case remote(String)
}

/// Identifies one terminal session window.
struct SessionRef: Hashable, Codable {
    var item: SidebarItem
    var sessionID: String
}

/// A LAN host entered by hand (or from an invite link) instead of discovered.
struct ManualHost: Codable, Identifiable, Hashable {
    var id: String
    var name: String
    var host: String
    var port: Int

    var machine: DiscoveredMachine {
        DiscoveredMachine(
            id: id, name: name,
            endpoint: .hostPort(host: NWEndpoint.Host(host),
                                port: NWEndpoint.Port(rawValue: UInt16(port)) ?? 7681),
            fingerprint: Keychain.loadString("fp-\(id)"), os: nil)
    }
}

/// App-wide state: host lists, one live connection per sidebar entry (kept
/// alive while session windows are open), and prefills from invite links.
@MainActor
final class ConnectionStore: ObservableObject {
    let discovery = Discovery()
    let saved = SavedHosts()
    @Published private(set) var manual: [ManualHost] = []
    @Published var selection: SidebarItem?
    /// Pairing codes and usernames from links, keyed by machine key id.
    @Published var pendingCodes: [String: String] = [:]
    @Published var pendingUsers: [String: String] = [:]
    @Published var linkError: String?

    /// Not @Published: created lazily while views render.
    private var connections: [SidebarItem: AgentConnection] = [:]
    private let manualKey = "manualHosts"

    init() {
        if let data = UserDefaults.standard.data(forKey: manualKey),
           let hosts = try? JSONDecoder().decode([ManualHost].self, from: data) {
            manual = hosts
        }
        discovery.start()
    }

    func machine(for item: SidebarItem) -> DiscoveredMachine? {
        switch item {
        case let .lan(id): return discovery.machines.first { $0.id == id }
        case let .manual(id): return manual.first { $0.id == id }?.machine
        case let .remote(id): return saved.hosts.first { $0.id == id }?.machine
        }
    }

    /// The connection for a sidebar entry, created on first use.
    func connection(for item: SidebarItem, machine: DiscoveredMachine) -> AgentConnection {
        if let c = connections[item] { return c }
        let c = AgentConnection(machine: machine)
        connections[item] = c
        return c
    }

    func existingConnection(for item: SidebarItem) -> AgentConnection? { connections[item] }

    /// Drops a connection (its open sessions end on the host).
    func disconnect(_ item: SidebarItem) {
        connections[item]?.disconnect()
        connections[item] = nil
        objectWillChange.send()
    }

    func addManual(_ host: ManualHost, fingerprint: String?) {
        if let fp = fingerprint, !fp.isEmpty {
            Keychain.saveString(normalizeFingerprint(fp), account: "fp-\(host.id)")
        }
        manual.removeAll { $0.id == host.id }
        manual.append(host)
        manual.sort { $0.name < $1.name }
        persistManual()
    }

    func removeManual(_ id: String) {
        disconnect(.manual(id))
        manual.removeAll { $0.id == id }
        persistManual()
    }

    func removeRemote(_ host: SavedHost) {
        disconnect(.remote(host.id))
        saved.remove(host)
        objectWillChange.send()
    }

    /// Handles `termctl://join` (guest invite) and `termctl://pair` links:
    /// pins the fingerprint delivered out of band, stores the relay route and
    /// token, prefills the username or pairing code, and selects the host.
    func open(url: URL) {
        guard let info = PairingInfo(url: url) else {
            linkError = "This isn't a valid termctl pairing or invite link."
            return
        }
        Keychain.saveString(info.fingerprint, account: "fp-\(info.machineID)")
        if let code = info.code, info.kind == .pair { pendingCodes[info.machineID] = code }
        if let user = info.username { pendingUsers[info.machineID] = user }
        if let rt = info.relayToken {
            Keychain.saveString(rt, account: relayTokenKey(info.machineID))
        }
        if let host = info.savedHost {
            saved.save(host, fingerprint: info.fingerprint)
            objectWillChange.send()
        }
        if let lanHost = info.host {
            addManual(ManualHost(id: info.machineID, name: info.name, host: lanHost, port: info.port),
                      fingerprint: nil)
            // Prefer the LAN only when the machine is visible on this network
            // (Bonjour). Otherwise use the relay route if the link has one: a
            // guest outside the host's network can't reach the LAN address.
            if discovery.machines.contains(where: { $0.id == info.machineID }) {
                selection = .lan(info.machineID)
            } else if let host = info.savedHost {
                selection = .remote(host.id)
            } else {
                selection = .manual(info.machineID)
            }
        } else if let host = info.savedHost {
            selection = .remote(host.id)
        }
    }

    private func persistManual() {
        if let data = try? JSONEncoder().encode(manual) {
            UserDefaults.standard.set(data, forKey: manualKey)
        }
    }
}

func normalizeFingerprint(_ s: String) -> String {
    s.uppercased().replacingOccurrences(of: ":", with: "").replacingOccurrences(of: " ", with: "")
}

func isValidFingerprint(_ s: String) -> Bool {
    let n = normalizeFingerprint(s)
    return n.count == 64 && n.allSatisfy(\.isHexDigit)
}
