import Foundation
import Network
import CryptoKit

/// One TLS WebSocket connection to a single agent. Owns auth/pairing, the
/// session list, and routing of PTY bytes to the active terminal view.
@MainActor
final class AgentConnection: ObservableObject {
    enum Phase: Equatable {
        case connecting
        case needPairing
        case ready
        case failed(String)
    }

    @Published var phase: Phase = .connecting
    @Published var sessions: [SessionInfo] = []
    @Published var activeSessionID: String?
    /// User-chosen display names per session id (client-side only).
    @Published var sessionNames: [String: String] = [:]

    let machine: DiscoveredMachine

    /// Set by the active terminal view to receive PTY output for its session.
    var onData: ((String, [UInt8]) -> Void)?

    private var conn: NWConnection?
    private let queue = DispatchQueue(label: "tech.sp33c.termctl.conn")
    private var pinnedFingerprint: String?

    init(machine: DiscoveredMachine) {
        self.machine = machine
        self.pinnedFingerprint = Keychain.loadString("fp-\(machine.id)")
    }

    // MARK: - Connection lifecycle

    func connect() {
        // Idempotent: one long-lived connection per machine. The agent binds
        // every PTY session to its connection, so reconnecting would orphan all
        // open sessions — we must not reopen while one is already live.
        guard conn == nil else { return }

        let tls = NWProtocolTLS.Options()
        let pinned = pinnedFingerprint
        sec_protocol_options_set_verify_block(
            tls.securityProtocolOptions,
            { [weak self] _, trust, complete in
                let secTrust = sec_trust_copy_ref(trust).takeRetainedValue()
                guard
                    let chain = SecTrustCopyCertificateChain(secTrust) as? [SecCertificate],
                    let leaf = chain.first
                else { complete(false); return }
                let der = SecCertificateCopyData(leaf) as Data
                let fp = SHA256.hash(data: der).map { String(format: "%02X", $0) }.joined()
                if let pinned {
                    complete(pinned == fp)            // strict after first pairing
                } else {
                    Task { @MainActor in self?.storeFingerprint(fp) }
                    complete(true)                    // trust-on-first-use
                }
            },
            queue
        )

        let params = NWParameters(tls: tls)
        let ws = NWProtocolWebSocket.Options()
        ws.autoReplyPing = true
        params.defaultProtocolStack.applicationProtocols.insert(ws, at: 0)

        let conn = NWConnection(to: machine.endpoint, using: params)
        self.conn = conn
        conn.stateUpdateHandler = { [weak self] state in
            switch state {
            case .ready:
                Task { @MainActor in self?.onReady() }
            case let .failed(error):
                Task { @MainActor in self?.phase = .failed(error.localizedDescription) }
            case let .waiting(error):
                Task { @MainActor in self?.phase = .failed(error.localizedDescription) }
            default:
                break
            }
        }
        conn.start(queue: queue)
        receiveLoop()
    }

    func disconnect() {
        conn?.cancel()
        conn = nil
    }

    deinit {
        // Tear the socket down only when this machine's view is popped for good
        // (the StateObject is released) — not while merely navigating into a
        // terminal screen that sits on top of it.
        conn?.cancel()
    }

    private func onReady() {
        let token = Keychain.loadString("token-\(machine.id)")
        send(ControlMsg(type: "hello", token: token))
    }

    // MARK: - Commands

    /// The name shown for a session: the user's custom name, else the agent's
    /// title, else a fallback derived from the id.
    func displayName(for id: String) -> String {
        if let custom = sessionNames[id], !custom.isEmpty { return custom }
        if let s = sessions.first(where: { $0.id == id }), !s.title.isEmpty { return s.title }
        return "Terminal \(id)"
    }

    func rename(id: String, to name: String) {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        sessionNames[id] = trimmed.isEmpty ? nil : trimmed
    }

    func pair(code: String) { send(ControlMsg(type: "pair", code: code)) }
    func listSessions() { send(ControlMsg(type: "list_sessions")) }
    func createSession(cols: Int = 80, rows: Int = 24) {
        send(ControlMsg(type: "create_session", cols: cols, rows: rows))
    }
    func resize(id: String, cols: Int, rows: Int) {
        send(ControlMsg(type: "resize", id: id, cols: cols, rows: rows))
    }
    func close(id: String) { send(ControlMsg(type: "close", id: id)) }

    func sendInput(id: String, bytes: ArraySlice<UInt8>) {
        sendBinary(Frame.encodeData(id: id, Array(bytes)))
    }

    // MARK: - Incoming

    private func handleControl(_ msg: ControlMsg) {
        switch msg.type {
        case "hello_ok":
            phase = .ready
            listSessions()
        case "need_pairing":
            phase = .needPairing
        case "paired":
            if let token = msg.token { Keychain.saveString(token, account: "token-\(machine.id)") }
            phase = .ready
            listSessions()
        case "sessions":
            sessions = msg.sessions ?? []
        case "session_started":
            let id = msg.id ?? ""
            if !sessions.contains(where: { $0.id == id }) {
                sessions.append(SessionInfo(id: id, title: "shell", cols: 80, rows: 24))
            }
            activeSessionID = id
        case "session_closed":
            sessions.removeAll { $0.id == msg.id }
            if activeSessionID == msg.id { activeSessionID = nil }
        case "error":
            phase = .failed(msg.message ?? "unknown error")
        default:
            break
        }
    }

    private func storeFingerprint(_ fp: String) {
        pinnedFingerprint = fp
        Keychain.saveString(fp, account: "fp-\(machine.id)")
    }

    // MARK: - Socket I/O

    private func send(_ msg: ControlMsg) {
        guard let data = try? JSONEncoder().encode(msg) else { return }
        let meta = NWProtocolWebSocket.Metadata(opcode: .text)
        let ctx = NWConnection.ContentContext(identifier: "text", metadata: [meta])
        conn?.send(content: data, contentContext: ctx, isComplete: true,
                   completion: .contentProcessed { _ in })
    }

    private func sendBinary(_ data: Data) {
        let meta = NWProtocolWebSocket.Metadata(opcode: .binary)
        let ctx = NWConnection.ContentContext(identifier: "binary", metadata: [meta])
        conn?.send(content: data, contentContext: ctx, isComplete: true,
                   completion: .contentProcessed { _ in })
    }

    private func receiveLoop() {
        conn?.receiveMessage { [weak self] data, context, _, error in
            guard let self else { return }
            if let data, let context,
               let meta = context.protocolMetadata(definition: NWProtocolWebSocket.definition)
                   as? NWProtocolWebSocket.Metadata {
                switch meta.opcode {
                case .text:
                    if let msg = try? JSONDecoder().decode(ControlMsg.self, from: data) {
                        Task { @MainActor in self.handleControl(msg) }
                    }
                case .binary:
                    if let frame = Frame.decodeData(data) {
                        Task { @MainActor in self.onData?(frame.id, frame.payload) }
                    }
                default:
                    break
                }
            }
            if error == nil {
                self.receiveLoop()
            } else {
                Task { @MainActor in self.phase = .failed(error!.localizedDescription) }
            }
        }
    }
}
