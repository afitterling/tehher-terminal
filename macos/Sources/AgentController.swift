import Foundation

/// Launches and supervises the bundled `termctl-agent` binary and surfaces the
/// pairing code + fingerprint it emits on startup (`--emit-status`).
@MainActor
final class AgentController: ObservableObject {
    enum State: Equatable {
        case stopped
        case starting
        case running(Status)
        case failed(String)
    }

    /// Mirror of the JSON line the agent prints: `TERMCTL_STATUS {…}`.
    struct Status: Equatable, Codable, Sendable {
        let host: String
        let port: Int
        let fingerprint: String
        let pairingCode: String
        let adminSocket: String?
    }

    @Published private(set) var state: State = .stopped

    private var process: Process?
    private var lastError = ""

    /// Where the admin API listens: what the running agent reported, else
    /// $TERMCTL_ADMIN_SOCKET or the default config-dir socket.
    var adminSocketPath: String {
        if case .running(let s) = state, let sock = s.adminSocket, !sock.isEmpty { return sock }
        return AdminClient.defaultSocketPath
    }

    var isRunning: Bool {
        if case .running = state { return true }
        return false
    }

    func start() {
        guard process == nil else { return }
        guard let exec = Self.agentBinaryURL() else {
            state = .failed("termctl-agent not found in app bundle")
            return
        }

        state = .starting
        lastError = ""
        let proc = Process()
        proc.executableURL = exec
        // The port comes from the agent's settings.json (Settings → General).
        var args = ["--emit-status", "--exit-with-parent"]
        if let sock = ProcessInfo.processInfo.environment["TERMCTL_ADMIN_SOCKET"], !sock.isEmpty {
            args += ["--admin-socket", sock]
        }
        proc.arguments = args

        let outPipe = Pipe()
        proc.standardOutput = outPipe
        outPipe.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            guard !data.isEmpty, let text = String(data: data, encoding: .utf8) else { return }
            for line in text.split(whereSeparator: \.isNewline) {
                guard let status = Self.parseStatus(line) else { continue }
                Task { @MainActor in self?.state = .running(status) }
            }
        }
        // Keep the last log line so a startup failure (port in use, audit log
        // locked by another agent, …) is shown instead of a bare exit code.
        let errPipe = Pipe()
        proc.standardError = errPipe
        errPipe.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            guard !data.isEmpty, let text = String(data: data, encoding: .utf8) else { return }
            if let last = text.split(whereSeparator: \.isNewline).last {
                let line = String(last)
                Task { @MainActor in self?.lastError = line }
            }
        }

        proc.terminationHandler = { [weak self] p in
            Task { @MainActor in
                guard let self else { return }
                // A restart may already have launched a new process.
                if self.process === p { self.process = nil } else if self.process != nil { return }
                if p.terminationStatus == 0 || p.terminationReason == .uncaughtSignal {
                    self.state = .stopped
                } else {
                    let detail = self.lastError.isEmpty ? "" : ": \(self.lastError)"
                    self.state = .failed("agent exited (code \(p.terminationStatus))\(detail)")
                }
            }
        }

        do {
            try proc.run()
            process = proc
        } catch {
            state = .failed(error.localizedDescription)
        }
    }

    func stop() {
        process?.terminate()
        process = nil
        state = .stopped
    }

    /// Stops the agent, waits for it to exit (it releases its port and audit
    /// lock), then starts it again — used after settings that need a restart.
    func restart() {
        guard let proc = process else { start(); return }
        process = nil
        state = .starting
        proc.terminate()
        Task.detached {
            proc.waitUntilExit()
            await MainActor.run { self.start() }
        }
    }

    /// Parse one `TERMCTL_STATUS {json}` line; returns nil for any other output.
    nonisolated static func parseStatus<S: StringProtocol>(_ line: S) -> Status? {
        let prefix = "TERMCTL_STATUS "
        guard line.hasPrefix(prefix) else { return nil }
        let json = line.dropFirst(prefix.count)
        guard let data = json.data(using: .utf8) else { return nil }
        return try? JSONDecoder().decode(Status.self, from: data)
    }

    static func agentBinaryURL() -> URL? {
        Bundle.main.url(forResource: "termctl-agent", withExtension: nil)
    }
}
