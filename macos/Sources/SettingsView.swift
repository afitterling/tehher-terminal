import SwiftUI
import AppKit
import ServiceManagement

/// Settings (⌘,): edits the agent's settings.json through the admin API
/// (GET/PUT /v1/settings). The agent validates every change and writes it to
/// the audit log; changes to port, bind, audit folder or remote access need an
/// agent restart, which is offered after saving.
struct SettingsView: View {
    @EnvironmentObject var model: AppModel
    @State private var saved: AgentSettings?
    @State private var draft: AgentSettings?
    @State private var loadError: String?
    @State private var saving = false
    @State private var restartPrompt = false
    @State private var fieldErrors: [FieldError] = []

    var body: some View {
        VStack(spacing: 0) {
            if let binding = Binding($draft) {
                TabView {
                    GeneralSettings(s: binding).tabItem { Label("General", systemImage: "gearshape") }
                    SandboxSettings(s: binding).tabItem { Label("Sandbox", systemImage: "shippingbox") }
                    GuestSettings(s: binding).tabItem { Label("Guests", systemImage: "person.2") }
                    LoggingSettings(s: binding).tabItem { Label("Logging", systemImage: "doc.text.magnifyingglass") }
                    RemoteSettings(s: binding).tabItem { Label("Remote", systemImage: "globe") }
                    PodmanSettings(s: binding).tabItem { Label("Podman", systemImage: "cube.transparent") }
                }
                .padding(.bottom, 8)
                .environment(\.fieldErrors, fieldErrors)
                if !fieldErrors.isEmpty {
                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(fieldErrors, id: \.self) { e in
                            Label("\(e.field.isEmpty ? "" : e.field + ": ")\(e.message)", systemImage: "exclamationmark.circle")
                                .font(.caption).foregroundStyle(.red)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 12)
                }
                Divider()
                HStack {
                    ErrorBanner()
                    Spacer()
                    Button("Revert") { draft = saved }.disabled(draft == saved || saving)
                    Button("Save") { Task { await save() } }
                        .keyboardShortcut(.defaultAction)
                        .disabled(draft == saved || saving || !fieldErrors.isEmpty)
                }
                .padding(12)
            } else if let loadError {
                VStack(spacing: 12) {
                    Label(loadError, systemImage: "bolt.horizontal.circle").foregroundStyle(.secondary)
                    Button("Retry") { Task { await load() } }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(width: 640, height: 580)
        .task { await load() }
        .task(id: draft) {
            // Dry-run validation (debounced) so problems show before saving.
            guard let d = draft, d != saved else { fieldErrors = []; return }
            try? await Task.sleep(nanoseconds: 400_000_000)
            guard !Task.isCancelled else { return }
            if let r = try? await model.client.validateSettings(d) {
                fieldErrors = r.errors ?? []
            }
        }
        .alert("Restart the agent?", isPresented: $restartPrompt) {
            Button("Restart Now") { model.agent.restart() }
            Button("Later", role: .cancel) {}
        } message: {
            Text("Some changes (port, interface, audit folder or remote access) take effect after the agent restarts. Open sessions will be closed.")
        }
    }

    private func load() async {
        do {
            let s = try await model.client.settings()
            saved = s
            draft = s
            loadError = nil
        } catch {
            loadError = "Can't load settings: \(error.localizedDescription)"
        }
    }

    private func save() async {
        guard let d = draft else { return }
        saving = true
        defer { saving = false }
        do {
            let r = try await model.client.putSettings(d)
            saved = r.settings
            draft = r.settings
            fieldErrors = []
            model.lastError = nil
            if r.restartRequired { restartPrompt = true }
        } catch let e as AdminClient.APIError where !e.fieldErrors.isEmpty {
            fieldErrors = e.fieldErrors
        } catch {
            model.lastError = "Save settings: \(error.localizedDescription)"
        }
    }
}

// MARK: - tabs

private struct GeneralSettings: View {
    @Binding var s: AgentSettings
    @State private var launchAtLogin = SMAppService.mainApp.status == .enabled
    @State private var loginError: String?

    var body: some View {
        Form {
            Section("Owner shells") {
                FolderField(title: "Start folder", path: $s.ownerStartDir, placeholder: "home folder")
                FieldErrorText(field: "ownerStartDir")
                Text("Folders a client may choose to start in").font(.caption).foregroundStyle(.secondary)
                StringListEditor(items: $s.allowedDirs, placeholder: "/Users/you/projects", pickFolders: true)
                FieldErrorText(field: "allowedDirs")
                Text("A start folder is not a jail: an owner shell runs as you and can cd anywhere. To confine someone, give them a space.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Network") {
                TextField("Port", value: $s.port, format: .number.grouping(.never))
                FieldErrorText(field: "port")
                TextField("Listen on", text: $s.bind, prompt: Text("all interfaces"))
                FieldErrorText(field: "bind")
                Text("Leave empty to listen on every interface, or enter one of this Mac's IP addresses.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Guests") {
                Toggle("Allow guest logins", isOn: $s.guestsEnabled)
                Text("Kill switch: turning this off ends every guest session immediately.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("App") {
                Toggle("Launch Termctl Host at login", isOn: $launchAtLogin)
                    .onChange(of: launchAtLogin) { on in
                        do {
                            if on { try SMAppService.mainApp.register() } else { try SMAppService.mainApp.unregister() }
                            loginError = nil
                        } catch {
                            loginError = error.localizedDescription
                            launchAtLogin = SMAppService.mainApp.status == .enabled
                        }
                    }
                if let loginError { Text(loginError).font(.caption).foregroundStyle(.red) }
            }
        }
        .formStyle(.grouped)
    }
}

private struct SandboxSettings: View {
    @Binding var s: AgentSettings

    var body: some View {
        Form {
            Section("Sandbox folder") {
                FolderField(title: "Spaces live in", path: $s.sandboxRoot)
                FieldErrorText(field: "sandboxRoot")
                Text("Each space keeps its home at <folder>/<space>/home, so you can browse a guest's files in Finder. Must be inside a shared path.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Shared paths (visible to the Podman machine)") {
                StringListEditor(items: $s.sharedPaths, placeholder: "/Users", pickFolders: true)
                FieldErrorText(field: "sharedPaths")
            }
            Section("Default limits for new spaces") {
                LimitsEditor(limits: $s.defaultLimits)
                FieldErrorText(field: "defaultLimits.networkMode")
            }
        }
        .formStyle(.grouped)
    }
}

private struct GuestSettings: View {
    @Binding var s: AgentSettings

    var body: some View {
        Form {
            Section("Sessions") {
                FieldErrorText(field: "guestTokenTTLHours")
                FieldErrorText(field: "maxSessionsPerSpace")
                Stepper("Guest login valid for \(s.guestTokenTTLHours) h", value: $s.guestTokenTTLHours, in: 1...720)
                Stepper("End idle guest sessions after \(s.guestIdleMinutes) min", value: $s.guestIdleMinutes, in: 0...1440, step: 5)
                Stepper("Max sessions per space: \(s.maxSessionsPerSpace)", value: $s.maxSessionsPerSpace, in: 1...64)
            }
            Section("Recording notice (guests must accept it before their first session)") {
                TextEditor(text: $s.consentNotice)
                    .font(.body)
                    .frame(minHeight: 90)
                Text("Changing the text asks every guest to accept it again.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
    }
}

private struct LoggingSettings: View {
    @Binding var s: AgentSettings

    var body: some View {
        Form {
            Section("Audit log & recordings") {
                FolderField(title: "Audit folder", path: $s.auditDir, placeholder: "agent config folder")
                FieldErrorText(field: "auditDir")
                Stepper("Keep audit files \(s.retentionDays == 0 ? "forever" : "\(s.retentionDays) days")",
                        value: $s.retentionDays, in: 0...3650, step: 30)
                Toggle("Also record owner host shells", isOn: $s.recordOwnerSessions)
                Text("Every session in a space (guest or owner) is always recorded.").font(.caption).foregroundStyle(.secondary)
            }
            Section("Anchoring (tamper evidence off this Mac)") {
                TextField("Anchor API URL", text: $s.anchorURL, prompt: Text("https://….execute-api.eu-central-1.amazonaws.com"))
                    .font(.system(.body, design: .monospaced))
                FieldErrorText(field: "anchorURL")
                Stepper("Anchor every \(s.anchorIntervalMinutes) min (and after each session)",
                        value: $s.anchorIntervalMinutes, in: 1...1440)
                FieldErrorText(field: "anchorIntervalMinutes")
                Text("The agent sends the signed head of its audit chain to the anchor API, which stores it under S3 Object Lock. If the local log is later rewritten, \"Verify incl. Anchors\" in the Audit Log shows it. Leave empty to turn off.")
                    .font(.caption).foregroundStyle(.secondary)
            }
        }
        .formStyle(.grouped)
    }
}

private struct RemoteSettings: View {
    @Binding var s: AgentSettings
    @EnvironmentObject var model: AppModel

    var body: some View {
        Form {
            Section("Reach this Mac from anywhere") {
                Toggle("Connect to the termctl relay", isOn: $s.relayEnabled)
                TextField("Relay URL", text: $s.relayURL, prompt: Text("wss://…execute-api.eu-central-1.amazonaws.com/$default"))
                    .font(.system(.body, design: .monospaced))
                FieldErrorText(field: "relayURL")
                Text("The agent dials out to the relay; no port forwarding. Connections stay end-to-end encrypted with this Mac's certificate — the relay only sees ciphertext.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Section("Status") {
                if let r = model.status?.relay {
                    LabeledContent("State", value: r.connected ? "online" : "connecting…")
                    LabeledContent("Host id") { Text(r.hostId).font(.system(.body, design: .monospaced)).textSelection(.enabled) }
                    LabeledContent("Remote clients", value: String(r.clients))
                    if let since = r.since { LabeledContent("Connected since", value: Fmt.date(since)) }
                    if let e = r.lastError, !e.isEmpty { Text(e).font(.caption).foregroundStyle(.red) }
                } else {
                    Text("Remote access is off (or the agent hasn't been restarted since enabling it).")
                        .foregroundStyle(.secondary)
                }
            }
        }
        .formStyle(.grouped)
    }
}

private struct PodmanSettings: View {
    @Binding var s: AgentSettings
    @EnvironmentObject var model: AppModel

    var body: some View {
        Form {
            Section("Podman") {
                TextField("podman binary", text: $s.podmanPath, prompt: Text("auto-detect"))
                TextField("Connection", text: $s.podmanConnection)
                FieldErrorText(field: "podmanConnection")
                TextField("Machine", text: $s.podmanMachine, prompt: Text("default machine"))
                Text("The Podman machine whose firewall gets the \"Internet only\" rules.").font(.caption).foregroundStyle(.secondary)
                TextField("Space image", text: $s.spaceImage)
                FieldErrorText(field: "spaceImage")
                Toggle("Start the Podman machine with the agent", isOn: $s.startMachine)
            }
            Section("Health") {
                PodmanHealthView()
            }
        }
        .formStyle(.grouped)
    }
}

// MARK: - reusable editors

/// Podman health with "Start machine" / "Build image" actions and build log.
struct PodmanHealthView: View {
    @EnvironmentObject var model: AppModel
    @State private var health: PodmanHealth?
    @State private var busy: String?
    @State private var log = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if let h = health {
                check("podman installed", h.installed, detail: h.version)
                check("machine running", h.machineRunning)
                check("connection \(h.connection)", h.connectionOK, detail: h.rootful ? "rootful" : "rootless")
                check("space image", h.spaceImage)
                if let e = h.error { Text(e).font(.caption).foregroundStyle(.red).textSelection(.enabled) }
            } else {
                ProgressView().controlSize(.small)
            }
            HStack {
                Button("Refresh") { Task { await refresh() } }
                Button("Start machine") {
                    Task { await act("Starting machine…") { health = try await model.client.startMachine() } }
                }
                .disabled(health?.installed != true || health?.machineRunning == true)
                Button("Build space image") {
                    Task {
                        await act("Building image (a few minutes)…") {
                            log = try await model.client.buildImage()
                            await refresh()
                        }
                    }
                }
                .disabled(health?.connectionOK != true)
                if let busy { ProgressView().controlSize(.small); Text(busy).font(.caption) }
            }
            .disabled(busy != nil)
            if !log.isEmpty {
                ScrollView {
                    Text(log).font(.system(.caption2, design: .monospaced)).textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(height: 120)
            }
        }
        .task { await refresh() }
    }

    private func check(_ title: String, _ ok: Bool, detail: String? = nil) -> some View {
        HStack {
            Image(systemName: ok ? "checkmark.circle.fill" : "xmark.circle.fill")
                .foregroundStyle(ok ? .green : .red)
            Text(title)
            if let detail, !detail.isEmpty { Text(detail).foregroundStyle(.secondary) }
        }
    }

    private func refresh() async {
        await model.run("Podman health") { health = try await model.client.podman() }
    }

    private func act(_ label: String, _ work: () async throws -> Void) async {
        busy = label
        defer { busy = nil }
        do {
            try await work()
        } catch {
            log = error.localizedDescription
            model.lastError = error.localizedDescription.components(separatedBy: "\n").first
        }
    }
}

struct FolderField: View {
    let title: String
    @Binding var path: String
    var placeholder = ""

    var body: some View {
        HStack {
            TextField(title, text: $path, prompt: Text(placeholder))
                .font(.system(.body, design: .monospaced))
            Button("Choose…") {
                if let url = pickFolder(start: path) { path = url.path }
            }
        }
    }
}

func pickFolder(start: String = "") -> URL? {
    let panel = NSOpenPanel()
    panel.canChooseDirectories = true
    panel.canChooseFiles = false
    panel.canCreateDirectories = true
    panel.allowsMultipleSelection = false
    if !start.isEmpty { panel.directoryURL = URL(fileURLWithPath: start) }
    return panel.runModal() == .OK ? panel.url : nil
}

struct StringListEditor: View {
    @Binding var items: [String]
    var placeholder: String
    var pickFolders: Bool

    var body: some View {
        ForEach(items.indices, id: \.self) { i in
            HStack {
                TextField("", text: Binding(get: { items.indices.contains(i) ? items[i] : "" },
                                            set: { if items.indices.contains(i) { items[i] = $0 } }),
                          prompt: Text(placeholder))
                    .font(.system(.body, design: .monospaced))
                Button { items.remove(at: i) } label: { Image(systemName: "minus.circle") }
                    .buttonStyle(.borderless)
            }
        }
        HStack {
            Button("Add") { items.append("") }
            if pickFolders {
                Button("Add Folder…") { if let u = pickFolder() { items.append(u.path) } }
            }
        }
    }
}

struct LimitsEditor: View {
    @Binding var limits: Limits
    var showNetwork = true

    var body: some View {
        TextField("CPUs (0 = unlimited)", value: $limits.cpus, format: .number)
        TextField("Memory MB (0 = unlimited)", value: $limits.memoryMB, format: .number.grouping(.never))
        TextField("Max processes (0 = unlimited)", value: $limits.pids, format: .number.grouping(.never))
        if showNetwork { NetworkModePicker(mode: $limits.mode) }
    }
}

struct NetworkModePicker: View {
    @Binding var mode: NetworkMode

    var body: some View {
        Picker("Network", selection: $mode) {
            ForEach(NetworkMode.allCases) { m in Text(m.title).tag(m) }
        }
        Text(mode.explanation)
            .font(.caption)
            .foregroundStyle(mode == .full ? .orange : .secondary)
    }
}

// MARK: - field errors

private struct FieldErrorsKey: EnvironmentKey {
    static let defaultValue: [FieldError] = []
}

extension EnvironmentValues {
    /// Validation problems from the agent, shown next to the matching field.
    var fieldErrors: [FieldError] {
        get { self[FieldErrorsKey.self] }
        set { self[FieldErrorsKey.self] = newValue }
    }
}

/// Shows the agent's validation messages for one settings field.
struct FieldErrorText: View {
    let field: String
    @Environment(\.fieldErrors) private var errors

    var body: some View {
        ForEach(errors.filter { $0.field == field }, id: \.self) { e in
            Text(e.message).font(.caption).foregroundStyle(.red)
        }
    }
}
