// Package fakecli writes stand-in command-line programs for tests, as POSIX
// shell scripts that run on every platform.
//
// On Linux and macOS the script is written with its #! line and made
// executable. Windows cannot run a #! script, so there the script is saved
// as <name>.sh beside <name>.exe, a small shim that runs it with sh from Git
// for Windows, passing arguments, stdin, stdout, stderr and the exit code
// through. Tests that need such a program are skipped when sh is missing.
package fakecli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// Write saves script as a program called name in dir and returns the path
// to run it by. The script should start with "#!/bin/sh".
func Write(t testing.TB, dir, name, script string) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh on PATH (Git for Windows: add its usr\\bin folder)")
	}
	shim := buildShim(t)
	if err := os.WriteFile(filepath.Join(dir, name+".sh"), []byte(script), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".exe")
	data, err := os.ReadFile(shim)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// Path formats a file path for use inside a script: sh reads backslashes as
// escapes, and Git for Windows' sh accepts C:/like/this.
func Path(p string) string {
	return filepath.ToSlash(p)
}

var (
	shimOnce sync.Once
	shimPath string
	shimErr  error
)

// buildShim compiles the shim once per test binary.
func buildShim(t testing.TB) string {
	t.Helper()
	shimOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ringmaster-fakecli-")
		if err != nil {
			shimErr = err
			return
		}
		shimPath = filepath.Join(dir, "shim.exe")
		out, err := exec.Command("go", "build", "-o", shimPath, "ringmaster/internal/testutil/fakecli/shim").CombinedOutput()
		if err != nil {
			shimErr = &buildError{err: err, out: string(out)}
		}
	})
	if shimErr != nil {
		t.Fatalf("building the fake CLI shim: %v", shimErr)
	}
	return shimPath
}

type buildError struct {
	err error
	out string
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.out }
