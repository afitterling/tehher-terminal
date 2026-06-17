// Package ptyhost spawns and manages PTY-backed shell sessions.
package ptyhost

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"

	"github.com/creack/pty"
)

// Session is one running shell attached to a pseudo-terminal.
type Session struct {
	ID    string
	Title string
	Cols  uint16
	Rows  uint16

	cmd  *exec.Cmd
	ptmx *os.File
}

// Read pulls output from the PTY. Returns io.EOF when the shell exits.
func (s *Session) Read(p []byte) (int, error) { return s.ptmx.Read(p) }

// Write sends input (keystrokes) to the PTY.
func (s *Session) Write(p []byte) (int, error) { return s.ptmx.Write(p) }

// Resize updates the terminal window size (cols x rows).
func (s *Session) Resize(cols, rows uint16) error {
	s.Cols, s.Rows = cols, rows
	return pty.Setsize(s.ptmx, &pty.Winsize{Cols: cols, Rows: rows})
}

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
func (s *Session) Close() {
	_ = s.ptmx.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

// Manager tracks live sessions for one agent.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	counter  int
}

// NewManager returns an empty session manager.
func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*Session)}
}

// Create spawns a new login shell on a fresh PTY of the given size. An empty
// shell falls back to $SHELL, then the OS default.
func (m *Manager) Create(shell string, cols, rows uint16) (*Session, error) {
	if shell == "" {
		shell = defaultShell()
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}

	cmd := exec.Command(shell, "-l")
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}

	m.mu.Lock()
	m.counter++
	id := fmt.Sprintf("s%d", m.counter)
	s := &Session{ID: id, Title: shell, Cols: cols, Rows: rows, cmd: cmd, ptmx: ptmx}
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

// List returns descriptors for all live sessions.
func (m *Manager) List() []SessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, SessionInfo{ID: s.ID, Title: s.Title, Cols: s.Cols, Rows: s.Rows})
	}
	return out
}

// SessionInfo is a serialisable session descriptor.
type SessionInfo struct {
	ID    string
	Title string
	Cols  uint16
	Rows  uint16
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
