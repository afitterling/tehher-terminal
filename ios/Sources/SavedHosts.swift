import Foundation

/// A host reachable from anywhere through the termctl relay. Saved from a
/// scanned pairing/invite QR or entered by hand. The pinned fingerprint lives in
/// the Keychain (`fp-<id>`), like LAN machines; the route itself isn't secret.
struct SavedHost: Codable, Identifiable, Hashable {
    var id: String          // same id as the LAN machine when known, so tokens are shared
    var name: String
    var route: RelayRoute

    var machine: DiscoveredMachine {
        DiscoveredMachine(id: id, name: name, endpoint: nil,
                          fingerprint: Keychain.loadString("fp-\(id)"), os: nil, relay: route)
    }
}

/// Persists remote hosts in UserDefaults.
@MainActor
final class SavedHosts: ObservableObject {
    @Published private(set) var hosts: [SavedHost] = []
    private let key = "remoteHosts"

    init() {
        if let data = UserDefaults.standard.data(forKey: key),
           let hosts = try? JSONDecoder().decode([SavedHost].self, from: data) {
            self.hosts = hosts
        }
    }

    /// Adds or replaces a host and pins its fingerprint.
    func save(_ host: SavedHost, fingerprint: String) {
        Keychain.saveString(fingerprint.uppercased().replacingOccurrences(of: ":", with: ""),
                            account: "fp-\(host.id)")
        hosts.removeAll { $0.id == host.id }
        hosts.append(host)
        hosts.sort { $0.name < $1.name }
        persist()
    }

    func remove(_ host: SavedHost) {
        hosts.removeAll { $0.id == host.id }
        persist()
    }

    private func persist() {
        if let data = try? JSONEncoder().encode(hosts) {
            UserDefaults.standard.set(data, forKey: key)
        }
    }
}
