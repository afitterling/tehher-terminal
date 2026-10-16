import XCTest
import NIOCore
import NIOEmbedded
import NIOSSL
import NIOTLS
@testable import Termctl

final class RelayFramingTests: XCTestCase {
    func testFrameRoundTrip() {
        let payload = Data((0 ..< 300).map { UInt8($0 & 0xFF) })
        let text = RelayFrame.encodeData(seq: 7, payload)
        XCTAssertTrue(text.hasPrefix("d7 "))
        XCTAssertEqual(RelayFrame.parse(text), .data(seq: 7, payload: payload))
        XCTAssertEqual(RelayFrame.parse("c"), .closed)
        XCTAssertEqual(RelayFrame.parse("dx abc"), .ignored)
        XCTAssertEqual(RelayFrame.parse(""), .ignored)
    }

    func testReorderReleasesInSequence() {
        var r = RelayReorder()
        XCTAssertEqual(r.add(seq: 3, Data("c".utf8)), Data())
        XCTAssertEqual(r.add(seq: 2, Data("b".utf8)), Data())
        XCTAssertEqual(r.add(seq: 1, Data("a".utf8)), Data("abc".utf8))
        XCTAssertNil(r.add(seq: 2, Data("b".utf8)), "replayed frame must break the stream")
    }

    func testReorderGivesUpOnHugeGap() {
        var r = RelayReorder()
        for seq in 2 ... UInt64(RelayReorder.maxPending + 1) {
            XCTAssertNotNil(r.add(seq: seq, Data([1])))
        }
        XCTAssertNil(r.add(seq: UInt64(RelayReorder.maxPending + 2), Data([1])))
    }

    func testWebSocketCodec() throws {
        // Client frames are masked; decode them back by feeding through a codec
        // (it unmasks) — including a 70 KB frame (64-bit length) split in pieces.
        let big = Data(repeating: 0x41, count: 70_000)
        let wire = WSCodec.encode(.text, Data("hi".utf8)) + WSCodec.encode(.binary, big) + WSCodec.encode(.ping, Data())
        var codec = WSCodec()
        var msgs: [WSCodec.Message] = []
        var i = wire.startIndex
        while i < wire.endIndex {
            let j = wire.index(i, offsetBy: min(1000, wire.distance(from: i, to: wire.endIndex)))
            msgs += try codec.feed(wire[i ..< j])
            i = j
        }
        XCTAssertEqual(msgs.map(\.opcode), [.text, .binary, .ping])
        XCTAssertEqual(msgs[0].payload, Data("hi".utf8))
        XCTAssertEqual(msgs[1].payload, big)
    }

    func testWebSocketFragmentsFromServer() throws {
        // Unmasked server frames: "he" (text, FIN=0) + "llo" (continuation, FIN=1).
        let wire = Data([0x01, 0x02]) + Data("he".utf8) + Data([0x80, 0x03]) + Data("llo".utf8)
        var codec = WSCodec()
        let msgs = try codec.feed(wire)
        XCTAssertEqual(msgs, [WSCodec.Message(opcode: .text, payload: Data("hello".utf8))])
    }
}

final class InviteLinkTests: XCTestCase {
    private let fp = String(repeating: "AB", count: 32)

    func testJoinLink() throws {
        let relay = "wss://x.execute-api.eu-central-1.amazonaws.com/$default"
        var c = URLComponents(string: "termctl://join")!
        c.queryItems = [
            .init(name: "host", value: "mac.local"), .init(name: "port", value: "7681"),
            .init(name: "fp", value: fp), .init(name: "relay", value: relay),
            .init(name: "hid", value: "abcdefgh12345678"), .init(name: "user", value: "bob"),
            .init(name: "rt", value: "payload.sig"),
        ]
        let info = try XCTUnwrap(PairingInfo(url: c.url!))
        XCTAssertEqual(info.kind, .join)
        XCTAssertEqual(info.username, "bob")
        XCTAssertEqual(info.relayToken, "payload.sig")
        XCTAssertNil(info.code)
        XCTAssertEqual(info.machineID, "mac")
        XCTAssertEqual(info.relay, RelayRoute(url: relay, hostID: "abcdefgh12345678"))
        XCTAssertEqual(info.savedHost?.id, "mac", "remote entry shares the LAN machine's keys")
    }

    func testLegacyPairLinkStillParses() throws {
        let url = URL(string: "termctl://pair?host=mac.local&port=7681&fp=\(fp)&code=123456")!
        let info = try XCTUnwrap(PairingInfo(url: url))
        XCTAssertEqual(info.kind, .pair)
        XCTAssertEqual(info.code, "123456")
        XCTAssertNil(info.relayToken)
        XCTAssertNil(info.relay)
    }
}

/// End-to-end TLS between the client handler used for the relay and a NIOSSL
/// server (standing in for the agent), shuttling bytes by hand like the relay.
final class PinnedTLSTests: XCTestCase {
    static let certPEM = """
-----BEGIN CERTIFICATE-----
MIIBGjCBwAIJAN9XoXWAExEoMAoGCCqGSM49BAMCMBUxEzARBgNVBAMMCnRlc3Qt
YWdlbnQwHhcNMjYwOTI1MTcwNTQ2WhcNMzYwOTIyMTcwNTQ2WjAVMRMwEQYDVQQD
DAp0ZXN0LWFnZW50MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEQdpH5/k2AuAa
vJliv/W3NNl1yA2uknC0pMgzlzuiFGP7U1YMGZAL6G89sF29N1eS8hlbMRgAE2zs
ySHwgoyzWjAKBggqhkjOPQQDAgNJADBGAiEAuRusMi3SvKHohsaCiQ1vuXH2P9le
amtKmj95rBmONMoCIQC6Gmlezq75wS6aFRtyakkqXM98iYX2VyJHSwuy+sdLuw==
-----END CERTIFICATE-----
"""
    static let keyPEM = """
-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQgoERuSCVearLgchjD
1Z5s7KSceJzc0HIzNblK9wHidU+hRANCAARB2kfn+TYC4Bq8mWK/9bc02XXIDa6S
cLSkyDOXO6IUY/tTVgwZkAvobz2wXb03V5LyGVsxGAATbOzJIfCCjLNa
-----END PRIVATE KEY-----
"""
    static let fingerprint = "96D95C5902445B9B16A810F24F1378F13DE64E36D6921EF374CA1EA806B7B223"

    private func handshake(pinned: String) throws -> Bool {
        // Named-curve P-256 key, like the agent's (agent/certs).
        let cert = try NIOSSLCertificate(bytes: Array(Self.certPEM.utf8), format: .pem)
        let key = try NIOSSLPrivateKey(bytes: Array(Self.keyPEM.utf8), format: .pem)
        var serverConfig = TLSConfiguration.makeServerConfiguration(
            certificateChain: [.certificate(cert)], privateKey: .privateKey(key))
        serverConfig.trustRoots = .certificates([])
        let serverCtx = try NIOSSLContext(configuration: serverConfig)
        let server = EmbeddedChannel()
        let client = EmbeddedChannel()
        try server.pipeline.syncOperations.addHandler(NIOSSLServerHandler(context: serverCtx))
        try client.pipeline.syncOperations.addHandler(RelayTransport.makePinnedTLSHandler(pinned: pinned))
        let done = HandshakeWatcher()
        try client.pipeline.syncOperations.addHandler(done)
        let addr = try SocketAddress(ipAddress: "127.0.0.1", port: 1)
        _ = server.connect(to: addr)
        _ = client.connect(to: addr)
        for _ in 0 ..< 20 {
            // NIOSSL completes the custom verification via an event-loop task,
            // which EmbeddedEventLoop only runs when asked (as RelayTransport does).
            client.embeddedEventLoop.run()
            server.embeddedEventLoop.run()
            var moved = false
            while let b = try client.readOutbound(as: ByteBuffer.self) {
                // The server erroring out means the client aborted (bad pin).
                do { try server.writeInbound(b) } catch { return false }
                moved = true
            }
            while let b = try server.readOutbound(as: ByteBuffer.self) {
                do { try client.writeInbound(b) } catch { return false }
                moved = true
            }
            if done.completed || done.failed || !moved { break }
        }
        return done.completed && !done.failed
    }

    func testPinnedFingerprintAccepted() throws {
        XCTAssertTrue(try handshake(pinned: Self.fingerprint))
    }

    func testWrongFingerprintRejected() throws {
        XCTAssertFalse(try handshake(pinned: String(repeating: "0", count: 64)))
    }

    func testFingerprintHelper() throws {
        let cert = try NIOSSLCertificate(bytes: Array(Self.certPEM.utf8), format: .pem)
        XCTAssertEqual(certificateFingerprint(Data(try cert.toDERBytes())), Self.fingerprint)
    }
}

private final class HandshakeWatcher: ChannelInboundHandler {
    typealias InboundIn = ByteBuffer
    var completed = false
    var failed = false
    func userInboundEventTriggered(context: ChannelHandlerContext, event: Any) {
        if case .handshakeCompleted = event as? TLSUserEvent { completed = true }
    }
    func errorCaught(context: ChannelHandlerContext, error: Error) { failed = true }
}
