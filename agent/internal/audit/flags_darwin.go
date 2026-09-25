package audit

import "syscall"

// setAppendOnly sets the user append-only flag (uappnd) so the file can be
// extended but not rewritten or truncated without first clearing the flag.
func setAppendOnly(path string) { _ = syscall.Chflags(path, 0x4 /* UF_APPEND */) }

func clearAppendOnly(path string) { _ = syscall.Chflags(path, 0) }
