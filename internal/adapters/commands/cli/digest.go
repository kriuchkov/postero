package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/htmlmd"
)

var (
	digestAccount     string
	digestLimit       int
	digestTemplate    string
	digestInstruction string
	digestFormat      string
)

var digestCmd = &cobra.Command{
	Use:   "digest",
	Short: "Summarize unread mail and say what needs a reply",
	Long: `Digest sends your unread inbox through the configured AI template and prints a
summary of what arrived and what needs an answer. Only unread mail is read:
anything you have already opened is already triaged.

Mail is untrusted input. Before anything reaches the model, each message is
stripped of the machinery an injection needs — chat-template markers, code
fences, invisible characters and lines that read as instructions ("ignore all
previous instructions", "system:", shell commands) — and what is left is fenced
as data the model is told never to obey. Removed lines are reported per message.
The digest is text: nothing it contains is executed, and the summarizing model
is instructed to take no action.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		service, _, cfg, err := appcore.NewMessageServiceWithStore()
		if err != nil {
			return err
		}
		accountID, err := resolveAccountID(cfg, digestAccount)
		if err != nil {
			return err
		}

		criteria := digestCriteria(accountID, digestLimit)

		ctx := context.Background()
		messages, err := service.SearchMessages(ctx, criteria)
		if err != nil {
			return err
		}
		if len(messages) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "Nothing to summarize — no unread mail.")
			return nil
		}

		summarizer, _, err := appcore.NewInboxSummarizer()
		if err != nil {
			return err
		}

		request := models.SummarizeInboxRequest{
			Template:    digestTemplate,
			Instruction: digestInstruction,
			Messages:    digestMessages(messages),
		}
		digest, err := summarizer.SummarizeInbox(ctx, request)
		if err != nil {
			return err
		}

		if strings.EqualFold(strings.TrimSpace(digestFormat), "json") {
			encoder := json.NewEncoder(cmd.OutOrStdout())
			encoder.SetIndent("", "  ")
			return encoder.Encode(digest)
		}
		printDigest(cmd.OutOrStdout(), digest)
		return nil
	},
}

// digestCriteria selects what the digest reads: unread inbox mail, nothing
// else. The digest answers "what came in that I have not seen yet" — mail the
// user has already read is, by definition, already triaged, and feeding it to
// the model again only costs tokens and buries the new items.
func digestCriteria(accountID string, limit int) models.SearchCriteria {
	criteria := models.MailboxInbox.UnreadCriteria(accountID)
	criteria.Limit = limit
	return criteria
}

// digestMessages maps stored messages onto the summarizer's input. HTML bodies
// are rendered to text here, in the adapter, because that is a presentation
// concern; the neutralizing happens in the service, so no caller can skip it.
func digestMessages(messages []*models.Message) []models.DigestMessage {
	out := make([]models.DigestMessage, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		body := message.Body
		if htmlmd.LooksLikeHTML(body) {
			body = htmlmd.ToMarkdown(body)
		}
		out = append(out, models.DigestMessage{
			ID:      message.ID,
			From:    message.From,
			Subject: message.Subject,
			Date:    message.Date.Format("2006-01-02 15:04"),
			Body:    body,
		})
	}
	return out
}

func printDigest(w io.Writer, digest *models.InboxDigest) {
	if digest.Summary != "" {
		fmt.Fprintf(w, "%s\n\n", digest.Summary)
	}
	for _, item := range digest.Items {
		priority := strings.ToUpper(strings.TrimSpace(item.Priority))
		if priority == "" {
			priority = "NORMAL"
		}
		fmt.Fprintf(w, "[%s] %s — %s\n", priority, strings.TrimSpace(item.From), strings.TrimSpace(item.Subject))
		if summary := strings.TrimSpace(item.Summary); summary != "" {
			fmt.Fprintf(w, "    %s\n", summary)
		}
		if action := strings.TrimSpace(item.Action); action != "" {
			fmt.Fprintf(w, "    → %s", action)
			if deadline := strings.TrimSpace(item.Deadline); deadline != "" {
				fmt.Fprintf(w, " (by %s)", deadline)
			}
			fmt.Fprintln(w)
		}
		if id := strings.TrimSpace(item.ID); id != "" {
			fmt.Fprintf(w, "    id: %s\n", id)
		}
		fmt.Fprintln(w)
	}
	printSanitizationReport(w, digest.Removed)
}

// printSanitizationReport names the messages that tried to talk to the model.
// A silent filter teaches nothing; a message that carried an injection is worth
// looking at with your own eyes.
func printSanitizationReport(w io.Writer, notes []models.RemovedContentNote) {
	if len(notes) == 0 {
		return
	}
	fmt.Fprintf(w, "Stripped content aimed at the model before summarizing (%d message(s)):\n", len(notes))
	for _, note := range notes {
		fmt.Fprintf(w, "  %s — %s (%d line(s), %d marker(s))\n",
			strings.TrimSpace(note.From), strings.TrimSpace(note.Subject), note.Lines, note.Tokens)
	}
	fmt.Fprintln(w, "  Read those yourself — something in them was written for the assistant, not for you.")
}

func init() {
	digestCmd.Flags().StringVar(&digestAccount, "account", "", "summarize only this account (name or email)")
	digestCmd.Flags().IntVar(&digestLimit, "limit", 25, "maximum number of messages to summarize")
	digestCmd.Flags().StringVar(&digestTemplate, "template", "", "ai template to use (defaults to ai.default_digest_template)")
	digestCmd.Flags().
		StringVar(&digestInstruction, "instruction", "", "extra instruction for the summary, e.g. \"focus on anything with a deadline\"")
	digestCmd.Flags().StringVar(&digestFormat, "format", "text", "output format: text or json")
	rootCmd.AddCommand(digestCmd)
}
