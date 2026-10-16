package setup

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// Main runs `termctl setup [flags] [set key=value ...]`.
func Main(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socket := fs.String("socket", DefaultSocket(), "agent admin socket")
	show := fs.Bool("show", false, "print the current settings and exit")
	fs.Usage = func() {
		fmt.Fprint(stderr, `termctl setup — configure the termctl-agent on this machine

Usage:
  termctl setup                     interactive setup wizard
  termctl setup --show              print current settings (key = value)
  termctl setup set key=value ...   change settings and save (dotted keys,
                                    lists comma-separated), e.g.
                                    termctl setup set port=7690 defaultLimits.memoryMB=2048

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c := NewClient(*socket)
	ctx := context.Background()
	rest := fs.Args()

	switch {
	case *show:
		return showSettings(ctx, c, stdout, stderr)
	case len(rest) > 0 && rest[0] == "set":
		return setSettings(ctx, c, rest[1:], stdout, stderr)
	case len(rest) > 0:
		fmt.Fprintf(stderr, "termctl setup: unknown argument %q\n", rest[0])
		fs.Usage()
		return 2
	}
	if err := RunWizard(c); err != nil {
		fmt.Fprintln(stderr, "termctl setup:", err)
		return 1
	}
	return 0
}

func showSettings(ctx context.Context, c *Client, stdout, stderr io.Writer) int {
	s, err := c.Settings(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "termctl setup:", err)
		return 1
	}
	for _, l := range Flatten(s) {
		fmt.Fprintln(stdout, l)
	}
	if st, err := c.Status(ctx); err == nil && st.Relay != nil && st.Relay.Enabled {
		state := "offline"
		if st.Relay.Connected {
			state = "online"
		}
		fmt.Fprintf(stdout, "# relay %s, host id %s\n", state, st.Relay.HostID)
	}
	return 0
}

func setSettings(ctx context.Context, c *Client, pairs []string, stdout, stderr io.Writer) int {
	if len(pairs) == 0 {
		fmt.Fprintln(stderr, "termctl setup set: give at least one key=value")
		return 2
	}
	s, err := c.Settings(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "termctl setup:", err)
		return 1
	}
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			fmt.Fprintf(stderr, "termctl setup set: %q is not key=value\n", p)
			return 2
		}
		if err := Set(s, k, v); err != nil {
			fmt.Fprintln(stderr, "termctl setup set:", err)
			return 2
		}
	}
	v, supported, err := c.Validate(ctx, s)
	if err != nil {
		fmt.Fprintln(stderr, "termctl setup: validate:", err)
		return 1
	}
	if supported && !v.OK {
		for _, e := range v.Errors {
			fmt.Fprintf(stderr, "  %s: %s\n", e.Field, e.Message)
		}
		fmt.Fprintln(stderr, "termctl setup: not saved")
		return 1
	}
	restart, err := c.PutSettings(ctx, s)
	if err != nil {
		fmt.Fprintln(stderr, "termctl setup: save:", err)
		return 1
	}
	fmt.Fprintln(stdout, "saved")
	if restart {
		fmt.Fprintln(stdout, "restart the agent to apply these changes")
	}
	return 0
}

// Exit is a convenience for main.
func Exit(args []string) { os.Exit(Main(args, os.Stdout, os.Stderr)) }
