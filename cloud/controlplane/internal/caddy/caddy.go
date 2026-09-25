// Package caddy adds and removes per-session routes through Caddy's admin API,
// so https://sess-<id>.<domain> reaches that session's container.
package caddy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Router manages routes on one Caddy HTTP server.
type Router struct {
	Admin  string // e.g. http://127.0.0.1:2019
	Server string // server name in the Caddy config, "srv0" for a Caddyfile
	HTTP   *http.Client
}

// New returns a Router.
func New(admin, server string) *Router {
	return &Router{Admin: admin, Server: server, HTTP: &http.Client{Timeout: 10 * time.Second}}
}

// RouteID is the @id used for a session's route.
func RouteID(sessionID string) string { return "termctl-sess-" + sessionID }

// Add routes host to upstream (ip:port). The agent in the container serves
// TLS with a self-signed certificate on a private bridge network, so Caddy
// re-encrypts to it without verification; clients get Caddy's CA-signed cert.
func (r *Router) Add(ctx context.Context, sessionID, host, upstream string) error {
	route := map[string]any{
		"@id":      RouteID(sessionID),
		"match":    []any{map[string]any{"host": []string{host}}},
		"terminal": true,
		"handle": []any{map[string]any{
			"handler":   "reverse_proxy",
			"upstreams": []any{map[string]string{"dial": upstream}},
			"transport": map[string]any{
				"protocol": "http",
				"tls":      map[string]any{"insecure_skip_verify": true},
			},
		}},
	}
	// Prepend (index 0) so session routes win over the catch-all.
	return r.req(ctx, http.MethodPut, fmt.Sprintf("/config/apps/http/servers/%s/routes/0", r.Server), route)
}

// Remove deletes a session's route; a missing route is not an error.
func (r *Router) Remove(ctx context.Context, sessionID string) error {
	err := r.req(ctx, http.MethodDelete, "/id/"+RouteID(sessionID), nil)
	if e, ok := err.(*Error); ok && e.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// Error is a non-2xx admin API response.
type Error struct {
	Status int
	Body   string
}

func (e *Error) Error() string { return fmt.Sprintf("caddy admin: %d %s", e.Status, e.Body) }

func (r *Router) req(ctx context.Context, method, path string, body any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.Admin+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return &Error{Status: resp.StatusCode, Body: string(b)}
	}
	return nil
}
