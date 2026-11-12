package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/kriuchkov/postero/internal/adapters/ui/tui"
	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// version is stamped by goreleaser via ldflags on release builds; "dev" is what
// a local `go build` reports.
var version = "dev"

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "pstr",
	Short: "Postero - Terminal-First Email Client",
	Long: `Postero (pstr) is a modern open-source terminal email client designed for productivity.
Built from the ground up for developers, engineers, and command-line aficionados.`,
	Version: version,
	RunE: func(_ *cobra.Command, _ []string) error {
		return tui.Run(buildTUIDependencies())
	},
}

// buildTUIDependencies is the composition root for the TUI: it wires config,
// services, and mailbox capabilities and hands them to the UI adapter as ports,
// so the TUI never depends on the wiring package.
func buildTUIDependencies() tui.Dependencies {
	cfg, _ := appcore.LoadConfig()
	service, store, _, _ := appcore.NewMessageServiceWithStore()

	var assistant ports.DraftAssistant
	if cfg != nil {
		if a, err := appcore.NewDraftAssistantWithConfig(cfg); err == nil {
			assistant = a
		}
	}

	var (
		syncer ports.MailboxSyncer
		seeder ports.MailboxSeeder
		agent  ports.AgentService
	)
	if store != nil {
		syncer = appcore.NewMailboxSyncer(store, cfg)
		seeder = appcore.NewMailboxSeeder(store)
		// The TUI is the human side of the agent boundary: it reviews and
		// decides proposals. Without a ledger the panel says no agent is set up.
		if service != nil {
			if a, err := appcore.NewAgentService(cfg, service, store); err == nil {
				agent = a
			}
		}
	}

	return tui.Dependencies{
		Config:    cfg,
		Service:   service,
		Store:     store,
		Assistant: assistant,
		Syncer:    syncer,
		Seeder:    seeder,
		Watcher:   appcore.NewMailWatcher(cfg),
		Agent:     agent,
	}
}

// Execute adds all child commands to the root command and sets flags appropriately
func Execute() {
	registerCompletions()
	// Cobra reports the error itself only when not silenced; it is printed
	// here instead, exactly once, after the stores are closed — os.Exit skips
	// deferred cleanup, so it must come last.
	rootCmd.SilenceErrors = true
	// Usage helps with a mistyped command or flag, which cobra reports before
	// any command runs; a failure inside a command (a message not found, a
	// server down) is about the mail, not the syntax, so it gets no usage dump.
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, _ []string) {
		cmd.SilenceUsage = true
	}
	err := rootCmd.Execute()
	if closeErr := appcore.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func init() {
	rootCmd.AddCommand(syncCmd)
	rootCmd.AddCommand(searchCmd)
	rootCmd.AddCommand(composeCmd)
	rootCmd.AddCommand(replyCmd)
	rootCmd.AddCommand(forwardCmd)
	rootCmd.AddCommand(listCmd)
	rootCmd.AddCommand(authCmd)
	rootCmd.AddCommand(configCmd)
}
