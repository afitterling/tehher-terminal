import SwiftUI
import AppKit
import SwiftTerm

struct ReplayTarget: Identifiable, Equatable {
    let path: String
    let title: String
    /// Position to jump to after loading (e.g. a command's time).
    var startAt: Double? = nil
    var id: String { path }
}

/// A parsed asciicast v2 recording (header line + `[time, kind, data]` events).
struct Asciicast {
    struct Event {
        let time: Double
        let kind: String // "o" output, "i" input, "r" resize ("COLSxROWS")
        let data: String
    }

    var width = 80
    var height = 24
    var title = ""
    var events: [Event] = []

    var duration: Double { events.last?.time ?? 0 }
    var inputs: [Event] { events.filter { $0.kind == "i" } }

    init(data: Data) throws {
        let text = String(decoding: data, as: UTF8.self)
        var lines = text.split(separator: "\n", omittingEmptySubsequences: true).makeIterator()
        guard let head = lines.next(),
              let hdr = try JSONSerialization.jsonObject(with: Data(head.utf8)) as? [String: Any],
              (hdr["version"] as? Int) == 2 else {
            throw NSError(domain: "Asciicast", code: 1, userInfo: [NSLocalizedDescriptionKey: "not an asciicast v2 recording"])
        }
        width = hdr["width"] as? Int ?? 80
        height = hdr["height"] as? Int ?? 24
        title = hdr["title"] as? String ?? ""
        while let line = lines.next() {
            guard let arr = try? JSONSerialization.jsonObject(with: Data(line.utf8)) as? [Any], arr.count >= 3,
                  let t = (arr[0] as? NSNumber)?.doubleValue, let k = arr[1] as? String, let d = arr[2] as? String
            else { continue }
            events.append(Event(time: t, kind: k, data: d))
        }
    }
}

/// Plays a session recording into a SwiftTerm terminal: play/pause, speed,
/// scrubber, and a side list of everything the user typed.
struct ReplayView: View {
    let target: ReplayTarget
    @EnvironmentObject var model: AppModel
    @Environment(\.dismiss) private var dismiss
    @StateObject private var player = ReplayPlayer()
    @State private var error: String?
    @State private var sideTab = SideTab.commands

    enum SideTab: String, CaseIterable, Identifiable {
        case commands = "Commands"
        case keystrokes = "Keystrokes"
        var id: String { rawValue }
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text(target.title).font(.headline)
                Spacer()
                Button("Done") { dismiss() }.keyboardShortcut(.cancelAction)
            }
            .padding(12)
            if let error {
                Text(error).foregroundStyle(.red).padding()
                Spacer()
            } else if player.cast == nil {
                ProgressView("Loading recording…").frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                HSplitView {
                    ReplayTerminal(player: player)
                        .frame(minWidth: 520, minHeight: 320)
                    sidePanel.frame(minWidth: 240, idealWidth: 300)
                }
                controls.padding(12)
            }
        }
        .frame(minWidth: 860, minHeight: 560)
        .task {
            do {
                let data = try await model.client.recording(path: target.path)
                player.load(try Asciicast(data: data))
                if let t = target.startAt { player.seek(to: t) }
            } catch {
                self.error = "Can't load recording: \(error.localizedDescription)"
            }
        }
        .onDisappear { player.pause() }
    }

    private var controls: some View {
        HStack {
            Button { player.playing ? player.pause() : player.play() } label: {
                Image(systemName: player.playing ? "pause.fill" : "play.fill").frame(width: 20)
            }
            .keyboardShortcut(.space, modifiers: [])
            Picker("", selection: $player.speed) {
                Text("1×").tag(1.0)
                Text("2×").tag(2.0)
                Text("8×").tag(8.0)
            }
            .pickerStyle(.segmented)
            .frame(width: 130)
            Slider(value: Binding(get: { player.position }, set: { player.seek(to: $0) }),
                   in: 0...max(player.cast?.duration ?? 1, 0.001))
            Text("\(Fmt.duration(player.position)) / \(Fmt.duration(player.cast?.duration ?? 0))")
                .font(.system(.caption, design: .monospaced))
                .frame(width: 110, alignment: .trailing)
        }
    }

    private var sidePanel: some View {
        VStack(alignment: .leading, spacing: 0) {
            Picker("", selection: $sideTab) {
                ForEach(SideTab.allCases) { t in Text(t.rawValue).tag(t) }
            }
            .pickerStyle(.segmented)
            .labelsHidden()
            .padding(8)
            switch sideTab {
            case .commands:
                RecordingCommands(path: target.path) { c in player.seek(to: c.at) }
            case .keystrokes:
                inputList
            }
        }
    }

    private var inputList: some View {
        VStack(alignment: .leading, spacing: 0) {
            Text("Raw typed input").font(.caption).foregroundStyle(.secondary).padding(8)
            List(Array((player.cast?.inputs ?? []).enumerated()), id: \.offset) { _, e in
                Button {
                    player.seek(to: e.time)
                } label: {
                    HStack(alignment: .top) {
                        Text(Fmt.duration(e.time)).font(.system(.caption2, design: .monospaced))
                            .foregroundStyle(.secondary).frame(width: 50, alignment: .leading)
                        Text(visible(e.data)).font(.system(.caption, design: .monospaced))
                    }
                }
                .buttonStyle(.plain)
            }
        }
    }

    /// Makes control characters readable (⏎ for Enter, ^C, …).
    private func visible(_ s: String) -> String {
        var out = ""
        for u in s.unicodeScalars {
            switch u.value {
            case 13, 10: out += "⏎"
            case 9: out += "⇥"
            case 127: out += "⌫"
            case 27: out += "⎋"
            case 0..<32: out += "^" + String(UnicodeScalar(u.value + 64)!)
            default: out.unicodeScalars.append(u)
            }
        }
        return out
    }
}

/// Drives playback: advances a virtual clock and feeds output events.
@MainActor
final class ReplayPlayer: ObservableObject {
    @Published private(set) var cast: Asciicast?
    @Published private(set) var playing = false
    @Published private(set) var position: Double = 0
    @Published var speed: Double = 1

    weak var terminal: TerminalView?
    private var next = 0
    private var timer: Timer?

    func load(_ c: Asciicast) {
        cast = c
        seek(to: 0)
    }

    func attach(_ view: TerminalView) {
        terminal = view
        seek(to: position)
    }

    func play() {
        guard let cast else { return }
        if position >= cast.duration { seek(to: 0) }
        playing = true
        timer?.invalidate()
        var last = Date()
        timer = Timer.scheduledTimer(withTimeInterval: 1.0 / 30, repeats: true) { [weak self] _ in
            Task { @MainActor in
                guard let self else { return }
                let now = Date()
                self.advance(to: self.position + now.timeIntervalSince(last) * self.speed)
                last = now
            }
        }
    }

    func pause() {
        playing = false
        timer?.invalidate()
        timer = nil
    }

    /// Resets the terminal and replays everything up to time t.
    func seek(to t: Double) {
        guard let cast else { return }
        next = 0
        position = 0
        if let term = terminal {
            term.getTerminal().resetToInitialState()
            term.getTerminal().resize(cols: cast.width, rows: cast.height)
        }
        advance(to: t)
    }

    private func advance(to t: Double) {
        guard let cast else { return }
        var batch = ""
        while next < cast.events.count, cast.events[next].time <= t {
            let e = cast.events[next]
            switch e.kind {
            case "o":
                batch += e.data
            case "r":
                let parts = e.data.split(separator: "x").compactMap { Int($0) }
                if parts.count == 2 {
                    flush(&batch)
                    terminal?.getTerminal().resize(cols: parts[0], rows: parts[1])
                }
            default:
                break
            }
            next += 1
        }
        flush(&batch)
        position = min(t, cast.duration)
        if next >= cast.events.count && playing { pause() }
    }

    private func flush(_ batch: inout String) {
        if !batch.isEmpty {
            terminal?.feed(text: batch)
            batch = ""
        }
    }
}

/// SwiftTerm's AppKit terminal view, read-only (keystrokes are ignored).
struct ReplayTerminal: NSViewRepresentable {
    let player: ReplayPlayer

    func makeNSView(context: Context) -> TerminalView {
        let view = TerminalView(frame: NSRect(x: 0, y: 0, width: 800, height: 480))
        view.terminalDelegate = context.coordinator
        view.font = NSFont.monospacedSystemFont(ofSize: 12, weight: .regular)
        DispatchQueue.main.async { player.attach(view) }
        return view
    }

    func updateNSView(_ nsView: TerminalView, context: Context) {}

    func makeCoordinator() -> Coordinator { Coordinator() }

    final class Coordinator: NSObject, TerminalViewDelegate {
        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {}
        func setTerminalTitle(source: TerminalView, title: String) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func send(source: TerminalView, data: ArraySlice<UInt8>) {} // replay: never send input
        func scrolled(source: TerminalView, position: Double) {}
        func clipboardCopy(source: TerminalView, content: Data) {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setData(content, forType: .string)
        }
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    }
}
