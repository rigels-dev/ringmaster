package fakecli

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// The shim, which Windows uses, must hand every argument to the script
// exactly: JSON, globs, empty strings and trailing newlines included.
func TestShimPassesArgumentsExactly(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	dir := t.TempDir()
	prog := writeShimmed(t, dir, "echoargs", "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]' \"$a\"; done\nexit 3\n")
	args := []string{`{"allow":["a","b"]}`, "Read(./**),Bash(npm:*)", "", "two\nlines\n", `C:\path with space`, "$HOME"}
	out, err := exec.Command(prog, args...).Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("exit = %v, want code 3", err)
	}
	var want strings.Builder
	for _, a := range args {
		want.WriteString("[" + a + "]")
	}
	if string(out) != want.String() {
		t.Errorf("script saw %q\nwant %q", out, want.String())
	}
}
