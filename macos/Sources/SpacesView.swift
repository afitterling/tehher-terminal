import SwiftUI
import AppKit

/// Spaces: guest sandboxes (one Podman container each).
struct SpacesView: View {
    @EnvironmentObject var model: AppModel
    @State private var spaces: [SpaceView] = []
    @State private var health: PodmanHealth?
    @State private var selection: SpaceView.ID?
    @State private var editing: SpaceEditor.Mode?
    @State private var confirmDelete: SpaceView?
    @State private var busy: String?

    private var selected: SpaceView? { spaces.first { $0.id == selection } }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let h = health, !h.ready || !h.machineRunning {
                onboarding(h).padding(12)
            }
            Table(spaces, selection: $selection) {
                TableColumn("Space") { s in
                    VStack(alignment: .leading) {
                        Text(s.name)
                        Text(s.id).font(.caption).foregroundStyle(.secondary)
                    }
                }
                TableColumn("State") { s in
                    HStack(spacing: 4) {
                        Circle().fill(s.state == "running" ? Color.green : Color.gray).frame(width: 7, height: 7)
                        Text(s.state)
                    }
                }
                .width(min: 70, ideal: 90)
                TableColumn("Sessions") { s in Text(String(s.sessions)) }.width(min: 50, ideal: 60)
                TableColumn("Network") { s in
                    Text(s.limits.map { $0.mode.short } ?? "default")
                }
                .width(min: 60, ideal: 90)
                TableColumn("Persistence") { s in Text(s.isEphemeral ? "ephemeral" : "persistent") }
                    .width(min: 60, ideal: 80)
                TableColumn("Mounts") { s in
                    Text(s.mounts.isEmpty ? "—" : s.mounts.map { "\($0.name)\($0.readOnly ? "" : " (rw)")" }.joined(separator: ", "))
                }
                TableColumn("Home folder") { s in
                    Text(s.homeDir).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
                }
            }
            .contextMenu(forSelectionType: SpaceView.ID.self) { _ in } primaryAction: { ids in
                if let id = ids.first, let s = spaces.first(where: { $0.id == id }) { editing = .edit(s) }
            }
            HStack {
                Button { editing = .create } label: { Label("New Space", systemImage: "plus") }
                Button("Edit…") { if let s = selected { editing = .edit(s) } }.disabled(selected == nil)
                Button("Start") { act("Starting…") { try await model.client.startSpace(selection!) } }
                    .disabled(selected == nil || selected?.state == "running")
                Button("Stop") { act("Stopping…") { try await model.client.stopSpace(selection!) } }
                    .disabled(selected?.state != "running")
                Button("Show Home in Finder") {
                    if let s = selected {
                        NSWorkspace.shared.selectFile(nil, inFileViewerRootedAtPath: s.homeDir)
                    }
                }
                .disabled(selected == nil)
                if let busy { ProgressView().controlSize(.small); Text(busy).font(.caption) }
                Spacer()
                Button("Refresh") { Task { await load() } }
                Button("Delete…", role: .destructive) { confirmDelete = selected }.disabled(selected == nil)
            }
            .padding(12)
            .disabled(busy != nil)
        }
        .task { await load() }
        .sheet(item: $editing) { mode in
            SpaceEditor(mode: mode, defaults: nil) { await load() }
                .environmentObject(model)
        }
        .confirmationDialog("Delete space \(confirmDelete?.name ?? "")?", isPresented: Binding(
            get: { confirmDelete != nil }, set: { if !$0 { confirmDelete = nil } })) {
            Button("Delete Space", role: .destructive) {
                if let s = confirmDelete { act("Deleting…") { try await model.client.deleteSpace(s.id) } }
            }
        } message: {
            Text("Ends its sessions, removes the container and revokes all grants to it. The home folder \(confirmDelete?.homeDir ?? "") is kept.")
        }
    }

    @ViewBuilder private func onboarding(_ h: PodmanHealth) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Label("Spaces need Podman", systemImage: "shippingbox.circle").font(.headline)
            if !h.installed {
                Text("Install Podman: `brew install podman`, then `podman machine init --rootful`.")
            } else if !h.machineRunning || !h.connectionOK {
                Text("The Podman machine isn't running or the connection \(h.connection) isn't reachable.")
            } else if !h.spaceImage {
                Text("The space image hasn't been built yet.")
            }
            PodmanHealthView()
        }
        .padding(10)
        .background(Color.yellow.opacity(0.12), in: RoundedRectangle(cornerRadius: 8))
    }

    private func act(_ label: String, _ work: @escaping () async throws -> Void) {
        Task {
            busy = label
            await model.run(label.replacingOccurrences(of: "…", with: "")) { try await work() }
            busy = nil
            await load()
        }
    }

    private func load() async {
        await model.run("Load spaces") { spaces = try await model.client.spaces() }
        health = try? await model.client.podman()
    }
}

/// Create/edit sheet for a space.
struct SpaceEditor: View {
    enum Mode: Identifiable {
        case create
        case edit(SpaceView)
        var id: String {
            if case .edit(let s) = self { return s.id }
            return "_new"
        }
    }

    let mode: Mode
    let defaults: Limits?
    let onDone: () async -> Void

    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var spec = SpaceSpec(id: "", name: "", image: nil, limits: nil, mounts: [], note: nil, ephemeral: nil)
    @State private var customLimits = false
    @State private var limits = Limits(cpus: 1, memoryMB: 1024, pids: 256, networkMode: "none", network: nil)
    @State private var defaultLimits: Limits?
    @State private var pendingRW: Int?
    @State private var saving = false
    @State private var error: String?

    private var isEdit: Bool { if case .edit = mode { return true } else { return false } }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Form {
                Section("Space") {
                    TextField("Name", text: $spec.name)
                    TextField("ID", text: $spec.id, prompt: Text("lowercase-id"))
                        .disabled(isEdit)
                        .font(.system(.body, design: .monospaced))
                    TextField("Image", text: Binding(get: { spec.image ?? "" }, set: { spec.image = $0.isEmpty ? nil : $0 }),
                              prompt: Text("default space image"))
                    TextField("Note", text: Binding(get: { spec.note ?? "" }, set: { spec.note = $0.isEmpty ? nil : $0 }))
                }
                Section("Network & persistence") {
                    NetworkModePicker(mode: Binding(
                        get: { customLimits ? limits.mode : (defaultLimits?.mode ?? .none) },
                        set: { m in
                            if !customLimits {
                                if let d = defaultLimits { limits = d }
                                customLimits = true
                            }
                            limits.mode = m
                        }))
                    Toggle("Ephemeral (nothing persists)", isOn: Binding(
                        get: { spec.ephemeral ?? false }, set: { spec.ephemeral = $0 ? true : nil }))
                    Text((spec.ephemeral ?? false)
                         ? "The home folder is kept in memory and the container is removed when the last session ends: the next session starts fresh. Recordings and the audit log are still kept."
                         : "The home folder persists in the sandbox folder on this Mac between sessions.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Section("Limits") {
                    Toggle("Custom limits for this space", isOn: $customLimits)
                    if customLimits { LimitsEditor(limits: $limits, showNetwork: false) }
                    else if let d = defaultLimits {
                        Text("Defaults: \(d.cpus == 0 ? "unlimited" : String(d.cpus)) CPU · \(d.memoryMB == 0 ? "unlimited" : "\(d.memoryMB) MB") · \(d.pids == 0 ? "unlimited" : "\(d.pids)") processes")
                            .font(.caption).foregroundStyle(.secondary)
                    }
                }
                Section("Host folders (appear at /mnt/<name>)") {
                    ForEach(spec.mounts.indices, id: \.self) { i in
                        mountRow(i)
                    }
                    Button("Add Folder…") {
                        if let url = pickFolder() {
                            var name = url.lastPathComponent.replacingOccurrences(of: " ", with: "-")
                            if spec.mounts.contains(where: { $0.name == name }) { name += "-\(spec.mounts.count + 1)" }
                            spec.mounts.append(Mount(host: url.path, name: name, readOnly: true))
                        }
                    }
                    Text("Folders are read-only unless you allow writing. Your Library, SSH/GPG keys and the agent's data can never be mounted.")
                        .font(.caption).foregroundStyle(.secondary)
                }
                if isEdit {
                    Text("Saving ends this space's open sessions and recreates its container. The home folder is kept.")
                        .font(.caption).foregroundStyle(.orange)
                }
            }
            .formStyle(.grouped)
            if let error {
                Text(error).foregroundStyle(.red).textSelection(.enabled).padding(.horizontal, 20)
            }
            HStack {
                Spacer()
                Button("Cancel") { dismiss() }.keyboardShortcut(.cancelAction)
                Button(isEdit ? "Save" : "Create") { Task { await save() } }
                    .keyboardShortcut(.defaultAction)
                    .disabled(spec.id.isEmpty || spec.name.isEmpty || saving)
            }
            .padding(16)
        }
        .frame(width: 580, height: 680)
        .onAppear(perform: setup)
        .task {
            if let d = try? await model.client.settings().defaultLimits {
                defaultLimits = d
                if !customLimits && !isEdit { limits = d }
            }
        }
        .confirmationDialog("Allow the guest to write to this folder?", isPresented: Binding(
            get: { pendingRW != nil }, set: { if !$0 { pendingRW = nil } })) {
            Button("Allow Writing", role: .destructive) {
                if let i = pendingRW, spec.mounts.indices.contains(i) { spec.mounts[i].readOnly = false }
            }
        } message: {
            if let i = pendingRW, spec.mounts.indices.contains(i) {
                Text("Anything in \(spec.mounts[i].host) can be changed or deleted from inside the space.")
            }
        }
    }

    private func mountRow(_ i: Int) -> some View {
        HStack {
            VStack(alignment: .leading) {
                TextField("name", text: $spec.mounts[i].name).font(.system(.body, design: .monospaced))
                Text(spec.mounts[i].host).font(.caption).foregroundStyle(.secondary).lineLimit(1).truncationMode(.head)
            }
            Toggle("Read-only", isOn: Binding(
                get: { spec.mounts[i].readOnly },
                set: { ro in if ro { spec.mounts[i].readOnly = true } else { pendingRW = i } }))
            Button { spec.mounts.remove(at: i) } label: { Image(systemName: "minus.circle") }
                .buttonStyle(.borderless)
        }
    }

    private func setup() {
        if case .edit(let s) = mode {
            spec = s.spec
            if var l = s.limits {
                l.mode = l.mode // normalise the legacy flag into networkMode
                customLimits = true
                limits = l
            }
        } else if let d = defaults {
            limits = d
        }
    }

    private func save() async {
        saving = true
        defer { saving = false }
        var s = spec
        s.limits = customLimits ? limits : nil
        do {
            if isEdit { _ = try await model.client.updateSpace(s) } else { _ = try await model.client.createSpace(s) }
            await onDone()
            dismiss()
        } catch {
            self.error = error.localizedDescription
        }
    }
}
