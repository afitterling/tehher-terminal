import SwiftUI

/// One host: pairing or guest login, the recording notice, and its sessions.
/// New sessions open in their own window.
struct MachineDetailView: View {
    enum AuthMode: String, CaseIterable {
        case pair = "Pair device"
        case guest = "Guest login"
    }

    let item: SidebarItem
    let machine: DiscoveredMachine
    @ObservedObject var conn: AgentConnection
    @EnvironmentObject private var store: ConnectionStore
    @Environment(\.openWindow) private var openWindow

    @State private var authMode: AuthMode = .pair
    @State private var code = ""
    @State private var username = ""
    @State private var password = ""
    @State private var didAutoPair = false
    @State private var showNewSession = false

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
                failure(message)
            }
        }
        .navigationTitle(machine.name)
        .toolbar {
            if conn.phase == .ready {
                ToolbarItem {
                    MacRoleBadge(isGuest: conn.isGuest, viaRelay: conn.viaRelay)
                }
            }
        }
        .onAppear(perform: setUp)
        .onChange(of: conn.phase) { phase in
            // A pairing link carried the code: pair without retyping it.
            if phase == .needPairing, !code.isEmpty, authMode == .pair, !didAutoPair {
                didAutoPair = true
                conn.pair(code: code)
            }
        }
        // Every new session gets its own terminal window.
        .onChange(of: conn.activeSessionID) { id in
            guard let id else { return }
            openWindow(value: SessionRef(item: item, sessionID: id))
            conn.activeSessionID = nil
        }
        // Guests must accept the recording notice before any session.
        .sheet(isPresented: Binding(get: { conn.consentNotice != nil }, set: { _ in })) {
            MacRecordingNotice(host: machine.name, notice: conn.consentNotice ?? "",
                               onAccept: { conn.acceptNotice() },
                               onDecline: { conn.declineNotice() })
                .interactiveDismissDisabled()
        }
        .sheet(isPresented: $showNewSession) {
            NewSessionSheet { space, cwd in
                showNewSession = false
                conn.createSession(space: space, cwd: cwd, cols: 100, rows: 30)
            } onCancel: {
                showNewSession = false
            }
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
    }

    private func setUp() {
        let key = machine.keyID
        if let user = store.pendingUsers.removeValue(forKey: key) {
            username = user
            authMode = .guest
        } else if let pending = store.pendingCodes.removeValue(forKey: key) {
            code = pending
            authMode = .pair
        } else if machine.endpoint == nil {
            authMode = .guest // relay hosts are usually reached by guests
        }
        conn.connect()
    }

    // MARK: - Sign in

    private var authForm: some View {
        VStack(spacing: 16) {
            Picker("", selection: $authMode) {
                ForEach(AuthMode.allCases, id: \.self) { Text($0.rawValue).tag($0) }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .frame(width: 280)

            switch authMode {
            case .pair:
                Image(systemName: "lock.shield").font(.system(size: 40)).foregroundStyle(.tint)
                Text("Enter the pairing code shown by the host app on \(machine.name).")
                    .multilineTextAlignment(.center)
                TextField("000000", text: $code)
                    .font(.system(size: 28, design: .monospaced))
                    .multilineTextAlignment(.center)
                    .frame(width: 200)
                    .onSubmit { if code.count == 6 { conn.pair(code: code) } }
                Button("Pair") { conn.pair(code: code) }
                    .buttonStyle(.borderedProminent)
                    .keyboardShortcut(.defaultAction)
                    .disabled(code.count != 6)
            case .guest:
                Image(systemName: "person.badge.key").font(.system(size: 40)).foregroundStyle(.tint)
                Text("Log in with the guest account the administrator of \(machine.name) created for you.")
                    .multilineTextAlignment(.center)
                    .frame(maxWidth: 360)
                TextField("Username", text: $username)
                    .textContentType(.username)
                    .textFieldStyle(.roundedBorder)
                    .frame(width: 260)
                SecureField("Password", text: $password)
                    .textContentType(.password)
                    .textFieldStyle(.roundedBorder)
                    .frame(width: 260)
                    .onSubmit(login)
                Button("Log In", action: login)
                    .buttonStyle(.borderedProminent)
                    .keyboardShortcut(.defaultAction)
                    .disabled(username.isEmpty || password.isEmpty)
            }
            if let error = conn.authError {
                Text(error).font(.footnote).foregroundStyle(.red).multilineTextAlignment(.center)
            }
        }
        .padding(30)
    }

    private func login() {
        guard !username.isEmpty, !password.isEmpty else { return }
        conn.login(username: username, password: password)
        password = ""
    }

    // MARK: - Sessions

    private var sessionList: some View {
        List {
            Section("Open sessions") {
                if conn.sessions.isEmpty {
                    Text("No sessions yet").foregroundStyle(.secondary)
                }
                ForEach(conn.sessions) { s in
                    HStack {
                        Label(conn.displayName(for: s.id),
                              systemImage: s.space == nil ? "terminal" : "shippingbox")
                        Spacer()
                        Button("Show") { openWindow(value: SessionRef(item: item, sessionID: s.id)) }
                        Button("Close") { conn.close(id: s.id) }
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
                            conn.createSession(in: space, cols: 100, rows: 30)
                        } label: {
                            Label("Open \(space.name)", systemImage: "plus.circle.fill")
                        }
                        .buttonStyle(.borderless)
                    }
                } header: {
                    Text("Your spaces")
                } footer: {
                    Text("Sessions in a space are recorded, and your logins and sessions are logged.")
                }
            } else {
                Button {
                    conn.createSession(cols: 100, rows: 30)
                } label: {
                    Label("New Terminal", systemImage: "plus.circle.fill")
                }
                .buttonStyle(.borderless)
                .keyboardShortcut("t", modifiers: .command)
                Button {
                    showNewSession = true
                } label: {
                    Label("New Sandboxed Terminal or Folder…", systemImage: "shippingbox")
                }
                .buttonStyle(.borderless)
                .keyboardShortcut("t", modifiers: [.command, .shift])
            }
            Section {
                Button("Disconnect", role: .destructive) { store.disconnect(item) }
                    .buttonStyle(.borderless)
            } footer: {
                Text("Disconnecting ends all open sessions on this host.")
            }
        }
        .onAppear { conn.listSessions() }
    }

    private func failure(_ message: String) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle").font(.system(size: 36)).foregroundStyle(.orange)
            Text("Connection error").font(.title3.bold())
            Text(message).multilineTextAlignment(.center).foregroundStyle(.secondary).frame(maxWidth: 420)
            Button("Try Again") {
                store.disconnect(item)
                store.selection = nil
                DispatchQueue.main.async { store.selection = item }
            }
        }
        .padding(30)
    }
}

/// Capsule showing how we're signed in to a host.
struct MacRoleBadge: View {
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
        .help(isGuest ? "Signed in as a guest" : "Signed in as the owner")
    }
}

/// The recording notice a guest must accept before any session.
struct MacRecordingNotice: View {
    let host: String
    let notice: String
    let onAccept: () -> Void
    let onDecline: () -> Void

    var body: some View {
        VStack(spacing: 16) {
            Image(systemName: "record.circle").font(.system(size: 44)).foregroundStyle(.red)
            Text("This host records your sessions").font(.title2.bold())
            ScrollView {
                Text(notice).frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(height: 140)
            Text("Host: \(host)").font(.footnote).foregroundStyle(.secondary)
            HStack {
                Button("Decline and Disconnect", role: .destructive, action: onDecline)
                Spacer()
                Button("I Understand and Accept", action: onAccept)
                    .buttonStyle(.borderedProminent)
                    .keyboardShortcut(.defaultAction)
            }
        }
        .padding(24)
        .frame(width: 460)
    }
}

/// Owner options for a new session: run it inside a space (Podman sandbox on
/// the host) and/or start in a folder the host allows.
struct NewSessionSheet: View {
    let onOpen: (String?, String?) -> Void
    let onCancel: () -> Void
    @State private var space = ""
    @State private var cwd = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("New Terminal").font(.title3.bold())
            Form {
                TextField("Space", text: $space, prompt: Text("optional: space id, e.g. lab"))
                TextField("Start folder", text: $cwd, prompt: Text("optional: /Users/…/project"))
                    .disabled(!space.isEmpty)
            }
            Text(space.isEmpty
                 ? "Leave both empty for a normal shell. A start folder must be one the host allows."
                 : "The shell runs inside the space's sandbox on the host and is recorded.")
                .font(.footnote)
                .foregroundStyle(.secondary)
                .fixedSize(horizontal: false, vertical: true)
            HStack {
                Spacer()
                Button("Cancel", role: .cancel, action: onCancel).keyboardShortcut(.cancelAction)
                Button("Open") { onOpen(space, space.isEmpty ? cwd : nil) }
                    .keyboardShortcut(.defaultAction)
            }
        }
        .padding(20)
        .frame(width: 440)
    }
}
