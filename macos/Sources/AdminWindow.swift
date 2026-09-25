import SwiftUI

/// "Spaces & Audit" window: sidebar navigation over the admin API.
struct AdminWindow: View {
    static let id = "admin"

    enum Section: String, CaseIterable, Identifiable {
        case spaces = "Spaces"
        case users = "Users"
        case devices = "Devices"
        case live = "Live Sessions"
        case audit = "Audit Log"
        var id: String { rawValue }
        var icon: String {
            switch self {
            case .spaces: return "shippingbox"
            case .users: return "person.2"
            case .devices: return "iphone"
            case .live: return "dot.radiowaves.left.and.right"
            case .audit: return "list.bullet.rectangle"
            }
        }
    }

    @EnvironmentObject var model: AppModel
    @State private var section: Section? = .spaces

    var body: some View {
        NavigationSplitView {
            List(Section.allCases, selection: $section) { s in
                Label(s.rawValue, systemImage: s.icon).tag(s)
            }
            .navigationSplitViewColumnWidth(min: 170, ideal: 190)
        } detail: {
            VStack(spacing: 0) {
                if !model.reachable {
                    Label("The agent's admin API isn't reachable. Start the agent from the menu bar.",
                          systemImage: "bolt.horizontal.circle")
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(8)
                        .background(Color.orange.opacity(0.15))
                }
                ErrorBanner().padding(.horizontal, 12).padding(.top, 8)
                switch section ?? .spaces {
                case .spaces: SpacesView()
                case .users: UsersView()
                case .devices: DevicesView()
                case .live: LiveSessionsView()
                case .audit: AuditView()
                }
            }
            .navigationTitle(section?.rawValue ?? "")
        }
    }
}

// MARK: - Devices

struct DevicesView: View {
    @EnvironmentObject var model: AppModel
    @State private var devices: [DeviceToken] = []
    @State private var selection: DeviceToken.ID?
    @State private var confirmRevoke: DeviceToken?

    var body: some View {
        VStack(alignment: .leading) {
            Table(devices, selection: $selection) {
                TableColumn("Device") { d in Text(d.label) }
                TableColumn("Role") { d in Text(d.role == "guest" ? "guest (\(d.user ?? ""))" : d.role) }
                    .width(min: 80, ideal: 120)
                TableColumn("Created") { d in Text(Fmt.date(d.created)) }
                TableColumn("Last used") { d in Text(Fmt.date(d.lastUsed)) }
                TableColumn("Last IP") { d in Text(d.lastIP ?? "—").font(.system(.body, design: .monospaced)) }
                TableColumn("Expires") { d in Text(d.expires.map(Fmt.date) ?? "never") }
            }
            HStack {
                Button("Refresh") { Task { await load() } }
                Spacer()
                Button("Revoke…", role: .destructive) {
                    confirmRevoke = devices.first { $0.id == selection }
                }
                .disabled(selection == nil)
            }
            .padding(12)
        }
        .task { await load() }
        .confirmationDialog("Revoke \(confirmRevoke?.label ?? "")?", isPresented: Binding(
            get: { confirmRevoke != nil }, set: { if !$0 { confirmRevoke = nil } })) {
            Button("Revoke", role: .destructive) {
                if let d = confirmRevoke {
                    Task {
                        await model.run("Revoke") { try await model.client.revokeDevice(d.id) }
                        await load()
                    }
                }
            }
        } message: {
            Text("The device loses access immediately and its open sessions end. An owner device must pair again.")
        }
    }

    private func load() async {
        await model.run("Load devices") { devices = try await model.client.devices() }
    }
}

// MARK: - Live sessions

struct LiveSessionsView: View {
    @EnvironmentObject var model: AppModel
    @State private var sessions: [LiveSession] = []
    @State private var selection: LiveSession.ID?
    @State private var watching: LiveSession?

    var body: some View {
        VStack(alignment: .leading) {
            Table(sessions, selection: $selection) {
                TableColumn("Session") { s in Text(s.id).font(.system(.body, design: .monospaced)) }
                    .width(min: 50, ideal: 60)
                TableColumn("Who") { s in Text(s.meta.actor) }
                TableColumn("Role") { s in Text(s.meta.role) }.width(min: 50, ideal: 60)
                TableColumn("Space") { s in Text(s.meta.space ?? "host shell") }
                TableColumn("From") { s in Text(s.meta.ip ?? "—").font(.system(.body, design: .monospaced)) }
                TableColumn("Started") { s in Text(Fmt.date(s.meta.started)) }
                TableColumn("Idle") { s in Text(Fmt.duration(s.idle)) }.width(min: 50, ideal: 60)
                TableColumn("Recorded") { s in
                    Image(systemName: s.meta.recording != nil ? "record.circle" : "minus")
                        .foregroundStyle(s.meta.recording != nil ? .red : .secondary)
                }
                .width(min: 55, ideal: 65)
            }
            .contextMenu(forSelectionType: LiveSession.ID.self) { _ in } primaryAction: { ids in
                if let id = ids.first { watching = sessions.first { $0.id == id } }
            }
            HStack {
                Text("\(sessions.count) live · refreshes every 3 s").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button { watching = sessions.first { $0.id == selection } } label: {
                    Label("Watch Commands", systemImage: "eye")
                }
                .disabled(selection == nil)
                Button("Terminate", role: .destructive) {
                    if let id = selection {
                        Task {
                            await model.run("Terminate session") { try await model.client.killSession(id) }
                            await load()
                        }
                    }
                }
                .disabled(selection == nil)
            }
            .padding(12)
        }
        .task {
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(nanoseconds: 3_000_000_000)
            }
        }
        .sheet(item: $watching) { s in
            WatchCommandsView(session: s).environmentObject(model)
        }
    }

    private func load() async {
        if let s = try? await model.client.sessions() { sessions = s }
    }
}
