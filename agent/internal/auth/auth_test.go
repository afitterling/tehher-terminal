package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrateV1Tokens(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(`{"tokens":{"abc123":"iphone"}}`), 0o600)
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := s.Lookup("abc123", "1.2.3.4")
	if !ok || id.Role != RoleOwner || id.Label != "iphone" {
		t.Fatalf("migrated token lookup: %+v %v", id, ok)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "tokens.json"))
	if string(b) == "" || strings.Contains(string(b), "abc123") {
		t.Fatalf("plaintext token still on disk: %s", b)
	}
	// Survives a reload in v2 format.
	s2, _ := NewStore(dir)
	if _, ok := s2.Lookup("abc123", ""); !ok {
		t.Fatal("token lost after v2 reload")
	}
}

func TestGuestLoginAndGrants(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	if _, err := s.CreateUser("bob", "short", UserSpec{}); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password accepted: %v", err)
	}
	if _, err := s.CreateUser("Bob!", "correct horse battery", UserSpec{}); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("bad username accepted: %v", err)
	}
	if _, err := s.CreateUser("bob", "correct horse battery", UserSpec{Spaces: []string{"lab"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login("bob", "wrong password!", "", "10.0.0.1", time.Hour); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	tok, id, err := s.Login("bob", "correct horse battery", "ipad", "10.0.0.1", time.Hour)
	if err != nil || id.Role != RoleGuest || !id.CanUseSpace("lab") || id.CanUseSpace("ops") {
		t.Fatalf("login: %+v %v", id, err)
	}
	if got, ok := s.Lookup(tok, ""); !ok || got.User != "bob" {
		t.Fatalf("lookup guest token: %+v", got)
	}
	// Removing the grant is visible on Recheck immediately.
	s.UpdateUser("bob", UserSpec{Spaces: []string{"ops"}})
	if got, ok := s.Recheck(id); !ok || got.CanUseSpace("lab") || !got.CanUseSpace("ops") {
		t.Fatalf("recheck after grant change: %+v", got)
	}
	// Disabling cuts the token off.
	s.UpdateUser("bob", UserSpec{Disabled: true})
	if _, ok := s.Lookup(tok, ""); ok {
		t.Fatal("disabled user's token still valid")
	}
	// Access window in the past.
	past := time.Now().Add(-time.Hour)
	s.UpdateUser("bob", UserSpec{AccessUntil: &past})
	if _, _, err := s.Login("bob", "correct horse battery", "", "10.0.0.2", time.Hour); err == nil {
		t.Fatal("login outside access window succeeded")
	}
	// Token expiry is capped by the access window.
	soon := time.Now().Add(time.Minute)
	s.UpdateUser("bob", UserSpec{AccessUntil: &soon})
	_, capped, _ := s.Login("bob", "correct horse battery", "", "10.0.0.3", 12*time.Hour)
	for _, tk := range s.Tokens() {
		if tk.ID == capped.TokenID && tk.Expires.After(soon.Add(time.Second)) {
			t.Fatalf("token outlives access window: %v > %v", tk.Expires, soon)
		}
	}
	// Password reset revokes tokens.
	s.SetPassword("bob", "another long password")
	for _, tk := range s.Tokens() {
		if tk.User == "bob" {
			t.Fatal("tokens survived password reset")
		}
	}
}

func TestLoginRateLimited(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	s.CreateUser("amy", "correct horse battery", UserSpec{})
	for i := 0; i < 6; i++ {
		s.Login("amy", "nope nope nope", "", "10.9.9.9", time.Hour)
	}
	_, _, err := s.Login("amy", "correct horse battery", "", "10.9.9.9", time.Hour)
	var rl RateLimitedError
	if !errors.As(err, &rl) {
		t.Fatalf("expected rate limit after repeated failures, got %v", err)
	}
}

func TestPairRateLimited(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	for i := 0; i < 6; i++ {
		s.Pair("000000x", "x", "10.1.1.1")
	}
	code, _ := s.PairingCode()
	_, _, err := s.Pair(code, "x", "10.1.1.1")
	var rl RateLimitedError
	if !errors.As(err, &rl) {
		t.Fatalf("expected pairing rate limit, got %v", err)
	}
}

func TestPairingWindow(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	code, until := s.PairingCode()
	if code == "" || time.Until(until) > StartupPairingWindow {
		t.Fatalf("startup window: %q %v", code, until)
	}
	if _, _, err := s.Pair(code, "phone", "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	// The window closes after one successful pairing.
	if c, _ := s.PairingCode(); c != "" {
		t.Fatal("pairing window still open after a pairing")
	}
	if _, _, err := s.Pair(code, "phone2", "10.0.0.2"); err == nil {
		t.Fatal("code reused")
	}
	// Expiry.
	code, _ = s.NewPairingCode(time.Minute)
	s.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, _, err := s.Pair(code, "late", "10.0.0.3"); err == nil {
		t.Fatal("expired code accepted")
	}
}

func TestGrantToken(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir)
	if err := s.AddGrant("short", time.Minute); err == nil {
		t.Fatal("short grant accepted")
	}
	tok := strings.Repeat("ab", 24)
	s.AddGrant(tok, time.Minute)
	id, ok := s.Lookup(tok, "")
	if !ok || id.Role != RoleOwner || id.Label != "grant" {
		t.Fatalf("grant lookup: %+v %v", id, ok)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "tokens.json")); strings.Contains(string(b), "grant") {
		t.Fatal("grant token persisted")
	}
	s.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, ok := s.Lookup(tok, ""); ok {
		t.Fatal("expired grant accepted")
	}
}
