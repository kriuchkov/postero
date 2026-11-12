// Package triage runs an AI pass over new mail that only ever proposes.
//
// It reads unread inbox mail through the agent boundary (ports.AgentService),
// asks a model what to do with each message, and files whatever survives strict
// validation as proposals and ai-drafts for a human to approve. The model's
// output is treated as a suggestion shaped by attacker-controlled mail: every
// action is checked against the messages actually shown, a closed set of kinds
// and the agent policy before anything reaches the mailbox.
package triage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// CallerName names triage in proposals and the audit log.
	CallerName = "triage"
	// DefaultMaxMessages bounds one run when the settings leave it unset.
	DefaultMaxMessages = 20
	// maxMessagesCap bounds one run whatever the settings say: every message
	// is another stranger talking to the model, and the prompt has to fit a
	// context window.
	maxMessagesCap = 50
)

// Settings tune the model call and the size of one run. They are domain values:
// the composition root maps the configured AI template into them.
type Settings struct {
	Model string
	// SystemPrompt replaces the default persona. The security rules are
	// always appended; they cannot be configured away.
	SystemPrompt string
	Temperature  float64
	// MaxMessages bounds the messages one run shows the model (default 20,
	// never more than 50).
	MaxMessages int
}

// Service is the triage pass. It holds no mailbox access of its own: everything
// goes through the agent service, so the policy, redaction and audit log apply
// to triage exactly as they do to an MCP client.
type Service struct {
	agent    ports.AgentService
	provider ports.PromptCompletionProvider
	settings Settings
	now      func() time.Time
}

// NewService builds a triage pass over the agent boundary and one completion
// provider. The agent service should carry a policy with ApproveOrganize set:
// triage refuses to organize mail directly (see planActions).
func NewService(agent ports.AgentService, provider ports.PromptCompletionProvider, settings Settings) *Service {
	return &Service{agent: agent, provider: provider, settings: settings, now: time.Now}
}

// Run triages the unread inbox once. It never approves a proposal and never
// asks for a send: its only effects are pending proposals and ai-drafts.
//
// A model answer that is not the expected JSON fails the run; individual
// actions that fail validation are dropped and listed in TriageReport.Skipped.
func (s *Service) Run(ctx context.Context) (models.TriageReport, error) {
	report := models.TriageReport{}
	if s == nil || s.agent == nil {
		return report, errors.New("triage: agent service is not configured")
	}
	if s.provider == nil {
		return report, errors.New("triage: ai provider is not configured")
	}
	ctx = models.WithAgentCaller(ctx, CallerName)

	messages, err := s.collect(ctx, &report)
	if err != nil {
		return report, err
	}
	report.Considered = len(messages)
	if len(messages) == 0 {
		return report, nil
	}

	now := s.now()
	shown := aliasMessages(messages)
	prompt, err := renderPrompt(shown, now)
	if err != nil {
		return report, err
	}

	raw, err := s.provider.CompletePrompt(ctx, models.PromptCompletionRequest{
		Model:        strings.TrimSpace(s.settings.Model),
		SystemPrompt: systemPrompt(s.settings.SystemPrompt),
		Prompt:       prompt,
		Temperature:  s.settings.Temperature,
	})
	if err != nil {
		return report, errors.Wrap(err, "triage: complete prompt")
	}

	actions, err := parseResponse(raw)
	if err != nil {
		return report, err
	}

	plan, skipped := planActions(actions, shown, s.agent.Policy(), now)
	report.Skipped = append(report.Skipped, skipped...)

	for _, action := range plan {
		if err := s.execute(ctx, action, &report); err != nil {
			return report, err
		}
	}
	return report, nil
}

// collect fetches the unread inbox and reads each message in full. A message
// that cannot be read is reported and left out; only a cancelled context stops
// the run.
func (s *Service) collect(ctx context.Context, report *models.TriageReport) ([]models.AgentMessage, error) {
	limit := s.maxMessages()
	found, err := s.agent.Search(ctx, models.AgentQuery{
		Mailbox:    string(models.MailboxInbox),
		UnreadOnly: true,
		Limit:      limit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "triage: search unread inbox")
	}

	seen := make(map[string]bool, len(found))
	messages := make([]models.AgentMessage, 0, min(len(found), limit))
	for _, hit := range found {
		if len(messages) >= limit {
			break
		}
		id := strings.TrimSpace(hit.ID)
		// Drafts are the user's (or an agent's) own words, not new mail.
		if id == "" || seen[id] || hit.Draft {
			continue
		}
		seen[id] = true

		message, err := s.agent.Read(ctx, id)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, errors.Wrap(ctxErr, "triage: read message")
			}
			report.Skipped = append(report.Skipped, fmt.Sprintf("message %s: read failed: %v", quote(id), err))
			continue
		}
		if message.ID != id {
			report.Skipped = append(report.Skipped, fmt.Sprintf("message %s: read returned a different message", quote(id)))
			continue
		}
		if message.Draft {
			continue
		}
		messages = append(messages, message)
	}
	return messages, nil
}

// execute files one validated action. A failure the agent service reports is
// recorded and the run goes on; only a cancelled context stops it.
func (s *Service) execute(ctx context.Context, action plannedAction, report *models.TriageReport) error {
	if action.kind == kindDraftReply {
		_, err := s.agent.CreateDraft(ctx, models.AgentDraft{
			ReplyToID: action.messageID,
			Body:      action.replyBody,
		})
		if err != nil {
			return s.recordFailure(ctx, action, err, report)
		}
		report.Drafted++
		return nil
	}

	proposal, err := s.agent.Organize(ctx, models.Proposal{
		Kind:       action.proposal,
		MessageIDs: []string{action.messageID},
		Label:      action.label,
		Until:      action.until,
		Reason:     action.reason,
	})
	if err != nil {
		return s.recordFailure(ctx, action, err, report)
	}
	if proposal.Status == models.ProposalFailed || proposal.Status == models.ProposalRejected {
		report.Skipped = append(report.Skipped,
			fmt.Sprintf("%s on %s: %s: %s", action.kind, action.alias, proposal.Status, quote(proposal.Error)))
		return nil
	}
	report.Proposed++
	return nil
}

func (s *Service) recordFailure(ctx context.Context, action plannedAction, err error, report *models.TriageReport) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return errors.Wrapf(ctxErr, "triage: %s on %s", action.kind, action.alias)
	}
	report.Skipped = append(report.Skipped, fmt.Sprintf("%s on %s: %v", action.kind, action.alias, err))
	return nil
}

func (s *Service) maxMessages() int {
	limit := s.settings.MaxMessages
	if limit <= 0 {
		limit = DefaultMaxMessages
	}
	return min(limit, maxMessagesCap)
}
