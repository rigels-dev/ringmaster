// Package testutil holds helpers that keep tests portable across Linux,
// macOS and Windows.
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Symlink creates newname pointing at oldname. Windows allows symlinks only
// to administrators or in Developer Mode, so there a failure skips the test
// instead of failing it.
func Symlink(t testing.TB, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks are not available:", err)
		}
		t.Fatal(err)
	}
}

// UnixPermissions reports whether file permission bits mean what they do on
// Unix. Windows keeps only a read-only flag, so mode checks are skipped there.
func UnixPermissions() bool {
	return runtime.GOOS != "windows"
}

// FileURL is the file:// URL of a local path: file:///tmp/x on Unix, and
// file:///C:/x on Windows, where "file://" + path would read C: as a host.
func FileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
