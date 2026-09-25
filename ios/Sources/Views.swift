import SwiftUI

/// Screen 1: agents discovered on the LAN, plus remote hosts reached through
/// the relay.
struct RootView: View {
    @StateObject private var discovery = Discovery()
    @StateObject private var saved = SavedHosts()
    @State private var path: [DiscoveredMachine] = []
    @State private var showScanner = false
    @State private var showAddRemote = false
    /// Codes captured from a scanned QR, keyed by machine id, to auto-pair.
    @State private var pendingCodes: [String: String] = [:]
    /// Usernames from guest invite links, keyed by machine id, to prefill login.
    @State private var pendingUsers: [String: String] = [:]

    var body: some View {
        NavigationStack(path: $path) {
            List {
                Section("On this network") {
                    ForEach(discovery.machines) { machine in
                        NavigationLink(value: machine) {
                            Label(machine.name, systemImage: icon(for: machine.os))
                        }
                    }
                    if discovery.machines.isEmpty {
                        Label("Searching the network…", systemImage: "antenna.radiowaves.left.and.right")
                            .foregroundStyle(.secondary)
                    }
                }
                if !saved.hosts.isEmpty {
                    Section("Remote (via relay)") {
                        ForEach(saved.hosts) { host in
                            NavigationLink(value: host.machine) {
                                Label(host.name, systemImage: "globe")
                            }
                        }
                        .onDelete { idx in idx.map { saved.hosts[$0] }.forEach(saved.remove) }
                    }
                }
            }
            .navigationTitle("Terminals")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Menu {
                        Button {
                            showScanner = true
                        } label: {
                            Label("Scan QR Code", systemImage: "qrcode.viewfinder")
                        }
                        Button {
                            showAddRemote = true
                        } label: {
                            Label("Add Remote Host…", systemImage: "globe")
                        }
                    } label: {
                        Label("Add", systemImage: "plus")
                    }
                    .accessibilityLabel("Scan to Pair")
                }
            }
            .navigationDestination(for: DiscoveredMachine.self) { machine in
                MachineView(machine: machine, prefillCode: pendingCodes[machine.id] ?? "",
                            prefillUser: pendingUsers[machine.id])
            }
        }
        .sheet(isPresented: $showScanner) {
            ScannerSheet { scanned in
                showScanner = false
                handleScan(scanned)
            }
        }
        .sheet(isPresented: $showAddRemote) {
            AddRemoteHostSheet { host, fingerprint in
                saved.save(host, fingerprint: fingerprint)
                showAddRemote = false
            }
        }
        // Invite and pairing links opened from Messages/Mail etc.
        .onOpenURL { handleScan($0.absoluteString) }
        .onAppear { discovery.start() }
        .onDisappear { discovery.stop() }
    }

    /// Parse a scanned `termctl://pair` QR or `termctl://join` invite, pin its fingerprint out-of-band,
    /// remember its relay route (if any) and jump into the machine.
    private func handleScan(_ string: String) {
        guard let url = URL(string: string), let info = PairingInfo(url: url) else { return }
        // Out-of-band trust: pin the fingerprint delivered over the QR channel
        // before connecting, so the TLS verify block is strict from byte one.
        Keychain.saveString(info.fingerprint, account: "fp-\(info.machineID)")
        if let code = info.code, info.kind == .pair { pendingCodes[info.machineID] = code }
        if let user = info.username { pendingUsers[info.machineID] = user }
        if let rt = info.relayToken {
            Keychain.saveString(rt, account: relayTokenKey(info.machineID))
        }
        if let host = info.savedHost { saved.save(host, fingerprint: info.fingerprint) }
        if let machine = info.machine {
            path.append(machine)
        } else if let host = info.savedHost {
            path.append(host.machine)
        }
    }

    private func icon(for os: String?) -> String {
        switch os {
        case "darwin": return "laptopcomputer"
        case "linux": return "server.rack"
        default: return "desktopcomputer"
        }
    }
}

/// Manual entry of a relay host: route + pinned fingerprint.
struct AddRemoteHostSheet: View {
    let onSave: (SavedHost, String) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var relayURL = ""
    @State private var hostID = ""
    @State private var fingerprint = ""

    private var normalizedFP: String {
        fingerprint.uppercased().replacingOccurrences(of: ":", with: "")
            .replacingOccurrences(of: " ", with: "")
    }

    private var valid: Bool {
        relayURL.hasPrefix("wss://") && !hostID.isEmpty
            && normalizedFP.count == 64 && normalizedFP.allSatisfy(\.isHexDigit)
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Name", text: $name)
                } footer: {
                    Text("Shown in the list, e.g. \u{201C}Office Mac\u{201D}.")
                }
                Section("Relay") {
                    TextField("wss://…/$default", text: $relayURL)
                        .keyboardType(.URL)
                    TextField("Host ID", text: $hostID)
                }
                Section {
                    TextField("SHA-256 fingerprint", text: $fingerprint, axis: .vertical)
                        .font(.body.monospaced())
                } header: {
                    Text("Certificate fingerprint")
                } footer: {
                    Text("Shown in the host app. It lets this phone verify the host end to end, so the relay can't read or impersonate the connection.")
                }
            }
            .textInputAutocapitalization(.never)
            .autocorrectionDisabled()
            .navigationTitle("Remote Host")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save") {
                        let id = "relay-" + hostID.lowercased()
                        let label = name.isEmpty ? hostID : name
                        onSave(SavedHost(id: id, name: label,
                                         route: RelayRoute(url: relayURL, hostID: hostID.lowercased())),
                               normalizedFP)
                    }
                    .disabled(!valid)
                }
            }
        }
    }
}

/// Screen 2: per-machine — pairing or guest login, then the session list.
struct MachineView: View {
    enum AuthMode: String, CaseIterable {
        case pair = "Pair device"
        case guest = "Guest login"
    }

    let machine: DiscoveredMachine
    let prefillCode: String
    let prefillUser: String?
    @StateObject private var conn: AgentConnection
    @State private var code: String
    @State private var didAutoPair = false
    @State private var authMode: AuthMode
    @State private var username = ""
    @State private var password = ""

    init(machine: DiscoveredMachine, prefillCode: String = "", prefillUser: String? = nil) {
        self.machine = machine
        self.prefillCode = prefillCode
        self.prefillUser = prefillUser
        _username = State(initialValue: prefillUser ?? "")
        _conn = StateObject(wrappedValue: AgentConnection(machine: machine))
        _code = State(initialValue: prefillCode)
        // Relay hosts are usually reached by guests; LAN hosts by the owner.
        // An invite link (prefilled username) always means guest login.
        _authMode = State(initialValue:
            prefillUser != nil || (machine.endpoint == nil && prefillCode.isEmpty) ? .guest : .pair)
    }

    var body: some View {
        Group {
            switch conn.phase {
            case .connecting:
                ProgressView(conn.viaRelay ? "Connecting via relay…" : "Connecting…")
            case .needPairing:
                authForm
            case .ready:
                sessionList
            case let .failed(message):
                ContentUnavailableView(
                    "Connection error",
                    systemImage: "exclamationmark.triangle",
                    description: Text(message)
                )
            }
        }
        // When a scanned QR supplied the code, pair automatically on first
        // reaching needPairing rather than making the user retype it.
        .onChange(of: conn.phase) { _, newPhase in
            if case .needPairing = newPhase, !prefillCode.isEmpty, !didAutoPair {
                didAutoPair = true
                conn.pair(code: prefillCode)
            }
        }
        .navigationTitle(machine.name)
        .toolbar {
            if conn.phase == .ready {
                ToolbarItem(placement: .topBarTrailing) {
                    RoleBadge(isGuest: conn.isGuest, viaRelay: conn.viaRelay)
                }
            }
        }
        .navigationDestination(item: $conn.activeSessionID) { sessionID in
            TerminalScreen(connection: conn, sessionID: sessionID)
        }
        // Guests must accept the recording notice before any session.
        .fullScreenCover(isPresented: Binding(
            get: { conn.consentNotice != nil },
            set: { _ in }
        )) {
            RecordingNoticeView(
                host: machine.name,
                notice: conn.consentNotice ?? "",
                onAccept: { conn.acceptNotice() },
                onDecline: { conn.declineNotice() }
            )
            .interactiveDismissDisabled()
        }
        .alert("Session ended", isPresented: Binding(
            get: { conn.closedReason != nil },
            set: { if !$0 { conn.closedReason = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(conn.closedReason ?? "")
        }
        .alert("The host said", isPresented: Binding(
            get: { conn.lastError != nil },
            set: { if !$0 { conn.lastError = nil } }
        )) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(conn.lastError ?? "")
        }
        // connect() is idempotent; the connection is torn down in
        // AgentConnection.deinit when this view is popped — NOT on .onDisappear,
        // which also fires when we push the terminal screen on top and would
        // otherwise kill the very session we just opened.
        .onAppear { conn.connect() }
    }

    private var authForm: some View {
        VStack(spacing: 20) {
            Picker("Sign in", selection: $authMode) {
                ForEach(AuthMode.allCases, id: \.self) { Text($0.rawValue).tag($0) }
            }
            .pickerStyle(.segmented)

            switch authMode {
            case .pair:
                Image(systemName: "lock.shield")
                    .font(.system(size: 48))
                    .foregroundStyle(.tint)
                Text("Enter the pairing code shown by the host app on \(machine.name).")
                    .multilineTextAlignment(.center)
                TextField("000000", text: $code)
                    .keyboardType(.numberPad)
                    .multilineTextAlignment(.center)
                    .font(.largeTitle.monospaced())
                Button("Pair") { conn.pair(code: code) }
                    .buttonStyle(.borderedProminent)
                    .disabled(code.count != 6)
            case .guest:
                Image(systemName: "person.badge.key")
                    .font(.system(size: 48))
                    .foregroundStyle(.tint)
                Text("Log in with the guest account the administrator of \(machine.name) created for you.")
                    .multilineTextAlignment(.center)
                TextField("Username", text: $username)
                    .textContentType(.username)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .textFieldStyle(.roundedBorder)
                SecureField("Password", text: $password)
                    .textContentType(.password)
                    .textFieldStyle(.roundedBorder)
                Button("Log in") { conn.login(username: username, password: password) }
                    .buttonStyle(.borderedProminent)
                    .disabled(username.isEmpty || password.isEmpty)
            }
            if let error = conn.authError {
                Text(error)
                    .font(.footnote)
                    .foregroundStyle(.red)
                    .multilineTextAlignment(.center)
            }
        }
        .padding()
    }

    private var sessionList: some View {
        List {
            Section("Open sessions") {
                if conn.sessions.isEmpty {
                    Text("No sessions yet").foregroundStyle(.secondary)
                }
                ForEach(conn.sessions) { session in
                    Button {
                        conn.activeSessionID = session.id
                    } label: {
                        Label(conn.displayName(for: session.id),
                              systemImage: session.space == nil ? "terminal" : "shippingbox")
                    }
                }
            }
            if conn.isGuest {
                Section {
                    if conn.spaces.isEmpty {
                        Text("No spaces have been granted to you.").foregroundStyle(.secondary)
                    }
                    ForEach(conn.spaces) { space in
                        Button {
                            conn.createSession(in: space)
                        } label: {
                            Label("Open \(space.name)", systemImage: "plus.circle.fill")
                        }
                    }
                } header: {
                    Text("Your spaces")
                } footer: {
                    Text("Sessions in a space are recorded and all activity is logged.")
                }
            } else {
                Button {
                    conn.createSession()
                } label: {
                    Label("New Terminal", systemImage: "plus.circle.fill")
                }
            }
        }
        .refreshable { conn.listSessions() }
        .onAppear { conn.listSessions() }
    }
}

/// Small capsule showing how we're signed in to a host.
struct RoleBadge: View {
    let isGuest: Bool
    let viaRelay: Bool

    var body: some View {
        HStack(spacing: 4) {
            if viaRelay { Image(systemName: "globe") }
            Text(isGuest ? "Guest" : "Owner")
        }
        .font(.caption.weight(.semibold))
        .padding(.horizontal, 8).padding(.vertical, 3)
        .background(isGuest ? Color.orange.opacity(0.2) : Color.accentColor.opacity(0.15), in: Capsule())
        .accessibilityLabel(isGuest ? "Signed in as guest" : "Signed in as owner")
    }
}

/// Full-screen recording notice a guest must accept before any session.
struct RecordingNoticeView: View {
    let host: String
    let notice: String
    let onAccept: () -> Void
    let onDecline: () -> Void

    var body: some View {
        VStack(spacing: 24) {
            Spacer()
            Image(systemName: "record.circle")
                .font(.system(size: 56))
                .foregroundStyle(.red)
            Text("This host records your sessions")
                .font(.title2.bold())
                .multilineTextAlignment(.center)
            ScrollView {
                Text(notice)
                    .font(.body)
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxHeight: 260)
            Text("Host: \(host)")
                .font(.footnote)
                .foregroundStyle(.secondary)
            Spacer()
            Button(action: onAccept) {
                Text("I understand and accept").frame(maxWidth: .infinity)
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.large)
            Button("Decline and disconnect", role: .destructive, action: onDecline)
        }
        .padding(24)
    }
}
