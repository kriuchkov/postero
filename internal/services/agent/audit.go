package agent

import (
	"context"
	"encoding/json"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
)

// Audit outcomes.
const (
	outcomeOK     = "ok"
	outcomeDenied = "denied"
	outcomeError  = "error"
)

const (
	// argRunes bounds one string argument in the audit log: enough to tell
	// what was asked, not a second copy of every draft.
	argRunes          = 200
	defaultAuditLimit = 50
	maxAuditLimit     = 1000
	// humanDecider names who decided a proposal when the context names no
	// one: Decide is for humans only.
	humanDecider = "human"
	// defaultCaller is what models.AgentCaller returns for an unnamed caller.
	defaultCaller = "agent"
)

// Audit arguments, one shape per action. Strings are clipped before they are
// stored.
type (
	searchArgs struct {
		Text       string `json:"text,omitempty"`
		Mailbox    string `json:"mailbox,omitempty"`
		AccountID  string `json:"account,omitempty"`
		UnreadOnly bool   `json:"unread_only,omitempty"`
		Limit      int    `json:"limit,omitempty"`
	}
	idArgs struct {
		ID string `json:"id"`
	}
	draftArgs struct {
		ID        string   `json:"id,omitempty"`
		ReplyToID string   `json:"reply_to,omitempty"`
		ReplyAll  bool     `json:"reply_all,omitempty"`
		To        []string `json:"to,omitempty"`
		Cc        []string `json:"cc,omitempty"`
		Subject   string   `json:"subject,omitempty"`
		Body      string   `json:"body,omitempty"`
	}
	organizeArgs struct {
		Kind       string    `json:"kind"`
		MessageIDs []string  `json:"message_ids,omitempty"`
		Label      string    `json:"label,omitempty"`
		Until      time.Time `json:"until,omitzero"`
		Reason     string    `json:"reason,omitempty"`
	}
	sendArgs struct {
		DraftID string `json:"draft_id"`
		Reason  string `json:"reason,omitempty"`
	}
	decideArgs struct {
		ProposalID string `json:"proposal_id"`
		Approve    bool   `json:"approve"`
	}
	refusalArgs struct {
		Reason string `json:"reason"`
	}
)

// Proposals lists proposals with the status (all when empty), newest first.
func (s *Service) Proposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	switch status {
	case "", models.ProposalPending, models.ProposalApplied, models.ProposalRejected, models.ProposalFailed:
	default:
		return nil, invalid("unknown proposal status %q", clip(string(status)))
	}
	proposals, err := s.ledger.ListProposals(ctx, status)
	if err != nil {
		return nil, errors.Wrap(err, "list proposals")
	}
	return proposals, nil
}

// Audit lists the most recent audit entries first.
func (s *Service) Audit(ctx context.Context, limit int) ([]models.AuditEntry, error) {
	switch {
	case limit <= 0:
		limit = defaultAuditLimit
	case limit > maxAuditLimit:
		limit = maxAuditLimit
	}
	entries, err := s.ledger.ListAudit(ctx, limit)
	if err != nil {
		return nil, errors.Wrap(err, "list audit")
	}
	return entries, nil
}

// Refused records a request the adapter in front of the service turned down
// (see ports.AgentService). It is logged as denied.
func (s *Service) Refused(ctx context.Context, action, reason string) {
	s.record(ctx, clip(action), refusalArgs{Reason: clip(reason)}, nil, ErrNotAllowed)
}

// record appends an audit entry for a call made by the agent in ctx.
func (s *Service) record(ctx context.Context, action string, args any, ids []string, err error) {
	s.recordAs(ctx, models.AgentCaller(ctx), action, args, ids, err)
}

// recordAs appends an audit entry. It is written even when the call's own
// context was cancelled, and a failure to write it does not undo or fail the
// call it describes — the call already happened.
func (s *Service) recordAs(ctx context.Context, who, action string, args any, ids []string, err error) {
	entry := models.AuditEntry{
		ID:         newID("audit"),
		At:         s.now(),
		Agent:      who,
		Action:     action,
		Args:       compactArgs(args),
		Outcome:    outcome(err),
		MessageIDs: ids,
	}
	_ = s.ledger.AppendAudit(context.WithoutCancel(ctx), entry)
}

func outcome(err error) string {
	switch {
	case err == nil:
		return outcomeOK
	case errors.Is(err, ErrNotAllowed), errors.Is(err, ErrRateLimited):
		return outcomeDenied
	default:
		return outcomeError
	}
}

func compactArgs(args any) string {
	data, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(data)
}

// clip bounds a string argument for the audit log.
func clip(value string) string {
	text, cut := truncateRunes(value, argRunes)
	if cut {
		return text + "…"
	}
	return text
}

func clipAll(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, clip(value))
	}
	return out
}

// decider names who decided a proposal: the caller in ctx when one is named,
// else a human.
func decider(ctx context.Context) string {
	if who := models.AgentCaller(ctx); who != defaultCaller {
		return who
	}
	return humanDecider
}
