import SwiftUI

/// macOS client: connect to termctl hosts from another Mac (specs/13).
/// One main window lists hosts; every terminal session gets its own window.
@main
struct TermctlMacApp: App {
    @StateObject private var store = ConnectionStore()
    @AppStorage("terminalFontSize") private var fontSize = 13.0

    var body: some Scene {
        Window("Termctl", id: "main") {
            MacRootView()
                .environmentObject(store)
                .frame(minWidth: 680, minHeight: 420)
        }
        .commands {
            CommandGroup(replacing: .newItem) {}
            CommandMenu("Terminal") {
                Button("Bigger Text") { fontSize = min(fontSize + 1, 32) }
                    .keyboardShortcut("+", modifiers: .command)
                Button("Smaller Text") { fontSize = max(fontSize - 1, 8) }
                    .keyboardShortcut("-", modifiers: .command)
                Button("Actual Size") { fontSize = 13 }
                    .keyboardShortcut("0", modifiers: .command)
            }
        }

        WindowGroup("Terminal", for: SessionRef.self) { $ref in
            SessionWindow(ref: ref)
                .environmentObject(store)
                .frame(minWidth: 480, minHeight: 280)
        }
        .defaultSize(width: 860, height: 540)
    }
}
