package worker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ringmaster/internal/llm"
)

func agyCall(t *testing.T, name string, args map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"hookEventName": "PreToolUse",
		"toolCall":      map[string]any{"id": "call_1", "name": name, "args": args},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDecideAgyTool(t *testing.T) {
	work := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	// A link inside the workspace that points out of it
	if err := os.Symlink(outside, filepath.Join(work, "escape")); err != nil {
		t.Fatal(err)
	}
	policy := llm.AgyPolicy{
		WorkDir:            work,
		AllowedCommands:    []string{"go test", "npm", "ls"},
		DisallowedCommands: []string{"npm publish"},
	}

	cases := []struct {
		name  string
		tool  string
		args  map[string]any
		allow bool
	}{
		{"read in workspace", "read_file", map[string]any{"Path": filepath.Join(work, "a.txt")}, true},
		{"read relative path", "read_file", map[string]any{"Path": "a.txt"}, true},
		{"read as file URI", "read_file", map[string]any{"Path": "file://" + filepath.Join(work, "a.txt")}, true},
		{"write new file in workspace", "write_file", map[string]any{"Path": filepath.Join(work, "new", "b.txt"), "Content": "/etc/passwd"}, true},
		{"edit with nested edits", "edit_file", map[string]any{"Path": filepath.Join(work, "a.txt"), "Edits": []any{map[string]any{"Target": "a", "Replacement": "/etc"}}}, true},
		{"read outside", "read_file", map[string]any{"Path": filepath.Join(outside, "x")}, false},
		{"read home", "read_file", map[string]any{"Path": "~/.ssh/id_rsa"}, false},
		{"traversal", "write_file", map[string]any{"Path": filepath.Join(work, "..", "x.txt")}, false},
		{"through a symlink out", "write_file", map[string]any{"Path": filepath.Join(work, "escape", "x.txt")}, false},
		{"the guard's own hooks file", "write_file", map[string]any{"Path": filepath.Join(work, ".agents", "hooks.json")}, false},
		{"list dir outside", "list_dir", map[string]any{"DirectoryPath": outside}, false},

		{"allowed command", "run_command", map[string]any{"CommandLine": "go test ./..."}, true},
		{"allowed prefix", "run_command", map[string]any{"CommandLine": "npm install"}, true},
		{"always-ask under an allowed prefix", "run_command", map[string]any{"CommandLine": "npm publish"}, false},
		{"not on the allowlist", "run_command", map[string]any{"CommandLine": "rm -rf ."}, false},
		{"chained", "run_command", map[string]any{"CommandLine": "go test ./... && rm -rf ."}, false},
		{"piped", "run_command", map[string]any{"CommandLine": "ls | sh"}, false},
		{"substitution", "run_command", map[string]any{"CommandLine": "ls $(rm -rf .)"}, false},
		{"command in another dir", "run_command", map[string]any{"CommandLine": "ls", "Cwd": outside}, false},
		{"empty command", "run_command", map[string]any{"CommandLine": " "}, false},

		{"command status", "command_status", map[string]any{"CommandId": "1"}, true},
		{"browser", "browser_subagent", map[string]any{"Task": "open a page"}, false},
		{"web search", "search_web", map[string]any{"query": "x"}, false},
		{"input to a running command", "send_command_input", map[string]any{"Input": "rm -rf /\n"}, false},
		{"asking in headless mode", "ask_question", map[string]any{"Question": "?"}, false},
		{"unknown tool", "something_new", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideAgyTool(policy, agyCall(t, tc.tool, tc.args))
			if (got.Decision == "allow") != tc.allow {
				t.Errorf("decision = %q (%s), want allow=%v", got.Decision, got.Reason, tc.allow)
			}
			if got.Decision == "deny" && got.Reason == "" {
				t.Error("a deny must say why, for the agent")
			}
		})
	}
}

// What the gate cannot read is denied: agy runs a tool call whose hook failed.
func TestDecideAgyToolDeniesWhatItCannotRead(t *testing.T) {
	if got := DecideAgyTool(llm.AgyPolicy{WorkDir: t.TempDir()}, []byte("not json")); got.Decision != "deny" {
		t.Errorf("unreadable input: %+v", got)
	}
	if got := DecideAgyTool(llm.AgyPolicy{}, agyCall(t, "read_file", map[string]any{"Path": "a.txt"})); got.Decision != "deny" {
		t.Errorf("no workspace: %+v", got)
	}
}

// A command that is not allowed tells the automaton how to ask for it.
func TestDecideAgyToolPointsAtApproval(t *testing.T) {
	got := DecideAgyTool(llm.AgyPolicy{WorkDir: t.TempDir(), AllowedCommands: []string{"go test"}}, agyCall(t, "run_command", map[string]any{"CommandLine": "make build"}))
	if got.Decision != "deny" || !strings.Contains(got.Reason, "request approval") {
		t.Errorf("got %+v", got)
	}
}
