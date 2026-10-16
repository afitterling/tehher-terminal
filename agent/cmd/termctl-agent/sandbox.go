package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/config"
	"github.com/sp33c/termctl-agent/internal/spaces"
)

// sandboxOpts are the --sandbox* / --guest command-line options: a shortcut
// for "create a space with this folder (and a guest for it)" without the
// host app.
type sandboxOpts struct {
	folder   string // host folder to put in the sandbox
	id       string // space id (default: from the folder name)
	writable bool
	network  string
	guest    string // guest username to create/grant (optional)
}

var nonID = regexp.MustCompile(`[^a-z0-9-]+`)

// spaceIDFor derives a valid space id from a folder name.
func spaceIDFor(folder string) string {
	id := strings.Trim(nonID.ReplaceAllString(strings.ToLower(filepath.Base(folder)), "-"), "-")
	if id == "" {
		id = "sandbox"
	}
	if len(id) > 31 {
		id = id[:31]
	}
	return id
}

// ensureSandbox creates or updates the space for o.folder and, with --guest,
// the guest account granted to it. It returns the space id and, when a new
// guest was created, the generated password (shown once).
func ensureSandbox(o sandboxOpts, st config.Settings, cfgDir, auditDir string, store *spaces.Store,
	drv *spaces.Driver, users *auth.Store, log *audit.Log) (string, string, error) {
	folder, err := filepath.Abs(config.ExpandHome(o.folder))
	if err != nil {
		return "", "", err
	}
	if o.id == "" {
		o.id = spaceIDFor(folder)
	}
	switch o.network {
	case "", config.NetNone, config.NetEgress, config.NetFull:
	default:
		return "", "", fmt.Errorf("--sandbox-network must be none, egress or full")
	}
	lim := st.DefaultLimits
	if o.network != "" {
		lim.NetworkMode = o.network
	}
	want := spaces.Space{
		ID: o.id, Name: filepath.Base(folder), Limits: &lim,
		Mounts: []spaces.Mount{{Host: folder, Name: spaceIDFor(folder), ReadOnly: !o.writable}},
	}
	v := spaces.NewValidator(st, cfgDir, auditDir)
	ev := audit.Event{Role: "admin", Actor: "command line", Space: o.id}

	old, exists := store.Get(o.id)
	switch {
	case !exists:
		if _, err := store.Put(want, true, v); err != nil {
			return "", "", err
		}
		ev.Type, ev.Data = "space_create", want
		log.Must(ev)
	case !slices.Equal(old.Mounts, want.Mounts) || old.Limits == nil || *old.Limits != lim:
		want.Note, want.Image, want.Ephemeral = old.Note, old.Image, old.Ephemeral
		if _, err := store.Put(want, false, v); err != nil {
			return "", "", err
		}
		// Mounts/limits are fixed at container creation: recreate on next use.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_ = drv.Remove(ctx, o.id)
		cancel()
		ev.Type, ev.Data = "space_update", map[string]any{"old": old, "new": want}
		log.Must(ev)
	}

	if o.guest == "" {
		return o.id, "", nil
	}
	if u, ok := users.GetUser(o.guest); ok {
		if !slices.Contains(u.Spaces, o.id) {
			spec := auth.UserSpec{Spaces: append(u.Spaces, o.id), AccessFrom: u.AccessFrom,
				AccessUntil: u.AccessUntil, Disabled: u.Disabled, Note: u.Note}
			if _, err := users.UpdateUser(o.guest, spec); err != nil {
				return "", "", err
			}
			log.Must(audit.Event{Type: "user_update", Role: "admin", Actor: "command line",
				Data: map[string]any{"user": o.guest, "granted": o.id}})
		}
		return o.id, "", nil
	}
	pw, err := newPassword()
	if err != nil {
		return "", "", err
	}
	if _, err := users.CreateUser(o.guest, pw, auth.UserSpec{Spaces: []string{o.id}}); err != nil {
		if errors.Is(err, auth.ErrInvalidUsername) {
			return "", "", fmt.Errorf("--guest: %w", err)
		}
		return "", "", err
	}
	log.Must(audit.Event{Type: "user_create", Role: "admin", Actor: "command line",
		Data: map[string]any{"user": o.guest, "spaces": []string{o.id}}})
	return o.id, pw, nil
}

// newPassword returns a random 20-character password without look-alikes.
func newPassword() (string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"
	b := make([]byte, 20)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b), nil
}
