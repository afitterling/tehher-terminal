package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// welcome is the human-readable startup screen.
type welcome struct {
	host, fp, code, adminSock, dataDir string
	port                               int
	codeUntil                          time.Time

	relay     bool
	relayHost string
	anchoring bool

	sandboxID, folder, mountName, network string
	writable                              bool

	guest, password, invite string
	copied                  bool
}

func (w welcome) print(out io.Writer) {
	bold, dim, green, reset := "\033[1m", "\033[2m", "\033[32m", "\033[0m"
	if f, ok := out.(*os.File); !ok || !isTerminal(f) {
		bold, dim, green, reset = "", "", "", ""
	}
	line := func(label, value string) { fmt.Fprintf(out, "  %-15s %s\n", label, value) }
	section := func(title string) { fmt.Fprintf(out, "\n%s%s%s\n", bold, title, reset) }

	fmt.Fprintf(out, "\n%sTermctl is running on %s%s  %s(version %s)%s\n", bold, w.host, reset, dim, version, reset)

	section("Access")
	line("Local network", fmt.Sprintf("yes (port %d)", w.port))
	if w.relay {
		line("From anywhere", "yes, via the Termctl relay as "+w.relayHost+" (connecting…)")
	} else {
		line("From anywhere", "off (enable remote access in Settings)")
	}
	if w.code != "" {
		line("Pair a phone", fmt.Sprintf("code %s%s%s  %s(valid until %s)%s", bold, w.code, reset, dim, w.codeUntil.Format("15:04"), reset))
	}

	if w.sandboxID != "" {
		section("Sandbox")
		access := "read-only"
		if w.writable {
			access = "read and write"
		}
		net := map[string]string{"none": "no network", "egress": "internet only (no LAN, no access to this Mac)", "full": "full network"}[w.network]
		line("Folder", w.folder)
		line("Appears as", "/mnt/"+w.mountName+"  ("+access+")")
		line("Network", net)
	}

	if w.guest != "" {
		section("Guest")
		line("Username", w.guest)
		if w.password != "" {
			line("Password", bold+w.password+reset+"   ← shown only now; send it separately")
		} else {
			line("Password", "unchanged (reset it in the host app if needed)")
		}
		if w.invite != "" {
			where := "LAN only"
			if w.relay {
				where = "works from any network"
			}
			fmt.Fprintf(out, "\n  %sInvite link%s (%s)", bold, reset, where)
			if w.copied {
				fmt.Fprintf(out, " %s— copied to the clipboard%s", green, reset)
			}
			fmt.Fprintf(out, ":\n  %s\n", w.invite)
			fmt.Fprintf(out, "  %sThe guest opens it in the Termctl app and types the password.%s\n", dim, reset)
		}
	}

	section("Recording")
	line("Sessions", "sandbox sessions are always recorded")
	if w.anchoring {
		line("Audit log", "tamper-evident, anchored off this Mac")
	} else {
		line("Audit log", "tamper-evident")
	}
	line("Stored in", w.dataDir)
	fmt.Fprintf(out, "\n%sPress Ctrl-C to stop. Fingerprint: %s%s\n\n", dim, shortFP(w.fp), reset)
}

func shortFP(fp string) string {
	if len(fp) < 16 {
		return fp
	}
	return strings.ToLower(fp[:8] + "…" + fp[len(fp)-8:])
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// copyToClipboard puts s on the macOS clipboard when run interactively.
func copyToClipboard(s string) bool {
	if runtime.GOOS != "darwin" || s == "" || !isTerminal(os.Stderr) {
		return false
	}
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run() == nil
}
