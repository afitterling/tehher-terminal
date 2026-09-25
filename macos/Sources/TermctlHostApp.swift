import SwiftUI

/// Menu-bar host app. Owns the agent subprocess and renders the pairing UI in a
/// popover hung off the status item (LSUIElement: no Dock icon). The admin
/// windows — Settings and "Spaces & Audit" — talk to the agent over its local
/// admin socket.
@main
struct TermctlHostApp: App {
    @StateObject private var model = AppModel()

    var body: some Scene {
        MenuBarExtra("Termctl Host", systemImage: "terminal") {
            MenuContent(agent: model.agent)
                .environmentObject(model)
        }
        .menuBarExtraStyle(.window) // a real view, so we can show a QR code

        Window("Spaces & Audit", id: AdminWindow.id) {
            AdminWindow()
                .environmentObject(model)
                .frame(minWidth: 900, minHeight: 560)
        }

        Settings {
            SettingsView()
                .environmentObject(model)
        }
    }
}
