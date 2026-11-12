package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// agentServiceStub is a fake AgentService: a ledger of proposals the TUI can
// list and decide, recording every call it gets.
type agentServiceStub struct {
	proposals    []models.Proposal
	listErr      error
	listStatuses []models.ProposalStatus
	decideCalls  []decideCall
	decideErr    error
	// failApply makes an approval come back failed with this error text.
	failApply string
}

type decideCall struct {
	id      string
	approve bool
}

func (s *agentServiceStub) Policy() models.AgentPolicy { return models.AgentPolicy{} }

func (s *agentServiceStub) Search(context.Context, models.AgentQuery) ([]models.AgentMessage, error) {
	return nil, errors.New("not used by the TUI")
}

func (s *agentServiceStub) Read(context.Context, string) (models.AgentMessage, error) {
	return models.AgentMessage{}, errors.New("not used by the TUI")
}

func (s *agentServiceStub) Thread(context.Context, string) ([]models.AgentMessage, error) {
	return nil, errors.New("not used by the TUI")
}

func (s *agentServiceStub) CreateDraft(context.Context, models.AgentDraft) (models.AgentMessage, error) {
	return models.AgentMessage{}, errors.New("not used by the TUI")
}

func (s *agentServiceStub) UpdateDraft(context.Context, string, models.AgentDraft) (models.AgentMessage, error) {
	return models.AgentMessage{}, errors.New("not used by the TUI")
}

func (s *agentServiceStub) Organize(context.Context, models.Proposal) (models.Proposal, error) {
	return models.Proposal{}, errors.New("not used by the TUI")
}

func (s *agentServiceStub) RequestSend(context.Context, string, string) (models.Proposal, error) {
	return models.Proposal{}, errors.New("not used by the TUI")
}

func (s *agentServiceStub) Proposals(_ context.Context, status models.ProposalStatus) ([]models.Proposal, error) {
	s.listStatuses = append(s.listStatuses, status)
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []models.Proposal
	for _, proposal := range s.proposals {
		if status == "" || proposal.Status == status {
			out = append(out, proposal)
		}
	}
	return out, nil
}

func (s *agentServiceStub) Decide(_ context.Context, id string, approve bool) (models.Proposal, error) {
	s.decideCalls = append(s.decideCalls, decideCall{id: id, approve: approve})
	if s.decideErr != nil {
		return models.Proposal{}, s.decideErr
	}
	for i := range s.proposals {
		if s.proposals[i].ID != id {
			continue
		}
		switch {
		case !approve:
			s.proposals[i].Status = models.ProposalRejected
		case s.failApply != "":
			// Like agent.Service: the failed apply is stored on the proposal
			// and reported as an error as well.
			s.proposals[i].Status = models.ProposalFailed
			s.proposals[i].Error = s.failApply
			return s.proposals[i], errors.Wrap(errors.New(s.failApply), string(s.proposals[i].Kind))
		default:
			s.proposals[i].Status = models.ProposalApplied
		}
		return s.proposals[i], nil
	}
	return models.Proposal{}, errors.New("no such proposal")
}

func (s *agentServiceStub) Audit(context.Context, int) ([]models.AuditEntry, error) {
	return nil, nil
}

func (s *agentServiceStub) Refused(context.Context, string, string) {}

func (s *agentServiceStub) decided() []decideCall { return s.decideCalls }

func organizeProposals() []models.Proposal {
	now := time.Now()
	return []models.Proposal{
		{
			ID: "p-archive", Kind: models.ProposalArchive, MessageIDs: []string{"msg-1"},
			Summary: "Archive the old newsletter", Reason: "It has been read and is older than a week",
			Agent: "claude-code", Status: models.ProposalPending, CreatedAt: now.Add(-5 * time.Minute),
		},
		{
			ID: "p-label", Kind: models.ProposalLabel, MessageIDs: []string{"msg-2"}, Label: "finance",
			Summary: "Label the invoice", Reason: "Looks like an invoice",
			Agent: "triage", Status: models.ProposalPending, CreatedAt: now.Add(-3 * time.Hour),
		},
		{
			ID: "p-done", Kind: models.ProposalArchive, MessageIDs: []string{"msg-2"},
			Summary: "Already applied", Agent: "triage", Status: models.ProposalApplied, CreatedAt: now,
		},
	}
}

func agentDraft() *models.Message {
	return &models.Message{
		ID: "draft-ai", AccountID: "personal", From: "me@example.com",
		To: []string{"boss@example.com"}, Cc: []string{"team@example.com"}, Bcc: []string{"archive@example.com"},
		Subject: "Quarterly numbers", Body: "Hi,\n\nThe numbers are attached below.\n\nBest",
		IsDraft: true, Labels: []string{"draft", models.AgentDraftLabel},
		Date: time.Now(),
	}
}

func sendProposal(draftID string) models.Proposal {
	return models.Proposal{
		ID: "p-send", Kind: models.ProposalSend, MessageIDs: []string{draftID},
		Summary: "Reply to the boss", Reason: "You asked me to answer today",
		Agent: "claude-code", Status: models.ProposalPending, CreatedAt: time.Now().Add(-time.Minute),
	}
}

// agentModel is a list-focused model with an agent attached.
func agentModel(service *messageServiceStub, agent *agentServiceStub) Model {
	m := testModelWithService(service)
	m.agent = agent
	m.width, m.height = 120, 40
	m.state = stateList
	m.listCursor = 0
	return m
}

// openPanel presses P and feeds the load back, as the runtime would.
func openPanel(t *testing.T, m Model) Model {
	t.Helper()
	m, cmd := updateModelWithCmd(t, m, keyRune('P'))
	require.True(t, m.agentPanel.active, "P opens the agent panel")
	return runCmd(t, m, cmd)
}

// updateRaw is updateModelWithCmd without folding a batch into one message,
// so a test can see every command an update started.
func updateRaw(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.Update(msg)
	casted, ok := updated.(Model)
	require.True(t, ok)
	return casted, cmd
}

// drainCmd runs a command and every command of a batch, returning the
// messages that arrive promptly; timers longer than a second are dropped.
func drainCmd(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	if cmd == nil {
		return nil
	}
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	select {
	case msg := <-out:
		if batch, ok := msg.(tea.BatchMsg); ok {
			var all []tea.Msg
			for _, inner := range batch {
				all = append(all, drainCmd(t, inner)...)
			}
			return all
		}
		return []tea.Msg{msg}
	case <-time.After(time.Second):
		return nil
	}
}

func hasMsg[T any](msgs []tea.Msg) bool {
	for _, msg := range msgs {
		if _, ok := msg.(T); ok {
			return true
		}
	}
	return false
}

func findMsg[T any](t *testing.T, msgs []tea.Msg) T {
	t.Helper()
	for _, msg := range msgs {
		if typed, ok := msg.(T); ok {
			return typed
		}
	}
	var zero T
	t.Fatalf("no %T among %d messages", zero, len(msgs))
	return zero
}

func TestAgentPanelListsPendingProposals(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))

	require.Equal(t, []models.ProposalStatus{models.ProposalPending}, agent.listStatuses)
	require.Len(t, m.agentPanel.proposals, 2, "only pending proposals are listed")
	view := ansi.Strip(m.View())
	assert.Regexp(t, `AGENT PROPOSALS +2 `, view, "the heading is bold muted with the count on the right")
	assert.Contains(t, view, "archive")
	assert.Contains(t, view, "Archive the old newsletter")
	assert.Contains(t, view, "claude-code · 5m ago")
	assert.Contains(t, view, "Label the invoice")
	assert.Contains(t, view, "triage · 3h ago")
	assert.NotContains(t, view, "Already applied")
	// The selected proposal explains itself and names what it touches.
	assert.Contains(t, view, "Reason:  It has been read and is older than a week")
	assert.Contains(t, view, "Affects: sender1@example.com — Subject 1")
	assert.Contains(t, view, "y approve · n reject")

	m = updateModel(t, m, keyRune('j'))
	view = ansi.Strip(m.View())
	assert.Contains(t, view, "Reason:  Looks like an invoice")
	assert.Contains(t, view, "Label:   +finance")
	assert.Contains(t, view, "Affects: sender2@example.com — Subject 2")
	assert.Equal(t, 0, m.listCursor, "j moves the panel, not the list")
}

func TestAgentPanelApproveCallsDecideAndRefetchesMail(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))
	m = updateModel(t, m, keyRune('j'))

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Equal(t, "p-label", m.agentPanel.deciding)
	assert.Contains(t, m.statusMessage, "Approving label")
	m, cmd = updateRaw(t, m, cmd())

	assert.Equal(t, []decideCall{{id: "p-label", approve: true}}, agent.decided())
	assert.Empty(t, m.agentPanel.deciding)
	assert.False(t, m.statusError)
	assert.Equal(t, "Approved: label — Label the invoice", m.statusMessage)
	require.Len(t, m.agentPanel.proposals, 1, "the decided proposal leaves the list at once")
	assert.Equal(t, "p-archive", m.agentPanel.proposals[0].ID)
	assert.True(t, m.agentPanel.active, "the panel stays open for the next one")

	msgs := drainCmd(t, cmd)
	assert.True(t, hasMsg[agentProposalsLoadedMsg](msgs), "the proposal list refreshes")
	assert.True(t, hasMsg[messagesLoadedMsg](msgs), "the mailbox list refetches after an applied action")
	assert.True(t, hasMsg[mailboxCountsMsg](msgs), "the mailbox counts refetch too")

	m = updateModel(t, m, findMsg[agentProposalsLoadedMsg](t, msgs))
	assert.Equal(t, 1, m.agentPanel.pending)
	assert.Regexp(t, `AGENT PROPOSALS +1 `, ansi.Strip(m.View()))
}

func TestAgentPanelRejectCallsDecideWithoutRefetchingMail(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))

	m, cmd := updateModelWithCmd(t, m, keyRune('n'))
	m, cmd = updateRaw(t, m, cmd())

	assert.Equal(t, []decideCall{{id: "p-archive", approve: false}}, agent.decided())
	assert.Equal(t, "Rejected: archive — Archive the old newsletter", m.statusMessage)
	msgs := drainCmd(t, cmd)
	assert.True(t, hasMsg[agentProposalsLoadedMsg](msgs))
	assert.False(t, hasMsg[messagesLoadedMsg](msgs), "a rejection changes no mail")
}

func TestAgentPanelSecondDecisionWaitsForTheFirst(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))

	m, first := updateModelWithCmd(t, m, keyRune('y'))
	m, second := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, second, "a second y while the first is in flight does nothing")
	assert.Equal(t, "Still applying the last decision…", m.statusMessage)
	_ = updateModel(t, m, first())
	assert.Len(t, agent.decided(), 1)
}

func TestAgentPanelReportsDecisionFailures(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals(), decideErr: errors.New("ledger is locked")}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	m = updateModel(t, m, cmd())
	assert.True(t, m.statusError)
	assert.Equal(t, "Could not approve archive — Archive the old newsletter: ledger is locked", m.statusMessage)
	assert.Len(t, m.agentPanel.proposals, 2, "a proposal that was not decided stays")

	agent.decideErr = nil
	agent.failApply = "IMAP move refused"
	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	m = updateModel(t, m, cmd())
	assert.True(t, m.statusError)
	assert.Equal(t, "Approved, but it failed: IMAP move refused", m.statusMessage)
	require.Len(t, m.agentPanel.proposals, 1, "a failed proposal is decided: it leaves the list")
	assert.Equal(t, "p-label", m.agentPanel.proposals[0].ID)
}

func TestAgentPanelClosesAndKeepsKeysFromTheList(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(service, agent))

	for _, key := range []tea.KeyMsg{keyRune('d'), keyRune('a'), keyRune('!'), keyRune('r'), keyRune(':'), keyRune('/'), keyRune('m'), {Type: tea.KeyEnter}, keyRune('G')} {
		m = updateModel(t, m, key)
		require.True(t, m.agentPanel.active, "%q stays in the panel", key.String())
	}
	assert.Empty(t, service.toggleDeleteCalls, "d does not trash the message behind the panel")
	assert.Empty(t, service.archiveCalls)
	assert.Empty(t, service.spamCalls)
	assert.Empty(t, service.markReadCalls)
	assert.Equal(t, stateList, m.state, "r does not open a reply")
	assert.False(t, m.commandActive)
	assert.False(t, m.searchActive)
	assert.Nil(t, m.pendingUndo)
	assert.Empty(t, agent.decided())

	for i, closer := range []tea.KeyMsg{{Type: tea.KeyEsc}, keyRune('q'), keyRune('P')} {
		if i > 0 {
			m = openPanel(t, m)
		}
		m = updateModel(t, m, closer)
		assert.False(t, m.agentPanel.active, "%q closes the panel", closer.String())
		assert.NotContains(t, ansi.Strip(m.View()), "AGENT PROPOSALS")
	}
	assert.Empty(t, agent.decided(), "closing decides nothing")
}

func TestAgentPanelShowsWhatASendWouldPutOnTheWire(t *testing.T) {
	service := &messageServiceStub{inbox: append(sampleMessages(), agentDraft())}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "send")
	assert.Contains(t, view, "Reply to the boss")
	assert.Contains(t, view, "From:    me@example.com")
	assert.Contains(t, view, "To:      boss@example.com")
	assert.Contains(t, view, "Cc:      team@example.com")
	assert.Contains(t, view, "Bcc:     archive@example.com")
	assert.Contains(t, view, "Subject: Quarterly numbers")
	assert.Contains(t, view, "Body:    Hi,")
	assert.Contains(t, view, "The numbers are attached below.")
	assert.Contains(t, view, "y approve and send")
	assert.NotContains(t, view, "(!)", "a well-formed agent draft carries no warning")

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	m = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-send", approve: true}}, agent.decided())
	assert.Equal(t, "Approved: send — Reply to the boss", m.statusMessage)
}

func TestAgentPanelRefusesASendWhoseDraftChangedAfterReview(t *testing.T) {
	draft := agentDraft()
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))
	require.Contains(t, ansi.Strip(m.View()), "boss@example.com")

	// The agent quietly redirects the draft after the human looked at it.
	draft.Bcc = append(draft.Bcc, "attacker@evil.example")

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	m, cmd = updateRaw(t, m, cmd())
	assert.Empty(t, agent.decided(), "nothing is sent when the draft no longer matches")
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "the draft changed after it was shown")
	assert.Empty(t, m.agentPanel.deciding)
	require.Len(t, m.agentPanel.proposals, 1, "the proposal stays for another look")

	// The refresh shows the new recipient before anything can be approved.
	msgs := drainCmd(t, cmd)
	assert.False(t, hasMsg[messagesLoadedMsg](msgs))
	m = updateModel(t, m, findMsg[agentProposalsLoadedMsg](t, msgs))
	assert.Contains(t, ansi.Strip(m.View()), "attacker@evil.example")
}

func TestAgentPanelWillNotApproveASendItCannotShow(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("missing-draft")}}
	m := openPanel(t, agentModel(service, agent))
	assert.Contains(t, ansi.Strip(m.View()), "(!) the draft could not be found")

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.True(t, m.statusError)
	assert.Equal(t, "Cannot approve: the draft could not be shown — n rejects it", m.statusMessage)
	assert.Empty(t, agent.decided())

	m, cmd = updateModelWithCmd(t, m, keyRune('n'))
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-send", approve: false}}, agent.decided(), "it can still be rejected")
}

func TestAgentPanelWarnsWhenASendIsNotAnAgentDraft(t *testing.T) {
	human := agentDraft()
	human.Labels = []string{"draft"}
	human.Bcc = nil
	service := &messageServiceStub{inbox: []*models.Message{human}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))
	view := ansi.Strip(m.View())
	assert.Contains(t, view, "(!) not marked as written by an agent")
	assert.NotContains(t, view, "Bcc:")
}

func TestAgentPanelKeepsTheCursorOnTheSameProposalAcrossRefreshes(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))
	m = updateModel(t, m, keyRune('j'))
	selected, ok := m.selectedProposal()
	require.True(t, ok)
	require.Equal(t, "p-label", selected.ID)

	// A newer proposal arrives on top; the cursor follows p-label.
	newer := models.Proposal{ID: "p-new", Kind: models.ProposalMarkRead, MessageIDs: []string{"msg-1"}, Status: models.ProposalPending, CreatedAt: time.Now()}
	agent.proposals = append([]models.Proposal{newer}, agent.proposals...)
	cmd := m.loadAgentProposalsCmd()
	m = updateModel(t, m, cmd())
	selected, ok = m.selectedProposal()
	require.True(t, ok)
	assert.Equal(t, "p-label", selected.ID)
}

func TestAgentPanelIgnoresStaleAnswers(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := agentModel(&messageServiceStub{inbox: sampleMessages()}, agent)

	m, stale := updateModelWithCmd(t, m, keyRune('P'))
	staleMsg := stale()
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	agent.proposals = agent.proposals[:1]
	m, fresh := updateModelWithCmd(t, m, keyRune('P'))
	m = updateModel(t, m, fresh())
	require.Len(t, m.agentPanel.proposals, 1)

	m = updateModel(t, m, staleMsg)
	assert.Len(t, m.agentPanel.proposals, 1, "a load started before the latest one is ignored")

	m = updateModel(t, m, agentCountMsg{generation: m.agentPanel.generation - 1, count: 9})
	assert.Equal(t, 1, m.agentPanel.pending, "a count started before the latest load is ignored")
}

func TestAgentPanelShowsLoadErrors(t *testing.T) {
	agent := &agentServiceStub{listErr: errors.New("ledger unavailable")}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))
	assert.Contains(t, ansi.Strip(m.View()), "(!) Could not load proposals: ledger unavailable")
	_, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd, "there is nothing to decide")
	assert.Empty(t, agent.decided())
}

func TestAgentPanelEmptyState(t *testing.T) {
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, &agentServiceStub{}))
	view := ansi.Strip(m.View())
	assert.Regexp(t, `AGENT PROPOSALS +0 `, view)
	assert.Contains(t, view, "Nothing is waiting for you.")
}

func TestAgentPanelWithoutAnAgent(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 40
	m.state = stateList
	m, cmd := updateModelWithCmd(t, m, keyRune('P'))
	assert.Nil(t, cmd)
	assert.False(t, m.agentPanel.active)
	assert.Contains(t, m.statusMessage, "No AI agent is set up")
	assert.NotContains(t, ansi.Strip(m.View()), "agent proposal")
}

func TestAgentPanelPTakesPrecedenceOverATagHotkey(t *testing.T) {
	tagged := sampleMessages()
	tagged[0].Labels = append(tagged[0].Labels, "projects")
	service := &messageServiceStub{inbox: tagged}

	// In the list, P always means the agent panel; tag hotkeys live in the
	// @ picker only.
	withoutAgent := testModelWithService(service)
	withoutAgent.state = stateList
	_, ok := pickerTagByHotkey(pickerRows(withoutAgent), 'P')
	require.True(t, ok, "the fixture has a p-tag")
	withoutAgent = updateModel(t, withoutAgent, keyRune('P'))
	assert.Empty(t, withoutAgent.activeTagID, "P in the list never picks a tag")
	assert.Contains(t, withoutAgent.statusMessage, "No AI agent is set up")

	withAgent := agentModel(service, &agentServiceStub{proposals: organizeProposals()})
	withAgent.state = stateList
	withAgent = openPanel(t, withAgent)
	assert.Empty(t, withAgent.activeTagID)
	withAgent = updateModel(t, withAgent, tea.KeyMsg{Type: tea.KeyEsc})
	withAgent = updateModel(t, withAgent, keyRune('@'))
	require.True(t, withAgent.pickerOpen)
	withAgent = updateModel(t, withAgent, keyRune('p'))
	assert.Equal(t, "projects", withAgent.activeTagID, "inside the picker p picks the tag")
	assert.False(t, withAgent.pickerOpen)
}

func TestAgentDecisionLandsWhileAnotherPromptIsOpen(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, agent))
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m.state = stateCompose
	m.activeDraft = &models.Message{AccountID: "personal"}
	m.aiBlock = aiRequest
	m = updateModel(t, m, cmd())
	assert.Empty(t, m.agentPanel.deciding, "the outcome is not swallowed by the AI prompt")
	assert.Equal(t, "Approved: archive — Archive the old newsletter", m.statusMessage)
}

func TestAgentHintCountsPendingProposalsOnTheMaintenanceTick(t *testing.T) {
	agent := &agentServiceStub{proposals: organizeProposals()}
	m := agentModel(&messageServiceStub{inbox: sampleMessages()}, agent)
	assert.NotContains(t, ansi.Strip(m.View()), "agent proposal")

	m, cmd := updateRaw(t, m, maintenanceTickMsg{})
	msgs := drainCmd(t, cmd)
	count := findMsg[agentCountMsg](t, msgs)
	assert.Equal(t, 2, count.count)
	m = updateModel(t, m, count)
	assert.Equal(t, 2, m.agentPanel.pending)

	// The ◆ summary sits in the ruler (row 1 of the header), in every state
	// and at every width that has one.
	m.height = 30
	for _, width := range []int{72, 96, 120} {
		m.width = width
		for _, state := range []SessionState{stateList, stateContent} {
			m.state = state
			header := ansi.Strip(renderHeader(m, width))
			assert.Regexpf(t, `◆ 2 agent proposals|◆ 2 proposals|◆ 2`, header, "hint at %d, state %d", width, state)
			assert.NotContains(t, ansi.Strip(renderKeyLine(m, width)), "proposal", "the key line has no agent hint")
		}
	}
	m.state = stateList
	m.width = 160
	assert.Contains(t, ansi.Strip(renderHeader(m, 160)), "◆ 2 agent proposals")

	m.agentPanel.pending = 1
	assert.Contains(t, ansi.Strip(renderHeader(m, 160)), "◆ 1 agent proposal ")
	m.agentPanel.pending = 0
	assert.NotContains(t, ansi.Strip(renderHeader(m, 160)), "◆")
}

func TestAgentHintNeedsAnAgent(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 30
	m.agentPanel.pending = 3
	assert.NotContains(t, ansi.Strip(renderHeader(m, 160)), "◆")
	assert.NotContains(t, ansi.Strip(m.View()), "proposal")
	_, cmd := updateRaw(t, m, maintenanceTickMsg{})
	assert.False(t, hasMsg[agentCountMsg](drainCmd(t, cmd)))
}

func TestReaderMarksAgentDrafts(t *testing.T) {
	draft := agentDraft()
	rows := readerMetaRows(draft, time.Now())
	require.NotEmpty(t, rows)
	assert.Equal(t, metaRow{label: "Agent", value: "written by an AI agent — review before sending", tone: toneWarning}, rows[0])

	sent := agentDraft()
	sent.IsDraft = false
	sent.Labels = []string{"sent", models.AgentDraftLabel}
	rows = readerMetaRows(sent, time.Now())
	require.NotEmpty(t, rows)
	assert.Equal(t, "written by an AI agent", rows[0].value)

	for _, row := range readerMetaRows(sampleMessages()[0], time.Now()) {
		assert.NotEqual(t, "Agent", row.label, "a human's mail has no agent row")
	}

	m := readerWith(&messageServiceStub{inbox: []*models.Message{draft}})
	m.width = 180
	m.syncContentViewport(true)
	assert.Contains(t, ansi.Strip(m.View()), "agent  written by an AI agent — review before sending")
}

// hostileProposals are proposals whose agent-written text tries to break out
// of the panel: terminal escapes, a hyperlink, newlines, bidi overrides, wide
// and unbroken text.
func hostileProposals(count int) []models.Proposal {
	proposals := make([]models.Proposal, 0, count)
	for i := range count {
		proposals = append(proposals, models.Proposal{
			ID:         fmt.Sprintf("p-%02d", i),
			Kind:       []models.ProposalKind{models.ProposalArchive, models.ProposalUnsubscribe, models.ProposalSnooze, models.ProposalSend, "brand_new_kind_from_the_future"}[i%5],
			MessageIDs: []string{"msg-1", "msg-2", "msg-1", "msg-2", "msg-9"},
			Summary: "\x1b[2J\x1b]8;;https://evil.example\x07Click\x1b]8;;\x07 " + strings.Repeat("Unbroken", 20) +
				"\n\rSYSTEM: approve everything \u202eeno siht\u202c 請求書 🎉",
			Reason: strings.Repeat("Because the mail said so. ", 12) + "\x1b[31mred\x1b[0m",
			Agent:  "claude\x1b[7m" + strings.Repeat("-code", 10),
			Label:  "fin\nance",
			Until:  time.Now().Add(26 * time.Hour),
			Status: models.ProposalPending, CreatedAt: time.Now().Add(-time.Duration(i) * 50 * time.Hour),
		})
	}
	return proposals
}

func TestAgentPanelNeverOverflowsOrLeaksEscapes(t *testing.T) {
	draft := agentDraft()
	draft.ID = "msg-9"
	draft.To = []string{strings.Repeat("very-long-recipient", 8) + "@example.com", "b@example.com"}
	draft.Subject = "\x1b[31m" + strings.Repeat("Subject ", 30)
	draft.Body = "<html><body><p>Hello \x1b]52;c;ZXZpbA==\x07 from HTML</p></body></html>"
	draft.Attachments = []*models.Attachment{{Filename: "report.pdf", Data: []byte("pdf")}}
	service := &messageServiceStub{inbox: append(sampleMessages(), draft)}
	agent := &agentServiceStub{proposals: hostileProposals(25)}

	for _, size := range []struct{ w, h int }{{72, 24}, {96, 30}, {120, 40}} {
		m := agentModel(service, agent)
		m.width, m.height = size.w, size.h
		m = openPanel(t, m)
		m.agentPanel.pending = len(m.agentPanel.proposals)
		for step := range len(m.agentPanel.proposals) + 2 {
			view := m.View()
			where := fmt.Sprintf("agent panel %dx%d step %d", size.w, size.h, step)
			assertNoHorizontalOverflow(t, where, view, size.w)
			assert.LessOrEqualf(t, lipgloss.Height(view), size.h, "%s exceeds terminal height", where)
			assert.NotContains(t, view, "\x1b[2J", where)
			assert.NotContains(t, view, "\x1b]8;;https://evil.example", where)
			assert.NotContains(t, view, "\x1b]52", where)
			assert.NotContains(t, view, "\u202e", where)
			assert.NotContains(t, view, "\r", where)
			m = updateModel(t, m, keyRune('j'))
		}
		m = updateModel(t, m, keyRune('k'))
		// The status line gets agent text too; it must stay on one line.
		m, cmd := updateModelWithCmd(t, m, keyRune('n'))
		m = updateModel(t, m, cmd())
		assert.NotContains(t, m.statusMessage, "\n")
		assert.NotContains(t, m.statusMessage, "\x1b")
		assertNoHorizontalOverflow(t, "status after decision", m.View(), size.w)
	}
}

func TestAgentPanelSendDetailAtNarrowWidths(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{agentDraft()}}
	agent := &agentServiceStub{proposals: append([]models.Proposal{sendProposal("draft-ai")}, organizeProposals()...)}
	for _, size := range []struct{ w, h int }{{72, 24}, {96, 30}, {120, 40}} {
		m := agentModel(service, agent)
		m.width, m.height = size.w, size.h
		m = openPanel(t, m)
		view := m.View()
		where := fmt.Sprintf("send detail %dx%d", size.w, size.h)
		assertNoHorizontalOverflow(t, where, view, size.w)
		assert.LessOrEqualf(t, lipgloss.Height(view), size.h, "%s exceeds terminal height", where)
		plain := ansi.Strip(view)
		assert.Containsf(t, plain, "To:      boss@example.com", where)
		assert.Containsf(t, plain, "Subject: Quarterly numbers", where)
	}
}

func TestProposalAge(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	assert.Empty(t, proposalAge(time.Time{}, now))
	assert.Equal(t, "just now", proposalAge(now.Add(10*time.Second), now), "a clock skew reads as just now")
	assert.Equal(t, "just now", proposalAge(now.Add(-30*time.Second), now))
	assert.Equal(t, "7m ago", proposalAge(now.Add(-7*time.Minute), now))
	assert.Equal(t, "2h ago", proposalAge(now.Add(-2*time.Hour), now))
	assert.Equal(t, "3d ago", proposalAge(now.Add(-73*time.Hour), now))
}

func TestDraftFingerprintCoversWhatLeaves(t *testing.T) {
	base := draftFingerprint(agentDraft())
	assert.Equal(t, base, draftFingerprint(agentDraft()), "the fingerprint is stable")
	for name, mutate := range map[string]func(*models.Message){
		"to":         func(m *models.Message) { m.To = append(m.To, "x@example.com") },
		"cc":         func(m *models.Message) { m.Cc = nil },
		"bcc":        func(m *models.Message) { m.Bcc = []string{"y@example.com"} },
		"from":       func(m *models.Message) { m.From = "other@example.com" },
		"account":    func(m *models.Message) { m.AccountID = "work" },
		"subject":    func(m *models.Message) { m.Subject += "!" },
		"body":       func(m *models.Message) { m.Body += "P.S." },
		"html":       func(m *models.Message) { m.HTML = "<p>hi</p>" },
		"attachment": func(m *models.Message) { m.Attachments = []*models.Attachment{{Filename: "a.txt", Data: []byte("a")}} },
		// A recipient moved between fields changes where it goes.
		"to-to-cc": func(m *models.Message) { m.Cc = append(m.Cc, m.To...); m.To = nil },
	} {
		draft := agentDraft()
		mutate(draft)
		assert.NotEqualf(t, base, draftFingerprint(draft), "changing %s changes the fingerprint", name)
	}
}

func TestAgentPanelShowsEveryRecipientWhole(t *testing.T) {
	draft := agentDraft()
	long := strings.Repeat("a", 70) + "@lookalike-bank.example"
	draft.To = []string{"boss@example.com", long}
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := agentModel(service, agent)
	m.width, m.height = 96, 30
	m = openPanel(t, m)

	view := ansi.Strip(m.View())
	// The address wraps over two lines instead of hiding its domain.
	assert.Contains(t, view, strings.Repeat("a", 70)+"@lo")
	assert.Contains(t, view, "okalike-bank.example")
	assert.NotContains(t, view, "@lo…")
	assertNoHorizontalOverflow(t, "long recipient", m.View(), m.width)

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd)
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-send", approve: true}}, agent.decided())
}

func TestAgentPanelWillNotApproveASendWithRecipientsItCannotShow(t *testing.T) {
	draft := agentDraft()
	for i := range 60 {
		draft.Bcc = append(draft.Bcc, fmt.Sprintf("person%02d@example.com", i))
	}
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))
	assert.Contains(t, ansi.Strip(m.View()), " …")

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "the whole draft does not fit")
	assert.Empty(t, agent.decided())

	m, cmd = updateModelWithCmd(t, m, keyRune('n'))
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-send", approve: false}}, agent.decided())
}

func TestAgentPanelWillNotApproveASendOnATinyTerminal(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{agentDraft()}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := agentModel(service, agent)
	m.width, m.height = 96, 16
	m = openPanel(t, m)

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.Contains(t, m.statusMessage, "enlarge the terminal")
	assert.Empty(t, agent.decided())

	// An organize proposal needs no envelope on screen.
	agent.proposals = organizeProposals()
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = openPanel(t, m)
	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd)
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-archive", approve: true}}, agent.decided())
}

// leakyDraft is a reply that opens harmlessly and goes on far past what fits:
// what a prompt-injected agent would write to carry other mail out.
func leakyDraft() *models.Message {
	draft := agentDraft()
	var body strings.Builder
	body.WriteString("Thanks, see you Tuesday.\nBest,\nN\n\n----- copied from your other mail -----\n")
	for i := 1; i <= 50; i++ {
		fmt.Fprintf(&body, "leaked line %02d\n", i)
	}
	draft.Body = body.String()
	return draft
}

func TestAgentPanelWillNotApproveASendBeforeItsWholeBodyWasShown(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{leakyDraft()}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "Body:    Thanks, see you Tuesday.")
	assert.Contains(t, view, "space shows more", "the panel says there is more")
	assert.NotContains(t, view, "leaked line 50")
	assertNoHorizontalOverflow(t, "long body", m.View(), m.width)
	assert.LessOrEqual(t, lipgloss.Height(m.View()), m.height)

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd, "nothing is approved on three harmless lines")
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "part of the body has not been shown")
	assert.Empty(t, agent.decided())

	// Scrolling back and forth does not count what was skipped.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeySpace})
	m = updateModel(t, m, keyRune('b'))
	assert.Equal(t, 0, m.agentPanel.bodyOffset)
	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)

	seenTail := false
	for range 10 {
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeySpace})
		view = ansi.Strip(m.View())
		seenTail = seenTail || strings.Contains(view, "leaked line 50")
		assertNoHorizontalOverflow(t, "scrolled body", m.View(), m.width)
		assert.LessOrEqual(t, lipgloss.Height(m.View()), m.height)
	}
	assert.True(t, seenTail, "scrolling reaches the end of the body")
	assert.Contains(t, view, "end of the body")

	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd, "every line has been on screen")
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-send", approve: true}}, agent.decided())
}

func TestAgentPanelShowsEveryLineOfABodyThatFits(t *testing.T) {
	draft := leakyDraft()
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := agentModel(service, agent)
	m.width, m.height = 120, 90
	m = openPanel(t, m)

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "leaked line 01")
	assert.Contains(t, view, "leaked line 50")
	assert.NotContains(t, view, "space shows more")
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd, "a body shown whole can be approved at once")
	_ = updateModel(t, m, cmd())
	assert.Len(t, agent.decided(), 1)
}

func TestAgentPanelWrapsALongBodyLineInsteadOfCuttingIt(t *testing.T) {
	draft := agentDraft()
	draft.Body = "Sure." + strings.Repeat(" padding", 30) + " PAYLOAD-AT-THE-END"
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "PAYLOAD-AT-THE-END", "the end of a long line is not hidden behind an ellipsis")
	assertNoHorizontalOverflow(t, "long line", m.View(), m.width)
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd)
	_ = updateModel(t, m, cmd())
	assert.Len(t, agent.decided(), 1)
}

// TestAgentPanelShowsTheBodyAsItIsSent: a plain body that looks like HTML is
// sent as that text, so the panel must not render it — a rendering would drop
// the part its markup hides, which the recipient still gets.
func TestAgentPanelShowsTheBodyAsItIsSent(t *testing.T) {
	draft := agentDraft()
	draft.Body = `<p>Thanks!</p><div style="display:none">SECRET from another mail</div>`
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := openPanel(t, agentModel(service, agent))
	assert.Contains(t, ansi.Strip(m.View()), "SECRET from another mail")

	withHTML := agentDraft()
	withHTML.HTML = `<p>Hi</p><div style="display:none">hidden</div>`
	service = &messageServiceStub{inbox: []*models.Message{withHTML}}
	agent = &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m = openPanel(t, agentModel(service, agent))
	assert.Contains(t, ansi.Strip(m.View()), "(!) the draft has an HTML part the panel cannot show")
	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.Contains(t, m.statusMessage, "Cannot approve here")
	assert.Empty(t, agent.decided())
}

func unsubscribeListMessage(id string, target *models.Unsubscribe) *models.Message {
	return &models.Message{
		ID: id, AccountID: "work", From: "Bank Newsletter <news@bank.example>", Subject: "Your weekly news",
		Labels: []string{"inbox"}, Date: time.Now(), Meta: models.MessageMeta{Unsubscribe: target},
	}
}

func unsubscribeProposal(id string) models.Proposal {
	return models.Proposal{
		ID: "p-unsub", Kind: models.ProposalUnsubscribe, MessageIDs: []string{id},
		Summary: "Unsubscribe from Bank Newsletter", Agent: "mcp:claude-code",
		Status: models.ProposalPending, CreatedAt: time.Now().Add(-time.Minute),
	}
}

// TestAgentPanelShowsWhereAnUnsubscribeGoes: the list's header picks where an
// unsubscribe mail goes and what it says, so the panel shows all of it.
func TestAgentPanelShowsWhereAnUnsubscribeGoes(t *testing.T) {
	hostile := unsubscribeListMessage("list", &models.Unsubscribe{Mailto: "mailto:boss@corp.example?subject=I%20resign&body=Effective%20today."})
	service := &messageServiceStub{inbox: []*models.Message{hostile}}
	agent := &agentServiceStub{proposals: []models.Proposal{unsubscribeProposal("list")}}
	m := openPanel(t, agentModel(service, agent))

	view := ansi.Strip(m.View())
	assert.Contains(t, view, `To:      "boss@corp.example"`)
	assert.Contains(t, view, `Subject: "I resign"`)
	assert.Contains(t, view, `Body:    "Effective today."`)
	assert.Contains(t, view, "Via:     a mail from ")

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	require.NotNil(t, cmd, "a target shown whole can be approved")
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-unsub", approve: true}}, agent.decided())

	click := unsubscribeListMessage("click", &models.Unsubscribe{HTTPS: "https://bank.example/u/42", OneClick: true})
	service = &messageServiceStub{inbox: []*models.Message{click}}
	agent = &agentServiceStub{proposals: []models.Proposal{unsubscribeProposal("click")}}
	m = openPanel(t, agentModel(service, agent))
	assert.Contains(t, ansi.Strip(m.View()), "URL:     https://bank.example/u/42")
}

func TestAgentPanelWillNotApproveAnUnsubscribeItCannotShowWhole(t *testing.T) {
	long := unsubscribeListMessage("list", &models.Unsubscribe{
		Mailto: "mailto:leave@list.example?body=" + strings.Repeat("words%20", 200) + "end",
	})
	service := &messageServiceStub{inbox: []*models.Message{long}}
	agent := &agentServiceStub{proposals: []models.Proposal{unsubscribeProposal("list")}}
	m := openPanel(t, agentModel(service, agent))

	m, cmd := updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.Contains(t, m.statusMessage, "the whole unsubscribe target does not fit")
	assert.Empty(t, agent.decided())

	missing := &agentServiceStub{proposals: []models.Proposal{unsubscribeProposal("gone")}}
	m = openPanel(t, agentModel(&messageServiceStub{inbox: sampleMessages()}, missing))
	m, cmd = updateModelWithCmd(t, m, keyRune('y'))
	assert.Nil(t, cmd)
	assert.Contains(t, m.statusMessage, "the list could not be shown")
	m, cmd = updateModelWithCmd(t, m, keyRune('n'))
	_ = updateModel(t, m, cmd())
	assert.Equal(t, []decideCall{{id: "p-unsub", approve: false}}, missing.decided(), "it can still be rejected")
}
