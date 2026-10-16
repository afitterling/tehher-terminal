import Foundation
import Network

/// A terminal agent: found on the LAN via Bonjour (endpoint), or saved as a
/// remote host reached through the relay (relay).
struct DiscoveredMachine: Identifiable, Hashable {
    let id: String           // Bonjour instance name (unique on the LAN) or saved-host id
    let name: String
    var endpoint: NWEndpoint? = nil
    let fingerprint: String?  // TLS cert fingerprint from the TXT record
    let os: String?
    var relay: RelayRoute? = nil

    /// Keychain key prefix for this machine's pin and tokens. Remote entries
    /// share the LAN machine's keys when they point at the same agent.
    var keyID: String { id }
}

/// Browses for `_termctl._tcp` agents and publishes the live list.
@MainActor
final class Discovery: ObservableObject {
    @Published var machines: [DiscoveredMachine] = []
    private var browser: NWBrowser?

    func start() {
        guard browser == nil else { return }
        let params = NWParameters()
        params.includePeerToPeer = true
        let browser = NWBrowser(
            for: .bonjourWithTXTRecord(type: "_termctl._tcp", domain: nil),
            using: params
        )
        browser.browseResultsChangedHandler = { [weak self] results, _ in
            Task { @MainActor in self?.update(results) }
        }
        browser.start(queue: .main)
        self.browser = browser
    }

    func stop() {
        browser?.cancel()
        browser = nil
    }

    private func update(_ results: Set<NWBrowser.Result>) {
        machines = results.compactMap { result -> DiscoveredMachine? in
            guard case let .service(name, _, _, _) = result.endpoint else { return nil }
            var fingerprint: String?
            var os: String?
            if case let .bonjour(txt) = result.metadata {
                fingerprint = Self.txt(txt, "fp")
                os = Self.txt(txt, "os")
            }
            return DiscoveredMachine(
                id: name, name: name, endpoint: result.endpoint,
                fingerprint: fingerprint, os: os
            )
        }
        .sorted { $0.name < $1.name }
    }

    private static func txt(_ record: NWTXTRecord, _ key: String) -> String? {
        if case let .string(value) = record.getEntry(for: key) { return value }
        return nil
    }
}
