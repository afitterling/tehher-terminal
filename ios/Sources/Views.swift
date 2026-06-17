import SwiftUI

/// Screen 1: the list of agents discovered on the LAN.
struct RootView: View {
    @StateObject private var discovery = Discovery()

    var body: some View {
        NavigationStack {
            List(discovery.machines) { machine in
                NavigationLink(value: machine) {
                    Label(machine.name, systemImage: icon(for: machine.os))
                }
            }
            .navigationTitle("Terminals")
            .overlay {
                if discovery.machines.isEmpty {
                    ContentUnavailableView(
                        "Searching the network…",
                        systemImage: "antenna.radiowaves.left.and.right",
                        description: Text("Make sure the agent is running on the same Wi-Fi.")
                    )
                }
            }
            .navigationDestination(for: DiscoveredMachine.self) { machine in
                MachineView(machine: machine)
            }
        }
        .onAppear { discovery.start() }
        .onDisappear { discovery.stop() }
    }

    private func icon(for os: String?) -> String {
        switch os {
        case "darwin": return "laptopcomputer"
        case "linux": return "server.rack"
        default: return "desktopcomputer"
        }
    }
}

/// Screen 2: per-machine — pairing, then session list.
struct MachineView: View {
    let machine: DiscoveredMachine
    @StateObject private var conn: AgentConnection
    @State private var code = ""

    init(machine: DiscoveredMachine) {
        self.machine = machine
        _conn = StateObject(wrappedValue: AgentConnection(machine: machine))
    }

    var body: some View {
        Group {
            switch conn.phase {
            case .connecting:
                ProgressView("Connecting…")
            case .needPairing:
                pairingForm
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
        .navigationTitle(machine.name)
        .navigationDestination(item: $conn.activeSessionID) { sessionID in
            TerminalScreen(connection: conn, sessionID: sessionID)
        }
        // connect() is idempotent; the connection is torn down in
        // AgentConnection.deinit when this view is popped — NOT on .onDisappear,
        // which also fires when we push the terminal screen on top and would
        // otherwise kill the very session we just opened.
        .onAppear { conn.connect() }
    }

    private var pairingForm: some View {
        VStack(spacing: 20) {
            Image(systemName: "lock.shield")
                .font(.system(size: 48))
                .foregroundStyle(.tint)
            Text("Enter the pairing code shown in the agent's terminal on \(machine.name).")
                .multilineTextAlignment(.center)
            TextField("000000", text: $code)
                .keyboardType(.numberPad)
                .multilineTextAlignment(.center)
                .font(.largeTitle.monospaced())
            Button("Pair") { conn.pair(code: code) }
                .buttonStyle(.borderedProminent)
                .disabled(code.count != 6)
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
                        Label("\(session.title)  (\(session.id))", systemImage: "terminal")
                    }
                }
            }
            Button {
                conn.createSession()
            } label: {
                Label("New Terminal", systemImage: "plus.circle.fill")
            }
        }
        .onAppear { conn.listSessions() }
    }
}
