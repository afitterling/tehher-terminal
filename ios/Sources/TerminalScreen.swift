import SwiftUI
import SwiftTerm

/// A compact, roomy key bar shown above the normal keyboard. SwiftTerm's default
/// accessory uses tiny icons (and a toggle to a busy F-key keyboard); this
/// replaces it with a handful of large, labelled keys — including a real Ctrl
/// modifier that applies to the next key typed on the normal keyboard.
final class KeyAccessory: UIInputView {
    weak var terminalView: TerminalView?
    private let onKey: ([UInt8]) -> Void
    private let onClear: () -> Void
    private let onClose: () -> Void
    private var ctrlButton: UIButton?

    init(onKey: @escaping ([UInt8]) -> Void,
         onClear: @escaping () -> Void,
         onClose: @escaping () -> Void) {
        self.onKey = onKey
        self.onClear = onClear
        self.onClose = onClose
        super.init(frame: CGRect(x: 0, y: 0, width: 0, height: 54), inputViewStyle: .keyboard)
        allowsSelfSizing = true
        translatesAutoresizingMaskIntoConstraints = false

        let stack = UIStackView()
        stack.axis = .horizontal
        stack.spacing = 8
        stack.isLayoutMarginsRelativeArrangement = true
        stack.directionalLayoutMargins = .init(top: 6, leading: 12, bottom: 6, trailing: 12)
        stack.translatesAutoresizingMaskIntoConstraints = false

        // ⌘ — app-level shortcuts (handled by the app, not sent to the shell).
        let cmd = makeButton("⌘")
        cmd.showsMenuAsPrimaryAction = true
        cmd.menu = UIMenu(children: [
            UIAction(title: "Clear screen", image: UIImage(systemName: "clear")) { [weak self] _ in
                self?.onClear()
            },
            UIAction(title: "Close session", image: UIImage(systemName: "xmark.circle"), attributes: .destructive) { [weak self] _ in
                self?.onClose()
            },
        ])
        stack.addArrangedSubview(cmd)

        // Ctrl is a sticky modifier applied to the next keystroke.
        let ctrl = makeButton("ctrl")
        ctrl.addAction(UIAction { [weak self] _ in self?.toggleCtrl() }, for: .touchUpInside)
        ctrlButton = ctrl
        stack.addArrangedSubview(ctrl)

        // The rest send raw bytes straight to the PTY.
        let keys: [(String, [UInt8])] = [
            ("esc", [0x1b]),
            ("tab", [0x09]),
            ("←", [0x1b, 0x5b, 0x44]),
            ("↑", [0x1b, 0x5b, 0x41]),
            ("↓", [0x1b, 0x5b, 0x42]),
            ("→", [0x1b, 0x5b, 0x43]),
            ("~", [0x7e]),
            ("|", [0x7c]),
            ("/", [0x2f]),
            ("-", [0x2d]),
        ]
        for (label, bytes) in keys {
            let b = makeButton(label)
            b.addAction(UIAction { [weak self] _ in
                UIImpactFeedbackGenerator(style: .light).impactOccurred()
                self?.onKey(bytes)
            }, for: .touchUpInside)
            stack.addArrangedSubview(b)
        }

        let scroll = UIScrollView()
        scroll.showsHorizontalScrollIndicator = false
        scroll.alwaysBounceHorizontal = true
        scroll.translatesAutoresizingMaskIntoConstraints = false
        scroll.addSubview(stack)
        addSubview(scroll)

        NSLayoutConstraint.activate([
            scroll.leadingAnchor.constraint(equalTo: leadingAnchor),
            scroll.trailingAnchor.constraint(equalTo: trailingAnchor),
            scroll.topAnchor.constraint(equalTo: topAnchor),
            scroll.bottomAnchor.constraint(equalTo: bottomAnchor),
            stack.leadingAnchor.constraint(equalTo: scroll.contentLayoutGuide.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: scroll.contentLayoutGuide.trailingAnchor),
            stack.topAnchor.constraint(equalTo: scroll.contentLayoutGuide.topAnchor),
            stack.bottomAnchor.constraint(equalTo: scroll.contentLayoutGuide.bottomAnchor),
            stack.heightAnchor.constraint(equalTo: scroll.frameLayoutGuide.heightAnchor),
        ])

        // SwiftTerm clears controlModifier after it consumes one keystroke; keep
        // our button's highlight in sync.
        NotificationCenter.default.addObserver(
            forName: Notification.Name("SwiftTerm.TerminalView.controlModifierReset"),
            object: nil, queue: .main
        ) { [weak self] _ in self?.setCtrl(false) }
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    override var intrinsicContentSize: CGSize { CGSize(width: UIView.noIntrinsicMetric, height: 54) }

    private func makeButton(_ title: String) -> UIButton {
        let b = UIButton(type: .system)
        b.setTitle(title, for: .normal)
        b.titleLabel?.font = .systemFont(ofSize: 19, weight: .semibold)
        b.backgroundColor = .tertiarySystemBackground
        b.setTitleColor(.label, for: .normal)
        b.layer.cornerRadius = 9
        b.layer.borderWidth = 1
        b.layer.borderColor = UIColor.separator.cgColor
        b.widthAnchor.constraint(greaterThanOrEqualToConstant: 50).isActive = true
        b.heightAnchor.constraint(equalToConstant: 42).isActive = true
        b.contentEdgeInsets = .init(top: 0, left: 12, bottom: 0, right: 12)
        return b
    }

    private func toggleCtrl() {
        guard let tv = terminalView else { return }
        tv.controlModifier.toggle()
        setCtrl(tv.controlModifier)
        UIImpactFeedbackGenerator(style: .light).impactOccurred()
    }

    private func setCtrl(_ on: Bool) {
        terminalView?.controlModifier = on
        ctrlButton?.backgroundColor = on ? .systemBlue : .tertiarySystemBackground
        ctrlButton?.setTitleColor(on ? .white : .label, for: .normal)
    }
}

/// Bridges SwiftTerm's UIKit `TerminalView` into SwiftUI: incoming PTY bytes
/// are fed to the emulator; keystrokes and resizes are sent back to the agent.
struct TerminalContainer: UIViewRepresentable {
    let connection: AgentConnection
    let sessionID: String

    func makeCoordinator() -> Coordinator {
        Coordinator(connection: connection, sessionID: sessionID)
    }

    func makeUIView(context: Context) -> TerminalView {
        let tv = TerminalView(frame: .zero)
        tv.terminalDelegate = context.coordinator
        tv.inputView = nil // use the normal iOS keyboard, not SwiftTerm's F-key one
        // Pin an explicit integer-metric monospaced font. A fractional cell width
        // makes glyphs drift across a line and accumulate into the overlapping
        // garble seen with heavy TUIs like Claude Code.
        tv.font = UIFont.monospacedSystemFont(ofSize: 13, weight: .regular)
        // Route this session's PTY output into the emulator.
        connection.onData = { [weak tv] id, bytes in
            guard id == sessionID, let tv else { return }
            tv.feed(byteArray: ArraySlice(bytes))
        }
        // Swap SwiftTerm's small icon bar for our roomy bar with a real Ctrl.
        let id = sessionID
        let bar = KeyAccessory(onKey: { bytes in
            MainActor.assumeIsolated {
                connection.sendInput(id: id, bytes: ArraySlice(bytes))
            }
        }, onClear: {
            // Ctrl-L: shells and TUIs redraw cleanly, keeping display in sync.
            MainActor.assumeIsolated {
                connection.sendInput(id: id, bytes: ArraySlice([0x0c]))
            }
        }, onClose: {
            MainActor.assumeIsolated {
                connection.close(id: id)
                connection.activeSessionID = nil
            }
        })
        bar.terminalView = tv
        tv.inputAccessoryView = bar
        // Raise the soft keyboard: the terminal is the active input surface, so
        // it must become first responder once it's in the window hierarchy.
        DispatchQueue.main.async { _ = tv.becomeFirstResponder() }
        return tv
    }

    func updateUIView(_ uiView: TerminalView, context: Context) {
        if !uiView.isFirstResponder {
            _ = uiView.becomeFirstResponder()
        }
    }

    final class Coordinator: NSObject, TerminalViewDelegate {
        let connection: AgentConnection
        let sessionID: String
        private var lastCols = 0
        private var lastRows = 0

        init(connection: AgentConnection, sessionID: String) {
            self.connection = connection
            self.sessionID = sessionID
        }

        /// Push a resize to the agent only when the grid actually changed, so the
        /// delegate callback and the updateUIView safety net don't double-send.
        func syncSize(cols: Int, rows: Int) {
            guard cols > 0, rows > 0, cols != lastCols || rows != lastRows else { return }
            lastCols = cols
            lastRows = rows
            MainActor.assumeIsolated {
                connection.resize(id: sessionID, cols: cols, rows: rows)
            }
        }

        // SwiftTerm invokes these delegate callbacks on the main thread, so we
        // can safely assume MainActor isolation to reach the connection.
        func send(source: TerminalView, data: ArraySlice<UInt8>) {
            MainActor.assumeIsolated {
                connection.sendInput(id: sessionID, bytes: data)
            }
        }

        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) {
            syncSize(cols: newCols, rows: newRows)
        }

        // Remaining delegate methods are unused but required by the protocol.
        func scrolled(source: TerminalView, position: Double) {}
        func setTerminalTitle(source: TerminalView, title: String) {}
        func clipboardCopy(source: TerminalView, content: Data) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func requestOpenLink(source: TerminalView, link: String, params: [String: String]) {}
        func bell(source: TerminalView) {}
        func iTermContent(source: TerminalView, content: ArraySlice<UInt8>) {}
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    }
}

struct TerminalScreen: View {
    @ObservedObject var connection: AgentConnection
    let sessionID: String
    @State private var showRename = false
    @State private var draftName = ""

    var body: some View {
        // NOTE: do not ignore the bottom safe area. The keyboard inset must
        // shrink the terminal to the visible region so SwiftTerm reports the
        // right row count — otherwise full-screen TUIs (e.g. Claude Code) draw
        // rows behind the keyboard and the visible area looks distorted.
        TerminalContainer(connection: connection, sessionID: sessionID)
            // DIAGNOSTIC overlay: shows the live negotiated grid size so we can
            // tell whether the distortion is a sizing or a rendering problem.
            // Guest sessions are always recorded by the host; say so, always.
            .overlay(alignment: .topLeading) {
                if connection.isGuest {
                    Text("● Recorded")
                        .font(.system(size: 11, weight: .bold))
                        .padding(.horizontal, 6).padding(.vertical, 3)
                        .background(.red.opacity(0.85), in: Capsule())
                        .foregroundStyle(.white)
                        .padding(8)
                        .accessibilityLabel("This session is recorded")
                }
            }
            .overlay(alignment: .topTrailing) {
                Text(connection.negotiatedSize)
                    .font(.system(size: 11, weight: .bold, design: .monospaced))
                    .padding(.horizontal, 6).padding(.vertical, 3)
                    .background(.yellow.opacity(0.85), in: Capsule())
                    .foregroundStyle(.black)
                    .padding(8)
            }
            .navigationTitle(connection.displayName(for: sessionID))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        draftName = connection.displayName(for: sessionID)
                        showRename = true
                    } label: {
                        Image(systemName: "pencil")
                    }
                    .accessibilityLabel("Rename session")
                }
            }
            .alert("Rename session", isPresented: $showRename) {
                TextField("Name", text: $draftName)
                Button("Save") { connection.rename(id: sessionID, to: draftName) }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text("Give this terminal a memorable name.")
            }
    }
}
