package sqlite

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

func openAgentLedger(t *testing.T, dbPath string) (*Repository, ports.AgentLedger) {
	t.Helper()
	repo, err := NewRepository(dbPath)
	require.NoError(t, err)
	sqliteRepo, ok := repo.(*Repository)
	require.True(t, ok)
	ledger, err := sqliteRepo.AgentLedger()
	require.NoError(t, err)
	return sqliteRepo, ledger
}

func newTestAgentLedger(t *testing.T) ports.AgentLedger {
	t.Helper()
	repo, ledger := openAgentLedger(t, filepath.Join(t.TempDir(), "agent.db"))
	t.Cleanup(func() { _ = repo.db.Close() })
	return ledger
}

func TestAgentLedgerProposalRoundTrip(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	created := time.Date(2026, 9, 1, 10, 0, 0, 123456789, time.UTC)
	until := time.Date(2026, 9, 2, 8, 0, 0, 0, time.FixedZone("CEST", 2*3600))
	proposal := models.Proposal{
		ID:         "prop-1",
		Kind:       models.ProposalSnooze,
		MessageIDs: []string{"m1", "m2"},
		Label:      "later",
		Until:      until,
		Reason:     "newsletter can wait",
		Agent:      "claude-code",
		Summary:    "Snooze 2 messages until tomorrow",
		Status:     models.ProposalPending,
		CreatedAt:  created,
	}
	require.NoError(t, ledger.SaveProposal(ctx, proposal))

	got, err := ledger.GetProposal(ctx, "prop-1")
	require.NoError(t, err)
	assert.Equal(t, proposal.ID, got.ID)
	assert.Equal(t, proposal.Kind, got.Kind)
	assert.Equal(t, proposal.MessageIDs, got.MessageIDs)
	assert.Equal(t, proposal.Label, got.Label)
	assert.True(t, proposal.Until.Equal(got.Until))
	assert.Equal(t, proposal.Reason, got.Reason)
	assert.Equal(t, proposal.Agent, got.Agent)
	assert.Equal(t, proposal.Summary, got.Summary)
	assert.Equal(t, proposal.Status, got.Status)
	assert.True(t, created.Equal(got.CreatedAt))
	assert.True(t, got.DecidedAt.IsZero())
}

func TestAgentLedgerSaveProposalFillsIDAndCreatedAt(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	before := time.Now()
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{Kind: models.ProposalArchive, Status: models.ProposalPending}))
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "   ", Kind: models.ProposalArchive, Status: models.ProposalPending}))

	proposals, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	require.Len(t, proposals, 2)
	assert.NotEqual(t, proposals[0].ID, proposals[1].ID, "generated ids must be unique")
	for _, proposal := range proposals {
		assert.True(t, strings.HasPrefix(proposal.ID, "prop-"), proposal.ID)
		assert.False(t, proposal.CreatedAt.Before(before.Add(-time.Second)))
		assert.WithinDuration(t, time.Now(), proposal.CreatedAt, time.Minute)

		got, err := ledger.GetProposal(ctx, proposal.ID)
		require.NoError(t, err)
		assert.Equal(t, proposal.ID, got.ID)
	}
}

func TestAgentLedgerSaveProposalUpsertsByID(t *testing.T) {
	t.Parallel()
	repo, ledger := openAgentLedger(t, filepath.Join(t.TempDir(), "agent.db"))
	t.Cleanup(func() { _ = repo.db.Close() })
	ctx := context.Background()

	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{
		ID: "p", Kind: models.ProposalSend, Status: models.ProposalPending, CreatedAt: created,
	}))

	decided := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	// CreatedAt left zero on the update: the original creation time must stay.
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{
		ID: "p", Kind: models.ProposalSend, Status: models.ProposalRejected, DecidedAt: decided,
	}))

	var rows int
	require.NoError(t, repo.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_proposals").Scan(&rows))
	assert.Equal(t, 1, rows)

	got, err := ledger.GetProposal(ctx, "p")
	require.NoError(t, err)
	assert.Equal(t, models.ProposalRejected, got.Status)
	assert.True(t, created.Equal(got.CreatedAt), "update without CreatedAt must keep the original, got %s", got.CreatedAt)
	assert.True(t, decided.Equal(got.DecidedAt))

	pending, err := ledger.ListProposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Empty(t, pending, "status column must follow the update")

	rejected, err := ledger.ListProposals(ctx, models.ProposalRejected)
	require.NoError(t, err)
	require.Len(t, rejected, 1)
	assert.Equal(t, "p", rejected[0].ID)
}

func TestAgentLedgerListProposalsFiltersAndOrdersNewestFirst(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	// Saved out of chronological order, and in mixed time zones, to prove the
	// ordering comes from the instant rather than insertion or text.
	for _, proposal := range []models.Proposal{
		{ID: "b", Status: models.ProposalApplied, CreatedAt: base.Add(2 * time.Hour)},
		{ID: "a", Status: models.ProposalPending, CreatedAt: base.In(time.FixedZone("X", -9*3600))},
		{ID: "d", Status: models.ProposalPending, CreatedAt: base.Add(3 * time.Hour).In(time.FixedZone("Y", 5*3600))},
		{ID: "c", Status: models.ProposalFailed, CreatedAt: base.Add(time.Hour)},
	} {
		require.NoError(t, ledger.SaveProposal(ctx, proposal))
	}

	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"d", "b", "c", "a"}, proposalIDs(all))

	pending, err := ledger.ListProposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Equal(t, []string{"d", "a"}, proposalIDs(pending))

	none, err := ledger.ListProposals(ctx, models.ProposalRejected)
	require.NoError(t, err)
	assert.NotNil(t, none, "an empty result is an empty list, not nil")
	assert.Empty(t, none)

	injected, err := ledger.ListProposals(ctx, models.ProposalStatus("pending' OR '1'='1"))
	require.NoError(t, err)
	assert.Empty(t, injected, "the status is a value, never SQL")
}

func TestAgentLedgerListProposalsBreaksTiesByInsertionOrder(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"z", "y", "x"} {
		require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: id, Status: models.ProposalPending, CreatedAt: at}))
	}
	// Updating the first one must not move it: upsert keeps its row.
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "z", Status: models.ProposalApplied, CreatedAt: at}))

	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"x", "y", "z"}, proposalIDs(all))
}

func TestAgentLedgerGetProposalNotFound(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "real", Status: models.ProposalPending}))

	for _, id := range []string{"missing", "", "real' OR '1'='1", "../real", "real\n"} {
		got, err := ledger.GetProposal(ctx, id)
		require.Error(t, err, "id %q", id)
		assert.Nil(t, got)
		require.ErrorIs(t, err, fs.ErrNotExist)
		var domainErr coreerrors.DomainError
		require.ErrorAs(t, err, &domainErr)
		assert.Equal(t, "proposal_not_found", domainErr.Code)
		assert.NotContains(t, err.Error(), "\n", "the id is quoted, so it cannot break a log line")
	}
}

func TestAgentLedgerStoresHostileContentVerbatim(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	hostile := "'); DROP TABLE agent_proposals; --\n{\"id\":\"forged\",\"status\":\"applied\"} \x00"
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{
		ID: hostile, Reason: hostile, Label: hostile, Status: models.ProposalPending,
	}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "search", Args: hostile, Outcome: "ok"}))

	got, err := ledger.GetProposal(ctx, hostile)
	require.NoError(t, err)
	assert.Equal(t, hostile, got.ID)
	assert.Equal(t, hostile, got.Reason)
	assert.Equal(t, hostile, got.Label)

	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 1)

	_, err = ledger.GetProposal(ctx, "forged")
	require.ErrorIs(t, err, fs.ErrNotExist)

	audit, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, audit, 1)
	assert.Equal(t, hostile, audit[0].Args)
}

func TestAgentLedgerRejectsOversizedRecords(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	huge := strings.Repeat("A", agentRecordMaxBytes)
	require.Error(t, ledger.SaveProposal(ctx, models.Proposal{ID: "big", Reason: huge, Status: models.ProposalPending}))
	require.Error(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "search", Args: huge}))

	_, err := ledger.GetProposal(ctx, "big")
	require.ErrorIs(t, err, fs.ErrNotExist)
	audit, err := ledger.ListAudit(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, audit)
}

func TestAgentLedgerAuditRoundTripAndOrder(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	base := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{
		ID: "e2", At: base.Add(time.Minute), Agent: "claude", Action: "archive", Args: `{"ids":["m1"]}`,
		Outcome: "applied", MessageIDs: []string{"m1"},
	}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e1", At: base, Action: "search", Outcome: "ok"}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e3", At: base.Add(2 * time.Minute), Action: "read", Outcome: "ok"}))

	entries, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"e3", "e2", "e1"}, auditIDs(entries))

	archived := entries[1]
	assert.True(t, base.Add(time.Minute).Equal(archived.At))
	assert.Equal(t, "claude", archived.Agent)
	assert.Equal(t, "archive", archived.Action)
	assert.JSONEq(t, `{"ids":["m1"]}`, archived.Args)
	assert.Equal(t, "applied", archived.Outcome)
	assert.Equal(t, []string{"m1"}, archived.MessageIDs)

	limited, err := ledger.ListAudit(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"e3", "e2"}, auditIDs(limited))
}

func TestAgentLedgerAppendAuditFillsIDAndAt(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	for i := range 3 {
		require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "search", Args: strconv.Itoa(i), Outcome: "ok"}))
	}
	entries, err := ledger.ListAudit(ctx, 0)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	seen := map[string]bool{}
	for _, entry := range entries {
		assert.True(t, strings.HasPrefix(entry.ID, "audit-"), entry.ID)
		assert.WithinDuration(t, time.Now(), entry.At, time.Minute)
		seen[entry.ID] = true
	}
	assert.Len(t, seen, 3, "generated ids must be unique")
	// Entries appended within one clock tick still come back newest first.
	assert.Equal(t, []string{"2", "1", "0"}, []string{entries[0].Args, entries[1].Args, entries[2].Args})
}

func TestAgentLedgerAuditIsAppendOnly(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e1", Action: "send", Outcome: "proposed"}))
	require.Error(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e1", Action: "send", Outcome: "nothing happened"}))

	entries, err := ledger.ListAudit(ctx, 0)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "proposed", entries[0].Outcome, "a reused id must not rewrite history")
}

func TestAgentLedgerListAuditDefaultLimit(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	base := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	for i := range agentAuditDefaultLimit + 5 {
		require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{
			ID: fmt.Sprintf("e%03d", i), At: base.Add(time.Duration(i) * time.Second), Action: "read",
		}))
	}

	for _, limit := range []int{0, -1} {
		entries, err := ledger.ListAudit(ctx, limit)
		require.NoError(t, err)
		require.Len(t, entries, agentAuditDefaultLimit)
		assert.Equal(t, fmt.Sprintf("e%03d", agentAuditDefaultLimit+4), entries[0].ID)
	}

	all, err := ledger.ListAudit(ctx, 1000)
	require.NoError(t, err)
	assert.Len(t, all, agentAuditDefaultLimit+5)
}

func TestAgentLedgerPersistsAcrossReopen(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "agent.db")
	ctx := context.Background()

	repo, ledger := openAgentLedger(t, dbPath)
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "p1", Kind: models.ProposalSend, Status: models.ProposalPending}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "a1", Action: "request_send", Outcome: "proposed"}))
	require.NoError(t, repo.db.Close())

	reopened, again := openAgentLedger(t, dbPath)
	t.Cleanup(func() { _ = reopened.db.Close() })

	got, err := again.GetProposal(ctx, "p1")
	require.NoError(t, err)
	assert.Equal(t, models.ProposalSend, got.Kind)
	assert.Equal(t, models.ProposalPending, got.Status)

	entries, err := again.ListAudit(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"a1"}, auditIDs(entries))

	// Creating the ledger twice on one database is harmless.
	_, err = reopened.AgentLedger()
	require.NoError(t, err)
}

func TestAgentLedgerKeepsDatabaseOwnerOnly(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "agent.db")
	repo, ledger := openAgentLedger(t, dbPath)
	t.Cleanup(func() { _ = repo.db.Close() })

	require.NoError(t, ledger.SaveProposal(context.Background(), models.Proposal{ID: "p", Status: models.ProposalPending}))
	info, err := os.Stat(dbPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestAgentLedgerConcurrentWrites(t *testing.T) {
	t.Parallel()
	ledger := newTestAgentLedger(t)
	ctx := context.Background()

	const workers, perWorker = 8, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*2)
	for w := range workers {
		wg.Go(func() {
			for i := range perWorker {
				errs <- ledger.AppendAudit(ctx, models.AuditEntry{Action: "read", Outcome: "ok"})
				errs <- ledger.SaveProposal(ctx, models.Proposal{ID: fmt.Sprintf("w%d-%d", w, i), Status: models.ProposalPending})
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	entries, err := ledger.ListAudit(ctx, workers*perWorker*2)
	require.NoError(t, err)
	assert.Len(t, entries, workers*perWorker)
	proposals, err := ledger.ListProposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Len(t, proposals, workers*perWorker)
}

func proposalIDs(proposals []models.Proposal) []string {
	ids := make([]string, 0, len(proposals))
	for _, proposal := range proposals {
		ids = append(ids, proposal.ID)
	}
	return ids
}

func auditIDs(entries []models.AuditEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

// TestAgentLedgerLockIsSharedBetweenProcesses: two repositories over one
// database stand in for the MCP server and the TUI. While one holds the ledger
// the other waits, so neither can act on a check the other is about to void.
func TestAgentLedgerLockIsSharedBetweenProcesses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "agent.db")
	firstRepo, first := openAgentLedger(t, dbPath)
	secondRepo, second := openAgentLedger(t, dbPath)
	t.Cleanup(func() {
		_ = firstRepo.db.Close()
		_ = secondRepo.db.Close()
	})
	lockFirst, ok := first.(*agentLedger)
	require.True(t, ok)
	lockSecond, ok := second.(*agentLedger)
	require.True(t, ok)

	unlock, err := lockFirst.LockLedger(ctx)
	require.NoError(t, err)
	short, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	_, err = lockSecond.LockLedger(short)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the second process waits while the first holds the ledger")

	released := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		unlock()
		close(released)
	}()
	unlockSecond, err := lockSecond.LockLedger(ctx)
	require.NoError(t, err, "the lock passes on once released")
	<-released
	unlockSecond()
}

func TestAgentLedgerLockOfADeadProcessIsTakenOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "agent.db")
	deadRepo, dead := openAgentLedger(t, dbPath)
	liveRepo, live := openAgentLedger(t, dbPath)
	t.Cleanup(func() {
		_ = deadRepo.db.Close()
		_ = liveRepo.db.Close()
	})
	deadLedger, ok := dead.(*agentLedger)
	require.True(t, ok)
	liveLedger, ok := live.(*agentLedger)
	require.True(t, ok)
	deadLedger.lockLease = 30 * time.Millisecond

	lateUnlock, err := deadLedger.LockLedger(ctx)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)

	unlock, err := liveLedger.LockLedger(ctx)
	require.NoError(t, err, "a lease that ran out is taken over")
	lateUnlock() // the old holder wakes up: it must not free the new holder's lock
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = deadLedger.LockLedger(short)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	unlock()
}
