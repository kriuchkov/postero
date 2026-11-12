package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestEveryAgentCallIsAudited(t *testing.T) {
	t.Parallel()
	ctx := withCaller("claude-code")
	policy := allTiers()
	policy.Tiers = []models.AgentTier{models.AgentTierRead}
	f := newFixture(policy, inbox("m1"), inbox("m2"))

	_, err := f.svc.Search(ctx, models.AgentQuery{Text: "Subject"})
	require.NoError(t, err)
	_, err = f.svc.Read(ctx, "missing")
	require.Error(t, err)
	_, err = f.svc.CreateDraft(ctx, models.AgentDraft{To: []string{"bob@example.com"}, Body: strings.Repeat("secret plan ", 100)})
	require.ErrorIs(t, err, ErrNotAllowed)

	entries := f.ledger.entries()
	require.Len(t, entries, 3)

	assert.Equal(t, "search", entries[0].Action)
	assert.Equal(t, outcomeOK, entries[0].Outcome)
	assert.ElementsMatch(t, []string{"m1", "m2"}, entries[0].MessageIDs)
	assert.JSONEq(t, `{"text":"Subject"}`, entries[0].Args)

	assert.Equal(t, "read", entries[1].Action)
	assert.Equal(t, outcomeError, entries[1].Outcome)
	assert.JSONEq(t, `{"id":"missing"}`, entries[1].Args)

	assert.Equal(t, "create_draft", entries[2].Action)
	assert.Equal(t, outcomeDenied, entries[2].Outcome)
	var args draftArgs
	require.NoError(t, json.Unmarshal([]byte(entries[2].Args), &args))
	assert.LessOrEqual(t, utf8.RuneCountInString(args.Body), argRunes+1, "bodies are clipped in the log")
	assert.Equal(t, []string{"bob@example.com"}, args.To)

	for _, entry := range entries {
		assert.Equal(t, "claude-code", entry.Agent)
		assert.Equal(t, testNow(), entry.At)
		assert.NotEmpty(t, entry.ID)
	}

	listed, err := f.svc.Audit(ctx, 2)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, "create_draft", listed[0].Action, "newest first")
}

func TestProposalsAndDecisionsAreAudited(t *testing.T) {
	t.Parallel()
	f := newFixture(allTiers(), inbox("m1"), agentDraft("d1", "bob@example.com"))
	agentCtx := withCaller("claude")

	_, err := f.svc.Organize(agentCtx, models.Proposal{Kind: models.ProposalLabel, MessageIDs: []string{"m1"}, Label: "outbox"})
	require.ErrorIs(t, err, ErrNotAllowed)
	proposal, err := f.svc.RequestSend(agentCtx, "d1", "reply to Bob")
	require.NoError(t, err)
	_, err = f.svc.Decide(context.Background(), proposal.ID, true)
	require.NoError(t, err)

	entries := f.ledger.entries()
	require.Len(t, entries, 3)
	assert.Equal(t, "organize", entries[0].Action)
	assert.Equal(t, outcomeDenied, entries[0].Outcome)
	assert.JSONEq(t, `{"kind":"label","message_ids":["m1"],"label":"outbox"}`, entries[0].Args)

	assert.Equal(t, "request_send", entries[1].Action)
	assert.Equal(t, outcomeOK, entries[1].Outcome)
	assert.Equal(t, []string{"d1"}, entries[1].MessageIDs)
	assert.Equal(t, "claude", entries[1].Agent)

	assert.Equal(t, "decide", entries[2].Action)
	assert.Equal(t, humanDecider, entries[2].Agent, "a decision is a human's")
	assert.JSONEq(t, `{"proposal_id":"`+proposal.ID+`","approve":true}`, entries[2].Args)
	assert.Equal(t, []string{"d1"}, entries[2].MessageIDs)
}

func TestAuditIsWrittenEvenWhenTheCallWasCancelled(t *testing.T) {
	t.Parallel()
	f := newFixture(allTiers(), inbox("m1"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _ = f.svc.Read(ctx, "m1")
	assert.Len(t, f.ledger.entries(), 1)
}

func TestListingValidatesItsArguments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(allTiers())

	_, err := f.svc.Proposals(ctx, "bogus")
	require.ErrorIs(t, err, ErrInvalidRequest)
	for _, status := range []models.ProposalStatus{"", models.ProposalPending, models.ProposalApplied, models.ProposalRejected, models.ProposalFailed} {
		_, err := f.svc.Proposals(ctx, status)
		require.NoError(t, err, status)
	}
	entries, err := f.svc.Audit(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestRefusedIsAuditedAsDenied(t *testing.T) {
	f := newFixture(models.AgentPolicy{Tiers: []models.AgentTier{models.AgentTierRead}})
	f.svc.Refused(models.WithAgentCaller(context.Background(), "mcp:probe"), "archive", "the policy does not grant the organize tier")

	entries := f.ledger.entries()
	require.NotEmpty(t, entries)
	assert.Equal(t, "mcp:probe", entries[0].Agent)
	assert.Equal(t, "archive", entries[0].Action)
	assert.Equal(t, "denied", entries[0].Outcome)
	assert.Contains(t, entries[0].Args, "organize tier")
}
