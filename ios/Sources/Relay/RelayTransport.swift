import Foundation
import CryptoKit
import NIOCore
import NIOEmbedded
import NIOSSL
import NIOTLS

/// Where to reach an agent from outside the LAN: the termctl relay
/// (sst/relay) and the agent's relay host id.
struct RelayRoute: Hashable, Codable {
    var url: String      // wss://….execute-api.eu-central-1.amazonaws.com/$default
    var hostID: String
}

/// Keychain account holding the relay access token for a host (specs/14).
func relayTokenKey(_ machineID: String) -> String { "rtoken-\(machineID)" }

/// Reaches an agent through the relay, end-to-end encrypted:
///
///   URLSessionWebSocketTask (wss to the relay, AWS certificate)
///     └─ relay frames "d<seq> <base64>", reordered by seq      (RelayFraming)
///         └─ TLS to the agent, pinned by certificate fingerprint (NIOSSL)
///             └─ HTTP/1.1 upgrade + WebSocket frames             (WSCodec)
///                 └─ the normal JSON / binary protocol
///
/// The relay only ever sees TLS ciphertext. A pinned fingerprint is required:
/// trust-on-first-use through a relay would let the relay impersonate the agent.
final class RelayTransport: AgentTransport {
    var onReady: (() -> Void)?
    var onText: ((Data) -> Void)?
    var onBinary: ((Data) -> Void)?
    var onFailure: ((String) -> Void)?

    private let route: RelayRoute
    private let pinned: String
    private let worker = SerialThread(name: "tech.sp33c.termctl.relay")

    // Relay leg (touched on the worker thread only).
    private var task: URLSessionWebSocketTask?
    private var outSeq: UInt64 = 0
    private var reorder = RelayReorder()
    private var keepalive: DispatchSourceTimer?

    // TLS + WebSocket leg (worker thread only: EmbeddedChannel is thread-bound).
    private var channel: EmbeddedChannel?
    private var httpBuffer = Data()
    private var upgraded = false
    private var wsKey = ""
    private var codec = WSCodec()
    private var finished = false

    /// Relay access token (specs/14); nil connects without one (older relays).
    private let token: String?

    /// Message shown when the relay refuses the access token (HTTP 401).
    static let revokedMessage = "Remote access was revoked or has expired. Connect once on the same network as the host to refresh it."

    init(route: RelayRoute, pinned: String, token: String? = nil) {
        self.route = route
        self.token = token
        self.pinned = pinned.uppercased().replacingOccurrences(of: ":", with: "")
    }

    func start() {
        worker.async { self.startOnWorker() }
    }

    func cancel() {
        worker.async { self.finish(nil) }
    }

    func sendText(_ data: Data) {
        worker.async { self.writePlain(WSCodec.encode(.text, data)) }
    }

    func sendBinary(_ data: Data) {
        worker.async { self.writePlain(WSCodec.encode(.binary, data)) }
    }

    // MARK: - Setup

    private func startOnWorker() {
        guard var comps = URLComponents(string: route.url), comps.scheme == "wss" else {
            return finish("Invalid relay URL")
        }
        var items = comps.queryItems ?? []
        items.append(URLQueryItem(name: "role", value: "client"))
        items.append(URLQueryItem(name: "host", value: route.hostID))
        if let token, !token.isEmpty {
            items.append(URLQueryItem(name: "token", value: token))
        }
        comps.queryItems = items
        // "$default" is a literal path segment of the API Gateway stage URL.
        guard let url = comps.url else { return finish("Invalid relay URL") }

        do {
            try setUpTLS()
        } catch {
            return finish("TLS setup failed: \(error)")
        }

        let task = URLSession.shared.webSocketTask(with: url)
        self.task = task
        task.resume()
        receiveRelay()

        let timer = DispatchSource.makeTimerSource(queue: .global())
        timer.schedule(deadline: .now() + 240, repeating: 240)
        timer.setEventHandler { [weak self] in
            self?.worker.async { self?.task?.send(.string("p")) { _ in } }
        }
        timer.resume()
        keepalive = timer

        // Start the TLS handshake: the ClientHello goes out as the first data
        // frame, which is also what makes the relay's connection usable.
        if let channel {
            _ = channel.connect(to: try! SocketAddress(ipAddress: "127.0.0.1", port: 1))
            channel.embeddedEventLoop.run()
        }
        flushCiphertext()
    }

    /// TLS client handler that accepts exactly the certificate whose SHA-256
    /// fingerprint is `pinned` (uppercase hex).
    static func makePinnedTLSHandler(pinned: String) throws -> NIOSSLClientHandler {
        var config = TLSConfiguration.makeClientConfiguration()
        config.minimumTLSVersion = .tlsv12
        // The agent's cert is self-signed; trust comes from the pinned
        // fingerprint in the custom verification callback below.
        config.certificateVerification = .noHostnameVerification
        config.trustRoots = .certificates([])   // no CA store: the pin is the only trust
        let context = try NIOSSLContext(configuration: config)
        return try NIOSSLClientHandler(context: context, serverHostname: nil) { certs, promise in
            guard let leaf = certs.first, let der = try? leaf.toDERBytes() else {
                promise.succeed(.failed); return
            }
            promise.succeed(certificateFingerprint(Data(der)) == pinned ? .certificateVerified : .failed)
        }
    }

    private func setUpTLS() throws {
        let ssl = try Self.makePinnedTLSHandler(pinned: pinned)
        let channel = EmbeddedChannel()
        try channel.pipeline.syncOperations.addHandler(ssl)
        try channel.pipeline.syncOperations.addHandler(PlaintextHandler(owner: self))
        self.channel = channel
    }

    // MARK: - Relay leg

    private func receiveRelay() {
        task?.receive { [weak self] result in
            guard let self else { return }
            self.worker.async {
                switch result {
                case let .failure(error):
                    let status = (self.task?.response as? HTTPURLResponse)?.statusCode
                    switch status {
                    case 401, 403: self.finish(Self.revokedMessage)
                    case 404: self.finish("The host is not connected to the relay right now")
                    default: self.finish("Relay: \(error.localizedDescription)")
                    }
                case let .success(message):
                    let text: String
                    switch message {
                    case let .string(s): text = s
                    case let .data(d): text = String(decoding: d, as: UTF8.self)
                    @unknown default: text = ""
                    }
                    self.handleRelay(text)
                    if !self.finished { self.receiveRelay() }
                }
            }
        }
    }

    private func handleRelay(_ text: String) {
        switch RelayFrame.parse(text) {
        case .closed:
            finish("The host went offline")
        case .ignored:
            break
        case let .data(seq, payload):
            guard let ready = reorder.add(seq: seq, payload) else {
                return finish("Relay stream corrupted")
            }
            guard !ready.isEmpty, let channel else { return }
            do {
                try channel.writeInbound(channel.allocator.buffer(bytes: ready))
            } catch {
                return finish(Self.describe(error))
            }
            flushCiphertext()
        }
    }

    /// Sends everything NIOSSL produced to the relay, in order, chunked.
    private func flushCiphertext() {
        guard let channel, let task else { return }
        // Run pending event-loop tasks first: NIOSSL finishes the custom
        // (pinning) verification through one, and EmbeddedEventLoop only runs
        // tasks when asked.
        channel.embeddedEventLoop.run()
        while let buf = try? channel.readOutbound(as: ByteBuffer.self) {
            var data = Data(buf.readableBytesView)
            while !data.isEmpty {
                let chunk = data.prefix(RelayFrame.chunkSize)
                data.removeFirst(chunk.count)
                outSeq += 1
                task.send(.string(RelayFrame.encodeData(seq: outSeq, Data(chunk)))) { [weak self] error in
                    if let error { self?.worker.async { self?.finish("Relay: \(error.localizedDescription)") } }
                }
            }
        }
    }

    // MARK: - Plaintext leg (inside TLS)

    fileprivate func tlsReady() {
        var keyBytes = [UInt8](repeating: 0, count: 16)
        for i in keyBytes.indices { keyBytes[i] = .random(in: 0 ... 255) }
        wsKey = Data(keyBytes).base64EncodedString()
        let request = "GET /ws HTTP/1.1\r\nHost: agent\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
            "Sec-WebSocket-Key: \(wsKey)\r\nSec-WebSocket-Version: 13\r\n\r\n"
        writePlain(Data(request.utf8), flush: false)
    }

    fileprivate func plaintext(_ data: Data) {
        if !upgraded {
            httpBuffer.append(data)
            guard let end = httpBuffer.range(of: Data("\r\n\r\n".utf8)) else { return }
            let head = String(decoding: httpBuffer[..<end.lowerBound], as: UTF8.self)
            let rest = httpBuffer[end.upperBound...]
            httpBuffer = Data()
            let accept = Data(Insecure.SHA1.hash(data: Data((wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").utf8)))
                .base64EncodedString()
            guard head.hasPrefix("HTTP/1.1 101"), head.localizedCaseInsensitiveContains(accept) else {
                return finish("Agent refused the WebSocket upgrade")
            }
            upgraded = true
            onReady?()
            if !rest.isEmpty { plaintext(Data(rest)) }
            return
        }
        do {
            for msg in try codec.feed(data) {
                switch msg.opcode {
                case .text: onText?(msg.payload)
                case .binary: onBinary?(msg.payload)
                case .ping: writePlain(WSCodec.encode(.pong, msg.payload), flush: false)
                case .close: return finish("The agent closed the connection")
                default: break
                }
            }
        } catch {
            finish("Protocol error: \(error)")
        }
    }

    private func writePlain(_ data: Data, flush: Bool = true) {
        guard let channel, !finished else { return }
        channel.writeAndFlush(channel.allocator.buffer(bytes: data), promise: nil)
        if flush { flushCiphertext() }
    }

    fileprivate func tlsFailed(_ error: Error) {
        finish(Self.describe(error))
    }

    private static func describe(_ error: Error) -> String {
        if case NIOSSLError.handshakeFailed = error {
            return "The host's certificate does not match the pinned fingerprint"
        }
        return "Secure channel failed: \(error)"
    }

    // MARK: - Teardown

    private func finish(_ reason: String?) {
        guard !finished else { return }
        finished = true
        keepalive?.cancel()
        keepalive = nil
        task?.cancel(with: .normalClosure, reason: nil)
        task = nil
        _ = try? channel?.finish()
        channel = nil
        worker.stop()
        if let reason { onFailure?(reason) }
    }
}

/// Receives decrypted bytes and TLS events from the NIOSSL handler.
private final class PlaintextHandler: ChannelInboundHandler {
    typealias InboundIn = ByteBuffer
    weak var owner: RelayTransport?

    init(owner: RelayTransport) { self.owner = owner }

    func channelRead(context: ChannelHandlerContext, data: NIOAny) {
        let buf = unwrapInboundIn(data)
        owner?.plaintext(Data(buf.readableBytesView))
    }

    func userInboundEventTriggered(context: ChannelHandlerContext, event: Any) {
        if case .handshakeCompleted = event as? TLSUserEvent { owner?.tlsReady() }
        context.fireUserInboundEventTriggered(event)
    }

    func errorCaught(context: ChannelHandlerContext, error: Error) {
        owner?.tlsFailed(error)
    }
}

/// Runs closures one at a time on a single dedicated thread (EmbeddedChannel
/// must always be used from the thread that created it).
final class SerialThread {
    private let cond = NSCondition()
    private var work: [() -> Void] = []
    private var thread: Thread?
    private var stopped = false

    init(name: String) {
        let t = Thread { [weak self] in self?.run() }
        t.name = name
        thread = t
        t.start()
    }

    func async(_ block: @escaping () -> Void) {
        cond.lock()
        work.append(block)
        cond.signal()
        cond.unlock()
    }

    /// Ends the thread after the currently queued work.
    func stop() {
        cond.lock()
        stopped = true
        cond.signal()
        cond.unlock()
    }

    private func run() {
        while true {
            cond.lock()
            while work.isEmpty && !stopped { cond.wait() }
            let batch = work
            work.removeAll()
            let done = stopped
            cond.unlock()
            for block in batch { block() }
            if done { return }
        }
    }
}
