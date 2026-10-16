//go:build darwin

package wsapi

import "syscall"

func clearFlags(p string) { _ = syscall.Chflags(p, 0) }
