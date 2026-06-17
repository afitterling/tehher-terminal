// Package auth handles device pairing and bearer-token persistence.
//
// Security model: discovery (mDNS) is unauthenticated, so the first time a
// phone connects it must present a short pairing code shown on the host. On
// success it receives a long random token, persisted on the host, that it
// reuses on later connections. This is the SSH-key equivalent for the LAN.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
)

// Store holds the active pairing code and the set of accepted device tokens.
type Store struct {
	mu          sync.Mutex
	path        string
	pairingCode string
	data        persisted
}

type persisted struct {
	Tokens map[string]string `json:"tokens"` // token -> device label
}

// NewStore loads (or initialises) the token store at path and generates a
// fresh 6-digit pairing code for this run.
func NewStore(path string) (*Store, error) {
	s := &Store{path: path, data: persisted{Tokens: map[string]string{}}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s.data)
		if s.data.Tokens == nil {
			s.data.Tokens = map[string]string{}
		}
	}
	code, err := newCode()
	if err != nil {
		return nil, err
	}
	s.pairingCode = code
	return s, nil
}

// PairingCode is the code a new device must enter to pair.
func (s *Store) PairingCode() string { return s.pairingCode }

// ValidToken reports whether token belongs to a paired device.
func (s *Store) ValidToken(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for t := range s.data.Tokens {
		if subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 {
			return true
		}
	}
	return false
}

// Pair validates a pairing code and, on success, mints and persists a new
// device token.
func (s *Store) Pair(code, label string) (token string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(code), []byte(s.pairingCode)) != 1 {
		return "", fmt.Errorf("invalid pairing code")
	}
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	if label == "" {
		label = "device"
	}
	s.data.Tokens[tok] = label
	if err := s.persist(); err != nil {
		return "", err
	}
	return tok, nil
}

// Revoke removes a device token.
func (s *Store) Revoke(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.Tokens, token)
	_ = s.persist()
}

func (s *Store) persist() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s.data, "", "  ")
	return os.WriteFile(s.path, b, 0o600)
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
