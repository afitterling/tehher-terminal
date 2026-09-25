package anchor

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/hostkey"
)

// fakeAPI mirrors sst/anchor: auth header, signature check, write-once per seq.
func fakeAPI(t *testing.T, hostID, hostKey string) (*httptest.Server, map[uint64]Record) {
	var mu sync.Mutex
	store := map[uint64]Record{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Termctl "+hostID+":"+hostKey {
			w.WriteHeader(401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "POST" {
			var rec Record
			json.NewDecoder(r.Body).Decode(&rec)
			pk, _ := base64.RawURLEncoding.DecodeString(rec.PubKey)
			sig, _ := base64.RawURLEncoding.DecodeString(rec.Sig)
			if !ed25519.Verify(pk, hostkey.AnchorMessage(rec.HostID, rec.Seq, rec.Hash, rec.TS), sig) {
				w.WriteHeader(400)
				return
			}
			if old, ok := store[rec.Seq]; ok && old.Hash != rec.Hash {
				w.WriteHeader(409)
				return
			}
			store[rec.Seq] = rec
			w.WriteHeader(201)
			return
		}
		var out []Record
		for _, v := range store {
			out = append(out, v)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv, store
}

func TestAnchorPushAndDetectRewrite(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "audit")
	l, err := audit.Open(logDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		l.Close()
		ents, _ := os.ReadDir(logDir)
		for _, e := range ents {
			syscall.Chflags(filepath.Join(logDir, e.Name()), 0)
		}
	})
	key, _ := hostkey.LoadOrCreate(filepath.Join(dir, "k"))
	srv, store := fakeAPI(t, "hosthosthosthost", "secret")
	a := New(func() string { return srv.URL }, "hosthosthosthost", "secret", key, l, filepath.Join(dir, "state.json"))

	for i := 0; i < 5; i++ {
		l.Append(audit.Event{Type: "exec", Actor: "bob"})
	}
	if err := a.Push(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store) != 1 {
		t.Fatalf("want 1 anchor, got %d", len(store))
	}
	if err := a.Push(context.Background()); err != nil || len(store) != 1 {
		t.Fatalf("unchanged head re-anchored: %v %d", err, len(store))
	}
	l.Append(audit.Event{Type: "login", Actor: "amy"})
	a.Push(context.Background())
	res, err := a.VerifyRemote(context.Background(), logDir)
	if err != nil || !res.OK || res.Matched != 2 {
		t.Fatalf("verify: %+v %v", res, err)
	}

	// An attacker rewrites the whole chain consistently (local Verify can't
	// see it) — the anchors can.
	l.Close()
	files, _ := filepath.Glob(filepath.Join(logDir, "audit-*.jsonl"))
	syscall.Chflags(files[0], 0)
	os.Remove(files[0])
	l2, _ := audit.Open(logDir)
	for i := 0; i < 6; i++ {
		l2.Append(audit.Event{Type: "exec", Actor: "someone-else"})
	}
	l2.Close()
	if lv, _ := audit.Verify(logDir); !lv.OK {
		t.Fatal("rewritten chain should verify locally (that's the point)")
	}
	res, _ = a.VerifyRemote(context.Background(), logDir)
	if res.OK || !strings.Contains(res.Problem, "rewritten") {
		t.Fatalf("rewrite not detected: %+v", res)
	}
}
