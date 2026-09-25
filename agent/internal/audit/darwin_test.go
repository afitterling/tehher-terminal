package audit

import (
	"path/filepath"
	"runtime"
)

func isDarwin() bool { return runtime.GOOS == "darwin" }

// tdir is t.TempDir whose audit files get their append-only flag cleared
// before the directory is removed.
func tdir(t interface {
	TempDir() string
	Cleanup(func())
}) string {
	dir := t.TempDir()
	t.Cleanup(func() {
		fs, _ := listFiles(dir)
		for _, f := range fs {
			clearAppendOnly(filepath.Join(dir, f))
		}
	})
	return dir
}
