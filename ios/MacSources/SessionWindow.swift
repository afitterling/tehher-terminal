import AppKit
import SwiftTerm
import SwiftUI

/// A terminal session window. Closing it closes the session on the host.
struct SessionWindow: View {
    let ref: SessionRef?
    @EnvironmentObject private var store: ConnectionStore

    var body: some View {
        if let ref, let conn = store.existingConnection(for: ref.item) {
            SessionView(conn: conn, sessionID: ref.sessionID,
                        hostName: store.machine(for: ref.item)?.name ?? conn.machine.name)
        } else {
            VStack(spacing: 8) {
                Image(systemName: "terminal").font(.system(size: 32)).foregroundStyle(.secondary)
                Text("This session is no longer available.").foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }
}

private struct SessionView: View {
    @ObservedObject var conn: AgentConnection
    let sessionID: String
    let hostName: String
    @AppStorage("terminalFontSize") private var fontSize = 13.0

    private var endedReason: String? { conn.endedSessions[sessionID] }

    var body: some View {
        MacTerminalView(connection: conn, sessionID: sessionID, fontSize: fontSize,
                        enabled: endedReason == nil)
            .overlay(alignment: .bottom) {
                if let reason = endedReason {
                    Text(reason.isEmpty || reason == "closed by client"
                         ? "Session ended" : "Session ended: \(reason)")
                        .font(.callout.weight(.semibold))
                        .padding(.horizontal, 12).padding(.vertical, 6)
                        .background(.regularMaterial, in: Capsule())
                        .padding(12)
                }
            }
            .navigationTitle("\(conn.displayName(for: sessionID)) — \(hostName)")
            .toolbar {
                ToolbarItemGroup {
                    if conn.isGuest {
                        // Guest sessions are always recorded by the host; say so, always.
                        Text("● Recorded")
                            .font(.caption.weight(.bold))
                            .padding(.horizontal, 8).padding(.vertical, 3)
                            .background(Color.red.opacity(0.85), in: Capsule())
                            .foregroundStyle(.white)
                            .help("This session is recorded by the host")
                    }
                    MacRoleBadge(isGuest: conn.isGuest, viaRelay: conn.viaRelay)
                }
            }
            .onDisappear {
                conn.detach(session: sessionID)
                if endedReason == nil { conn.close(id: sessionID) }
            }
    }
}

/// SwiftTerm's macOS `TerminalView` fed from the connection: PTY bytes in,
/// keystrokes and size changes out. No local process is involved.
struct MacTerminalView: NSViewRepresentable {
    let connection: AgentConnection
    let sessionID: String
    let fontSize: Double
    let enabled: Bool

    func makeCoordinator() -> Coordinator {
        Coordinator(connection: connection, sessionID: sessionID)
    }

    func makeNSView(context: Context) -> TerminalView {
        let tv = TerminalView(frame: NSRect(x: 0, y: 0, width: 860, height: 520))
        tv.terminalDelegate = context.coordinator
        tv.font = NSFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
        context.coordinator.view = tv
        connection.attach(session: sessionID) { [weak tv] bytes in
            tv?.feed(byteArray: bytes[...])
        }
        DispatchQueue.main.async {
            tv.window?.makeFirstResponder(tv)
            context.coordinator.syncSize()
        }
        return tv
    }

    func updateNSView(_ tv: TerminalView, context: Context) {
        if abs(tv.font.pointSize - fontSize) > 0.1 {
            tv.font = NSFont.monospacedSystemFont(ofSize: fontSize, weight: .regular)
        }
        context.coordinator.enabled = enabled
        context.coordinator.syncSize()
    }

    static func dismantleNSView(_ tv: TerminalView, coordinator: Coordinator) {
        MainActor.assumeIsolated {
            coordinator.connection.detach(session: coordinator.sessionID)
        }
    }

    final class Coordinator: NSObject, TerminalViewDelegate {
        let connection: AgentConnection
        let sessionID: String
        weak var view: TerminalView?
        var enabled = true
        private var lastCols = 0
        private var lastRows = 0

        init(connection: AgentConnection, sessionID: String) {
            self.connection = connection
            self.sessionID = sessionID
        }

        /// Sends the grid size when it changed (delegate + update safety net).
        func syncSize() {
            guard enabled, let tv = view else { return }
            let t = tv.getTerminal()
            sizeChanged(source: tv, newCols: t.cols, newRows: t.rows)
        }

        // SwiftTerm calls these on the main thread.
        func send(source: TerminalView, data: ArraySlice<UInt8>) {
            guard enabled else { return }
            MainActor.assumeIsolated { connection.sendInput(id: sessionID, bytes: data) }
        }

        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
            guard enabled, newCols > 0, newRows > 0, newCols != lastCols || newRows != lastRows else { return }
            lastCols = newCols
            lastRows = newRows
            MainActor.assumeIsolated { connection.resize(id: sessionID, cols: newCols, rows: newRows) }
        }

        /// OSC 52: the remote program asked to put text on the clipboard.
        func clipboardCopy(source: TerminalView, content: Data) {
            guard let s = String(data: content, encoding: .utf8) else { return }
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(s, forType: .string)
        }

        /// ⌘-click on a link: open web links only.
        func requestOpenLink(source: TerminalView, link: String, params: [String: String]) {
            guard let url = URL(string: link), ["http", "https"].contains(url.scheme?.lowercased() ?? "") else { return }
            NSWorkspace.shared.open(url)
        }

        func bell(source: TerminalView) { NSSound.beep() }
        func scrolled(source: TerminalView, position: Double) {}
        func setTerminalTitle(source: TerminalView, title: String) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func iTermContent(source: TerminalView, content: ArraySlice<UInt8>) {}
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    }
}
