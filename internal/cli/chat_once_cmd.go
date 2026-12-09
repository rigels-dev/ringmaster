package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"ringmaster/internal/llm"
)

// chatOnceCmd sends one prompt (stdin) to a provider and prints the reply.
// The web server uses it for providers whose client lives only in Go, such as
// Antigravity, whose CLI must run under Ringmaster's guard.
var chatOnceCmd = &cobra.Command{
	Use:    "chat-once",
	Short:  "Internal: send one prompt from stdin to a provider and print the reply",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		providerType, _ := cmd.Flags().GetString("type")
		baseURL, _ := cmd.Flags().GetString("base-url")
		apiKeyEnv, _ := cmd.Flags().GetString("api-key-env")
		model, _ := cmd.Flags().GetString("model")
		system, _ := cmd.Flags().GetString("system")
		timeout, _ := cmd.Flags().GetDuration("timeout")

		prompt, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		if strings.TrimSpace(string(prompt)) == "" {
			return fmt.Errorf("empty prompt on stdin")
		}

		var messages []llm.Message
		if system != "" {
			messages = append(messages, llm.Message{Role: "system", Content: system})
		}
		messages = append(messages, llm.Message{Role: "user", Content: string(prompt)})

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		resp, err := llm.NewProvider(providerType, baseURL, apiKeyEnv).Chat(ctx, model, llm.ChatRequest{Messages: messages})
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), strings.TrimSpace(resp.Content))
		return nil
	},
}

func init() {
	chatOnceCmd.Flags().String("type", "openai", "provider type")
	chatOnceCmd.Flags().String("base-url", "", "provider base URL")
	chatOnceCmd.Flags().String("api-key-env", "", "API key environment variable (or key)")
	chatOnceCmd.Flags().String("model", "", "model")
	chatOnceCmd.Flags().String("system", "", "system prompt")
	chatOnceCmd.Flags().Duration("timeout", 3*time.Minute, "time limit for the reply")
	RootCmd.AddCommand(chatOnceCmd)
}
