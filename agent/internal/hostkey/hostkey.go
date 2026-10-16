// Package hostkey holds the agent's Ed25519 signing key (host-sign.key) and
// the two things it signs: relay access tokens and audit anchors
// (specs/14-relay-auth-and-anchoring.md). Messages are domain-separated.
package hostkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// Key is the host signing key.
type Key struct {
	priv ed25519.PrivateKey
}

// LoadOrCreate reads the seed from path (hex) or creates a new key (0600).
func LoadOrCreate(path string) (*Key, error) {
	if b, err := os.ReadFile(path); err == nil {
		seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("%s: invalid key", path)
		}
		return &Key{priv: ed25519.NewKeyFromSeed(seed)}, nil
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return &Key{priv: ed25519.NewKeyFromSeed(seed)}, nil
}

// PublicKey is the unpadded base64url public key.
func (k *Key) PublicKey() string { return b64.EncodeToString(k.priv.Public().(ed25519.PublicKey)) }

// Sign signs msg and returns the unpadded base64url signature.
func (k *Key) Sign(msg []byte) string { return b64.EncodeToString(ed25519.Sign(k.priv, msg)) }

// AccessClaims is the payload of a relay access token.
type AccessClaims struct {
	V       int    `json:"v"`
	Host    string `json:"h"`
	Subject string `json:"s"`
	Iat     int64  `json:"iat"`
	Exp     int64  `json:"exp"`
	Nonce   string `json:"n"`
}

const accessDomain = "termctl-relay-access-v1."

// IssueAccess signs a relay access token for subject on host until exp.
func (k *Key) IssueAccess(host, subject string, exp time.Time) (string, error) {
	return k.IssueAccessAt(host, subject, time.Now().Unix(), exp)
}

// IssueAccessAt is IssueAccess with an explicit issued-at time.
func (k *Key) IssueAccessAt(host, subject string, iat int64, exp time.Time) (string, error) {
	n := make([]byte, 8)
	if _, err := rand.Read(n); err != nil {
		return "", err
	}
	p, _ := json.Marshal(AccessClaims{V: 1, Host: host, Subject: subject, Iat: iat,
		Exp: exp.Unix(), Nonce: hex.EncodeToString(n)})
	pb := b64.EncodeToString(p)
	return pb + "." + k.Sign([]byte(accessDomain+pb)), nil
}

// VerifyAccess checks a relay access token against a base64url public key
// (the relay's check, mirrored here for tests and tools).
func VerifyAccess(pub, token string, now time.Time) (AccessClaims, error) {
	var c AccessClaims
	pb, sb, ok := strings.Cut(token, ".")
	if !ok {
		return c, errors.New("malformed token")
	}
	pk, err1 := b64.DecodeString(pub)
	sig, err2 := b64.DecodeString(sb)
	raw, err3 := b64.DecodeString(pb)
	if err1 != nil || err2 != nil || err3 != nil || len(pk) != ed25519.PublicKeySize {
		return c, errors.New("malformed token")
	}
	if !ed25519.Verify(pk, []byte(accessDomain+pb), sig) {
		return c, errors.New("bad signature")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	if c.V != 1 || now.Unix() >= c.Exp {
		return c, errors.New("expired")
	}
	return c, nil
}

// AnchorMessage is the byte string signed for an audit anchor.
func AnchorMessage(host string, seq uint64, hash, ts string) []byte {
	return []byte(fmt.Sprintf("termctl-anchor-v1\n%s\n%d\n%s\n%s", host, seq, hash, ts))
}
