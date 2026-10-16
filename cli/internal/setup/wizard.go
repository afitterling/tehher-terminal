package setup

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	qrcode "github.com/skip2/go-qrcode"
)

// fieldKind says how a field is edited.
type fieldKind int

const (
	kindText    fieldKind = iota // free text / number
	kindBool                     // toggled with space/enter
	kindList                     // comma-separated
	kindDir                      // one folder; ctrl+o opens the browser
	kindDirList                  // list of folders; ctrl+o adds one
)

type field struct {
	label string
	key   string
	kind  fieldKind
	help  string
}

type step struct {
	title  string
	intro  string
	fields []field
}

// The wizard steps (spec 10 "Setup wizard"). Welcome, Pair and Summary have
// no fields and are drawn specially.
var steps = []step{
	{title: "Welcome", intro: "This sets up termctl-agent on this machine: folders, network, sandboxes,\n" +
		"logging, remote access and pairing. Nothing is saved until the Summary step.\n" +
		"The agent is LAN-only by default; finishing without changes gives a working, secure setup."},
	{title: "Folders", intro: "Where owner shells start, and which folders the phone may pick as a start folder.\n" +
		"A start folder is not a jail: owner shells run as your user and can cd anywhere.\n" +
		"Use a space (sandbox) to confine a session.",
		fields: []field{
			{"Start folder", "ownerStartDir", kindDir, "working directory for new owner shells"},
			{"Allowed folders", "allowedDirs", kindDirList, "folders the phone may choose from (ctrl+o adds, ctrl+x removes last)"},
		}},
	{title: "Network", intro: "The TLS WebSocket the apps connect to. Changing these needs an agent restart.",
		fields: []field{
			{"Port", "port", kindText, "default 7681"},
			{"Bind address", "bind", kindText, "empty = all interfaces, or one IP (e.g. your LAN address)"},
		}},
	{title: "Sandboxes", intro: "Guest spaces run in Podman containers. Actions: [s] start podman machine  [i] build space image",
		fields: []field{
			{"Sandbox folder", "sandboxRoot", kindDir, "each space's home lives at <folder>/<space>/home"},
			{"Shared paths", "sharedPaths", kindList, "host paths the podman machine can see (comma-separated)"},
			{"Podman connection", "podmanConnection", kindText, "podman system connection name"},
			{"Guest access enabled", "guestsEnabled", kindBool, "kill switch for all guest logins"},
		}},
	{title: "Logging", intro: "The hash-chained audit log and session recordings.",
		fields: []field{
			{"Audit folder", "auditDir", kindDir, "empty = the agent's config folder (restart needed)"},
			{"Retention (days)", "retentionDays", kindText, "0 = keep forever"},
			{"Record owner sessions", "recordOwnerSessions", kindBool, "guest sessions are always recorded"},
		}},
	{title: "Remote", intro: "Reach this machine from outside the LAN through the termctl relay.\n" +
		"The relay only forwards end-to-end TLS; clients pin this agent's fingerprint. Off by default.",
		fields: []field{
			{"Reachable from anywhere", "relayEnabled", kindBool, "restart needed"},
			{"Relay URL", "relayURL", kindText, "wss://…"},
		}},
	{title: "Pair a phone", intro: "Scan the QR code with the termctl app, or enter the code. [n] new pairing code"},
	{title: "Summary", intro: "Review, then press enter to validate and save."},
}

const (
	stepWelcome = 0
	stepPair    = 6
	stepSummary = 7
)

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	dimStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("9"))
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("14"))
)

// Messages from async work.
type (
	statusMsg struct{ st Status }
	healthMsg struct{ h Health }
	actionMsg struct {
		text string
		err  error
	}
	pairingMsg struct {
		st  Status
		err error
	}
	dirMsg struct {
		d         DirList
		supported bool
		err       error
	}
	validateMsg struct {
		v         Validation
		supported bool
		err       error
	}
	saveMsg struct {
		restart bool
		err     error
	}
	tickMsg time.Time
)

type browser struct {
	open    bool
	list    DirList
	cursor  int
	hidden  bool
	target  field
	err     string
	missing bool // agent has no /v1/fs/list
}

type model struct {
	c    *Client
	ctx  context.Context
	orig Settings
	s    Settings

	step   int
	focus  int
	inputs []textinput.Model

	status Status
	health *Health
	busy   string
	note   string

	br        browser
	errs      map[string]string // field key -> validation error
	validated bool
	saved     bool
	restart   bool
	quitting  bool
	width     int
}

// RunWizard runs the interactive setup against the agent at c.
func RunWizard(c *Client) error {
	ctx := context.Background()
	s, err := c.Settings(ctx)
	if err != nil {
		return err
	}
	st, err := c.Status(ctx)
	if err != nil {
		return err
	}
	m := &model{c: c, ctx: ctx, orig: s, s: Clone(s), status: st, errs: map[string]string{}}
	m.enterStep(stepWelcome)
	_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
	if err == nil && m.saved {
		fmt.Println(okStyle.Render("Settings saved."))
		if m.restart {
			fmt.Println("Restart the agent to apply network, audit folder or relay changes.")
		}
	} else if err == nil {
		fmt.Println("Setup cancelled; nothing was saved.")
	}
	return err
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.fetchHealth(), tick())
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) fetchHealth() tea.Cmd {
	return func() tea.Msg {
		h, _ := m.c.Podman(m.ctx)
		return healthMsg{h}
	}
}

// enterStep builds the inputs for a step from the working settings.
func (m *model) enterStep(i int) {
	m.commit()
	m.step, m.focus, m.note = i, 0, ""
	m.inputs = nil
	for _, f := range steps[i].fields {
		ti := textinput.New()
		ti.Prompt = ""
		ti.CharLimit = 1024
		ti.Width = 60
		v, _ := Get(m.s, f.key)
		ti.SetValue(Format(v))
		m.inputs = append(m.inputs, ti)
	}
	m.focusInput()
}

func (m *model) focusInput() {
	for i := range m.inputs {
		if i == m.focus && steps[m.step].fields[i].kind != kindBool {
			m.inputs[i].Focus()
		} else {
			m.inputs[i].Blur()
		}
	}
}

// commit writes the current step's inputs back into the working settings.
func (m *model) commit() {
	if m.inputs == nil {
		return
	}
	for i, f := range steps[m.step].fields {
		if f.kind == kindBool {
			continue
		}
		val := strings.TrimSpace(m.inputs[i].Value())
		if _, exists := Get(m.s, f.key); !exists && val == "" {
			continue // key unknown to this agent and left empty: don't send it
		}
		if f.kind == kindDir || f.kind == kindText {
			if cur, ok := Get(m.s, f.key); ok && Format(cur) == val {
				continue
			}
		}
		if err := Set(m.s, f.key, val); err != nil {
			m.errs[f.key] = err.Error()
		} else {
			delete(m.errs, f.key)
		}
	}
	m.validated = false
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case tickMsg:
		return m, tick()
	case statusMsg:
		m.status = msg.st
	case healthMsg:
		m.health = &msg.h
	case actionMsg:
		m.busy = ""
		if msg.err != nil {
			m.note = errStyle.Render(msg.err.Error())
		} else {
			m.note = okStyle.Render(msg.text)
		}
		return m, m.fetchHealth()
	case pairingMsg:
		m.busy = ""
		if msg.err != nil {
			m.note = errStyle.Render(msg.err.Error())
		} else {
			m.status = msg.st
		}
	case dirMsg:
		if !msg.supported {
			m.br.open, m.br.missing = false, true
			m.note = "This agent has no folder browser; type the path instead."
			return m, nil
		}
		if msg.err != nil {
			m.br.err = msg.err.Error()
			return m, nil
		}
		m.br.list, m.br.cursor, m.br.err = msg.d, 0, ""
	case validateMsg:
		m.busy = ""
		m.errs = map[string]string{}
		if msg.err != nil {
			m.note = errStyle.Render(msg.err.Error())
			return m, nil
		}
		for _, e := range msg.v.Errors {
			m.errs[e.Field] = e.Message
		}
		if !msg.v.OK {
			m.note = errStyle.Render(fmt.Sprintf("%d problem(s); fix them and press enter again.", len(msg.v.Errors)))
			return m, nil
		}
		if !msg.supported {
			m.note = dimStyle.Render("(agent has no validate endpoint; saving directly)")
		}
		m.validated = true
		m.busy = "saving…"
		return m, m.save()
	case saveMsg:
		m.busy = ""
		if msg.err != nil {
			m.validated = false
			m.note = errStyle.Render("Save failed: " + msg.err.Error())
			return m, nil
		}
		m.saved, m.restart = true, msg.restart
		return m, tea.Quit
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if k.String() == "ctrl+c" {
		m.quitting = true
		return m, tea.Quit
	}
	if m.br.open {
		return m.browserKey(k)
	}
	fields := steps[m.step].fields
	switch k.String() {
	case "esc":
		m.quitting = true
		return m, tea.Quit
	case "pgdown", "ctrl+n":
		return m, m.next()
	case "pgup", "ctrl+p":
		if m.step > 0 {
			m.enterStep(m.step - 1)
		}
		return m, nil
	case "tab", "down":
		if len(fields) > 0 {
			m.commit()
			m.focus = (m.focus + 1) % len(fields)
			m.focusInput()
		}
		return m, nil
	case "shift+tab", "up":
		if len(fields) > 0 {
			m.commit()
			m.focus = (m.focus + len(fields) - 1) % len(fields)
			m.focusInput()
		}
		return m, nil
	case "enter":
		if len(fields) > 0 && fields[m.focus].kind == kindBool {
			m.toggle(fields[m.focus])
			return m, nil
		}
		if m.step == stepSummary {
			m.commit()
			m.busy = "validating…"
			return m, m.validate()
		}
		if len(fields) == 0 || m.focus == len(fields)-1 {
			return m, m.next()
		}
		m.commit()
		m.focus++
		m.focusInput()
		return m, nil
	case " ":
		if len(fields) > 0 && fields[m.focus].kind == kindBool {
			m.toggle(fields[m.focus])
			return m, nil
		}
	case "ctrl+o":
		if len(fields) > 0 && (fields[m.focus].kind == kindDir || fields[m.focus].kind == kindDirList) {
			return m, m.openBrowser(fields[m.focus])
		}
	case "ctrl+x":
		if len(fields) > 0 && fields[m.focus].kind == kindDirList {
			list := splitList(m.inputs[m.focus].Value())
			if len(list) > 0 {
				list = list[:len(list)-1]
			}
			m.inputs[m.focus].SetValue(Format(list))
			return m, nil
		}
	}
	// Step actions (only when not typing into a text field).
	typing := len(fields) > 0 && fields[m.focus].kind != kindBool
	if !typing {
		switch {
		case m.step == 3 && k.String() == "s":
			m.busy = "starting podman machine…"
			return m, func() tea.Msg {
				_, err := m.c.StartMachine(m.ctx)
				return actionMsg{"podman machine is running", err}
			}
		case m.step == 3 && k.String() == "i":
			m.busy = "building the space image (this can take minutes)…"
			return m, func() tea.Msg {
				out, err := m.c.BuildImage(m.ctx)
				return actionMsg{"space image built\n" + lastLines(out, 3), err}
			}
		case m.step == stepPair && k.String() == "n":
			m.busy = "opening a pairing window…"
			return m, func() tea.Msg {
				st, err := m.c.OpenPairing(m.ctx)
				return pairingMsg{st, err}
			}
		}
	}
	if len(m.inputs) > 0 && fields[m.focus].kind != kindBool {
		var cmd tea.Cmd
		m.inputs[m.focus], cmd = m.inputs[m.focus].Update(k)
		return m, cmd
	}
	return m, nil
}

func (m *model) next() tea.Cmd {
	if m.step < len(steps)-1 {
		m.enterStep(m.step + 1)
		if m.step == stepPair || m.step == 5 {
			return func() tea.Msg {
				st, _ := m.c.Status(m.ctx)
				return statusMsg{st}
			}
		}
	}
	return nil
}

func (m *model) toggle(f field) {
	v, _ := Get(m.s, f.key)
	b, _ := v.(bool)
	_ = Set(m.s, f.key, fmt.Sprint(!b))
	m.validated = false
}

func (m *model) openBrowser(f field) tea.Cmd {
	if m.br.missing {
		m.note = "This agent has no folder browser; type the path instead."
		return nil
	}
	start := strings.TrimSpace(m.inputs[m.focus].Value())
	if f.kind == kindDirList {
		list := splitList(start)
		start = ""
		if len(list) > 0 {
			start = Format(list[len(list)-1])
		}
	}
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	m.br = browser{open: true, target: f, hidden: m.br.hidden}
	return m.listDir(start)
}

func (m *model) listDir(path string) tea.Cmd {
	hidden := m.br.hidden
	return func() tea.Msg {
		d, ok, err := m.c.ListDir(m.ctx, path, hidden)
		return dirMsg{d, ok, err}
	}
}

func (m *model) browserKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.br.list.Entries)
	switch k.String() {
	case "esc", "q":
		m.br.open = false
	case "up", "k":
		if m.br.cursor > 0 {
			m.br.cursor--
		}
	case "down", "j":
		if m.br.cursor < n-1 {
			m.br.cursor++
		}
	case "enter", "right", "l":
		if n > 0 {
			return m, m.listDir(m.br.list.Entries[m.br.cursor].Path)
		}
	case "backspace", "left", "h":
		if m.br.list.Parent != "" {
			return m, m.listDir(m.br.list.Parent)
		}
	case ".":
		m.br.hidden = !m.br.hidden
		return m, m.listDir(m.br.list.Path)
	case " ", "s":
		// Choose the highlighted folder (or the current one if empty).
		pick := m.br.list.Path
		if n > 0 && k.String() == " " {
			pick = m.br.list.Entries[m.br.cursor].Path
		}
		if m.br.target.kind == kindDirList {
			list := splitList(m.inputs[m.focus].Value())
			list = append(list, pick)
			m.inputs[m.focus].SetValue(Format(list))
		} else {
			m.inputs[m.focus].SetValue(pick)
		}
		m.br.open = false
	}
	return m, nil
}

func (m *model) validate() tea.Cmd {
	s := Clone(m.s)
	return func() tea.Msg {
		v, ok, err := m.c.Validate(m.ctx, s)
		return validateMsg{v, ok, err}
	}
}

func (m *model) save() tea.Cmd {
	s := Clone(m.s)
	return func() tea.Msg {
		restart, err := m.c.PutSettings(m.ctx, s)
		return saveMsg{restart, err}
	}
}

// ---- view

func (m *model) View() string {
	if m.quitting {
		return ""
	}
	var b strings.Builder
	// Progress line.
	for i, st := range steps {
		name := st.title
		if i == m.step {
			name = selStyle.Render("[" + name + "]")
		} else {
			name = dimStyle.Render(name)
		}
		b.WriteString(name + " ")
	}
	b.WriteString("\n\n")
	st := steps[m.step]
	b.WriteString(titleStyle.Render(st.title) + "\n")
	b.WriteString(st.intro + "\n\n")

	if m.br.open {
		b.WriteString(m.browserView())
	} else {
		switch m.step {
		case stepPair:
			b.WriteString(m.pairView())
		case stepSummary:
			b.WriteString(m.summaryView())
		default:
			if m.step == 3 {
				b.WriteString(m.healthView() + "\n")
			}
			if m.step == 5 {
				b.WriteString(m.relayView() + "\n")
			}
			b.WriteString(m.fieldsView())
		}
	}
	if m.busy != "" {
		b.WriteString("\n" + dimStyle.Render("⏳ "+m.busy) + "\n")
	}
	if m.note != "" {
		b.WriteString("\n" + m.note + "\n")
	}
	b.WriteString("\n" + dimStyle.Render(m.helpLine()))
	return b.String()
}

func (m *model) helpLine() string {
	if m.br.open {
		return "↑/↓ move · enter open · ← parent · space choose highlighted · s choose this folder · . hidden · esc cancel"
	}
	h := "tab/↑↓ field · enter next · ctrl+n/ctrl+p step · esc quit without saving"
	fields := steps[m.step].fields
	if len(fields) > 0 {
		switch fields[m.focus].kind {
		case kindBool:
			h = "space toggle · " + h
		case kindDir, kindDirList:
			h = "ctrl+o browse · " + h
		}
	}
	if m.step == stepSummary {
		h = "enter validate & save · " + h
	}
	return h
}

func (m *model) fieldsView() string {
	var b strings.Builder
	for i, f := range steps[m.step].fields {
		cursor := "  "
		label := f.label
		if i == m.focus {
			cursor = selStyle.Render("› ")
			label = selStyle.Render(label)
		}
		var val string
		if f.kind == kindBool {
			v, _ := Get(m.s, f.key)
			if on, _ := v.(bool); on {
				val = okStyle.Render("[x] on")
			} else {
				val = "[ ] off"
			}
		} else {
			val = m.inputs[i].View()
		}
		fmt.Fprintf(&b, "%s%-24s %s\n", cursor, label, val)
		if e, ok := m.errs[f.key]; ok {
			b.WriteString("    " + errStyle.Render("✗ "+e) + "\n")
		} else if i == m.focus {
			b.WriteString("    " + dimStyle.Render(f.help) + "\n")
		}
	}
	return b.String()
}

func (m *model) healthView() string {
	h := m.health
	if h == nil {
		return dimStyle.Render("checking podman…")
	}
	mark := func(ok bool, s string) string {
		if ok {
			return okStyle.Render("✓ " + s)
		}
		return errStyle.Render("✗ " + s)
	}
	parts := []string{
		mark(h.Installed, "podman "+h.Version),
		mark(h.MachineRunning, "machine running"),
		mark(h.ConnectionOK, "connection "+h.Connection),
		mark(h.SpaceImage, "space image"),
	}
	out := strings.Join(parts, "  ")
	if h.Error != "" {
		out += "\n" + errStyle.Render(h.Error)
	}
	return out
}

func (m *model) relayView() string {
	r := m.status.Relay
	if r == nil || !r.Enabled {
		return dimStyle.Render("Relay is not running on the agent right now.")
	}
	state := errStyle.Render("offline")
	if r.Connected {
		state = okStyle.Render("online")
	}
	out := fmt.Sprintf("Relay %s · host id %s · %d client(s)", state, r.HostID, r.Clients)
	if r.LastError != "" {
		out += "\n" + errStyle.Render(r.LastError)
	}
	return out
}

func (m *model) pairView() string {
	st := m.status
	if st.PairingCode == "" || time.Now().After(st.PairingExpires) {
		return "No pairing window is open. Press " + selStyle.Render("n") + " to open one for 10 minutes.\n"
	}
	payload := PairURL(st)
	var b strings.Builder
	if q, err := qrcode.New(payload, qrcode.Low); err == nil {
		b.WriteString(q.ToSmallString(false))
	}
	left := time.Until(st.PairingExpires).Round(time.Second)
	fmt.Fprintf(&b, "\nCode: %s   (expires in %s)\n", selStyle.Render(st.PairingCode), left)
	fmt.Fprintf(&b, "Host: %s:%d\nFingerprint: %s\n", st.Host, st.Port, st.Fingerprint)
	b.WriteString(dimStyle.Render("Check that the fingerprint shown in the app matches before trusting it.") + "\n")
	return b.String()
}

func (m *model) summaryView() string {
	var b strings.Builder
	changed := diff(m.orig, m.s)
	if len(changed) == 0 {
		b.WriteString("No changes.\n")
	} else {
		b.WriteString("Changes:\n")
		for _, c := range changed {
			b.WriteString("  " + c + "\n")
		}
	}
	if len(m.errs) > 0 {
		b.WriteString("\n" + errStyle.Render("Problems:") + "\n")
		for k, e := range m.errs {
			fmt.Fprintf(&b, "  %s: %s  %s\n", k, e, dimStyle.Render("("+stepOf(k)+")"))
		}
	}
	return b.String()
}

// stepOf names the wizard step that edits a settings key.
func stepOf(key string) string {
	for _, st := range steps {
		for _, f := range st.fields {
			if f.key == key || strings.HasPrefix(key, f.key+".") {
				return st.title
			}
		}
	}
	return "set with `termctl setup set`"
}

// diff lists "key: old → new" for every changed leaf.
func diff(a, b Settings) []string {
	av, bv := map[string]string{}, map[string]string{}
	for _, l := range Flatten(a) {
		k, v, _ := strings.Cut(l, " = ")
		av[k] = v
	}
	var out []string
	for _, l := range Flatten(b) {
		k, v, _ := strings.Cut(l, " = ")
		bv[k] = v
		if old, ok := av[k]; !ok || old != v {
			out = append(out, fmt.Sprintf("%s: %q → %q", k, av[k], v))
		}
	}
	return out
}

func (m *model) browserView() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Choose a folder for %s\n%s\n\n", selStyle.Render(m.br.target.label), m.br.list.Path)
	if m.br.err != "" {
		b.WriteString(errStyle.Render(m.br.err) + "\n")
	}
	if len(m.br.list.Entries) == 0 {
		b.WriteString(dimStyle.Render("(no sub-folders)") + "\n")
	}
	// Window the list around the cursor.
	start := max(0, m.br.cursor-10)
	end := min(len(m.br.list.Entries), start+20)
	for i := start; i < end; i++ {
		e := m.br.list.Entries[i]
		if i == m.br.cursor {
			b.WriteString(selStyle.Render("› "+e.Name+"/") + "\n")
		} else {
			b.WriteString("  " + e.Name + "/\n")
		}
	}
	return b.String()
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
