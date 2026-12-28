package cli

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"

	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/when"
)

var (
	unsubscribeYes bool
	unsubscribeVia string
)

// unsubscribeMethodNames are the --via values.
var unsubscribeMethodNames = map[string]models.UnsubscribeMethod{
	"one-click": models.UnsubscribeOneClick,
	"mail":      models.UnsubscribeMail,
	"page":      models.UnsubscribeWeb,
}

func unsubscribeMethodName(method models.UnsubscribeMethod) string {
	for name, candidate := range unsubscribeMethodNames {
		if candidate == method {
			return name
		}
	}
	return "none"
}

// withOtherWays names the list's other ways after one failed.
func withOtherWays(err error, target *models.Unsubscribe, failed models.UnsubscribeMethod) error {
	var others []string
	for _, method := range target.Methods() {
		if method != failed {
			others = append(others, "--via "+unsubscribeMethodName(method))
		}
	}
	if len(others) == 0 {
		return err
	}
	return errors.Wrapf(err, "%s unsubscribe failed (the list also offers %s)",
		unsubscribeMethodName(failed), strings.Join(others, " or "))
}

// unsubscribeWays lists what the list offers, for `--via`.
func unsubscribeWays(target *models.Unsubscribe) string {
	var names []string
	for _, method := range target.Methods() {
		names = append(names, unsubscribeMethodName(method))
	}
	return strings.Join(names, ", ")
}

var unsubscribeCmd = &cobra.Command{
	Use:   "unsubscribe <id>",
	Short: "Leave the mailing list a message came from",
	Long: `Unsubscribe shows how the list lets you leave — a one-click request, an
unsubscribe mail, or only a web page — and acts on it with --yes. A web page is
never opened for you: its URL is printed, since visiting it tells the sender
that the address reads its mail.

It picks the safest way the list offers; --via one-click, mail or page picks
another, for when the first one failed.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		service, cfg, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		message, err := service.GetMessage(commandContext(), args[0])
		if err != nil {
			return err
		}
		target := message.Meta.Unsubscribe
		out := cmd.OutOrStdout()
		method := target.Method()
		if via := strings.TrimSpace(strings.ToLower(unsubscribeVia)); via != "" {
			picked, known := unsubscribeMethodNames[via]
			if !known {
				return errors.Errorf("--via takes one-click, mail or page, not %q", unsubscribeVia)
			}
			if !slices.Contains(target.Methods(), picked) {
				return errors.Errorf("this list does not offer %s; it offers: %s", via, unsubscribeWays(target))
			}
			method = picked
		}
		switch method {
		case models.UnsubscribeNone:
			return errors.New("this message offers no way to unsubscribe")
		case models.UnsubscribeWeb:
			fmt.Fprintf(out, "The list's unsubscribe page: %s\n", target.HTTPS)
			fmt.Fprintln(out, "Opening it tells the sender this address reads its mail.")
			return nil
		case models.UnsubscribeOneClick:
			fmt.Fprintf(out, "One-click unsubscribe via %s\n", target.HTTPS)
		case models.UnsubscribeMail:
			mailto, _ := target.MailtoTarget()
			fmt.Fprintf(out, "Unsubscribe by sending a mail to %s\n", mailto.Address)
		}
		if !unsubscribeYes {
			fmt.Fprintln(out, "Run again with --yes to do it.")
			return nil
		}
		from := senderFor(cfg, message.AccountID)
		result, err := service.UnsubscribeVia(commandContext(), message.ID, from, method)
		if err != nil {
			return withOtherWays(err, target, method)
		}
		fmt.Fprintf(out, "Unsubscribed (%s)\n", result.Target)
		return nil
	},
}

var snoozeCmd = &cobra.Command{
	Use:   "snooze <id> <when>",
	Short: "Hide a message from the inbox until a later time",
	Long: `Snooze takes a message out of the inbox until the given time: 2h, 3d,
tomorrow, "mon 9:00", 15:30 or 2026-10-01. It comes back unread when the TUI or
the menu bar icon next runs after that time (or on "pstr outbox flush").`,
	Args: cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		service, _, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		at, err := when.Parse(strings.Join(args[1:], " "), time.Now())
		if err != nil {
			return err
		}
		if _, err := service.Snooze(commandContext(), args[0], at); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Snoozed until %s\n", at.Format("Mon 02 Jan 15:04"))
		return nil
	},
}

var outboxCmd = &cobra.Command{
	Use:   "outbox",
	Short: "List mail waiting to be sent",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		service, _, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		queued, err := service.SearchMessages(commandContext(), models.MailboxOutbox.Criteria(""))
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(queued) == 0 {
			fmt.Fprintln(out, "The outbox is empty.")
			return nil
		}
		for _, message := range queued {
			state := "sends " + message.Meta.SendAt.Format("Mon 02 Jan 15:04")
			if message.Meta.SendError != "" {
				state = "failed (" + message.Meta.SendError + "), retrying " + message.Meta.SendAt.Format("15:04")
			}
			fmt.Fprintf(
				out,
				"[%s] %s → %s · %s\n",
				message.ID,
				fallbackText(message.Subject, "(no subject)"),
				strings.Join(message.To, ", "),
				state,
			)
		}
		return nil
	},
}

var outboxFlushCmd = &cobra.Command{
	Use:   "flush",
	Short: "Send what the outbox has due and wake snoozed mail",
	Long: `Flush does the time-driven work the TUI and the menu bar icon do while they
run: it sends scheduled mail that is due (and retries failed sends) and brings
snoozed mail whose time has come back to the inbox. Run it from cron if neither
is running.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		service, _, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		now := time.Now()
		woken, err := service.WakeSnoozed(commandContext(), now)
		if err != nil {
			return err
		}
		report, err := service.FlushOutbox(commandContext(), now)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Sent %d, failed %d, woke %d snoozed\n", report.Sent, report.Failed, woken)
		if report.Failed > 0 {
			return errors.Errorf("sending failed: %s", report.LastError)
		}
		return nil
	},
}

var outboxCancelCmd = &cobra.Command{
	Use:   "cancel <id>",
	Short: "Take a message out of the outbox and keep it as a draft",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		service, _, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		if _, err := service.CancelQueued(commandContext(), args[0]); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Moved back to drafts")
		return nil
	},
}

var inviteCmd = &cobra.Command{
	Use:       "invite <id> accept|decline|tentative",
	Short:     "Answer a meeting invitation",
	Args:      cobra.ExactArgs(2),
	ValidArgs: []string{"accept", "decline", "tentative"},
	RunE: func(cmd *cobra.Command, args []string) error {
		response, ok := map[string]models.CalendarResponse{
			"accept": models.CalendarAccept, "decline": models.CalendarDecline, "tentative": models.CalendarTentative,
		}[strings.ToLower(args[1])]
		if !ok {
			return errors.Errorf("answer with accept, decline or tentative, not %q", args[1])
		}
		service, cfg, err := appcore.NewMessageService()
		if err != nil {
			return err
		}
		message, err := service.GetMessage(commandContext(), args[0])
		if err != nil {
			return err
		}
		from := senderFor(cfg, message.AccountID)
		if err := service.RespondToInvitation(commandContext(), message.ID, from, response); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Answer sent to %s\n", message.Meta.Calendar.Organizer)
		return nil
	},
}

func init() {
	unsubscribeCmd.Flags().BoolVar(&unsubscribeYes, "yes", false, "unsubscribe instead of only showing how")
	unsubscribeCmd.Flags().
		StringVar(&unsubscribeVia, "via", "", "how to leave: one-click, mail or page (default: the safest the list offers)")
	outboxCmd.AddCommand(outboxFlushCmd)
	outboxCmd.AddCommand(outboxCancelCmd)
	rootCmd.AddCommand(unsubscribeCmd, snoozeCmd, outboxCmd, inviteCmd)
}

// senderFor is the address an account sends from.
func senderFor(cfg *config.Config, accountID string) string {
	account, ok := appcore.ResolveAccount(cfg, accountID)
	if !ok {
		return ""
	}
	return account.Email
}
