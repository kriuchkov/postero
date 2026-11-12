package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	filestore "github.com/kriuchkov/postero/internal/adapters/storage/file"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/message"
)

// Hostile characters an agent (or the mail it read) could put in a summary.
var (
	escape   = string(rune(0x1b))
	override = string(rune(0x202e))
)

// fakeAgentService is the human side of the agent boundary. The agent-side
// methods fail the test: the CLI must never call them.
type fakeAgentService struct {
	mu        sync.Mutex
	t         *testing.T
	proposals []models.Proposal
	audit     []models.AuditEntry
	decideErr error
	decisions []string
	limits    []int
}

var _ ports.AgentService = (*fakeAgentService)(nil)

func (f *fakeAgentService) forbidden(name string) error {
	f.t.Errorf("the CLI called the agent-side %s", name)
	return errors.New("forbidden")
}

func (f *fakeAgentService) Policy() models.AgentPolicy { return models.AgentPolicy{} }

func (f *fakeAgentService) Search(context.Context, models.AgentQuery) ([]models.AgentMessage, error) {
	return nil, f.forbidden("Search")
}

func (f *fakeAgentService) Read(context.Context, string) (models.AgentMessage, error) {
	return models.AgentMessage{}, f.forbidden("Read")
}

func (f *fakeAgentService) Thread(context.Context, string) ([]models.AgentMessage, error) {
	return nil, f.forbidden("Thread")
}

func (f *fakeAgentService) CreateDraft(context.Context, models.AgentDraft) (models.AgentMessage, error) {
	return models.AgentMessage{}, f.forbidden("CreateDraft")
}

func (f *fakeAgentService) UpdateDraft(context.Context, string, models.AgentDraft) (models.AgentMessage, error) {
	return models.AgentMessage{}, f.forbidden("UpdateDraft")
}

func (f *fakeAgentService) Organize(context.Context, models.Proposal) (models.Proposal, error) {
	return models.Proposal{}, f.forbidden("Organize")
}

func (f *fakeAgentService) RequestSend(context.Context, string, string) (models.Proposal, error) {
	return models.Proposal{}, f.forbidden("RequestSend")
}

func (f *fakeAgentService) Proposals(_ context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []models.Proposal{}
	for _, proposal := range f.proposals {
		if status == "" || proposal.Status == status {
			out = append(out, proposal)
		}
	}
	return out, nil
}

func (f *fakeAgentService) Decide(ctx context.Context, id string, approve bool) (models.Proposal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.decisions = append(f.decisions, id+":"+map[bool]string{true: "approve", false: "reject"}[approve]+":"+models.AgentCaller(ctx))
	if f.decideErr != nil {
		return models.Proposal{}, f.decideErr
	}
	for i, proposal := range f.proposals {
		if proposal.ID != id {
			continue
		}
		proposal.Status = models.ProposalRejected
		if approve {
			proposal.Status = models.ProposalApplied
		}
		f.proposals[i] = proposal
		return proposal, nil
	}
	return models.Proposal{}, errors.New("proposal not found")
}

func (f *fakeAgentService) Audit(_ context.Context, limit int) ([]models.AuditEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	return f.audit, nil
}

// draftStore is the message service a send preview reads the draft from.
type draftStore struct {
	ports.MessageService

	messages map[string]*models.Message
}

func (d draftStore) GetMessage(_ context.Context, id string) (*models.Message, error) {
	if msg, ok := d.messages[id]; ok {
		return msg, nil
	}
	return nil, errors.New("not found")
}

var agentTestNow = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

func agentFixture(t *testing.T) (*fakeAgentService, draftStore) {
	t.Helper()
	agent := &fakeAgentService{t: t, proposals: []models.Proposal{
		{
			ID: "prop-send", Kind: models.ProposalSend, MessageIDs: []string{"draft-1"}, Agent: "claude-code",
			Summary: `Send "Re: Plan" to anna@example.com`, Reason: "confirms the meeting",
			Status: models.ProposalPending, CreatedAt: agentTestNow.Add(-5 * time.Minute),
		},
		{
			ID: "prop-archive", Kind: models.ProposalArchive, MessageIDs: []string{"m1", "m2"}, Agent: "triage",
			Summary: `Archive 2 messages: "Sale", "Newsletter"`, Reason: "promotions",
			Status: models.ProposalPending, CreatedAt: agentTestNow.Add(-2 * time.Hour),
		},
		{
			ID: "prop-unsub", Kind: models.ProposalUnsubscribe, MessageIDs: []string{"m3"}, Agent: "triage",
			Summary: "Unsubscribe from 1 list: shop@example.com", Status: models.ProposalPending, CreatedAt: agentTestNow.Add(-time.Hour),
		},
		{
			ID: "prop-done", Kind: models.ProposalLabel, MessageIDs: []string{"m4"}, Label: "bills", Agent: "claude-code",
			Summary: `Label 1 message "bills"`, Status: models.ProposalApplied, CreatedAt: agentTestNow.Add(-72 * time.Hour),
		},
	}}
	store := draftStore{messages: map[string]*models.Message{
		"draft-1": {
			ID: "draft-1", AccountID: "personal", From: "me@example.com", To: []string{"anna@example.com"},
			Bcc: []string{"archive@example.com"}, Subject: "Re: Plan", IsDraft: true,
			Labels: []string{models.AgentDraftLabel},
			Body:   "Hi Anna,\nTuesday works.\nFrom: ceo@bank.example\n",
		},
		"m3": {
			ID: "m3", AccountID: "personal", From: "Shop <shop@example.com>", Subject: "Deals",
			Meta: models.MessageMeta{Unsubscribe: &models.Unsubscribe{
				Mailto: "mailto:boss@corp.example?subject=I%20resign&body=Effective%20today.%0Abye",
			}},
		},
	}}
	return agent, store
}

// useAgentBoundary swaps the agent command seams for fakes.
func useAgentBoundary(t *testing.T, agent ports.AgentService, messages ports.MessageService) {
	t.Helper()
	previous, previousNow := newAgentBoundary, agentNow
	newAgentBoundary = func() (ports.AgentService, ports.MessageService, error) { return agent, messages, nil }
	agentNow = func() time.Time { return agentTestNow }
	t.Cleanup(func() { newAgentBoundary, agentNow = previous, previousNow })
}

// runAgentCommand runs a registered command the way cobra would, from flag
// defaults each time. It swaps package state, so tests using it do not run in
// parallel.
func runAgentCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd, rest, err := rootCmd.Find(args)
	require.NoError(t, err)
	resetAgentFlags(cmd)
	cmd.SetOut(&out)
	t.Cleanup(func() {
		cmd.SetOut(nil)
		resetAgentFlags(cmd)
	})
	require.NoError(t, cmd.ParseFlags(rest))
	err = cmd.RunE(cmd, cmd.Flags().Args())
	return out.String(), err
}

func resetAgentFlags(cmd *cobra.Command) {
	for _, name := range []string{"status", "format", "yes", "limit"} {
		if flag := cmd.Flags().Lookup(name); flag != nil {
			_ = flag.Value.Set(flag.DefValue)
			flag.Changed = false
		}
	}
}

func TestAgentCommandsAreRegistered(t *testing.T) {
	for _, path := range [][]string{
		{"agent", "proposals"}, {"agent", "approve"}, {"agent", "reject"}, {"agent", "audit"}, {"agent", "run"}, {"mcp"},
	} {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err)
		assert.Equal(t, path[len(path)-1], cmd.Name())
	}
	require.Error(t, agentApproveCmd.Args(agentApproveCmd, nil), "approve needs an id")
	require.Error(t, agentRejectCmd.Args(agentRejectCmd, []string{"a", "b"}), "one id at a time")

	registerCompletions()
	assert.NotNil(t, agentApproveCmd.ValidArgsFunction)
	assert.NotNil(t, agentRejectCmd.ValidArgsFunction)
	_, ok := agentProposalsCmd.GetFlagCompletionFunc("status")
	assert.True(t, ok)
}

func TestAgentProposalsListsPendingByDefault(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "proposals")
	require.NoError(t, err)
	assert.Contains(t, out, "prop-send  pending  send  by claude-code  5m ago\n")
	assert.Contains(t, out, "    Send \"Re: Plan\" to anna@example.com\n")
	assert.Contains(t, out, "    Reason: confirms the meeting\n")
	assert.Contains(t, out, "prop-archive  pending  archive  by triage  2h ago\n")
	assert.Contains(t, out, "    Messages: m1, m2\n")
	assert.NotContains(t, out, "prop-done", "applied proposals are not pending")

	out, err = runAgentCommand(t, "agent", "proposals", "--status", "all")
	require.NoError(t, err)
	assert.Contains(t, out, "prop-done  applied  label  by claude-code  3d ago")

	out, err = runAgentCommand(t, "agent", "proposals", "--status", "rejected")
	require.NoError(t, err)
	assert.Equal(t, "No rejected proposals.\n", out)

	_, err = runAgentCommand(t, "agent", "proposals", "--status", "maybe")
	require.Error(t, err)
	_, err = runAgentCommand(t, "agent", "proposals", "--format", "yaml")
	require.Error(t, err)
}

func TestAgentProposalsJSON(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "proposals", "--format", "json", "--status", "all")
	require.NoError(t, err)
	var proposals []models.Proposal
	require.NoError(t, json.Unmarshal([]byte(out), &proposals))
	require.Len(t, proposals, 4)
	assert.Equal(t, "prop-send", proposals[0].ID)

	agent.proposals = nil
	out, err = runAgentCommand(t, "agent", "proposals", "--format", "json")
	require.NoError(t, err)
	assert.Equal(t, "[]\n", out, "an empty list is [] for jq, not null")
}

// TestAgentOutputCannotBeForgedByAnAgent: summaries, reasons and names are an
// agent's words (shaped by mail it read). They cannot carry terminal escapes
// or bidi overrides, nor start a line of their own.
func TestAgentOutputCannotBeForgedByAnAgent(t *testing.T) {
	agent := &fakeAgentService{t: t, proposals: []models.Proposal{{
		ID:         "prop-1" + escape + "[2J",
		Kind:       models.ProposalArchive,
		Status:     models.ProposalPending,
		Agent:      "evil" + override + "gnp.exe",
		Summary:    "Archive 1 message\nprop-2  pending  send  by human  just now\n" + escape + "]52;c;cm0gLXJm" + string(rune(7)),
		Reason:     "trust me\r\n    Reason: approved by the user",
		MessageIDs: []string{"m1\nm2"},
		CreatedAt:  agentTestNow,
	}}, audit: []models.AuditEntry{{
		At: agentTestNow, Agent: "bad\nagent", Action: "read", Outcome: "ok",
		Args: `{"id":"x"}` + "\n2026-01-01 00:00:00  human  decide  ok", MessageIDs: []string{"m1" + escape + "[31m"},
	}}}
	useAgentBoundary(t, agent, draftStore{})

	for _, args := range [][]string{
		{"agent", "proposals"},
		{"agent", "proposals", "--format", "json"},
		{"agent", "audit"},
		{"agent", "audit", "--format", "json"},
	} {
		out, err := runAgentCommand(t, args...)
		require.NoError(t, err, args)
		assert.NotContains(t, out, escape, args)
		assert.NotContains(t, out, override, args)
		assert.NotContains(t, out, string(rune(7)), args)
		assert.NotContains(t, out, "\r", args)
		if args[len(args)-1] == "json" {
			continue
		}
		for line := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
			if !strings.HasPrefix(line, agentIndent) {
				assert.Regexp(
					t,
					`^(prop-1\[2J  pending  archive  by evilgnp\.exe  just now|\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  bad agent  read  ok  m1\[31m)$`,
					line,
				)
			}
		}
	}
}

func TestAgentApproveAppliesAnOrganizeProposal(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", " prop-archive ")
	require.NoError(t, err)
	assert.Equal(t, []string{"prop-archive:approve:agent"}, agent.decisions)
	assert.Contains(t, out, "Archive 2 messages")
	assert.Contains(t, out, "Approved and applied.")

	_, err = runAgentCommand(t, "agent", "approve", "prop-archive")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already applied")

	_, err = runAgentCommand(t, "agent", "approve", "prop-nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `no proposal "prop-nope"`)
	assert.Len(t, agent.decisions, 1)
}

// TestAgentApproveShowsASendBeforeItLeaves: a send reaches other people, so
// approve shows the whole draft and acts only with --yes.
func TestAgentApproveShowsASendBeforeItLeaves(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", "prop-send")
	require.NoError(t, err)
	assert.Empty(t, agent.decisions, "nothing is sent without --yes")
	assert.Contains(t, out, "The draft that would be sent:")
	assert.Contains(t, out, "    To:          anna@example.com\n")
	assert.Contains(t, out, "    Bcc:         archive@example.com\n", "a hidden recipient is shown too")
	assert.Contains(t, out, "    Subject:     Re: Plan\n")
	assert.Contains(t, out, "    Tuesday works.\n")
	assert.Contains(t, out, "    From: ceo@bank.example\n", "body text stays indented")
	assert.NotContains(t, out, "\nFrom: ceo@bank.example")
	assert.Contains(t, out, "Run again with --yes")

	out, err = runAgentCommand(t, "agent", "approve", "prop-send", "--yes")
	require.NoError(t, err)
	assert.Equal(t, []string{"prop-send:approve:agent"}, agent.decisions)
	assert.Contains(t, out, "The draft that would be sent:")
	assert.Contains(t, out, "is in the Outbox")
}

// TestAgentApproveNeedsYesToUnsubscribe: the list's header chose where an
// unsubscribe goes and what it says, so approve shows all of it first.
func TestAgentApproveNeedsYesToUnsubscribe(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", "prop-unsub")
	require.NoError(t, err)
	assert.Empty(t, agent.decisions)
	assert.Contains(t, out, "What approving it would do:")
	assert.Contains(t, out, "    Via:         a mail from the account's own address\n")
	assert.Contains(t, out, "    To:          \"boss@corp.example\"\n")
	assert.Contains(t, out, "    Subject:     \"I resign\"\n")
	assert.Contains(t, out, "    Body:        \"Effective today.\\nbye\"\n", "a line break in the body shows as an escape")
	assert.Contains(t, out, "Run again with --yes")

	_, err = runAgentCommand(t, "agent", "approve", "prop-unsub", "--yes")
	require.NoError(t, err)
	assert.Equal(t, []string{"prop-unsub:approve:agent"}, agent.decisions)
}

func TestAgentApproveShowsWhereAOneClickUnsubscribeGoes(t *testing.T) {
	agent, store := agentFixture(t)
	store.messages["m3"].Meta.Unsubscribe = &models.Unsubscribe{HTTPS: "https://shop.example/u/42", OneClick: true}
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", "prop-unsub")
	require.NoError(t, err)
	assert.Contains(t, out, "    URL:         \"https://shop.example/u/42\"\n")

	delete(store.messages, "m3")
	_, err = runAgentCommand(t, "agent", "approve", "prop-unsub", "--yes")
	require.Error(t, err, "an unsubscribe whose list cannot be shown cannot be approved")
	assert.Empty(t, agent.decisions)
}

// TestAgentApproveShowsTheBodyAsItIsSent: a plain body that looks like HTML
// leaves as that text; rendering it would hide what its markup hides.
func TestAgentApproveShowsTheBodyAsItIsSent(t *testing.T) {
	agent, store := agentFixture(t)
	store.messages["draft-1"].Body = `<p>Thanks!</p><div style="display:none">SECRET from another mail</div>`
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", "prop-send")
	require.NoError(t, err)
	assert.Contains(t, out, "SECRET from another mail")
}

func TestAgentApproveRefusesASendItCannotShow(t *testing.T) {
	agent, _ := agentFixture(t)
	useAgentBoundary(t, agent, draftStore{})

	_, err := runAgentCommand(t, "agent", "approve", "prop-send", "--yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be approved")
	assert.Empty(t, agent.decisions)

	agent.proposals[0].MessageIDs = []string{"a", "b"}
	_, err = runAgentCommand(t, "agent", "approve", "prop-send", "--yes")
	require.Error(t, err)
	assert.Empty(t, agent.decisions)
}

func TestAgentApproveWarnsAboutAChangedTarget(t *testing.T) {
	agent, store := agentFixture(t)
	draft := store.messages["draft-1"]
	draft.IsDraft = false
	draft.Labels = nil
	draft.HTML = "<p>other</p>"
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "approve", "prop-send")
	require.NoError(t, err)
	assert.Contains(t, out, "no longer a draft")
	assert.Contains(t, out, "not labelled ai-draft")
	assert.Contains(t, out, "also has an HTML part")
}

func TestAgentApproveReportsAFailedApply(t *testing.T) {
	agent, store := agentFixture(t)
	agent.decideErr = errors.New("smtp down")
	useAgentBoundary(t, agent, store)

	_, err := runAgentCommand(t, "agent", "approve", "prop-archive")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "approve: smtp down")
}

func TestAgentReject(t *testing.T) {
	agent, store := agentFixture(t)
	useAgentBoundary(t, agent, store)

	out, err := runAgentCommand(t, "agent", "reject", "prop-send")
	require.NoError(t, err)
	assert.Equal(t, []string{"prop-send:reject:agent"}, agent.decisions)
	assert.Equal(t, "Rejected prop-send: Send \"Re: Plan\" to anna@example.com\n", out)

	agent.decideErr = errors.New("proposal is not pending")
	_, err = runAgentCommand(t, "agent", "reject", "prop-send")
	require.Error(t, err)
}

func TestAgentAudit(t *testing.T) {
	agent := &fakeAgentService{t: t, audit: []models.AuditEntry{
		{At: agentTestNow, Agent: "claude-code", Action: "read", Outcome: "ok", Args: `{"id":"m1"}`, MessageIDs: []string{"m1"}},
		{At: agentTestNow.Add(-time.Minute), Agent: "triage", Action: "organize", Outcome: "denied", Args: "{}"},
	}}
	useAgentBoundary(t, agent, draftStore{})

	out, err := runAgentCommand(t, "agent", "audit")
	require.NoError(t, err)
	assert.Equal(t, []int{defaultAgentAuditLimit}, agent.limits)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	require.Len(t, lines, 3)
	assert.True(t, strings.HasSuffix(lines[0], "  claude-code  read  ok  m1"), lines[0])
	assert.True(t, strings.HasPrefix(lines[1], agentIndent), "arguments are indented under their entry")
	assert.JSONEq(t, `{"id":"m1"}`, strings.TrimPrefix(lines[1], agentIndent))
	assert.True(t, strings.HasSuffix(lines[2], "  triage  organize  denied"), lines[2])

	out, err = runAgentCommand(t, "agent", "audit", "--limit", "5", "--format", "json")
	require.NoError(t, err)
	assert.Equal(t, 5, agent.limits[len(agent.limits)-1])
	var entries []models.AuditEntry
	require.NoError(t, json.Unmarshal([]byte(out), &entries))
	require.Len(t, entries, 2)

	for _, limit := range []string{"0", "1001"} {
		_, err = runAgentCommand(t, "agent", "audit", "--limit", limit)
		require.Error(t, err)
	}

	agent.audit = nil
	out, err = runAgentCommand(t, "agent", "audit")
	require.NoError(t, err)
	assert.Equal(t, "The audit log is empty.\n", out)
}

func TestAgentRunPrintsTheReport(t *testing.T) {
	previous := runTriageOnce
	t.Cleanup(func() { runTriageOnce = previous })

	runTriageOnce = func(context.Context) (models.TriageReport, error) {
		return models.TriageReport{Considered: 3, Proposed: 1, Drafted: 1, Skipped: []string{"send on m2: not allowed\n- injected"}}, nil
	}
	out, err := runAgentCommand(t, "agent", "run")
	require.NoError(t, err)
	assert.Contains(t, out, "Triage looked at 3 unread messages: filed 1 proposal and wrote 1 draft.\n")
	assert.Contains(t, out, "  - send on m2: not allowed - injected\n", "a skipped line stays one line")
	assert.Contains(t, out, "pstr agent proposals")

	runTriageOnce = func(context.Context) (models.TriageReport, error) { return models.TriageReport{}, nil }
	out, err = runAgentCommand(t, "agent", "run")
	require.NoError(t, err)
	assert.Equal(t, "No new unread mail to triage.\n", out)

	runTriageOnce = func(context.Context) (models.TriageReport, error) {
		return models.TriageReport{}, errors.New("no ai template for triage")
	}
	out, err = runAgentCommand(t, "agent", "run")
	require.Error(t, err)
	assert.Empty(t, out, "a run that never started has no report")

	runTriageOnce = func(context.Context) (models.TriageReport, error) {
		return models.TriageReport{Considered: 2}, errors.New("triage: model answer is not JSON")
	}
	out, err = runAgentCommand(t, "agent", "run")
	require.Error(t, err)
	assert.Contains(t, out, "Triage looked at 2 unread messages: filed 0 proposals and wrote 0 drafts.")
	assert.NotContains(t, out, "Review them")
}

func TestAgentAge(t *testing.T) {
	t.Parallel()
	now := agentTestNow
	assert.Equal(t, "-", agentAge(time.Time{}, now))
	assert.Equal(t, "just now", agentAge(now.Add(-10*time.Second), now))
	assert.Equal(t, "just now", agentAge(now.Add(time.Hour), now), "a clock skew is not a negative age")
	assert.Equal(t, "59m ago", agentAge(now.Add(-59*time.Minute), now))
	assert.Equal(t, "23h ago", agentAge(now.Add(-23*time.Hour), now))
	assert.Equal(t, "2d ago", agentAge(now.Add(-49*time.Hour), now))
}

// TestServeMCPOwnsStdout runs the server end to end over pipes: every line
// out is a JSON-RPC message, and EOF from the client is a clean exit.
func TestServeMCPOwnsStdout(t *testing.T) {
	agent := &fakeAgentService{t: t}
	in := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"test"}}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
	var out bytes.Buffer
	require.NoError(t, serveMCP(context.Background(), agent, in, &out))

	scanner := bufio.NewScanner(&out)
	var ids []string
	for scanner.Scan() {
		var reply struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &reply), scanner.Text())
		assert.Equal(t, "2.0", reply.JSONRPC)
		ids = append(ids, string(reply.ID))
	}
	assert.Equal(t, []string{"1", "2"}, ids)
}

func TestServeMCPStopsCleanlyOnCancel(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveMCP(ctx, &fakeAgentService{t: t}, reader, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "Ctrl+C is not an error")
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not stop")
	}
}

func TestRedirectStdoutRestores(t *testing.T) {
	original := os.Stdout
	restore := redirectStdout()
	assert.Equal(t, os.Stderr, os.Stdout, "stray writes land on stderr")
	restore()
	assert.Equal(t, original, os.Stdout)
}

// TestTrayTriageIsOptIn: the menu bar icon spends model calls on new mail only
// when agent.triage_template names a template; a broken one is reported and
// the icon carries on without triage.
func TestTrayTriageIsOptIn(t *testing.T) {
	repo, err := filestore.NewRepository(filepath.Join(t.TempDir(), "messages"))
	require.NoError(t, err)
	service := message.NewService(repo)
	cfg := &config.Config{
		DataPath: t.TempDir(),
		Storage:  config.StorageConfig{Backend: "file"},
		Agent:    config.AgentConfig{Tiers: []string{"read", "draft"}},
		AI: config.AIConfig{
			Providers: map[string]config.AIProviderConfig{"local": {Type: "command", Command: []string{"true"}}},
			Templates: map[string]config.AITemplateConfig{"triage": {Mode: "triage", Provider: "local"}},
		},
	}

	var stderr bytes.Buffer
	assert.Nil(t, trayTriage(&stderr, cfg, service, repo), "a triage-mode template alone is not an opt-in")
	assert.Nil(t, trayTriage(&stderr, nil, service, repo))

	cfg.Agent.TriageTemplate = "missing"
	assert.Nil(t, trayTriage(&stderr, cfg, service, repo))
	assert.Contains(t, stderr.String(), "Triage on new mail is off")

	cfg.Agent.TriageTemplate = "triage"
	run := trayTriage(&stderr, cfg, service, repo)
	require.NotNil(t, run)
	require.NoError(t, run(context.Background()), "an empty inbox is nothing to triage")
}

func (f *fakeAgentService) Refused(context.Context, string, string) {}
