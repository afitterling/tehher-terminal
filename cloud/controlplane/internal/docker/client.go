// Package docker is a minimal Docker Engine API client (no docker CLI): just
// the calls the control plane needs to run and reap session containers.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// APIVersion is the Engine API version used in request paths.
const APIVersion = "v1.43"

// Client talks to the Docker Engine API.
type Client struct {
	base string // e.g. http://docker
	http *http.Client
}

// New returns a client for host: "unix:///var/run/docker.sock" or
// "tcp://127.0.0.1:2375" / "http://...". Tests pass an httptest URL.
func New(host string) (*Client, error) {
	switch {
	case strings.HasPrefix(host, "unix://"):
		sock := strings.TrimPrefix(host, "unix://")
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}
		return &Client{base: "http://docker", http: &http.Client{Transport: tr, Timeout: 60 * time.Second}}, nil
	case strings.HasPrefix(host, "tcp://"):
		return &Client{base: "http://" + strings.TrimPrefix(host, "tcp://"), http: &http.Client{Timeout: 60 * time.Second}}, nil
	case strings.HasPrefix(host, "http://"), strings.HasPrefix(host, "https://"):
		return &Client{base: strings.TrimRight(host, "/"), http: &http.Client{Timeout: 60 * time.Second}}, nil
	}
	return nil, fmt.Errorf("unsupported docker host %q", host)
}

// Error is a non-2xx Engine API response.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("docker: %d %s", e.Status, e.Message) }

// IsNotFound reports whether err is a 404 from the Engine API.
func IsNotFound(err error) bool {
	e, ok := err.(*Error)
	return ok && e.Status == http.StatusNotFound
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/"+APIVersion+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = json.Unmarshal(b, &m)
		if m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return &Error{Status: resp.StatusCode, Message: m.Message}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// ContainerConfig is the subset of the create body we use.
type ContainerConfig struct {
	Image      string            `json:"Image"`
	Cmd        []string          `json:"Cmd,omitempty"`
	Env        []string          `json:"Env,omitempty"`
	User       string            `json:"User,omitempty"`
	Labels     map[string]string `json:"Labels,omitempty"`
	HostConfig HostConfig        `json:"HostConfig"`
}

// HostConfig holds isolation and resource settings.
type HostConfig struct {
	NetworkMode    string            `json:"NetworkMode,omitempty"`
	ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
	CapDrop        []string          `json:"CapDrop,omitempty"`
	SecurityOpt    []string          `json:"SecurityOpt,omitempty"`
	PidsLimit      int64             `json:"PidsLimit,omitempty"`
	Memory         int64             `json:"Memory,omitempty"`
	MemorySwap     int64             `json:"MemorySwap,omitempty"`
	NanoCPUs       int64             `json:"NanoCpus,omitempty"`
	Tmpfs          map[string]string `json:"Tmpfs,omitempty"`
	AutoRemove     bool              `json:"AutoRemove"`
	Init           bool              `json:"Init"`
}

// Create creates a container and returns its id.
func (c *Client) Create(ctx context.Context, name string, cfg ContainerConfig) (string, error) {
	var out struct{ Id string }
	err := c.do(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), cfg, &out)
	return out.Id, err
}

// Start starts a created container.
func (c *Client) Start(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil)
}

// Remove force-removes a container (running or not).
func (c *Client) Remove(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=true&v=true", nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// Summary is one entry of the container list.
type Summary struct {
	Id      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Labels  map[string]string `json:"Labels"`
	State   string            `json:"State"`
	Created int64             `json:"Created"`
}

// List lists containers (all states) carrying label (key=value).
func (c *Client) List(ctx context.Context, label string) ([]Summary, error) {
	f, _ := json.Marshal(map[string][]string{"label": {label}})
	var out []Summary
	err := c.do(ctx, http.MethodGet, "/containers/json?all=true&filters="+url.QueryEscape(string(f)), nil, &out)
	return out, err
}

// IP returns the container's address on network.
func (c *Client) IP(ctx context.Context, id, network string) (string, error) {
	var out struct {
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, &out); err != nil {
		return "", err
	}
	n, ok := out.NetworkSettings.Networks[network]
	if !ok || n.IPAddress == "" {
		return "", fmt.Errorf("container %s has no address on %s", id, network)
	}
	return n.IPAddress, nil
}

// NetBytes returns total rx+tx bytes across the container's interfaces
// (one-shot stats), used to detect idle sessions.
func (c *Client) NetBytes(ctx context.Context, id string) (uint64, error) {
	var out struct {
		Networks map[string]struct {
			RxBytes uint64 `json:"rx_bytes"`
			TxBytes uint64 `json:"tx_bytes"`
		} `json:"networks"`
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/stats?stream=false&one-shot=true", nil, &out); err != nil {
		return 0, err
	}
	var n uint64
	for _, v := range out.Networks {
		n += v.RxBytes + v.TxBytes
	}
	return n, nil
}

// EnsureNetwork creates a bridge network if it doesn't exist.
func (c *Client) EnsureNetwork(ctx context.Context, name string, labels map[string]string) error {
	err := c.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(name), nil, nil)
	if err == nil {
		return nil
	}
	if !IsNotFound(err) {
		return err
	}
	return c.do(ctx, http.MethodPost, "/networks/create", map[string]any{
		"Name": name, "Driver": "bridge", "CheckDuplicate": true, "Labels": labels,
		// Inter-container traffic off: sessions must not reach each other.
		"Options": map[string]string{"com.docker.network.bridge.enable_icc": "false"},
	}, nil)
}
