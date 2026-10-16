package tunnel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/certs"
)

// fakeRelay mirrors sst/relay/src/relay.ts in memory, including API
// Gateway's 32 KB frame limit, and records everything it forwards so the test
// can assert it never saw plaintext.
type fakeRelay struct {
	mu      sync.Mutex
	keys    map[string]string // host -> sha256(key)
	agents  map[string]*websocket.Conn
	clients map[string]*websocket.Conn
	hostOf  map[string]string
	seq     int
	seen    bytes.Buffer
	t       *testing.T
}

func newFakeRelay(t *testing.T) (*fakeRelay, string) {
	r := &fakeRelay{t: t, keys: map[string]string{}, agents: map[string]*websocket.Conn{},
		clients: map[string]*websocket.Conn{}, hostOf: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(srv.Close)
	return r, "ws" + strings.TrimPrefix(srv.URL, "http") + "/dev"
}

func (r *fakeRelay) serve(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	host := q.Get("host")
	r.mu.Lock()
	switch q.Get("role") {
	case "agent":
		sum := sha256.Sum256([]byte(q.Get("key")))
		h := string(sum[:])
		if k, ok := r.keys[host]; ok && k != h {
			r.mu.Unlock()
			w.WriteHeader(403)
			return
		}
		r.keys[host] = h
	case "client":
		if r.agents[host] == nil {
			r.mu.Unlock()
			w.WriteHeader(404)
			return
		}
	}
	r.mu.Unlock()
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(32 * 1024) // API Gateway frame limit
	ctx := req.Context()
	if q.Get("role") == "agent" {
		r.mu.Lock()
		r.agents[host] = ws
		r.mu.Unlock()
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			msg := string(data)
			r.record(msg)
			if msg == "p" {
				continue
			}
			sp := strings.IndexByte(msg, ' ')
			if msg[0] == 'd' && sp > 0 {
				r.mu.Lock()
				c := r.clients[msg[1:sp]]
				r.mu.Unlock()
				if c != nil {
					r.deliver(c, "d"+msg[sp+1:])
				}
			} else if msg[0] == 'c' {
				r.mu.Lock()
				c := r.clients[msg[1:]]
				r.mu.Unlock()
				if c != nil {
					c.Close(websocket.StatusNormalClosure, "")
				}
			}
		}
	}
	r.mu.Lock()
	r.seq++
	id := "conn" + strings.Repeat("x", r.seq) + "="
	r.clients[id] = ws
	agent := r.agents[host]
	r.mu.Unlock()
	agent.Write(ctx, websocket.MessageText, []byte("o"+id+" 203.0.113.7"))
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			agent.Write(context.Background(), websocket.MessageText, []byte("c"+id))
			return
		}
		msg := string(data)
		r.record(msg)
		if msg[0] == 'd' {
			r.deliver(agent, "d"+id+" "+msg[1:])
		}
	}
}

// deliver forwards a frame from its own goroutine after a random delay, like
// API Gateway running one Lambda per message concurrently: order is not kept.
func (r *fakeRelay) deliver(to *websocket.Conn, frame string) {
	go func() {
		time.Sleep(time.Duration(rand.IntN(3000)) * time.Microsecond)
		to.Write(context.Background(), websocket.MessageText, []byte(frame))
	}()
}

func (r *fakeRelay) record(s string) {
	r.mu.Lock()
	r.seen.WriteString(s)
	r.mu.Unlock()
}

func TestTunnelEndToEndTLS(t *testing.T) {
	relay, relayURL := newFakeRelay(t)
	cert, err := certs.LoadOrCreate(t.TempDir(), "test-host")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := LoadOrCreateIdentity(t.TempDir() + "/relay.json")
	tun := New(relayURL, id, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tun.Run(ctx)

	big := bytes.Repeat([]byte("0123456789abcdef"), 20000) // 320 KB: many chunks
	var gotIP string
	srv := &http.Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotIP, _, _ = net.SplitHostPort(r.RemoteAddr)
			body, _ := io.ReadAll(r.Body)
			w.Write([]byte("SECRET-REPLY:"))
			w.Write(body)
		}),
	}
	go srv.ServeTLS(tun.Listener(), "", "")
	defer srv.Close()

	deadline := time.Now().Add(5 * time.Second)
	for !tun.Status().Connected {
		if time.Now().After(deadline) {
			t.Fatal("tunnel never connected")
		}
		time.Sleep(20 * time.Millisecond)
	}

	fp := certs.Fingerprint(cert)
	client := &http.Client{Transport: &http.Transport{
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			raw, err := Dial(ctx, relayURL, id.HostID, "")
			if err != nil {
				return nil, err
			}
			tc := tls.Client(raw, &tls.Config{InsecureSkipVerify: true,
				VerifyConnection: func(cs tls.ConnectionState) error {
					sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
					if !strings.EqualFold(strings.ReplaceAll(fp, ":", ""), hexUpper(sum[:])) {
						t.Errorf("fingerprint mismatch")
					}
					return nil
				}})
			return tc, tc.HandshakeContext(ctx)
		},
	}}
	payload := append([]byte("SECRET-PASSWORD-"), big...)
	resp, err := client.Post("https://agent/echo", "text/plain", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(body, append([]byte("SECRET-REPLY:"), payload...)) {
		t.Fatalf("round trip mismatch: got %d bytes", len(body))
	}
	if gotIP != "203.0.113.7" {
		t.Errorf("agent saw client IP %q, want relay-reported 203.0.113.7", gotIP)
	}
	relay.mu.Lock()
	seen := relay.seen.String()
	relay.mu.Unlock()
	if strings.Contains(seen, "SECRET") {
		t.Fatal("relay saw plaintext")
	}
	if tun.Status().Clients == 0 {
		t.Log("client already closed")
	}
}

func TestTunnelKeyMismatch(t *testing.T) {
	_, relayURL := newFakeRelay(t)
	id, _ := LoadOrCreateIdentity(t.TempDir() + "/relay.json")
	a := New(relayURL, id, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go a.Run(ctx)
	for !a.Status().Connected && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	thief := New(relayURL, Identity{HostID: id.HostID, Key: strings.Repeat("0", 64)}, "")
	err := thief.session(ctx)
	if err == nil || !strings.Contains(err.Error(), "key mismatch") {
		t.Fatalf("host id takeover not refused: %v", err)
	}
}

func hexUpper(b []byte) string {
	const h = "0123456789ABCDEF"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, h[c>>4], h[c&15])
	}
	return string(out)
}

func TestReorder(t *testing.T) {
	var r reorder
	if out, ok := r.add(2, []byte("b")); !ok || len(out) != 0 {
		t.Fatal("frame 2 released early")
	}
	if out, _ := r.add(1, []byte("a")); string(out) != "ab" {
		t.Fatalf("got %q", out)
	}
	if _, ok := r.add(1, []byte("a")); ok {
		t.Fatal("replayed frame accepted")
	}
}
