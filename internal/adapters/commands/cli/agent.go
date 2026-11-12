package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"

	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

const (
	// proposalStatusAll lists proposals whatever their status.
	proposalStatusAll = "all"
	// defaultAgentAuditLimit is how much of the audit log `agent audit` shows.
	defaultAgentAuditLimit = 50
	maxAgentAuditLimit     = 1000
	// agentIndent puts everything an agent or a stranger wrote below the line
	// that says what it is, so it cannot pass itself off as Postero's own
	// output.
	agentIndent = "    "
)

var (
	agentProposalStatus string
	agentProposalFormat string
	agentApproveYes     bool
	agentAuditLimit     int
	agentAuditFormat    string
)

// newAgentBoundary opens the agent service (and the message service under it)
// the agent commands act through. A variable, so tests can swap in fakes.
var newAgentBoundary = func() (ports.AgentService, ports.MessageService, error) {
	service, store, cfg, err := appcore.NewMessageServiceWithStore()
	if err != nil {
		return nil, nil, err
	}
	agent, err := appcore.NewAgentService(cfg, service, store)
	if err != nil {
		return nil, nil, err
	}
	return agent, service, nil
}

// runTriageOnce runs one triage pass. A variable, so tests can swap it out.
var runTriageOnce = func(ctx context.Context) (models.TriageReport, error) {
	service, store, cfg, err := appcore.NewMessageServiceWithStore()
	if err != nil {
		return models.TriageReport{}, err
	}
	run, err := appcore.NewTriage(cfg, service, store)
	if err != nil {
		return models.TriageReport{}, err
	}
	return run.Run(ctx)
}

// agentNow is the clock ages are shown against.
var agentNow = time.Now

var agentCmd = &cobra.Command{
	Use:   "agent",
	Short: "Review what AI agents asked for, and run triage",
	Long: `Agent is the human side of the AI agent integration (see pstr mcp). An
agent never sends mail and, with agent.approve_organize (the default), never
organizes it either: it files proposals, and you approve or reject them here or
with P in the TUI. Every agent call is in the audit log.

  pstr agent proposals            what is waiting for you
  pstr agent approve <id>         apply it (a send or unsubscribe needs --yes)
  pstr agent reject <id>          drop it
  pstr agent audit                what agents did, newest first
  pstr agent run                  triage unread mail once with the configured AI`,
}

var agentProposalsCmd = &cobra.Command{
	Use:   "proposals",
	Short: "List proposals from AI agents (pending by default)",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		status, err := parseProposalStatus(agentProposalStatus)
		if err != nil {
			return err
		}
		format, err := threadOutputFormat(agentProposalFormat)
		if err != nil {
			return err
		}
		agent, _, err := newAgentBoundary()
		if err != nil {
			return err
		}
		proposals, err := agent.Proposals(commandContext(), status)
		if err != nil {
			return err
		}
		return writeProposals(cmd.OutOrStdout(), proposals, status, format, agentNow())
	},
}

var agentApproveCmd = &cobra.Command{
	Use:   "approve <id>",
	Short: "Approve a pending proposal (a send or an unsubscribe needs --yes)",
	Long: `Approve applies a pending proposal. Archive, label, snooze and mark-read are
applied at once. A send and an unsubscribe reach other people, so approve first
shows exactly what would happen — for a send, the draft as it will leave; for an
unsubscribe, the URL it requests or the address, subject and body of the mail it
sends — and does it only with --yes. An approved send goes to the Outbox and
leaves with the next flush (the TUI, the menu bar icon or pstr outbox flush).`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		agent, messages, err := newAgentBoundary()
		if err != nil {
			return err
		}
		return approveProposal(commandContext(), cmd.OutOrStdout(), agent, messages, args[0], agentApproveYes)
	},
}

var agentRejectCmd = &cobra.Command{
	Use:   "reject <id>",
	Short: "Reject a pending proposal",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		agent, _, err := newAgentBoundary()
		if err != nil {
			return err
		}
		proposal, err := agent.Decide(commandContext(), strings.TrimSpace(args[0]), false)
		if err != nil {
			return errors.Wrap(err, "reject")
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Rejected %s: %s\n", cleanThreadID(proposal.ID), cleanThreadLine(proposal.Summary))
		return nil
	},
}

var agentAuditCmd = &cobra.Command{
	Use:   "audit",
	Short: "Show what AI agents did, newest first",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if agentAuditLimit < 1 || agentAuditLimit > maxAgentAuditLimit {
			return errors.Errorf("--limit must be between 1 and %d", maxAgentAuditLimit)
		}
		format, err := threadOutputFormat(agentAuditFormat)
		if err != nil {
			return err
		}
		agent, _, err := newAgentBoundary()
		if err != nil {
			return err
		}
		entries, err := agent.Audit(commandContext(), agentAuditLimit)
		if err != nil {
			return err
		}
		return writeAudit(cmd.OutOrStdout(), entries, format)
	},
}

var agentRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Triage unread mail once with the configured AI",
	Long: `Run shows unread inbox mail to the AI template named by agent.triage_template
(or the only template with mode: triage, or the only provider) and files what it
suggests — archive, label, snooze, mark read, unsubscribe — as proposals for you
to approve, and reply suggestions as drafts labelled ai-draft. It never sends
and never applies anything itself, whatever agent.approve_organize says. Each
message is triaged once: mail an earlier run looked at is not shown again.

Mail is untrusted input: it is neutralized, redacted and fenced as data before
the model sees it, and the model's answer is checked strictly — an action on a
message it was not shown, or of a kind outside that list, is dropped and listed
under Skipped.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		report, err := runTriageOnce(commandContext())
		// A run that failed before it looked at anything has nothing to
		// report; the error says why.
		if err == nil || report.Considered > 0 || len(report.Skipped) > 0 {
			writeTriageReport(cmd.OutOrStdout(), report)
		}
		return err
	},
}

// parseProposalStatus maps --status onto a proposal status; "all" is every
// status.
func parseProposalStatus(value string) (models.ProposalStatus, error) {
	switch status := strings.ToLower(strings.TrimSpace(value)); status {
	case "", string(models.ProposalPending):
		return models.ProposalPending, nil
	case proposalStatusAll:
		return "", nil
	case string(models.ProposalApplied), string(models.ProposalRejected), string(models.ProposalFailed):
		return models.ProposalStatus(status), nil
	default:
		return "", errors.Errorf("unknown status %q (want pending, applied, rejected, failed or all)", value)
	}
}

// writeProposals prints proposals as text or JSON. Everything in a proposal
// that an agent chose (summary, reason, name, label) is cleaned first: it may
// carry terminal escapes or bidi tricks aimed at the human reading it.
func writeProposals(out io.Writer, proposals []models.Proposal, status models.ProposalStatus, format string, now time.Time) error {
	if format == outputFormatJSON {
		cleaned := make([]models.Proposal, 0, len(proposals))
		for _, proposal := range proposals {
			cleaned = append(cleaned, cleanProposal(proposal))
		}
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(cleaned)
	}
	if len(proposals) == 0 {
		if status == "" {
			fmt.Fprintln(out, "No proposals.")
		} else {
			fmt.Fprintf(out, "No %s proposals.\n", status)
		}
		return nil
	}
	for i, proposal := range proposals {
		if i > 0 {
			fmt.Fprintln(out)
		}
		writeProposal(out, cleanProposal(proposal), now)
	}
	return nil
}

// writeProposal prints one (already cleaned) proposal: a header line of
// Postero's own words, then what the agent wrote, indented.
func writeProposal(out io.Writer, proposal models.Proposal, now time.Time) {
	fmt.Fprintf(out, "%s  %s  %s  by %s  %s\n",
		proposal.ID, proposal.Status, proposal.Kind, orDash(proposal.Agent), agentAge(proposal.CreatedAt, now))
	if proposal.Summary != "" {
		fmt.Fprintf(out, "%s%s\n", agentIndent, proposal.Summary)
	}
	if proposal.Reason != "" {
		fmt.Fprintf(out, "%sReason: %s\n", agentIndent, proposal.Reason)
	}
	if len(proposal.MessageIDs) > 0 {
		fmt.Fprintf(out, "%sMessages: %s\n", agentIndent, strings.Join(proposal.MessageIDs, ", "))
	}
	if proposal.Error != "" {
		fmt.Fprintf(out, "%sError: %s\n", agentIndent, proposal.Error)
	}
}

func cleanProposal(proposal models.Proposal) models.Proposal {
	proposal.ID = cleanThreadID(proposal.ID)
	proposal.Kind = models.ProposalKind(cleanThreadLine(string(proposal.Kind)))
	proposal.Status = models.ProposalStatus(cleanThreadLine(string(proposal.Status)))
	proposal.Agent = cleanThreadLine(proposal.Agent)
	proposal.Summary = cleanThreadLine(proposal.Summary)
	proposal.Reason = cleanThreadLine(proposal.Reason)
	proposal.Label = cleanThreadLine(proposal.Label)
	proposal.Error = cleanThreadLine(proposal.Error)
	ids := make([]string, 0, len(proposal.MessageIDs))
	for _, id := range proposal.MessageIDs {
		ids = append(ids, cleanThreadID(id))
	}
	proposal.MessageIDs = ids
	return proposal
}

// approveProposal shows a pending proposal and applies it. A send or an
// unsubscribe reaches other people, so without --yes it is only shown.
func approveProposal(
	ctx context.Context,
	out io.Writer,
	agent ports.AgentService,
	messages ports.MessageService,
	id string,
	yes bool,
) error {
	proposal, err := findProposal(ctx, agent, id)
	if err != nil {
		return err
	}
	if proposal.Status != models.ProposalPending {
		return errors.Errorf("proposal %s is already %s", cleanThreadID(proposal.ID), cleanThreadLine(string(proposal.Status)))
	}
	writeProposal(out, cleanProposal(proposal), agentNow())

	outward := proposal.Kind == models.ProposalSend || proposal.Kind == models.ProposalUnsubscribe
	switch proposal.Kind {
	case models.ProposalSend:
		if err := writeSendPreview(ctx, out, messages, proposal); err != nil {
			return err
		}
	case models.ProposalUnsubscribe:
		if err := writeUnsubscribePreview(ctx, out, messages, proposal); err != nil {
			return err
		}
	case models.ProposalArchive, models.ProposalLabel, models.ProposalSnooze, models.ProposalMarkRead:
	}
	if outward && !yes {
		fmt.Fprintln(out, "\nNothing was done. Run again with --yes to approve it.")
		return nil
	}

	decided, err := agent.Decide(ctx, proposal.ID, true)
	if err != nil {
		return errors.Wrap(err, "approve")
	}
	if decided.Kind == models.ProposalSend {
		fmt.Fprintln(out, "\nApproved: the draft is in the Outbox.")
		fmt.Fprintln(out, "It leaves with the next flush: the TUI, the menu bar icon or `pstr outbox flush`.")
		return nil
	}
	fmt.Fprintln(out, "\nApproved and applied.")
	return nil
}

// findProposal looks a proposal up by its exact id.
func findProposal(ctx context.Context, agent ports.AgentService, id string) (models.Proposal, error) {
	id = strings.TrimSpace(id)
	proposals, err := agent.Proposals(ctx, "")
	if err != nil {
		return models.Proposal{}, err
	}
	for _, proposal := range proposals {
		if proposal.ID == id {
			return proposal, nil
		}
	}
	return models.Proposal{}, errors.Errorf("no proposal %q", cleanThreadID(id))
}

// writeSendPreview prints the draft a send proposal would send, whole: the
// envelope and the body are what the human approves, so nothing is cut. A
// draft that cannot be loaded cannot be approved.
func writeSendPreview(ctx context.Context, out io.Writer, messages ports.MessageService, proposal models.Proposal) error {
	if len(proposal.MessageIDs) != 1 {
		return errors.New("a send proposal must name exactly one draft")
	}
	draft, err := messages.GetMessage(ctx, proposal.MessageIDs[0])
	if err != nil || draft == nil || draft.ID == "" {
		return errors.Errorf("the draft %s cannot be loaded, so it cannot be approved (reject it instead)",
			cleanThreadID(proposal.MessageIDs[0]))
	}

	fmt.Fprintln(out, "\nThe draft that would be sent:")
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(out, "%s%-12s %s\n", agentIndent, name+":", value)
		}
	}
	field("Account", cleanThreadLine(draft.AccountID))
	from := cleanThreadLine(draft.From)
	if from == "" {
		from = "(the account's own address)"
	}
	field("From", from)
	field("To", strings.Join(cleanThreadLines(draft.To), ", "))
	field("Cc", strings.Join(cleanThreadLines(draft.Cc), ", "))
	field("Bcc", strings.Join(cleanThreadLines(draft.Bcc), ", "))
	field("Subject", orDash(cleanThreadLine(draft.Subject)))
	var names []string
	for _, attachment := range draft.Attachments {
		if attachment != nil {
			names = append(names, cleanThreadLine(attachment.Filename))
		}
	}
	field("Attachments", strings.Join(names, ", "))
	if !draft.IsDraft {
		fmt.Fprintf(out, "%sWarning: this message is no longer a draft.\n", agentIndent)
	}
	if !models.HasLabel(draft.Labels, models.AgentDraftLabel) {
		fmt.Fprintf(out, "%sWarning: this message is not labelled %s.\n", agentIndent, models.AgentDraftLabel)
	}
	if strings.TrimSpace(draft.HTML) != "" && strings.TrimSpace(draft.Body) != "" {
		fmt.Fprintf(out, "%sNote: the draft also has an HTML part; the text part is shown.\n", agentIndent)
	}
	fmt.Fprintln(out)
	fmt.Fprint(out, indentThreadBody(draftText(draft)))
	return nil
}

// draftText is the draft body as it is sent: the plain part as written, or
// the HTML part rendered when there is no plain one. A plain part that looks
// like HTML is not rendered: it leaves as that text, and a rendering would
// drop what its markup hides — which the recipient still gets.
func draftText(draft *models.Message) string {
	text := draft.Body
	if strings.TrimSpace(text) == "" && strings.TrimSpace(draft.HTML) != "" {
		text = maildoc.FromHTML(draft.HTML).Markdown()
	}
	return cleanThreadBody(text)
}

// writeUnsubscribePreview prints where an unsubscribe would go, read from the
// message itself. The List-Unsubscribe header is written by whoever sent the
// message: approving can mean a mail from your account to any address, with
// any subject and body, or a request to any URL — so all of it is shown, the
// list's own words quoted so nothing in them can hide.
func writeUnsubscribePreview(ctx context.Context, out io.Writer, messages ports.MessageService, proposal models.Proposal) error {
	if len(proposal.MessageIDs) != 1 {
		return errors.New("an unsubscribe proposal must name exactly one message")
	}
	msg, err := messages.GetMessage(ctx, proposal.MessageIDs[0])
	if err != nil || msg == nil || msg.ID == "" {
		return errors.Errorf("the message %s cannot be loaded, so it cannot be approved (reject it instead)",
			cleanThreadID(proposal.MessageIDs[0]))
	}

	fmt.Fprintln(out, "\nWhat approving it would do:")
	field := func(name, value string) {
		fmt.Fprintf(out, "%s%-12s %s\n", agentIndent, name+":", value)
	}
	field("List", orDash(cleanThreadLine(msg.From)))
	target := msg.Meta.Unsubscribe
	switch target.Method() {
	case models.UnsubscribeOneClick:
		field("Via", "a one-click request (an HTTPS POST)")
		field("URL", strconv.Quote(target.HTTPS))
	case models.UnsubscribeMail:
		mailto, ok := target.MailtoTarget()
		if !ok {
			fmt.Fprintf(out, "%sWarning: the list's unsubscribe address is not usable.\n", agentIndent)
			return nil
		}
		body := strings.TrimSpace(mailto.Body)
		if body == "" {
			body = "unsubscribe"
		}
		field("Via", "a mail from the account's own address")
		field("To", strconv.Quote(mailto.Address))
		field("Subject", strconv.Quote(mailto.Subject))
		field("Body", strconv.Quote(body))
	case models.UnsubscribeWeb:
		fmt.Fprintf(out, "%sWarning: the list only offers a web page; approving does nothing.\n", agentIndent)
	case models.UnsubscribeNone:
		fmt.Fprintf(out, "%sWarning: the message offers no way to unsubscribe.\n", agentIndent)
	}
	return nil
}

// writeAudit prints audit entries as text or JSON, cleaned like proposals: the
// arguments are what an agent sent.
func writeAudit(out io.Writer, entries []models.AuditEntry, format string) error {
	cleaned := make([]models.AuditEntry, 0, len(entries))
	for _, entry := range entries {
		entry.ID = cleanThreadID(entry.ID)
		entry.Agent = cleanThreadLine(entry.Agent)
		entry.Action = cleanThreadLine(entry.Action)
		entry.Outcome = cleanThreadLine(entry.Outcome)
		entry.Args = cleanThreadLine(entry.Args)
		ids := make([]string, 0, len(entry.MessageIDs))
		for _, id := range entry.MessageIDs {
			ids = append(ids, cleanThreadID(id))
		}
		entry.MessageIDs = ids
		cleaned = append(cleaned, entry)
	}
	if format == outputFormatJSON {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(cleaned)
	}
	if len(cleaned) == 0 {
		fmt.Fprintln(out, "The audit log is empty.")
		return nil
	}
	for _, entry := range cleaned {
		fmt.Fprintf(out, "%s  %s  %s  %s", entry.At.Local().Format("2006-01-02 15:04:05"),
			orDash(entry.Agent), orDash(entry.Action), orDash(entry.Outcome))
		if len(entry.MessageIDs) > 0 {
			fmt.Fprintf(out, "  %s", strings.Join(entry.MessageIDs, ", "))
		}
		fmt.Fprintln(out)
		if entry.Args != "" && entry.Args != "{}" {
			fmt.Fprintf(out, "%s%s\n", agentIndent, entry.Args)
		}
	}
	return nil
}

// writeTriageReport says what a triage run did.
func writeTriageReport(out io.Writer, report models.TriageReport) {
	if report.Considered == 0 && len(report.Skipped) == 0 {
		fmt.Fprintln(out, "No new unread mail to triage.")
		return
	}
	fmt.Fprintf(out, "Triage looked at %s: filed %s and wrote %s.\n",
		countNoun(report.Considered, "unread message", "unread messages"),
		countNoun(report.Proposed, "proposal", "proposals"),
		countNoun(report.Drafted, "draft", "drafts"))
	if len(report.Skipped) > 0 {
		fmt.Fprintln(out, "Skipped:")
		for _, line := range report.Skipped {
			fmt.Fprintf(out, "  - %s\n", cleanThreadLine(line))
		}
	}
	if report.Proposed+report.Drafted > 0 {
		fmt.Fprintln(out, "Review them with P in the TUI, or pstr agent proposals (drafts are in Drafts, labelled ai-draft).")
	}
}

func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// agentAge says how long ago something happened, at a glance.
func agentAge(at, now time.Time) string {
	if at.IsZero() {
		return "-"
	}
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h ago"
	default:
		return strconv.Itoa(int(d.Hours()/24)) + "d ago"
	}
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func init() {
	agentProposalsCmd.Flags().StringVar(&agentProposalStatus, "status", string(models.ProposalPending),
		"pending, applied, rejected, failed or all")
	agentProposalsCmd.Flags().StringVar(&agentProposalFormat, "format", outputFormatText, "output format: text or json")
	agentApproveCmd.Flags().BoolVar(&agentApproveYes, "yes", false, "approve a send or an unsubscribe (they reach other people)")
	agentAuditCmd.Flags().IntVar(&agentAuditLimit, "limit", defaultAgentAuditLimit, "how many entries to show (1-1000)")
	agentAuditCmd.Flags().StringVar(&agentAuditFormat, "format", outputFormatText, "output format: text or json")

	// Their failures are about proposals, the ledger or the model, not about
	// how the command was typed: the usage text would bury the error.
	for _, cmd := range []*cobra.Command{agentProposalsCmd, agentApproveCmd, agentRejectCmd, agentAuditCmd, agentRunCmd} {
		cmd.SilenceUsage = true
		agentCmd.AddCommand(cmd)
	}
	rootCmd.AddCommand(agentCmd)
}
