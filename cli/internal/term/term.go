// Package term wraps the terminal the CLI is launched in: it spawns the user's
// shell on a pseudo-terminal, puts the real terminal into raw mode, and exposes
// the PTY so a share server can mirror it to remote clients while the local
// user keeps typing as normal.
package term

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/creack/pty"
	xterm "golang.org/x/term"
)

// Shared is the live local terminal being shared: one shell on one PTY.
type Shared struct {
	Cmd   *exec.Cmd
	Ptmx  *os.File
	Shell string
	Cols  uint16
	Rows  uint16

	stdinFd  int
	oldState *xterm.State
}

// IsTerminal reports whether stdin is an interactive terminal. Sharing only
// makes sense when launched inside one.
func IsTerminal() bool {
	return xterm.IsTerminal(int(os.Stdin.Fd()))
}

// Start spawns the shell (cmd, or $SHELL, or a platform default) on a PTY sized
// to the current terminal and switches the real terminal into raw mode so
// keystrokes flow through untouched. Call Restore on exit.
func Start(cmd string) (*Shared, error) {
	if cmd == "" {
		cmd = os.Getenv("SHELL")
	}
	if cmd == "" {
		if runtime.GOOS == "darwin" {
			cmd = "/bin/zsh"
		} else {
			cmd = "/bin/bash"
		}
	}

	stdinFd := int(os.Stdin.Fd())
	cols, rows := 80, 24
	if w, h, err := xterm.GetSize(stdinFd); err == nil && w > 0 && h > 0 {
		cols, rows = w, h
	}

	c := exec.Command(cmd)
	c.Env = append(os.Environ(), "TERM=xterm-256color", "TERMCTL_SHARED=1")

	ws := &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
	ptmx, err := pty.StartWithSize(c, ws)
	if err != nil {
		return nil, err
	}

	oldState, err := xterm.MakeRaw(stdinFd)
	if err != nil {
		_ = ptmx.Close()
		_ = c.Process.Kill()
		return nil, err
	}

	return &Shared{
		Cmd:      c,
		Ptmx:     ptmx,
		Shell:    cmd,
		Cols:     uint16(cols),
		Rows:     uint16(rows),
		stdinFd:  stdinFd,
		oldState: oldState,
	}, nil
}

// Resize matches the PTY to the current local terminal size and returns the new
// dimensions. Call it on SIGWINCH.
func (s *Shared) Resize() (cols, rows uint16) {
	if w, h, err := xterm.GetSize(s.stdinFd); err == nil && w > 0 && h > 0 {
		s.Cols, s.Rows = uint16(w), uint16(h)
		_ = pty.Setsize(s.Ptmx, &pty.Winsize{Cols: s.Cols, Rows: s.Rows})
	}
	return s.Cols, s.Rows
}

// Wait blocks until the shell exits and returns its exit code.
func (s *Shared) Wait() int {
	err := s.Cmd.Wait()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}

// Restore returns the real terminal to its original (cooked) state and tears
// down the PTY. Safe to call more than once.
func (s *Shared) Restore() {
	if s.oldState != nil {
		_ = xterm.Restore(s.stdinFd, s.oldState)
		s.oldState = nil
	}
	_ = s.Ptmx.Close()
	if s.Cmd.Process != nil {
		_ = s.Cmd.Process.Kill()
	}
}
