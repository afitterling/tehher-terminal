import Network
import XCTest
@testable import Termctl

/// End-to-end test of the macOS client's connection code against a running
/// termctl-agent (the same AgentConnection the windows use): guest login,
/// recording notice, a session inside the guest's space, a command, close.
///
/// Skipped unless TERMCTL_LIVE_AGENT is set, e.g.
///   TEST_RUNNER_TERMCTL_LIVE_AGENT=127.0.0.1:7697 \
///   TEST_RUNNER_TERMCTL_LIVE_FP=<fingerprint> TEST_RUNNER_TERMCTL_LIVE_USER=maria \
///   TEST_RUNNER_TERMCTL_LIVE_PASS=… TEST_RUNNER_TERMCTL_LIVE_SPACE=mclab \
///   xcodebuild test -scheme TermctlMac …
@MainActor
final class LiveAgentTests: XCTestCase {
    func testGuestSessionInSpace() async throws {
        let env = ProcessInfo.processInfo.environment
        guard let addr = env["TERMCTL_LIVE_AGENT"], let fp = env["TERMCTL_LIVE_FP"],
              let user = env["TERMCTL_LIVE_USER"], let pass = env["TERMCTL_LIVE_PASS"],
              let space = env["TERMCTL_LIVE_SPACE"]
        else { throw XCTSkip("TERMCTL_LIVE_* not set") }
        let parts = addr.split(separator: ":")
        let id = "livetest-\(UUID().uuidString.prefix(8))"
        Keychain.saveString(fp, account: "fp-\(id)")
        defer {
            for k in ["fp-", "token-", "gtoken-", "rtoken-"] { Keychain.delete(k + id) }
        }
        let machine = DiscoveredMachine(
            id: id, name: "live",
            endpoint: .hostPort(host: NWEndpoint.Host(String(parts[0])),
                                port: NWEndpoint.Port(String(parts[1]))!),
            fingerprint: fp, os: nil)
        let conn = AgentConnection(machine: machine)
        conn.connect()
        try await waitFor("sign-in form (phase: \(conn.phase))") { conn.phase == .needPairing }

        conn.login(username: user, password: "wrong-password")
        try await waitFor("wrong password rejected") { conn.authError != nil }

        conn.login(username: user, password: pass)
        try await waitFor("logged in") { conn.phase == .ready }
        XCTAssertEqual(conn.role, "guest")
        XCTAssertTrue(conn.spaces.contains { $0.id == space }, "space \(space) granted")
        // The notice appears until the guest has accepted this notice version once.
        if conn.consentNotice != nil {
            conn.acceptNotice()
            try await waitFor("notice accepted") { conn.consentNotice == nil }
        }

        guard let sp = conn.spaces.first(where: { $0.id == space }) else { return XCTFail("no space") }
        conn.createSession(in: sp, cols: 100, rows: 30)
        try await waitFor("session started", timeout: 90) { conn.activeSessionID != nil }
        let sid = conn.activeSessionID!

        var output = ""
        conn.attach(session: sid) { bytes in output += String(decoding: bytes, as: UTF8.self) }
        try await Task.sleep(nanoseconds: 1_500_000_000)
        conn.sendInput(id: sid, bytes: ArraySlice(Array("echo mac-client-$((6*7)); whoami\n".utf8)))
        try await waitFor("command output") { output.contains("mac-client-42") }
        XCTAssertTrue(output.contains("space"), "runs as the sandbox user: \(output)")

        conn.close(id: sid)
        try await waitFor("session closed") { conn.endedSessions[sid] != nil }
        conn.disconnect()
    }

    private func waitFor(_ what: @autoclosure () -> String, timeout: TimeInterval = 20,
                         _ cond: @escaping () -> Bool) async throws {
        let deadline = Date().addingTimeInterval(timeout)
        while !cond() {
            if Date() > deadline { XCTFail("timed out waiting for \(what())"); throw CancellationError() }
            try await Task.sleep(nanoseconds: 100_000_000)
        }
    }
}
