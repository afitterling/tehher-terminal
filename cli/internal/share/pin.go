package share

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"sync"
)

// PINStore holds the join PIN for one share session and the tokens it has
// minted. Unlike the agent's auth store it is purely in-memory: every `termctl
// share` run gets a fresh PIN, and pairings vanish when the terminal closes.
type PINStore struct {
	mu     sync.Mutex
	pin    string
	tokens map[string]bool
}

func NewPINStore() (*PINStore, error) {
	pin, err := newPIN()
	if err != nil {
		return nil, err
	}
	return &PINStore{pin: pin, tokens: map[string]bool{}}, nil
}

// PIN is the join code the user reads off the terminal and types into the app.
func (s *PINStore) PIN() string { return s.pin }

// valid reports whether token was minted by this share session.
func (s *PINStore) valid(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[token]
}

// pair checks the join PIN in constant time and, on success, mints and records
// a session token for the device to reuse while this share is alive.
func (s *PINStore) pair(code string) (string, error) {
	if subtle.ConstantTimeCompare([]byte(code), []byte(s.pin)) != 1 {
		return "", fmt.Errorf("wrong PIN")
	}
	token, err := newToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.tokens[token] = true
	s.mu.Unlock()
	return token, nil
}

func newPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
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
