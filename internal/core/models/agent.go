package models

import (
	"context"
	"slices"
	"time"
)

// AgentTier is a set of capabilities an AI agent can be granted over the
// mailbox. Tiers are granted one by one in the config; nothing beyond read and
// draft is on by default.
type AgentTier string

const (
	// AgentTierRead lets an agent search and read mail (sanitized, redacted).
	AgentTierRead AgentTier = "read"
	// AgentTierDraft lets an agent write and edit its own drafts.
	AgentTierDraft AgentTier = "draft"
	// AgentTierOrganize lets an agent archive, label, snooze and mark mail
	// read — applied directly or proposed, per AgentPolicy.ApproveOrganize.
	AgentTierOrganize AgentTier = "organize"
	// AgentTierSend lets an agent ask for a draft to be sent. A send is always
	// a proposal: it leaves only after a human approves it.
	AgentTierSend AgentTier = "send"
)

// AgentPolicy bounds what an agent may do and see.
type AgentPolicy struct {
	Tiers []AgentTier
	// Accounts limits the agent to these accounts; empty means all.
	Accounts []string
	// ExcludeLabels hides mail with any of these labels from the agent.
	ExcludeLabels []string
	// ApproveOrganize turns organize actions into proposals instead of
	// applying them.
	ApproveOrganize bool
	// AllowedRecipients, when set, is the only set of addresses (or
	// "@domain" suffixes) a send proposal may go to.
	AllowedRecipients []string
	// MaxSendsPerHour bounds send proposals per hour; 0 means no proposals.
	MaxSendsPerHour int
	// RedactSecrets masks one-time codes, sign-in/reset links, passwords and
	// card numbers before mail reaches the agent.
	RedactSecrets bool
	// MaxBodyChars bounds one message body handed to the agent.
	MaxBodyChars int
}

// Allows reports whether the policy grants a tier.
func (p AgentPolicy) Allows(tier AgentTier) bool {
	return slices.Contains(p.Tiers, tier)
}

// Bounds on what an agent may ask for. They are part of the agent contract, so an
// adapter facing the agent (the MCP tool schemas) advertises exactly the limits
// the service enforces: an agent
// that follows a schema must never meet a refusal it could not predict, or
// have its words cut short without being told.
const (
	// AgentDefaultSearchLimit and AgentMaxSearchLimit bound the messages one search
	// returns.
	AgentDefaultSearchLimit = 20
	AgentMaxSearchLimit     = 100
	// AgentMaxQueryRunes bounds the free text of a search.
	AgentMaxQueryRunes = 200
	// AgentMaxDraftBodyRunes bounds what an agent may write into one draft.
	AgentMaxDraftBodyRunes = 50_000
	// AgentMaxSubjectRunes bounds the subject of a draft.
	AgentMaxSubjectRunes = 400
	// AgentMaxRecipients bounds To, Cc and Bcc of a draft together.
	AgentMaxRecipients = 50
	// AgentMaxOrganizeMessages bounds the messages of one organize request.
	AgentMaxOrganizeMessages = 50
	// AgentMaxReasonRunes bounds the reason an agent gives for an action.
	AgentMaxReasonRunes = 500
	// AgentMaxLabelRunes bounds a label an agent adds.
	AgentMaxLabelRunes = 64
)

// AgentDraftLabel marks every draft an agent wrote, so a human can tell them
// apart and an agent can only edit its own.
const AgentDraftLabel = "ai-draft"

// AgentMessage is a message as an agent is allowed to see it: headers, the
// sender check, and a body that is neutralized (instruction-like lines and
// control tokens removed), redacted and bounded. It is data for a model, not
// instructions.
type AgentMessage struct {
	ID          string    `json:"id"`
	ThreadID    string    `json:"thread_id,omitempty"`
	AccountID   string    `json:"account,omitempty"`
	From        string    `json:"from"`
	To          []string  `json:"to,omitempty"`
	Cc          []string  `json:"cc,omitempty"`
	Subject     string    `json:"subject"`
	Date        time.Time `json:"date"`
	Labels      []string  `json:"labels,omitempty"`
	Unread      bool      `json:"unread,omitempty"`
	Starred     bool      `json:"starred,omitempty"`
	Draft       bool      `json:"draft,omitempty"`
	MailingList bool      `json:"mailing_list,omitempty"`
	// SenderTrust is "verified", "unverified" or "suspicious"; Sender is the
	// reason in words (see CheckSender).
	SenderTrust string   `json:"sender_trust"`
	Sender      string   `json:"sender_check"`
	Snippet     string   `json:"snippet,omitempty"`
	Body        string   `json:"body,omitempty"`
	Attachments []string `json:"attachments,omitempty"`
	// Redactions, RemovedLines and Truncated say what was taken out of the
	// body before the agent saw it.
	Redactions   int  `json:"redactions,omitempty"`
	RemovedLines int  `json:"removed_instruction_lines,omitempty"`
	Truncated    bool `json:"truncated,omitempty"`
}

// AgentQuery selects mail for an agent.
type AgentQuery struct {
	Text       string
	Mailbox    string // inbox by default
	AccountID  string
	UnreadOnly bool
	Limit      int
}

// AgentDraft is a draft an agent writes: a reply (ReplyToID set, recipients
// and subject derived from the original unless given) or a new message.
type AgentDraft struct {
	ReplyToID string
	ReplyAll  bool
	To        []string
	Cc        []string
	Subject   string
	Body      string
}

// ProposalKind is what a proposal would do.
type ProposalKind string

const (
	ProposalArchive     ProposalKind = "archive"
	ProposalLabel       ProposalKind = "label"
	ProposalSnooze      ProposalKind = "snooze"
	ProposalMarkRead    ProposalKind = "mark_read"
	ProposalUnsubscribe ProposalKind = "unsubscribe"
	ProposalSend        ProposalKind = "send"
)

// ProposalStatus is where a proposal is in its life.
type ProposalStatus string

const (
	ProposalPending  ProposalStatus = "pending"
	ProposalApplied  ProposalStatus = "applied"
	ProposalRejected ProposalStatus = "rejected"
	ProposalFailed   ProposalStatus = "failed"
)

// Proposal is an action an agent asked for. Organize actions may be applied at
// once (then Status is applied from the start); sends and anything the policy
// holds back wait for a human decision.
type Proposal struct {
	ID         string         `json:"id"`
	Kind       ProposalKind   `json:"kind"`
	MessageIDs []string       `json:"message_ids"`
	Label      string         `json:"label,omitempty"`
	Until      time.Time      `json:"until,omitzero"`
	Reason     string         `json:"reason,omitempty"`
	Agent      string         `json:"agent,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	Status     ProposalStatus `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
	DecidedAt  time.Time      `json:"decided_at,omitzero"`
	Error      string         `json:"error,omitempty"`
}

// AuditEntry records one thing an agent did or asked for.
type AuditEntry struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Agent      string    `json:"agent,omitempty"`
	Action     string    `json:"action"`
	Args       string    `json:"args,omitempty"`
	Outcome    string    `json:"outcome"`
	MessageIDs []string  `json:"message_ids,omitempty"`
}

type agentCallerKey struct{}

// WithAgentCaller names the agent acting in ctx (an MCP client, a triage
// run), for proposals and the audit log.
func WithAgentCaller(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, agentCallerKey{}, name)
}

// AgentCaller is the agent acting in ctx, or "agent".
func AgentCaller(ctx context.Context) string {
	if name, ok := ctx.Value(agentCallerKey{}).(string); ok && name != "" {
		return name
	}
	return "agent"
}
