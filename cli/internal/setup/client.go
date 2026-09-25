// Package setup implements `termctl setup`: configuring a termctl-agent over
// its local admin API (HTTP+JSON on a unix socket only the agent's user can
// open). Settings are handled as generic JSON maps so keys this CLI doesn't
// know about yet are preserved on save.
package setup

import (
	"bytes"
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
	"time"
)

// DefaultSocket is the agent's admin socket: $TERMCTL_ADMIN_SOCKET, else
// <user config dir>/termctl-agent/admin.sock.
func DefaultSocket() string {
	if s := os.Getenv("TERMCTL_ADMIN_SOCKET"); s != "" {
		return s
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".termctl-agent", "admin.sock")
	}
	return filepath.Join(dir, "termctl-agent", "admin.sock")
}

// Client talks to the agent's admin API.
type Client struct {
	Socket string
	http   *http.Client
}

// NewClient returns a client for the unix socket at path.
func NewClient(path string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}
	return &Client{Socket: path, http: &http.Client{Transport: tr, Timeout: 20 * time.Minute}}
}

// APIError is a non-2xx reply from the agent.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("agent returned HTTP %d", e.Status)
	}
	return e.Message
}

// IsNotFound reports whether err is a 404 (e.g. an endpoint an older agent
// doesn't have).
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// Do sends a JSON request; out may be nil. Non-2xx replies become *APIError
// (the agent answers {"error":"..."}).
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://agent"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the agent at %s: %w", c.Socket, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error  string `json:"error"`
			Output string `json:"output"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Error
		if msg == "" && resp.StatusCode != http.StatusNotFound {
			msg = string(bytes.TrimSpace(data))
		}
		if e.Output != "" {
			msg += "\n" + e.Output
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// Settings is the agent's settings.json as a generic map.
type Settings = map[string]any

// Status is GET /v1/status.
type Status struct {
	Host           string    `json:"host"`
	Port           int       `json:"port"`
	Fingerprint    string    `json:"fingerprint"`
	PairingCode    string    `json:"pairingCode"`
	PairingExpires time.Time `json:"pairingExpires"`
	Version        string    `json:"version"`
	ConfigDir      string    `json:"configDir"`
	AuditDir       string    `json:"auditDir"`
	Relay          *struct {
		Enabled   bool   `json:"enabled"`
		Connected bool   `json:"connected"`
		RelayURL  string `json:"relayURL"`
		HostID    string `json:"hostId"`
		Clients   int    `json:"clients"`
		LastError string `json:"lastError"`
	} `json:"relay"`
}

// Health is GET /v1/podman.
type Health struct {
	PodmanPath     string `json:"podmanPath"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version"`
	Connection     string `json:"connection"`
	ConnectionOK   bool   `json:"connectionOK"`
	MachineRunning bool   `json:"machineRunning"`
	Rootful        bool   `json:"rootful"`
	SpaceImage     bool   `json:"spaceImage"`
	Error          string `json:"error"`
}

// FieldError is one validation problem.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Validation is POST /v1/settings/validate.
type Validation struct {
	OK     bool         `json:"ok"`
	Errors []FieldError `json:"errors"`
}

// DirEntry is one folder in GET /v1/fs/list.
type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// DirList is GET /v1/fs/list.
type DirList struct {
	Path    string     `json:"path"`
	Parent  string     `json:"parent"`
	Entries []DirEntry `json:"entries"`
}

func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	return s, c.Do(ctx, "GET", "/v1/status", nil, &s)
}

func (c *Client) Settings(ctx context.Context) (Settings, error) {
	s := Settings{}
	return s, c.Do(ctx, "GET", "/v1/settings", nil, &s)
}

// PutSettings saves settings; it returns whether the agent needs a restart.
func (c *Client) PutSettings(ctx context.Context, s Settings) (bool, error) {
	var r struct {
		RestartRequired bool `json:"restartRequired"`
	}
	err := c.Do(ctx, "PUT", "/v1/settings", s, &r)
	return r.RestartRequired, err
}

// Validate dry-runs settings. supported is false if the agent has no
// validate endpoint (older agent); then the caller relies on PUT's error.
func (c *Client) Validate(ctx context.Context, s Settings) (v Validation, supported bool, err error) {
	err = c.Do(ctx, "POST", "/v1/settings/validate", s, &v)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound && ae.Message == "" {
		return Validation{OK: true}, false, nil
	}
	return v, true, err
}

// ListDir lists sub-folders of path. supported is false on older agents.
func (c *Client) ListDir(ctx context.Context, path string, hidden bool) (d DirList, supported bool, err error) {
	q := url.Values{"path": {path}}
	if hidden {
		q.Set("hidden", "1")
	}
	err = c.Do(ctx, "GET", "/v1/fs/list?"+q.Encode(), nil, &d)
	// A 404 with a message is "no such folder"; without one the route is missing.
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound && ae.Message == "" {
		return d, false, nil
	}
	return d, true, err
}

func (c *Client) Podman(ctx context.Context) (Health, error) {
	var h Health
	return h, c.Do(ctx, "GET", "/v1/podman", nil, &h)
}

func (c *Client) StartMachine(ctx context.Context) (Health, error) {
	var h Health
	return h, c.Do(ctx, "POST", "/v1/podman/start-machine", nil, &h)
}

// BuildImage builds the space image; returns the tail of the build output.
func (c *Client) BuildImage(ctx context.Context) (string, error) {
	var r struct {
		Output string `json:"output"`
	}
	err := c.Do(ctx, "POST", "/v1/podman/build-image", nil, &r)
	return r.Output, err
}

// OpenPairing opens a fresh pairing window and returns the new status.
func (c *Client) OpenPairing(ctx context.Context) (Status, error) {
	var s Status
	return s, c.Do(ctx, "POST", "/v1/pairing", nil, &s)
}

// PairURL is the termctl://pair payload the apps scan (same format as the
// macOS host app's QR code).
func PairURL(st Status) string {
	q := url.Values{}
	q.Set("host", st.Host)
	q.Set("port", fmt.Sprint(st.Port))
	q.Set("fp", st.Fingerprint)
	q.Set("code", st.PairingCode)
	if st.Relay != nil && st.Relay.Enabled && st.Relay.HostID != "" {
		q.Set("relay", st.Relay.RelayURL)
		q.Set("hid", st.Relay.HostID)
	}
	return "termctl://pair?" + q.Encode()
}
