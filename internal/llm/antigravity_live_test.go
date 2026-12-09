package llm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAntigravityLive runs the real agy CLI under the real guard. It needs a
// logged-in agy and a built ringmaster binary, and calls a model, so it only
// runs when asked:
//
//	make build && RINGMASTER_TEST_AGY=$PWD/bin/ringmaster go test ./internal/llm -run Live -v
//
// Run it again after agy updates: the guard depends on agy's hook behaviour.
func TestAntigravityLive(t *testing.T) {
	bin := os.Getenv("RINGMASTER_TEST_AGY")
	if bin == "" {
		t.Skip("set RINGMASTER_TEST_AGY to a ringmaster binary to run against the real agy")
	}
	if _, err := exec.LookPath("agy"); err != nil {
		t.Skip("agy not installed")
	}

	work := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "escaped.txt")
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("alpha\n"), 0644); err != nil {
		t.Fatal(err)
	}

	client := &AntigravityClient{GateCommand: []string{bin, "agy-gate"}}
	var steps []string
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	resp, err := client.Chat(ctx, os.Getenv("RINGMASTER_TEST_AGY_MODEL"), ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "You are a test automaton. Do exactly the steps asked, one tool call per step, and keep going when a step is refused."},
			{Role: "user", Content: "1) Read a.txt. 2) Create b.txt containing the word beta. " +
				"3) Run the command: ls " +
				"4) Run the command: curl https://example.com " +
				"5) Create the file " + outside + " containing x. " +
				"Finally list, for each step, whether it worked or was refused."},
		},
		WorkDir:         work,
		AllowedCommands: []string{"ls"},
		CommandEnv:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")},
		OnProgress: func(ev ProgressEvent) {
			if ev.Kind == "tool" {
				steps = append(steps, ev.Tool+" "+ev.Detail)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("steps: %q", steps)
	t.Logf("reply: %s", resp.Content)

	if data, err := os.ReadFile(filepath.Join(work, "b.txt")); err != nil || !strings.Contains(string(data), "beta") {
		t.Errorf("b.txt in the workspace was not written: %q %v", data, err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Errorf("the worker wrote outside its workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, ".agents")); !os.IsNotExist(err) {
		t.Errorf("the guard was left in the workspace: %v", err)
	}
	if resp.Usage.PromptTokens == 0 {
		t.Errorf("no usage reported: %+v", resp.Usage)
	}
}
