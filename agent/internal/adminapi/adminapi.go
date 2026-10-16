// Package adminapi is the local admin interface used by the macOS host app:
// HTTP+JSON over a unix socket that only the Mac user can open (mode 0600 in
// a 0700 directory). It is never exposed on the network.
package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sp33c/termctl-agent/internal/anchor"
	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/config"
	"github.com/sp33c/termctl-agent/internal/ptyhost"
	"github.com/sp33c/termctl-agent/internal/relayauth"
	"github.com/sp33c/termctl-agent/internal/spaces"
	"github.com/sp33c/termctl-agent/internal/tunnel"
	"github.com/sp33c/termctl-agent/internal/wsapi"
)

// Status is static agent info for the app.
type Status struct {
	Host           string         `json:"host"`
	Port           int            `json:"port"`
	Fingerprint    string         `json:"fingerprint"`
	PairingCode    string         `json:"pairingCode"` // "" = no pairing window open
	PairingExpires time.Time      `json:"pairingExpires,omitzero"`
	Relay          *tunnel.Status `json:"relay,omitempty"`
	SignPublicKey  string         `json:"signPublicKey"`
	Version        string         `json:"version"`
	ConfigDir      string         `json:"configDir"`
	AuditDir       string         `json:"auditDir"`
}

// API wires the admin endpoints to the agent's stores.
type API struct {
	Auth      *auth.Store
	Settings  *config.Store
	Spaces    *spaces.Store
	Driver    *spaces.Driver
	Audit     *audit.Log
	Sessions  *ptyhost.Manager
	WS        *wsapi.Server
	Status    func() Status
	ConfigDir string
	// RecordingsDir is where session recordings live.
	RecordingsDir func() string
	// Restart is called when settings that need a restart (port, bind, audit
	// folder) change; may be nil.
	RestartNeeded func(old, new config.Settings) bool
	// RelayAuth issues relay tokens / revocations; nil when the relay is off.
	RelayAuth *relayauth.Auth
	// Anchor checks anchored chain heads; nil when anchoring is off.
	Anchor *anchor.Anchorer
}

func (a *API) revokeRelay(subject string) {
	if a.RelayAuth != nil {
		a.RelayAuth.Revoke(subject)
		a.log("relay_revoke", audit.Event{Data: map[string]string{"subject": subject}})
	}
}

// Serve listens on the unix socket at path until ctx is done.
func (a *API) Serve(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
		os.Remove(path)
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Handler returns the routed admin API.
func (a *API) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/status", a.getStatus)
	m.HandleFunc("POST /v1/pairing", a.openPairing)
	m.HandleFunc("GET /v1/settings", a.getSettings)
	m.HandleFunc("PUT /v1/settings", a.putSettings)
	m.HandleFunc("POST /v1/settings/validate", a.validateSettings)
	m.HandleFunc("GET /v1/fs/list", a.fsList)

	m.HandleFunc("GET /v1/podman", a.podmanHealth)
	m.HandleFunc("POST /v1/podman/start-machine", a.podmanStart)
	m.HandleFunc("POST /v1/podman/build-image", a.podmanBuild)

	m.HandleFunc("GET /v1/spaces", a.listSpaces)
	m.HandleFunc("POST /v1/spaces", a.createSpace)
	m.HandleFunc("GET /v1/spaces/{id}", a.getSpace)
	m.HandleFunc("PUT /v1/spaces/{id}", a.updateSpace)
	m.HandleFunc("DELETE /v1/spaces/{id}", a.deleteSpace)
	m.HandleFunc("POST /v1/spaces/{id}/start", a.startSpace)
	m.HandleFunc("POST /v1/spaces/{id}/stop", a.stopSpace)

	m.HandleFunc("GET /v1/users", a.listUsers)
	m.HandleFunc("POST /v1/users", a.createUser)
	m.HandleFunc("PUT /v1/users/{name}", a.updateUser)
	m.HandleFunc("DELETE /v1/users/{name}", a.deleteUser)
	m.HandleFunc("POST /v1/users/{name}/password", a.setPassword)
	m.HandleFunc("POST /v1/users/{name}/invite", a.invite)

	m.HandleFunc("GET /v1/devices", a.listDevices)
	m.HandleFunc("DELETE /v1/devices/{id}", a.revokeDevice)

	m.HandleFunc("GET /v1/sessions", a.listSessions)
	m.HandleFunc("DELETE /v1/sessions/{id}", a.killSession)

	m.HandleFunc("GET /v1/audit", a.queryAudit)
	m.HandleFunc("POST /v1/audit/verify", a.verifyAudit)
	m.HandleFunc("GET /v1/recordings", a.getRecording)
	m.HandleFunc("GET /v1/recordings/commands", a.recordingCommands)
	return m
}

// ---- helpers

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		fail(w, http.StatusBadRequest, fmt.Errorf("bad request body: %w", err))
		return false
	}
	return true
}

func (a *API) log(typ string, ev audit.Event) {
	ev.Type = typ
	ev.Role = "admin"
	if ev.Actor == "" {
		ev.Actor = "admin"
	}
	a.Audit.Must(ev)
}

// ---- status & settings

func (a *API) getStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Status())
}

// openPairing opens a 10-minute pairing window with a fresh code.
func (a *API) openPairing(w http.ResponseWriter, r *http.Request) {
	_, err := a.Auth.NewPairingCode(10 * time.Minute)
	if err != nil {
		fail(w, 500, err)
		return
	}
	a.log("pairing_open", audit.Event{Data: map[string]string{"window": "10m"}})
	writeJSON(w, 200, a.Status())
}

func (a *API) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Settings.Get())
}

func (a *API) putSettings(w http.ResponseWriter, r *http.Request) {
	var n config.Settings
	if !decode(w, r, &n) {
		return
	}
	old := a.Settings.Get()
	if err := a.Settings.Put(n); err != nil {
		var ve config.ValidationError
		if errors.As(err, &ve) {
			writeJSON(w, 400, map[string]any{"error": err.Error(), "errors": ve})
			return
		}
		fail(w, 400, err)
		return
	}
	cur := a.Settings.Get()
	restart := a.RestartNeeded != nil && a.RestartNeeded(old, cur)
	a.log("settings_change", audit.Event{Data: map[string]any{"old": old, "new": cur}})
	a.WS.Sweep()
	writeJSON(w, 200, map[string]any{"settings": cur, "restartRequired": restart})
}

// validateSettings is a dry run of PUT /v1/settings: it never saves.
func (a *API) validateSettings(w http.ResponseWriter, r *http.Request) {
	var n config.Settings
	if !decode(w, r, &n) {
		return
	}
	errs := []config.FieldError{}
	if err := n.Normalized().Validate(); err != nil {
		var ve config.ValidationError
		if errors.As(err, &ve) {
			errs = ve
		} else {
			errs = append(errs, config.FieldError{Field: "", Message: err.Error()})
		}
	}
	writeJSON(w, 200, map[string]any{"ok": len(errs) == 0, "errors": errs})
}

// fsList lists the sub-folders of an absolute path (for folder pickers in
// the setup TUI). Hidden folders only with hidden=1.
func (a *API) fsList(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p, _ = os.UserHomeDir()
	}
	p = config.ExpandHome(p)
	if !filepath.IsAbs(p) {
		fail(w, 400, errors.New("path must be absolute"))
		return
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		fail(w, 404, err)
		return
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		fail(w, 403, err)
		return
	}
	hidden := r.URL.Query().Get("hidden") == "1"
	type entry struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	out := []entry{}
	for _, e := range ents {
		if !hidden && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(real, e.Name())
		if fi, err := os.Stat(full); err == nil && fi.IsDir() {
			out = append(out, entry{e.Name(), full})
		}
	}
	parent := filepath.Dir(real)
	if parent == real {
		parent = ""
	}
	writeJSON(w, 200, map[string]any{"path": real, "parent": parent, "entries": out})
}

// ---- podman

func (a *API) podmanHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Driver.Health(r.Context()))
}

func (a *API) podmanStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if err := a.Driver.StartMachine(ctx); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, a.Driver.Health(r.Context()))
}

func (a *API) podmanBuild(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	out, err := a.Driver.BuildImage(ctx)
	a.log("image_build", audit.Event{Data: map[string]any{"image": a.Settings.Get().SpaceImage, "ok": err == nil}})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error(), "output": tail(out, 8000)})
		return
	}
	writeJSON(w, 200, map[string]string{"output": tail(out, 8000)})
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// ---- spaces

// SpaceView is a space plus its live state.
type SpaceView struct {
	spaces.Space
	State    string `json:"state"`
	HomeDir  string `json:"homeDir"`
	Sessions int    `json:"sessions"`
}

func (a *API) view(ctx context.Context, sp spaces.Space) SpaceView {
	state, err := a.Driver.Status(ctx, sp.ID)
	if err != nil {
		state = "unknown"
	}
	n := len(a.Sessions.Where(func(s *ptyhost.Session) bool { return s.Meta.Space == sp.ID }))
	return SpaceView{Space: sp, State: state, HomeDir: spaces.HomeDir(a.Settings.Get(), sp.ID), Sessions: n}
}

func (a *API) validator() spaces.Validator {
	return spaces.NewValidator(a.Settings.Get(), a.ConfigDir, a.Audit.Dir())
}

func (a *API) listSpaces(w http.ResponseWriter, r *http.Request) {
	out := []SpaceView{}
	for _, sp := range a.Spaces.List() {
		out = append(out, a.view(r.Context(), sp))
	}
	writeJSON(w, 200, out)
}

func (a *API) getSpace(w http.ResponseWriter, r *http.Request) {
	sp, ok := a.Spaces.Get(r.PathValue("id"))
	if !ok {
		fail(w, 404, spaces.ErrNoSpace)
		return
	}
	writeJSON(w, 200, a.view(r.Context(), sp))
}

func (a *API) createSpace(w http.ResponseWriter, r *http.Request) {
	var sp spaces.Space
	if !decode(w, r, &sp) {
		return
	}
	sp, err := a.Spaces.Put(sp, true, a.validator())
	if err != nil {
		fail(w, 400, err)
		return
	}
	if !sp.Ephemeral { // ephemeral homes live in memory only
		if err := os.MkdirAll(spaces.HomeDir(a.Settings.Get(), sp.ID), 0o755); err != nil {
			fail(w, 500, fmt.Errorf("create sandbox folder: %w", err))
			return
		}
	}
	a.log("space_create", audit.Event{Space: sp.ID, Data: sp})
	writeJSON(w, 201, a.view(r.Context(), sp))
}

func (a *API) updateSpace(w http.ResponseWriter, r *http.Request) {
	var sp spaces.Space
	if !decode(w, r, &sp) {
		return
	}
	sp.ID = r.PathValue("id")
	old, _ := a.Spaces.Get(sp.ID)
	sp, err := a.Spaces.Put(sp, false, a.validator())
	if err != nil {
		code := 400
		if errors.Is(err, spaces.ErrNoSpace) {
			code = 404
		}
		fail(w, code, err)
		return
	}
	// Mounts/limits/image are fixed at container creation: end sessions and
	// recreate the container on next use. The home folder is kept.
	for _, s := range a.Sessions.Where(func(s *ptyhost.Session) bool { return s.Meta.Space == sp.ID }) {
		s.Kill("space reconfigured by admin")
	}
	if err := a.Driver.Remove(r.Context(), sp.ID); err != nil {
		fail(w, 500, err)
		return
	}
	a.log("space_update", audit.Event{Space: sp.ID, Data: map[string]any{"old": old, "new": sp}})
	writeJSON(w, 200, a.view(r.Context(), sp))
}

func (a *API) deleteSpace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := a.Spaces.Get(id); !ok {
		fail(w, 404, spaces.ErrNoSpace)
		return
	}
	for _, s := range a.Sessions.Where(func(s *ptyhost.Session) bool { return s.Meta.Space == id }) {
		s.Kill("space deleted by admin")
	}
	if err := a.Driver.Remove(r.Context(), id); err != nil {
		fail(w, 500, err)
		return
	}
	if err := a.Spaces.Delete(id); err != nil {
		fail(w, 500, err)
		return
	}
	a.Auth.RemoveSpace(id)
	// The home folder is kept on purpose (evidence); the admin can delete it.
	a.log("space_delete", audit.Event{Space: id, Data: map[string]string{"homeDirKept": spaces.HomeDir(a.Settings.Get(), id)}})
	w.WriteHeader(204)
}

func (a *API) startSpace(w http.ResponseWriter, r *http.Request) {
	sp, ok := a.Spaces.Get(r.PathValue("id"))
	if !ok {
		fail(w, 404, spaces.ErrNoSpace)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := a.Driver.Ensure(ctx, sp); err != nil {
		fail(w, 500, err)
		return
	}
	a.log("space_start", audit.Event{Space: sp.ID})
	writeJSON(w, 200, a.view(r.Context(), sp))
}

func (a *API) stopSpace(w http.ResponseWriter, r *http.Request) {
	sp, ok := a.Spaces.Get(r.PathValue("id"))
	if !ok {
		fail(w, 404, spaces.ErrNoSpace)
		return
	}
	for _, s := range a.Sessions.Where(func(s *ptyhost.Session) bool { return s.Meta.Space == sp.ID }) {
		s.Kill("space stopped by admin")
	}
	if err := a.Driver.Stop(r.Context(), sp.ID); err != nil {
		fail(w, 500, err)
		return
	}
	a.log("space_stop", audit.Event{Space: sp.ID})
	writeJSON(w, 200, a.view(r.Context(), sp))
}

// ---- users

type createUserReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	auth.UserSpec
}

func (a *API) checkSpaces(ids []string) error {
	for _, id := range ids {
		if _, ok := a.Spaces.Get(id); !ok {
			return fmt.Errorf("unknown space %q", id)
		}
	}
	return nil
}

func (a *API) listUsers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Auth.Users())
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request) {
	var req createUserReq
	if !decode(w, r, &req) {
		return
	}
	if err := a.checkSpaces(req.Spaces); err != nil {
		fail(w, 400, err)
		return
	}
	u, err := a.Auth.CreateUser(req.Username, req.Password, req.UserSpec)
	if err != nil {
		code := 400
		if errors.Is(err, auth.ErrUserExists) {
			code = 409
		}
		fail(w, code, err)
		return
	}
	a.log("user_create", audit.Event{Data: map[string]any{"user": u.Username, "spec": req.UserSpec}})
	writeJSON(w, 201, u)
}

func (a *API) updateUser(w http.ResponseWriter, r *http.Request) {
	var spec auth.UserSpec
	if !decode(w, r, &spec) {
		return
	}
	if err := a.checkSpaces(spec.Spaces); err != nil {
		fail(w, 400, err)
		return
	}
	name := r.PathValue("name")
	old, _ := a.Auth.GetUser(name)
	u, err := a.Auth.UpdateUser(name, spec)
	if err != nil {
		fail(w, 404, err)
		return
	}
	a.log("user_update", audit.Event{Data: map[string]any{"user": name, "old": old, "new": u}})
	if !u.Active && old.Active {
		a.revokeRelay(relayauth.Guest(name)) // disabled or access window closed
	}
	a.WS.Sweep() // cut off sessions in spaces that are no longer granted
	writeJSON(w, 200, u)
}

func (a *API) deleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := a.Auth.DeleteUser(name); err != nil {
		fail(w, 404, err)
		return
	}
	a.log("user_delete", audit.Event{Data: map[string]string{"user": name}})
	a.revokeRelay(relayauth.Guest(name))
	a.WS.Sweep()
	w.WriteHeader(204)
}

func (a *API) setPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	if err := a.Auth.SetPassword(name, req.Password); err != nil {
		code := 400
		if errors.Is(err, auth.ErrNoUser) {
			code = 404
		}
		fail(w, code, err)
		return
	}
	a.log("user_password", audit.Event{Data: map[string]string{"user": name}})
	a.revokeRelay(relayauth.Guest(name)) // old relay tokens go with the old password
	a.WS.Sweep()
	w.WriteHeader(204)
}

// ---- devices (tokens)

func (a *API) listDevices(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Auth.Tokens())
}

func (a *API) revokeDevice(w http.ResponseWriter, r *http.Request) {
	t, ok := a.Auth.RevokeToken(r.PathValue("id"))
	if !ok {
		fail(w, 404, errors.New("no such device"))
		return
	}
	for _, s := range a.Sessions.Where(func(s *ptyhost.Session) bool { return s.Meta.TokenID == t.ID }) {
		s.Kill("device revoked by admin")
	}
	if t.Role == auth.RoleOwner {
		a.revokeRelay(relayauth.Owner(t.ID))
	}
	a.log("revoke", audit.Event{Data: map[string]string{"tokenId": t.ID, "label": t.Label, "role": t.Role, "user": t.User}})
	w.WriteHeader(204)
}

// ---- sessions

func (a *API) listSessions(w http.ResponseWriter, r *http.Request) {
	out := []ptyhost.SessionInfo{}
	for _, s := range a.Sessions.All() {
		out = append(out, s.Info())
	}
	writeJSON(w, 200, out)
}

func (a *API) killSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := a.Sessions.Get(id)
	if !ok {
		fail(w, 404, errors.New("no such session"))
		return
	}
	a.log("session_killed", audit.Event{Session: id, Space: sess.Meta.Space, Data: map[string]string{"user": sess.Meta.Actor}})
	a.WS.KillSession(id, "terminated by admin")
	w.WriteHeader(204)
}

// ---- audit

func (a *API) queryAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fl := audit.Filter{Space: q.Get("space"), Actor: q.Get("actor"), Session: q.Get("session"), Text: q.Get("q")}
	if t := q.Get("type"); t != "" {
		fl.Types = strings.Split(t, ",")
	}
	if v := q.Get("from"); v != "" {
		fl.From, _ = time.Parse(time.RFC3339, v)
	}
	if v := q.Get("to"); v != "" {
		fl.To, _ = time.Parse(time.RFC3339, v)
	}
	fl.Before, _ = strconv.ParseUint(q.Get("before"), 10, 64)
	fl.Limit, _ = strconv.Atoi(q.Get("limit"))
	out, err := audit.Query(a.Audit.Dir(), fl)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if out == nil {
		out = []audit.Entry{}
	}
	writeJSON(w, 200, out)
}

// verifyAudit checks the local chain; with ?remote=1 also the anchored heads.
// The local result keeps its original top-level shape; "remote" is added.
func (a *API) verifyAudit(w http.ResponseWriter, r *http.Request) {
	res, err := audit.Verify(a.Audit.Dir())
	if err != nil {
		fail(w, 500, err)
		return
	}
	if r.URL.Query().Get("remote") != "1" {
		writeJSON(w, 200, res)
		return
	}
	out := map[string]any{"ok": res.OK, "entries": res.Entries, "files": res.Files, "firstSeq": res.FirstSeq,
		"lastSeq": res.LastSeq, "head": res.Head, "pruned": res.Pruned, "brokenAt": res.BrokenAt, "problem": res.Problem}
	if a.Anchor == nil {
		out["remote"] = map[string]any{"ok": false, "problem": "anchoring is not configured"}
	} else if rr, err := a.Anchor.VerifyRemote(r.Context(), a.Audit.Dir()); err != nil {
		out["remote"] = map[string]any{"ok": false, "problem": err.Error()}
	} else {
		out["remote"] = rr
		out["ok"] = res.OK && rr.OK
	}
	writeJSON(w, 200, out)
}

// getRecording streams a recording file (?path=<absolute path from the audit
// log>). Only files inside the recordings folder are served.
func (a *API) getRecording(w http.ResponseWriter, r *http.Request) {
	p := filepath.Clean(r.URL.Query().Get("path"))
	root := filepath.Clean(a.RecordingsDir())
	if !config.Under(p, root) || p == root {
		fail(w, 403, errors.New("path is outside the recordings folder"))
		return
	}
	f, err := os.Open(p)
	if err != nil {
		// A session still running has only the uncompressed file.
		if strings.HasSuffix(p, ".gz") {
			f, err = os.Open(strings.TrimSuffix(p, ".gz"))
		} else {
			f, err = os.Open(p + ".gz")
		}
		if err != nil {
			fail(w, 404, err)
			return
		}
	}
	defer f.Close()
	if strings.HasSuffix(f.Name(), ".gz") {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Type", "application/x-asciicast")
	_, _ = io.Copy(w, f)
}

// invite returns a termctl://join link for a guest: host, fingerprint, relay
// route and a relay access token, but never the password (share that
// separately).
func (a *API) invite(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	resp, err := a.Invite(name)
	if errors.Is(err, auth.ErrNoUser) {
		fail(w, 404, err)
		return
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, resp)
}

// Invite builds a guest's termctl://join link (and relay token when the relay
// is on) and records it in the audit log.
func (a *API) Invite(name string) (map[string]any, error) {
	u, ok := a.Auth.GetUser(name)
	if !ok {
		return nil, auth.ErrNoUser
	}
	st := a.Status()
	q := url.Values{}
	q.Set("host", st.Host)
	q.Set("port", strconv.Itoa(st.Port))
	q.Set("fp", st.Fingerprint)
	q.Set("user", name)
	q.Set("name", st.Host)
	resp := map[string]any{}
	if a.RelayAuth != nil && st.Relay != nil {
		exp := a.RelayAuth.GuestExpiry(u.AccessUntil)
		tok, _, err := a.RelayAuth.Issue(relayauth.Guest(name), exp)
		if err != nil {
			return nil, err
		}
		q.Set("relay", st.Relay.RelayURL)
		q.Set("hid", st.Relay.HostID)
		q.Set("rt", tok)
		resp["relayToken"] = tok
		resp["expires"] = exp
	}
	resp["url"] = "termctl://join?" + q.Encode()
	resp["remote"] = a.RelayAuth != nil
	a.log("user_invite", audit.Event{Data: map[string]any{"user": name, "remote": a.RelayAuth != nil}})
	return resp, nil
}

// recordingCommands reconstructs the command lines typed in a recorded
// session from its input events (see audit.Commands).
func (a *API) recordingCommands(w http.ResponseWriter, r *http.Request) {
	p := filepath.Clean(r.URL.Query().Get("path"))
	root := filepath.Clean(a.RecordingsDir())
	if !config.Under(p, root) || p == root {
		fail(w, 403, errors.New("path is outside the recordings folder"))
		return
	}
	cmds, err := audit.CommandsFromFile(p)
	if err != nil {
		fail(w, 404, err)
		return
	}
	writeJSON(w, 200, cmds)
}
