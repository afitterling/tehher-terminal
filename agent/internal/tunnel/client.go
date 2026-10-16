package tunnel

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Dial connects to hostID through the relay as a client and returns a byte
// stream to the agent. Run TLS over it (pinning the agent's certificate) and
// then the normal WebSocket protocol; the relay only sees ciphertext.
// token is the relay access token (specs/14); "" if the relay doesn't require one.
func Dial(ctx context.Context, relayURL, hostID, token string) (net.Conn, error) {
	u, err := url.Parse(relayURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("role", "client")
	q.Set("host", hostID)
	if token != "" {
		q.Set("token", token)
	}
	u.RawQuery = q.Encode()
	ws, resp, err := websocket.Dial(ctx, u.String(), nil)
	if err != nil {
		if resp != nil && resp.StatusCode == 404 {
			return nil, fmt.Errorf("host %s is not connected to the relay", hostID)
		}
		if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
			return nil, fmt.Errorf("the relay refused access: token missing, expired or revoked")
		}
		return nil, err
	}
	ws.SetReadLimit(1 << 20)
	c := &clientConn{ws: ws, host: hostID}
	c.cond = sync.NewCond(&c.mu)
	cctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go c.readLoop(cctx)
	go c.keepalive(cctx)
	return c, nil
}

type clientConn struct {
	ws     *websocket.Conn
	host   string
	cancel context.CancelFunc

	writeMu sync.Mutex
	mu      sync.Mutex
	cond    *sync.Cond
	buf     bytes.Buffer
	in      reorder
	closed  bool
	outSeq  uint64
	outMu   sync.Mutex
}

func (c *clientConn) readLoop(ctx context.Context) {
	defer c.markClosed()
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		switch {
		case len(data) > 0 && data[0] == 'd': // d<seq> <base64>
			seqStr, b64, ok := strings.Cut(string(data[1:]), " ")
			if !ok {
				return
			}
			seq, err1 := strconv.ParseUint(seqStr, 10, 64)
			p, err2 := base64.StdEncoding.DecodeString(b64)
			if err1 != nil || err2 != nil {
				return
			}
			c.mu.Lock()
			ready, ok := c.in.add(seq, p)
			c.buf.Write(ready)
			c.cond.Broadcast()
			c.mu.Unlock()
			if !ok {
				return
			}
		case len(data) > 0 && data[0] == 'c':
			return
		}
	}
}

func (c *clientConn) keepalive(ctx context.Context) {
	t := time.NewTicker(4 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.send("p")
		}
	}
}

func (c *clientConn) markClosed() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (c *clientConn) send(frame string) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, []byte(frame))
}

func (c *clientConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.buf.Len() == 0 {
		if c.closed {
			return 0, io.EOF
		}
		c.cond.Wait()
	}
	return c.buf.Read(p)
}

func (c *clientConn) Write(p []byte) (int, error) {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	n := 0
	for len(p) > 0 {
		k := min(len(p), ChunkSize)
		c.outSeq++
		if err := c.send("d" + strconv.FormatUint(c.outSeq, 10) + " " + base64.StdEncoding.EncodeToString(p[:k])); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

func (c *clientConn) Close() error {
	c.cancel()
	c.markClosed()
	return c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *clientConn) LocalAddr() net.Addr              { return relayAddr("client") }
func (c *clientConn) RemoteAddr() net.Addr             { return relayAddr(c.host) }
func (c *clientConn) SetDeadline(time.Time) error      { return nil }
func (c *clientConn) SetReadDeadline(time.Time) error  { return nil }
func (c *clientConn) SetWriteDeadline(time.Time) error { return nil }
