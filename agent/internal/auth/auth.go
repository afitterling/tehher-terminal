// Package auth handles device pairing, guest users and bearer tokens.
//
// Security model: discovery (mDNS) is unauthenticated, so the first time the
// owner's phone connects it must present a short pairing code shown on the
// host. On success it receives a long random token (role "owner": a full shell
// as the Mac user). Guests instead log in with a username and password the
// admin created; they get a short-lived token (role "guest") that can only open
// sessions inside the spaces they were granted.
//
// Tokens are stored hashed (SHA-256), so tokens.json alone can't be replayed.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/sp33c/termctl-agent/internal/ratelimit"
)

// Roles.
const (
	RoleOwner = "owner"
	RoleGuest = "guest"
)

// Errors returned to callers; wsapi maps them to generic client messages.
var (
	ErrInvalidCode        = errors.New("invalid pairing code")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserExists         = errors.New("user already exists")
	ErrNoUser             = errors.New("no such user")
	ErrInvalidUsername    = errors.New("username must be 2-32 chars: lowercase letters, digits, . _ -, starting with a letter")
	ErrWeakPassword       = errors.New("password must be at least 10 characters")
)

// RateLimitedError says how long the caller must wait.
type RateLimitedError struct{ Wait time.Duration }

func (e RateLimitedError) Error() string {
	return fmt.Sprintf("too many attempts, retry in %ds", int(e.Wait.Seconds())+1)
}

// Token is a persisted bearer token (keyed by its SHA-256).
type Token struct {
	ID       string    `json:"id"` // short public id for listing/revoking
	Label    string    `json:"label"`
	Role     string    `json:"role"`
	User     string    `json:"user,omitempty"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires,omitzero"`
	LastUsed time.Time `json:"lastUsed,omitzero"`
	LastIP   string    `json:"lastIP,omitempty"`
}

// User is a guest account.
type User struct {
	Username       string     `json:"username"`
	Hash           string     `json:"hash"`
	Spaces         []string   `json:"spaces"`
	AccessFrom     *time.Time `json:"accessFrom,omitempty"`
	AccessUntil    *time.Time `json:"accessUntil,omitempty"`
	Disabled       bool       `json:"disabled"`
	Note           string     `json:"note,omitempty"`
	Created        time.Time  `json:"created"`
	ConsentedAt    *time.Time `json:"consentedAt,omitempty"`
	ConsentVersion string     `json:"consentVersion,omitempty"`
	LastLogin      *time.Time `json:"lastLogin,omitempty"`
}

// PublicUser is a User without the password hash, as shown to the admin.
type PublicUser struct {
	Username    string     `json:"username"`
	Spaces      []string   `json:"spaces"`
	AccessFrom  *time.Time `json:"accessFrom,omitempty"`
	AccessUntil *time.Time `json:"accessUntil,omitempty"`
	Disabled    bool       `json:"disabled"`
	Note        string     `json:"note,omitempty"`
	Created     time.Time  `json:"created"`
	ConsentedAt *time.Time `json:"consentedAt,omitempty"`
	LastLogin   *time.Time `json:"lastLogin,omitempty"`
	Active      bool       `json:"active"` // enabled and inside the access window now
}

// Identity is who a presented token belongs to.
type Identity struct {
	TokenID string
	Role    string
	User    string // guest username
	Label   string
	Spaces  []string
}

// Actor is the name used in audit entries.
func (i Identity) Actor() string {
	if i.Role == RoleGuest {
		return i.User
	}
	return i.Label
}

// CanUseSpace reports whether a guest identity was granted space.
func (i Identity) CanUseSpace(space string) bool {
	return i.Role == RoleGuest && slices.Contains(i.Spaces, space)
}

// Store holds the pairing code, tokens and guest users.
type Store struct {
	mu          sync.Mutex
	tokensPath  string
	usersPath   string
	pairingCode string
	pairUntil   time.Time
	tokens      map[string]*Token // sha256(token) -> token
	grants      map[string]*Token // in-memory grant tokens (never persisted)
	users       map[string]*User

	limiter *ratelimit.Limiter
	global  *ratelimit.Limiter // across all IPs: 1M codes / 30 tries per 5 min
	now     func() time.Time
}

type tokenFile struct {
	Version int               `json:"version"`
	Tokens  map[string]*Token `json:"tokens"`
}

type userFile struct {
	Users map[string]*User `json:"users"`
}

// NewStore loads tokens.json and users.json from dir and generates a fresh
// 6-digit pairing code for this run. A v1 tokens.json ({"tokens":{tok:label}})
// is migrated: its tokens become hashed owner tokens.
func NewStore(dir string) (*Store, error) {
	s := &Store{
		tokensPath: filepath.Join(dir, "tokens.json"),
		usersPath:  filepath.Join(dir, "users.json"),
		tokens:     map[string]*Token{},
		grants:     map[string]*Token{},
		users:      map[string]*User{},
		limiter:    ratelimit.New(5, 30*time.Second, time.Hour),
		global:     ratelimit.New(30, 10*time.Second, 5*time.Minute),
		now:        time.Now,
	}
	if err := s.loadTokens(); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(s.usersPath); err == nil {
		var uf userFile
		if err := json.Unmarshal(b, &uf); err != nil {
			return nil, fmt.Errorf("users.json: %w", err)
		}
		if uf.Users != nil {
			s.users = uf.Users
		}
	}
	if _, err := s.NewPairingCode(StartupPairingWindow); err != nil {
		return nil, err
	}
	return s, nil
}

// StartupPairingWindow is how long the code generated at start-up is valid.
const StartupPairingWindow = 15 * time.Minute

// NewPairingCode opens a pairing window of length ttl with a fresh code.
func (s *Store) NewPairingCode(ttl time.Duration) (string, error) {
	code, err := newCode()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pairingCode, s.pairUntil = code, s.now().Add(ttl)
	return code, nil
}

func (s *Store) loadTokens() error {
	b, err := os.ReadFile(s.tokensPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var probe struct {
		Version int             `json:"version"`
		Tokens  json.RawMessage `json:"tokens"`
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		return fmt.Errorf("tokens.json: %w", err)
	}
	if probe.Version >= 2 {
		var tf tokenFile
		if err := json.Unmarshal(b, &tf); err != nil {
			return fmt.Errorf("tokens.json: %w", err)
		}
		if tf.Tokens != nil {
			s.tokens = tf.Tokens
		}
		return nil
	}
	// v1: plaintext token -> label; all were paired owner devices.
	var v1 map[string]string
	if len(probe.Tokens) > 0 {
		if err := json.Unmarshal(probe.Tokens, &v1); err != nil {
			return fmt.Errorf("tokens.json (v1): %w", err)
		}
	}
	for tok, label := range v1 {
		h := hashToken(tok)
		s.tokens[h] = &Token{ID: h[:12], Label: label, Role: RoleOwner, Created: s.now()}
	}
	return s.persistTokens()
}

// PairingCode is the code a new owner device must enter to pair, and when
// the pairing window closes. The code is "" when no window is open (it closes
// after a successful pairing or when it expires).
func (s *Store) PairingCode() (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pairingCode == "" || !s.now().Before(s.pairUntil) {
		return "", time.Time{}
	}
	return s.pairingCode, s.pairUntil
}

// Lookup resolves a token to an identity. Guest tokens are only valid while
// the user is enabled and inside their access window.
func (s *Store) Lookup(token, ip string) (Identity, bool) {
	if token == "" {
		return Identity{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashToken(token)
	if g, ok := s.grants[h]; ok {
		return s.identityLocked(g)
	}
	t, ok := s.tokens[h]
	if !ok {
		return Identity{}, false
	}
	id, ok := s.identityLocked(t)
	if !ok {
		return Identity{}, false
	}
	t.LastUsed, t.LastIP = s.now(), ip
	_ = s.persistTokens()
	return id, true
}

// Recheck re-validates an identity obtained earlier (used by the session
// sweeper to cut off revoked, expired or disabled guests). The returned
// identity carries the user's current grants.
func (s *Store) Recheck(id Identity) (Identity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tokens {
		if t.ID == id.TokenID {
			return s.identityLocked(t)
		}
	}
	for _, g := range s.grants {
		if g.ID == id.TokenID {
			return s.identityLocked(g)
		}
	}
	return Identity{}, false
}

func (s *Store) identityLocked(t *Token) (Identity, bool) {
	now := s.now()
	if !t.Expires.IsZero() && now.After(t.Expires) {
		return Identity{}, false
	}
	id := Identity{TokenID: t.ID, Role: t.Role, User: t.User, Label: t.Label}
	if t.Role == RoleGuest {
		u, ok := s.users[t.User]
		if !ok || !activeAt(u, now) {
			return Identity{}, false
		}
		id.Spaces = slices.Clone(u.Spaces)
	}
	return id, true
}

func activeAt(u *User, now time.Time) bool {
	if u.Disabled {
		return false
	}
	if u.AccessFrom != nil && now.Before(*u.AccessFrom) {
		return false
	}
	if u.AccessUntil != nil && now.After(*u.AccessUntil) {
		return false
	}
	return true
}

// AddGrant accepts a pre-issued owner token (Cloud Connect's
// TERMCTL_GRANT_TOKEN) for ttl. It is kept in memory only, never persisted.
func (s *Store) AddGrant(token string, ttl time.Duration) error {
	if len(token) < 32 {
		return errors.New("grant token must be at least 32 characters")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := hashToken(token)
	now := s.now()
	s.grants[h] = &Token{ID: h[:12], Label: "grant", Role: RoleOwner, Created: now, Expires: now.Add(ttl)}
	return nil
}

// Pair validates a pairing code and mints a persisted owner token. Failures
// are rate-limited per IP (strictly) and globally (loosely, so one LAN peer
// can't lock everyone out for long).
func (s *Store) Pair(code, label, ip string) (string, Identity, error) {
	keys := []string{"pair-ip:" + ip}
	if w := max(s.limiter.Check(keys...), s.global.Check("pair")); w > 0 {
		return "", Identity{}, RateLimitedError{w}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	open := s.pairingCode != "" && s.now().Before(s.pairUntil)
	if !open || subtle.ConstantTimeCompare([]byte(code), []byte(s.pairingCode)) != 1 {
		s.limiter.Fail(keys...)
		s.global.Fail("pair")
		return "", Identity{}, ErrInvalidCode
	}
	s.limiter.Reset("pair-ip:" + ip)
	s.pairingCode = "" // one pairing per window
	if label == "" {
		label = "device"
	}
	tok, t, err := s.mintLocked(Token{Label: label, Role: RoleOwner, LastIP: ip})
	if err != nil {
		return "", Identity{}, err
	}
	return tok, Identity{TokenID: t.ID, Role: RoleOwner, Label: label}, nil
}

// Login checks a guest's password and mints a guest token valid for ttl
// (capped by the user's access window). Failures are rate-limited per IP and
// per username.
func (s *Store) Login(username, password, label, ip string, ttl time.Duration) (string, Identity, error) {
	keys := []string{"login-ip:" + ip, "login-user:" + username}
	if w := s.limiter.Check(keys...); w > 0 {
		return "", Identity{}, RateLimitedError{w}
	}
	s.mu.Lock()
	u := s.users[username]
	hash := dummyHash
	if u != nil {
		hash = u.Hash
	}
	s.mu.Unlock()

	// Verify outside the lock: argon2 is deliberately slow. Unknown users are
	// checked against a dummy hash so timing doesn't reveal which names exist.
	okPass := verifyPassword(hash, password)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if u == nil || !okPass || s.users[username] != u || u.Hash != hash || !activeAt(u, now) {
		s.limiter.Fail(keys...)
		return "", Identity{}, ErrInvalidCredentials
	}
	s.limiter.Reset(keys...)
	exp := now.Add(ttl)
	if u.AccessUntil != nil && u.AccessUntil.Before(exp) {
		exp = *u.AccessUntil
	}
	if label == "" {
		label = "guest device"
	}
	tok, t, err := s.mintLocked(Token{Label: label, Role: RoleGuest, User: username, Expires: exp, LastIP: ip})
	if err != nil {
		return "", Identity{}, err
	}
	u.LastLogin = &now
	_ = s.persistUsers()
	return tok, Identity{TokenID: t.ID, Role: RoleGuest, User: username, Label: label, Spaces: slices.Clone(u.Spaces)}, nil
}

func (s *Store) mintLocked(t Token) (string, *Token, error) {
	tok, err := newToken()
	if err != nil {
		return "", nil, err
	}
	h := hashToken(tok)
	t.ID, t.Created, t.LastUsed = h[:12], s.now(), s.now()
	s.tokens[h] = &t
	s.pruneExpiredLocked()
	if err := s.persistTokens(); err != nil {
		return "", nil, err
	}
	return tok, &t, nil
}

func (s *Store) pruneExpiredLocked() {
	now := s.now()
	for h, t := range s.tokens {
		if !t.Expires.IsZero() && now.After(t.Expires) {
			delete(s.tokens, h)
		}
	}
}

// Tokens lists all tokens (without the secret).
func (s *Store) Tokens() []Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked()
	out := make([]Token, 0, len(s.tokens))
	for _, t := range s.tokens {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// RevokeToken removes a token by its public id.
func (s *Store) RevokeToken(id string) (Token, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for h, t := range s.tokens {
		if t.ID == id {
			delete(s.tokens, h)
			_ = s.persistTokens()
			return *t, true
		}
	}
	return Token{}, false
}

// RevokeUser removes every token belonging to a guest; returns how many.
func (s *Store) RevokeUser(username string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revokeUserLocked(username)
}

func (s *Store) revokeUserLocked(username string) int {
	n := 0
	for h, t := range s.tokens {
		if t.Role == RoleGuest && t.User == username {
			delete(s.tokens, h)
			n++
		}
	}
	if n > 0 {
		_ = s.persistTokens()
	}
	return n
}

var usernameRE = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,31}$`)

// UserSpec is the admin-editable part of a user.
type UserSpec struct {
	Spaces      []string   `json:"spaces"`
	AccessFrom  *time.Time `json:"accessFrom,omitempty"`
	AccessUntil *time.Time `json:"accessUntil,omitempty"`
	Disabled    bool       `json:"disabled"`
	Note        string     `json:"note,omitempty"`
}

// CreateUser adds a guest account.
func (s *Store) CreateUser(username, password string, spec UserSpec) (PublicUser, error) {
	if !usernameRE.MatchString(username) {
		return PublicUser{}, ErrInvalidUsername
	}
	if len(password) < 10 {
		return PublicUser{}, ErrWeakPassword
	}
	hash, err := hashPassword(password)
	if err != nil {
		return PublicUser{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; ok {
		return PublicUser{}, ErrUserExists
	}
	u := &User{Username: username, Hash: hash, Created: s.now()}
	applySpec(u, spec)
	s.users[username] = u
	if err := s.persistUsers(); err != nil {
		return PublicUser{}, err
	}
	return s.publicLocked(u), nil
}

// UpdateUser changes grants, access window, disabled flag or note. Existing
// guest tokens stay valid only while the user remains active (Lookup and
// Recheck re-evaluate on every use).
func (s *Store) UpdateUser(username string, spec UserSpec) (PublicUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return PublicUser{}, ErrNoUser
	}
	applySpec(u, spec)
	if err := s.persistUsers(); err != nil {
		return PublicUser{}, err
	}
	return s.publicLocked(u), nil
}

func applySpec(u *User, spec UserSpec) {
	u.Spaces = slices.Compact(slices.Sorted(slices.Values(spec.Spaces)))
	if u.Spaces == nil {
		u.Spaces = []string{}
	}
	u.AccessFrom, u.AccessUntil = spec.AccessFrom, spec.AccessUntil
	u.Disabled, u.Note = spec.Disabled, spec.Note
}

// SetPassword replaces a guest's password and revokes their tokens.
func (s *Store) SetPassword(username, password string) error {
	if len(password) < 10 {
		return ErrWeakPassword
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return ErrNoUser
	}
	u.Hash = hash
	s.revokeUserLocked(username)
	return s.persistUsers()
}

// DeleteUser removes a guest and revokes their tokens.
func (s *Store) DeleteUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; !ok {
		return ErrNoUser
	}
	delete(s.users, username)
	s.revokeUserLocked(username)
	return s.persistUsers()
}

// RemoveSpace drops a deleted space from every user's grants.
func (s *Store) RemoveSpace(space string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		u.Spaces = slices.DeleteFunc(u.Spaces, func(x string) bool { return x == space })
	}
	_ = s.persistUsers()
}

// Users lists guest accounts.
func (s *Store) Users() []PublicUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PublicUser, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, s.publicLocked(u))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

// GetUser returns one guest account.
func (s *Store) GetUser(username string) (PublicUser, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return PublicUser{}, false
	}
	return s.publicLocked(u), true
}

func (s *Store) publicLocked(u *User) PublicUser {
	return PublicUser{
		Username: u.Username, Spaces: slices.Clone(u.Spaces),
		AccessFrom: u.AccessFrom, AccessUntil: u.AccessUntil,
		Disabled: u.Disabled, Note: u.Note, Created: u.Created,
		ConsentedAt: u.ConsentedAt, LastLogin: u.LastLogin,
		Active: activeAt(u, s.now()),
	}
}

// HasConsented reports whether the guest accepted the given notice version.
func (s *Store) HasConsented(username, version string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	return ok && u.ConsentedAt != nil && u.ConsentVersion == version
}

// RecordConsent stores that the guest accepted a notice version.
func (s *Store) RecordConsent(username, version string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return ErrNoUser
	}
	now := s.now()
	u.ConsentedAt, u.ConsentVersion = &now, version
	return s.persistUsers()
}

// NoticeVersion is a short stable id for a consent notice text.
func NoticeVersion(notice string) string {
	sum := sha256.Sum256([]byte(notice))
	return hex.EncodeToString(sum[:])[:16]
}

func (s *Store) persistTokens() error {
	return writeJSON(s.tokensPath, tokenFile{Version: 2, Tokens: s.tokens})
}

func (s *Store) persistUsers() error {
	return writeJSON(s.usersPath, userFile{Users: s.users})
}

// writeJSON writes atomically (temp file + rename) with 0600 permissions.
func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func hashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func newCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func newToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
