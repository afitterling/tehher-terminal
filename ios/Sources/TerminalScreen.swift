import SwiftUI
import SwiftTerm

/// Bridges SwiftTerm's UIKit `TerminalView` into SwiftUI: incoming PTY bytes
/// are fed to the emulator; keystrokes and resizes are sent back to the agent.
struct TerminalContainer: UIViewRepresentable {
    let connection: AgentConnection
    let sessionID: String

    func makeCoordinator() -> Coordinator {
        Coordinator(connection: connection, sessionID: sessionID)
    }

    func makeUIView(context: Context) -> TerminalView {
        let tv = TerminalView(frame: .zero)
        tv.terminalDelegate = context.coordinator
        // Route this session's PTY output into the emulator.
        connection.onData = { [weak tv] id, bytes in
            guard id == sessionID, let tv else { return }
            tv.feed(byteArray: ArraySlice(bytes))
        }
        // Raise the soft keyboard: the terminal is the active input surface, so
        // it must become first responder once it's in the window hierarchy.
        DispatchQueue.main.async { _ = tv.becomeFirstResponder() }
        return tv
    }

    func updateUIView(_ uiView: TerminalView, context: Context) {
        if !uiView.isFirstResponder {
            _ = uiView.becomeFirstResponder()
        }
    }

    final class Coordinator: NSObject, TerminalViewDelegate {
        let connection: AgentConnection
        let sessionID: String

        init(connection: AgentConnection, sessionID: String) {
            self.connection = connection
            self.sessionID = sessionID
        }

        // SwiftTerm invokes these delegate callbacks on the main thread, so we
        // can safely assume MainActor isolation to reach the connection.
        func send(source: TerminalView, data: ArraySlice<UInt8>) {
            MainActor.assumeIsolated {
                connection.sendInput(id: sessionID, bytes: data)
            }
        }

        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
            MainActor.assumeIsolated {
                connection.resize(id: sessionID, cols: newCols, rows: newRows)
            }
        }

        // Remaining delegate methods are unused but required by the protocol.
        func scrolled(source: TerminalView, position: Double) {}
        func setTerminalTitle(source: TerminalView, title: String) {}
        func clipboardCopy(source: TerminalView, content: Data) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func requestOpenLink(source: TerminalView, link: String, params: [String: String]) {}
        func bell(source: TerminalView) {}
        func iTermContent(source: TerminalView, content: ArraySlice<UInt8>) {}
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    }
}

struct TerminalScreen: View {
    let connection: AgentConnection
    let sessionID: String

    var body: some View {
        TerminalContainer(connection: connection, sessionID: sessionID)
            .ignoresSafeArea(.container, edges: .bottom)
            .navigationTitle("Terminal \(sessionID)")
            .navigationBarTitleDisplayMode(.inline)
    }
}
