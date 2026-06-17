// Command termctl-agent is the host daemon: it advertises itself on the LAN,
// serves a TLS WebSocket, and spawns PTY shell sessions for a paired iPhone.
package main

import (
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/certs"
	"github.com/sp33c/termctl-agent/internal/discovery"
	"github.com/sp33c/termctl-agent/internal/wsapi"
)

func main() {
	port := flag.Int("port", 7681, "TLS WebSocket port")
	flag.Parse()

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "termctl-host"
	}

	cfgDir := configDir()
	cert, err := certs.LoadOrCreate(cfgDir, hostname)
	if err != nil {
		log.Fatalf("tls cert: %v", err)
	}
	fp := certs.Fingerprint(cert)

	store, err := auth.NewStore(filepath.Join(cfgDir, "tokens.json"))
	if err != nil {
		log.Fatalf("auth store: %v", err)
	}

	adv, err := discovery.Advertise(hostname, *port, fp, runtime.GOOS)
	if err != nil {
		log.Printf("warning: mDNS advertise failed: %v (app can still connect by IP)", err)
	} else {
		defer adv.Shutdown()
	}

	srv := &wsapi.Server{Auth: store}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", srv.Handler())
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	// Also accept the upgrade at the root path: the iOS app connects to the
	// Bonjour *service* endpoint (so Network.framework resolves the right
	// interface, incl. link-local zones), and NWProtocolWebSocket cannot attach
	// a path to a non-URL endpoint — it always requests "/". /ws stays for
	// spec-compliant and web clients.
	mux.HandleFunc("/", srv.Handler())

	httpServer := &http.Server{
		Addr:      fmt.Sprintf(":%d", *port),
		Handler:   mux,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
	}

	banner(hostname, *port, fp, store.PairingCode())

	go func() {
		if err := httpServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down")
}

func banner(host string, port int, fp, code string) {
	log.Printf("termctl-agent running")
	log.Printf("  host:        %s", host)
	log.Printf("  listening:   wss://<this-machine>:%d/ws", port)
	log.Printf("  service:     %s (mDNS)", discovery.ServiceType)
	log.Printf("  fingerprint: %s", fp)
	log.Printf("  PAIRING CODE: %s   <- enter this in the iPhone app", code)
}

func configDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "termctl-agent")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".termctl-agent")
}
