package spaces

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sp33c/termctl-agent/internal/config"
)

func testSettings(t *testing.T) config.Settings {
	st := config.Defaults()
	st.SandboxRoot = filepath.Join(t.TempDir(), "spaces")
	st.SharedPaths = []string{"/Users", "/private", "/var/folders", os.TempDir()}
	return st
}

func TestCreateArgsSecurityFlags(t *testing.T) {
	st := testSettings(t)
	sp := Space{ID: "lab", Name: "Lab", Mounts: []Mount{{Host: "/Users/x/proj", Name: "proj", ReadOnly: true}, {Host: "/Users/x/out", Name: "out"}}}
	args := CreateArgs(sp, st)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--cap-drop=ALL", "--security-opt no-new-privileges", "--read-only", "--user space",
		"--network none", "--pids-limit 256", "--memory 1024m", "--cpus 1",
		"-v " + st.SandboxRoot + "/lab/home:/home/space:rw",
		"-v /Users/x/proj:/mnt/proj:ro", "-v /Users/x/out:/mnt/out:rw",
		"--label termctl.space=lab", "--name termctl-space-lab",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in: %s", want, joined)
		}
	}
	if args[len(args)-1] != st.SpaceImage {
		t.Errorf("image must be last arg, got %s", args[len(args)-1])
	}
	if strings.Contains(joined, "--privileged") || strings.Contains(joined, "--cap-add") {
		t.Error("space containers must never be privileged")
	}
	// Network opt-in and per-space limits.
	sp.Limits = &config.Limits{Network: true, MemoryMB: 256}
	joined = strings.Join(CreateArgs(sp, st), " ")
	if strings.Contains(joined, "--network none") || !strings.Contains(joined, "--memory 256m") || strings.Contains(joined, "--pids-limit") {
		t.Errorf("per-space limits not applied: %s", joined)
	}
}

func TestExecArgv(t *testing.T) {
	st := testSettings(t)
	st.PodmanPath = "/opt/homebrew/bin/podman"
	argv := ExecArgv(st, "lab", "s7")
	want := []string{"/opt/homebrew/bin/podman", "--connection", "podman-machine-default-root", "exec", "-it", "--user", "space"}
	if !slices.Equal(argv[:len(want)], want) {
		t.Fatalf("argv prefix = %v", argv)
	}
	j := strings.Join(argv, " ")
	if !strings.Contains(j, "TERMCTL_SESSION=s7") || !strings.HasSuffix(j, "termctl-space-lab /bin/bash -l") {
		t.Fatalf("argv = %s", j)
	}
}

func TestValidateMounts(t *testing.T) {
	st := testSettings(t)
	home, _ := os.UserHomeDir()
	ok := t.TempDir()
	v := NewValidator(st, filepath.Join(home, "Library/Application Support/termctl-agent"), "")
	good := Space{ID: "lab", Name: "Lab", Mounts: []Mount{{Host: ok, Name: "data"}}}
	if err := v.Validate(good); err != nil {
		t.Fatalf("valid space rejected: %v", err)
	}
	bad := map[string]Space{
		"bad id":         {ID: "Lab!", Name: "x"},
		"relative":       {ID: "a", Name: "a", Mounts: []Mount{{Host: "rel/path", Name: "m"}}},
		"home":           {ID: "a", Name: "a", Mounts: []Mount{{Host: home, Name: "m"}}},
		"ssh":            {ID: "a", Name: "a", Mounts: []Mount{{Host: filepath.Join(home, ".ssh"), Name: "m"}}},
		"library":        {ID: "a", Name: "a", Mounts: []Mount{{Host: filepath.Join(home, "Library"), Name: "m"}}},
		"not shared":     {ID: "a", Name: "a", Mounts: []Mount{{Host: "/opt", Name: "m"}}},
		"dup name":       {ID: "a", Name: "a", Mounts: []Mount{{Host: ok, Name: "m"}, {Host: ok, Name: "m"}}},
		"bad mount name": {ID: "a", Name: "a", Mounts: []Mount{{Host: ok, Name: "../x"}}},
	}
	for name, sp := range bad {
		if err := v.Validate(sp); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	st := testSettings(t)
	p := filepath.Join(t.TempDir(), "spaces.json")
	s, _ := OpenStore(p)
	v := NewValidator(st, "", "")
	if _, err := s.Put(Space{ID: "lab", Name: "Lab"}, true, v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(Space{ID: "lab", Name: "Lab"}, true, v); err != ErrExists {
		t.Fatalf("duplicate create: %v", err)
	}
	s2, _ := OpenStore(p)
	if sp, ok := s2.Get("lab"); !ok || sp.Name != "Lab" || sp.Created.IsZero() {
		t.Fatalf("reload: %+v", sp)
	}
}

func TestEphemeralHomeIsTmpfs(t *testing.T) {
	st := testSettings(t)
	j := strings.Join(CreateArgs(Space{ID: "tmp", Name: "T", Ephemeral: true}, st), " ")
	if !strings.Contains(j, "--tmpfs /home/space:rw,nosuid,nodev,size=1g,mode=0700,U") || strings.Contains(j, "/home/space:rw ") && strings.Contains(j, "-v ") && strings.Contains(j, "/tmp/home") {
		t.Fatalf("ephemeral args: %s", j)
	}
	if strings.Contains(j, HomeDir(st, "tmp")) {
		t.Fatalf("ephemeral space must not bind-mount a host home: %s", j)
	}
}
