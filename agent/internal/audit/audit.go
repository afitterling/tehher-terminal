// Package audit is the agent's tamper-evident audit log.
//
// Entries are appended to daily JSONL files (audit-YYYY-MM-DD.jsonl). Every
// entry carries the hash of the previous one and its own hash over its full
// content, so editing, deleting or reordering any line breaks the chain and is
// reported by Verify. The chain continues across files.
package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Genesis is the prev-hash of the very first entry.
var Genesis = strings.Repeat("0", 64)

// Entry is one audit record.
type Entry struct {
	Seq     uint64          `json:"seq"`
	TS      string          `json:"ts"` // RFC3339Nano, UTC
	Type    string          `json:"type"`
	Actor   string          `json:"actor,omitempty"` // username or device label
	Role    string          `json:"role,omitempty"`  // owner | guest | admin | system
	Space   string          `json:"space,omitempty"`
	Session string          `json:"session,omitempty"`
	IP      string          `json:"ip,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Prev    string          `json:"prev"`
	Hash    string          `json:"hash,omitempty"`
}

// Event is what callers pass to Append; the log fills in seq, time and hashes.
type Event struct {
	Type    string
	Actor   string
	Role    string
	Space   string
	Session string
	IP      string
	Data    any
}

// Log appends to the audit chain.
type Log struct {
	mu     sync.Mutex
	dir    string
	seq    uint64
	last   string
	day    string
	f      *os.File
	lock   *os.File
	closed bool
	now    func() time.Time
}

// Open opens (or creates) the audit log in dir and recovers the chain head.
func Open(dir string) (*Log, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	// One writer per chain: a second agent appending to the same folder
	// would fork the chain.
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("audit log %s is in use by another termctl-agent", dir)
	}
	l := &Log{dir: dir, last: Genesis, now: time.Now, lock: lock}
	files, err := listFiles(dir)
	if err != nil {
		lock.Close()
		return nil, err
	}
	if len(files) > 0 {
		e, err := lastEntry(filepath.Join(dir, files[len(files)-1]))
		if err != nil {
			return nil, fmt.Errorf("recover audit head: %w", err)
		}
		if e != nil {
			l.seq, l.last = e.Seq, e.Hash
		}
	}
	return l, nil
}

// Dir is the directory holding the audit files.
func (l *Log) Dir() string { return l.dir }

// Append writes one event to the chain.
func (l *Log) Append(ev Event) (Entry, error) {
	var data json.RawMessage
	if ev.Data != nil {
		b, err := json.Marshal(ev.Data)
		if err != nil {
			return Entry{}, err
		}
		data = b
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return Entry{}, errors.New("audit log closed")
	}
	now := l.now().UTC()
	e := Entry{
		Seq: l.seq + 1, TS: now.Format(time.RFC3339Nano), Type: ev.Type,
		Actor: ev.Actor, Role: ev.Role, Space: ev.Space, Session: ev.Session, IP: ev.IP,
		Data: data, Prev: l.last,
	}
	e.Hash = hashEntry(e)
	line, _ := json.Marshal(e)

	if err := l.rotate(now); err != nil {
		return Entry{}, err
	}
	if _, err := l.f.Write(append(line, '\n')); err != nil {
		return Entry{}, err
	}
	l.seq, l.last = e.Seq, e.Hash
	return e, nil
}

// Head returns the current chain head (seq 0 and Genesis when empty).
func (l *Log) Head() (uint64, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq, l.last
}

// Must appends and logs (but does not fail on) write errors; audit failures
// must never take down a terminal session, yet they must be visible.
func (l *Log) Must(ev Event) {
	if _, err := l.Append(ev); err != nil {
		fmt.Fprintf(os.Stderr, "AUDIT WRITE FAILED (%s): %v\n", ev.Type, err)
	}
}

// Close closes the current file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	var err error
	if l.f != nil {
		err = l.f.Close()
		l.f = nil
	}
	if l.lock != nil {
		l.lock.Close() // releases the flock
		l.lock = nil
	}
	return err
}

func (l *Log) rotate(now time.Time) error {
	day := now.Format("2006-01-02")
	if l.f != nil && day == l.day {
		return nil
	}
	if l.f != nil {
		_ = l.f.Close()
	}
	path := filepath.Join(l.dir, "audit-"+day+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	setAppendOnly(path)
	l.f, l.day = f, day
	return nil
}

func hashEntry(e Entry) string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func listFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "audit-") && strings.HasSuffix(n, ".jsonl") {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

func lastEntry(path string) (*Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var last *Entry
	err = scanFile(f, func(e Entry, _ []byte) error {
		c := e
		last = &c
		return nil
	})
	return last, err
}

func scanFile(r io.Reader, fn func(Entry, []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return fmt.Errorf("malformed line: %w", err)
		}
		if err := fn(e, line); err != nil {
			return err
		}
	}
	return sc.Err()
}

// VerifyResult summarises a chain check.
type VerifyResult struct {
	OK       bool   `json:"ok"`
	Entries  uint64 `json:"entries"`
	Files    int    `json:"files"`
	FirstSeq uint64 `json:"firstSeq"`
	LastSeq  uint64 `json:"lastSeq"`
	Head     string `json:"head"`
	Pruned   bool   `json:"pruned"` // chain starts after genesis (older files removed)
	BrokenAt string `json:"brokenAt,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// Verify walks every audit file in dir and checks the hash chain.
func Verify(dir string) (VerifyResult, error) {
	files, err := listFiles(dir)
	if err != nil {
		return VerifyResult{}, err
	}
	res := VerifyResult{OK: true, Files: len(files)}
	var prev string
	var seq uint64
	first := true
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return res, err
		}
		lineNo := 0
		err = scanFile(f, func(e Entry, _ []byte) error {
			lineNo++
			where := fmt.Sprintf("%s:%d (seq %d)", name, lineNo, e.Seq)
			if first {
				first = false
				res.FirstSeq = e.Seq
				if e.Prev != Genesis || e.Seq != 1 {
					res.Pruned = true
				}
			} else {
				if e.Prev != prev {
					return brokenErr{where, "prev hash does not match the previous entry (line deleted, inserted or reordered)"}
				}
				if e.Seq != seq+1 {
					return brokenErr{where, fmt.Sprintf("sequence gap: expected %d", seq+1)}
				}
			}
			if hashEntry(e) != e.Hash {
				return brokenErr{where, "entry hash mismatch (entry was modified)"}
			}
			prev, seq = e.Hash, e.Seq
			res.Entries++
			return nil
		})
		f.Close()
		var be brokenErr
		if errors.As(err, &be) {
			res.OK, res.BrokenAt, res.Problem = false, be.where, be.problem
			return res, nil
		}
		if err != nil {
			res.OK, res.BrokenAt, res.Problem = false, fmt.Sprintf("%s:%d", name, lineNo+1), err.Error()
			return res, nil
		}
	}
	res.LastSeq, res.Head = seq, prev
	return res, nil
}

type brokenErr struct{ where, problem string }

func (b brokenErr) Error() string { return b.where + ": " + b.problem }

// Filter selects entries for Query. Zero values match everything.
type Filter struct {
	From, To time.Time
	Types    []string
	Space    string
	Actor    string
	Session  string
	Text     string // substring match on the raw line
	Before   uint64 // only entries with seq < Before (paging, newest first)
	Limit    int
}

// Query returns matching entries, newest first.
func Query(dir string, fl Filter) ([]Entry, error) {
	files, err := listFiles(dir)
	if err != nil {
		return nil, err
	}
	if fl.Limit <= 0 || fl.Limit > 5000 {
		fl.Limit = 500
	}
	types := map[string]bool{}
	for _, t := range fl.Types {
		types[t] = true
	}
	var out []Entry
	for i := len(files) - 1; i >= 0 && len(out) < fl.Limit; i-- {
		day, _ := time.Parse("2006-01-02", strings.TrimSuffix(strings.TrimPrefix(files[i], "audit-"), ".jsonl"))
		if !fl.From.IsZero() && day.Add(24*time.Hour).Before(fl.From) {
			break
		}
		if !fl.To.IsZero() && day.After(fl.To) {
			continue
		}
		f, err := os.Open(filepath.Join(dir, files[i]))
		if err != nil {
			return nil, err
		}
		var dayEntries []Entry
		_ = scanFile(f, func(e Entry, raw []byte) error {
			if fl.Before != 0 && e.Seq >= fl.Before {
				return nil
			}
			if len(types) > 0 && !types[e.Type] {
				return nil
			}
			if fl.Space != "" && e.Space != fl.Space {
				return nil
			}
			if fl.Actor != "" && e.Actor != fl.Actor {
				return nil
			}
			if fl.Session != "" && e.Session != fl.Session {
				return nil
			}
			if fl.Text != "" && !strings.Contains(string(raw), fl.Text) {
				return nil
			}
			if !fl.From.IsZero() || !fl.To.IsZero() {
				ts, _ := time.Parse(time.RFC3339Nano, e.TS)
				if (!fl.From.IsZero() && ts.Before(fl.From)) || (!fl.To.IsZero() && ts.After(fl.To)) {
					return nil
				}
			}
			dayEntries = append(dayEntries, e)
			return nil
		})
		f.Close()
		for j := len(dayEntries) - 1; j >= 0 && len(out) < fl.Limit; j-- {
			out = append(out, dayEntries[j])
		}
	}
	return out, nil
}

// Prune deletes audit files older than days (0 = keep forever). The chain in
// the remaining files still verifies; Verify reports it as pruned.
func Prune(dir string, days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	files, err := listFiles(dir)
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02")
	n := 0
	for _, name := range files[:max(0, len(files)-1)] { // never the active file
		day := strings.TrimSuffix(strings.TrimPrefix(name, "audit-"), ".jsonl")
		if day < cutoff {
			p := filepath.Join(dir, name)
			clearAppendOnly(p)
			if os.Remove(p) == nil {
				n++
			}
		}
	}
	return n, nil
}

// Hashes returns seq -> hash for every entry in dir (for anchor checks).
func Hashes(dir string) (map[uint64]string, error) {
	files, err := listFiles(dir)
	if err != nil {
		return nil, err
	}
	out := map[uint64]string{}
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		err = scanFile(f, func(e Entry, _ []byte) error {
			out[e.Seq] = e.Hash
			return nil
		})
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
