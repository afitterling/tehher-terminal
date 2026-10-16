import Foundation
#if os(iOS)
import UIKit
#endif

/// This device's name, sent as the `label` the host admin sees.
func deviceName() -> String {
    #if os(iOS)
    return UIDevice.current.name
    #else
    return Host.current().localizedName ?? ProcessInfo.processInfo.hostName
    #endif
}

/// One connection to a single agent, over the LAN or through the relay. Owns
/// auth (owner pairing or guest login), the recording notice, the session list
/// and routing of PTY bytes to the active terminal view.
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
    /// DIAGNOSTIC: the last terminal size we negotiated with the agent, shown as
    /// a small on-screen overlay to tell sizing bugs from rendering bugs.
    @Published var negotiatedSize: String = "no resize yet"

    /// "owner" (paired device, host shell) or "guest" (spaces only, recorded).
    @Published var role: String = "owner"
    /// Spaces a guest may open sessions in.
    @Published var spaces: [SpaceInfo] = []
    /// Set while a guest must accept the recording notice before any session.
    @Published var consentNotice: String?
    /// Why the agent last ended a session (e.g. "space no longer granted").
    @Published var closedReason: String?
    /// Sessions that have ended, with the agent's reason ("" = normal exit).
    @Published var endedSessions: [String: String] = [:]
    /// A non-fatal error from the agent while connected (shown as an alert).
    @Published var lastError: String?
    /// Error from the last pairing/login attempt (shown on the auth form).
    @Published var authError: String?

    var isGuest: Bool { role == "guest" }
    var viaRelay: Bool { machine.endpoint == nil && machine.relay != nil }

    let machine: DiscoveredMachine

    /// Set by the active terminal view to receive PTY output for its session
    /// (iOS: one terminal on screen at a time).
    var onData: ((String, [UInt8]) -> Void)?

    /// Per-session output handlers (macOS: one window per session). Output for
    /// a session with no handler yet is buffered and replayed on attach, so the
    /// first prompt isn't lost while its window opens.
    private var dataHandlers: [String: ([UInt8]) -> Void] = [:]
    private var pendingData: [String: [UInt8]] = [:]
    private let pendingLimit = 1 << 20

    /// Routes a session's output to handler, replaying anything buffered.
    func attach(session id: String, handler: @escaping ([UInt8]) -> Void) {
        dataHandlers[id] = handler
        if let buffered = pendingData.removeValue(forKey: id), !buffered.isEmpty {
            handler(buffered)
        }
    }

    func detach(session id: String) {
        dataHandlers[id] = nil
    }

    private func route(_ id: String, _ bytes: [UInt8]) {
        if let handler = dataHandlers[id] {
            handler(bytes)
        } else if let onData {
            onData(id, bytes)
        } else {
            var buf = pendingData[id, default: []]
            buf.append(contentsOf: bytes)
            if buf.count > pendingLimit { buf.removeFirst(buf.count - pendingLimit) }
            pendingData[id] = buf
        }
    }

    private var transport: AgentTransport?
    private var pinnedFingerprint: String?
    /// Tokens already tried in this connection's hello sequence.
    private var triedOwnerToken = false
    private var triedGuestToken = false

    private var ownerTokenKey: String { "token-\(machine.keyID)" }
    private var guestTokenKey: String { "gtoken-\(machine.keyID)" }

    init(machine: DiscoveredMachine) {
        self.machine = machine
        self.pinnedFingerprint = Keychain.loadString("fp-\(machine.keyID)")
    }

    // MARK: - Connection lifecycle

    func connect() {
        // Idempotent: one long-lived connection per machine. The agent binds
        // every PTY session to its connection, so reconnecting would orphan all
        // open sessions — we must not reopen while one is already live.
        guard transport == nil else { return }
        phase = .connecting

        let transport: AgentTransport
        if let endpoint = machine.endpoint {
            transport = LANTransport(endpoint: endpoint, pinned: pinnedFingerprint) { [weak self] fp in
                DispatchQueue.main.async { self?.storeFingerprint(fp) }
            }
        } else if let route = machine.relay {
            guard let pinned = pinnedFingerprint else {
                phase = .failed("No pinned certificate fingerprint for this host. Scan its QR code or enter the fingerprint.")
                return
            }
            transport = RelayTransport(route: route, pinned: pinned,
                                       token: Keychain.loadString(relayTokenKey(machine.keyID)))
        } else {
            phase = .failed("No way to reach this host")
            return
        }
        // Hop to the main queue in arrival order (FIFO), keeping PTY output and
        // control messages in sequence.
        transport.onReady = { [weak self] in
            DispatchQueue.main.async { self?.onReady() }
        }
        transport.onText = { [weak self] data in
            guard let msg = try? JSONDecoder().decode(ControlMsg.self, from: data) else { return }
            DispatchQueue.main.async { self?.handleControl(msg) }
        }
        transport.onBinary = { [weak self] data in
            guard let frame = Frame.decodeData(data) else { return }
            DispatchQueue.main.async { self?.route(frame.id, frame.payload) }
        }
        transport.onFailure = { [weak self] message in
            DispatchQueue.main.async {
                guard let self else { return }
                // If the agent explained itself just before closing (e.g. "this
                // relay access token belongs to someone else"), show that.
                self.phase = .failed(self.authError ?? message)
            }
        }
        self.transport = transport
        transport.start()
    }

    func disconnect() {
        transport?.cancel()
        transport = nil
    }

    deinit {
        // Tear the socket down only when this machine's view is popped for good
        // (the StateObject is released) — not while merely navigating into a
        // terminal screen that sits on top of it.
        transport?.cancel()
    }

    private func onReady() {
        triedOwnerToken = false
        triedGuestToken = false
        sendHelloWithNextToken()
    }

    /// Tries the stored owner token, then the stored guest token; with neither
    /// left, asks the user to pair or log in.
    private func sendHelloWithNextToken() {
        if !triedOwnerToken {
            triedOwnerToken = true
            if let token = Keychain.loadString(ownerTokenKey) {
                send(ControlMsg(type: "hello", token: token))
                return
            }
        }
        if !triedGuestToken {
            triedGuestToken = true
            if let token = Keychain.loadString(guestTokenKey) {
                send(ControlMsg(type: "hello", token: token))
                return
            }
        }
        phase = .needPairing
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

    func pair(code: String) {
        authError = nil
        send(ControlMsg(type: "pair", code: code, label: deviceName()))
    }

    func login(username: String, password: String) {
        authError = nil
        send(ControlMsg(type: "login", label: deviceName(),
                        username: username.trimmingCharacters(in: .whitespaces), password: password))
    }

    /// Accept the recording notice (guests must, before any session).
    func acceptNotice() { send(ControlMsg(type: "consent")) }

    /// Decline the recording notice: no session is possible, so disconnect.
    func declineNotice() {
        consentNotice = nil
        disconnect()
        phase = .failed("You declined the recording notice, so no session can be opened.")
    }

    func listSessions() { send(ControlMsg(type: "list_sessions")) }

    func createSession(cols: Int = 80, rows: Int = 24) {
        send(ControlMsg(type: "create_session", cols: cols, rows: rows))
    }

    /// Guests: open a session in one of their granted spaces.
    func createSession(in space: SpaceInfo, cols: Int = 80, rows: Int = 24) {
        send(ControlMsg(type: "create_session", cols: cols, rows: rows, space: space.id))
    }

    /// Owners: open a shell inside a space (sandboxed, always recorded by the
    /// host) and/or in a start folder the host allows. nil/empty = default.
    func createSession(space: String?, cwd: String?, cols: Int = 80, rows: Int = 24) {
        func clean(_ s: String?) -> String? {
            let t = s?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return t.isEmpty ? nil : t
        }
        send(ControlMsg(type: "create_session", cols: cols, rows: rows, space: clean(space), cwd: clean(cwd)))
    }

    func resize(id: String, cols: Int, rows: Int) {
        negotiatedSize = "\(cols)×\(rows)"
        send(ControlMsg(type: "resize", id: id, cols: cols, rows: rows))
    }

    func close(id: String) { send(ControlMsg(type: "close", id: id)) }

    func sendInput(id: String, bytes: ArraySlice<UInt8>) {
        transport?.sendBinary(Frame.encodeData(id: id, Array(bytes)))
    }

    // MARK: - Incoming

    private func handleControl(_ msg: ControlMsg) {
        switch msg.type {
        case "hello_ok":
            authenticated(msg)
        case "need_pairing":
            // The token just tried is unknown, revoked or expired: forget a
            // stale guest token, then try the next one or ask the user.
            if triedGuestToken { Keychain.delete(guestTokenKey) }
            sendHelloWithNextToken()
        case "paired":
            if let token = msg.token { Keychain.saveString(token, account: ownerTokenKey) }
            authenticated(msg)
        case "logged_in":
            if let token = msg.token { Keychain.saveString(token, account: guestTokenKey) }
            authenticated(msg)
        case "consent_ok":
            consentNotice = nil
        case "sessions":
            sessions = msg.sessions ?? []
            if let spaces = msg.spaces { self.spaces = spaces }
        case "session_started":
            let id = msg.id ?? ""
            if !sessions.contains(where: { $0.id == id }) {
                let title = spaces.first(where: { $0.id == msg.space })?.name ?? "shell"
                sessions.append(SessionInfo(id: id, title: title, cols: 80, rows: 24, space: msg.space))
            }
            activeSessionID = id
        case "session_closed":
            sessions.removeAll { $0.id == msg.id }
            if let id = msg.id {
                pendingData[id] = nil
                endedSessions[id] = msg.reason ?? ""
            }
            if activeSessionID == msg.id { activeSessionID = nil }
            if let reason = msg.reason, !reason.isEmpty, reason != "closed by client" {
                closedReason = reason
            }
        case "error":
            let message = msg.message ?? "unknown error"
            if phase == .ready {
                lastError = message            // e.g. "you don't have access to that space"
            } else if phase == .needPairing {
                authError = message            // wrong code/password, rate limited
            } else {
                phase = .failed(message)
            }
        default:
            break
        }
    }

    private func authenticated(_ msg: ControlMsg) {
        // A fresh relay access token (issued on paired / hello_ok / logged_in)
        // lets this device reach the host from anywhere later.
        if let rt = msg.relayToken, !rt.isEmpty {
            Keychain.saveString(rt, account: relayTokenKey(machine.keyID))
        }
        role = msg.role ?? "owner"
        spaces = msg.spaces ?? []
        authError = nil
        if role == "guest", msg.needsConsent == true {
            consentNotice = msg.notice ?? "This session is recorded."
        }
        phase = .ready
        listSessions()
    }

    private func storeFingerprint(_ fp: String) {
        pinnedFingerprint = fp
        Keychain.saveString(fp, account: "fp-\(machine.keyID)")
    }

    private func send(_ msg: ControlMsg) {
        guard let data = try? JSONEncoder().encode(msg) else { return }
        transport?.sendText(data)
    }
}
