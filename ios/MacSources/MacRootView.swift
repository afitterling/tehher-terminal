import SwiftUI

/// Main window: hosts in a sidebar, the selected host's sign-in and sessions
/// on the right.
struct MacRootView: View {
    @EnvironmentObject private var store: ConnectionStore
    @State private var showAddHost = false
    @State private var showInvite = false

    var body: some View {
        NavigationSplitView {
            HostSidebar(discovery: store.discovery, saved: store.saved)
                .navigationSplitViewColumnWidth(min: 200, ideal: 240)
        } detail: {
            if let item = store.selection, let machine = store.machine(for: item) {
                MachineDetailView(item: item, machine: machine,
                                  conn: store.connection(for: item, machine: machine))
                    .id(item)
            } else {
                EmptyDetail(onInvite: { showInvite = true }, onAdd: { showAddHost = true })
            }
        }
        .toolbar {
            ToolbarItemGroup {
                Button {
                    showInvite = true
                } label: {
                    Label("Open Invite Link", systemImage: "link.badge.plus")
                }
                .help("Paste a termctl://join or termctl://pair link")
                Button {
                    showAddHost = true
                } label: {
                    Label("Add Host", systemImage: "plus")
                }
                .help("Add a host by address or relay")
            }
        }
        .sheet(isPresented: $showAddHost) {
            AddHostSheet { showAddHost = false }
        }
        .sheet(isPresented: $showInvite) {
            InviteLinkSheet { showInvite = false }
        }
        .alert("Can't open link", isPresented: Binding(
            get: { store.linkError != nil },
            set: { if !$0 { store.linkError = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(store.linkError ?? "")
        }
        .onOpenURL { store.open(url: $0) }
    }
}

private struct HostSidebar: View {
    @EnvironmentObject private var store: ConnectionStore
    @ObservedObject var discovery: Discovery
    @ObservedObject var saved: SavedHosts

    var body: some View {
        List(selection: $store.selection) {
            Section("On this network") {
                ForEach(discovery.machines) { m in
                    Label(m.name, systemImage: icon(for: m.os)).tag(SidebarItem.lan(m.id))
                }
                if discovery.machines.isEmpty {
                    Label("Searching…", systemImage: "antenna.radiowaves.left.and.right")
                        .foregroundStyle(.secondary)
                }
            }
            if !store.manual.isEmpty {
                Section("Added by address") {
                    ForEach(store.manual) { h in
                        Label(h.name, systemImage: "desktopcomputer")
                            .tag(SidebarItem.manual(h.id))
                            .contextMenu {
                                Button("Remove", role: .destructive) { store.removeManual(h.id) }
                            }
                    }
                }
            }
            if !saved.hosts.isEmpty {
                Section("Remote (via relay)") {
                    ForEach(saved.hosts) { h in
                        Label(h.name, systemImage: "globe")
                            .tag(SidebarItem.remote(h.id))
                            .contextMenu {
                                Button("Remove", role: .destructive) { store.removeRemote(h) }
                            }
                    }
                }
            }
        }
        .listStyle(.sidebar)
    }

    private func icon(for os: String?) -> String {
        switch os {
        case "darwin": return "laptopcomputer"
        case "linux": return "server.rack"
        default: return "desktopcomputer"
        }
    }
}

private struct EmptyDetail: View {
    let onInvite: () -> Void
    let onAdd: () -> Void

    var body: some View {
        VStack(spacing: 14) {
            Image(systemName: "terminal")
                .font(.system(size: 44))
                .foregroundStyle(.secondary)
            Text("Choose a host")
                .font(.title2.bold())
            Text("Pick a host on the left, or open the invite link the host's administrator sent you.")
                .multilineTextAlignment(.center)
                .foregroundStyle(.secondary)
                .frame(maxWidth: 360)
            HStack {
                Button("Open Invite Link…", action: onInvite).buttonStyle(.borderedProminent)
                Button("Add Host…", action: onAdd)
            }
        }
        .padding(40)
    }
}

/// Paste a `termctl://join` (guest invite) or `termctl://pair` link.
struct InviteLinkSheet: View {
    @EnvironmentObject private var store: ConnectionStore
    let onDone: () -> Void
    @State private var text = ""

    private var url: URL? {
        URL(string: text.trimmingCharacters(in: .whitespacesAndNewlines))
    }

    private var parsed: PairingInfo? { url.flatMap(PairingInfo.init(url:)) }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Open Invite Link").font(.title3.bold())
            Text("Paste the link the host's administrator sent you. Your password is not part of the link; you'll enter it next.")
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            TextField("termctl://join?…", text: $text, axis: .vertical)
                .lineLimit(3...6)
                .font(.body.monospaced())
                .textFieldStyle(.roundedBorder)
            if let info = parsed {
                Label(summary(info), systemImage: "checkmark.seal")
                    .foregroundStyle(.green)
            } else if !text.isEmpty {
                Label("Not a valid termctl link", systemImage: "xmark.octagon")
                    .foregroundStyle(.red)
            }
            HStack {
                Spacer()
                Button("Cancel", role: .cancel, action: onDone).keyboardShortcut(.cancelAction)
                Button("Open") {
                    if let url { store.open(url: url) }
                    onDone()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(parsed == nil)
            }
        }
        .padding(20)
        .frame(width: 520)
        .onAppear {
            // Convenience: pick up a link already on the clipboard.
            if let s = NSPasteboard.general.string(forType: .string), s.hasPrefix("termctl://") {
                text = s
            }
        }
    }

    private func summary(_ info: PairingInfo) -> String {
        var parts = [info.kind == .join ? "Guest invite" : "Pairing link", "for \(info.name)"]
        if let user = info.username { parts.append("as \(user)") }
        if info.relay != nil { parts.append("(reachable via relay)") }
        return parts.joined(separator: " ")
    }
}

/// Add a host by LAN address, or through the relay.
struct AddHostSheet: View {
    enum Kind: String, CaseIterable { case lan = "Address", relay = "Relay" }

    @EnvironmentObject private var store: ConnectionStore
    let onDone: () -> Void
    @State private var kind: Kind = .lan
    @State private var name = ""
    @State private var host = ""
    @State private var port = "7681"
    @State private var relayURL = ""
    @State private var hostID = ""
    @State private var fingerprint = ""

    private var valid: Bool {
        switch kind {
        case .lan:
            return !host.isEmpty && Int(port) != nil && (fingerprint.isEmpty || isValidFingerprint(fingerprint))
        case .relay:
            return relayURL.hasPrefix("wss://") && !hostID.isEmpty && isValidFingerprint(fingerprint)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Add Host").font(.title3.bold())
            Picker("", selection: $kind) {
                ForEach(Kind.allCases, id: \.self) { Text($0.rawValue).tag($0) }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            Form {
                TextField("Name", text: $name, prompt: Text("e.g. Office Mac"))
                switch kind {
                case .lan:
                    TextField("Host", text: $host, prompt: Text("office-mac.local or 192.168.1.20"))
                    TextField("Port", text: $port)
                    TextField("Fingerprint", text: $fingerprint, prompt: Text("optional: SHA-256 from the host app"))
                        .font(.body.monospaced())
                case .relay:
                    TextField("Relay URL", text: $relayURL, prompt: Text("wss://…/$default"))
                    TextField("Host ID", text: $hostID)
                    TextField("Fingerprint", text: $fingerprint, prompt: Text("required: SHA-256 from the host app"))
                        .font(.body.monospaced())
                }
            }
            Text(kind == .relay
                 ? "The fingerprint lets this Mac verify the host end to end, so the relay can't read or impersonate the connection."
                 : "Without a fingerprint the host's certificate is trusted on first connect and pinned from then on.")
                .font(.footnote)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            HStack {
                Spacer()
                Button("Cancel", role: .cancel, action: onDone).keyboardShortcut(.cancelAction)
                Button("Add") { save(); onDone() }
                    .keyboardShortcut(.defaultAction)
                    .disabled(!valid)
            }
        }
        .padding(20)
        .frame(width: 500)
    }

    private func save() {
        switch kind {
        case .lan:
            let id = host.hasSuffix(".local") ? String(host.dropLast(6)) : host
            store.addManual(ManualHost(id: id, name: name.isEmpty ? host : name, host: host,
                                       port: Int(port) ?? 7681),
                            fingerprint: fingerprint.isEmpty ? nil : fingerprint)
            store.selection = .manual(id)
        case .relay:
            let hid = hostID.lowercased()
            let id = "relay-" + hid
            store.saved.save(SavedHost(id: id, name: name.isEmpty ? hid : name,
                                       route: RelayRoute(url: relayURL, hostID: hid)),
                             fingerprint: normalizeFingerprint(fingerprint))
            store.objectWillChange.send()
            store.selection = .remote(id)
        }
    }
}
