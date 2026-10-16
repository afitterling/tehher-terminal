// Command termctl-guest is a minimal guest client: it logs in to a
// termctl-agent with a username and password and opens an interactive shell in
// one of the spaces the admin granted.
//
//	termctl-guest -host mac.local:7681 -user bob -space lab [-fp SHA256] [-run "cmd; cmd"]
//	termctl-guest -relay wss://…/dev -hostid abcd… -fp SHA256 -user bob   (from anywhere)
//
// The password is read from $TERMCTL_PASSWORD or prompted for. With -run the
// commands are typed into the session, the output is printed and the client
// exits (useful for scripted checks).
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/internal/tunnel"
	"github.com/sp33c/termctl-agent/protocol"
	"golang.org/x/term"
)

func main() {
	host := flag.String("host", "localhost:7681", "agent host:port")
	user := flag.String("user", "", "guest username")
	space := flag.String("space", "", "space id (default: the first granted space)")
	fp := flag.String("fp", "", "expected agent certificate SHA-256 fingerprint (hex); empty = trust on first use")
	run := flag.String("run", "", "type these commands, print the output and exit")
	relayURL := flag.String("relay", "", "reach the agent through this relay URL (wss://…) instead of -host")
	hostID := flag.String("hostid", "", "the agent's relay host id (with -relay)")
	relayToken := flag.String("relay-token", os.Getenv("TERMCTL_RELAY_TOKEN"), "relay access token (from the invite link's rt=)")
	join := flag.String("join", "", "a termctl://join?... invite link (sets host, fingerprint, relay, user, token)")
	accept := flag.Bool("accept-notice", false, "accept the recording notice without prompting")
	flag.Parse()
	if *join != "" {
		u, err := url.Parse(*join)
		if err != nil || u.Scheme != "termctl" {
			fatal("invalid invite link")
		}
		q := u.Query()
		set := func(dst *string, k string) {
			if v := q.Get(k); v != "" && *dst == "" {
				*dst = v
			}
		}
		if h, p := q.Get("host"), q.Get("port"); h != "" && p != "" && *host == "localhost:7681" {
			*host = net.JoinHostPort(h, p)
		}
		set(fp, "fp")
		set(user, "user")
		set(relayURL, "relay")
		set(hostID, "hid")
		set(relayToken, "rt")
	}
	if *user == "" {
		fatal("-user is required")
	}
	pw := os.Getenv("TERMCTL_PASSWORD")
	if pw == "" {
		fmt.Fprint(os.Stderr, "password: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			fatal(err.Error())
		}
		pw = string(b)
	}

	// The agent uses a self-signed certificate; it is pinned by fingerprint
	// (shown in the host app) instead of a CA chain.
	tlsCfg := &tls.Config{InsecureSkipVerify: true}
	tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
		sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
		got := strings.ToUpper(hex.EncodeToString(sum[:]))
		if *fp != "" && !strings.EqualFold(strings.ReplaceAll(*fp, ":", ""), got) {
			return fmt.Errorf("certificate fingerprint mismatch: got %s", got)
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	transport := &http.Transport{TLSClientConfig: tlsCfg}
	if *relayURL != "" {
		if *fp == "" {
			fatal("-fp is required with -relay: the relay must not be able to impersonate the agent")
		}
		*host = "agent" // only used for the HTTP Host header inside the tunnel
		transport.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			raw, err := tunnel.Dial(ctx, *relayURL, *hostID, *relayToken)
			if err != nil {
				return nil, err
			}
			tc := tls.Client(raw, tlsCfg)
			return tc, tc.HandshakeContext(ctx)
		}
	}
	ws, _, err := websocket.Dial(ctx, "wss://"+*host+"/ws", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
	})
	if err != nil {
		fatal(err.Error())
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)

	send := func(m protocol.Msg) {
		if err := ws.Write(ctx, websocket.MessageText, protocol.Encode(m)); err != nil {
			fatal(err.Error())
		}
	}
	next := func() protocol.Msg {
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				fatal(err.Error())
			}
			if typ == websocket.MessageText {
				m, _ := protocol.Decode(data)
				if m.Type == protocol.TypeError {
					fatal(m.Message)
				}
				return m
			}
		}
	}

	hn, _ := os.Hostname()
	send(protocol.Msg{Type: protocol.TypeLogin, Username: *user, Password: pw, Label: "termctl-guest@" + hn})
	m := next()
	if m.Type != protocol.TypeLoggedIn {
		fatal("unexpected reply: " + m.Type)
	}
	if len(m.Spaces) == 0 {
		fatal("no spaces granted to " + *user)
	}
	if *space == "" {
		*space = m.Spaces[0].ID
	}
	if m.NeedsConsent {
		fmt.Fprintf(os.Stderr, "\n%s\n\n", m.Notice)
		if !*accept {
			fmt.Fprint(os.Stderr, "Type 'yes' to accept: ")
			var ans string
			fmt.Scanln(&ans)
			if ans != "yes" {
				fatal("notice not accepted")
			}
		}
		send(protocol.Msg{Type: protocol.TypeConsent})
		next()
	}

	cols, rows := 100, 30
	interactive := *run == "" && term.IsTerminal(int(os.Stdin.Fd()))
	if interactive {
		if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			cols, rows = c, r
		}
	}
	send(protocol.Msg{Type: protocol.TypeCreateSession, Space: *space, Cols: uint16(cols), Rows: uint16(rows)})
	m = next()
	sid := m.ID
	fmt.Fprintf(os.Stderr, "[connected to space %s, session %s]\n", *space, sid)

	input := func(b []byte) {
		_ = ws.Write(ctx, websocket.MessageBinary, protocol.EncodeData(sid, b))
	}
	done := make(chan int, 1)
	go func() {
		for {
			typ, data, err := ws.Read(ctx)
			if err != nil {
				done <- 1
				return
			}
			if typ == websocket.MessageBinary {
				_, p, _ := protocol.DecodeData(data)
				os.Stdout.Write(p)
				continue
			}
			if msg, _ := protocol.Decode(data); msg.Type == protocol.TypeSessionClosed {
				if msg.Reason != "" {
					fmt.Fprintf(os.Stderr, "\r\n[session closed: %s]\r\n", msg.Reason)
				}
				done <- msg.ExitCode
				return
			}
		}
	}()

	if !interactive {
		time.Sleep(700 * time.Millisecond) // let the login shell start
		for _, line := range strings.Split(*run, "\n") {
			input([]byte(line + "\n"))
			time.Sleep(400 * time.Millisecond)
		}
		input([]byte("exit\n"))
		select {
		case code := <-done:
			os.Exit(code)
		case <-time.After(15 * time.Second):
			fatal("timed out")
		}
	}

	old, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fatal(err.Error())
	}
	defer term.Restore(int(os.Stdin.Fd()), old)
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() {
		for range winch {
			if c, r, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
				send(protocol.Msg{Type: protocol.TypeResize, ID: sid, Cols: uint16(c), Rows: uint16(r)})
			}
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				return
			}
			input(buf[:n])
		}
	}()
	code := <-done
	term.Restore(int(os.Stdin.Fd()), old)
	os.Exit(code)
}

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "termctl-guest:", msg)
	os.Exit(1)
}
