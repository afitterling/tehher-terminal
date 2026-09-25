import SwiftUI
import AppKit

/// Shows a guest's invite link (termctl://join?…) with copy, share and QR.
/// The link carries host, fingerprint, username and — when remote access is
/// on — the relay route and a relay access token, but never the password.
struct InviteSheet: View {
    let username: String
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Invite \(username)").font(.title3).bold()
            InviteSheetBody(username: username, password: nil)
            HStack {
                Spacer()
                Button("Done") { dismiss() }.keyboardShortcut(.defaultAction)
            }
        }
        .padding(20)
        .frame(width: 540, height: 420)
    }
}

struct InviteContent: View {
    let invite: InviteResult
    let username: String
    let password: String?
    @State private var copied = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Send this link to \(username). It opens the Termctl client with the host and username filled in.")
                .font(.callout)
            HStack(alignment: .top, spacing: 16) {
                if let img = QRCode.image(from: invite.url) {
                    Image(nsImage: img).interpolation(.none).resizable()
                        .frame(width: 150, height: 150)
                        .accessibilityLabel("Invite QR code")
                }
                VStack(alignment: .leading, spacing: 8) {
                    Text(invite.url)
                        .font(.system(.caption2, design: .monospaced))
                        .textSelection(.enabled)
                        .lineLimit(6)
                        .truncationMode(.middle)
                    HStack {
                        Button("Copy Link") { copy(invite.url, "link") }
                        ShareButton(items: [invite.url])
                    }
                    Label(invite.remote ? "Includes remote access (via the relay)" : "LAN only — turn on remote access in Settings to include the relay",
                          systemImage: invite.remote ? "globe" : "wifi")
                        .font(.caption)
                        .foregroundStyle(invite.remote ? .green : .secondary)
                    if let exp = invite.expires {
                        Text("Remote access token valid until \(Fmt.date(exp))").font(.caption).foregroundStyle(.secondary)
                    }
                }
            }
            if let password {
                GroupBox {
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("Password (shown only now)").font(.caption).foregroundStyle(.secondary)
                            Text(password).font(.system(.body, design: .monospaced)).textSelection(.enabled)
                        }
                        Spacer()
                        Button("Copy Password") { copy(password, "password") }
                    }
                }
            }
            Label("Send the password separately (e.g. by phone or another messenger), never together with the link.",
                  systemImage: "exclamationmark.lock")
                .font(.caption).foregroundStyle(.orange)
            if !copied.isEmpty { Text("Copied \(copied).").font(.caption).foregroundStyle(.secondary) }
        }
    }

    private func copy(_ s: String, _ what: String) {
        NSPasteboard.general.clearContents()
        NSPasteboard.general.setString(s, forType: .string)
        copied = what
    }
}

/// NSSharingServicePicker as a SwiftUI button.
struct ShareButton: NSViewRepresentable {
    let items: [Any]

    func makeNSView(context: Context) -> NSButton {
        let b = NSButton(title: "Share…", target: context.coordinator, action: #selector(Coordinator.share(_:)))
        b.bezelStyle = .rounded
        return b
    }

    func updateNSView(_ nsView: NSButton, context: Context) { context.coordinator.items = items }

    func makeCoordinator() -> Coordinator { Coordinator(items: items) }

    final class Coordinator: NSObject {
        var items: [Any]
        init(items: [Any]) { self.items = items }
        @objc func share(_ sender: NSButton) {
            NSSharingServicePicker(items: items).show(relativeTo: sender.bounds, of: sender, preferredEdge: .minY)
        }
    }
}

/// Guided flow: sandbox → guest account with a generated password → grant →
/// invite. Everything goes through the admin API, so it is audited.
struct NewGuestFlow: View {
    let spaces: [SpaceView]
    let onDone: () async -> Void

    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss

    enum Step { case space, account, invite }
    @State private var step = Step.space
    @State private var useExisting = true
    @State private var existingID = ""
    @State private var newName = ""
    @State private var newID = ""
    @State private var mode = NetworkMode.none
    @State private var ephemeral = false
    @State private var mounts: [Mount] = []
    @State private var username = ""
    @State private var password = NewGuestFlow.generatePassword()
    @State private var hasUntil = true
    @State private var until = Date().addingTimeInterval(7 * 86400)
    @State private var working = false
    @State private var error: String?
    @State private var pendingRW: Int?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            header.padding([.horizontal, .top], 20)
            switch step {
            case .space: spaceStep
            case .account: accountStep
            case .invite:
                InviteSheetBody(username: username, password: password).padding(20)
            }
            if let error { Text(error).foregroundStyle(.red).textSelection(.enabled).padding(.horizontal, 20) }
            HStack {
                if step == .account { Button("Back") { step = .space } }
                Spacer()
                if step == .invite {
                    Button("Done") { Task { await onDone(); dismiss() } }.keyboardShortcut(.defaultAction)
                } else {
                    Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                    Button(step == .space ? "Next" : "Create Guest") { Task { await next() } }
                        .keyboardShortcut(.defaultAction)
                        .disabled(!canContinue || working)
                }
            }
            .padding(16)
        }
        .frame(width: 580, height: 640)
        .onAppear { if existingID.isEmpty { existingID = spaces.first?.id ?? "" }; useExisting = !spaces.isEmpty }
        .confirmationDialog("Allow the guest to write to this folder?", isPresented: Binding(
            get: { pendingRW != nil }, set: { if !$0 { pendingRW = nil } })) {
            Button("Allow Writing", role: .destructive) {
                if let i = pendingRW, mounts.indices.contains(i) { mounts[i].readOnly = false }
            }
        } message: {
            if let i = pendingRW, mounts.indices.contains(i) {
                Text("Anything in \(mounts[i].host) can be changed or deleted from inside the space.")
            }
        }
    }

    private var header: some View {
        HStack(spacing: 16) {
            stepLabel("1 Sandbox", .space)
            stepLabel("2 Guest", .account)
            stepLabel("3 Invite", .invite)
            Spacer()
        }
        .padding(.bottom, 4)
    }

    private func stepLabel(_ t: String, _ s: Step) -> some View {
        Text(t).font(.headline).foregroundStyle(step == s ? .primary : .secondary)
    }

    private var spaceStep: some View {
        Form {
            Section("Where will the guest work?") {
                if !spaces.isEmpty {
                    Picker("", selection: $useExisting) {
                        Text("Existing space").tag(true)
                        Text("New space").tag(false)
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                }
                if useExisting && !spaces.isEmpty {
                    Picker("Space", selection: $existingID) {
                        ForEach(spaces) { s in Text("\(s.name) (\(s.id))").tag(s.id) }
                    }
                } else {
                    TextField("Name", text: $newName, prompt: Text("e.g. Bob's sandbox"))
                        .onChange(of: newName) { n in newID = NewGuestFlow.slug(n) }
                    TextField("ID", text: $newID).font(.system(.body, design: .monospaced))
                    Picker("Network", selection: $mode) {
                        ForEach(NetworkMode.allCases) { m in Text(m.title).tag(m) }
                    }
                    Text(mode.explanation).font(.caption).foregroundStyle(.secondary)
                    Toggle("Ephemeral (nothing persists)", isOn: $ephemeral)
                    Text(ephemeral ? "The home folder lives in memory and is discarded when the last session ends."
                                   : "The home folder persists in the sandbox folder on this Mac.")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
            if !(useExisting && !spaces.isEmpty) {
                Section("Folders from this Mac (appear at /mnt/<name>, read-only by default)") {
                    ForEach(mounts.indices, id: \.self) { i in
                        HStack {
                            Text(mounts[i].name).font(.system(.body, design: .monospaced))
                            Text(mounts[i].host).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
                            Spacer()
                            Toggle("Read-only", isOn: Binding(
                                get: { mounts[i].readOnly },
                                set: { ro in if ro { mounts[i].readOnly = true } else { pendingRW = i } }))
                            Button { mounts.remove(at: i) } label: { Image(systemName: "minus.circle") }.buttonStyle(.borderless)
                        }
                    }
                    Button("Add Folder…") {
                        if let url = pickFolder() {
                            var name = NewGuestFlow.slug(url.lastPathComponent)
                            if name.isEmpty || mounts.contains(where: { $0.name == name }) { name = "folder\(mounts.count + 1)" }
                            mounts.append(Mount(host: url.path, name: name, readOnly: true))
                        }
                    }
                }
            }
        }
        .formStyle(.grouped)
    }

    private var accountStep: some View {
        Form {
            Section("Guest account") {
                TextField("Username", text: $username, prompt: Text("lowercase, e.g. bob"))
                HStack {
                    Text(password).font(.system(.body, design: .monospaced)).textSelection(.enabled)
                    Spacer()
                    Button("New") { password = NewGuestFlow.generatePassword() }
                }
                Text("A strong password is generated for you; it's shown once more after creating the guest.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Access window") {
                Toggle("Access ends", isOn: $hasUntil)
                if hasUntil { DatePicker("Until", selection: $until) }
            }
            Section {
                Text("The guest must accept the recording notice before the first session. Every session in the space is recorded and replayable, and the commands typed are listed in the audit log.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
    }

    private var canContinue: Bool {
        switch step {
        case .space: return (useExisting && !spaces.isEmpty) ? !existingID.isEmpty : (!newName.isEmpty && !newID.isEmpty)
        case .account: return !username.isEmpty && password.count >= 10
        case .invite: return true
        }
    }

    private func next() async {
        error = nil
        if step == .space { step = .account; return }
        working = true
        defer { working = false }
        do {
            var spaceID = existingID
            if !(useExisting && !spaces.isEmpty) {
                let defaults = try await model.client.settings().defaultLimits
                var lim = defaults
                lim.mode = mode
                let spec = SpaceSpec(id: newID, name: newName, image: nil,
                                     limits: lim == defaults ? nil : lim, mounts: mounts, note: "created for \(username)",
                                     ephemeral: ephemeral ? true : nil)
                spaceID = try await model.client.createSpace(spec).id
            }
            let spec = UserSpec(spaces: [spaceID], accessFrom: nil, accessUntil: hasUntil ? until : nil,
                                disabled: false, note: nil)
            _ = try await model.client.createUser(username, password: password, spec: spec)
            step = .invite
        } catch {
            self.error = error.localizedDescription
        }
    }

    static func slug(_ s: String) -> String {
        let lowered = s.lowercased().map { ($0.isLetter && $0.isASCII) || $0.isNumber ? $0 : "-" }
        var out = String(lowered).split(separator: "-", omittingEmptySubsequences: true).joined(separator: "-")
        if out.count > 31 { out = String(out.prefix(31)) }
        return out
    }

    /// 20 characters from an unambiguous alphabet (~115 bits).
    static func generatePassword() -> String {
        let alphabet = Array("abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789")
        var rng = SystemRandomNumberGenerator()
        let chars = (0..<20).map { _ in alphabet[Int(rng.next(upperBound: UInt(alphabet.count)))] }
        // Group for readability: xxxxx-xxxxx-xxxxx-xxxxx
        return stride(from: 0, to: 20, by: 5).map { String(chars[$0..<$0 + 5]) }.joined(separator: "-")
    }
}

/// InviteSheet's content without its own window chrome (used inside the flow).
struct InviteSheetBody: View {
    let username: String
    let password: String?
    @EnvironmentObject var model: AppModel
    @State private var invite: InviteResult?
    @State private var error: String?

    var body: some View {
        VStack(alignment: .leading) {
            if let invite {
                InviteContent(invite: invite, username: username, password: password)
            } else if let error {
                Text(error).foregroundStyle(.red)
            } else {
                ProgressView("Creating invite…")
            }
            Spacer()
        }
        .task {
            do { invite = try await model.client.invite(username) } catch { self.error = error.localizedDescription }
        }
    }
}
