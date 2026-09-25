import SwiftUI

/// Audit log browser: filter, page, verify the hash chain, and open session
/// recordings for replay.
struct AuditView: View {
    @EnvironmentObject var model: AppModel
    @State private var query = AdminClient.AuditQuery()
    @State private var entries: [AuditEntry] = []
    @State private var selection: AuditEntry.ID?
    @State private var verify: VerifyResult?
    @State private var verifying = false
    @State private var replay: ReplayTarget?
    @State private var hasMore = false

    private var selected: AuditEntry? { entries.first { $0.id == selection } }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            filters.padding(12)
            if let v = verify { verifyBanner(v).padding(.horizontal, 12).padding(.bottom, 8) }
            HSplitView {
                Table(entries, selection: $selection) {
                    TableColumn("#") { e in Text(String(e.seq)).font(.system(.body, design: .monospaced)) }
                        .width(min: 40, ideal: 55)
                    TableColumn("Time") { e in Text(Fmt.date(e.date)) }.width(min: 120, ideal: 150)
                    TableColumn("Type") { e in Text(e.type).foregroundStyle(color(e.type)) }.width(min: 90, ideal: 110)
                    TableColumn("Actor") { e in Text(e.actor ?? "") }.width(min: 60, ideal: 90)
                    TableColumn("Space") { e in Text(e.space ?? "") }.width(min: 50, ideal: 70)
                    TableColumn("Session") { e in Text(e.session ?? "") }.width(min: 45, ideal: 60)
                    TableColumn("Details") { e in
                        Text(e.data?.summary ?? "").lineLimit(1).foregroundStyle(.secondary)
                    }
                }
                .contextMenu(forSelectionType: AuditEntry.ID.self) { _ in } primaryAction: { ids in
                    if let id = ids.first, let e = entries.first(where: { $0.id == id }) { openReplay(e) }
                }
                if let e = selected {
                    detail(e).frame(minWidth: 260, idealWidth: 320)
                }
            }
            HStack {
                Text("\(entries.count) entries").font(.caption).foregroundStyle(.secondary)
                Spacer()
                Button("Load older") { Task { await load(append: true) } }.disabled(!hasMore)
            }
            .padding(12)
        }
        .task { await load() }
        .sheet(item: $replay) { t in
            ReplayView(target: t).environmentObject(model)
        }
    }

    private var filters: some View {
        HStack {
            TextField("Types (comma-separated)", text: $query.types)
                .frame(maxWidth: 200)
            Menu("Presets") {
                Button("All") { query.types = "" }
                Button("Sessions") { query.types = "session_start,session_end,session_killed,session_denied" }
                Button("Invites & relay") { query.types = "user_invite,relay_revoke,consent_ack" }
                Button("Auth") { query.types = "pair,pair_fail,login,login_fail,auth_fail,auth_revoked,revoke,connect,disconnect" }
                Button("Admin changes") { query.types = "settings_change,space_create,space_update,space_delete,user_create,user_update,user_delete,user_password,revoke,pairing_open" }
            }
            .frame(width: 90)
            TextField("Space", text: $query.space).frame(maxWidth: 110)
            TextField("Actor", text: $query.actor).frame(maxWidth: 110)
            TextField("Search", text: $query.text)
            Button("Apply") { Task { await load() } }.keyboardShortcut(.defaultAction)
            Divider().frame(height: 18)
            Menu {
                Button("Verify Local Chain") { runVerify(remote: false) }
                Button("Verify incl. Anchors") { runVerify(remote: true) }
                    .help("Also checks the chain heads anchored off this Mac (S3 Object Lock)")
            } label: {
                if verifying { ProgressView().controlSize(.small) } else { Label("Verify", systemImage: "checkmark.shield") }
            } primaryAction: {
                runVerify(remote: false)
            }
            .frame(width: 110)
        }
        .textFieldStyle(.roundedBorder)
    }

    private func runVerify(remote: Bool) {
        Task {
            verifying = true
            await model.run("Verify chain") { verify = try await model.client.verifyAudit(remote: remote) }
            verifying = false
        }
    }

    private func verifyBanner(_ v: VerifyResult) -> some View {
        HStack(alignment: .top) {
            Image(systemName: allOK(v) ? "checkmark.shield.fill" : "xmark.shield.fill")
                .foregroundStyle(allOK(v) ? .green : .red)
            VStack(alignment: .leading, spacing: 2) {
                if v.ok {
                    Text("Chain intact: \(v.entries) entries in \(v.files) files (seq \(v.firstSeq)–\(v.lastSeq))\(v.pruned ? ", older files pruned" : "")")
                    Text("Head \(v.head)").font(.system(.caption2, design: .monospaced)).foregroundStyle(.secondary)
                        .textSelection(.enabled)
                } else {
                    Text("Chain BROKEN at \(v.brokenAt ?? "?")").bold()
                    Text(v.problem ?? "").font(.caption)
                }
                if let r = v.remote {
                    if r.ok {
                        Text("Anchors: \(r.matched ?? 0) of \(r.anchors ?? 0) match the local log\((r.missing ?? 0) > 0 ? ", \(r.missing!) no longer local (pruned)" : "")\(r.lastAnchoredSeq.map { " · last anchored seq \($0)" } ?? "")")
                            .font(.caption)
                    } else {
                        Text("Anchor check FAILED\(r.mismatch.map { " at \($0)" } ?? ""): \(r.problem ?? "")")
                            .font(.caption).bold().foregroundStyle(.red)
                    }
                }
            }
            Spacer()
            Button { verify = nil } label: { Image(systemName: "xmark") }.buttonStyle(.borderless)
        }
        .padding(8)
        .background((allOK(v) ? Color.green : Color.red).opacity(0.1), in: RoundedRectangle(cornerRadius: 6))
    }

    private func allOK(_ v: VerifyResult) -> Bool { v.ok && (v.remote?.ok ?? true) }

    private func detail(_ e: AuditEntry) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 8) {
                Text(e.type).font(.headline)
                Group {
                    row("Seq", String(e.seq))
                    row("Time", e.ts)
                    row("Actor", e.actor)
                    row("Role", e.role)
                    row("Space", e.space)
                    row("Session", e.session)
                    row("IP", e.ip)
                }
                if let d = e.data {
                    Text("Data").font(.caption).foregroundStyle(.secondary)
                    Text(pretty(d)).font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                }
                if let path = e.recordingPath {
                    Button { openReplay(e) } label: { Label("Replay Session", systemImage: "play.rectangle") }
                    Text("Commands").font(.caption).foregroundStyle(.secondary)
                    RecordingCommands(path: path) { c in openReplay(e, at: c.at) }
                        .frame(minHeight: 160, maxHeight: 280)
                    Text("Reconstructed from the recording's typed input; click a line to replay from there.")
                        .font(.caption2).foregroundStyle(.secondary)
                }
                Text("Hash").font(.caption).foregroundStyle(.secondary)
                Text(e.hash ?? "").font(.system(.caption2, design: .monospaced)).textSelection(.enabled)
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
    }

    @ViewBuilder private func row(_ k: String, _ v: String?) -> some View {
        if let v, !v.isEmpty {
            HStack(alignment: .top) {
                Text(k).foregroundStyle(.secondary).frame(width: 60, alignment: .leading)
                Text(v).textSelection(.enabled)
            }
            .font(.caption)
        }
    }

    private func pretty(_ v: JSONValue) -> String {
        let enc = JSONEncoder()
        enc.outputFormatting = [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]
        return (try? enc.encode(v)).flatMap { String(data: $0, encoding: .utf8) } ?? v.summary
    }

    private func color(_ type: String) -> Color {
        if type.hasSuffix("_fail") || type.contains("denied") || type.contains("revoked") || type == "session_killed" { return .red }
        if type.hasPrefix("session") { return .blue }
        if type.hasPrefix("anchor") { return .purple }
        return .primary
    }

    private func openReplay(_ e: AuditEntry, at: Double? = nil) {
        guard let path = e.recordingPath else { return }
        replay = ReplayTarget(path: path, title: "\(e.actor ?? "?") · \(e.space ?? "host") · \(e.session ?? "")",
                              startAt: at)
    }

    private func load(append: Bool = false) async {
        var q = query
        q.before = append ? entries.last?.seq : nil
        await model.run("Load audit log") {
            let page = try await model.client.audit(q)
            entries = append ? entries + page : page
            hasMore = page.count == q.limit
        }
    }
}
