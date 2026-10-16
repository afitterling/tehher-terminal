import Foundation
import SwiftUI
import AppKit

/// Shared app state: the agent process plus the admin-API view of it. Views
/// call `client` for data and `run(_:)` for actions so errors surface in one
/// place.
@MainActor
final class AppModel: ObservableObject {
    let agent: AgentController

    @Published private(set) var status: AgentStatus?
    @Published private(set) var reachable = false
    @Published var lastError: String?

    private var pollTask: Task<Void, Never>?
    private var sigterm: DispatchSourceSignal?
    private var terminateObserver: NSObjectProtocol?

    init() {
        self.agent = AgentController()
        // Launching the app starts the agent (previously it waited for the
        // menu popover to open the first time).
        agent.start()
        startPolling()
        stopAgentOnExit()
    }

    /// Never leave an orphaned agent behind: stop it when the app quits, and
    /// turn SIGTERM (logout, `kill`) into a normal quit.
    private func stopAgentOnExit() {
        terminateObserver = NotificationCenter.default.addObserver(
            forName: NSApplication.willTerminateNotification, object: nil, queue: .main
        ) { [agent] _ in
            MainActor.assumeIsolated { agent.stop() }
        }
        signal(SIGTERM, SIG_IGN)
        let src = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
        src.setEventHandler { NSApplication.shared.terminate(nil) }
        src.resume()
        sigterm = src
    }

    var client: AdminClient { AdminClient(socketPath: agent.adminSocketPath) }

    /// Refreshes /v1/status every few seconds (pairing window, relay state).
    func startPolling() {
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                await self?.refreshStatus()
                try? await Task.sleep(nanoseconds: 3_000_000_000)
            }
        }
    }

    func refreshStatus() async {
        do {
            status = try await client.status()
            reachable = true
        } catch {
            reachable = false
        }
    }

    /// Runs an admin action, recording its error for display. Returns success.
    @discardableResult
    func run(_ what: String, _ action: () async throws -> Void) async -> Bool {
        do {
            try await action()
            lastError = nil
            return true
        } catch {
            lastError = "\(what): \(error.localizedDescription)"
            return false
        }
    }

    func openPairing() async {
        await run("New pairing code") { status = try await client.openPairing() }
    }
}

/// Small shared formatting helpers.
enum Fmt {
    static let dateTime: DateFormatter = {
        let f = DateFormatter()
        f.dateStyle = .short
        f.timeStyle = .medium
        return f
    }()

    static func date(_ d: Date?) -> String { d.map { dateTime.string(from: $0) } ?? "—" }

    static func duration(_ t: TimeInterval) -> String {
        let s = Int(t)
        if s < 60 { return "\(s)s" }
        if s < 3600 { return "\(s / 60)m \(s % 60)s" }
        return "\(s / 3600)h \((s % 3600) / 60)m"
    }
}

/// An inline, dismissible error banner bound to `AppModel.lastError`.
struct ErrorBanner: View {
    @EnvironmentObject var model: AppModel

    var body: some View {
        if let err = model.lastError {
            HStack(alignment: .top) {
                Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red)
                Text(err).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
                Button { model.lastError = nil } label: { Image(systemName: "xmark") }
                    .buttonStyle(.borderless)
            }
            .padding(8)
            .background(Color.red.opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
        }
    }
}
