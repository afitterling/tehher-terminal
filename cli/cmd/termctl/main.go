// Command termctl shares the terminal it is launched in with the iPhone app.
//
// Run `termctl share` inside any terminal: it prints a join PIN, advertises
// itself on the LAN over the same protocol as termctl-agent, and mirrors this
// exact shell to any phone that enters the PIN. The local terminal keeps
// working normally; the phone sees the same output and can type into it.
package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/sp33c/termctl-agent/certs"
	"github.com/sp33c/termctl-agent/discovery"
	"github.com/sp33c/termctl-cli/internal/setup"
	"github.com/sp33c/termctl-cli/internal/share"
	"github.com/sp33c/termctl-cli/internal/term"
)

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		return
	}
	switch args[0] {
	case "share":
		runShare(args[1:])
	case "setup":
		setup.Exit(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "termctl: unknown command %q\n\n", args[0])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `termctl — share the current terminal with the iPhone app, or set up the agent

Usage:
  termctl share [-port N] [-- command [args...]]
  termctl setup [--show | set key=value ...]   configure termctl-agent (see termctl setup -h)

Run it inside a terminal. It prints a join PIN; open the iPhone app, pick this
machine, and enter the PIN to attach to this exact terminal.

Flags:
  -port N   TLS WebSocket port to listen on (default 7682)
  -- cmd    run cmd instead of $SHELL as the shared shell
`)
}

func runShare(argv []string) {
	port := 7682
	shell := ""
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "-port", "--port":
			if i+1 < len(argv) {
				i++
				fmt.Sscanf(argv[i], "%d", &port)
			}
		case "--":
			if i+1 < len(argv) {
				shell = argv[i+1]
			}
			i = len(argv)
		}
	}

	if !term.IsTerminal() {
		log.Fatal("termctl share must be run inside an interactive terminal")
	}

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "termctl"
	}

	cert, err := certs.LoadOrCreate(configDir(), hostname)
	if err != nil {
		log.Fatalf("tls cert: %v", err)
	}
	fp := certs.Fingerprint(cert)

	pins, err := share.NewPINStore()
	if err != nil {
		log.Fatalf("pin: %v", err)
	}

	// Take over the terminal: from here on, output must use \r\n.
	shared, err := term.Start(shell)
	if err != nil {
		log.Fatalf("start shell: %v", err)
	}
	restored := false
	restore := func() {
		if !restored {
			shared.Restore()
			restored = true
		}
	}
	defer restore()

	srv := share.NewServer(shared, pins)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", srv.Handler())
	mux.HandleFunc("/", srv.Handler())
	httpServer := &http.Server{
		Addr:      fmt.Sprintf(":%d", port),
		Handler:   mux,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	}
	go func() {
		if err := httpServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			restore()
			log.Fatalf("server: %v", err)
		}
	}()

	instance := fmt.Sprintf("%s (terminal)", hostname)
	adv, err := discovery.Advertise(instance, port, fp, runtime.GOOS)
	if err != nil {
		printBanner(instance, port, fp, pins.PIN(), false)
	} else {
		defer adv.Shutdown()
		printBanner(instance, port, fp, pins.PIN(), true)
	}

	// Restore the terminal on SIGTERM (e.g. a kill from another window).
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	go func() {
		<-sigs
		restore()
		os.Exit(0)
	}()

	// Resize the PTY when the local terminal changes size.
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	go func() {
		for range winch {
			shared.Resize()
		}
	}()

	// Local keyboard -> shared shell.
	go func() { _, _ = io.Copy(shared.Ptmx, os.Stdin) }()

	// Shared shell -> local screen + every attached phone.
	buf := make([]byte, 32*1024)
	for {
		n, rerr := shared.Ptmx.Read(buf)
		if n > 0 {
			_, _ = os.Stdout.Write(buf[:n])
			srv.Broadcast(buf[:n])
		}
		if rerr != nil {
			break
		}
	}

	exit := shared.Wait()
	srv.NotifyClosed(exit)
	restore()
	fmt.Fprintf(os.Stderr, "\r\n[termctl] terminal closed.\r\n")
	os.Exit(exit)
}

func printBanner(instance string, port int, fp, pin string, mdns bool) {
	w := os.Stderr
	fmt.Fprintf(w, "\r\n")
	fmt.Fprintf(w, "  ┌─────────────────────────────────────────────┐\r\n")
	fmt.Fprintf(w, "  │  termctl — sharing this terminal              │\r\n")
	fmt.Fprintf(w, "  │                                               │\r\n")
	fmt.Fprintf(w, "  │     JOIN PIN:  %-6s                         │\r\n", pin)
	fmt.Fprintf(w, "  │                                               │\r\n")
	fmt.Fprintf(w, "  │  Open the iPhone app, pick \"%s\"\r\n", instance)
	fmt.Fprintf(w, "  │  and enter the PIN above to join.             │\r\n")
	fmt.Fprintf(w, "  └─────────────────────────────────────────────┘\r\n")
	if !mdns {
		fmt.Fprintf(w, "  (mDNS unavailable — connect by IP at port %d)\r\n", port)
	}
	fmt.Fprintf(w, "  fingerprint: %s\r\n\r\n", fp)
}

func configDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "termctl-cli")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".termctl-cli")
}
