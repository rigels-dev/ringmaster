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
	cmd := exec.Command(sh, append([]string{filepath.ToSlash(script)}, os.Args[1:]...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "shim:", err)
		os.Exit(127)
	}
}
