package spaces

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sp33c/termctl-agent/internal/config"
)

//go:embed image/*
var imageFS embed.FS

// Labels put on every managed container.
const (
	LabelSpace   = "termctl.space"
	LabelManaged = "termctl.managed"
	GuestUser    = "space"
	GuestHome    = "/home/space"
)

// Runner executes the podman binary. Swapped for a fake in tests.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs real processes.
type ExecRunner struct{}

// Run executes name with args and returns stdout; stderr goes into the error.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.Bytes(), &RunError{Args: args, Msg: msg, Err: err}
	}
	return stdout.Bytes(), nil
}

// RunError is a failed podman invocation.
type RunError struct {
	Args []string
	Msg  string
	Err  error
}

func (e *RunError) Error() string {
	return fmt.Sprintf("podman %s: %s", strings.Join(e.Args[:min(len(e.Args), 4)], " "), e.Msg)
}

func (e *RunError) Unwrap() error { return e.Err }

// Driver turns spaces into podman containers.
type Driver struct {
	Runner   Runner
	Settings func() config.Settings
}

// ContainerName is the podman container name for a space.
func ContainerName(id string) string { return "termctl-space-" + id }

// HomeDir is the host folder bind-mounted as the guest's home.
func HomeDir(st config.Settings, id string) string {
	return filepath.Join(st.SandboxRoot, id, "home")
}

// Podman resolves the podman binary: the configured path, then PATH, then the
// usual install locations (a GUI-launched agent has a minimal PATH).
func Podman(st config.Settings) string {
	if st.PodmanPath != "" {
		return st.PodmanPath
	}
	if p, err := exec.LookPath("podman"); err == nil {
		return p
	}
	for _, p := range []string{"/opt/homebrew/bin/podman", "/usr/local/bin/podman", "/opt/podman/bin/podman"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "podman"
}

func (d *Driver) podman(ctx context.Context, args ...string) ([]byte, error) {
	st := d.Settings()
	return d.Runner.Run(ctx, Podman(st), append(connArgs(st), args...)...)
}

// connArgs selects the podman connection; an empty connection means the
// local podman (e.g. rootless podman on a Linux host, no VM).
func connArgs(st config.Settings) []string {
	if st.PodmanConnection == "" {
		return nil
	}
	return []string{"--connection", st.PodmanConnection}
}

// Local reports whether spaces run on local podman rather than a podman
// machine VM.
func Local(st config.Settings) bool { return st.PodmanConnection == "" }

// CreateArgs builds the `podman create` arguments for a space. The container
// runs as the unprivileged guest user with every capability dropped, no way to
// gain privileges, a read-only root filesystem and resource limits.
func CreateArgs(sp Space, st config.Settings) []string {
	lim := st.DefaultLimits
	if sp.Limits != nil {
		lim = *sp.Limits
	}
	image := sp.Image
	if image == "" {
		image = st.SpaceImage
	}
	args := []string{
		"create",
		"--name", ContainerName(sp.ID),
		"--hostname", sp.ID,
		"--label", LabelSpace + "=" + sp.ID,
		"--label", LabelManaged + "=1",
		"--user", GuestUser,
		"--cap-drop=ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=512m",
		"--restart", "no",
	}
	if lim.Pids > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(lim.Pids))
	}
	if lim.MemoryMB > 0 {
		args = append(args, "--memory", strconv.Itoa(lim.MemoryMB)+"m")
	}
	if lim.CPUs > 0 {
		args = append(args, "--cpus", strconv.FormatFloat(lim.CPUs, 'f', -1, 64))
	}
	switch lim.Mode() {
	case config.NetNone:
		args = append(args, "--network", "none")
	case config.NetEgress:
		args = append(args, "--network", EgressNetwork)
	}
	if sp.Ephemeral {
		args = append(args, "--tmpfs", GuestHome+":rw,nosuid,nodev,size=1g,mode=0700,U")
	} else {
		args = append(args, "-v", HomeDir(st, sp.ID)+":"+GuestHome+":rw")
	}
	for _, m := range sp.Mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		args = append(args, "-v", m.Host+":"+m.Target()+":"+mode)
	}
	return append(args, image)
}

// ExecArgv is the full argv for an interactive guest shell in a space; the
// agent runs it on a PTY. TERMCTL_SESSION / TERMCTL_SPACE tag the shell with
// the terminal session it belongs to.
func ExecArgv(st config.Settings, spaceID, sessionID string) []string {
	argv := append([]string{Podman(st)}, connArgs(st)...)
	return append(argv,
		"exec", "-it",
		"--user", GuestUser,
		"--workdir", GuestHome,
		"--env", "TERM=xterm-256color",
		"--env", "TERMCTL_SESSION="+sessionID,
		"--env", "TERMCTL_SPACE="+spaceID,
		ContainerName(spaceID),
		"/bin/bash", "-l",
	)
}

// Status is a container's state: "absent", "created", "running", "exited", ...
func (d *Driver) Status(ctx context.Context, id string) (string, error) {
	out, err := d.podman(ctx, "container", "inspect", "--format", "{{.State.Status}}", ContainerName(id))
	if err != nil {
		if re, ok := err.(*RunError); ok && strings.Contains(strings.ToLower(re.Msg), "no such") {
			return "absent", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Ensure creates the space container if needed and starts it.
func (d *Driver) Ensure(ctx context.Context, sp Space) error {
	st := d.Settings()
	state, err := d.Status(ctx, sp.ID)
	if err != nil {
		return err
	}
	lim := st.DefaultLimits
	if sp.Limits != nil {
		lim = *sp.Limits
	}
	if lim.Mode() == config.NetEgress {
		// Re-applied on every start: the VM's firewall doesn't survive reboots.
		if err := d.EnsureEgressNetwork(ctx); err != nil {
			return fmt.Errorf("egress network: %w", err)
		}
	}
	if state == "absent" {
		if !sp.Ephemeral {
			if err := os.MkdirAll(HomeDir(st, sp.ID), 0o755); err != nil {
				return fmt.Errorf("sandbox folder: %w", err)
			}
		}
		if _, err := d.podman(ctx, CreateArgs(sp, st)...); err != nil {
			return err
		}
		state = "created"
	}
	if state != "running" {
		if _, err := d.podman(ctx, "start", ContainerName(sp.ID)); err != nil {
			return err
		}
	}
	return nil
}

// EgressNetwork is the podman network for spaces in "egress" mode.
const EgressNetwork = "termctl-egress"

// EgressSubnet is fixed so the VM firewall rules can match it.
const EgressSubnet = "10.89.77.0/24"

// egressRules drop traffic from the egress network to private, link-local,
// CGNAT and loopback ranges (the LAN, the Mac via the VM gateway, the VM
// itself), allowing only DNS to the network's own gateway. Public internet
// is forwarded as usual.
const egressRules = `table inet termctl
delete table inet termctl
table inet termctl {
	set private4 {
		type ipv4_addr; flags interval
		elements = { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4, 240.0.0.0/4 }
	}
	chain forward {
		type filter hook forward priority -10; policy accept;
		ip saddr ` + EgressSubnet + ` ip daddr @private4 drop
	}
	chain input {
		type filter hook input priority -10; policy accept;
		ip saddr ` + EgressSubnet + ` udp dport 53 accept
		ip saddr ` + EgressSubnet + ` tcp dport 53 accept
		ip saddr ` + EgressSubnet + ` drop
	}
}
`

// EgressRules returns the nftables rules used for egress spaces.
func EgressRules() string { return egressRules }

// EnsureEgressNetwork creates the egress network (IPv4 only) and installs the
// firewall rules inside the podman machine VM.
func (d *Driver) EnsureEgressNetwork(ctx context.Context) error {
	if _, err := d.podman(ctx, "network", "exists", EgressNetwork); err != nil {
		if _, err := d.podman(ctx, "network", "create", "--subnet", EgressSubnet,
			"--label", LabelManaged+"=1", EgressNetwork); err != nil {
			return err
		}
	}
	return d.applyVMFirewall(ctx, egressRules)
}

// applyVMFirewall loads nftables rules in the podman machine VM.
func (d *Driver) applyVMFirewall(ctx context.Context, rules string) error {
	st := d.Settings()
	if Local(st) {
		// Rootless podman on the host itself: the agent can't (and shouldn't)
		// change the host firewall.
		return fmt.Errorf("egress mode needs a podman machine; on local podman use none or full, or install the rules from `termctl-agent egress-rules` as root")
	}
	args := []string{"machine", "ssh"}
	if st.PodmanMachine != "" {
		args = append(args, st.PodmanMachine)
	}
	args = append(args, "sudo nft -f - <<'TERMCTL_EOF'\n"+rules+"TERMCTL_EOF")
	_, err := d.Runner.Run(ctx, Podman(st), args...)
	return err
}

// Stop stops a space container (sessions inside it end).
func (d *Driver) Stop(ctx context.Context, id string) error {
	_, err := d.podman(ctx, "stop", "--time", "5", ContainerName(id))
	return err
}

// Remove deletes a space container; the home folder on the host is kept.
// Call after changing mounts or limits so the next Ensure recreates it.
func (d *Driver) Remove(ctx context.Context, id string) error {
	_, err := d.podman(ctx, "rm", "--force", "--ignore", ContainerName(id))
	return err
}

// Health describes the podman setup as seen by the agent.
type Health struct {
	PodmanPath     string `json:"podmanPath"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	Connection     string `json:"connection"`
	ConnectionOK   bool   `json:"connectionOK"`
	MachineRunning bool   `json:"machineRunning"`
	Rootful        bool   `json:"rootful"`
	SpaceImage     bool   `json:"spaceImage"`
	SentinelImage  bool   `json:"sentinelImage"` // reserved; always false
	Error          string `json:"error,omitempty"`
}

// Health probes podman, the machine connection and the images.
func (d *Driver) Health(ctx context.Context) Health {
	st := d.Settings()
	h := Health{PodmanPath: Podman(st), Connection: st.PodmanConnection}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := d.Runner.Run(ctx, h.PodmanPath, "--version"); err == nil {
		h.Installed = true
		h.Version = strings.TrimSpace(strings.TrimPrefix(string(out), "podman version "))
	} else {
		h.Error = "podman not found: install it with `brew install podman`"
		return h
	}
	if out, err := d.Runner.Run(ctx, h.PodmanPath, "machine", "list", "--format", "json"); err == nil {
		var ms []struct {
			Running bool
		}
		if json.Unmarshal(out, &ms) == nil {
			for _, m := range ms {
				h.MachineRunning = h.MachineRunning || m.Running
			}
		}
	}
	out, err := d.podman(ctx, "info", "--format", "{{.Host.Security.Rootless}}")
	if err != nil {
		h.Error = err.Error()
		return h
	}
	h.ConnectionOK = true
	h.Rootful = strings.TrimSpace(string(out)) == "false"
	_, err = d.podman(ctx, "image", "exists", st.SpaceImage)
	h.SpaceImage = err == nil
	return h
}

// StartMachine starts the default podman machine.
func (d *Driver) StartMachine(ctx context.Context) error {
	_, err := d.Runner.Run(ctx, Podman(d.Settings()), "machine", "start")
	if re, ok := err.(*RunError); ok && strings.Contains(re.Msg, "already running") {
		return nil
	}
	return err
}

// BuildImage builds the space image from the embedded Containerfile.
func (d *Driver) BuildImage(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "termctl-space-image-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	sub, _ := fs.Sub(imageFS, "image")
	if err := os.CopyFS(dir, sub); err != nil {
		return "", err
	}
	out, err := d.podman(ctx, "build", "--tag", d.Settings().SpaceImage, "--file", filepath.Join(dir, "Containerfile"), dir)
	return string(out), err
}
