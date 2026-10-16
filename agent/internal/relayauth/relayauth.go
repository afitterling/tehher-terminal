// Package relayauth issues relay access tokens for this host and keeps the
// list of revoked subjects the relay must refuse (specs/14). Subjects are
// "owner:<tokenId>" or "guest:<username>".
package relayauth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sp33c/termctl-agent/internal/hostkey"
)

// Token lifetimes.
const (
	OwnerTTL        = 365 * 24 * time.Hour
	GuestDefaultTTL = 30 * 24 * time.Hour
	// RevokeFor covers the longest token lifetime, so a revoked subject stays
	// blocked until any token it could hold has expired anyway.
	RevokeFor = OwnerTTL + 24*time.Hour
)

// Sender delivers a revocation to the relay (the tunnel); it may fail while
// offline, since all revocations are resent on reconnect.
type Sender interface {
	SendRevocation(subject string, exp, notBefore int64) error
}

// revocation refuses a subject's tokens issued before NotBefore, until Exp.
type revocation struct {
	Exp       int64 `json:"exp"`
	NotBefore int64 `json:"nbf"`
}

// Auth issues tokens and tracks revocations.
type Auth struct {
	HostID string
	Key    *hostkey.Key

	mu     sync.Mutex
	path   string
	revs   map[string]revocation
	sender Sender
	now    func() time.Time
}

// New loads revocations from path.
func New(hostID string, key *hostkey.Key, path string) *Auth {
	a := &Auth{HostID: hostID, Key: key, path: path, revs: map[string]revocation{}, now: time.Now}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &a.revs)
	}
	return a
}

// SetSender attaches the tunnel.
func (a *Auth) SetSender(s Sender) {
	a.mu.Lock()
	a.sender = s
	a.mu.Unlock()
}

// Owner subject for a paired device token id.
func Owner(tokenID string) string { return "owner:" + tokenID }

// Guest subject for a username.
func Guest(user string) string { return "guest:" + user }

// Issue signs a token for subject until exp.
func (a *Auth) Issue(subject string, exp time.Time) (string, time.Time, error) {
	// A token issued in the same second as a revocation must not fall before
	// its not-before time.
	iat := a.now().Unix()
	a.mu.Lock()
	if r, ok := a.revs[subject]; ok && r.NotBefore > iat {
		iat = r.NotBefore
	}
	a.mu.Unlock()
	tok, err := a.Key.IssueAccessAt(a.HostID, subject, iat, exp)
	return tok, exp, err
}

// GuestExpiry is when a guest token should end: the access window, else 30 days.
func (a *Auth) GuestExpiry(accessUntil *time.Time) time.Time {
	exp := a.now().Add(GuestDefaultTTL)
	if accessUntil != nil && accessUntil.Before(exp) {
		exp = *accessUntil
	}
	return exp
}

// Revoke makes the relay refuse every token issued to subject so far. Tokens
// issued afterwards (a re-invite, a new pairing) work.
func (a *Auth) Revoke(subject string) {
	now := a.now()
	r := revocation{Exp: now.Add(RevokeFor).Unix(), NotBefore: now.Unix() + 1}
	a.mu.Lock()
	a.revs[subject] = r
	a.persistLocked()
	s := a.sender
	a.mu.Unlock()
	if s != nil {
		_ = s.SendRevocation(subject, r.Exp, r.NotBefore)
	}
}

// Resend pushes every unexpired revocation (called when the tunnel connects).
func (a *Auth) Resend() {
	a.mu.Lock()
	now := a.now().Unix()
	pending := map[string]revocation{}
	for s, r := range a.revs {
		if r.Exp > now {
			pending[s] = r
		} else {
			delete(a.revs, s)
		}
	}
	a.persistLocked()
	snd := a.sender
	a.mu.Unlock()
	if snd == nil {
		return
	}
	for s, r := range pending {
		_ = snd.SendRevocation(s, r.Exp, r.NotBefore)
	}
}

func (a *Auth) persistLocked() {
	if a.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(a.path), 0o700)
	b, _ := json.MarshalIndent(a.revs, "", "  ")
	_ = os.WriteFile(a.path, b, 0o600)
}
