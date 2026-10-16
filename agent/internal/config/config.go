// Package config holds the admin-editable agent settings (settings.json in the
// agent's config dir). The macOS host app edits them through the admin API.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

// Settings is the persisted, admin-editable configuration.
type Settings struct {
	// Owner shells: where new sessions start, and which folders a client may
	// pick as the start folder (create_session.cwd). Not a jail: an owner
	// shell can cd anywhere; use a space to confine a session.
	OwnerStartDir string   `json:"ownerStartDir"`
	AllowedDirs   []string `json:"allowedDirs"`

	// Network
	Port int    `json:"port"`
	Bind string `json:"bind"` // "" = all interfaces, otherwise an IP to listen on

	// Sandbox: each space's persistent home lives at <SandboxRoot>/<space>/home.
	SandboxRoot string `json:"sandboxRoot"`
	// SharedPaths are the host paths the podman machine can see; space mounts
	// (and SandboxRoot) must be under one of them.
	SharedPaths []string `json:"sharedPaths"`

	// Logging
	AuditDir            string   `json:"auditDir"` // audit log + recordings; "" = <configDir>
	RetentionDays       int      `json:"retentionDays"`
	RecordOwnerSessions bool     `json:"recordOwnerSessions"`
	LogFileReads        bool     `json:"logFileReads"`   // reserved, unused
	FileLogExclude      []string `json:"fileLogExclude"` // reserved, unused

	// Guests
	GuestsEnabled       bool   `json:"guestsEnabled"`
	GuestTokenTTLHours  int    `json:"guestTokenTTLHours"`
	GuestIdleMinutes    int    `json:"guestIdleMinutes"`
	MaxSessionsPerSpace int    `json:"maxSessionsPerSpace"`
	ConsentNotice       string `json:"consentNotice"`
	DefaultLimits       Limits `json:"defaultLimits"`

	// Remote access through the termctl relay (sst/relay). Off by default.
	RelayEnabled bool   `json:"relayEnabled"`
	RelayURL     string `json:"relayURL"` // wss://....execute-api.eu-central-1.amazonaws.com/$stage
	// RelayHostID is the name this host registers at the relay (e.g. the Mac's
	// hostname). "" = the random id in relay.json. Lowercase, 3-63 chars.
	RelayHostID string `json:"relayHostID"`

	// Off-machine anchoring of the audit chain head (specs/14). "" = off.
	AnchorURL             string `json:"anchorURL"`
	AnchorIntervalMinutes int    `json:"anchorIntervalMinutes"`

	// Podman
	PodmanPath       string `json:"podmanPath"`       // "" = auto-detect
	PodmanConnection string `json:"podmanConnection"` // "" = local podman (Linux, rootless)
	PodmanMachine    string `json:"podmanMachine"`    // "" = default machine (for VM firewall rules)
	SpaceImage       string `json:"spaceImage"`
	SentinelImage    string `json:"sentinelImage"` // reserved, unused
	StartMachine     bool   `json:"startMachine"`
}

// Limits are container resource limits for a space.
type Limits struct {
	CPUs        float64 `json:"cpus"`
	MemoryMB    int     `json:"memoryMB"`
	Pids        int     `json:"pids"`
	NetworkMode string  `json:"networkMode,omitempty"` // none | egress | full
	Network     bool    `json:"network,omitempty"`     // legacy: true = full
}

// Network modes for a space.
const (
	NetNone   = "none"   // no network at all
	NetEgress = "egress" // internet only: no LAN, host or VM gateway
	NetFull   = "full"   // whatever the podman VM can reach
)

// Mode returns the effective network mode (honouring the legacy flag).
func (l Limits) Mode() string {
	switch l.NetworkMode {
	case NetNone, NetEgress, NetFull:
		return l.NetworkMode
	}
	if l.Network {
		return NetFull
	}
	return NetNone
}

// DefaultNotice is shown to guests before their first session.
const DefaultNotice = "This session is recorded. Everything you type and everything shown in this terminal " +
	"is saved, and your logins and sessions are logged. The administrator can review and replay them."

// Defaults returns the settings used when no settings.json exists.
func Defaults() Settings {
	home, _ := os.UserHomeDir()
	return Settings{
		OwnerStartDir:         home,
		AllowedDirs:           []string{home},
		AnchorIntervalMinutes: 15,
		Port:                  7681,
		SandboxRoot:           filepath.Join(home, "TermctlSpaces"),
		SharedPaths:           []string{"/Users"},
		RetentionDays:         90,
		FileLogExclude:        []string{"/proc", "/sys", "/dev", "/usr/lib", "/usr/share", "/etc/ld.so.cache"},
		GuestsEnabled:         true,
		GuestTokenTTLHours:    12,
		GuestIdleMinutes:      30,
		MaxSessionsPerSpace:   4,
		ConsentNotice:         DefaultNotice,
		DefaultLimits:         Limits{CPUs: 1, MemoryMB: 1024, Pids: 256},
		PodmanConnection:      defaultConnection(),
		SpaceImage:            "localhost/termctl-space:latest",
		SentinelImage:         "localhost/termctl-sentinel:latest",
		StartMachine:          true,
	}
}

// defaultConnection is the podman machine's rootful connection on macOS and
// local (rootless) podman elsewhere.
func defaultConnection() string {
	if runtime.GOOS == "darwin" {
		return "podman-machine-default-root"
	}
	return ""
}

// Store loads and saves settings.json.
type Store struct {
	mu   sync.RWMutex
	path string
	cur  Settings
}

// Open loads settings from path, filling unset fields with defaults.
func Open(path string) (*Store, error) {
	s := &Store{path: path, cur: Defaults()}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(b, &s.cur); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Get returns a copy of the current settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cur
	c.SharedPaths = append([]string(nil), c.SharedPaths...)
	c.FileLogExclude = append([]string(nil), c.FileLogExclude...)
	c.AllowedDirs = append([]string(nil), c.AllowedDirs...)
	return c
}

// Put validates and persists new settings.
func (s *Store) Put(n Settings) error {
	n = n.Normalized()
	if err := n.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(n, "", "  ")
	if err := os.WriteFile(s.path, b, 0o600); err != nil {
		return err
	}
	s.cur = n
	return nil
}

// RelayHostIDPattern is the host id format the relay accepts.
var RelayHostIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{2,62}$`)

// Normalized expands "~", cleans paths and lowercases the relay host id.
func (n Settings) Normalized() Settings {
	n.RelayHostID = strings.ToLower(strings.TrimSpace(n.RelayHostID))
	n.SandboxRoot = cleanPath(n.SandboxRoot)
	n.AuditDir = cleanPath(n.AuditDir)
	n.OwnerStartDir = cleanPath(n.OwnerStartDir)
	for i, d := range n.AllowedDirs {
		n.AllowedDirs[i] = cleanPath(d)
	}
	if n.OwnerStartDir == "" {
		n.OwnerStartDir, _ = os.UserHomeDir()
	}
	if len(n.AllowedDirs) == 0 {
		n.AllowedDirs = []string{n.OwnerStartDir}
	}
	return n
}

func cleanPath(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Clean(ExpandHome(p))
}

// FieldError is a validation problem with one setting.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// ValidationError lists every problem found.
type ValidationError []FieldError

func (v ValidationError) Error() string {
	parts := make([]string, len(v))
	for i, e := range v {
		parts[i] = e.Field + ": " + e.Message
	}
	return strings.Join(parts, "; ")
}

// dangerous are folders never acceptable as sandbox/audit/start folders.
var dangerous = []string{"/", "/System", "/Library", "/bin", "/sbin", "/usr", "/etc", "/private/etc", "/var", "/private/var", "/dev", "/Applications", "/Users"}

func isDangerous(p string) bool {
	c := Canonical(p)
	for _, d := range dangerous {
		if c == d {
			return true
		}
	}
	home, _ := os.UserHomeDir()
	return c == Canonical(filepath.Join(home, "Library"))
}

// Canonical resolves symlinks for the longest existing prefix of p, so paths
// that don't exist yet are still compared in canonical form.
func Canonical(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Validate checks settings; the error is a ValidationError listing every
// problem by field.
func (n Settings) Validate() error {
	var errs ValidationError
	add := func(f, format string, a ...any) { errs = append(errs, FieldError{f, fmt.Sprintf(format, a...)}) }

	if n.Port < 1 || n.Port > 65535 {
		add("port", "must be between 1 and 65535")
	}
	if n.Bind != "" && net.ParseIP(n.Bind) == nil {
		add("bind", "must be empty (all interfaces) or an IP address")
	}
	switch {
	case !filepath.IsAbs(n.SandboxRoot):
		add("sandboxRoot", "must be an absolute path")
	case isDangerous(n.SandboxRoot):
		add("sandboxRoot", "%s is a system or top-level folder; pick a dedicated folder", n.SandboxRoot)
	case !UnderAny(Canonical(n.SandboxRoot), CanonicalAll(n.SharedPaths)):
		add("sandboxRoot", "%s is not under a podman-shared path %v", n.SandboxRoot, n.SharedPaths)
	}
	for _, p := range n.SharedPaths {
		if !filepath.IsAbs(p) || Canonical(p) == "/" {
			add("sharedPaths", "%q must be an absolute path other than /", p)
		}
	}
	if n.AuditDir != "" {
		if !filepath.IsAbs(n.AuditDir) {
			add("auditDir", "must be an absolute path")
		} else if isDangerous(n.AuditDir) {
			add("auditDir", "%s is a system or top-level folder", n.AuditDir)
		} else if n.SandboxRoot != "" && (Under(Canonical(n.AuditDir), Canonical(n.SandboxRoot)) || Under(Canonical(n.SandboxRoot), Canonical(n.AuditDir))) {
			add("auditDir", "must not overlap the sandbox folder (guests could reach it)")
		}
	}
	if n.OwnerStartDir != "" {
		if fi, err := os.Stat(n.OwnerStartDir); err != nil || !fi.IsDir() {
			add("ownerStartDir", "%s is not an existing folder", n.OwnerStartDir)
		}
		if len(n.AllowedDirs) > 0 && !UnderAny(Canonical(n.OwnerStartDir), CanonicalAll(n.AllowedDirs)) {
			add("ownerStartDir", "must be inside one of the allowed folders")
		}
	}
	for _, d := range n.AllowedDirs {
		if !filepath.IsAbs(d) {
			add("allowedDirs", "%q must be an absolute path", d)
		} else if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			add("allowedDirs", "%s is not an existing folder", d)
		}
	}
	if n.RetentionDays < 0 {
		add("retentionDays", "must not be negative (0 = keep forever)")
	}
	if n.GuestTokenTTLHours < 1 {
		add("guestTokenTTLHours", "must be at least 1")
	}
	if n.MaxSessionsPerSpace < 1 {
		add("maxSessionsPerSpace", "must be at least 1")
	}
	if n.GuestIdleMinutes < 0 {
		add("guestIdleMinutes", "must not be negative (0 = no idle timeout)")
	}
	if n.RelayEnabled && !strings.HasPrefix(n.RelayURL, "wss://") {
		add("relayURL", "must start with wss://")
	}
	if n.RelayHostID != "" && !RelayHostIDPattern.MatchString(n.RelayHostID) {
		add("relayHostID", "use 3-63 lowercase letters, digits, '.' or '-', starting with a letter or digit")
	}
	if n.AnchorURL != "" && !strings.HasPrefix(n.AnchorURL, "https://") {
		add("anchorURL", "must start with https://")
	}
	if n.AnchorURL != "" && n.AnchorIntervalMinutes < 1 {
		add("anchorIntervalMinutes", "must be at least 1")
	}
	switch n.DefaultLimits.NetworkMode {
	case "", NetNone, NetEgress, NetFull:
	default:
		add("defaultLimits.networkMode", "must be none, egress or full")
	}
	if n.SpaceImage == "" {
		add("spaceImage", "is required")
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

func CanonicalAll(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = Canonical(p)
	}
	return out
}

// ExpandHome replaces a leading "~" with the user's home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// UnderAny reports whether path equals or lies below one of roots.
func UnderAny(path string, roots []string) bool {
	for _, r := range roots {
		if Under(path, r) {
			return true
		}
	}
	return false
}

// Under reports whether path equals or lies below root (lexically).
func Under(path, root string) bool {
	path, root = filepath.Clean(path), filepath.Clean(root)
	if path == root {
		return true
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
