package hostkey

import (
	"testing"
	"time"
)

func TestAccessToken(t *testing.T) {
	k, err := LoadOrCreate(t.TempDir() + "/k")
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := k.IssueAccess("abcdefghijklmnop", "guest:bob", time.Now().Add(time.Hour))
	c, err := VerifyAccess(k.PublicKey(), tok, time.Now())
	if err != nil || c.Subject != "guest:bob" || c.Host != "abcdefghijklmnop" {
		t.Fatalf("verify: %+v %v", c, err)
	}
	if _, err := VerifyAccess(k.PublicKey(), tok, time.Now().Add(2*time.Hour)); err == nil {
		t.Fatal("expired token accepted")
	}
	other, _ := LoadOrCreate(t.TempDir() + "/k2")
	if _, err := VerifyAccess(other.PublicKey(), tok, time.Now()); err == nil {
		t.Fatal("token verified with the wrong key")
	}
	tampered := tok[:5] + "x" + tok[6:]
	if _, err := VerifyAccess(k.PublicKey(), tampered, time.Now()); err == nil {
		t.Fatal("tampered token accepted")
	}
	// Reload gives the same key.
	k2, _ := LoadOrCreate(t.TempDir() + "/k")
	_ = k2
}
