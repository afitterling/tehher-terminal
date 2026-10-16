// Package tunnel connects the agent to the termctl relay (sst/relay) so it can
// be reached from outside the LAN without port forwarding.
//
// The agent dials out and keeps one WebSocket open. Each client that connects
// to the relay for this host becomes a virtual net.Conn handed to the agent's
// normal TLS+HTTP server through Listener, so clients speak the exact same
// protocol (and TLS with the same pinned certificate) as on the LAN; the relay
// only ever sees ciphertext. See sst/relay/src/relay.ts for the frame format.
//
// API Gateway invokes a Lambda per message, concurrently, so frames can
// arrive out of order. Every data frame therefore carries a per-direction
// sequence number ("d<connId> <seq> <base64>") and each end reorders.
package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ChunkSize keeps each relay frame under API Gateway's 32 KB frame limit
// after base64 (4/3) and the connection-id prefix.
const ChunkSize = 16 * 1024

// Identity is the agent's relay registration, stored in relay.json (0600).
type Identity struct {
	HostID string `json:"hostId"`
	Key    string `json:"key"`
}

// LoadOrCreateIdentity reads relay.json or creates a new random identity.
func LoadOrCreateIdentity(path string) (Identity, error) {
	var id Identity
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &id); err != nil {
			return id, fmt.Errorf("%s: %w", path, err)
		}
		return id, nil
	}
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := make([]byte, 16+32)
	if _, err := rand.Read(raw); err != nil {
		return id, err
	}
	host := make([]byte, 16)
	for i := range host {
		host[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	id = Identity{HostID: string(host), Key: hex.EncodeToString(raw[16:])}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return id, err
	}
	b, _ := json.MarshalIndent(id, "", "  ")
	return id, os.WriteFile(path, b, 0o600)
}

// Status is the tunnel state shown in the host app.
type Status struct {
	Enabled   bool      `json:"enabled"`
	Connected bool      `json:"connected"`
	RelayURL  string    `json:"relayURL"`
	HostID    string    `json:"hostId"`
	Clients   int       `json:"clients"`
	Since     time.Time `json:"since,omitzero"`
	LastError string    `json:"lastError,omitempty"`
}

// Tunnel is the agent's connection to the relay.
type Tunnel struct {
	relayURL string
	id       Identity
	tpk      string // host signing public key, registered with the relay
	ln       *listener

	// OnConnected runs after each (re)connect, e.g. to resend revocations.
	OnConnected func()

	mu      sync.Mutex
	ws      *websocket.Conn
	conns   map[string]*Conn
	status  Status
	writeMu sync.Mutex
}

// New prepares a tunnel; call Run to connect. tpk is the host signing public
// key the relay uses to verify client access tokens ("" = none registered).
func New(relayURL string, id Identity, tpk string) *Tunnel {
	t := &Tunnel{relayURL: relayURL, id: id, tpk: tpk, conns: map[string]*Conn{}}
	t.ln = &listener{t: t, ch: make(chan net.Conn, 64), done: make(chan struct{})}
	t.status = Status{Enabled: true, RelayURL: relayURL, HostID: id.HostID}
	return t
}

// Listener yields one net.Conn per relayed client.
func (t *Tunnel) Listener() net.Listener { return t.ln }

// Status reports the current tunnel state.
func (t *Tunnel) Status() Status {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.status
	s.Clients = len(t.conns)
	return s
}

// Run keeps the tunnel connected (with backoff) until ctx is done.
func (t *Tunnel) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := t.session(ctx)
		t.dropAll()
		t.mu.Lock()
		t.status.Connected = false
		if err != nil && ctx.Err() == nil {
			t.status.LastError = err.Error()
			log.Printf("Remote access offline, retrying: %v", err)
		}
		t.mu.Unlock()
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
	t.ln.Close()
}

func (t *Tunnel) session(ctx context.Context) error {
	u, err := url.Parse(t.relayURL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("role", "agent")
	q.Set("host", t.id.HostID)
	q.Set("key", t.id.Key)
	if t.tpk != "" {
		q.Set("tpk", t.tpk)
	}
	u.RawQuery = q.Encode()

	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	ws, resp, err := websocket.Dial(dctx, u.String(), nil)
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == 403 {
			return fmt.Errorf("relay refused host id %s: key mismatch (host id claimed by another agent)", t.id.HostID)
		}
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	t.mu.Lock()
	t.ws = ws
	t.status.Connected, t.status.Since, t.status.LastError = true, time.Now(), ""
	t.mu.Unlock()
	log.Printf("Remote access is online: guests can connect from any network (as %s)", t.id.HostID)
	if t.OnConnected != nil {
		go t.OnConnected()
	}

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { // keepalive: API Gateway drops connections idle for 10 min
		tk := time.NewTicker(4 * time.Minute)
		defer tk.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-tk.C:
				_ = t.send(sctx, "p")
			}
		}
	}()

	for {
		_, data, err := ws.Read(sctx)
		if err != nil {
			return err
		}
		t.handle(string(data))
	}
}

func (t *Tunnel) handle(msg string) {
	if msg == "" {
		return
	}
	body := msg[1:]
	switch msg[0] {
	case 'o': // o<connId> <ip> [<subject>]
		id, rest, _ := strings.Cut(body, " ")
		ip, subject, _ := strings.Cut(rest, " ")
		c := newConn(t, id, ip)
		c.Subject = subject
		t.mu.Lock()
		t.conns[id] = c
		t.mu.Unlock()
		select {
		case t.ln.ch <- c:
		default: // accept backlog full
			c.Close()
		}
	case 'd': // d<connId> <seq> <base64>
		id, rest, ok := strings.Cut(body, " ")
		if !ok {
			return
		}
		seqStr, b64, ok := strings.Cut(rest, " ")
		if !ok {
			return
		}
		seq, err := strconv.ParseUint(seqStr, 10, 64)
		if err != nil {
			return
		}
		t.mu.Lock()
		c := t.conns[id]
		t.mu.Unlock()
		if c == nil {
			return
		}
		p, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			c.Close()
			return
		}
		c.push(seq, p)
	case 'c': // c<connId>
		t.mu.Lock()
		c := t.conns[body]
		delete(t.conns, body)
		t.mu.Unlock()
		if c != nil {
			c.remoteClosed()
		}
	}
}

func (t *Tunnel) send(ctx context.Context, frame string) error {
	t.mu.Lock()
	ws := t.ws
	t.mu.Unlock()
	if ws == nil {
		return errors.New("relay not connected")
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return ws.Write(wctx, websocket.MessageText, []byte(frame))
}

func (t *Tunnel) forget(id string) {
	t.mu.Lock()
	delete(t.conns, id)
	t.mu.Unlock()
}

func (t *Tunnel) dropAll() {
	t.mu.Lock()
	conns := t.conns
	t.conns = map[string]*Conn{}
	t.ws = nil
	t.mu.Unlock()
	for _, c := range conns {
		c.remoteClosed()
	}
}

// SendRevocation tells the relay to refuse subject's tokens issued before
// notBefore, until exp (unix seconds).
func (t *Tunnel) SendRevocation(subject string, exp, notBefore int64) error {
	return t.send(context.Background(), "r"+subject+" "+strconv.FormatInt(exp, 10)+" "+strconv.FormatInt(notBefore, 10))
}

// Conn is one relayed client as a net.Conn.
type Conn struct {
	t      *Tunnel
	id     string
	remote net.Addr
	// Subject is the relay access token subject the relay verified
	// ("owner:<tokenId>" / "guest:<user>"), empty if the relay didn't say.
	Subject string

	mu       sync.Mutex
	cond     *sync.Cond
	buf      bytes.Buffer
	in       reorder
	closed   bool
	deadline time.Time
	timer    *time.Timer

	outMu  sync.Mutex
	outSeq uint64
}

func newConn(t *Tunnel, id, ip string) *Conn {
	c := &Conn{t: t, id: id, remote: &net.TCPAddr{IP: net.ParseIP(ip)}}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// maxBuffered bounds unread inbound data per client.
const maxBuffered = 8 << 20

func (c *Conn) push(seq uint64, p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	ready, ok := c.in.add(seq, p)
	if !ok || c.buf.Len()+len(ready) > maxBuffered {
		c.closed = true
		c.cond.Broadcast()
		go c.t.send(context.Background(), "c"+c.id)
		return
	}
	c.buf.Write(ready)
	c.cond.Broadcast()
}

func (c *Conn) remoteClosed() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Read blocks until data arrives, the conn closes or the read deadline passes.
func (c *Conn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.buf.Len() == 0 {
		if c.closed {
			return 0, io.EOF
		}
		if !c.deadline.IsZero() && !time.Now().Before(c.deadline) {
			return 0, timeoutError{}
		}
		c.cond.Wait()
	}
	return c.buf.Read(p)
}

// Write sends p to the client through the relay in chunks.
func (c *Conn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	// outMu keeps sequence numbers in send order across concurrent writers.
	c.outMu.Lock()
	defer c.outMu.Unlock()
	n := 0
	for len(p) > 0 {
		k := min(len(p), ChunkSize)
		c.outSeq++
		frame := "d" + c.id + " " + strconv.FormatUint(c.outSeq, 10) + " " + base64.StdEncoding.EncodeToString(p[:k])
		if err := c.t.send(context.Background(), frame); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

// Close closes the conn and tells the relay to drop the client.
func (c *Conn) Close() error {
	c.mu.Lock()
	was := c.closed
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
	c.t.forget(c.id)
	if !was {
		_ = c.t.send(context.Background(), "c"+c.id)
	}
	return nil
}

func (c *Conn) LocalAddr() net.Addr  { return relayAddr(c.t.id.HostID) }
func (c *Conn) RemoteAddr() net.Addr { return c.remote }

func (c *Conn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

// SetReadDeadline wakes blocked readers when t passes.
func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.deadline = t
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !t.IsZero() {
		c.timer = time.AfterFunc(time.Until(t), func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
	}
	c.cond.Broadcast()
	return nil
}

func (c *Conn) SetWriteDeadline(time.Time) error { return nil }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

type relayAddr string

func (relayAddr) Network() string  { return "relay" }
func (a relayAddr) String() string { return "relay:" + string(a) }

type listener struct {
	t    *Tunnel
	ch   chan net.Conn
	once sync.Once
	done chan struct{}
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *listener) Addr() net.Addr { return relayAddr(l.t.id.HostID) }

// reorder releases frames in sequence order (starting at 1).
type reorder struct {
	next    uint64
	pending map[uint64][]byte
}

// maxPending bounds how many out-of-order frames are held before giving up.
const maxPending = 512

// add stores frame seq and returns the bytes now deliverable in order; ok is
// false if the stream is broken (duplicate/ancient seq or too many gaps).
func (r *reorder) add(seq uint64, p []byte) ([]byte, bool) {
	if r.next == 0 {
		r.next = 1
	}
	if seq < r.next {
		return nil, false
	}
	if r.pending == nil {
		r.pending = map[uint64][]byte{}
	}
	if _, dup := r.pending[seq]; dup {
		return nil, false
	}
	r.pending[seq] = p
	if len(r.pending) > maxPending {
		return nil, false
	}
	var out []byte
	for {
		b, ok := r.pending[r.next]
		if !ok {
			break
		}
		out = append(out, b...)
		delete(r.pending, r.next)
		r.next++
	}
	return out, true
}
