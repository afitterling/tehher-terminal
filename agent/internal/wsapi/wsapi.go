// Package wsapi implements the WebSocket endpoint: it authenticates a phone,
// then multiplexes control messages and PTY data over one connection.
package wsapi

import (
	"context"
	"log"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/protocol"
	"github.com/sp33c/termctl-agent/internal/ptyhost"
)

const serverVersion = "1.0.0"

// Server handles WebSocket connections at /ws.
type Server struct {
	Auth *auth.Store
}

// Handler returns the HTTP handler for the WebSocket endpoint.
func (s *Server) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			// LAN clients (native app, local web test page) — origin checks
			// don't apply to a native socket, so we accept all here.
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		defer c.CloseNow()
		(&conn{ws: c, auth: s.Auth, mgr: ptyhost.NewManager()}).run(r.Context())
	}
}

// conn is the per-connection state machine.
type conn struct {
	ws      *websocket.Conn
	auth    *auth.Store
	mgr     *ptyhost.Manager
	writeMu sync.Mutex // serialises concurrent writes from session readers
	authed  bool
}

func (c *conn) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		switch typ {
		case websocket.MessageText:
			if !c.handleControl(ctx, data) {
				return
			}
		case websocket.MessageBinary:
			c.handleData(data)
		}
	}
}

// handleControl processes one JSON control frame. Returns false to drop the
// connection (e.g. failed auth).
func (c *conn) handleControl(ctx context.Context, data []byte) bool {
	msg, err := protocol.Decode(data)
	if err != nil {
		c.sendErr("bad message")
		return true
	}

	// Gate everything except hello/pair behind authentication.
	if !c.authed && msg.Type != protocol.TypeHello && msg.Type != protocol.TypePair {
		c.sendErr("not authenticated")
		return true
	}

	switch msg.Type {
	case protocol.TypeHello:
		if c.auth.ValidToken(msg.Token) {
			c.authed = true
			c.send(protocol.Msg{Type: protocol.TypeHelloOK, ServerVersion: serverVersion})
		} else {
			c.send(protocol.Msg{Type: protocol.TypeNeedPairing})
		}

	case protocol.TypePair:
		token, err := c.auth.Pair(msg.Code, "iphone")
		if err != nil {
			c.sendErr("pairing failed")
			return true
		}
		c.authed = true
		c.send(protocol.Msg{Type: protocol.TypePaired, Token: token, ServerVersion: serverVersion})

	case protocol.TypeListSessions:
		c.send(protocol.Msg{Type: protocol.TypeSessions, Sessions: toInfo(c.mgr.List())})

	case protocol.TypeCreateSession:
		sess, err := c.mgr.Create(msg.Cmd, msg.Cols, msg.Rows)
		if err != nil {
			c.sendErr("create failed: " + err.Error())
			return true
		}
		c.send(protocol.Msg{Type: protocol.TypeSessionStarted, ID: sess.ID})
		go c.pump(ctx, sess)

	case protocol.TypeResize:
		if sess, ok := c.mgr.Get(msg.ID); ok {
			_ = sess.Resize(msg.Cols, msg.Rows)
		}

	case protocol.TypeClose:
		if sess, ok := c.mgr.Get(msg.ID); ok {
			sess.Close()
		}
	}
	return true
}

// handleData routes a binary frame's payload to the target session's stdin.
func (c *conn) handleData(data []byte) {
	if !c.authed {
		return
	}
	id, payload, err := protocol.DecodeData(data)
	if err != nil {
		return
	}
	if sess, ok := c.mgr.Get(id); ok {
		_, _ = sess.Write(payload)
	}
}

// pump streams a session's PTY output to the phone until the shell exits.
func (c *conn) pump(ctx context.Context, sess *ptyhost.Session) {
	buf := make([]byte, 32*1024)
	for {
		n, err := sess.Read(buf)
		if n > 0 {
			c.writeMu.Lock()
			werr := c.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeData(sess.ID, buf[:n]))
			c.writeMu.Unlock()
			if werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	exit := sess.Wait()
	sess.Close()
	c.mgr.Remove(sess.ID)
	c.send(protocol.Msg{Type: protocol.TypeSessionClosed, ID: sess.ID, ExitCode: exit})
}

func (c *conn) send(m protocol.Msg) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.Write(context.Background(), websocket.MessageText, protocol.Encode(m))
}

func (c *conn) sendErr(msg string) {
	log.Printf("ws error: %s", msg)
	c.send(protocol.Msg{Type: protocol.TypeError, Message: msg})
}

func toInfo(in []ptyhost.SessionInfo) []protocol.SessionInfo {
	out := make([]protocol.SessionInfo, len(in))
	for i, s := range in {
		out[i] = protocol.SessionInfo{ID: s.ID, Title: s.Title, Cols: s.Cols, Rows: s.Rows}
	}
	return out
}
