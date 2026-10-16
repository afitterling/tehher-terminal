package wsapi

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/config"
	"github.com/sp33c/termctl-agent/internal/hostkey"
	"github.com/sp33c/termctl-agent/internal/ptyhost"
	"github.com/sp33c/termctl-agent/internal/relayauth"
	"github.com/sp33c/termctl-agent/internal/spaces"
	"github.com/sp33c/termctl-agent/protocol"
)

// fakePodman stands in for podman: containers are always "running" and
// `exec` just starts an interactive /bin/sh, so guest sessions can be driven
// end-to-end without a VM.
const fakePodman = `#!/bin/sh
shift 2 # --connection NAME
case "$1" in
  container) echo running ;;
  exec) PS1='$ ' exec /bin/sh -i ;;
  *) exit 0 ;;
esac
`

type env struct {
	srv    *Server
	url    string
	auditD string
	recD   string
	cfg    *config.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	podman := filepath.Join(dir, "podman")
	os.WriteFile(podman, []byte(fakePodman), 0o755)

	cfg, _ := config.Open(filepath.Join(dir, "settings.json"))
	st := cfg.Get()
	st.PodmanPath = podman
	st.SandboxRoot = filepath.Join(dir, "sandbox")
	st.SharedPaths = []string{dir}
	if err := cfg.Put(st); err != nil {
		t.Fatal(err)
	}
	store, _ := auth.NewStore(dir)
	sp, _ := spaces.OpenStore(filepath.Join(dir, "spaces.json"))
	if _, err := sp.Put(spaces.Space{ID: "lab", Name: "Lab"}, true, spaces.NewValidator(st, dir, "")); err != nil {
		t.Fatal(err)
	}
	sp.Put(spaces.Space{ID: "ops", Name: "Ops"}, true, spaces.NewValidator(st, dir, ""))
	if _, err := store.CreateUser("bob", "correct horse battery", auth.UserSpec{Spaces: []string{"lab"}}); err != nil {
		t.Fatal(err)
	}
	auditD := filepath.Join(dir, "audit")
	log, _ := audit.Open(auditD)
	t.Cleanup(func() {
		log.Close()
		ents, _ := os.ReadDir(auditD)
		for _, e := range ents {
			clearFlags(filepath.Join(auditD, e.Name()))
		}
	})
	recD := filepath.Join(dir, "rec")
	s := &Server{
		Auth: store, Settings: cfg, Spaces: sp, Audit: log, Sessions: ptyhost.NewManager(),
		Driver:        &spaces.Driver{Runner: spaces.ExecRunner{}, Settings: cfg.Get},
		RecordingsDir: func() string { return recD },
	}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	return &env{srv: s, url: "ws" + strings.TrimPrefix(hs.URL, "http"), auditD: auditD, recD: recD, cfg: cfg}
}

type client struct {
	t   *testing.T
	ws  *websocket.Conn
	out strings.Builder
}

func dial(t *testing.T, e *env) *client {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, e.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return &client{t: t, ws: ws}
}

func (c *client) send(m protocol.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, protocol.Encode(m)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) input(id, s string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeData(id, []byte(s)))
}

// next returns the next control message, accumulating PTY output meanwhile.
func (c *client) next() protocol.Msg {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			c.t.Fatalf("read: %v (output so far %q)", err, c.out.String())
		}
		if typ == websocket.MessageBinary {
			_, p, _ := protocol.DecodeData(data)
			c.out.Write(p)
			continue
		}
		m, _ := protocol.Decode(data)
		return m
	}
}

func (c *client) waitOutput(sub string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for !strings.Contains(c.out.String(), sub) {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			c.t.Fatalf("waiting for %q: %v (output %q)", sub, err, c.out.String())
		}
		if typ == websocket.MessageBinary {
			_, p, _ := protocol.DecodeData(data)
			c.out.Write(p)
		}
	}
}

func TestGuestSessionLifecycle(t *testing.T) {
	e := newEnv(t)
	c := dial(t, e)

	c.send(protocol.Msg{Type: protocol.TypeLogin, Username: "bob", Password: "wrong password"})
	if m := c.next(); m.Type != protocol.TypeError {
		t.Fatalf("bad login: %+v", m)
	}
	c.send(protocol.Msg{Type: protocol.TypeLogin, Username: "bob", Password: "correct horse battery", Label: "test"})
	m := c.next()
	if m.Type != protocol.TypeLoggedIn || m.Role != protocol.RoleGuest || m.Token == "" || !m.NeedsConsent ||
		len(m.Spaces) != 1 || m.Spaces[0].ID != "lab" {
		t.Fatalf("login reply: %+v", m)
	}

	// No session before the recording notice is accepted.
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Space: "lab"})
	if m := c.next(); m.Type != protocol.TypeError || !strings.Contains(m.Message, "notice") {
		t.Fatalf("expected consent error, got %+v", m)
	}
	c.send(protocol.Msg{Type: protocol.TypeConsent})
	if m := c.next(); m.Type != protocol.TypeConsentOK {
		t.Fatalf("consent: %+v", m)
	}
	// Ungranted space.
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Space: "ops"})
	if m := c.next(); m.Type != protocol.TypeError {
		t.Fatalf("ungranted space allowed: %+v", m)
	}
	// Granted space; a guest-supplied cmd is ignored.
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Space: "lab", Cmd: "/bin/zsh", Cols: 80, Rows: 24})
	m = c.next()
	if m.Type != protocol.TypeSessionStarted || m.Space != "lab" {
		t.Fatalf("create: %+v", m)
	}
	sid := m.ID
	sess, _ := e.srv.Sessions.Get(sid)
	if sess.Meta.Role != auth.RoleGuest || sess.Meta.Space != "lab" || sess.Title != "Lab" {
		t.Fatalf("session meta: %+v", sess.Meta)
	}
	c.input(sid, "echo marker-$((20+22))\n")
	c.waitOutput("marker-42")

	// Admin removes the grant -> the sweeper ends the session.
	e.srv.Auth.UpdateUser("bob", auth.UserSpec{Spaces: []string{"ops"}})
	e.srv.Sweep()
	m = c.next()
	if m.Type != protocol.TypeSessionClosed || m.ID != sid || m.Reason != "space no longer granted" {
		t.Fatalf("expected forced close, got %+v", m)
	}

	// Audit trail.
	time.Sleep(100 * time.Millisecond)
	ents, _ := audit.Query(e.auditD, audit.Filter{Limit: 100})
	types := map[string]audit.Entry{}
	for _, en := range ents {
		if _, seen := types[en.Type]; !seen {
			types[en.Type] = en
		}
	}
	for _, want := range []string{"login_fail", "login", "session_denied", "consent_ack", "session_start", "session_end"} {
		if _, ok := types[want]; !ok {
			t.Errorf("audit missing %s", want)
		}
	}
	end := types["session_end"]
	if end.Actor != "bob" || end.Space != "lab" || !strings.Contains(string(end.Data), "recordingSha256") {
		t.Errorf("session_end entry: %+v %s", end, end.Data)
	}
	if res, _ := audit.Verify(e.auditD); !res.OK {
		t.Errorf("chain broken: %+v", res)
	}
	recs, _ := filepath.Glob(filepath.Join(e.recD, "lab", "*.cast.gz"))
	if len(recs) != 1 {
		t.Errorf("want one recording, got %v", recs)
	}
}

func TestGuestsDisabledKillSwitch(t *testing.T) {
	e := newEnv(t)
	st := e.cfg.Get()
	st.GuestsEnabled = false
	e.cfg.Put(st)
	c := dial(t, e)
	c.send(protocol.Msg{Type: protocol.TypeLogin, Username: "bob", Password: "correct horse battery"})
	if m := c.next(); m.Type != protocol.TypeError {
		t.Fatalf("login with guests disabled: %+v", m)
	}
}

func TestOwnerCannotBeImpersonatedByGuestToken(t *testing.T) {
	e := newEnv(t)
	c := dial(t, e)
	c.send(protocol.Msg{Type: protocol.TypeLogin, Username: "bob", Password: "correct horse battery"})
	tok := c.next().Token
	c2 := dial(t, e)
	c2.send(protocol.Msg{Type: protocol.TypeHello, Token: tok})
	if m := c2.next(); m.Type != protocol.TypeHelloOK || m.Role != protocol.RoleGuest {
		t.Fatalf("guest token hello: %+v", m)
	}
	// Without a space a guest gets nothing, even with a cmd.
	c2.send(protocol.Msg{Type: protocol.TypeCreateSession, Cmd: "/bin/sh"})
	if m := c2.next(); m.Type != protocol.TypeError {
		t.Fatalf("guest got a host shell: %+v", m)
	}
}

func pairOwner(t *testing.T, e *env) *client {
	c := dial(t, e)
	code, _ := e.srv.Auth.PairingCode()
	c.send(protocol.Msg{Type: protocol.TypePair, Code: code, Label: "test-phone"})
	if m := c.next(); m.Type != protocol.TypePaired || m.Role != protocol.RoleOwner {
		t.Fatalf("pair: %+v", m)
	}
	return c
}

func TestOwnerCwdAllowList(t *testing.T) {
	e := newEnv(t)
	allowed := t.TempDir()
	st := e.cfg.Get()
	st.OwnerStartDir, st.AllowedDirs = allowed, []string{allowed}
	if err := e.cfg.Put(st); err != nil {
		t.Fatal(err)
	}
	c := pairOwner(t, e)
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Cmd: "/bin/sh", Cwd: "/etc"})
	if m := c.next(); m.Type != protocol.TypeError || m.Message != "folder not allowed" {
		t.Fatalf("cwd outside allow-list: %+v", m)
	}
	sub := filepath.Join(allowed, "proj")
	os.Mkdir(sub, 0o755)
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Cmd: "/bin/sh", Cwd: sub})
	m := c.next()
	if m.Type != protocol.TypeSessionStarted {
		t.Fatalf("cwd inside allow-list: %+v", m)
	}
	c.input(m.ID, "pwd\n")
	real, _ := filepath.EvalSymlinks(sub)
	c.waitOutput(real)
}

func TestOwnerSpaceSessionIsRecorded(t *testing.T) {
	e := newEnv(t)
	c := pairOwner(t, e)
	c.send(protocol.Msg{Type: protocol.TypeCreateSession, Space: "ops"})
	m := c.next()
	if m.Type != protocol.TypeSessionStarted || m.Space != "ops" {
		t.Fatalf("owner space session: %+v", m)
	}
	sess, _ := e.srv.Sessions.Get(m.ID)
	if sess.Meta.Recording == "" || sess.Meta.Role != auth.RoleOwner {
		t.Fatalf("owner space session must be recorded: %+v", sess.Meta)
	}
}

func TestRelaySubjectBinding(t *testing.T) {
	c := &conn{via: "relay", relaySubject: "guest:bob"}
	if !c.bindRelay(auth.Identity{Role: auth.RoleGuest, User: "bob"}, false) {
		t.Fatal("bob's token rejected for bob")
	}
	if c.bindRelay(auth.Identity{Role: auth.RoleGuest, User: "amy"}, false) {
		t.Fatal("bob's relay token accepted for amy")
	}
	if c.bindRelay(auth.Identity{Role: auth.RoleOwner}, false) || c.bindRelay(auth.Identity{}, true) {
		t.Fatal("guest relay token accepted for owner access or pairing")
	}
	lan := &conn{via: "lan"}
	if !lan.bindRelay(auth.Identity{Role: auth.RoleGuest, User: "amy"}, false) {
		t.Fatal("LAN clients are not bound")
	}
}

func TestRelayTokenIssuedOnLogin(t *testing.T) {
	e := newEnv(t)
	key, _ := hostkey.LoadOrCreate(filepath.Join(t.TempDir(), "k"))
	e.srv.RelayAuth = relayauth.New("hosthosthosthost", key, "")
	c := dial(t, e)
	c.send(protocol.Msg{Type: protocol.TypeLogin, Username: "bob", Password: "correct horse battery"})
	m := c.next()
	claims, err := hostkey.VerifyAccess(key.PublicKey(), m.RelayToken, time.Now())
	if err != nil || claims.Subject != "guest:bob" || claims.Host != "hosthosthosthost" {
		t.Fatalf("relay token: %+v %v", claims, err)
	}
}
