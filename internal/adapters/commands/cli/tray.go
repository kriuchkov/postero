package cli

import (
	"context"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kriuchkov/postero/internal/adapters/ui/tray"
	appcore "github.com/kriuchkov/postero/internal/app"
)

var trayCmd = &cobra.Command{
	Use:   "tray",
	Short: "Show unread mail in the macOS menu bar",
	Long: `Tray runs a menu bar icon that shows how much unread mail is waiting and
pulls new mail on a timer (every 5 minutes by default — set tray.sync_interval_minutes
to change it). It blocks until you quit it from the menu.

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
			}
		}
		if deps.Syncer == nil {
			fmt.Fprintln(cmd.OutOrStdout(), "No accounts configured — the icon will show what is already in the local store.")
		}

		// Ctrl+C and a logout/shutdown both take the icon down cleanly.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()

		fmt.Fprintln(cmd.OutOrStdout(), "Postero is in the menu bar. Quit it from the icon, or press Ctrl+C here.")
		return tray.Run(ctx, deps)
	},
}

var trayInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Start the menu bar icon at login",
	Long: `Install writes a macOS LaunchAgent so the menu bar icon starts at login and
restarts if it crashes. Point it at a stable binary — an icon installed from a
build directory breaks on the next rebuild.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return tray.Install(cmd.OutOrStdout())
	},
}

var trayUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Stop starting the menu bar icon at login",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return tray.Uninstall(cmd.OutOrStdout())
	},
}

func init() {
	trayCmd.AddCommand(trayInstallCmd)
	trayCmd.AddCommand(trayUninstallCmd)
	rootCmd.AddCommand(trayCmd)
}
