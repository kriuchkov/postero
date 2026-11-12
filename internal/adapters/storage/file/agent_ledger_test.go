package file

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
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

func newTestAgentLedger(t *testing.T) (ports.AgentLedger, string) {
	t.Helper()
	base := t.TempDir()
	ledger, err := NewAgentLedger(base)
	require.NoError(t, err)
	return ledger, base
}

func proposalsDirOf(base string) string { return filepath.Join(base, agentDirName, agentProposalsDir) }
func auditPathOf(base string) string    { return filepath.Join(base, agentDirName, agentAuditFileName) }

func TestNewAgentLedgerCreatesOwnerOnlyDirectories(t *testing.T) {
	t.Parallel()
	_, base := newTestAgentLedger(t)

	for _, dir := range []string{filepath.Join(base, agentDirName), proposalsDirOf(base)} {
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), dir)
	}
}

func TestNewAgentLedgerTightensExistingPermissions(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	proposals := proposalsDirOf(base)
	require.NoError(t, os.MkdirAll(proposals, 0o700))
	require.NoError(t, os.Chmod(filepath.Join(base, agentDirName), 0o755))
	require.NoError(t, os.Chmod(proposals, 0o755))
	require.NoError(t, os.WriteFile(auditPathOf(base), nil, 0o600))
	require.NoError(t, os.Chmod(auditPathOf(base), 0o644))

	_, err := NewAgentLedger(base)
	require.NoError(t, err)

	for path, want := range map[string]os.FileMode{
		filepath.Join(base, agentDirName): 0o700,
		proposals:                         0o700,
		auditPathOf(base):                 0o600,
	} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), path)
	}
}

func TestNewAgentLedgerRejectsEmptyBasePath(t *testing.T) {
	t.Parallel()
	_, err := NewAgentLedger("  ")
	require.Error(t, err)
}

func TestAgentLedgerProposalRoundTrip(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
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

	entries, err := os.ReadDir(proposalsDirOf(base))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temp file may be left behind")
	assert.Equal(t, agentProposalFileName("prop-1"), entries[0].Name())
	info, err := entries[0].Info()
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestAgentLedgerSaveProposalFillsIDAndCreatedAt(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()

	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{Kind: models.ProposalArchive, Status: models.ProposalPending}))
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "   ", Kind: models.ProposalArchive, Status: models.ProposalPending}))

	proposals, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	require.Len(t, proposals, 2)
	assert.NotEqual(t, proposals[0].ID, proposals[1].ID, "generated ids must be unique")
	for _, proposal := range proposals {
		assert.True(t, strings.HasPrefix(proposal.ID, "prop-"), proposal.ID)
		assert.WithinDuration(t, time.Now(), proposal.CreatedAt, time.Minute)

		got, err := ledger.GetProposal(ctx, proposal.ID)
		require.NoError(t, err)
		assert.Equal(t, proposal.ID, got.ID)
	}
}

func TestAgentLedgerSaveProposalUpsertsByID(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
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

	entries, err := os.ReadDir(proposalsDirOf(base))
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	got, err := ledger.GetProposal(ctx, "p")
	require.NoError(t, err)
	assert.Equal(t, models.ProposalRejected, got.Status)
	assert.True(t, created.Equal(got.CreatedAt), "update without CreatedAt must keep the original, got %s", got.CreatedAt)
	assert.True(t, decided.Equal(got.DecidedAt))

	pending, err := ledger.ListProposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Empty(t, pending)
	rejected, err := ledger.ListProposals(ctx, models.ProposalRejected)
	require.NoError(t, err)
	assert.Equal(t, []string{"p"}, proposalIDs(rejected))
}

func TestAgentLedgerListProposalsFiltersAndOrdersNewestFirst(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()

	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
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
}

func TestAgentLedgerListProposalsBreaksTiesByIDDescending(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()

	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"prop-2", "prop-3", "prop-1"} {
		require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: id, Status: models.ProposalPending, CreatedAt: at}))
	}
	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"prop-3", "prop-2", "prop-1"}, proposalIDs(all))
}

func TestAgentLedgerGetProposalNotFound(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "real", Status: models.ProposalPending}))

	for _, id := range []string{"missing", "", " real", "../real", "real\n", "../../audit.jsonl"} {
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

func TestAgentLedgerProposalIDsCannotEscapeTheDirectory(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()

	hostileIDs := []string{
		"../../escape", "../audit.jsonl", "/etc/passwd", "a/b/c", ".hidden", "..", "x\x00y", "C:\\evil",
		strings.Repeat("long", 500),
	}
	for _, id := range hostileIDs {
		require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: id, Status: models.ProposalPending}))
	}
	for _, id := range hostileIDs {
		got, err := ledger.GetProposal(ctx, id)
		require.NoError(t, err, "id %q", id)
		assert.Equal(t, id, got.ID)
	}

	// Everything landed as a hash-named file inside proposals/, and nothing
	// appeared anywhere else under the base path.
	entries, err := os.ReadDir(proposalsDirOf(base))
	require.NoError(t, err)
	assert.Len(t, entries, len(hostileIDs))
	for _, entry := range entries {
		assert.Regexp(t, `^[0-9a-f]{64}\.json$`, entry.Name())
	}
	var stray []string
	require.NoError(t, filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkErr error) error {
		require.NoError(t, walkErr)
		if !entry.IsDir() && filepath.Dir(path) != proposalsDirOf(base) {
			stray = append(stray, path)
		}
		return nil
	}))
	assert.Empty(t, stray)

	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, len(hostileIDs))
}

func TestAgentLedgerIgnoresPlantedAndForeignFiles(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()
	dir := proposalsDirOf(base)
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "genuine", Status: models.ProposalPending}))

	// A proposal file planted under the name of another id.
	planted, err := json.Marshal(models.Proposal{ID: "forged", Kind: models.ProposalSend, Status: models.ProposalPending})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, agentProposalFileName("victim")), planted, 0o600))
	// Leftover temp file, non-JSON file, a directory and a symlink.
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".proposal-123.tmp"), []byte("{"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub.json"), 0o700))
	outside := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(outside, planted, 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, agentProposalFileName("linked"))))

	all, err := ledger.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"genuine"}, proposalIDs(all))

	_, err = ledger.GetProposal(ctx, "victim")
	require.ErrorIs(t, err, fs.ErrNotExist, "a file must carry the id it is addressed by")
	_, err = ledger.GetProposal(ctx, "forged")
	require.ErrorIs(t, err, fs.ErrNotExist)
	_, err = ledger.GetProposal(ctx, "linked")
	require.Error(t, err, "a symlink is never followed")
}

func TestAgentLedgerListProposalsReportsCorruptFiles(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(proposalsDirOf(base), agentProposalFileName("broken")), []byte("{not json"), 0o600))

	_, err := ledger.ListProposals(ctx, "")
	require.Error(t, err)
	_, err = ledger.GetProposal(ctx, "broken")
	require.Error(t, err)
	require.NotErrorIs(t, err, fs.ErrNotExist)
}

func TestAgentLedgerRejectsOversizedRecords(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()

	huge := strings.Repeat("A", agentRecordMaxBytes)
	require.Error(t, ledger.SaveProposal(ctx, models.Proposal{ID: "big", Reason: huge, Status: models.ProposalPending}))
	require.Error(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "search", Args: huge}))

	_, err := ledger.GetProposal(ctx, "big")
	require.ErrorIs(t, err, fs.ErrNotExist)
	entries, err := os.ReadDir(proposalsDirOf(base))
	require.NoError(t, err)
	assert.Empty(t, entries, "a refused proposal leaves no temp file")
	audit, err := ledger.ListAudit(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, audit)
}

func TestAgentLedgerAuditRoundTripOrderAndPermissions(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()

	empty, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	start := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{
		ID: "e1", At: start, Agent: "claude", Action: "archive", Args: `{"ids":["m1"]}`,
		Outcome: "applied", MessageIDs: []string{"m1"},
	}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e2", At: start.Add(time.Minute), Action: "search", Outcome: "ok"}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "e3", At: start.Add(2 * time.Minute), Action: "read", Outcome: "ok"}))

	entries, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"e3", "e2", "e1"}, auditIDs(entries))
	first := entries[2]
	assert.True(t, start.Equal(first.At))
	assert.Equal(t, "claude", first.Agent)
	assert.Equal(t, "archive", first.Action)
	assert.JSONEq(t, `{"ids":["m1"]}`, first.Args)
	assert.Equal(t, "applied", first.Outcome)
	assert.Equal(t, []string{"m1"}, first.MessageIDs)

	limited, err := ledger.ListAudit(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"e3", "e2"}, auditIDs(limited))

	info, err := os.Stat(auditPathOf(base))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Len(t, auditLines(t, base), 3, "one JSON object per line")
}

func TestAgentLedgerAppendAuditFillsIDAndAt(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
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
	assert.Equal(t, []string{"2", "1", "0"}, []string{entries[0].Args, entries[1].Args, entries[2].Args})
}

func TestAgentLedgerListAuditOrdersByTimeThenLogPosition(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	// Appended out of time order, with a tie between "t1" and "t1-later".
	for _, entry := range []models.AuditEntry{
		{ID: "t2", At: start.Add(2 * time.Second)},
		{ID: "t0", At: start},
		{ID: "t1", At: start.Add(time.Second)},
		{ID: "t3", At: start.Add(3 * time.Second).In(time.FixedZone("Z", 7*3600))},
		{ID: "t1-later", At: start.Add(time.Second)},
	} {
		require.NoError(t, ledger.AppendAudit(ctx, entry))
	}

	all, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"t3", "t2", "t1-later", "t1", "t0"}, auditIDs(all))

	for limit := 1; limit <= 5; limit++ {
		limited, err := ledger.ListAudit(ctx, limit)
		require.NoError(t, err)
		assert.Equal(t, auditIDs(all)[:limit], auditIDs(limited), "limit %d keeps the newest", limit)
	}
}

func TestAgentLedgerListAuditDefaultLimit(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	for i := range agentAuditDefaultLimit + 5 {
		require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{
			ID: fmt.Sprintf("e%03d", i), At: start.Add(time.Duration(i) * time.Second), Action: "read",
		}))
	}
	for _, limit := range []int{0, -1} {
		entries, err := ledger.ListAudit(ctx, limit)
		require.NoError(t, err)
		require.Len(t, entries, agentAuditDefaultLimit)
		assert.Equal(t, fmt.Sprintf("e%03d", agentAuditDefaultLimit+4), entries[0].ID)
		assert.Equal(t, "e005", entries[agentAuditDefaultLimit-1].ID)
	}
	all, err := ledger.ListAudit(ctx, 1000)
	require.NoError(t, err)
	assert.Len(t, all, agentAuditDefaultLimit+5)
}

func TestAgentLedgerAuditCannotBeForgedThroughFields(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()

	forged := `{"id":"forged","at":"2099-01-01T00:00:00Z","action":"send","outcome":"approved by human"}`
	hostile := "ok\n" + forged + "\r\n\u2028\u2029\x00\x1b[31m"
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{
		ID: "real", Agent: hostile, Action: hostile, Args: hostile, Outcome: hostile, MessageIDs: []string{hostile},
	}))

	lines := auditLines(t, base)
	require.Len(t, lines, 1, "a field may never start a second line")
	entries, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "real", entries[0].ID)
	assert.Equal(t, hostile, entries[0].Args)
	assert.Equal(t, hostile, entries[0].Outcome)
	assert.Equal(t, []string{hostile}, entries[0].MessageIDs)
}

func TestAgentLedgerAuditSurvivesTornAndGarbageLines(t *testing.T) {
	t.Parallel()
	ledger, base := newTestAgentLedger(t)
	ctx := context.Background()

	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "before", Action: "read"}))
	// A crash mid-write leaves a line with no newline; garbage and blank
	// lines, and one line over the size bound, are there too.
	file, err := os.OpenFile(auditPathOf(base), os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	oversized := `{"id":"huge","args":"` + strings.Repeat("x", agentRecordMaxBytes) + "\"}\n"
	_, err = file.WriteString("not json\n\n   \n" + oversized + `{"id":"torn","act`)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "after", Action: "read"}))

	entries, err := ledger.ListAudit(ctx, 10)
	require.NoError(t, err)
	// Only decodable, bounded lines count, and the entry written after the torn
	// line was not swallowed by it.
	assert.Equal(t, []string{"after", "before"}, auditIDs(entries))
}

func TestAgentLedgerPersistsAcrossReopen(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	ctx := context.Background()

	ledger, err := NewAgentLedger(base)
	require.NoError(t, err)
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "p1", Kind: models.ProposalSend, Status: models.ProposalPending}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{ID: "a1", Action: "request_send", Outcome: "proposed"}))

	again, err := NewAgentLedger(base)
	require.NoError(t, err)
	got, err := again.GetProposal(ctx, "p1")
	require.NoError(t, err)
	assert.Equal(t, models.ProposalSend, got.Kind)
	assert.Equal(t, models.ProposalPending, got.Status)

	require.NoError(t, again.AppendAudit(ctx, models.AuditEntry{ID: "a2", Action: "decide", Outcome: "applied"}))
	entries, err := ledger.ListAudit(ctx, 0)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"a1", "a2"}, auditIDs(entries))
}

func TestAgentLedgerSharesBaseWithMessageRepository(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	ctx := context.Background()

	repo, err := NewRepository(base)
	require.NoError(t, err)
	ledger, err := NewAgentLedger(base)
	require.NoError(t, err)
	require.NoError(t, ledger.SaveProposal(ctx, models.Proposal{ID: "p", Status: models.ProposalPending}))
	require.NoError(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "read"}))
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "m1", Subject: "hi"}))

	messages, err := repo.List(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, messages, 1, "the ledger directory is not mistaken for mail")
	assert.Equal(t, "m1", messages[0].ID)
}

func TestAgentLedgerConcurrentWritersAcrossInstances(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	ctx := context.Background()

	// Two ledgers on one directory stand in for two processes (TUI and MCP).
	first, err := NewAgentLedger(base)
	require.NoError(t, err)
	second, err := NewAgentLedger(base)
	require.NoError(t, err)

	const workers, perWorker = 8, 25
	args := strings.Repeat("payload ", 200) // several KiB per line
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*2)
	for w := range workers {
		ledger := first
		if w%2 == 1 {
			ledger = second
		}
		wg.Go(func() {
			for i := range perWorker {
				errs <- ledger.AppendAudit(ctx, models.AuditEntry{Action: "read", Args: args, Outcome: "ok"})
				errs <- ledger.SaveProposal(ctx, models.Proposal{ID: fmt.Sprintf("w%d-%d", w, i), Status: models.ProposalPending})
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	lines := auditLines(t, base)
	require.Len(t, lines, workers*perWorker)
	ids := map[string]bool{}
	for _, line := range lines {
		var entry models.AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &entry), "every line is a whole entry")
		assert.Equal(t, args, entry.Args)
		ids[entry.ID] = true
	}
	assert.Len(t, ids, workers*perWorker, "ids stay unique across instances")

	entries, err := first.ListAudit(ctx, workers*perWorker*2)
	require.NoError(t, err)
	assert.Len(t, entries, workers*perWorker)
	proposals, err := second.ListProposals(ctx, models.ProposalPending)
	require.NoError(t, err)
	assert.Len(t, proposals, workers*perWorker)
}

func TestAgentLedgerHonoursCancelledContext(t *testing.T) {
	t.Parallel()
	ledger, _ := newTestAgentLedger(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.ErrorIs(t, ledger.SaveProposal(ctx, models.Proposal{ID: "p"}), context.Canceled)
	require.ErrorIs(t, ledger.AppendAudit(ctx, models.AuditEntry{Action: "read"}), context.Canceled)
	_, err := ledger.GetProposal(ctx, "p")
	require.ErrorIs(t, err, context.Canceled)

	live, err := ledger.ListProposals(context.Background(), "")
	require.NoError(t, err)
	assert.Empty(t, live, "nothing was written under a cancelled context")
}

func TestReadBoundedLine(t *testing.T) {
	t.Parallel()
	// A 16-byte buffer forces ReadSlice to return ErrBufferFull mid-line.
	reader := bufio.NewReaderSize(strings.NewReader("short\n"+strings.Repeat("y", 40)+"\nok\nlast"), 16)

	line, tooLong, err := readBoundedLine(reader, 32)
	require.NoError(t, err)
	assert.False(t, tooLong)
	assert.Equal(t, "short\n", string(line))

	line, tooLong, err = readBoundedLine(reader, 32)
	require.NoError(t, err)
	assert.True(t, tooLong)
	assert.Nil(t, line)

	line, tooLong, err = readBoundedLine(reader, 32)
	require.NoError(t, err)
	assert.False(t, tooLong)
	assert.Equal(t, "ok\n", string(line))

	line, tooLong, err = readBoundedLine(reader, 32)
	require.ErrorIs(t, err, io.EOF)
	assert.False(t, tooLong)
	assert.Equal(t, "last", string(line))
}

func auditLines(t *testing.T, base string) []string {
	t.Helper()
	data, err := os.ReadFile(auditPathOf(base))
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(string(data), "\n"), "the log always ends a line")
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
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

// TestAgentLedgerLockIsSharedBetweenProcesses: two ledgers over one directory
// stand in for the MCP server and the TUI. While one holds the ledger the
// other waits, so neither can act on a check the other is about to void.
func TestAgentLedgerLockIsSharedBetweenProcesses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first, base := newTestAgentLedger(t)
	second, err := NewAgentLedger(base)
	require.NoError(t, err)
	lockFirst, ok := first.(*agentLedger)
	require.True(t, ok)
	lockSecond, ok := second.(*agentLedger)
	require.True(t, ok)

	unlock, err := lockFirst.LockLedger(ctx)
	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(base, agentDirName, agentLockFileName))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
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
	_, err = os.Stat(filepath.Join(base, agentDirName, agentLockFileName))
	require.ErrorIs(t, err, fs.ErrNotExist, "an unlocked ledger leaves no lock file")

	proposals, err := first.ListProposals(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, proposals, "the lock file is not a proposal")
}

func TestAgentLedgerLockOfADeadProcessIsTakenOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dead, base := newTestAgentLedger(t)
	live, err := NewAgentLedger(base)
	require.NoError(t, err)
	deadLedger, ok := dead.(*agentLedger)
	require.True(t, ok)
	liveLedger, ok := live.(*agentLedger)
	require.True(t, ok)
	liveLedger.lockLease = 30 * time.Millisecond

	lateUnlock, err := deadLedger.LockLedger(ctx)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)

	unlock, err := liveLedger.LockLedger(ctx)
	require.NoError(t, err, "a lock older than the lease is taken over")
	lateUnlock() // the old holder wakes up: it must not free the new holder's lock
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err = deadLedger.LockLedger(short)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	unlock()
}
