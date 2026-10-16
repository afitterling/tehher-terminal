package setup

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAgent serves a minimal admin API on a unix socket. It rejects unknown
// settings keys like the real agent (DisallowUnknownFields).
func fakeAgent(t *testing.T, withNewRoutes bool) (*Client, *Settings) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tcs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	stored := Settings{
		"port": 7681.0, "bind": "", "sandboxRoot": "/Users/x/TermctlSpaces",
		"sharedPaths": []any{"/Users"}, "guestsEnabled": true,
		"defaultLimits": map[string]any{"cpus": 1.0, "memoryMB": 1024.0, "network": false},
		"futureKey":     "keep-me",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/settings", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(stored)
	})
	mux.HandleFunc("PUT /v1/settings", func(w http.ResponseWriter, r *http.Request) {
		var in Settings
		json.NewDecoder(r.Body).Decode(&in)
		for k := range in {
			if _, ok := stored[k]; !ok {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": "unknown field " + k})
				return
			}
		}
		stored = in
		json.NewEncoder(w).Encode(map[string]any{"settings": in, "restartRequired": true})
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"host":"mac.local","port":7681,"fingerprint":"AB","pairingCode":"123456"}`))
	})
	if withNewRoutes {
		mux.HandleFunc("POST /v1/settings/validate", func(w http.ResponseWriter, r *http.Request) {
			var in Settings
			json.NewDecoder(r.Body).Decode(&in)
			if p, _ := in["port"].(float64); p > 65535 {
				json.NewEncoder(w).Encode(Validation{OK: false, Errors: []FieldError{{"port", "port out of range"}}})
				return
			}
			json.NewEncoder(w).Encode(Validation{OK: true})
		})
		mux.HandleFunc("GET /v1/fs/list", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("path") == "/nope" {
				w.WriteHeader(404)
				w.Write([]byte(`{"error":"no such folder"}`))
				return
			}
			w.Write([]byte(`{"path":"/Users","parent":"/","entries":[{"name":"x","path":"/Users/x"}]}`))
		})
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return NewClient(sock), &stored
}

func TestClientRoundTripPreservesUnknownKeys(t *testing.T) {
	c, stored := fakeAgent(t, true)
	ctx := context.Background()
	s, err := c.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Set(s, "port", "7690"); err != nil {
		t.Fatal(err)
	}
	if err := Set(s, "defaultLimits.memoryMB", "2048"); err != nil {
		t.Fatal(err)
	}
	if err := Set(s, "sharedPaths", "/Users, /Volumes/data"); err != nil {
		t.Fatal(err)
	}
	restart, err := c.PutSettings(ctx, s)
	if err != nil || !restart {
		t.Fatalf("put: %v %v", restart, err)
	}
	got := *stored
	if got["port"] != 7690.0 || got["futureKey"] != "keep-me" {
		t.Fatalf("stored = %v", got)
	}
	if got["defaultLimits"].(map[string]any)["memoryMB"] != 2048.0 {
		t.Fatalf("nested set lost: %v", got["defaultLimits"])
	}
	if len(got["sharedPaths"].([]any)) != 2 {
		t.Fatalf("list: %v", got["sharedPaths"])
	}
}

func TestValidateAndFSList(t *testing.T) {
	c, _ := fakeAgent(t, true)
	ctx := context.Background()
	v, ok, err := c.Validate(ctx, Settings{"port": 70000.0})
	if err != nil || !ok || v.OK || v.Errors[0].Field != "port" {
		t.Fatalf("validate: %+v %v %v", v, ok, err)
	}
	d, ok, err := c.ListDir(ctx, "/Users", false)
	if err != nil || !ok || d.Entries[0].Path != "/Users/x" {
		t.Fatalf("list: %+v %v %v", d, ok, err)
	}
	if _, ok, err := c.ListDir(ctx, "/nope", false); err == nil || !ok {
		t.Fatalf("missing folder must be an error from a supporting agent: %v %v", ok, err)
	}
}

func TestOlderAgentDegradesGracefully(t *testing.T) {
	c, _ := fakeAgent(t, false)
	ctx := context.Background()
	v, ok, err := c.Validate(ctx, Settings{})
	if err != nil || ok || !v.OK {
		t.Fatalf("validate on old agent: %+v %v %v", v, ok, err)
	}
	if _, ok, err := c.ListDir(ctx, "/Users", false); err != nil || ok {
		t.Fatalf("fs/list on old agent: %v %v", ok, err)
	}
}

func TestPutErrorSurfacesAgentMessage(t *testing.T) {
	c, _ := fakeAgent(t, true)
	_, err := c.PutSettings(context.Background(), Settings{"bogus": 1.0})
	if err == nil || !strings.Contains(err.Error(), "unknown field bogus") {
		t.Fatalf("err = %v", err)
	}
}

func TestSetTypes(t *testing.T) {
	s := Settings{"b": true, "n": 1.0, "l": []any{"a"}, "o": map[string]any{"x": 1.0}, "str": "x"}
	cases := []struct {
		k, v    string
		want    any
		wantErr bool
	}{
		{"b", "false", false, false},
		{"b", "nope", nil, true},
		{"n", "2.5", 2.5, false},
		{"n", "x", nil, true},
		{"str", "123", "123", false}, // stays a string
		{"new", "true", true, false},
		{"new2", "42", 42.0, false},
		{"new3", "hi", "hi", false},
		{"o", "1", nil, true},
	}
	for _, c := range cases {
		err := Set(s, c.k, c.v)
		if (err != nil) != c.wantErr {
			t.Errorf("Set(%s=%s) err=%v", c.k, c.v, err)
			continue
		}
		if !c.wantErr && s[c.k] != c.want {
			t.Errorf("Set(%s=%s) = %#v, want %#v", c.k, c.v, s[c.k], c.want)
		}
	}
	if err := Set(s, "l", ""); err != nil || len(s["l"].([]any)) != 0 {
		t.Errorf("empty list: %v %v", s["l"], err)
	}
}

func TestFlattenAndDiff(t *testing.T) {
	a := Settings{"port": 7681.0, "defaultLimits": map[string]any{"cpus": 1.0}, "sharedPaths": []any{"/Users"}}
	b := Clone(a)
	Set(b, "defaultLimits.cpus", "2")
	lines := Flatten(a)
	if strings.Join(lines, "|") != "defaultLimits.cpus = 1|port = 7681|sharedPaths = /Users" {
		t.Fatalf("flatten = %v", lines)
	}
	d := diff(a, b)
	if len(d) != 1 || !strings.Contains(d[0], "defaultLimits.cpus") {
		t.Fatalf("diff = %v", d)
	}
}

func TestPairURL(t *testing.T) {
	st := Status{Host: "mac.local", Port: 7681, Fingerprint: "AB:CD", PairingCode: "123456"}
	u := PairURL(st)
	if !strings.HasPrefix(u, "termctl://pair?") || !strings.Contains(u, "code=123456") || strings.Contains(u, "relay=") {
		t.Fatalf("url = %s", u)
	}
}
