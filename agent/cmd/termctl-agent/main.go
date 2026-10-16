// Command termctl-agent is the host daemon: it advertises itself on the LAN,
// serves a TLS WebSocket, and spawns PTY shell sessions for paired devices and
// for guests inside their Podman spaces. A local unix-socket admin API lets
// the macOS host app manage settings, spaces, users and the audit log.
//
//	termctl-agent [--port N] [--emit-status] [--admin-socket PATH]
//	termctl-agent --sandbox /path/to/folder [--sandbox-rw] [--sandbox-network none|egress|full] [--guest NAME]
//	termctl-agent audit verify [DIR]
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	dnssdlog "github.com/brutella/dnssd/log"
	"github.com/sp33c/termctl-agent/certs"
	"github.com/sp33c/termctl-agent/discovery"
	"github.com/sp33c/termctl-agent/internal/adminapi"
	"github.com/sp33c/termctl-agent/internal/anchor"
	"github.com/sp33c/termctl-agent/internal/audit"
	"github.com/sp33c/termctl-agent/internal/auth"
	"github.com/sp33c/termctl-agent/internal/config"
	"github.com/sp33c/termctl-agent/internal/hostkey"
	"github.com/sp33c/termctl-agent/internal/ptyhost"
	"github.com/sp33c/termctl-agent/internal/relayauth"
	"github.com/sp33c/termctl-agent/internal/spaces"
	"github.com/sp33c/termctl-agent/internal/tunnel"
	"github.com/sp33c/termctl-agent/internal/wsapi"
)

const version = "1.1.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "audit" {
		os.Exit(auditCmd(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "egress-rules" {
		// For Linux hosts with local podman: print the nftables rules an
		// administrator can install as root for "egress" spaces.
		fmt.Print(spaces.EgressRules())
		return
	}

	port := flag.Int("port", 0, "TLS WebSocket port (overrides settings.json)")
	emitStatus := flag.Bool("emit-status", false,
		"print one machine-readable JSON status line to stdout on startup "+
			"(used by the menu-bar app to show the pairing code and fingerprint)")
	exitWithParent := flag.Bool("exit-with-parent", false,
		"shut down when the parent process (the host app) goes away, e.g. after a crash")
	grantToken := flag.String("grant-token", os.Getenv("TERMCTL_GRANT_TOKEN"),
		"pre-authorised owner token (Cloud Connect); also TERMCTL_GRANT_TOKEN. In memory only")
	grantTTL := flag.Duration("grant-ttl", 10*time.Minute, "lifetime of --grant-token")
	var sb sandboxOpts
	flag.StringVar(&sb.folder, "sandbox", "", "put this host folder in a sandbox (a space, mounted at /mnt/<name>); created or updated on start")
	flag.StringVar(&sb.id, "sandbox-id", "", "space id for --sandbox (default: derived from the folder name)")
	flag.BoolVar(&sb.writable, "sandbox-rw", false, "let the sandbox change the folder (default: read-only)")
	flag.StringVar(&sb.network, "sandbox-network", "", "network for --sandbox: none (default), egress (internet only) or full")
	flag.StringVar(&sb.guest, "guest", "", "create this guest user for the --sandbox space (password printed once) and print an invite link")
	relayHost := flag.String("relay-host-id", "", "register at the relay under this name (e.g. your Mac's hostname) instead of the random id")
	adminSock := flag.String("admin-socket", "", "admin API unix socket (default <config>/admin.sock)")
	flag.Parse()

	dnssdlog.Info.Disable() // the mDNS library's info lines are noise for users

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "termctl-host"
	}

	cfgDir := configDir()
	settings, err := config.Open(filepath.Join(cfgDir, "settings.json"))
	if err != nil {
		log.Fatalf("settings: %v", err)
	}
	st := settings.Get()
	if *port != 0 {
		st.Port = *port
	}
	if *adminSock == "" {
		*adminSock = filepath.Join(cfgDir, "admin.sock")
	}

	cert, err := certs.LoadOrCreate(cfgDir, hostname)
	if err != nil {
		log.Fatalf("tls cert: %v", err)
	}
	fp := certs.Fingerprint(cert)

	store, err := auth.NewStore(cfgDir)
	if err != nil {
		log.Fatalf("auth store: %v", err)
	}
	if *grantToken != "" {
		if err := store.AddGrant(*grantToken, *grantTTL); err != nil {
			log.Fatalf("grant token: %v", err)
		}
		os.Unsetenv("TERMCTL_GRANT_TOKEN") // don't leak into spawned shells
	}
	spaceStore, err := spaces.OpenStore(filepath.Join(cfgDir, "spaces.json"))
	if err != nil {
		log.Fatalf("spaces: %v", err)
	}

	auditBase := st.AuditDir
	if auditBase == "" {
		auditBase = cfgDir
	}
	auditLog, err := audit.Open(filepath.Join(auditBase, "audit"))
	if err != nil {
		log.Fatalf("audit log: %v", err)
	}
	defer auditLog.Close()
	recordingsDir := filepath.Join(auditBase, "recordings")
	if err := os.MkdirAll(recordingsDir, 0o700); err != nil {
		log.Fatalf("recordings: %v", err)
	}
	var sandboxID, guestPassword string
	if sb.folder != "" {
		driver0 := &spaces.Driver{Runner: spaces.ExecRunner{}, Settings: settings.Get}
		sandboxID, guestPassword, err = ensureSandbox(sb, st, cfgDir, filepath.Join(auditBase, "audit"),
			spaceStore, driver0, store, auditLog)
		if err != nil {
			log.Fatalf("--sandbox: %v", err)
		}
	} else if sb.guest != "" {
		log.Fatalf("--guest needs --sandbox")
	}
	auditLog.Must(audit.Event{Type: "agent_start", Role: "system", Actor: "agent",
		Data: map[string]any{"version": version, "host": hostname, "port": st.Port, "fingerprint": fp,
			"relay": st.RelayEnabled}})

	driver := &spaces.Driver{Runner: spaces.ExecRunner{}, Settings: settings.Get}
	sessions := ptyhost.NewManager()

	srv := &wsapi.Server{
		Auth: store, Settings: settings, Spaces: spaceStore, Driver: driver,
		Audit: auditLog, Sessions: sessions, RecordingsDir: func() string { return recordingsDir },
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.RunSweeper(ctx, 15*time.Second)
	go pruneLoop(ctx, auditLog, settings)

	adv, err := discovery.Advertise(hostname, st.Port, fp, runtime.GOOS)
	if err != nil {
		log.Printf("warning: mDNS advertise failed: %v (app can still connect by IP)", err)
	} else {
		defer adv.Shutdown()
	}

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
		Addr:              net.JoinHostPort(st.Bind, strconv.Itoa(st.Port)),
		Handler:           mux,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext:       wsapi.TagConn,
	}

	// Remote access: relayed clients are handed to the same TLS server, so
	// they get the same certificate, auth, roles and audit as LAN clients.
	hkey, err := hostkey.LoadOrCreate(filepath.Join(cfgDir, "host-sign.key"))
	if err != nil {
		log.Fatalf("host signing key: %v", err)
	}
	var tun *tunnel.Tunnel
	var rid tunnel.Identity
	if st.RelayEnabled || st.AnchorURL != "" {
		if rid, err = tunnel.LoadOrCreateIdentity(filepath.Join(cfgDir, "relay.json")); err != nil {
			log.Fatalf("relay identity: %v", err)
		}
		if *relayHost != "" {
			st.RelayHostID = *relayHost
		}
		if h := strings.ToLower(st.RelayHostID); h != "" {
			if !config.RelayHostIDPattern.MatchString(h) {
				log.Fatalf("relay host id %q: use 3-63 lowercase letters, digits, '.' or '-'", h)
			}
			rid.HostID = h // same key, readable name
		}
	}
	if st.RelayEnabled {
		ra := relayauth.New(rid.HostID, hkey, filepath.Join(cfgDir, "relay-revocations.json"))
		srv.RelayAuth = ra
		tun = tunnel.New(st.RelayURL, rid, hkey.PublicKey())
		tun.OnConnected = ra.Resend
		ra.SetSender(tun)
		go tun.Run(ctx)
		go func() {
			if err := httpServer.ServeTLS(tun.Listener(), "", ""); err != nil && err != http.ErrServerClosed {
				log.Printf("relay server: %v", err)
			}
		}()
	}

	var anch *anchor.Anchorer
	if st.AnchorURL != "" {
		anch = anchor.New(func() string { return settings.Get().AnchorURL }, rid.HostID, rid.Key, hkey, auditLog,
			filepath.Join(cfgDir, "anchor-state.json"))
		srv.OnSessionEnd = anch.Kick
		go anch.Run(ctx, func() time.Duration {
			return time.Duration(max(1, settings.Get().AnchorIntervalMinutes)) * time.Minute
		})
	}

	admin := &adminapi.API{
		Auth: store, Settings: settings, Spaces: spaceStore, Driver: driver, Audit: auditLog,
		Sessions: sessions, WS: srv, ConfigDir: cfgDir,
		RecordingsDir: func() string { return recordingsDir },
		RelayAuth:     srv.RelayAuth,
		Anchor:        anch,
		Status: func() adminapi.Status {
			code, until := store.PairingCode()
			s := adminapi.Status{Host: hostname, Port: st.Port, Fingerprint: fp,
				PairingCode: code, PairingExpires: until, Version: version, ConfigDir: cfgDir, AuditDir: auditBase,
				SignPublicKey: hkey.PublicKey()}
			if tun != nil {
				ts := tun.Status()
				s.Relay = &ts
			}
			return s
		},
		RestartNeeded: func(o, n config.Settings) bool {
			return o.Port != n.Port || o.Bind != n.Bind || o.AuditDir != n.AuditDir ||
				o.RelayEnabled != n.RelayEnabled || o.RelayURL != n.RelayURL ||
				(o.AnchorURL == "") != (n.AnchorURL == "")
		},
	}
	go func() {
		if err := admin.Serve(ctx, *adminSock); err != nil {
			log.Printf("admin API: %v", err)
		}
	}()

	code, codeUntil := store.PairingCode()
	w := welcome{host: hostname, port: st.Port, fp: fp, code: code, codeUntil: codeUntil,
		relay: tun != nil, relayHost: rid.HostID, anchoring: anch != nil, adminSock: *adminSock,
		dataDir: auditBase}
	if sandboxID != "" {
		sp, _ := spaceStore.Get(sandboxID)
		w.sandboxID, w.folder, w.mountName = sandboxID, sp.Mounts[0].Host, sp.Mounts[0].Name
		w.writable, w.network = sb.writable, sp.Limits.Mode()
		go func() { // warm up the container so the first login is fast
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			if err := driver.Ensure(ctx, sp); err != nil {
				log.Printf("sandbox %q could not be started yet: %v", sandboxID, err)
			}
		}()
	}
	if sb.guest != "" {
		w.guest, w.password = sb.guest, guestPassword
		if inv, err := admin.Invite(sb.guest); err == nil {
			w.invite, _ = inv["url"].(string)
			w.copied = copyToClipboard(w.invite)
		}
	}
	w.print(os.Stderr)
	if *emitStatus {
		emit(hostname, st.Port, fp, code, *adminSock)
	}

	go func() {
		if err := httpServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	if *exitWithParent {
		go func(ppid int) {
			for range time.Tick(2 * time.Second) {
				if os.Getppid() != ppid { // reparented: the app died
					log.Println("parent process exited")
					stop <- syscall.SIGTERM
					return
				}
			}
		}(os.Getppid())
	}
	<-stop
	log.Println("shutting down")
	for _, s := range sessions.All() {
		s.Kill("agent shutting down")
	}
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	_ = httpServer.Shutdown(sctx)
	auditLog.Must(audit.Event{Type: "agent_stop", Role: "system", Actor: "agent"})
}

// pruneLoop deletes audit files older than the retention period, daily.
func pruneLoop(ctx context.Context, l *audit.Log, settings *config.Store) {
	for {
		if n, err := audit.Prune(l.Dir(), settings.Get().RetentionDays); err == nil && n > 0 {
			l.Must(audit.Event{Type: "audit_prune", Role: "system", Actor: "agent",
				Data: map[string]int{"filesRemoved": n, "retentionDays": settings.Get().RetentionDays}})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func auditCmd(args []string) int {
	fs := flag.NewFlagSet("audit verify", flag.ExitOnError)
	remote := fs.Bool("remote", false, "also check the anchored chain heads at the anchor API")
	if len(args) == 0 || args[0] != "verify" {
		fmt.Fprintln(os.Stderr, "usage: termctl-agent audit verify [--remote] [DIR]")
		return 2
	}
	_ = fs.Parse(args[1:])
	cfgDir := configDir()
	s, err := config.Open(filepath.Join(cfgDir, "settings.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir := filepath.Join(cfgDir, "audit")
	if s.Get().AuditDir != "" {
		dir = filepath.Join(s.Get().AuditDir, "audit")
	}
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	res, err := audit.Verify(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		return 1
	}
	out := map[string]any{"local": res}
	ok := res.OK
	if *remote {
		url := s.Get().AnchorURL
		rid, err1 := tunnel.LoadOrCreateIdentity(filepath.Join(cfgDir, "relay.json"))
		hkey, err2 := hostkey.LoadOrCreate(filepath.Join(cfgDir, "host-sign.key"))
		if url == "" || err1 != nil || err2 != nil {
			fmt.Fprintln(os.Stderr, "verify --remote: anchoring is not configured (anchorURL, relay.json, host-sign.key)")
			return 1
		}
		a := anchor.New(func() string { return url }, rid.HostID, rid.Key, hkey, nil, "")
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rr, err := a.VerifyRemote(ctx, dir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "verify --remote:", err)
			return 1
		}
		out["remote"] = rr
		ok = ok && rr.OK
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	if !ok {
		return 1
	}
	return 0
}

// emit prints a single JSON status line on stdout so a parent process (the
// menu-bar app) can display the pairing code and fingerprint in a GUI instead
// of scraping the human banner. It is prefixed so it is trivially greppable and
// distinguishable from log output.
func emit(host string, port int, fp, code, sock string) {
	b, _ := json.Marshal(struct {
		Type        string `json:"type"`
		Host        string `json:"host"`
		Port        int    `json:"port"`
		Fingerprint string `json:"fingerprint"`
		PairingCode string `json:"pairingCode"`
		AdminSocket string `json:"adminSocket"`
	}{"status", host, port, fp, code, sock})
	fmt.Printf("TERMCTL_STATUS %s\n", b)
}

func configDir() string {
	if d := os.Getenv("TERMCTL_CONFIG_DIR"); d != "" {
		return d
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "termctl-agent")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".termctl-agent")
}
