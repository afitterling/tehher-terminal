import SwiftUI

/// Guest users: accounts, grants to spaces, access windows.
struct UsersView: View {
    @EnvironmentObject var model: AppModel
    @State private var users: [GuestUser] = []
    @State private var spaces: [SpaceView] = []
    @State private var selection: GuestUser.ID?
    @State private var editing: UserEditor.Mode?
    @State private var confirmDelete: GuestUser?
    @State private var passwordFor: GuestUser?
    @State private var inviteFor: GuestUser?
    @State private var guidedNew = false

    private var selected: GuestUser? { users.first { $0.id == selection } }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Table(users, selection: $selection) {
                TableColumn("User") { u in
                    HStack(spacing: 4) {
                        Circle().fill(u.active ? Color.green : Color.gray).frame(width: 7, height: 7)
                        Text(u.username)
                    }
                }
                TableColumn("Spaces") { u in Text(u.spaces.isEmpty ? "—" : u.spaces.joined(separator: ", ")) }
                TableColumn("Access") { u in Text(accessText(u)) }
                TableColumn("Notice accepted") { u in Text(Fmt.date(u.consentedAt)) }
                TableColumn("Last login") { u in Text(Fmt.date(u.lastLogin)) }
                TableColumn("Note") { u in Text(u.note ?? "").foregroundStyle(.secondary) }
            }
            .contextMenu(forSelectionType: GuestUser.ID.self) { _ in } primaryAction: { ids in
                if let id = ids.first, let u = users.first(where: { $0.id == id }) { editing = .edit(u) }
            }
            HStack {
                Button { guidedNew = true } label: { Label("New Guest…", systemImage: "person.badge.plus") }
                    .help("Guided: sandbox → guest account → invite link")
                Button("Add Account Only…") { editing = .create }
                Button("Edit…") { if let u = selected { editing = .edit(u) } }.disabled(selected == nil)
                Button { inviteFor = selected } label: { Label("Invite…", systemImage: "envelope") }
                    .disabled(selected == nil)
                Button("Reset Password…") { passwordFor = selected }.disabled(selected == nil)
                Spacer()
                Button("Refresh") { Task { await load() } }
                Button("Delete…", role: .destructive) { confirmDelete = selected }.disabled(selected == nil)
            }
            .padding(12)
        }
        .task { await load() }
        .sheet(item: $editing) { mode in
            UserEditor(mode: mode, spaces: spaces) { await load() }.environmentObject(model)
        }
        .sheet(item: $passwordFor) { u in
            PasswordSheet(username: u.username).environmentObject(model)
        }
        .sheet(item: $inviteFor) { u in
            InviteSheet(username: u.username).environmentObject(model)
        }
        .sheet(isPresented: $guidedNew) {
            NewGuestFlow(spaces: spaces) { await load() }.environmentObject(model)
        }
        .confirmationDialog("Delete guest \(confirmDelete?.username ?? "")?", isPresented: Binding(
            get: { confirmDelete != nil }, set: { if !$0 { confirmDelete = nil } })) {
            Button("Delete", role: .destructive) {
                if let u = confirmDelete {
                    Task {
                        await model.run("Delete user") { try await model.client.deleteUser(u.username) }
                        await load()
                    }
                }
            }
        } message: {
            Text("Their logins are revoked and open sessions end. Audit entries and recordings are kept.")
        }
    }

    private func accessText(_ u: GuestUser) -> String {
        if u.disabled { return "disabled" }
        switch (u.accessFrom, u.accessUntil) {
        case (nil, nil): return "always"
        case (let f?, nil): return "from \(Fmt.date(f))"
        case (nil, let t?): return "until \(Fmt.date(t))"
        case (let f?, let t?): return "\(Fmt.date(f)) – \(Fmt.date(t))"
        }
    }

    private func load() async {
        await model.run("Load users") {
            users = try await model.client.users()
            spaces = try await model.client.spaces()
        }
    }
}

struct UserEditor: View {
    enum Mode: Identifiable {
        case create
        case edit(GuestUser)
        var id: String { if case .edit(let u) = self { return u.username } else { return "_new" } }
    }

    let mode: Mode
    let spaces: [SpaceView]
    let onDone: () async -> Void

    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var username = ""
    @State private var password = ""
    @State private var granted = Set<String>()
    @State private var hasFrom = false
    @State private var from = Date()
    @State private var hasUntil = false
    @State private var until = Date().addingTimeInterval(7 * 86400)
    @State private var disabled = false
    @State private var note = ""
    @State private var error: String?
    @State private var saving = false

    private var isEdit: Bool { if case .edit = mode { return true } else { return false } }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Form {
                Section("Account") {
                    TextField("Username", text: $username, prompt: Text("lowercase, e.g. bob"))
                        .disabled(isEdit)
                    if !isEdit {
                        SecureField("Password (min. 10 characters)", text: $password)
                    }
                    TextField("Note", text: $note)
                    Toggle("Disabled", isOn: $disabled)
                }
                Section("Spaces this guest may use") {
                    if spaces.isEmpty { Text("No spaces yet.").foregroundStyle(.secondary) }
                    ForEach(spaces) { s in
                        Toggle(isOn: Binding(get: { granted.contains(s.id) },
                                             set: { if $0 { granted.insert(s.id) } else { granted.remove(s.id) } })) {
                            Text("\(s.name) (\(s.id))")
                        }
                    }
                }
                Section("Access window") {
                    Toggle("Starts at", isOn: $hasFrom)
                    if hasFrom { DatePicker("From", selection: $from) }
                    Toggle("Ends at", isOn: $hasUntil)
                    if hasUntil { DatePicker("Until", selection: $until) }
                    Text("Outside the window logins fail and running sessions end.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            .formStyle(.grouped)
            if let error { Text(error).foregroundStyle(.red).padding(.horizontal, 20) }
            HStack {
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                Button(isEdit ? "Save" : "Create") { Task { await save() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(username.isEmpty || (!isEdit && password.count < 10) || saving)
            }
            .padding(16)
        }
        .frame(width: 480, height: 580)
        .onAppear {
            if case .edit(let u) = mode {
                username = u.username
                granted = Set(u.spaces)
                if let f = u.accessFrom { hasFrom = true; from = f }
                if let t = u.accessUntil { hasUntil = true; until = t }
                disabled = u.disabled
                note = u.note ?? ""
            }
        }
    }

    private func save() async {
        saving = true
        defer { saving = false }
        let spec = UserSpec(spaces: granted.sorted(), accessFrom: hasFrom ? from : nil,
                            accessUntil: hasUntil ? until : nil, disabled: disabled,
                            note: note.isEmpty ? nil : note)
        do {
            if isEdit {
                _ = try await model.client.updateUser(username, spec: spec)
            } else {
                _ = try await model.client.createUser(username, password: password, spec: spec)
            }
            await onDone()
            dismiss()
        } catch {
            self.error = error.localizedDescription
        }
    }
}

struct PasswordSheet: View {
    let username: String
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var password = ""
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("New password for \(username)").font(.headline)
            SecureField("At least 10 characters", text: $password)
            Text("All of \(username)'s current logins and remote-access tokens are revoked; send a new invite for remote access.")
                .font(.caption).foregroundStyle(.secondary)
            if let error { Text(error).foregroundStyle(.red) }
            HStack {
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                Button("Set Password") {
                    Task {
                        do {
                            try await model.client.setPassword(username, password)
                            dismiss()
                        } catch { self.error = error.localizedDescription }
                    }
                }
                .keyboardShortcut(.defaultAction)
                .disabled(password.count < 10)
            }
        }
        .padding(20)
        .frame(width: 380)
    }
}
