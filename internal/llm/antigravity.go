package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// AntigravityClient runs Google Antigravity's CLI (agy) in print mode, logged
// in with the user's own Google account. Like the Claude subscription
// provider it is agentic: as a worker it uses its own tools in the task
// workspace.
//
// agy has no flags that limit its tools, so a worker run is confined by two
// layers:
//
//   - A PreToolUse hook in <workspace>/.agents/hooks.json that runs
//     GateCommand (ringmaster agy-gate) for every tool call. It allows file
//     tools only inside the workspace and shell commands only from the
//     allowlist, and denies every other tool (browser, web search, subagents,
//     ...). A denied call returns an error to the agent, which can then ask
//     the user for approval.
//   - agy's own permission rules, passed with --settings, allow the same
//     commands. agy hooks fail open when the hook itself breaks; these rules
//     do not, so a broken gate stops the run instead of letting commands through.
type AntigravityClient struct {
	CLIPath string
	// GateCommand is the hook command, without the policy file argument.
	// Empty means this executable's agy-gate subcommand.
	GateCommand []string
}

// AgyPolicy is what the agy-gate hook enforces for one worker run. The
// client writes it to a file outside the workspace, the gate reads it.
type AgyPolicy struct {
	WorkDir            string   `json:"work_dir"`
	AllowedCommands    []string `json:"allowed_commands"`
	DisallowedCommands []string `json:"disallowed_commands,omitempty"`
}

// AgyHookName is the key of Ringmaster's hook in .agents/hooks.json.
const AgyHookName = "ringmaster-gate"

const agyInstallHint = "agy CLI not found in PATH: install Google Antigravity's CLI and log in by running 'agy' once"

func NewAntigravityClient() *AntigravityClient {
	cliPath, _ := exec.LookPath("agy")
	return &AntigravityClient{CLIPath: cliPath}
}

func (c *AntigravityClient) cliPath() (string, error) {
	if c.CLIPath != "" {
		return c.CLIPath, nil
	}
	cliPath, err := exec.LookPath("agy")
	if err != nil {
		return "", fmt.Errorf("%s", agyInstallHint)
	}
	c.CLIPath = cliPath
	return cliPath, nil
}

func (c *AntigravityClient) Chat(ctx context.Context, model string, req ChatRequest) (*ChatResponse, error) {
	cliPath, err := c.cliPath()
	if err != nil {
		return nil, err
	}

	systemPrompt, promptText := flattenMessages(req.Messages)

	// Workers stream events so their progress is visible while they run; a
	// plain chat (e.g. the master planner) just waits for the single result.
	worker := req.WorkDir != ""
	args := []string{"--output-format", "json"}
	if worker {
		args = []string{"--output-format", "stream-json"}
	}
	if model != "" {
		args = append(args, "--model", model)
	}

	// agy always has its tools. A plain chat runs in an empty directory of its
	// own under a guard that allows no commands, so it cannot touch the
	// project; a worker gets the task workspace and the sandbox allowlist.
	policy := AgyPolicy{WorkDir: req.WorkDir, AllowedCommands: req.AllowedCommands, DisallowedCommands: req.DisallowedCommands}
	if !worker {
		scratch, err := os.MkdirTemp("", "ringmaster-agy-chat-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(scratch)
		policy = AgyPolicy{WorkDir: scratch}
	}
	cleanup, err := c.installGate(policy)
	if err != nil {
		return nil, fmt.Errorf("antigravity: could not set up the workspace guard: %w", err)
	}
	defer cleanup()

	settings, err := agyWorkerSettings(policy.AllowedCommands, policy.DisallowedCommands)
	if err != nil {
		return nil, err
	}
	args = append(args, "--mode", "accept-edits", "--settings", settings)

	if worker {
		systemPrompt += "\n\nYou are running as Google Antigravity inside the task workspace (the current directory). " +
			"The workspace root is " + req.WorkDir + ". Every relative path in these instructions is relative to it, " +
			"so the report file goes to " + filepath.Join(req.WorkDir, ".ringmaster", "outputs") + "/<task id>.md. " +
			"Never read or write outside " + req.WorkDir + "; such tool calls are refused. " +
			"Use your built-in file tools (read_file, write_file, edit_file) and run_command in place of read_file, list_dir, search, write_file and run_cmd. " +
			"The browser, web search, subagents and other tools are not available. " +
			"Only these shell commands are permitted: " + strings.Join(req.AllowedCommands, ", ") + ". " +
			alwaysAskNote(req.DisallowedCommands) +
			"Run one command per run_command call from the workspace root, without cd, &&, pipes or redirects; create files with write_file. " +
			"If you need any other command, request approval as described under WHEN YOU NEED THE USER instead of working around it. " +
			"Finish the whole task in this session, including writing the report file."
	}

	// agy has no system prompt flag: the instructions lead the prompt. The
	// prompt goes in on stdin, where its size is not limited like an argument's.
	var input strings.Builder
	if s := strings.TrimSpace(systemPrompt); s != "" {
		input.WriteString("# Instructions\n\n" + s + "\n\n# Conversation\n\n")
	}
	input.WriteString(promptText)

	cmd := exec.CommandContext(ctx, cliPath, args...)
	cmd.Dir = policy.WorkDir
	cmd.Stdin = strings.NewReader(input.String())
	if worker && req.CommandEnv != nil {
		cmd.Env = cliWorkerEnv(req.CommandEnv, os.Environ(), agyCLIEnvPrefixes)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stderr = &stderr

	// In stream mode stdout is one JSON event per line; the final "result"
	// event holds the same object the non-streaming output prints.
	var stream *agyStream
	if worker {
		stream = &agyStream{workDir: req.WorkDir, onProgress: req.OnProgress, texts: map[int]*strings.Builder{}}
		cmd.Stdout = &lineWriter{onLine: stream.handle}
	} else {
		cmd.Stdout = &stdout
	}

	runErr := cmd.Run()

	var resultJSON []byte
	if stream != nil {
		resultJSON = stream.result
	} else {
		resultJSON = bytes.TrimSpace(stdout.Bytes())
	}

	var res agyResult
	if len(resultJSON) == 0 || json.Unmarshal(resultJSON, &res) != nil {
		output := strings.TrimSpace(stderr.String())
		if output == "" && stream != nil {
			output = stream.lastText
		}
		if output == "" {
			output = strings.TrimSpace(stdout.String())
		}
		if runErr != nil {
			return nil, fmt.Errorf("antigravity CLI execution failed: %w (output: %s)", runErr, output)
		}
		return nil, fmt.Errorf("antigravity CLI ended without a result (output: %s)", output)
	}
	if res.ConversationID != "" {
		defer c.forgetConversation(cliPath, res.ConversationID)
	}

	if res.Status != "SUCCESS" {
		msg := res.Error
		if msg == "" {
			msg = strings.TrimSpace(stderr.String())
		}
		return nil, fmt.Errorf("antigravity error (%s): %s", res.Status, msg)
	}
	// In print mode agy cannot ask for a permission its rules do not grant: it
	// refuses the action and ends the turn, usually with an empty answer.
	if len(res.DeniedActions) > 0 && strings.TrimSpace(res.Response) == "" {
		var names []string
		for _, d := range res.DeniedActions {
			names = append(names, d.Action)
		}
		return nil, fmt.Errorf("antigravity stopped: it needed a permission Ringmaster did not grant (%s)", strings.Join(names, ", "))
	}

	return &ChatResponse{
		Content:      res.Response,
		FinishReason: "end_turn",
		Usage:        res.Usage.tokenUsage(),
	}, nil
}

// agyResult is agy's print-mode result object.
type agyResult struct {
	ConversationID string   `json:"conversation_id"`
	Status         string   `json:"status"`
	Response       string   `json:"response"`
	Error          string   `json:"error"`
	Usage          agyUsage `json:"usage"`
	DeniedActions  []struct {
		Action string `json:"action"`
	} `json:"denied_actions"`
}

// agyUsage counts tokens the way agy reports them: input_tokens is the
// uncached part of the input, cache reads come on top, and output_tokens
// already includes thinking.
type agyUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
}

func (u agyUsage) tokenUsage() TokenUsage {
	prompt := u.InputTokens + u.CacheReadTokens
	return TokenUsage{
		PromptTokens:     prompt,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      prompt + u.OutputTokens,
		CachedTokens:     u.CacheReadTokens,
	}
}

// forgetConversation deletes the conversation agy saved for this run, the way
// the Claude provider runs without session persistence: Ringmaster keeps its
// own transcript, and agy's saved conversations would otherwise pile up.
func (c *AntigravityClient) forgetConversation(cliPath, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, cliPath, "conversations", "clean", "--yes", id).Run()
}

// installGate writes the policy file outside the workspace and Ringmaster's
// hook into <workspace>/.agents/hooks.json, where agy loads workspace hooks.
// The returned cleanup restores hooks.json as it was (or removes it), so the
// file never reaches the task's commits.
func (c *AntigravityClient) installGate(policy AgyPolicy) (func(), error) {
	gate := c.GateCommand
	if len(gate) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		gate = []string{exe, "agy-gate"}
	}

	policyDir, err := os.MkdirTemp("", "ringmaster-agy-")
	if err != nil {
		return nil, err
	}
	policyPath := filepath.Join(policyDir, "policy.json")
	policyJSON, _ := json.Marshal(policy)
	if err := os.WriteFile(policyPath, policyJSON, 0600); err != nil {
		_ = os.RemoveAll(policyDir)
		return nil, err
	}

	var command []string
	for _, part := range append(append([]string{}, gate...), policyPath) {
		command = append(command, shellQuote(part))
	}

	agentsDir := filepath.Join(policy.WorkDir, ".agents")
	hooksPath := filepath.Join(agentsDir, "hooks.json")
	original, readErr := os.ReadFile(hooksPath)
	hadHooks := readErr == nil
	_, statErr := os.Stat(agentsDir)
	hadAgentsDir := statErr == nil

	// Keep the project's own hooks: ours is added under its own name.
	hooks := map[string]json.RawMessage{}
	if hadHooks && len(bytes.TrimSpace(original)) > 0 {
		if err := json.Unmarshal(bytes.TrimPrefix(original, []byte("\xef\xbb\xbf")), &hooks); err != nil {
			_ = os.RemoveAll(policyDir)
			return nil, fmt.Errorf("the project's .agents/hooks.json is not valid JSON: %w", err)
		}
	}
	entry, _ := json.Marshal(map[string]any{
		"PreToolUse": []any{map[string]any{
			"matcher": "*",
			"hooks": []any{map[string]any{
				"type":    "command",
				"command": strings.Join(command, " "),
				"timeout": 30,
			}},
		}},
	})
	hooks[AgyHookName] = entry
	data, _ := json.MarshalIndent(hooks, "", "  ")

	restore := func() {
		if hadHooks {
			_ = os.WriteFile(hooksPath, original, 0644)
		} else {
			_ = os.Remove(hooksPath)
			if !hadAgentsDir {
				_ = os.Remove(agentsDir) // only if empty
			}
		}
		_ = os.RemoveAll(policyDir)
	}
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		restore()
		return nil, err
	}
	if err := os.WriteFile(hooksPath, data, 0644); err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}

// agyWorkerSettings are the per-run agy settings: command permission rules
// mirroring the sandbox allowlist. A command matching no allow rule is
// refused in print mode, so they hold even if the hook fails to run.
func agyWorkerSettings(allowed, disallowed []string) (string, error) {
	perms := map[string][]string{"allow": {}}
	for _, command := range allowed {
		if strings.ContainsAny(command, "()") {
			continue // would not parse as a rule; the gate still allows it
		}
		perms["allow"] = append(perms["allow"], "command("+command+")")
	}
	for _, command := range disallowed {
		if strings.ContainsAny(command, "()") {
			continue
		}
		perms["deny"] = append(perms["deny"], "command("+command+")")
	}
	data, err := json.Marshal(map[string]any{"permissions": perms})
	return string(data), err
}

// shellQuote quotes s for sh -c, which agy runs hook commands with.
func shellQuote(s string) string {
	return shellQuoteFor(runtime.GOOS, s)
}

// shellQuoteFor quotes s for the shell that runs hook commands on goos:
// single quotes for sh, double quotes for cmd.exe on Windows (where a path
// cannot contain a double quote).
func shellQuoteFor(goos, s string) string {
	if goos == "windows" {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// agyCLIEnvPrefixes are the variables agy may read for its own login and
// settings (GEMINI_API_KEY, GOOGLE_CLOUD_PROJECT, AGY_CLI_GRAPHICS, ...).
// Its normal login is a file under ~/.gemini, which HOME already covers.
var agyCLIEnvPrefixes = []string{"GEMINI_", "GOOGLE_", "AGY_", "ANTIGRAVITY_"}

// agyStream interprets agy's stream-json events: tool steps become progress
// events, agent text is collected per step, and the result event is kept.
type agyStream struct {
	workDir    string
	onProgress func(ProgressEvent)
	texts      map[int]*strings.Builder
	result     []byte
	lastText   string
}

func (s *agyStream) handle(line []byte) {
	var ev struct {
		Event      string          `json:"event"`
		Result     json.RawMessage `json:"result"`
		StepUpdate struct {
			StepIndex int    `json:"step_index"`
			State     string `json:"state"`
			StepType  string `json:"step_type"`
			TextDelta string `json:"text_delta"`
			ToolInfo  struct {
				Name       string          `json:"name"`
				Parameters json.RawMessage `json:"parameters"`
			} `json:"tool_info"`
		} `json:"step_update"`
	}
	if err := json.Unmarshal(line, &ev); err != nil {
		return
	}

	switch ev.Event {
	case "result":
		s.result = append([]byte(nil), ev.Result...)
	case "step_update":
		step := ev.StepUpdate
		switch step.StepType {
		case "agent_response":
			b := s.texts[step.StepIndex]
			if b == nil {
				b = &strings.Builder{}
				s.texts[step.StepIndex] = b
			}
			b.WriteString(step.TextDelta)
			if step.State == "DONE" {
				delete(s.texts, step.StepIndex)
				if text := strings.TrimSpace(b.String()); text != "" {
					s.lastText = text
					s.emit(ProgressEvent{Kind: "text", Detail: text})
				}
			}
		case "tool":
			// Each tool step is reported when it starts and again when it ends
			if step.State != "ACTIVE" {
				return
			}
			s.emit(ProgressEvent{
				Kind:   "tool",
				Tool:   agyToolLabel(step.ToolInfo.Name),
				Detail: s.summarize(step.ToolInfo.Parameters),
				Input:  step.ToolInfo.Parameters,
			})
		}
	}
}

func (s *agyStream) emit(ev ProgressEvent) {
	if s.onProgress != nil {
		s.onProgress(ev)
	}
}

// agyToolLabel names agy's tools the way the run log and transcript name
// Claude Code's, so both providers' steps read the same.
func agyToolLabel(name string) string {
	switch name {
	case "run_command":
		return "Bash"
	case "read_file", "view_file", "list_dir":
		return "Read"
	case "write_file", "write_to_file":
		return "Write"
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		return "Edit"
	case "grep_search", "find_by_name":
		return "Grep"
	default:
		return name
	}
}

// summarize picks the one parameter worth showing in a log line, with
// workspace paths made relative.
func (s *agyStream) summarize(params json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(params, &fields) != nil {
		return ""
	}
	for _, key := range []string{"CommandLine", "Path", "AbsolutePath", "TargetFile", "DirectoryPath", "SearchPath", "Query", "Pattern"} {
		v, ok := fields[key].(string)
		if !ok || v == "" {
			continue
		}
		if s.workDir != "" && filepath.IsAbs(v) {
			if rel, err := filepath.Rel(s.workDir, v); err == nil && !strings.HasPrefix(rel, "..") {
				v = rel
			}
		}
		return v
	}
	return ""
}

// ListModels asks agy for the models this login can use: given a model it
// does not know, it prints the list and exits before calling any model.
func (c *AntigravityClient) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if cliPath, err := c.cliPath(); err == nil {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, cliPath, "--model", "ringmaster-list-models", "-p", "x")
		// In an empty directory, in case a future agy ever accepts the name
		if dir, err := os.MkdirTemp("", "ringmaster-agy-models-"); err == nil {
			defer os.RemoveAll(dir)
			cmd.Dir = dir
		}
		out, _ := cmd.CombinedOutput()
		if models := parseAgyModels(out); len(models) > 0 {
			return models, nil
		}
	}
	return []ModelInfo{
		{ID: "Gemini 4 Neon (High)", Desc: "Gemini through your Antigravity login"},
		{ID: "Gemini 4 Neon (Medium)"},
		{ID: "Gemini 4 Carbon (Medium)"},
		{ID: "Gemini 4 Hydrogen (Medium)"},
	}, nil
}

// parseAgyModels reads the indented lines after "Available models:".
func parseAgyModels(out []byte) []ModelInfo {
	var models []ModelInfo
	listing := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "Available models:") {
			listing = true
			continue
		}
		if !listing {
			continue
		}
		if !strings.HasPrefix(line, " ") || strings.TrimSpace(line) == "" {
			break
		}
		models = append(models, ModelInfo{ID: strings.TrimSpace(line)})
	}
	return models
}
