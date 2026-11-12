package cli

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kriuchkov/postero/internal/adapters/ui/tray"
	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/ports"
)

var trayCmd = &cobra.Command{
	Use:   "tray",
	Short: "Show unread mail in the macOS menu bar",
	Long: `Tray runs a menu bar icon that shows how much unread mail is waiting and
pulls new mail on a timer (every 5 minutes by default — set tray.sync_interval_minutes
to change it). It blocks until you quit it from the menu.

With agent.triage_template set (and the read tier plus draft or organize), new
mail is also triaged in the background, as by pstr agent run: suggestions wait
as proposals and ai-drafts for you to review.

The menu bar integration is macOS-only.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		service, store, cfg, err := appcore.NewMessageServiceWithStore()
		if err != nil {
			return err
		}

		deps := tray.Dependencies{Service: service}
		if cfg != nil {
			deps.Interval = time.Duration(cfg.Tray.SyncIntervalMinutes) * time.Minute
			deps.ShowZero = cfg.Tray.ShowZero
			if store != nil && len(cfg.Accounts) > 0 {
				deps.Syncer = appcore.NewMailboxSyncer(store, cfg)
				deps.Watcher = appcore.NewMailWatcher(cfg)
			}
		}
		if deps.Syncer == nil {
			fmt.Fprintln(cmd.OutOrStdout(), "No accounts configured — the icon will show what is already in the local store.")
		}
		deps.Triage = trayTriage(cmd.ErrOrStderr(), cfg, service, store)

		// Ctrl+C and a logout/shutdown both take the icon down cleanly.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		fmt.Fprintln(cmd.OutOrStdout(), "Postero is in the menu bar. Quit it from the icon, or press Ctrl+C here.")
		return tray.Run(ctx, deps)
	},
}

// trayTriage returns the triage run the icon starts when new mail arrives, or
// nil when agent.triage_template does not switch it on. A configured triage
// that cannot be built is reported, not fatal: the icon still shows mail.
func trayTriage(
	stderr io.Writer,
	cfg *config.Config,
	service ports.MessageService,
	store ports.MessageRepository,
) func(context.Context) error {
	if !appcore.TriageOnNewMail(cfg) || store == nil {
		return nil
	}
	run, err := appcore.NewTriage(cfg, service, store)
	if err != nil {
		fmt.Fprintf(stderr, "Triage on new mail is off: %v\n", err)
		return nil
	}
	return func(ctx context.Context) error {
		_, err := run.Run(ctx)
		return err
	}
}

var trayInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Start the menu bar icon at login",
	Long: `Install writes a macOS LaunchAgent so the menu bar icon starts at login and
restarts if it crashes. Point it at a stable binary — an icon installed from a
build directory breaks on the next rebuild.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return tray.Install(cmd.Context(), cmd.OutOrStdout())
	},
}

var trayUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Stop starting the menu bar icon at login",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return tray.Uninstall(cmd.Context(), cmd.OutOrStdout())
	},
}

func init() {
	trayCmd.AddCommand(trayInstallCmd)
	trayCmd.AddCommand(trayUninstallCmd)
	rootCmd.AddCommand(trayCmd)
}
