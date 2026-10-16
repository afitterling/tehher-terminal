package audit

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

// Recorder writes an asciicast v2 recording (https://docs.asciinema.org) of a
// terminal session: output ("o"), input ("i") and resize ("r") events. On
// Close the file is gzipped and its SHA-256 returned for the audit chain.
type Recorder struct {
	mu       sync.Mutex
	path     string
	f        *os.File
	start    time.Time
	inCarry  []byte
	outCarry []byte
	bytes    int64
	closed   bool
}

// RecordingInfo describes a finished recording.
type RecordingInfo struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// NewRecorder creates <dir>/<space>/<session>-<unix>.cast and writes the header.
func NewRecorder(dir, space, session, title string, cols, rows uint16) (*Recorder, error) {
	sub := filepath.Join(dir, safeName(space))
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, err
	}
	start := time.Now()
	path := filepath.Join(sub, fmt.Sprintf("%s-%s.cast", start.UTC().Format("20060102T150405Z"), safeName(session)))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	hdr, _ := json.Marshal(map[string]any{
		"version": 2, "width": cols, "height": rows, "timestamp": start.Unix(),
		"title": title, "env": map[string]string{"TERM": "xterm-256color"},
	})
	if _, err := f.Write(append(hdr, '\n')); err != nil {
		f.Close()
		return nil, err
	}
	return &Recorder{path: path, f: f, start: start}, nil
}

// Path is the (uncompressed, in-progress) recording path.
func (r *Recorder) Path() string { return r.path }

// Output records bytes the terminal displayed.
func (r *Recorder) Output(p []byte) { r.event("o", &r.outCarry, p) }

// Input records bytes the user typed.
func (r *Recorder) Input(p []byte) { r.event("i", &r.inCarry, p) }

// Resize records a terminal size change.
func (r *Recorder) Resize(cols, rows uint16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.write("r", fmt.Sprintf("%dx%d", cols, rows))
}

// event writes one event, carrying an incomplete trailing UTF-8 sequence over
// to the next chunk so multi-byte characters split across reads survive.
func (r *Recorder) event(kind string, carry *[]byte, p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	buf := append(*carry, p...)
	cut := len(buf)
	for i := 1; i <= 3 && i <= len(buf); i++ {
		b := buf[len(buf)-i]
		if b&0xC0 != 0x80 { // lead or ASCII byte
			if !utf8.FullRune(buf[len(buf)-i:]) {
				cut = len(buf) - i
			}
			break
		}
	}
	*carry = append([]byte(nil), buf[cut:]...)
	if cut > 0 {
		r.write(kind, string(buf[:cut]))
	}
}

func (r *Recorder) write(kind, data string) {
	if r.closed {
		return
	}
	t := time.Since(r.start).Seconds()
	line, _ := json.Marshal([]any{float64(int64(t*1e6)) / 1e6, kind, data})
	n, _ := r.f.Write(append(line, '\n'))
	r.bytes += int64(n)
}

// Close finishes the recording, gzips it to <path>.gz and returns its hash.
func (r *Recorder) Close() (RecordingInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return RecordingInfo{}, fmt.Errorf("already closed")
	}
	if len(r.outCarry) > 0 {
		r.write("o", string(r.outCarry))
	}
	if len(r.inCarry) > 0 {
		r.write("i", string(r.inCarry))
	}
	r.closed = true
	if err := r.f.Close(); err != nil {
		return RecordingInfo{}, err
	}
	gzPath := r.path + ".gz"
	if err := gzipFile(r.path, gzPath); err != nil {
		return RecordingInfo{Path: r.path}, err
	}
	_ = os.Remove(r.path)
	sum, size, err := hashFile(gzPath)
	return RecordingInfo{Path: gzPath, SHA256: sum, Bytes: size}, err
}

func gzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	if _, err := io.Copy(zw, in); err != nil {
		out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func safeName(s string) string {
	out := make([]rune, 0, len(s))
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
			out = append(out, c)
		default:
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "_"
	}
	return string(out)
}
