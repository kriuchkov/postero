// Package agent implements what an AI agent may do with the mailbox: read
// sanitized mail, write its own drafts, organize, and ask for sends — all
// bounded by an AgentPolicy and recorded in an audit log.
//
// Mail is attacker-controlled input, and the agent reading it may hold tools.
// Every boundary here assumes the agent can be talked into anything a message
// asks for: it only ever sees neutralized, redacted text; it can only touch
// mail in scope; and it can never send — only ask a human to.
package agent

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// defaultMaxBodyChars bounds one body when the policy leaves it unset.
	defaultMaxBodyChars = 8000
	// A search pages past hidden mail to fill its result, minSearchPage
	// messages at a time and at most maxSearchPages pages, so a mailbox full of
	// excluded mail cannot turn one call into a full scan.
	minSearchPage  = 50
	maxSearchPages = 10
	// maxThreadMessages bounds one thread; the most recent messages are kept.
	maxThreadMessages = 100
)

var _ ports.AgentService = (*Service)(nil)

// Service implements ports.AgentService over the message service.
type Service struct {
	messages ports.MessageService
	ledger   ports.AgentLedger
	policy   models.AgentPolicy
	now      func() time.Time
	// sender resolves the address an account sends from; nil leaves From
	// empty.
	sender func(accountID string) string

	// sendMu serializes the steps that check the ledger or an agent draft and
	// then act on it (UpdateDraft, RequestSend, Decide, a mail unsubscribe), so
	// nothing changes between the check that allowed an action and the action.
	// It orders one process only; lockLedger adds the ledger's own lock for the
	// others.
	sendMu sync.Mutex
}

// LedgerLocker is implemented by ledgers that several processes share: the MCP
// server, the TUI, the CLI and the menu bar each build their own Service over
// the same ledger, so sendMu alone cannot stop two of them from approving one
// proposal twice or from both passing the send rate check. LockLedger blocks
// until this caller holds the ledger (or ctx ends) and returns the func that
// lets it go. It lives here rather than on ports.AgentLedger so a ledger
// without one (an in-memory test ledger) still works, ordered by sendMu.
type LedgerLocker interface {
	LockLedger(ctx context.Context) (func(), error)
}

// NewService binds the agent use cases to the mailbox, the ledger that keeps
// proposals and the audit log, and the policy that bounds them.
func NewService(messages ports.MessageService, ledger ports.AgentLedger, policy models.AgentPolicy) *Service {
	return &Service{messages: messages, ledger: ledger, policy: normalizePolicy(policy), now: time.Now}
}

// WithClock replaces the clock, for tests and for callers that must agree on
// "now" with another component (the outbox).
func (s *Service) WithClock(now func() time.Time) *Service {
	if now != nil {
		s.now = now
	}
	return s
}

// WithSender sets how the address an account sends from is found ("" is the
// default account). Agent drafts and unsubscribe mails carry it as From, so
// what leaves is what the human approved rather than whatever the transport
// falls back to — an SMTP login that is not an address, or nothing at all.
func (s *Service) WithSender(sender func(accountID string) string) *Service {
	s.sender = sender
	return s
}

// senderAddress is the From for mail written in an account, or "" when no
// resolver is set or it knows no address.
func (s *Service) senderAddress(accountID string) string {
	if s.sender == nil {
		return ""
	}
	return strings.TrimSpace(s.sender(accountID))
}

// lockLedger takes sendMu and, when the ledger has one, its cross-process
// lock, so a check and the write it allows are one step for every process
// sharing the ledger. The returned func releases both.
func (s *Service) lockLedger(ctx context.Context) (func(), error) {
	s.sendMu.Lock()
	locker, ok := s.ledger.(LedgerLocker)
	if !ok {
		return s.sendMu.Unlock, nil
	}
	unlock, err := locker.LockLedger(ctx)
	if err != nil {
		s.sendMu.Unlock()
		return nil, errors.Wrap(err, "lock agent ledger")
	}
	return func() {
		unlock()
		s.sendMu.Unlock()
	}, nil
}

// Policy returns the policy in force, with defaults filled in.
func (s *Service) Policy() models.AgentPolicy {
	policy := s.policy
	policy.Tiers = slices.Clone(s.policy.Tiers)
	policy.Accounts = slices.Clone(s.policy.Accounts)
	policy.ExcludeLabels = slices.Clone(s.policy.ExcludeLabels)
	policy.AllowedRecipients = slices.Clone(s.policy.AllowedRecipients)
	return policy
}

// normalizePolicy copies the policy (so the caller cannot widen it later
// through a shared slice) and fills in defaults.
func normalizePolicy(policy models.AgentPolicy) models.AgentPolicy {
	out := policy
	out.Tiers = slices.Clone(policy.Tiers)
	out.Accounts = trimmedNonEmpty(policy.Accounts)
	out.ExcludeLabels = trimmedNonEmpty(policy.ExcludeLabels)
	out.AllowedRecipients = trimmedNonEmpty(policy.AllowedRecipients)
	if out.MaxBodyChars <= 0 {
		out.MaxBodyChars = defaultMaxBodyChars
	}
	return out
}

func trimmedNonEmpty(values []string) []string {
	var out []string
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Search finds mail in scope. The default mailbox is the inbox; spam is only
// searched when asked for by name, and trash never.
func (s *Service) Search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error) {
	results, err := s.search(ctx, query)
	s.record(ctx, "search", searchArgs{
		Text:       clip(query.Text),
		Mailbox:    clip(query.Mailbox),
		AccountID:  clip(query.AccountID),
		UnreadOnly: query.UnreadOnly,
		Limit:      query.Limit,
	}, viewIDs(results), err)
	return results, err
}

// Read returns one message in scope with its sanitized body. Reading has no
// side effects: the message is not marked read.
func (s *Service) Read(ctx context.Context, id string) (models.AgentMessage, error) {
	result, err := s.read(ctx, id)
	s.record(ctx, "read", idArgs{ID: clip(id)}, nonEmpty(result.ID), err)
	return result, err
}

// Thread returns the conversation a message belongs to, oldest first, as far
// as it is in scope.
func (s *Service) Thread(ctx context.Context, id string) ([]models.AgentMessage, error) {
	results, err := s.thread(ctx, id)
	s.record(ctx, "thread", idArgs{ID: clip(id)}, viewIDs(results), err)
	return results, err
}

func (s *Service) search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error) {
	if err := s.require(models.AgentTierRead); err != nil {
		return nil, err
	}
	criteria, allowSpam, err := searchCriteria(query)
	if err != nil {
		return nil, err
	}
	limit := query.Limit
	switch {
	case limit <= 0:
		limit = models.AgentDefaultSearchLimit
	case limit > models.AgentMaxSearchLimit:
		limit = models.AgentMaxSearchLimit
	}

	var found []*models.Message
	seen := make(map[string]struct{})
	for _, account := range s.searchAccounts(query.AccountID) {
		criteria.AccountID = account
		batch, err := s.collectVisible(ctx, criteria, limit, allowSpam, seen)
		if err != nil {
			return nil, err
		}
		found = append(found, batch...)
	}
	slices.SortStableFunc(found, func(a, b *models.Message) int { return b.Date.Compare(a.Date) })
	if len(found) > limit {
		found = found[:limit]
	}

	results := make([]models.AgentMessage, 0, len(found))
	for _, msg := range found {
		results = append(results, s.view(msg, false))
	}
	return results, nil
}

// searchCriteria turns an agent query into storage criteria. Trash is refused
// outright; spam is excluded unless the spam mailbox itself was asked for.
func searchCriteria(query models.AgentQuery) (models.SearchCriteria, bool, error) {
	name := strings.TrimSpace(query.Mailbox)
	if name == "" {
		name = string(models.MailboxInbox)
	}
	mailbox, ok := models.ParseMailbox(name)
	if !ok {
		return models.SearchCriteria{}, false, invalid("unknown mailbox %q", clip(name))
	}
	if mailbox == models.MailboxTrash {
		return models.SearchCriteria{}, false, denied("the trash is not visible to agents")
	}

	criteria := mailbox.Criteria("")
	notDeleted, notSpam, unread := false, false, false
	criteria.IsDeleted = &notDeleted
	allowSpam := mailbox == models.MailboxSpam
	if !allowSpam {
		criteria.IsSpam = &notSpam
	}
	if query.UnreadOnly {
		criteria.IsRead = &unread
	}
	criteria.Query, _ = truncateRunes(strings.TrimSpace(query.Text), models.AgentMaxQueryRunes)
	return criteria, allowSpam, nil
}

// searchAccounts lists the accounts to search: the one asked for if it is in
// scope (none if it is not — an out-of-scope account looks like an empty one),
// else every allowed account, else all ("").
//
// Scope is checked without regard to case, but the store matches an account
// exactly, so an allowed account is searched under the policy's spelling of
// it, not the agent's: "Personal" asked for (or configured) must still find
// the mail of "personal".
func (s *Service) searchAccounts(requested string) []string {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		if len(s.policy.Accounts) == 0 {
			return []string{requested}
		}
		for _, allowed := range s.policy.Accounts {
			if strings.EqualFold(allowed, requested) {
				return []string{allowed}
			}
		}
		return nil
	}
	if len(s.policy.Accounts) > 0 {
		return s.policy.Accounts
	}
	return []string{""}
}

// collectVisible pages through a search until it has limit visible messages,
// skipping what the policy hides and hits the agent could not have seen (see
// matchesVisibleText).
func (s *Service) collectVisible(
	ctx context.Context,
	criteria models.SearchCriteria,
	limit int,
	allowSpam bool,
	seen map[string]struct{},
) ([]*models.Message, error) {
	var out []*models.Message
	pageSize := max(limit, minSearchPage)
	for page := range maxSearchPages {
		criteria.Limit, criteria.Offset = pageSize, page*pageSize
		batch, err := s.messages.SearchMessages(ctx, criteria)
		if err != nil {
			return nil, errors.Wrap(err, "search messages")
		}
		for _, msg := range batch {
			if msg == nil || !s.visible(msg) || (msg.IsSpam && !allowSpam) {
				continue
			}
			if _, dup := seen[msg.ID]; dup {
				continue
			}
			if criteria.Query != "" && !s.matchesVisibleText(msg, criteria.Query) {
				continue
			}
			seen[msg.ID] = struct{}{}
			out = append(out, msg)
			if len(out) == limit {
				return out, nil
			}
		}
		if len(batch) < pageSize {
			break
		}
	}
	return out, nil
}

// matchesVisibleText re-checks a search hit against the message as the agent
// sees it. The store matches the query against raw subjects and bodies — one-
// time codes, passwords and link tokens that redaction hides, text the sender
// hid in HTML, the part past the body bound — and treats % and _ as wildcards.
// Were its hits returned as they are, the result set itself would answer "does
// the hidden code start with 4?", one guess per search. A hit is kept only
// when the query appears in the sanitized headers and body, so what a search
// finds never depends on anything the agent was not shown.
func (s *Service) matchesVisibleText(msg *models.Message, query string) bool {
	needle := searchFold(query)
	if needle == "" {
		return true
	}
	fields := []string{s.sanitizeHeader(msg.Subject).text, senderText(msg.From), s.sanitizeBody(msg).text}
	fields = append(fields, headerList(msg.To)...)
	for _, field := range fields {
		if strings.Contains(searchFold(field), needle) {
			return true
		}
	}
	return false
}

// searchFold makes text comparable for a search: lower case, one space for
// every run of whitespace, and no Markdown emphasis markers, which the reader's
// rendering of an HTML body adds around words the store saw bare.
func searchFold(text string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(text, "*", ""))), " ")
}

func (s *Service) read(ctx context.Context, id string) (models.AgentMessage, error) {
	if err := s.require(models.AgentTierRead); err != nil {
		return models.AgentMessage{}, err
	}
	msg, err := s.fetchVisible(ctx, id)
	if err != nil {
		return models.AgentMessage{}, err
	}
	return s.view(msg, true), nil
}

func (s *Service) thread(ctx context.Context, id string) ([]models.AgentMessage, error) {
	if err := s.require(models.AgentTierRead); err != nil {
		return nil, err
	}
	anchor, err := s.fetchVisible(ctx, id)
	if err != nil {
		return nil, err
	}
	members := []*models.Message{anchor}
	if anchor.ThreadID != "" {
		siblings, err := s.threadSiblings(ctx, anchor)
		if err != nil {
			return nil, err
		}
		members = append(members, siblings...)
	}
	slices.SortStableFunc(members, func(a, b *models.Message) int {
		if order := a.Date.Compare(b.Date); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(members) > maxThreadMessages {
		members = members[len(members)-maxThreadMessages:]
	}

	results := make([]models.AgentMessage, 0, len(members))
	for _, msg := range members {
		results = append(results, s.view(msg, true))
	}
	return results, nil
}

// threadSiblings loads the other messages of the anchor's thread that are in
// scope. Spam in a thread stays hidden unless the anchor is spam itself.
func (s *Service) threadSiblings(ctx context.Context, anchor *models.Message) ([]*models.Message, error) {
	notDeleted := false
	summaries, err := s.messages.SearchMessages(ctx, models.SearchCriteria{
		ThreadID:  anchor.ThreadID,
		IsDeleted: &notDeleted,
		Limit:     2 * maxThreadMessages,
	})
	if err != nil {
		return nil, errors.Wrap(err, "search thread")
	}
	var siblings []*models.Message
	for _, summary := range summaries {
		if summary == nil || summary.ID == anchor.ID || summary.ThreadID != anchor.ThreadID {
			continue
		}
		// A search returns summaries (no attachments); the full message is
		// what the agent reads, and it is checked for scope again.
		msg, err := s.messages.GetMessage(ctx, summary.ID)
		if err != nil || msg == nil || !s.visible(msg) || (msg.IsSpam && !anchor.IsSpam) {
			continue
		}
		siblings = append(siblings, msg)
	}
	return siblings, nil
}

// fetchVisible loads a message the agent may see. A message out of scope and
// one that does not exist give the very same error, so an agent cannot probe
// for mail it is not allowed to see.
func (s *Service) fetchVisible(ctx context.Context, id string) (*models.Message, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg, err := s.messages.GetMessage(ctx, id)
	if err != nil && ctx.Err() != nil {
		return nil, errors.Wrap(ctx.Err(), "get message")
	}
	if err != nil || msg == nil || !s.visible(msg) {
		return nil, coreerrors.MessageNotFound(id)
	}
	return msg, nil
}

// fetchAgentDraft loads a draft the agent wrote and may still change: in
// scope, still a draft (not queued or sent), labelled ai-draft. Anything else
// — a human's draft included — is "not found".
func (s *Service) fetchAgentDraft(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.fetchVisible(ctx, id)
	if err != nil {
		return nil, err
	}
	if !msg.IsDraft || !models.HasLabel(msg.Labels, models.AgentDraftLabel) {
		return nil, coreerrors.MessageNotFound(strings.TrimSpace(id))
	}
	return msg, nil
}

// visible reports whether a message is in the agent's scope: an allowed
// account, not trashed, no excluded label.
func (s *Service) visible(msg *models.Message) bool {
	if msg.IsDeleted || !s.accountAllowed(msg.AccountID) {
		return false
	}
	for _, label := range s.policy.ExcludeLabels {
		if models.HasLabel(msg.Labels, label) {
			return false
		}
	}
	return true
}

func (s *Service) accountAllowed(account string) bool {
	if len(s.policy.Accounts) == 0 {
		return true
	}
	account = strings.TrimSpace(account)
	return slices.ContainsFunc(s.policy.Accounts, func(allowed string) bool { return strings.EqualFold(allowed, account) })
}

// require fails unless the policy grants the tier.
func (s *Service) require(tier models.AgentTier) error {
	if s.policy.Allows(tier) {
		return nil
	}
	return denied("the %s tier is not granted", tier)
}

// newID makes a random identifier for a proposal or an audit entry.
func newID(prefix string) string {
	return prefix + "-" + strings.ToLower(rand.Text()[:16])
}

func viewIDs(views []models.AgentMessage) []string {
	ids := make([]string, 0, len(views))
	for _, view := range views {
		ids = append(ids, view.ID)
	}
	return ids
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}
