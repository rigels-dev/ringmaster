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
	"strings"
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
	return writeShimmed(t, dir, name, script)
}

// writeShimmed writes the script as <name>.sh beside a copy of the shim,
// <name>.exe on Windows and <name> elsewhere, and returns the shim's path.
func writeShimmed(t testing.TB, dir, name, script string) string {
	t.Helper()
	shim := buildShim(t)
	if err := os.WriteFile(filepath.Join(dir, name+".sh"), []byte(withArgsPrologue(script)), 0644); err != nil {
		t.Fatal(err)
	}
	exe := name
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	path := filepath.Join(dir, exe)
	data, err := os.ReadFile(shim)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// argsPrologue rebuilds "$@" from the files the shim wrote, one per
// argument. $(...) drops trailing newlines, so each value is read with an x
// after it, which is then cut off.
const argsPrologue = `if [ -n "$FAKECLI_ARGS" ]; then
set --
fakecli_i=0
while [ -e "$FAKECLI_ARGS/$fakecli_i" ]; do
fakecli_v=$(cat "$FAKECLI_ARGS/$fakecli_i"; printf x)
set -- "$@" "${fakecli_v%x}"
fakecli_i=$((fakecli_i + 1))
done
unset fakecli_i fakecli_v
fi
`

// withArgsPrologue puts argsPrologue after the script's #! line.
func withArgsPrologue(script string) string {
	if strings.HasPrefix(script, "#!") {
		if i := strings.IndexByte(script, '\n'); i >= 0 {
			return script[:i+1] + argsPrologue + script[i+1:]
		}
	}
	return argsPrologue + script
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
