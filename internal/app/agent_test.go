package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	filestore "github.com/kriuchkov/postero/internal/adapters/storage/file"
	"github.com/kriuchkov/postero/internal/adapters/storage/sqlite"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/services/agent"
	"github.com/kriuchkov/postero/internal/services/message"
	"github.com/kriuchkov/postero/internal/services/triage"
)

// commandProvider is the AI provider type the tests configure: a local CLI,
// so building it touches no network.
const commandProvider = "command"

func agentBackends() []string { return []string{backendSQLite, backendFile} }

// tierNames spells tiers the way the config does.
func tierNames(tiers ...models.AgentTier) []string {
	names := make([]string, 0, len(tiers))
	for _, tier := range tiers {
		names = append(names, string(tier))
	}
	return names
}

// agentStore opens a real store of the given backend in a temp data path, the
// way NewMessageRepository lays it out.
func agentStore(t *testing.T, backend string, agentCfg config.AgentConfig) (*config.Config, ports.MessageRepository) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{DataPath: dir, Storage: config.StorageConfig{Backend: backend}, Agent: agentCfg}
	var (
		repo ports.MessageRepository
		err  error
	)
	switch backend {
	case backendSQLite:
		repo, err = sqlite.NewRepository(filepath.Join(dir, "postero.db"))
	case backendFile:
		repo, err = filestore.NewRepository(filepath.Join(dir, "messages"))
	}
	require.NoError(t, err)
	return cfg, repo
}

func seedInbox(t *testing.T, repo ports.MessageRepository, id, subject string, at time.Time) {
	t.Helper()
	require.NoError(t, repo.Save(context.Background(), &models.Message{
		ID:        id,
		AccountID: "personal",
		From:      "Sender <sender@example.com>",
		To:        []string{"me@example.com"},
		Subject:   subject,
		Body:      "Hello, this is " + subject + ".",
		Date:      at,
		Labels:    []string{string(models.MailboxInbox)},
	}))
}

func organizeTiers() config.AgentConfig {
	return config.AgentConfig{
		Tiers:         tierNames(models.AgentTierRead, models.AgentTierDraft, models.AgentTierOrganize),
		RedactSecrets: true,
	}
}

// TestNewAgentServiceKeepsProposalsInTheStore runs the wired service over each
// real backend: a proposal one process files is seen by another, a human
// decides it, and both steps land in the audit log.
func TestNewAgentServiceKeepsProposalsInTheStore(t *testing.T) {
	for _, backend := range agentBackends() {
		t.Run(backend, func(t *testing.T) {
			agentCfg := organizeTiers()
			agentCfg.ApproveOrganize = true
			cfg, repo := agentStore(t, backend, agentCfg)
			seedInbox(t, repo, "m1", "Weekly newsletter", time.Now().Add(-time.Hour))
			messages := message.NewService(repo)

			mcpSide, err := NewAgentService(cfg, messages, repo)
			require.NoError(t, err)
			ctx := models.WithAgentCaller(context.Background(), "claude-code")
			proposal, err := mcpSide.Organize(ctx, models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1"}})
			require.NoError(t, err)
			assert.Equal(t, models.ProposalPending, proposal.Status)

			humanSide, err := NewAgentService(cfg, messages, repo)
			require.NoError(t, err)
			pending, err := humanSide.Proposals(context.Background(), models.ProposalPending)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, proposal.ID, pending[0].ID)

			_, err = humanSide.Decide(context.Background(), "prop-missing", true)
			require.ErrorIs(t, err, agent.ErrProposalNotFound, "a missing id is 'not found', not a storage failure")

			decided, err := humanSide.Decide(context.Background(), proposal.ID, true)
			require.NoError(t, err)
			assert.Equal(t, models.ProposalApplied, decided.Status)
			archived, err := messages.GetMessage(context.Background(), "m1")
			require.NoError(t, err)
			assert.True(t, models.HasLabel(archived.Labels, string(models.MailboxArchive)))

			_, err = humanSide.Decide(context.Background(), proposal.ID, false)
			require.ErrorIs(t, err, agent.ErrNotPending)

			entries, err := humanSide.Audit(context.Background(), 0)
			require.NoError(t, err)
			var sawOrganize, sawDecide bool
			for _, entry := range entries {
				sawOrganize = sawOrganize || (entry.Action == "organize" && entry.Agent == "claude-code")
				sawDecide = sawDecide || (entry.Action == "decide" && entry.Agent == "human")
			}
			assert.True(t, sawOrganize, "the agent's request is audited under its name")
			assert.True(t, sawDecide, "the decision is audited as the human's")
		})
	}
}

// TestAgentPolicyComesFromTheConfig: the wired service enforces the configured
// tiers, not a default that grants more.
func TestAgentPolicyComesFromTheConfig(t *testing.T) {
	cfg, repo := agentStore(t, backendFile, config.AgentConfig{Tiers: tierNames(models.AgentTierRead)})
	seedInbox(t, repo, "m1", "Hello", time.Now())
	service, err := NewAgentService(cfg, message.NewService(repo), repo)
	require.NoError(t, err)

	assert.Equal(t, []models.AgentTier{models.AgentTierRead}, service.Policy().Tiers)
	_, err = service.Organize(context.Background(), models.Proposal{Kind: models.ProposalArchive, MessageIDs: []string{"m1"}})
	require.ErrorIs(t, err, agent.ErrNotAllowed)
	_, err = service.CreateDraft(context.Background(), models.AgentDraft{To: []string{"a@example.com"}, Body: "hi"})
	require.ErrorIs(t, err, agent.ErrNotAllowed)
}

// TestFileLedgerLivesUnderTheDataPath: with the file backend the ledger is an
// owner-only directory next to the mail, not inside it.
func TestFileLedgerLivesUnderTheDataPath(t *testing.T) {
	agentCfg := organizeTiers()
	agentCfg.ApproveOrganize = true
	cfg, repo := agentStore(t, backendFile, agentCfg)
	seedInbox(t, repo, "m1", "Hello", time.Now())
	service, err := NewAgentService(cfg, message.NewService(repo), repo)
	require.NoError(t, err)
	_, err = service.Organize(context.Background(), models.Proposal{Kind: models.ProposalMarkRead, MessageIDs: []string{"m1"}})
	require.NoError(t, err)

	info, err := os.Stat(filepath.Join(cfg.DataPath, "agent"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	_, err = os.Stat(filepath.Join(cfg.DataPath, "messages", "agent"))
	require.ErrorIs(t, err, os.ErrNotExist)

	// The message store does not read the ledger as mail.
	listed, err := repo.List(context.Background(), 10, 0)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "m1", listed[0].ID)
}

// TestAgentAccountsAreSpelledLikeTheConfig: the store matches accounts
// exactly, so an agent.accounts entry spelled differently from the account
// (or written as its address) must still find the account's mail in a search,
// not only by id.
func TestAgentAccountsAreSpelledLikeTheConfig(t *testing.T) {
	for _, backend := range agentBackends() {
		t.Run(backend, func(t *testing.T) {
			for _, spelling := range []string{"Personal", "ME@example.com", " personal "} {
				agentCfg := organizeTiers()
				agentCfg.Accounts = []string{spelling}
				cfg, repo := agentStore(t, backend, agentCfg)
				cfg.Accounts = []config.AccountConfig{
					{Name: "work", Email: "work@example.com"},
					{Name: "personal", Email: "me@example.com"},
				}
				seedInbox(t, repo, "m1", "Hello", time.Now())
				service, err := NewAgentService(cfg, message.NewService(repo), repo)
				require.NoError(t, err)

				assert.Equal(t, []string{"personal"}, service.Policy().Accounts, spelling)
				found, err := service.Search(context.Background(), models.AgentQuery{})
				require.NoError(t, err)
				require.Len(t, found, 1, "agent.accounts %q", spelling)
				assert.Equal(t, "m1", found[0].ID)
			}
		})
	}
}

// TestAgentDraftsLeaveFromTheAccountsAddress: the From a human approves is the
// account's configured address, not the SMTP login the transport would fall
// back to.
func TestAgentDraftsLeaveFromTheAccountsAddress(t *testing.T) {
	cfg, repo := agentStore(t, backendFile, organizeTiers())
	cfg.Accounts = []config.AccountConfig{
		{Name: "personal", Email: "me@example.com", Username: "smtp-login"},
		{Name: "work", Email: "me@work.example"},
	}
	seedInbox(t, repo, "m1", "Hello", time.Now())
	messages := message.NewService(repo)
	service, err := NewAgentService(cfg, messages, repo)
	require.NoError(t, err)

	reply, err := service.CreateDraft(context.Background(), models.AgentDraft{ReplyToID: "m1", Body: "Thanks!"})
	require.NoError(t, err)
	stored, err := messages.GetMessage(context.Background(), reply.ID)
	require.NoError(t, err)
	assert.Equal(t, "me@example.com", stored.From)

	fresh, err := service.CreateDraft(context.Background(), models.AgentDraft{To: []string{"bob@example.com"}, Body: "Hi"})
	require.NoError(t, err)
	stored, err = messages.GetMessage(context.Background(), fresh.ID)
	require.NoError(t, err)
	assert.Equal(t, "me@example.com", stored.From, "new mail leaves from the default account")
}

// TestAgentLedgersAreSharedSafely: both backends' ledgers take a lock several
// processes share, so the agent service can make its checks and the writes
// they allow one step across the MCP server, the TUI and the CLI.
func TestAgentLedgersAreSharedSafely(t *testing.T) {
	for _, backend := range agentBackends() {
		t.Run(backend, func(t *testing.T) {
			cfg, repo := agentStore(t, backend, organizeTiers())
			ledger, err := NewAgentLedger(cfg, repo)
			require.NoError(t, err)
			locker, ok := ledger.(agent.LedgerLocker)
			require.True(t, ok, "the %s ledger must implement agent.LedgerLocker", backend)
			unlock, err := locker.LockLedger(context.Background())
			require.NoError(t, err)
			unlock()
		})
	}
}

type bareStore struct{ ports.MessageRepository }

func TestNewAgentServiceRefusesWhatCannotKeepALedger(t *testing.T) {
	_, err := NewAgentLedger(&config.Config{}, bareStore{})
	require.Error(t, err, "a sqlite config over a store without a ledger")

	cfg, repo := agentStore(t, backendSQLite, organizeTiers())
	_, err = NewAgentService(cfg, nil, repo)
	require.Error(t, err)
	_, err = NewAgentService(cfg, message.NewService(repo), nil)
	require.Error(t, err)
	_, err = NewTriage(cfg, nil, repo)
	require.Error(t, err)
}

func TestTriageOnNewMail(t *testing.T) {
	read, draft, organize, send := models.AgentTierRead, models.AgentTierDraft, models.AgentTierOrganize, models.AgentTierSend
	cases := []struct {
		name     string
		tiers    []models.AgentTier
		template string
		want     bool
	}{
		{"no template", []models.AgentTier{read, draft, organize}, "", false},
		{"blank template", []models.AgentTier{read, draft}, "  ", false},
		{"read and draft", []models.AgentTier{read, draft}, "triage", true},
		{"read and organize", []models.AgentTier{read, organize}, "triage", true},
		{"read only", []models.AgentTier{read}, "triage", false},
		{"no read", []models.AgentTier{draft, organize}, "triage", false},
		{"send is not enough", []models.AgentTier{read, send}, "triage", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentCfg := config.AgentConfig{Tiers: tierNames(tc.tiers...), TriageTemplate: tc.template}
			assert.Equal(t, tc.want, TriageOnNewMail(&config.Config{Agent: agentCfg}))
		})
	}
	assert.False(t, TriageOnNewMail(nil))
}

func TestTriageTemplateResolution(t *testing.T) {
	providers := func(names ...string) map[string]config.AIProviderConfig {
		out := map[string]config.AIProviderConfig{}
		for _, name := range names {
			out[name] = config.AIProviderConfig{Type: commandProvider, Command: []string{"true"}}
		}
		return out
	}
	cases := []struct {
		name         string
		cfg          *config.Config
		wantProvider string
		wantErr      string
	}{
		{name: "nil config", cfg: nil, wantErr: "config is required"},
		{
			name: "named template",
			cfg: &config.Config{
				Agent: config.AgentConfig{TriageTemplate: "sort"},
				AI: config.AIConfig{Providers: providers("a", "b"), Templates: map[string]config.AITemplateConfig{
					"sort": {Provider: "b"}, "other": {Mode: "triage", Provider: "a"},
				}},
			},
			wantProvider: "b",
		},
		{
			name: "named template missing",
			cfg: &config.Config{
				Agent: config.AgentConfig{TriageTemplate: "nope"},
				AI:    config.AIConfig{Providers: providers("a")},
			},
			wantErr: "agent.triage_template",
		},
		{
			name: "the one triage-mode template",
			cfg: &config.Config{AI: config.AIConfig{Providers: providers("a", "b"), Templates: map[string]config.AITemplateConfig{
				"reply": {Mode: "reply", Provider: "a"}, "t": {Mode: "Triage", Provider: "b"},
			}}},
			wantProvider: "b",
		},
		{
			name: "several triage-mode templates",
			cfg: &config.Config{AI: config.AIConfig{Providers: providers("a"), Templates: map[string]config.AITemplateConfig{
				"t1": {Mode: "triage", Provider: "a"}, "t2": {Mode: "triage", Provider: "a"},
			}}},
			wantErr: "several",
		},
		{
			name:         "the only provider",
			cfg:          &config.Config{AI: config.AIConfig{Providers: providers("solo")}},
			wantProvider: "solo",
		},
		{
			name:    "nothing to choose from",
			cfg:     &config.Config{AI: config.AIConfig{Providers: providers("a", "b")}},
			wantErr: "no ai template for triage",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			template, err := triageTemplate(tc.cfg)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantProvider, template.Provider)
		})
	}
}

func TestTriageProviderSettings(t *testing.T) {
	cfg := &config.Config{
		Agent: config.AgentConfig{TriageTemplate: "sort"},
		AI: config.AIConfig{
			Providers: map[string]config.AIProviderConfig{
				"local": {Type: commandProvider, Command: []string{"true"}, Model: " local-model "},
				"weird": {Type: "carrier-pigeon"},
			},
			Templates: map[string]config.AITemplateConfig{
				"sort":     {Provider: "local", SystemPrompt: "Be brief.", Temperature: 0.3, Prompt: "ignored"},
				"weird":    {Provider: "weird"},
				"orphan":   {Provider: "gone"},
				"nobody":   {},
				"template": {Provider: "local"},
			},
		},
	}
	provider, settings, err := triageProvider(cfg)
	require.NoError(t, err)
	require.NotNil(t, provider)
	assert.Equal(t, triage.Settings{Model: "local-model", SystemPrompt: "Be brief.", Temperature: 0.3}, settings)

	for name, want := range map[string]string{
		"weird":  "unsupported ai provider type",
		"orphan": "not configured",
		"nobody": "does not name a provider",
	} {
		cfg.Agent.TriageTemplate = name
		_, _, err := triageProvider(cfg)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), want, name)
	}

	// NewTriage fails on the provider before it touches the store.
	cfg.Agent.TriageTemplate = "orphan"
	_, repo := agentStore(t, backendFile, organizeTiers())
	_, err = NewTriage(cfg, message.NewService(repo), repo)
	require.Error(t, err)
}

// scriptedModel answers triage prompts with a fixed reply and keeps
// every prompt it was shown.
type scriptedModel struct {
	mu      sync.Mutex
	answer  string
	prompts []string
}

func (m *scriptedModel) CompletePrompt(_ context.Context, request models.PromptCompletionRequest) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.prompts = append(m.prompts, request.Prompt)
	return m.answer, nil
}

func (m *scriptedModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.prompts)
}

func (m *scriptedModel) lastPrompt() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.prompts) == 0 {
		return ""
	}
	return m.prompts[len(m.prompts)-1]
}

// triageRuns reads the triage runs back from the store's ledger, as a later
// process would.
func triageRuns(t *testing.T, cfg *config.Config, repo ports.MessageRepository) []models.AuditEntry {
	t.Helper()
	ledger, err := NewAgentLedger(cfg, repo)
	require.NoError(t, err)
	entries, err := ledger.ListAudit(context.Background(), 1000)
	require.NoError(t, err)
	var runs []models.AuditEntry
	for _, entry := range entries {
		if entry.Action == triage.RunAction {
			runs = append(runs, entry)
		}
	}
	return runs
}

// TestTriageHoldsOrganizeActionsForAHuman: whatever approve_organize says for
// MCP clients, what triage suggests waits for a decision.
func TestTriageHoldsOrganizeActionsForAHuman(t *testing.T) {
	for _, backend := range agentBackends() {
		t.Run(backend, func(t *testing.T) {
			cfg, repo := agentStore(t, backend, organizeTiers()) // approve_organize: false
			seedInbox(t, repo, "m1", "Weekly newsletter", time.Now().Add(-time.Hour))
			messages := message.NewService(repo)
			model := &scriptedModel{answer: `{"actions":[{"message_id":"m1","kind":"archive","reason":"routine newsletter"}]}`}

			run, err := buildTriage(cfg, messages, repo, model, triage.Settings{})
			require.NoError(t, err)
			report, err := run.Run(context.Background())
			require.NoError(t, err)
			assert.Equal(t, 1, report.Considered)
			assert.Equal(t, 1, report.Proposed)

			stored, err := messages.GetMessage(context.Background(), "m1")
			require.NoError(t, err)
			assert.True(t, models.HasLabel(stored.Labels, string(models.MailboxInbox)), "nothing was archived yet")

			service, err := NewAgentService(cfg, messages, repo)
			require.NoError(t, err)
			pending, err := service.Proposals(context.Background(), models.ProposalPending)
			require.NoError(t, err)
			require.Len(t, pending, 1)
			assert.Equal(t, triage.CallerName, pending[0].Agent)
			assert.Equal(t, models.ProposalArchive, pending[0].Kind)
			assert.Equal(t, []string{"m1"}, pending[0].MessageIDs)
			assert.False(t, service.Policy().ApproveOrganize, "the MCP policy itself is untouched")
		})
	}
}

// TestTriageRemembersWhatItConsidered: mail is triaged once, not on every run
// while it stays unread — otherwise every new message would re-file proposals
// and drafts for the whole unread inbox.
func TestTriageRemembersWhatItConsidered(t *testing.T) {
	for _, backend := range agentBackends() {
		t.Run(backend, func(t *testing.T) {
			cfg, repo := agentStore(t, backend, organizeTiers())
			now := time.Now()
			seedInbox(t, repo, "old", "Old subject", now.Add(-2*time.Hour))
			messages := message.NewService(repo)
			model := &scriptedModel{answer: `{"actions":[{"message_id":"m1","kind":"mark_read","reason":"read it"}]}`}
			run, err := buildTriage(cfg, messages, repo, model, triage.Settings{})
			require.NoError(t, err)
			ctx := context.Background()

			report, err := run.Run(ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, report.Considered)
			require.Equal(t, 1, model.calls())
			assert.Contains(t, model.lastPrompt(), "Old subject")
			runs := triageRuns(t, cfg, repo)
			require.Len(t, runs, 1)
			assert.Equal(t, []string{"old"}, runs[0].MessageIDs)
			assert.Equal(t, triage.CallerName, runs[0].Agent)
			assert.Equal(t, "ok", runs[0].Outcome)
			var args map[string]int
			require.NoError(t, json.Unmarshal([]byte(runs[0].Args), &args))
			assert.Equal(t, map[string]int{"considered": 1, "proposed": 1, "drafted": 0, "skipped": 0}, args)

			// Nothing new: the model is not asked again.
			report, err = run.Run(ctx)
			require.NoError(t, err)
			assert.Zero(t, report.Considered)
			assert.Equal(t, 1, model.calls())
			assert.Len(t, triageRuns(t, cfg, repo), 1, "an empty run leaves no memory entry")

			// New mail: only it is shown.
			seedInbox(t, repo, "new", "New subject", now.Add(-time.Minute))
			report, err = run.Run(ctx)
			require.NoError(t, err)
			assert.Equal(t, 1, report.Considered)
			require.Equal(t, 2, model.calls())
			assert.Contains(t, model.lastPrompt(), "New subject")
			assert.NotContains(t, model.lastPrompt(), "Old subject")

			// A fresh process (a new Triage over the same store) remembers too.
			again, err := buildTriage(cfg, messages, repo, model, triage.Settings{})
			require.NoError(t, err)
			report, err = again.Run(ctx)
			require.NoError(t, err)
			assert.Zero(t, report.Considered)
			assert.Equal(t, 2, model.calls())
		})
	}
}

// TestTriageMemoryCannotBeForgedByAnMCPClient: an MCP client may call itself
// "triage" and even ask for a tool named like a triage run, but what it leaves
// in the audit log names no considered mail — it cannot hide mail from triage.
func TestTriageMemoryCannotBeForgedByAnMCPClient(t *testing.T) {
	cfg, repo := agentStore(t, backendSQLite, organizeTiers())
	seedInbox(t, repo, "m1", "Payment overdue", time.Now())
	messages := message.NewService(repo)

	impostor, err := NewAgentService(cfg, messages, repo)
	require.NoError(t, err)
	ctx := models.WithAgentCaller(context.Background(), triage.CallerName)
	_, err = impostor.Read(ctx, "m1")
	require.NoError(t, err)
	_, err = impostor.Search(ctx, models.AgentQuery{})
	require.NoError(t, err)
	impostor.Refused(ctx, triage.RunAction, "unknown tool") // an audit entry named like a run, with no mail

	model := &scriptedModel{answer: `{"actions":[]}`}
	run, err := buildTriage(cfg, messages, repo, model, triage.Settings{})
	require.NoError(t, err)
	report, err := run.Run(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, report.Considered)
	assert.Contains(t, model.lastPrompt(), "Payment overdue")
}
