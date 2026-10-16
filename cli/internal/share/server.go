// Package share serves the local terminal to paired phones. It speaks the same
// JSON-control + binary-data WebSocket protocol as termctl-agent, but instead
// of spawning new shells it exposes a single, pre-existing session: the very
// terminal the CLI is running in. A phone "joins" by entering the PIN.
package share

import (
	"context"
	"log"
	"net/http"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/protocol"
	"github.com/sp33c/termctl-cli/internal/term"
)

const (
	serverVersion = "1.0.0-cli"
	// sessionID is fixed: a share has exactly one session, the local terminal.
	sessionID = "s1"
)

// Server multiplexes control and PTY data for the shared terminal.
type Server struct {
	shared *term.Shared
	pins   *PINStore
	hub    *hub
}

// NewServer wires a share server over the given live terminal and PIN store.
func NewServer(shared *term.Shared, pins *PINStore) *Server {
	return &Server{shared: shared, pins: pins, hub: newHub()}
}

// Handler is the HTTP handler for the WebSocket endpoint.
func (s *Server) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		cl := &client{ws: c}
		defer func() {
			s.hub.remove(cl)
			c.CloseNow()
		}()
		s.serve(r.Context(), cl)
	}
}

func (s *Server) serve(ctx context.Context, cl *client) {
	authed := false
	for {
		typ, data, err := cl.ws.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageText:
			keep, nowAuthed := s.handleControl(cl, data, authed)
			if !keep {
				return
			}
			if nowAuthed && !authed {
				authed = true
				s.hub.add(cl) // start receiving live terminal output
			}
		case websocket.MessageBinary:
			if authed {
				s.handleData(data)
			}
		}
	}
}

// handleControl processes one JSON control frame. It returns whether to keep
// the connection open and whether the client is (now) authenticated.
func (s *Server) handleControl(cl *client, data []byte, authed bool) (keep, isAuthed bool) {
	msg, err := protocol.Decode(data)
	if err != nil {
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypeError, Message: "bad message"})
		return true, authed
	}

	if !authed && msg.Type != protocol.TypeHello && msg.Type != protocol.TypePair {
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypeError, Message: "not authenticated"})
		return true, authed
	}

	switch msg.Type {
	case protocol.TypeHello:
		if s.pins.valid(msg.Token) {
			s.writeMsg(cl, protocol.Msg{Type: protocol.TypeHelloOK, ServerVersion: serverVersion})
			return true, true
		}
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypeNeedPairing})
		return true, false

	case protocol.TypePair:
		token, err := s.pins.pair(msg.Code)
		if err != nil {
			s.writeMsg(cl, protocol.Msg{Type: protocol.TypeError, Message: "wrong PIN"})
			return true, false
		}
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypePaired, Token: token, ServerVersion: serverVersion})
		log.Printf("phone joined (%d attached)", s.hub.count()+1)
		return true, true

	case protocol.TypeListSessions:
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypeSessions, Sessions: []protocol.SessionInfo{s.sessionInfo()}})

	case protocol.TypeCreateSession:
		// A share has no new sessions to create; hand back the live terminal so
		// apps that auto-create still attach to the right place.
		s.writeMsg(cl, protocol.Msg{Type: protocol.TypeSessionStarted, ID: sessionID})

	case protocol.TypeResize, protocol.TypeClose:
		// The local terminal owns its size and lifetime; remote resize/close
		// are intentionally ignored so a phone cannot disrupt the host shell.
	}
	return true, authed
}

// handleData routes a phone's keystrokes into the shared PTY. The session id is
// ignored — there is only one.
func (s *Server) handleData(data []byte) {
	_, payload, err := protocol.DecodeData(data)
	if err != nil {
		return
	}
	_, _ = s.shared.Ptmx.Write(payload)
}

// Broadcast frames a chunk of PTY output and sends it to every attached phone.
func (s *Server) Broadcast(payload []byte) {
	s.hub.broadcast(protocol.EncodeData(sessionID, payload))
}

// Attached reports how many phones are currently watching.
func (s *Server) Attached() int { return s.hub.count() }

// NotifyClosed tells attached phones the shared terminal has ended.
func (s *Server) NotifyClosed(exitCode int) {
	frame := protocol.Encode(protocol.Msg{Type: protocol.TypeSessionClosed, ID: sessionID, ExitCode: exitCode})
	s.hub.mu.Lock()
	clients := make([]*client, 0, len(s.hub.clients))
	for c := range s.hub.clients {
		clients = append(clients, c)
	}
	s.hub.mu.Unlock()
	for _, c := range clients {
		c.writeMu.Lock()
		_ = c.ws.Write(context.Background(), websocket.MessageText, frame)
		c.writeMu.Unlock()
	}
}

func (s *Server) sessionInfo() protocol.SessionInfo {
	return protocol.SessionInfo{ID: sessionID, Title: s.shared.Shell, Cols: s.shared.Cols, Rows: s.shared.Rows}
}

func (s *Server) writeMsg(cl *client, m protocol.Msg) {
	cl.writeMu.Lock()
	defer cl.writeMu.Unlock()
	_ = cl.ws.Write(context.Background(), websocket.MessageText, protocol.Encode(m))
}
