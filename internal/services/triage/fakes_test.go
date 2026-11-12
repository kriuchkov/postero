package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// testNow is the clock every test runs at.
func testNow() time.Time {
	return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
}

// triagePolicy is what the composition root gives triage: read, draft and
// organize, with organize actions held as proposals.
func triagePolicy() models.AgentPolicy {
	return models.AgentPolicy{
		Tiers: []models.AgentTier{
			models.AgentTierRead, models.AgentTierDraft, models.AgentTierOrganize,
		},
		ApproveOrganize: true,
		RedactSecrets:   true,
	}
}

// fakeAgent is an AgentService over a fixed inbox that records every call.
// Decide, RequestSend and UpdateDraft are forbidden to triage: any call to them
// fails the test that made it.
type fakeAgent struct {
	mu sync.Mutex

	policy         models.AgentPolicy
	inbox          []models.AgentMessage
	searchErr      error
	readErrs       map[string]error
	readOverrides  map[string]models.AgentMessage
	organizeErrs   map[string]error
	draftErr       error
	organizeStatus models.ProposalStatus

	queries   []models.AgentQuery
	reads     []string
	organized []models.Proposal
	drafts    []models.AgentDraft
	callers   []string
	forbidden []string
}

var _ ports.AgentService = (*fakeAgent)(nil)

func newFakeAgent(t *testing.T, inbox ...models.AgentMessage) *fakeAgent {
	t.Helper()
	agent := &fakeAgent{policy: triagePolicy(), inbox: inbox}
	t.Cleanup(func() {
		agent.mu.Lock()
		defer agent.mu.Unlock()
		assert.Empty(t, agent.forbidden, "triage must never approve, send or edit drafts")
	})
	return agent
}

func (f *fakeAgent) record(ctx context.Context) {
	f.callers = append(f.callers, models.AgentCaller(ctx))
}

func (f *fakeAgent) Policy() models.AgentPolicy {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policy
}

func (f *fakeAgent) Search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	f.queries = append(f.queries, query)
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	return append([]models.AgentMessage(nil), f.inbox...), nil
}

func (f *fakeAgent) Read(ctx context.Context, id string) (models.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	f.reads = append(f.reads, id)
	if err := f.readErrs[id]; err != nil {
		return models.AgentMessage{}, err
	}
	if message, ok := f.readOverrides[id]; ok {
		return message, nil
	}
	for _, message := range f.inbox {
		if message.ID == id {
			return message, nil
		}
	}
	return models.AgentMessage{}, errors.Errorf("message %s not found", id)
}

func (f *fakeAgent) Thread(ctx context.Context, _ string) ([]models.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	return nil, nil
}

func (f *fakeAgent) CreateDraft(ctx context.Context, draft models.AgentDraft) (models.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	if err := ctx.Err(); err != nil {
		return models.AgentMessage{}, err
	}
	if f.draftErr != nil {
		return models.AgentMessage{}, f.draftErr
	}
	f.drafts = append(f.drafts, draft)
	return models.AgentMessage{
		ID:     fmt.Sprintf("draft-%d", len(f.drafts)),
		Draft:  true,
		Labels: []string{models.AgentDraftLabel},
		Body:   draft.Body,
	}, nil
}

func (f *fakeAgent) UpdateDraft(ctx context.Context, id string, _ models.AgentDraft) (models.AgentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	f.forbidden = append(f.forbidden, "UpdateDraft "+id)
	return models.AgentMessage{}, errors.New("forbidden")
}

func (f *fakeAgent) Organize(ctx context.Context, proposal models.Proposal) (models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	if err := ctx.Err(); err != nil {
		return models.Proposal{}, err
	}
	f.organized = append(f.organized, proposal)
	for _, id := range proposal.MessageIDs {
		if err := f.organizeErrs[id]; err != nil {
			return models.Proposal{}, err
		}
	}
	proposal.ID = fmt.Sprintf("p-%d", len(f.organized))
	proposal.Agent = models.AgentCaller(ctx)
	proposal.Status = models.ProposalPending
	if f.organizeStatus != "" {
		proposal.Status = f.organizeStatus
		proposal.Error = "store refused"
	}
	return proposal, nil
}

func (f *fakeAgent) RequestSend(ctx context.Context, draftID, _ string) (models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	f.forbidden = append(f.forbidden, "RequestSend "+draftID)
	return models.Proposal{}, errors.New("forbidden")
}

func (f *fakeAgent) Proposals(ctx context.Context, _ models.ProposalStatus) ([]models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	return nil, nil
}

func (f *fakeAgent) Decide(ctx context.Context, id string, _ bool) (models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	f.forbidden = append(f.forbidden, "Decide "+id)
	return models.Proposal{}, errors.New("forbidden")
}

func (f *fakeAgent) Audit(ctx context.Context, _ int) ([]models.AuditEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
	return nil, nil
}

// fakeProvider answers every prompt with a fixed response.
type fakeProvider struct {
	mu       sync.Mutex
	response string
	err      error
	onCall   func()
	calls    int
	request  models.PromptCompletionRequest
	caller   string
}

var _ ports.PromptCompletionProvider = (*fakeProvider)(nil)

func (p *fakeProvider) CompletePrompt(ctx context.Context, request models.PromptCompletionRequest) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.request = request
	p.caller = models.AgentCaller(ctx)
	if p.onCall != nil {
		p.onCall()
	}
	return p.response, p.err
}

func newTestService(agent ports.AgentService, provider ports.PromptCompletionProvider, settings Settings) *Service {
	service := NewService(agent, provider, settings)
	service.now = testNow
	return service
}

// inboxMessage is an unread inbox message with a store-style id, unlike the
// short aliases the model sees.
func inboxMessage(n int, from, subject, body string) models.AgentMessage {
	return models.AgentMessage{
		ID:          fmt.Sprintf("work:INBOX:%d", 1000+n),
		AccountID:   "work",
		ThreadID:    fmt.Sprintf("thread-%d", n),
		From:        from,
		To:          []string{"me@example.com"},
		Subject:     subject,
		Date:        testNow().Add(-time.Duration(n) * time.Hour),
		Labels:      []string{"inbox"},
		Unread:      true,
		SenderTrust: "verified",
		Sender:      "domain matches",
		Body:        body,
	}
}

func inboxOf(count int) []models.AgentMessage {
	messages := make([]models.AgentMessage, 0, count)
	for i := 1; i <= count; i++ {
		messages = append(messages, inboxMessage(i, fmt.Sprintf("sender%d@example.com", i), fmt.Sprintf("Subject %d", i), "body"))
	}
	return messages
}

// respond encodes actions as the model would answer.
func respond(t *testing.T, actions ...modelAction) string {
	t.Helper()
	if actions == nil {
		actions = []modelAction{}
	}
	encoded, err := json.Marshal(modelResponse{Actions: &actions})
	require.NoError(t, err)
	return string(encoded)
}

func (f *fakeAgent) Refused(ctx context.Context, _, _ string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(ctx)
}
