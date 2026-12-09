package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"ringmaster/internal/llm"
	"ringmaster/internal/worker"
)

// agyGateCmd is the PreToolUse hook Ringmaster installs for Antigravity (agy)
// workers. agy runs it before every tool call with the call as JSON on stdin;
// it answers {"decision": "allow"} or {"decision": "deny", "reason": ...}.
//
// It always exits 0 with a decision: agy lets a tool call through when its
// hook fails, so every error here is answered with a deny.
var agyGateCmd = &cobra.Command{
	Use:    "agy-gate <policy file>",
	Short:  "Internal: tool-call guard for Antigravity workers",
	Hidden: true,
	Args:   cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAgyGate(args[0], os.Stdin, os.Stdout)
	},
}

func init() {
	RootCmd.AddCommand(agyGateCmd)
}

func runAgyGate(policyPath string, in io.Reader, out io.Writer) error {
	decision := func() worker.AgyGateDecision {
		data, err := os.ReadFile(policyPath)
		if err != nil {
			return worker.AgyGateDecision{Decision: "deny", Reason: fmt.Sprintf("Ringmaster: workspace policy unreadable: %v", err)}
		}
		var policy llm.AgyPolicy
		if err := json.Unmarshal(data, &policy); err != nil {
			return worker.AgyGateDecision{Decision: "deny", Reason: fmt.Sprintf("Ringmaster: workspace policy invalid: %v", err)}
		}
		input, err := io.ReadAll(in)
		if err != nil {
			return worker.AgyGateDecision{Decision: "deny", Reason: "Ringmaster: could not read the tool call"}
		}
		return worker.DecideAgyTool(policy, input)
	}()
	return json.NewEncoder(out).Encode(decision)
}
