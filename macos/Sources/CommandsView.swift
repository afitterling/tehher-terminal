import SwiftUI

/// The command lines a user typed in a recorded session, reconstructed by the
/// agent from the recording's input (GET /v1/recordings/commands). Lines that
/// used history recall, completion or cursor keys are marked: their exact text
/// is only in the replay.
struct CommandsList: View {
    let commands: [TypedCommand]
    var onSelect: ((TypedCommand) -> Void)? = nil

    var body: some View {
        if commands.isEmpty {
            Text("No commands typed yet.")
                .font(.caption).foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            List(Array(commands.enumerated()), id: \.offset) { _, c in
                Button { onSelect?(c) } label: { CommandRow(command: c) }
                    .buttonStyle(.plain)
                    .disabled(onSelect == nil)
            }
        }
    }
}

struct CommandRow: View {
    let command: TypedCommand

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(Fmt.duration(command.at))
                .font(.system(.caption2, design: .monospaced))
                .foregroundStyle(.secondary)
                .frame(width: 52, alignment: .leading)
            Text(command.line.isEmpty ? "(recalled line)" : command.line)
                .font(.system(.caption, design: .monospaced))
                .foregroundStyle(command.line.isEmpty ? .secondary : .primary)
                .textSelection(.enabled)
            if command.isEdited {
                Text("edited")
                    .font(.caption2)
                    .padding(.horizontal, 4)
                    .background(Color.orange.opacity(0.2), in: RoundedRectangle(cornerRadius: 3))
                    .help("This line used history, completion or cursor keys; see the replay for the exact text that ran.")
            }
            Spacer(minLength: 0)
        }
    }
}

/// Loads and shows the commands of one recording.
struct RecordingCommands: View {
    let path: String
    var onSelect: ((TypedCommand) -> Void)? = nil
    @EnvironmentObject var model: AppModel
    @State private var commands: [TypedCommand]?
    @State private var error: String?

    var body: some View {
        Group {
            if let commands {
                CommandsList(commands: commands, onSelect: onSelect)
            } else if let error {
                Text(error).font(.caption).foregroundStyle(.red)
            } else {
                ProgressView().controlSize(.small)
            }
        }
        .task(id: path) {
            do {
                commands = try await model.client.commands(path: path)
                error = nil
            } catch {
                self.error = "Can't load commands: \(error.localizedDescription)"
            }
        }
    }
}

/// Follows a running session's commands (polls its in-progress recording).
struct WatchCommandsView: View {
    let session: LiveSession
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @State private var commands: [TypedCommand] = []
    @State private var error: String?
    @State private var updated: Date?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("Commands · \(session.meta.actor) · \(session.meta.space ?? "host shell")")
                        .font(.headline)
                    Text("From the session recording, updated every 2 s\(updated.map { " · last \(Fmt.date($0))" } ?? "")")
                        .font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Button("Done") { dismiss() }.keyboardShortcut(.cancelAction)
            }
            if session.meta.recording == nil {
                Text("This session isn't recorded (owner host shells are only recorded when \"Also record owner sessions\" is on).")
                    .foregroundStyle(.secondary)
                Spacer()
            } else {
                if let error { Text(error).font(.caption).foregroundStyle(.red) }
                CommandsList(commands: commands)
                    .frame(minHeight: 260)
            }
        }
        .padding(16)
        .frame(width: 620, height: 440)
        .task {
            guard let path = session.meta.recording else { return }
            while !Task.isCancelled {
                do {
                    commands = try await model.client.commands(path: path)
                    updated = Date()
                    error = nil
                } catch {
                    // The session may have just ended (recording renamed to .gz); keep what we have.
                    self.error = "Last update failed: \(error.localizedDescription)"
                }
                try? await Task.sleep(nanoseconds: 2_000_000_000)
            }
        }
    }
}
