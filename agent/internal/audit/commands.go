package audit

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Command is one line typed in a recorded session, reconstructed from the
// recording's input ("i") events.
type Command struct {
	At   float64 `json:"at"`   // seconds since the session started (when Enter was pressed)
	Line string  `json:"line"` // what was typed, after simple line editing
	// Edited is true when the line used cursor keys, history recall, tab
	// completion or other escape sequences: the text may then differ from
	// what the shell ran. The recording's output shows the real result.
	Edited bool `json:"edited,omitempty"`
}

// CommandsFromFile reads a .cast or .cast.gz recording (falling back to the
// other variant while a session is still running) and returns its commands.
func CommandsFromFile(path string) ([]Command, error) {
	f, err := os.Open(path)
	if err != nil {
		alt := path + ".gz"
		if strings.HasSuffix(path, ".gz") {
			alt = strings.TrimSuffix(path, ".gz")
		}
		if f, err = os.Open(alt); err != nil {
			return nil, err
		}
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(f.Name(), ".gz") {
		zr, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		r = zr
	}
	return Commands(r)
}

// Commands reconstructs typed lines from an asciicast v2 stream. It applies
// backspace, Ctrl-U (kill line), Ctrl-W (kill word) and Ctrl-C (discard), and
// skips escape sequences (marking the line as edited). Bracketed paste
// markers are removed; pasted text counts as typed.
func Commands(r io.Reader) ([]Command, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	if !sc.Scan() {
		return nil, fmt.Errorf("empty recording")
	}
	var hdr struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(sc.Bytes(), &hdr); err != nil || hdr.Version != 2 {
		return nil, fmt.Errorf("not an asciicast v2 recording")
	}
	out := []Command{}
	var line []rune
	edited := false
	for sc.Scan() {
		var ev []json.RawMessage
		if json.Unmarshal(sc.Bytes(), &ev) != nil || len(ev) != 3 {
			continue
		}
		var at float64
		var kind, data string
		_ = json.Unmarshal(ev[0], &at)
		_ = json.Unmarshal(ev[1], &kind)
		_ = json.Unmarshal(ev[2], &data)
		if kind != "i" {
			continue
		}
		data = strings.NewReplacer("\x1b[200~", "", "\x1b[201~", "").Replace(data)
		for i := 0; i < len(data); {
			c, size := utf8.DecodeRuneInString(data[i:])
			switch {
			case c == '\r' || c == '\n':
				if s := strings.TrimSpace(string(line)); s != "" || edited {
					out = append(out, Command{At: at, Line: string(line), Edited: edited})
				}
				line, edited = line[:0], false
			case c == 0x7f || c == '\b':
				if len(line) > 0 {
					line = line[:len(line)-1]
				}
			case c == 0x15: // Ctrl-U
				line = line[:0]
			case c == 0x17: // Ctrl-W
				j := len(line)
				for j > 0 && line[j-1] == ' ' {
					j--
				}
				for j > 0 && line[j-1] != ' ' {
					j--
				}
				line = line[:j]
			case c == 0x03: // Ctrl-C: the line is abandoned
				line, edited = line[:0], false
			case c == 0x1b: // escape sequence (arrows, history, etc.)
				edited = true
				i += escapeLen(data[i:])
				continue
			case c == '\t':
				edited = true // completion: the shell filled in the rest
			case c < 0x20:
				// other control keys: ignore
			default:
				line = append(line, c)
			}
			i += size
		}
	}
	return out, sc.Err()
}

// escapeLen returns the length of the escape sequence starting at s[0]=ESC.
func escapeLen(s string) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[': // CSI: ESC [ params final(0x40-0x7e)
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
		}
		return len(s)
	case 'O': // SS3: ESC O x
		return min(3, len(s))
	default: // ESC x (e.g. Alt+key)
		return 2
	}
}
