package llm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ringmaster/internal/testutil/fakecli"
)

// fakeAgy writes a stand-in agy that records its arguments, stdin, working
// directory and the hooks file it finds, then prints output.
func fakeAgy(t *testing.T, output string) (path, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	rec := fakecli.Path(record)
	// pwd -W gives Git for Windows' sh the C:/ form of the directory; elsewhere it fails and plain pwd runs
	script := `#!/bin/sh
if [ "$1" = "conversations" ]; then echo "$*" >> ` + rec + `.cleaned; exit 0; fi
for a in "$@"; do printf '%s\n' "$a"; done > ` + rec + `.args
cat > ` + rec + `.stdin
{ pwd -W 2>/dev/null || pwd; } > ` + rec + `.pwd
cat .agents/hooks.json > ` + rec + `.hooks 2>/dev/null
cat << 'EOF'
` + output + `
EOF
`
	return fakecli.Write(t, dir, "agy", script), record
}

// sameDir reports whether a and b name the same directory, however each is
// spelled (a symlinked /tmp on macOS, C:/ and short names on Windows).
func sameDir(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

func readRecord(t *testing.T, record, suffix string) string {
	t.Helper()
	data, err := os.ReadFile(record + suffix)
	if err != nil {
		t.Fatalf("fake agy did not record %s: %v", suffix, err)
	}
	return string(data)
}

func argValue(args, flag string) string {
	lines := strings.Split(strings.TrimSpace(args), "\n")
	for i, a := range lines {
		if a == flag && i+1 < len(lines) {
			return lines[i+1]
		}
	}
	return ""
}

const agyWorkerStream = `{"event":"init","conversation_id":"c1","init":{"cwd":"/w","tools":["read_file"]}}
{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Reading "}}
{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"the file."}}
{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"go test ./..."}}}}
{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"go test ./..."},"output":"ok"}}}
{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"Done.","usage":{"input_tokens":100,"output_tokens":20,"thinking_tokens":5,"cache_read_tokens":900,"total_tokens":120}}}`

func TestAntigravityWorkerRun(t *testing.T) {
	agy, record := fakeAgy(t, agyWorkerStream)
	work := t.TempDir()
	client := &AntigravityClient{CLIPath: agy, GateCommand: []string{"/opt/ring master", "agy-gate"}}

	var events []ProgressEvent
	resp, err := client.Chat(context.Background(), "Gemini 4 Neon (High)", ChatRequest{
		Messages:           []Message{{Role: "system", Content: "You are an automaton."}, {Role: "user", Content: "Begin task T01."}},
		WorkDir:            work,
		AllowedCommands:    []string{"go test", "npm"},
		DisallowedCommands: []string{"npm publish"},
		CommandEnv:         []string{"PATH=" + os.Getenv("PATH")},
		OnProgress:         func(ev ProgressEvent) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "Done." {
		t.Errorf("content = %q", resp.Content)
	}
	if resp.Usage.PromptTokens != 1000 || resp.Usage.CachedTokens != 900 || resp.Usage.CompletionTokens != 20 {
		t.Errorf("usage = %+v", resp.Usage)
	}

	// Progress: the finished text step and the tool call once, as Bash
	if len(events) != 2 || events[0].Kind != "text" || events[0].Detail != "Reading the file." ||
		events[1].Tool != "Bash" || events[1].Detail != "go test ./..." {
		t.Errorf("events = %+v", events)
	}

	args := readRecord(t, record, ".args")
	if argValue(args, "--output-format") != "stream-json" || argValue(args, "--model") != "Gemini 4 Neon (High)" || argValue(args, "--mode") != "accept-edits" {
		t.Errorf("args = %q", args)
	}
	var settings struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(argValue(args, "--settings")), &settings); err != nil {
		t.Fatalf("--settings: %v", err)
	}
	if strings.Join(settings.Permissions.Allow, ",") != "command(go test),command(npm)" || strings.Join(settings.Permissions.Deny, ",") != "command(npm publish)" {
		t.Errorf("permissions = %+v", settings.Permissions)
	}
	if strings.Contains(args, "Begin task") {
		t.Error("the prompt must go over stdin, not as an argument")
	}

	stdin := readRecord(t, record, ".stdin")
	if !strings.Contains(stdin, "You are an automaton.") || !strings.Contains(stdin, "Begin task T01.") || !strings.Contains(stdin, "go test, npm") {
		t.Errorf("stdin = %q", stdin)
	}

	if got := strings.TrimSpace(readRecord(t, record, ".pwd")); !sameDir(got, work) {
		t.Errorf("ran in %s, want the workspace %s", got, work)
	}

	// The guard was in place during the run, and calls the gate with the policy
	var hooks map[string]struct {
		PreToolUse []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
	}
	if err := json.Unmarshal([]byte(readRecord(t, record, ".hooks")), &hooks); err != nil {
		t.Fatalf("hooks.json during the run: %v", err)
	}
	gate := hooks[AgyHookName].PreToolUse
	if len(gate) != 1 || gate[0].Matcher != "*" || !strings.HasPrefix(gate[0].Hooks[0].Command, shellQuote("/opt/ring master")+" "+shellQuote("agy-gate")+" ") {
		t.Errorf("gate hook = %+v", gate)
	}

	// ...and gone afterwards, with its policy file
	if _, err := os.Stat(filepath.Join(work, ".agents")); !os.IsNotExist(err) {
		t.Errorf(".agents left in the workspace: %v", err)
	}
	policyPath := strings.Trim(strings.Fields(gate[0].Hooks[0].Command)[3], `'"`)
	if _, err := os.Stat(policyPath); !os.IsNotExist(err) {
		t.Errorf("policy file left behind: %v", err)
	}

	// agy's saved conversation is deleted
	if cleaned := readRecord(t, record, ".cleaned"); !strings.Contains(cleaned, "clean --yes c1") {
		t.Errorf("cleaned = %q", cleaned)
	}
}

// A project's own hooks stay in effect beside the guard and are restored
// byte for byte afterwards.
func TestAntigravityKeepsProjectHooks(t *testing.T) {
	agy, record := fakeAgy(t, agyWorkerStream)
	work := t.TempDir()
	own := []byte("{\n  \"lint\": {\"PostToolUse\": []}\n}\n")
	if err := os.MkdirAll(filepath.Join(work, ".agents"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".agents", "hooks.json"), own, 0644); err != nil {
		t.Fatal(err)
	}
	client := &AntigravityClient{CLIPath: agy, GateCommand: []string{"ringmaster", "agy-gate"}}
	if _, err := client.Chat(context.Background(), "", ChatRequest{Messages: []Message{{Role: "user", Content: "go"}}, WorkDir: work}); err != nil {
		t.Fatal(err)
	}
	during := readRecord(t, record, ".hooks")
	if !strings.Contains(during, `"lint"`) || !strings.Contains(during, AgyHookName) {
		t.Errorf("hooks during the run = %s", during)
	}
	after, _ := os.ReadFile(filepath.Join(work, ".agents", "hooks.json"))
	if string(after) != string(own) {
		t.Errorf("hooks.json after = %q, want the original", after)
	}
}

// A plain chat (the master planner) runs in a scratch directory under a guard
// that allows no commands, not in the caller's directory.
func TestAntigravityChatRunsAway(t *testing.T) {
	agy, record := fakeAgy(t, `{"conversation_id":"c2","status":"SUCCESS","response":"PONG","usage":{"input_tokens":3,"output_tokens":1}}`)
	client := &AntigravityClient{CLIPath: agy, GateCommand: []string{"ringmaster", "agy-gate"}}
	resp, err := client.Chat(context.Background(), "", ChatRequest{Messages: []Message{{Role: "user", Content: "ping"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "PONG" {
		t.Errorf("content = %q", resp.Content)
	}
	args := readRecord(t, record, ".args")
	if argValue(args, "--output-format") != "json" || !strings.Contains(argValue(args, "--settings"), `"allow":[]`) {
		t.Errorf("args = %q", args)
	}
	if !strings.Contains(readRecord(t, record, ".hooks"), AgyHookName) {
		t.Error("a plain chat must run under the guard too")
	}
	pwd := strings.TrimSpace(readRecord(t, record, ".pwd"))
	cwd, _ := os.Getwd()
	if pwd == cwd || !strings.Contains(pwd, "ringmaster-agy-chat-") {
		t.Errorf("ran in %s", pwd)
	}
	if _, err := os.Stat(pwd); !os.IsNotExist(err) {
		t.Errorf("scratch directory left behind: %v", err)
	}
}

func TestAntigravityReportsFailures(t *testing.T) {
	cases := map[string]string{
		"error status":   `{"conversation_id":"c3","status":"ERROR","response":"","error":"quota exceeded","usage":{}}`,
		"denied actions": `{"conversation_id":"c4","status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}],"usage":{}}`,
		"no result":      `not json at all`,
	}
	for name, output := range cases {
		t.Run(name, func(t *testing.T) {
			agy, _ := fakeAgy(t, output)
			client := &AntigravityClient{CLIPath: agy, GateCommand: []string{"ringmaster", "agy-gate"}}
			_, err := client.Chat(context.Background(), "", ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}})
			if err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParseAgyModels(t *testing.T) {
	out := []byte(`error: invalid model selection (--model "x" --effort ""): model x is not recognized
Available models:
  Gemini 4 Neon (High)
  Claude Sonnet 5.5 (Medium)

Something else
`)
	models := parseAgyModels(out)
	if len(models) != 2 || models[0].ID != "Gemini 4 Neon (High)" || models[1].ID != "Claude Sonnet 5.5 (Medium)" {
		t.Errorf("models = %+v", models)
	}
	if got := parseAgyModels([]byte("no list here")); len(got) != 0 {
		t.Errorf("models = %+v", got)
	}
}

func TestNewProviderAntigravity(t *testing.T) {
	for _, typ := range []string{"antigravity", "agy"} {
		if _, ok := NewProvider(typ, "", "").(*AntigravityClient); !ok {
			t.Errorf("%s is not the Antigravity client", typ)
		}
	}
}

func TestShellQuoteFor(t *testing.T) {
	if got := shellQuoteFor("linux", "/opt/it's/ringmaster"); got != `'/opt/it'\''s/ringmaster'` {
		t.Errorf("linux: %s", got)
	}
	if got := shellQuoteFor("windows", `C:\Program Files\ringmaster\bin\ringmaster.exe`); got != `"C:\Program Files\ringmaster\bin\ringmaster.exe"` {
		t.Errorf("windows: %s", got)
	}
}
