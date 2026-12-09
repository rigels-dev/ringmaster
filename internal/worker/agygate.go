package worker

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"ringmaster/internal/config"
	"ringmaster/internal/llm"
)

// AgyGateDecision is the answer of Ringmaster's PreToolUse hook for an
// Antigravity (agy) worker, in the JSON agy expects on the hook's stdout.
type AgyGateDecision struct {
	Decision string `json:"decision"` // "allow" or "deny"
	Reason   string `json:"reason,omitempty"`
}

// agyFileTools take paths, all of which must lie in the workspace. Both the
// names hooks see (read_file, write_file, edit_file) and the names the model
// is given are listed, since agy maps one to the other.
var agyFileTools = map[string]bool{
	"read_file": true, "write_file": true, "edit_file": true,
	"view_file": true, "list_dir": true, "grep_search": true, "find_by_name": true,
	"write_to_file": true, "replace_file_content": true, "multi_replace_file_content": true,
}

// agyPassiveTools only wait or report on a command already allowed to run.
var agyPassiveTools = map[string]bool{
	"command_status": true, "wait": true, "wait_5_seconds": true, "finish": true,
}

// DecideAgyTool decides whether an agy worker may make one tool call. input is
// the PreToolUse payload agy writes to the hook's stdin. Anything not known
// to be safe is denied, including input that cannot be read: agy would run a
// tool call whose hook failed.
func DecideAgyTool(policy llm.AgyPolicy, input []byte) AgyGateDecision {
	var payload struct {
		ToolCall struct {
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"toolCall"`
	}
	if err := json.Unmarshal(input, &payload); err != nil {
		return agyDeny("could not read this tool call")
	}
	if policy.WorkDir == "" {
		return agyDeny("the workspace policy is missing")
	}
	name, args := payload.ToolCall.Name, payload.ToolCall.Args

	switch {
	case agyFileTools[name]:
		if why := checkAgyPaths(policy.WorkDir, args); why != "" {
			return agyDeny(why)
		}
		return agyAllow()

	case name == "run_command":
		if why := checkAgyPaths(policy.WorkDir, args); why != "" {
			return agyDeny(why)
		}
		line, _ := args["CommandLine"].(string)
		return decideAgyCommand(policy, strings.TrimSpace(line))

	case agyPassiveTools[name]:
		return agyAllow()

	case name == "ask_question" || name == "ask_permission" || name == "ask_custom_permission":
		return agyDeny("No one can answer here. To ask the user, request it as described under WHEN YOU NEED THE USER and stop")

	default:
		return agyDeny(fmt.Sprintf("the %s tool is not available to Ringmaster workers; use read_file, write_file, edit_file and run_command", name))
	}
}

func decideAgyCommand(policy llm.AgyPolicy, line string) AgyGateDecision {
	if line == "" {
		return agyDeny("empty command")
	}
	fields, err := SplitCommand(line)
	if err != nil {
		return agyDeny(fmt.Sprintf("command '%s' cannot be run: %v. Run one command per call, without cd, &&, pipes or redirects", line, err))
	}
	if why := UnquotedInlineCode(fields); why != "" {
		return agyDeny(fmt.Sprintf("command '%s' cannot be run: %s", line, why))
	}
	sb := config.SandboxConfig{Allow: policy.AllowedCommands, AlwaysAsk: policy.DisallowedCommands}
	switch perm, why := CommandPermission(line, sb); perm {
	case Allowed:
		return agyAllow()
	case Ask:
		return agyDeny(fmt.Sprintf("command '%s' was not run: %s. If you need it, request approval for this exact command (status AWAITING_INPUT, a request of type approval)", line, why))
	default:
		return agyDeny(fmt.Sprintf("command '%s' is not in the sandbox allowlist. If you need it, request approval for this exact command (status AWAITING_INPUT, a request of type approval)", line))
	}
}

// checkAgyPaths checks every path-like argument (Path, AbsolutePath,
// DirectoryPath, Cwd, TargetFile, ...) against the workspace. File contents
// and edit text are not paths and are skipped by name.
func checkAgyPaths(workDir string, args map[string]any) string {
	var why string
	var walk func(key string, v any)
	walk = func(key string, v any) {
		if why != "" {
			return
		}
		switch val := v.(type) {
		case string:
			if isAgyPathKey(key) && val != "" {
				why = checkAgyPath(workDir, val)
			}
		case []any:
			for _, item := range val {
				walk(key, item)
			}
		case map[string]any:
			for k, item := range val {
				walk(k, item)
			}
		}
	}
	for k, v := range args {
		walk(k, v)
	}
	return why
}

func isAgyPathKey(key string) bool {
	k := strings.ToLower(key)
	for _, part := range []string{"path", "file", "dir", "cwd", "uri"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

// checkAgyPath returns why p may not be used, or "" when it lies in workDir.
// Relative paths are taken from workDir; symlinks are followed the way
// ResolvePath follows them.
func checkAgyPath(workDir, p string) string {
	p = strings.TrimPrefix(p, "file://")
	if strings.HasPrefix(p, "~") {
		return fmt.Sprintf("%s is outside the workspace %s", p, workDir)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workDir, p)
	}
	p = filepath.Clean(p)

	for _, root := range workspaceRoots(workDir) {
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if _, err := ResolvePath(root, rel); err != nil {
			return fmt.Sprintf("%s is outside the workspace %s (%v)", p, workDir, err)
		}
		if isAgyHooksFile(rel) {
			return "the workspace's .agents/hooks.json holds Ringmaster's guard and cannot be used"
		}
		return ""
	}
	return fmt.Sprintf("%s is outside the workspace %s", p, workDir)
}

// workspaceRoots is workDir as given and with its symlinks resolved, since
// agy may report either form (on macOS /tmp is /private/tmp).
func workspaceRoots(workDir string) []string {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return []string{workDir}
	}
	roots := []string{abs}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
		roots = append(roots, real)
	}
	return roots
}

func isAgyHooksFile(rel string) bool {
	return filepath.Clean(rel) == filepath.Join(".agents", "hooks.json")
}

func agyAllow() AgyGateDecision { return AgyGateDecision{Decision: "allow"} }

func agyDeny(reason string) AgyGateDecision {
	return AgyGateDecision{Decision: "deny", Reason: "Ringmaster: " + reason}
}
