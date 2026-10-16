// Package spaces manages guest sandboxes ("spaces"): one long-lived Podman
// container per space, with a persistent home folder under the admin-chosen
// sandbox folder and optional admin-picked host mounts.
package spaces

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/sp33c/termctl-agent/internal/config"
)

// Space is one guest sandbox.
type Space struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Image  string         `json:"image,omitempty"`  // "" = settings.SpaceImage
	Limits *config.Limits `json:"limits,omitempty"` // nil = settings.DefaultLimits
	Mounts []Mount        `json:"mounts"`
	// Ephemeral spaces keep the home folder in memory (tmpfs) and remove the
	// container when its last session ends: nothing persists.
	Ephemeral bool      `json:"ephemeral,omitempty"`
	Note      string    `json:"note,omitempty"`
	Created   time.Time `json:"created"`
}

// Mount exposes a host folder inside the space at /mnt/<Name>.
type Mount struct {
	Host     string `json:"host"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
}

// Target is the in-container path of a mount.
func (m Mount) Target() string { return "/mnt/" + m.Name }

var (
	idRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)
	mountRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,40}$`)

	ErrNoSpace = errors.New("no such space")
	ErrExists  = errors.New("space already exists")
)

// Store persists spaces.json.
type Store struct {
	mu     sync.Mutex
	path   string
	spaces map[string]*Space
}

type file struct {
	Spaces map[string]*Space `json:"spaces"`
}

// OpenStore loads spaces.json.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, spaces: map[string]*Space{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("spaces.json: %w", err)
	}
	if f.Spaces != nil {
		s.spaces = f.Spaces
	}
	return s, nil
}

// List returns all spaces sorted by id.
func (s *Store) List() []Space {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Space, 0, len(s.spaces))
	for _, sp := range s.spaces {
		out = append(out, clone(sp))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns one space.
func (s *Store) Get(id string) (Space, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp, ok := s.spaces[id]
	if !ok {
		return Space{}, false
	}
	return clone(sp), true
}

// Put creates (create=true) or replaces a space after validation.
func (s *Store) Put(sp Space, create bool, v Validator) (Space, error) {
	if err := v.Validate(sp); err != nil {
		return Space{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.spaces[sp.ID]
	switch {
	case create && exists:
		return Space{}, ErrExists
	case !create && !exists:
		return Space{}, ErrNoSpace
	}
	if exists {
		sp.Created = old.Created
	} else {
		sp.Created = time.Now().UTC()
	}
	if sp.Mounts == nil {
		sp.Mounts = []Mount{}
	}
	c := clone(&sp)
	s.spaces[sp.ID] = &c
	return sp, s.persist()
}

// Delete removes a space from the store.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.spaces[id]; !ok {
		return ErrNoSpace
	}
	delete(s.spaces, id)
	return s.persist()
}

func (s *Store) persist() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(file{Spaces: s.spaces}, "", "  ")
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func clone(sp *Space) Space {
	c := *sp
	c.Mounts = append([]Mount(nil), sp.Mounts...)
	if sp.Limits != nil {
		l := *sp.Limits
		c.Limits = &l
	}
	return c
}

// Validator checks a space against the current settings.
type Validator struct {
	Settings config.Settings
	// Denied host paths: a mount may neither be inside one nor contain one.
	Denied []string
}

// NewValidator builds the default validator: guests must never see the
// admin's keychains, SSH/GPG keys, app data or the agent's own state.
func NewValidator(st config.Settings, configDir, auditDir string) Validator {
	home, _ := os.UserHomeDir()
	denied := []string{
		filepath.Join(home, "Library"), filepath.Join(home, ".ssh"), filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".config"), filepath.Join(home, ".local"), filepath.Join(home, ".aws"),
		filepath.Join(home, ".kube"), filepath.Join(home, ".docker"),
		configDir, auditDir,
	}
	return Validator{Settings: st, Denied: denied}
}

// Validate checks id, name, limits and every mount.
func (v Validator) Validate(sp Space) error {
	if !idRE.MatchString(sp.ID) {
		return fmt.Errorf("space id must be 1-31 chars: lowercase letters, digits and '-'")
	}
	if sp.Name == "" {
		return fmt.Errorf("space name is required")
	}
	if l := sp.Limits; l != nil {
		if l.CPUs < 0 || l.MemoryMB < 0 || l.Pids < 0 {
			return fmt.Errorf("limits must not be negative")
		}
		switch l.NetworkMode {
		case "", config.NetNone, config.NetEgress, config.NetFull:
		default:
			return fmt.Errorf("network mode must be none, egress or full")
		}
	}
	names := map[string]bool{}
	for _, m := range sp.Mounts {
		if !mountRE.MatchString(m.Name) {
			return fmt.Errorf("mount name %q: use letters, digits, . _ -", m.Name)
		}
		if names[m.Name] {
			return fmt.Errorf("duplicate mount name %q", m.Name)
		}
		names[m.Name] = true
		if err := v.checkHostPath(m.Host); err != nil {
			return fmt.Errorf("mount %q: %w", m.Name, err)
		}
	}
	return nil
}

func (v Validator) checkHostPath(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("host path must be absolute")
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("host path: %w", err)
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("host path %s is not a folder", p)
	}
	if !config.UnderAny(real, config.CanonicalAll(v.Settings.SharedPaths)) {
		return fmt.Errorf("%s is not under a podman-shared path %v", real, v.Settings.SharedPaths)
	}
	home, _ := os.UserHomeDir()
	if filepath.Clean(real) == filepath.Clean(home) || filepath.Clean(real) == "/" || filepath.Clean(real) == "/Users" {
		return fmt.Errorf("mounting %s would expose private data; pick a sub-folder", real)
	}
	for _, d := range v.Denied {
		if d == "" {
			continue
		}
		if dr, err := filepath.EvalSymlinks(d); err == nil {
			d = dr
		}
		if config.Under(real, d) || config.Under(d, real) {
			return fmt.Errorf("%s overlaps protected path %s", real, d)
		}
	}
	return nil
}
