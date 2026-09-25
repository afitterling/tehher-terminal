// Package wsapi implements the WebSocket endpoint: it authenticates a phone
// (owner pairing token or guest login), then multiplexes control messages and
// PTY data over one connection. Owner sessions are local shells; guest
// sessions run inside the guest's Podman space and are always recorded.
package wsapi

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"crypto/tls"

	"github.com/coder/websocket"
	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/config"
	"github.com/sp33c/termctl-agent/internal/ptyhost"
	"github.com/sp33c/termctl-agent/internal/relayauth"
	"github.com/sp33c/termctl-agent/internal/spaces"
	"github.com/sp33c/termctl-agent/internal/tunnel"
	"github.com/sp33c/termctl-agent/protocol"
)

const serverVersion = "1.1.0"

// Server handles WebSocket connections at /ws.
type Server struct {
	Auth     *auth.Store
	Settings *config.Store
	Spaces   *spaces.Store
	Driver   *spaces.Driver
	Audit    *audit.Log
	Sessions *ptyhost.Manager
	// RecordingsDir is where session recordings go.
	RecordingsDir func() string
	// RelayAuth issues relay access tokens; nil when the relay is off.
	RelayAuth *relayauth.Auth
	// OnSessionEnd runs after each session_end entry (e.g. anchor the log).
	OnSessionEnd func()

	connSeq atomic.Uint64
	spaceMu sync.Mutex // serialises container start-up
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
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		via, _ := r.Context().Value(viaKey{}).(string)
		subject, _ := r.Context().Value(subjectKey{}).(string)
		cn := &conn{srv: s, ws: c, ip: ip, via: via, relaySubject: subject, id: s.connSeq.Add(1)}
		cn.run(r.Context())
	}
}

type viaKey struct{}
type subjectKey struct{}

// TagConn is an http.Server ConnContext hook that marks connections arriving
// through the relay tunnel, so the audit log records how a client came in.
func TagConn(ctx context.Context, c net.Conn) context.Context {
	if tc, ok := c.(*tls.Conn); ok {
		c = tc.NetConn()
	}
	if tc, ok := c.(*tunnel.Conn); ok {
		ctx = context.WithValue(ctx, subjectKey{}, tc.Subject)
		return context.WithValue(ctx, viaKey{}, "relay")
	}
	return context.WithValue(ctx, viaKey{}, "lan")
}

// Sweep ends sessions whose access is gone: for every session a revoked or
// expired token; for guests also a disabled user, closed access window,
// removed grant, guests switched off, or idling too long. Run periodically and right after every admin change.
func (s *Server) Sweep() {
	st := s.Settings.Get()
	idle := time.Duration(st.GuestIdleMinutes) * time.Minute
	for _, sess := range s.Sessions.All() {
		id, ok := s.Auth.Recheck(auth.Identity{TokenID: sess.Meta.TokenID})
		if sess.Meta.Role != auth.RoleGuest {
			if !ok {
				sess.Kill("device revoked")
			}
			continue
		}
		switch {
		case !st.GuestsEnabled:
			sess.Kill("guest access disabled")
		case !ok:
			sess.Kill("access revoked or expired")
		case !id.CanUseSpace(sess.Meta.Space):
			sess.Kill("space no longer granted")
		case idle > 0 && sess.Idle() > idle:
			sess.Kill("idle timeout")
		}
	}
}

// cleanupEphemeral removes an ephemeral space's container once its last
// session has ended, discarding its in-memory home.
func (s *Server) cleanupEphemeral(space string) {
	if space == "" {
		return
	}
	sp, ok := s.Spaces.Get(space)
	if !ok || !sp.Ephemeral {
		return
	}
	if len(s.Sessions.Where(func(x *ptyhost.Session) bool { return x.Meta.Space == space })) > 0 {
		return
	}
	go func() {
		s.spaceMu.Lock()
		defer s.spaceMu.Unlock()
		if len(s.Sessions.Where(func(x *ptyhost.Session) bool { return x.Meta.Space == space })) > 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.Driver.Remove(ctx, space); err != nil {
			log.Printf("ephemeral space %s: %v", space, err)
			return
		}
		s.Audit.Must(audit.Event{Type: "space_discarded", Role: "system", Actor: "agent", Space: space,
			Data: map[string]string{"reason": "ephemeral space: last session ended"}})
	}()
}

// KillSession ends one session on behalf of the admin.
func (s *Server) KillSession(id, reason string) bool {
	sess, ok := s.Sessions.Get(id)
	if !ok {
		return false
	}
	sess.Kill(reason)
	return true
}

// RunSweeper calls Sweep every interval until ctx is done.
func (s *Server) RunSweeper(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Sweep()
		}
	}
}

// conn is the per-connection state machine.
type conn struct {
	srv *Server
	ws  *websocket.Conn
	ip  string
	via string // "lan" or "relay"
	// relaySubject is the relay access token subject for relayed clients;
	// the identity they authenticate as must match it.
	relaySubject string
	id           uint64
	writeMu      sync.Mutex // serialises concurrent writes from session readers
	ident        *auth.Identity
}

func (c *conn) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer c.teardown()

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

// teardown kills this connection's sessions (they can't be reattached) and
// logs the disconnect.
func (c *conn) teardown() {
	for _, s := range c.srv.Sessions.Where(func(x *ptyhost.Session) bool { return x.Meta.ConnID == c.id }) {
		s.Kill("client disconnected")
	}
	if c.ident != nil {
		c.audit(audit.Event{Type: "disconnect"})
	}
}

func (c *conn) audit(ev audit.Event) {
	if c.ident != nil {
		if ev.Actor == "" {
			ev.Actor = c.ident.Actor()
		}
		if ev.Role == "" {
			ev.Role = c.ident.Role
		}
	}
	if ev.IP == "" {
		ev.IP = c.ip
	}
	if c.via == "relay" {
		ev.Data = withVia(ev.Data, c.relaySubject)
	}
	c.srv.Audit.Must(ev)
}

// withVia adds "via":"relay" to an event's data.
func withVia(d any, subject string) any {
	switch m := d.(type) {
	case nil:
		return map[string]string{"via": "relay", "relaySubject": subject}
	case map[string]string:
		c := map[string]string{"via": "relay", "relaySubject": subject}
		for k, v := range m {
			c[k] = v
		}
		return c
	case map[string]any:
		c := map[string]any{"via": "relay", "relaySubject": subject}
		for k, v := range m {
			c[k] = v
		}
		return c
	}
	return d
}

// handleControl processes one JSON control frame. Returns false to drop the
// connection (e.g. failed auth).
func (c *conn) handleControl(ctx context.Context, data []byte) bool {
	msg, err := protocol.Decode(data)
	if err != nil {
		c.sendErr("bad message")
		return true
	}

	// Gate everything except hello/pair/login behind authentication.
	if c.ident == nil && msg.Type != protocol.TypeHello && msg.Type != protocol.TypePair && msg.Type != protocol.TypeLogin {
		c.sendErr("not authenticated")
		return true
	}

	// A token revoked while connected ends the connection on its next message.
	if c.ident != nil {
		if _, ok := c.srv.Auth.Recheck(*c.ident); !ok {
			c.audit(audit.Event{Type: "auth_revoked"})
			c.sendErr("access revoked")
			return false
		}
	}

	switch msg.Type {
	case protocol.TypeHello:
		id, ok := c.srv.Auth.Lookup(msg.Token, c.ip)
		if ok && id.Role == auth.RoleGuest && !c.srv.Settings.Get().GuestsEnabled {
			ok = false
		}
		if !ok {
			if msg.Token != "" {
				c.audit(audit.Event{Type: "auth_fail", Data: map[string]string{"reason": "unknown, revoked or expired token"}})
			}
			c.send(protocol.Msg{Type: protocol.TypeNeedPairing})
			return true
		}
		if !c.bindRelay(id, false) {
			c.audit(audit.Event{Type: "auth_fail", Data: map[string]string{"reason": "relay access token issued to a different identity"}})
			c.sendErr("this relay access token belongs to someone else")
			return false
		}
		c.ident = &id
		c.audit(audit.Event{Type: "connect", Data: map[string]string{"auth": "token", "device": id.Label, "via": c.via}})
		reply := c.welcome(protocol.TypeHelloOK)
		c.send(reply)

	case protocol.TypePair:
		label := msg.Label
		if label == "" {
			label = "iphone"
		}
		token, id, err := c.srv.Auth.Pair(msg.Code, label, c.ip)
		if err != nil {
			c.audit(audit.Event{Type: "pair_fail", Data: map[string]string{"error": err.Error()}})
			c.sendErr(clientAuthError(err, "pairing failed"))
			return true
		}
		if !c.bindRelay(id, true) {
			c.audit(audit.Event{Type: "auth_fail", Data: map[string]string{"reason": "relay access token issued to a different identity"}})
			c.sendErr("this relay access token belongs to someone else")
			return false
		}
		c.ident = &id
		c.audit(audit.Event{Type: "pair", Data: map[string]string{"device": label, "tokenId": id.TokenID, "via": c.via}})
		reply := c.welcome(protocol.TypePaired)
		reply.Token = token
		c.send(reply)

	case protocol.TypeLogin:
		st := c.srv.Settings.Get()
		if !st.GuestsEnabled {
			c.audit(audit.Event{Type: "login_fail", Actor: msg.Username, Role: auth.RoleGuest, Data: map[string]string{"error": "guest access disabled"}})
			c.sendErr("guest access is disabled on this host")
			return true
		}
		token, id, err := c.srv.Auth.Login(msg.Username, msg.Password, msg.Label, c.ip,
			time.Duration(st.GuestTokenTTLHours)*time.Hour)
		if err != nil {
			c.audit(audit.Event{Type: "login_fail", Actor: msg.Username, Role: auth.RoleGuest, Data: map[string]string{"error": err.Error()}})
			c.sendErr(clientAuthError(err, "invalid username or password"))
			return true
		}
		if !c.bindRelay(id, false) {
			c.audit(audit.Event{Type: "auth_fail", Data: map[string]string{"reason": "relay access token issued to a different identity"}})
			c.sendErr("this relay access token belongs to someone else")
			return false
		}
		c.ident = &id
		c.audit(audit.Event{Type: "login", Data: map[string]string{"device": id.Label, "tokenId": id.TokenID, "via": c.via}})
		reply := c.welcome(protocol.TypeLoggedIn)
		reply.Token = token
		c.send(reply)

	case protocol.TypeConsent:
		if c.ident.Role != auth.RoleGuest {
			return true
		}
		notice := c.srv.Settings.Get().ConsentNotice
		ver := auth.NoticeVersion(notice)
		if err := c.srv.Auth.RecordConsent(c.ident.User, ver); err != nil {
			c.sendErr("could not record consent")
			return true
		}
		c.audit(audit.Event{Type: "consent_ack", Data: map[string]string{"version": ver, "notice": notice}})
		c.send(protocol.Msg{Type: protocol.TypeConsentOK})

	case protocol.TypeListSessions:
		c.send(protocol.Msg{Type: protocol.TypeSessions, Sessions: c.mySessions(), Spaces: c.mySpaces()})

	case protocol.TypeCreateSession:
		switch {
		case c.ident.Role == auth.RoleGuest:
			// Starting a container can take a few seconds; don't block the
			// read loop (other sessions keep streaming input).
			go c.createGuestSession(ctx, msg)
		case msg.Space != "":
			go c.createSpaceSession(ctx, msg) // owner shell inside a space
		default:
			c.createOwnerSession(ctx, msg)
		}

	case protocol.TypeResize:
		if sess, ok := c.mine(msg.ID); ok {
			_ = sess.Resize(msg.Cols, msg.Rows)
		}

	case protocol.TypeClose:
		if sess, ok := c.mine(msg.ID); ok {
			sess.Kill("closed by client")
		}
	}
	return true
}

// welcome builds the hello_ok / paired / logged_in reply.
func (c *conn) welcome(typ string) protocol.Msg {
	m := protocol.Msg{Type: typ, ServerVersion: serverVersion, Role: c.ident.Role, RelayToken: c.relayToken(*c.ident)}
	if c.ident.Role == auth.RoleGuest {
		notice := c.srv.Settings.Get().ConsentNotice
		m.Spaces = c.mySpaces()
		m.Notice = notice
		m.NeedsConsent = !c.srv.Auth.HasConsented(c.ident.User, auth.NoticeVersion(notice))
	}
	return m
}

// bindRelay checks that a relayed client authenticates as the identity its
// relay access token was issued to (a token for guest:bob can't be used to
// log in as alice). Pairing over the relay needs an owner token.
func (c *conn) bindRelay(id auth.Identity, pairing bool) bool {
	if c.via != "relay" || c.relaySubject == "" {
		return true
	}
	switch {
	case pairing:
		return strings.HasPrefix(c.relaySubject, "owner:")
	case id.Role == auth.RoleGuest:
		return c.relaySubject == relayauth.Guest(id.User)
	default:
		return strings.HasPrefix(c.relaySubject, "owner:")
	}
}

// relayToken issues a fresh relay access token for this identity, or "".
func (c *conn) relayToken(id auth.Identity) string {
	ra := c.srv.RelayAuth
	if ra == nil {
		return ""
	}
	var tok string
	var err error
	if id.Role == auth.RoleGuest {
		u, _ := c.srv.Auth.GetUser(id.User)
		tok, _, err = ra.Issue(relayauth.Guest(id.User), ra.GuestExpiry(u.AccessUntil))
	} else {
		tok, _, err = ra.Issue(relayauth.Owner(id.TokenID), time.Now().Add(relayauth.OwnerTTL))
	}
	if err != nil {
		return ""
	}
	return tok
}

func clientAuthError(err error, generic string) string {
	var rl auth.RateLimitedError
	if errors.As(err, &rl) {
		return rl.Error()
	}
	return generic
}

func (c *conn) mine(id string) (*ptyhost.Session, bool) {
	s, ok := c.srv.Sessions.Get(id)
	if !ok || s.Meta.ConnID != c.id {
		return nil, false
	}
	return s, true
}

func (c *conn) mySessions() []protocol.SessionInfo {
	var out []protocol.SessionInfo
	for _, s := range c.srv.Sessions.Where(func(x *ptyhost.Session) bool { return x.Meta.ConnID == c.id }) {
		out = append(out, protocol.SessionInfo{ID: s.ID, Title: s.Title, Cols: s.Cols, Rows: s.Rows, Space: s.Meta.Space})
	}
	return out
}

func (c *conn) mySpaces() []protocol.SpaceInfo {
	if c.ident.Role != auth.RoleGuest {
		return nil
	}
	id, ok := c.srv.Auth.Recheck(*c.ident)
	if !ok {
		return nil
	}
	out := []protocol.SpaceInfo{}
	for _, sid := range id.Spaces {
		if sp, ok := c.srv.Spaces.Get(sid); ok {
			out = append(out, protocol.SpaceInfo{ID: sp.ID, Name: sp.Name})
		}
	}
	return out
}

func (c *conn) meta(space string) ptyhost.Meta {
	return ptyhost.Meta{Role: c.ident.Role, Actor: c.ident.Actor(), TokenID: c.ident.TokenID,
		Space: space, IP: c.ip, ConnID: c.id}
}

func (c *conn) createOwnerSession(ctx context.Context, msg protocol.Msg) {
	st := c.srv.Settings.Get()
	spec := ptyhost.OwnerSpec(msg.Cmd, msg.Cols, msg.Rows)
	spec.Dir = st.OwnerStartDir
	if msg.Cwd != "" {
		dir, ok := allowedDir(msg.Cwd, st.AllowedDirs)
		if !ok {
			c.audit(audit.Event{Type: "session_denied", Data: map[string]string{"reason": "folder not allowed", "cwd": msg.Cwd}})
			c.sendErr("folder not allowed")
			return
		}
		spec.Dir = dir
	}
	spec.Meta = c.meta("")
	id := c.srv.Sessions.NextID()
	sess, err := c.srv.Sessions.Create(id, spec)
	if err != nil {
		c.sendErr("create failed: " + err.Error())
		return
	}
	var rec *audit.Recorder
	if st.RecordOwnerSessions {
		rec = c.attachRecorder(sess, "_owner")
	}
	c.audit(audit.Event{Type: "session_start", Session: sess.ID, Data: map[string]any{
		"argv": spec.Argv, "cwd": spec.Dir, "cols": sess.Cols, "rows": sess.Rows, "recorded": rec != nil}})
	c.send(protocol.Msg{Type: protocol.TypeSessionStarted, ID: sess.ID})
	go c.pump(ctx, sess, rec)
}

// allowedDir canonicalises dir and checks it is an existing folder inside one
// of the allowed folders.
func allowedDir(dir string, allowed []string) (string, bool) {
	if !filepath.IsAbs(dir) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", false
	}
	return real, config.UnderAny(real, config.CanonicalAll(allowed))
}

func (c *conn) createGuestSession(ctx context.Context, msg protocol.Msg) {
	st := c.srv.Settings.Get()
	fail := func(reason, client string) {
		c.audit(audit.Event{Type: "session_denied", Space: msg.Space, Data: map[string]string{"reason": reason}})
		c.sendErr(client)
	}
	if !st.GuestsEnabled {
		fail("guest access disabled", "guest access is disabled on this host")
		return
	}
	id, ok := c.srv.Auth.Recheck(*c.ident)
	if !ok {
		fail("access revoked or expired", "your access has ended")
		return
	}
	if !id.CanUseSpace(msg.Space) {
		fail("space not granted", "you don't have access to that space")
		return
	}
	if !c.srv.Auth.HasConsented(id.User, auth.NoticeVersion(st.ConsentNotice)) {
		fail("recording notice not accepted", "you must accept the recording notice first")
		return
	}
	c.createSpaceSession(ctx, msg)
}

// createSpaceSession opens a shell inside a space (for a guest after their
// checks, or for the owner directly). Space sessions are always recorded.
func (c *conn) createSpaceSession(ctx context.Context, msg protocol.Msg) {
	st := c.srv.Settings.Get()
	fail := func(reason, client string) {
		c.audit(audit.Event{Type: "session_denied", Space: msg.Space, Data: map[string]string{"reason": reason}})
		c.sendErr(client)
	}
	sp, ok := c.srv.Spaces.Get(msg.Space)
	if !ok {
		fail("space does not exist", "that space no longer exists")
		return
	}
	n := len(c.srv.Sessions.Where(func(x *ptyhost.Session) bool { return x.Meta.Space == sp.ID }))
	if n >= st.MaxSessionsPerSpace {
		fail("session limit reached", "too many open sessions in this space")
		return
	}

	c.srv.spaceMu.Lock()
	ectx, cancel := context.WithTimeout(ctx, 90*time.Second)
	err := c.srv.Driver.Ensure(ectx, sp)
	cancel()
	c.srv.spaceMu.Unlock()
	if err != nil {
		log.Printf("space %s: %v", sp.ID, err)
		fail("space failed to start: "+err.Error(), "the space could not be started; ask the administrator")
		return
	}

	sid := c.srv.Sessions.NextID()
	spec := ptyhost.Spec{
		Argv:  spaces.ExecArgv(st, sp.ID, sid),
		Env:   os.Environ(), // podman needs HOME/PATH; the space env is set via --env
		Title: sp.Name, Cols: msg.Cols, Rows: msg.Rows, Meta: c.meta(sp.ID),
	}
	sess, err := c.srv.Sessions.Create(sid, spec)
	if err != nil {
		fail("pty: "+err.Error(), "create failed")
		return
	}
	rec := c.attachRecorder(sess, sp.ID)
	if rec == nil {
		// Space sessions must be recorded; refuse rather than run unrecorded.
		sess.Kill("recording unavailable")
		c.srv.Sessions.Remove(sid)
		fail("recording could not be started", "the session could not be recorded; ask the administrator")
		return
	}
	c.audit(audit.Event{Type: "session_start", Space: sp.ID, Session: sid, Data: map[string]any{
		"container": spaces.ContainerName(sp.ID), "cols": sess.Cols, "rows": sess.Rows,
		"recording": rec.Path(), "ephemeral": sp.Ephemeral}})
	c.send(protocol.Msg{Type: protocol.TypeSessionStarted, ID: sid, Space: sp.ID})
	go c.pump(ctx, sess, rec)
}

func (c *conn) attachRecorder(sess *ptyhost.Session, space string) *audit.Recorder {
	rec, err := audit.NewRecorder(c.srv.RecordingsDir(), space, sess.ID, sess.Title, sess.Cols, sess.Rows)
	if err != nil {
		log.Printf("recorder: %v", err)
		return nil
	}
	sess.Rec = rec
	sess.Meta.Recording = rec.Path()
	return rec
}

// handleData routes a binary frame's payload to the target session's stdin.
func (c *conn) handleData(data []byte) {
	if c.ident == nil {
		return
	}
	id, payload, err := protocol.DecodeData(data)
	if err != nil {
		return
	}
	if sess, ok := c.mine(id); ok {
		_, _ = sess.Write(payload)
	}
}

// pump streams a session's PTY output to the phone until the shell exits,
// then finalises the recording and audit entry.
func (c *conn) pump(ctx context.Context, sess *ptyhost.Session, rec *audit.Recorder) {
	buf := make([]byte, 32*1024)
	for {
		n, err := sess.Read(buf)
		if n > 0 {
			c.writeMu.Lock()
			werr := c.ws.Write(ctx, websocket.MessageBinary, protocol.EncodeData(sess.ID, buf[:n]))
			c.writeMu.Unlock()
			if werr != nil {
				sess.Kill("client disconnected")
				break
			}
		}
		if err != nil {
			break
		}
	}
	sess.Close()
	exit := sess.Wait()
	c.srv.Sessions.Remove(sess.ID)
	reason := sess.KillReason()
	c.srv.cleanupEphemeral(sess.Meta.Space)

	data := map[string]any{"exitCode": exit, "durationSec": int(time.Since(sess.Meta.Started).Seconds())}
	if reason != "" {
		data["reason"] = reason
	}
	if rec != nil {
		info, err := rec.Close()
		data["recording"] = info.Path
		data["recordingSha256"] = info.SHA256
		data["recordingBytes"] = info.Bytes
		if err != nil {
			data["recordingError"] = err.Error()
		}
	}
	c.audit(audit.Event{Type: "session_end", Space: sess.Meta.Space, Session: sess.ID,
		Actor: sess.Meta.Actor, Role: sess.Meta.Role, Data: data})
	if c.srv.OnSessionEnd != nil {
		c.srv.OnSessionEnd()
	}
	c.send(protocol.Msg{Type: protocol.TypeSessionClosed, ID: sess.ID, ExitCode: exit, Reason: reason})
}

func (c *conn) send(m protocol.Msg) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, protocol.Encode(m))
}

func (c *conn) sendErr(msg string) {
	log.Printf("ws error: %s", msg)
	c.send(protocol.Msg{Type: protocol.TypeError, Message: msg})
}
