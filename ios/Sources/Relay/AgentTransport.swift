import Foundation
import Network
import CryptoKit

/// A message-level link to an agent: WebSocket text frames carry JSON control
/// messages, binary frames carry PTY data (specs/05-protocol.md). LAN and relay
/// connections implement this, so AgentConnection's protocol logic is shared.
/// Callbacks may arrive on any thread.
protocol AgentTransport: AnyObject {
    var onReady: (() -> Void)? { get set }
    var onText: ((Data) -> Void)? { get set }
    var onBinary: ((Data) -> Void)? { get set }
    var onFailure: ((String) -> Void)? { get set }
    func start()
    func sendText(_ data: Data)
    func sendBinary(_ data: Data)
    func cancel()
}

/// Uppercase hex SHA-256 of a certificate's DER bytes: the pinned fingerprint.
func certificateFingerprint(_ der: Data) -> String {
    SHA256.hash(data: der).map { String(format: "%02X", $0) }.joined()
}

/// Direct TLS WebSocket over the LAN (Network.framework). The certificate is
/// pinned by fingerprint; with no pin yet it is trusted on first use and the
/// fingerprint reported through `onFirstUse`.
final class LANTransport: AgentTransport {
    var onReady: (() -> Void)?
    var onText: ((Data) -> Void)?
    var onBinary: ((Data) -> Void)?
    var onFailure: ((String) -> Void)?

    private let endpoint: NWEndpoint
    private let pinned: String?
    private let onFirstUse: (String) -> Void
    private var conn: NWConnection?
    private let queue = DispatchQueue(label: "tech.sp33c.termctl.conn")

    init(endpoint: NWEndpoint, pinned: String?, onFirstUse: @escaping (String) -> Void) {
        self.endpoint = endpoint
        self.pinned = pinned
        self.onFirstUse = onFirstUse
    }

    func start() {
        let tls = NWProtocolTLS.Options()
        let pinned = pinned
        let onFirstUse = onFirstUse
        sec_protocol_options_set_verify_block(
            tls.securityProtocolOptions,
            { _, trust, complete in
                let secTrust = sec_trust_copy_ref(trust).takeRetainedValue()
                guard
                    let chain = SecTrustCopyCertificateChain(secTrust) as? [SecCertificate],
                    let leaf = chain.first
                else { complete(false); return }
                let fp = certificateFingerprint(SecCertificateCopyData(leaf) as Data)
                if let pinned {
                    complete(pinned == fp)            // strict after first pairing
                } else {
                    onFirstUse(fp)
                    complete(true)                    // trust-on-first-use
                }
            },
            queue
        )

        let params = NWParameters(tls: tls)
        let ws = NWProtocolWebSocket.Options()
        ws.autoReplyPing = true
        params.defaultProtocolStack.applicationProtocols.insert(ws, at: 0)

        let conn = NWConnection(to: endpoint, using: params)
        self.conn = conn
        conn.stateUpdateHandler = { [weak self] state in
            switch state {
            case .ready:
                self?.onReady?()
            case let .failed(error):
                self?.onFailure?(error.localizedDescription)
            case let .waiting(error):
                self?.onFailure?(error.localizedDescription)
            default:
                break
            }
        }
        conn.start(queue: queue)
        receiveLoop()
    }

    func cancel() {
        conn?.cancel()
        conn = nil
    }

    func sendText(_ data: Data) { send(data, opcode: .text) }
    func sendBinary(_ data: Data) { send(data, opcode: .binary) }

    private func send(_ data: Data, opcode: NWProtocolWebSocket.Opcode) {
        let meta = NWProtocolWebSocket.Metadata(opcode: opcode)
        let ctx = NWConnection.ContentContext(identifier: "\(opcode)", metadata: [meta])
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
                case .text: self.onText?(data)
                case .binary: self.onBinary?(data)
                default: break
                }
            }
            if let error {
                self.onFailure?(error.localizedDescription)
            } else {
                self.receiveLoop()
            }
        }
    }
}
