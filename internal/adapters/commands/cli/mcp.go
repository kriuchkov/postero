package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"

	"github.com/kriuchkov/postero/internal/adapters/mcp"
	"github.com/kriuchkov/postero/internal/core/ports"
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Serve your mailbox to an AI agent over MCP (stdio)",
	Long: `Mcp runs a Model Context Protocol server on stdin/stdout, so an AI agent such
as Claude Code can search and read your mail, write drafts, organize mail and
ask for a draft to be sent — bounded by the agent section of the config:

  claude mcp add postero -- pstr mcp

What the agent may do is set by agent.tiers (read and draft by default; organize
and send are opt-in). The agent never sends mail: a send, an unsubscribe and —
with agent.approve_organize, the default — every organize action waits for your
approval (P in the TUI, or pstr agent proposals / approve / reject). The agent
sees mail neutralized and, by default, with one-time codes, sign-in links,
passwords and card numbers redacted. Every call is recorded in the audit log
(pstr agent audit).

Stdout carries the protocol only; diagnostics go to stderr.`,
	Args:         cobra.NoArgs,
	SilenceUsage: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// The protocol owns stdout: one stray line from anywhere in the
		// process would corrupt the stream. The server keeps the real stdout;
		// everything else that writes to os.Stdout lands on stderr instead.
		out := cmd.OutOrStdout()
		restore := redirectStdout()
		defer restore()

		agent, _, err := newAgentBoundary()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(commandContext(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serveMCP(ctx, agent, cmd.InOrStdin(), out)
	},
}

// serveMCP runs the server until the client hangs up (EOF) or ctx ends; both
// are a clean exit.
func serveMCP(ctx context.Context, agent ports.AgentService, in io.Reader, out io.Writer) error {
	err := mcp.NewServer(agent, version).Serve(ctx, in, out)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// redirectStdout points os.Stdout at stderr until the returned func restores
// it.
func redirectStdout() func() {
	stdout := os.Stdout
	os.Stdout = os.Stderr //nolint:reassign // deliberate: stdout belongs to the MCP stream while it runs.
	return func() {
		os.Stdout = stdout //nolint:reassign // restores what redirectStdout replaced.
	}
}

func init() {
	rootCmd.AddCommand(mcpCmd)
}
