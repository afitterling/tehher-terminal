package audit

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeN(t *testing.T, dir string, n int) *Log {
	t.Helper()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := l.Append(Event{Type: "exec", Actor: "bob", Space: "lab", Data: map[string]any{"argv": []string{"ls", "-la"}, "i": i}}); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func files(t *testing.T, dir string) []string {
	fs, err := listFiles(dir)
	if err != nil || len(fs) == 0 {
		t.Fatalf("no audit files: %v", err)
	}
	return fs
}

func TestChainVerifies(t *testing.T) {
	dir := tdir(t)
	l := writeN(t, dir, 10)
	l.Close()
	res, err := Verify(dir)
	if err != nil || !res.OK || res.Entries != 10 || res.Pruned {
		t.Fatalf("verify = %+v, %v", res, err)
	}
	// Reopening continues the chain.
	l = writeN(t, dir, 3)
	l.Close()
	res, _ = Verify(dir)
	if !res.OK || res.LastSeq != 13 {
		t.Fatalf("after reopen: %+v", res)
	}
}

func TestChainContinuesAcrossDays(t *testing.T) {
	dir := tdir(t)
	l, _ := Open(dir)
	day := time.Date(2026, 9, 1, 23, 59, 0, 0, time.UTC)
	l.now = func() time.Time { return day }
	l.Append(Event{Type: "a"})
	day = day.Add(2 * time.Minute)
	l.Append(Event{Type: "b"})
	l.Close()
	if n := len(files(t, dir)); n != 2 {
		t.Fatalf("want 2 files, got %d", n)
	}
	if res, _ := Verify(dir); !res.OK || res.Entries != 2 {
		t.Fatalf("verify: %+v", res)
	}
}

// rewrite replaces the audit file's lines via fn (clearing uappnd first, as an
// attacker with the admin's rights could).
func rewrite(t *testing.T, dir string, fn func([]string) []string) {
	t.Helper()
	p := filepath.Join(dir, files(t, dir)[0])
	clearAppendOnly(p)
	b, _ := os.ReadFile(p)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	lines = fn(lines)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTamperDetected(t *testing.T) {
	cases := map[string]func([]string) []string{
		"edit": func(l []string) []string {
			l[4] = strings.Replace(l[4], `"bob"`, `"eve"`, 1)
			return l
		},
		"delete": func(l []string) []string { return append(l[:3], l[4:]...) },
		"reorder": func(l []string) []string {
			l[2], l[3] = l[3], l[2]
			return l
		},
		"truncate-head": func(l []string) []string { return l[1:] }, // detected as pruned, not broken
		"rehash-one": func(l []string) []string {
			// Recomputing the edited entry's own hash still breaks the next link.
			var e Entry
			json.Unmarshal([]byte(l[4]), &e)
			e.Actor = "eve"
			e.Hash = hashEntry(e)
			b, _ := json.Marshal(e)
			l[4] = string(b)
			return l
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			dir := tdir(t)
			writeN(t, dir, 8).Close()
			rewrite(t, dir, fn)
			res, err := Verify(dir)
			if err != nil {
				t.Fatal(err)
			}
			if name == "truncate-head" {
				if !res.OK || !res.Pruned {
					t.Fatalf("want pruned chain, got %+v", res)
				}
				return
			}
			if res.OK {
				t.Fatalf("tampering (%s) not detected: %+v", name, res)
			}
			t.Logf("%s -> %s: %s", name, res.BrokenAt, res.Problem)
		})
	}
}

func TestAppendOnlyFlag(t *testing.T) {
	dir := tdir(t)
	writeN(t, dir, 1).Close()
	p := filepath.Join(dir, files(t, dir)[0])
	defer clearAppendOnly(p)
	if err := os.WriteFile(p, []byte("x"), 0o600); err == nil && isDarwin() {
		t.Fatal("overwriting an append-only audit file should fail on macOS")
	}
}

func TestQuery(t *testing.T) {
	dir := tdir(t)
	l, _ := Open(dir)
	l.Append(Event{Type: "login", Actor: "bob"})
	l.Append(Event{Type: "exec", Actor: "bob", Space: "lab"})
	l.Append(Event{Type: "exec", Actor: "amy", Space: "ops"})
	l.Close()
	got, _ := Query(dir, Filter{Types: []string{"exec"}})
	if len(got) != 2 || got[0].Actor != "amy" {
		t.Fatalf("newest-first exec query: %+v", got)
	}
	got, _ = Query(dir, Filter{Space: "lab"})
	if len(got) != 1 || got[0].Seq != 2 {
		t.Fatalf("space query: %+v", got)
	}
	got, _ = Query(dir, Filter{Before: 3, Limit: 1})
	if len(got) != 1 || got[0].Seq != 2 {
		t.Fatalf("paging: %+v", got)
	}
}

func TestRecorderAsciicast(t *testing.T) {
	dir := tdir(t)
	r, err := NewRecorder(dir, "lab", "s1", "Lab", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	r.Input([]byte("ls\r"))
	euro := []byte("€ok\n") // 3-byte rune split across two reads
	r.Output(euro[:1])
	r.Output(euro[1:])
	r.Resize(100, 30)
	info, err := r.Close()
	if err != nil || info.SHA256 == "" || !strings.HasSuffix(info.Path, ".cast.gz") {
		t.Fatalf("close: %+v %v", info, err)
	}
	f, _ := os.Open(info.Path)
	zr, _ := gzip.NewReader(f)
	b, _ := io.ReadAll(zr)
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	var hdr map[string]any
	if err := json.Unmarshal(lines[0], &hdr); err != nil || hdr["version"].(float64) != 2 {
		t.Fatalf("header: %s", lines[0])
	}
	var kinds, data []string
	for _, ln := range lines[1:] {
		var ev []any
		if err := json.Unmarshal(ln, &ev); err != nil {
			t.Fatalf("event %s: %v", ln, err)
		}
		kinds = append(kinds, ev[1].(string))
		data = append(data, ev[2].(string))
	}
	if strings.Join(kinds, ",") != "i,o,r" || data[1] != "€ok\n" || data[2] != "100x30" {
		t.Fatalf("events kinds=%v data=%q", kinds, data)
	}
}

func TestSingleWriter(t *testing.T) {
	dir := tdir(t)
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("second writer on the same audit folder must be refused")
	}
	l.Close()
	l2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	l2.Close()
}

func TestCommandsFromRecording(t *testing.T) {
	cast := `{"version":2,"width":80,"height":24}
[0.5,"i","ls -la\r"]
[0.6,"o","total 0\r\n"]
[1.0,"i","ech"]
[1.1,"i","o hi\u007f\u007fhello\r"]
[2.0,"i","rm -rf x\u0003"]
[3.0,"i","\u001b[A\r"]
[4.0,"i","\u001b[200~cat /mnt/data/f\u001b[201~\r"]
[5.0,"i","git sta\t\r"]
`
	got, err := Commands(strings.NewReader(cast))
	if err != nil {
		t.Fatal(err)
	}
	want := []Command{
		{0.5, "ls -la", false},
		{1.1, "echo hello", false},
		{3.0, "", true},
		{4.0, "cat /mnt/data/f", false},
		{5.0, "git sta", true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("cmd %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
