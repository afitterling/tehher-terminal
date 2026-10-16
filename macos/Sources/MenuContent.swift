import SwiftUI
import AppKit

/// The popover shown from the menu-bar item: agent state, the pairing QR/code
/// (only while a pairing window is open), relay state, fingerprint, and
/// start/stop/quit plus the admin windows.
struct MenuContent: View {
    @ObservedObject var agent: AgentController
    @EnvironmentObject var model: AppModel
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                Image(systemName: "terminal.fill")
                Text("Termctl Host").font(.headline)
                Spacer()
                Circle().fill(dotColor).frame(width: 8, height: 8)
            }

            Divider()
            content
            Divider()

            VStack(alignment: .leading, spacing: 6) {
                Button("Open Spaces & Audit…") {
                    NSApp.activate(ignoringOtherApps: true)
                    openWindow(id: AdminWindow.id)
                }
                Button("Settings…") {
                    NSApp.activate(ignoringOtherApps: true)
                    NSApp.sendAction(Selector(("showSettingsWindow:")), to: nil, from: nil)
                }
            }
            .buttonStyle(.link)

            Divider()

            HStack {
                switch agent.state {
                case .running, .starting:
                    Button("Stop Agent") { agent.stop() }
                default:
                    Button("Start Agent") { agent.start() }
                }
                Spacer()
                Button("Quit") { NSApplication.shared.terminate(nil) }
            }
        }
        .padding(16)
        .frame(width: 300)
        .task {
            if case .stopped = agent.state { agent.start() }
        }
    }

    @ViewBuilder private var content: some View {
        switch agent.state {
        case .stopped:
            Text("Agent stopped.").foregroundStyle(.secondary)
        case .starting:
            HStack(spacing: 8) {
                ProgressView().controlSize(.small)
                Text("Starting…").foregroundStyle(.secondary)
            }
        case .failed(let msg):
            Label(msg, systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.red)
                .fixedSize(horizontal: false, vertical: true)
        case .running(let status):
            runningView(status)
        }
    }

    @ViewBuilder private func runningView(_ s: AgentController.Status) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            if let st = model.status, !st.pairingCode.isEmpty {
                pairingView(st)
            } else {
                HStack {
                    Text("Pairing closed").foregroundStyle(.secondary)
                    Spacer()
                    Button("New pairing code") { Task { await model.openPairing() } }
                        .disabled(!model.reachable)
                }
            }

            LabeledContent("Host", value: "\(model.status?.host ?? s.host):\(model.status?.port ?? s.port)")
            relayRow

            VStack(alignment: .leading, spacing: 2) {
                Text("Certificate fingerprint").font(.caption).foregroundStyle(.secondary)
                Text(s.fingerprint)
                    .font(.system(.caption2, design: .monospaced))
                    .textSelection(.enabled)
                    .lineLimit(2)
            }
            if !model.reachable {
                Label("Admin API not reachable", systemImage: "bolt.horizontal.circle")
                    .font(.caption).foregroundStyle(.orange)
            }
        }
    }

    @ViewBuilder private func pairingView(_ st: AgentStatus) -> some View {
        Text("Scan with the Termctl app to pair")
            .font(.subheadline).foregroundStyle(.secondary)

        if let qr = QRCode.image(from: pairingPayload(st)) {
            Image(nsImage: qr)
                .interpolation(.none)
                .resizable()
                .frame(width: 168, height: 168)
                .frame(maxWidth: .infinity)
                .background(Color.white)
                .clipShape(RoundedRectangle(cornerRadius: 8))
        }

        LabeledContent("Pairing code") {
            Text(st.pairingCode).font(.system(.body, design: .monospaced)).bold()
        }
        if let exp = st.pairingExpires {
            TimelineView(.periodic(from: .now, by: 1)) { ctx in
                let left = max(0, exp.timeIntervalSince(ctx.date))
                Text("Expires in \(Fmt.duration(left)) · one device per code")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
    }

    @ViewBuilder private var relayRow: some View {
        if let relay = model.status?.relay, relay.enabled {
            LabeledContent("Remote") {
                HStack(spacing: 4) {
                    Circle().fill(relay.connected ? Color.green : Color.orange).frame(width: 7, height: 7)
                    Text(relay.connected ? "online" : "connecting…")
                }
            }
            .help(relay.lastError ?? relay.relayURL)
        } else {
            LabeledContent("Remote", value: "off")
        }
    }

    /// Out-of-band pairing payload. The phone scans this to pin the *exact*
    /// fingerprint and prefill the code — verifying the cert out-of-band closes
    /// the trust-on-first-use window. See docs/security/transport-encryption.md.
    /// With remote access on, it also carries the relay URL and host id.
    private func pairingPayload(_ st: AgentStatus) -> String {
        var c = URLComponents()
        c.scheme = "termctl"
        c.host = "pair"
        c.queryItems = [
            .init(name: "host", value: st.host),
            .init(name: "port", value: String(st.port)),
            .init(name: "fp", value: st.fingerprint),
            .init(name: "code", value: st.pairingCode),
        ]
        if let relay = st.relay, relay.enabled {
            c.queryItems? += [
                .init(name: "relay", value: relay.relayURL),
                .init(name: "hid", value: relay.hostId),
            ]
        }
        return c.url?.absoluteString ?? ""
    }

    private var dotColor: Color {
        switch agent.state {
        case .running: return .green
        case .starting: return .yellow
        case .failed: return .red
        case .stopped: return .gray
        }
    }
}
