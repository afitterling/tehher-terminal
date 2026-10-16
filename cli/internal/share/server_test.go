package share

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/protocol"
	"github.com/sp33c/termctl-cli/internal/term"
)

// newTestServer wires a share Server over an os.Pipe standing in for the PTY:
// bytes the server writes as "remote input" land on the returned reader.
func newTestServer(t *testing.T) (*httptest.Server, *Server, *PINStore, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	shared := &term.Shared{Ptmx: w, Shell: "/bin/zsh", Cols: 80, Rows: 24}
	pins, err := NewPINStore()
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(shared, pins)
	ts := httptest.NewServer(http.HandlerFunc(srv.Handler()))
	t.Cleanup(func() { ts.Close(); w.Close(); r.Close() })
	return ts, srv, pins, r
}

func wsURL(ts *httptest.Server) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func dial(t *testing.T, ts *httptest.Server) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(ts), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func sendCtl(t *testing.T, c *websocket.Conn, m protocol.Msg) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, protocol.Encode(m)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func readCtl(t *testing.T, c *websocket.Conn) protocol.Msg {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("expected text frame, got %v", typ)
	}
	m, err := protocol.Decode(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return m
}

func TestPairingAndAttach(t *testing.T) {
	ts, _, pins, ptyReader := newTestServer(t)

	// First connection: no token -> need_pairing.
	c := dial(t, ts)
	sendCtl(t, c, protocol.Msg{Type: protocol.TypeHello})
	if m := readCtl(t, c); m.Type != protocol.TypeNeedPairing {
		t.Fatalf("want need_pairing, got %s", m.Type)
	}

	// Wrong PIN -> error, still not paired.
	sendCtl(t, c, protocol.Msg{Type: protocol.TypePair, Code: "000000-wrong"})
	if m := readCtl(t, c); m.Type != protocol.TypeError {
		t.Fatalf("want error for wrong PIN, got %s", m.Type)
	}

	// Correct PIN -> paired with a token.
	sendCtl(t, c, protocol.Msg{Type: protocol.TypePair, Code: pins.PIN()})
	paired := readCtl(t, c)
	if paired.Type != protocol.TypePaired || paired.Token == "" {
		t.Fatalf("want paired+token, got %s token=%q", paired.Type, paired.Token)
	}

	// list_sessions exposes exactly the one live terminal.
	sendCtl(t, c, protocol.Msg{Type: protocol.TypeListSessions})
	sess := readCtl(t, c)
	if sess.Type != protocol.TypeSessions || len(sess.Sessions) != 1 || sess.Sessions[0].ID != sessionID {
		t.Fatalf("unexpected sessions reply: %+v", sess)
	}

	// Remote keystrokes flow into the PTY.
	if err := c.Write(context.Background(), websocket.MessageBinary, protocol.EncodeData(sessionID, []byte("echo hi\n"))); err != nil {
		t.Fatalf("binary write: %v", err)
	}
	buf := make([]byte, 64)
	_ = ptyReader.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := ptyReader.Read(buf)
	if err != nil {
		t.Fatalf("pty read: %v", err)
	}
	if got := string(buf[:n]); got != "echo hi\n" {
		t.Fatalf("PTY got %q, want %q", got, "echo hi\n")
	}

	// A returning device reuses its token via hello -> hello_ok.
	c2 := dial(t, ts)
	sendCtl(t, c2, protocol.Msg{Type: protocol.TypeHello, Token: paired.Token})
	if m := readCtl(t, c2); m.Type != protocol.TypeHelloOK {
		t.Fatalf("want hello_ok for known token, got %s", m.Type)
	}
}

func TestBroadcastReachesAttachedPhone(t *testing.T) {
	ts, srv, pins, _ := newTestServer(t)

	c := dial(t, ts)
	sendCtl(t, c, protocol.Msg{Type: protocol.TypePair, Code: pins.PIN()})
	if m := readCtl(t, c); m.Type != protocol.TypePaired {
		t.Fatalf("want paired, got %s", m.Type)
	}

	// Wait until the serve loop has registered the phone in the hub.
	deadline := time.Now().Add(3 * time.Second)
	for srv.Attached() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.Attached() != 1 {
		t.Fatalf("want 1 attached phone, got %d", srv.Attached())
	}

	// Output produced by the local shell must reach the phone as a data frame.
	srv.Broadcast([]byte("terminal output"))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read broadcast: %v", err)
	}
	if typ != websocket.MessageBinary {
		t.Fatalf("want binary data frame, got %v", typ)
	}
	id, payload, err := protocol.DecodeData(data)
	if err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if id != sessionID || string(payload) != "terminal output" {
		t.Fatalf("got id=%q payload=%q", id, payload)
	}
}
