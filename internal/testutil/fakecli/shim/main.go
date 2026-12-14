// Command shim runs the shell script beside it: shim.exe runs shim.sh with
// sh, passing its arguments, stdin, stdout, stderr and exit code through.
// fakecli uses it on Windows, which cannot run a #! script directly.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "shim:", err)
		os.Exit(127)
	}
	script := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".sh"
	sh, err := exec.LookPath("sh")
	if err != nil {
		fmt.Fprintln(os.Stderr, "shim: sh not found on PATH")
		os.Exit(127)
	}
	// Git for Windows' sh expands braces and globs in its own command line
	// and rewrites anything that looks like a path, which would change JSON
	// and patterns passed as arguments. So the arguments go in files, one per
	// argument, and the script rebuilds "$@" from them (see fakecli.Write).
	argsDir, err := os.MkdirTemp("", "fakecli-args-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "shim:", err)
		os.Exit(127)
	}
	defer os.RemoveAll(argsDir)
	for i, arg := range os.Args[1:] {
		if err := os.WriteFile(filepath.Join(argsDir, strconv.Itoa(i)), []byte(arg), 0600); err != nil {
			fmt.Fprintln(os.Stderr, "shim:", err)
			os.Exit(127)
		}
	}
	cmd := exec.Command(sh, filepath.ToSlash(script))
	cmd.Env = append(os.Environ(), "FAKECLI_ARGS="+filepath.ToSlash(argsDir))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	os.RemoveAll(argsDir) // os.Exit skips the deferred call
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "shim:", err)
		os.Exit(127)
	}
}
