package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/message"
)

// testNow is the fixed time every test starts at.
func testNow() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) }

// memRepo is an in-memory message store that answers searches through the
// domain's own criteria matching (newest first, paged), like the storage
// backends do.
type memRepo struct {
	mu       sync.Mutex
	messages map[string]*models.Message
	nextID   int
}

func newMemRepo(messages ...*models.Message) *memRepo {
	repo := &memRepo{messages: map[string]*models.Message{}}
	for _, msg := range messages {
		repo.messages[msg.ID] = cloneMsg(msg)
	}
	return repo
}

func (r *memRepo) GetByID(_ context.Context, id string) (*models.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	msg, ok := r.messages[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return cloneMsg(msg), nil
}

func (r *memRepo) List(context.Context, int, int) ([]*models.Message, error) { return nil, nil }

func (r *memRepo) Search(_ context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found []*models.Message
	for _, msg := range r.messages {
		if models.MatchesCriteria(msg, criteria) {
			found = append(found, cloneMsg(msg))
		}
	}
	slices.SortFunc(found, func(a, b *models.Message) int {
		if order := b.Date.Compare(a.Date); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	if criteria.Offset > 0 {
		if criteria.Offset >= len(found) {
			return nil, nil
		}
		found = found[criteria.Offset:]
	}
	if criteria.Limit > 0 && len(found) > criteria.Limit {
		found = found[:criteria.Limit]
	}
	return found, nil
}

func (r *memRepo) Count(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	criteria.Limit, criteria.Offset = 0, 0
	found, err := r.Search(ctx, criteria)
	return len(found), err
}

func (r *memRepo) Save(_ context.Context, msg *models.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if msg.ID == "" {
		r.nextID++
		msg.ID = "new-" + strconv.Itoa(r.nextID)
	}
	r.messages[msg.ID] = cloneMsg(msg)
	return nil
}

func (r *memRepo) Delete(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.messages, id)
	return nil
}

func (r *memRepo) MarkAsRead(context.Context, string) error { return nil }
func (r *memRepo) MarkAsSpam(context.Context, string) error { return nil }

func (r *memRepo) get(t *testing.T, id string) *models.Message {
	t.Helper()
	msg, err := r.GetByID(context.Background(), id)
	if err != nil {
		t.Fatalf("message %s: %v", id, err)
	}
	return msg
}

func cloneMsg(msg *models.Message) *models.Message {
	out := *msg
	out.To = slices.Clone(msg.To)
	out.Cc = slices.Clone(msg.Cc)
	out.Bcc = slices.Clone(msg.Bcc)
	out.Labels = slices.Clone(msg.Labels)
	out.Meta = msg.Meta.Clone()
	out.Attachments = nil
	for _, attachment := range msg.Attachments {
		copied := *attachment
		out.Attachments = append(out.Attachments, &copied)
	}
	return &out
}

// memLedger keeps proposals and the audit log in memory.
type memLedger struct {
	mu        sync.Mutex
	proposals map[string]models.Proposal
	audit     []models.AuditEntry
}

func newMemLedger() *memLedger {
	return &memLedger{proposals: map[string]models.Proposal{}}
}

func (l *memLedger) SaveProposal(_ context.Context, proposal models.Proposal) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.proposals[proposal.ID] = proposal
	return nil
}

func (l *memLedger) GetProposal(_ context.Context, id string) (*models.Proposal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	proposal, ok := l.proposals[id]
	if !ok {
		return nil, nil //nolint:nilnil // the service must cope with a ledger that reports "none" this way.
	}
	return &proposal, nil
}

func (l *memLedger) ListProposals(_ context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []models.Proposal
	for _, proposal := range l.proposals {
		if status == "" || proposal.Status == status {
			out = append(out, proposal)
		}
	}
	slices.SortFunc(out, func(a, b models.Proposal) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

func (l *memLedger) AppendAudit(_ context.Context, entry models.AuditEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.audit = append(l.audit, entry)
	return nil
}

func (l *memLedger) ListAudit(_ context.Context, limit int) ([]models.AuditEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.audit)
	slices.Reverse(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (l *memLedger) entries() []models.AuditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.audit)
}

// spyMessages wraps the real message service and records the calls that
// would reach the outside world.
type spyMessages struct {
	ports.MessageService

	mu           sync.Mutex
	queued       []string
	queuedAt     []time.Time
	sent         []string
	unsubscribed []string
	unsubFrom    []string
	archiveErr   error
}

func (s *spyMessages) QueueMessage(ctx context.Context, id string, sendAt time.Time) (*models.Message, error) {
	s.mu.Lock()
	s.queued = append(s.queued, id)
	s.queuedAt = append(s.queuedAt, sendAt)
	s.mu.Unlock()
	return s.MessageService.QueueMessage(ctx, id, sendAt)
}

func (s *spyMessages) SendMessage(ctx context.Context, id string) error {
	s.mu.Lock()
	s.sent = append(s.sent, id)
	s.mu.Unlock()
	return s.MessageService.SendMessage(ctx, id)
}

func (s *spyMessages) Unsubscribe(ctx context.Context, id, from string) (models.UnsubscribeResult, error) {
	s.mu.Lock()
	s.unsubscribed = append(s.unsubscribed, id)
	s.unsubFrom = append(s.unsubFrom, from)
	s.mu.Unlock()
	return s.MessageService.Unsubscribe(ctx, id, from)
}

func (s *spyMessages) ArchiveMessage(ctx context.Context, id string) (*models.Message, error) {
	if s.archiveErr != nil {
		return nil, s.archiveErr
	}
	return s.MessageService.ArchiveMessage(ctx, id)
}

// fixture is a service over an in-memory mailbox.
type fixture struct {
	repo   *memRepo
	ledger *memLedger
	spy    *spyMessages
	svc    *Service
	now    time.Time
}

func newFixture(policy models.AgentPolicy, messages ...*models.Message) *fixture {
	repo := newMemRepo(messages...)
	f := &fixture{
		repo:   repo,
		ledger: newMemLedger(),
		spy:    &spyMessages{MessageService: message.NewService(repo)},
		now:    testNow(),
	}
	f.svc = NewService(f.spy, f.ledger, policy).WithClock(func() time.Time { return f.now })
	return f
}

// allTiers grants everything, with sends allowed.
func allTiers() models.AgentPolicy {
	return models.AgentPolicy{
		Tiers: []models.AgentTier{
			models.AgentTierRead, models.AgentTierDraft, models.AgentTierOrganize, models.AgentTierSend,
		},
		MaxSendsPerHour: 10,
		RedactSecrets:   true,
	}
}

// inbox makes an unread inbox message in the "work" account.
func inbox(id string, mutate ...func(*models.Message)) *models.Message {
	msg := &models.Message{
		ID:        id,
		AccountID: "work",
		From:      "Alice <alice@example.com>",
		To:        []string{"me@work.example"},
		Subject:   "Subject " + id,
		Body:      "Body of " + id,
		Date:      testNow().Add(-time.Hour),
		Labels:    []string{"inbox"},
	}
	for _, fn := range mutate {
		fn(msg)
	}
	return msg
}

// agentDraft makes a draft the agent wrote.
func agentDraft(id string, to ...string) *models.Message {
	return &models.Message{
		ID:        id,
		AccountID: "work",
		To:        to,
		Subject:   "Draft " + id,
		Body:      "Hello",
		Date:      testNow().Add(-time.Minute),
		Labels:    []string{"draft", models.AgentDraftLabel},
		IsDraft:   true,
	}
}

func withCaller(name string) context.Context {
	return models.WithAgentCaller(context.Background(), name)
}
