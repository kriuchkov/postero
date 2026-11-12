package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// fakeLedger keeps the audit log in memory; appendErr fails AppendAudit.
type fakeLedger struct {
	mu        sync.Mutex
	audit     []models.AuditEntry
	appendErr error
}

var _ ports.AgentLedger = (*fakeLedger)(nil)

func (l *fakeLedger) SaveProposal(context.Context, models.Proposal) error { return nil }

func (l *fakeLedger) GetProposal(context.Context, string) (*models.Proposal, error) {
	return nil, errors.New("not found")
}

func (l *fakeLedger) ListProposals(context.Context, models.ProposalStatus) ([]models.Proposal, error) {
	return nil, nil
}

func (l *fakeLedger) AppendAudit(_ context.Context, entry models.AuditEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.appendErr != nil {
		return l.appendErr
	}
	l.audit = append(l.audit, entry)
	return nil
}

func (l *fakeLedger) ListAudit(_ context.Context, limit int) ([]models.AuditEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := slices.Clone(l.audit)
	slices.Reverse(entries)
	return entries[:min(limit, len(entries))], nil
}

func (l *fakeLedger) runs() []models.AuditEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var runs []models.AuditEntry
	for _, entry := range l.audit {
		if entry.Action == RunAction {
			runs = append(runs, entry)
		}
	}
	return runs
}

func newTestRunner(agent ports.AgentService, ledger ports.AgentLedger, provider ports.PromptCompletionProvider) *Runner {
	runner := NewRunner(agent, ledger, provider, Settings{})
	runner.now = testNow
	runner.service.now = testNow
	return runner
}

// TestRunnerRemembersWhatItConsidered: mail is triaged once, not on every run
// while it stays unread — otherwise every new message would re-file proposals
// and drafts for the whole unread inbox.
func TestRunnerRemembersWhatItConsidered(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(t, inboxMessage(1, "old@example.com", "Old subject", "body"))
	ledger := &fakeLedger{}
	provider := &fakeProvider{response: respond(t, modelAction{MessageID: "m1", Kind: "mark_read", Reason: "read it"})}
	run := newTestRunner(agent, ledger, provider)
	ctx := context.Background()

	report, err := run.Run(ctx)
	require.NoError(t, err)
	assert.Equal(t, models.TriageReport{Considered: 1, Proposed: 1}, report)
	runs := ledger.runs()
	require.Len(t, runs, 1)
	assert.Equal(t, []string{"work:INBOX:1001"}, runs[0].MessageIDs)
	assert.Equal(t, CallerName, runs[0].Agent)
	assert.Equal(t, "ok", runs[0].Outcome)
	assert.Equal(t, testNow(), runs[0].At)
	var args map[string]int
	require.NoError(t, json.Unmarshal([]byte(runs[0].Args), &args))
	assert.Equal(t, map[string]int{"considered": 1, "proposed": 1, "drafted": 0, "skipped": 0}, args)

	// Nothing new: the model is not asked again.
	report, err = run.Run(ctx)
	require.NoError(t, err)
	assert.Zero(t, report.Considered)
	assert.Equal(t, 1, provider.calls)
	assert.Len(t, ledger.runs(), 1, "an empty run leaves no memory entry")

	// New mail: only it is shown.
	agent.mu.Lock()
	agent.inbox = append(agent.inbox, inboxMessage(2, "new@example.com", "New subject", "body"))
	agent.mu.Unlock()
	report, err = run.Run(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, report.Considered)
	require.Equal(t, 2, provider.calls)
	assert.Contains(t, provider.request.Prompt, "New subject")
	assert.NotContains(t, provider.request.Prompt, "Old subject")
}

// TestRunnerForgetsACancelledRunButNotAFailedOne: a run cut short before it
// filed anything is retried; a run whose model answer was unusable is not —
// a message that breaks the answer must not be re-sent on every new mail.
func TestRunnerForgetsACancelledRunButNotAFailedOne(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(t, inboxMessage(1, "a@example.com", "Hello there", "body"))
	ledger := &fakeLedger{}

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := &fakeProvider{err: context.Canceled, onCall: cancel}
	_, err := newTestRunner(agent, ledger, cancelled).Run(ctx)
	require.Error(t, err)
	assert.Empty(t, ledger.runs(), "a cancelled run is forgotten")

	broken := &fakeProvider{response: "Sure! I archived everything for you."}
	run := newTestRunner(agent, ledger, broken)
	_, err = run.Run(context.Background())
	require.Error(t, err)
	runs := ledger.runs()
	require.Len(t, runs, 1)
	assert.Equal(t, "error", runs[0].Outcome)
	assert.Equal(t, []string{"work:INBOX:1001"}, runs[0].MessageIDs)

	report, err := run.Run(context.Background())
	require.NoError(t, err)
	assert.Zero(t, report.Considered, "the failed batch is not re-sent")
	assert.Equal(t, 1, broken.calls)
}

func TestRunnerReportsAMemoryItCouldNotKeep(t *testing.T) {
	t.Parallel()

	agent := newFakeAgent(t, inboxMessage(1, "a@example.com", "Hello there", "body"))
	ledger := &fakeLedger{appendErr: errors.New("disk full")}
	report, err := newTestRunner(agent, ledger, &fakeProvider{response: respond(t)}).Run(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remember triaged mail")
	assert.Equal(t, 1, report.Considered, "the report of the run itself is kept")
}

// TestMemorySearchFillsPastSeenMail: mail seen before does not use up the
// run's quota, and the wider search stays within the agent service's ceiling.
func TestMemorySearchFillsPastSeenMail(t *testing.T) {
	t.Parallel()

	seen := inboxOf(5)
	fresh := inboxMessage(6, "fresh@example.com", "Fresh", "body")
	agent := newFakeAgent(t, append(slices.Clone(seen), fresh)...)
	ledger := &fakeLedger{}
	var ids []string
	for _, message := range seen {
		ids = append(ids, message.ID)
	}
	require.NoError(t, ledger.AppendAudit(context.Background(), models.AuditEntry{
		Agent: CallerName, Action: RunAction, Outcome: "ok", MessageIDs: ids,
	}))
	memory := &memory{AgentService: agent, ledger: ledger}

	found, err := memory.Search(context.Background(), models.AgentQuery{Limit: 1})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, fresh.ID, found[0].ID)
	assert.Equal(t, 1+len(seen), agent.queries[0].Limit, "asks past the mail seen before")

	found, err = memory.Search(context.Background(), models.AgentQuery{})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, DefaultMaxMessages+len(seen), agent.queries[1].Limit)

	many := make([]string, 0, 2*searchCap)
	for i := range 2 * searchCap {
		many = append(many, fmt.Sprintf("old-%d", i))
	}
	require.NoError(t, ledger.AppendAudit(context.Background(), models.AuditEntry{
		Agent: CallerName, Action: RunAction, Outcome: "ok", MessageIDs: many,
	}))
	_, err = memory.Search(context.Background(), models.AgentQuery{})
	require.NoError(t, err)
	assert.Equal(t, searchCap, agent.queries[2].Limit, "never past the agent service's ceiling")
}

// TestMemoryHeedsOnlyItsOwnRuns: an audit entry is a triage run only when
// triage wrote it under the run action; anything else hides no mail.
func TestMemoryHeedsOnlyItsOwnRuns(t *testing.T) {
	t.Parallel()

	message := inboxMessage(1, "a@example.com", "Payment overdue", "body")
	agent := newFakeAgent(t, message)
	ledger := &fakeLedger{}
	for _, entry := range []models.AuditEntry{
		{Agent: "claude", Action: RunAction, MessageIDs: []string{message.ID}},
		{Agent: CallerName, Action: "read", MessageIDs: []string{message.ID}},
	} {
		require.NoError(t, ledger.AppendAudit(context.Background(), entry))
	}
	memory := &memory{AgentService: agent, ledger: ledger}

	found, err := memory.Search(context.Background(), models.AgentQuery{})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, message.ID, found[0].ID)
}
