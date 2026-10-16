// Package ptyhost spawns and manages PTY-backed shell sessions.
package ptyhost

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
)

// Recorder receives a copy of everything that crosses a session's PTY.
type Recorder interface {
	Input(p []byte)
	Output(p []byte)
	Resize(cols, rows uint16)
}

// Meta says who a session belongs to (for the admin view and the audit log).
type Meta struct {
	Role      string    `json:"role"`
	Actor     string    `json:"actor"`
	TokenID   string    `json:"tokenId"`
	Space     string    `json:"space,omitempty"`
	IP        string    `json:"ip,omitempty"`
	ConnID    uint64    `json:"-"`
	Recording string    `json:"recording,omitempty"` // in-progress recording path
	Started   time.Time `json:"started"`
}

// Session is one running shell attached to a pseudo-terminal.
type Session struct {
	ID    string
	Title string
	Cols  uint16
	Rows  uint16
	Meta  Meta
	Rec   Recorder // optional

	cmd      *exec.Cmd
	ptmx     *os.File
	lastUsed atomic.Int64 // unix nanos of last input or output
	closeMu  sync.Mutex
	reason   string
}

// Read pulls output from the PTY. Returns io.EOF when the shell exits.
func (s *Session) Read(p []byte) (int, error) {
	n, err := s.ptmx.Read(p)
	if n > 0 {
		s.touch()
		if s.Rec != nil {
			s.Rec.Output(p[:n])
		}
	}
	return n, err
}

// Write sends input (keystrokes) to the PTY.
func (s *Session) Write(p []byte) (int, error) {
	s.touch()
	if s.Rec != nil {
		s.Rec.Input(p)
	}
	return s.ptmx.Write(p)
}

// Resize updates the terminal window size (cols x rows).
func (s *Session) Resize(cols, rows uint16) error {
	s.Cols, s.Rows = cols, rows
	if s.Rec != nil {
		s.Rec.Resize(cols, rows)
	}
	return pty.Setsize(s.ptmx, &pty.Winsize{Cols: cols, Rows: rows})
}

// Idle is how long since the last input or output.
func (s *Session) Idle() time.Duration {
	return time.Since(time.Unix(0, s.lastUsed.Load()))
}

func (s *Session) touch() { s.lastUsed.Store(time.Now().UnixNano()) }

// Wait blocks until the shell process exits and returns its exit code.
func (s *Session) Wait() int {
	err := s.cmd.Wait()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}

// Close tears down the PTY and kills the shell.
func (s *Session) Close() { s.Kill("") }

// Kill closes the session and remembers why (e.g. "revoked", "idle"); the
// first reason wins.
func (s *Session) Kill(reason string) {
	s.closeMu.Lock()
	if s.reason == "" {
		s.reason = reason
	}
	s.closeMu.Unlock()
	_ = s.ptmx.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

// KillReason is the reason passed to the first Kill ("" for a normal exit).
func (s *Session) KillReason() string {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.reason
}

// Spec describes the process to run on a new PTY.
type Spec struct {
	Argv  []string // argv[0] is the program
	Env   []string // full environment
	Dir   string
	Title string
	Cols  uint16
	Rows  uint16
	Meta  Meta
}

// Manager tracks all live sessions of the agent (across connections), so the
// admin can list and kill them.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	counter  int
}

// NewManager returns an empty session manager.
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*Session)}
}

// OwnerSpec is the classic owner session: a login shell as the agent's user in
// their home directory. An empty shell falls back to $SHELL, then the OS default.
func OwnerSpec(shell string, cols, rows uint16) Spec {
	if shell == "" {
		shell = defaultShell()
	}
	sp := Spec{Argv: []string{shell, "-l"}, Env: append(os.Environ(), "TERM=xterm-256color"),
		Title: shell, Cols: cols, Rows: rows}
	// Start every session in the user's home directory, regardless of where the
	// agent process itself was launched from (e.g. a launchd job starts in /).
	if home, err := os.UserHomeDir(); err == nil {
		sp.Dir = home
	}
	return sp
}

// NextID reserves a session id (so callers can embed it in the argv/env).
func (m *Manager) NextID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counter++
	return fmt.Sprintf("s%d", m.counter)
}

// Create spawns spec on a fresh PTY under the given id.
func (m *Manager) Create(id string, spec Spec) (*Session, error) {
	if len(spec.Argv) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	if spec.Cols == 0 {
		spec.Cols = 80
	}
	if spec.Rows == 0 {
		spec.Rows = 24
	}
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Env, cmd.Dir = spec.Env, spec.Dir

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: spec.Cols, Rows: spec.Rows})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}
	spec.Meta.Started = time.Now().UTC()
	s := &Session{ID: id, Title: spec.Title, Cols: spec.Cols, Rows: spec.Rows, Meta: spec.Meta, cmd: cmd, ptmx: ptmx}
	s.touch()
	m.mu.Lock()
	m.sessions[id] = s
	m.mu.Unlock()
	return s, nil
}

// Get returns a session by id.
func (m *Manager) Get(id string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// Remove drops a session from tracking (after Close).
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()
}

// All returns every live session, oldest first.
func (m *Manager) All() []*Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Meta.Started.Before(out[j].Meta.Started) })
	return out
}

// Where returns the live sessions matching fn.
func (m *Manager) Where(fn func(*Session) bool) []*Session {
	var out []*Session
	for _, s := range m.All() {
		if fn(s) {
			out = append(out, s)
		}
	}
	return out
}

// SessionInfo is a serialisable session descriptor.
type SessionInfo struct {
	ID    string        `json:"id"`
	Title string        `json:"title"`
	Cols  uint16        `json:"cols"`
	Rows  uint16        `json:"rows"`
	Meta  Meta          `json:"meta"`
	Idle  time.Duration `json:"idleNs"`
}

// Info describes a session.
func (s *Session) Info() SessionInfo {
	return SessionInfo{ID: s.ID, Title: s.Title, Cols: s.Cols, Rows: s.Rows, Meta: s.Meta, Idle: s.Idle()}
}

func defaultShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

var _ io.ReadWriter = (*Session)(nil)
