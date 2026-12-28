package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

// watcherStub reports new mail at once and counts the watches started.
type watcherStub struct{ calls int }

func (w *watcherStub) WaitForMail(context.Context) error {
	w.calls++
	return nil
}

func completeColor(t *testing.T, c lipgloss.TerminalColor) lipgloss.CompleteColor {
	t.Helper()
	complete, ok := c.(lipgloss.CompleteColor)
	require.True(t, ok, "want a CompleteColor default, got %T", c)
	return complete
}

func TestStylesDefaultToBoardPalette(t *testing.T) {
	p := DefaultStyles().Palette
	cases := []struct {
		name  string
		color lipgloss.TerminalColor
		want  lipgloss.CompleteColor
	}{
		{"text", p.Text, lipgloss.CompleteColor{TrueColor: "#cdd6f4", ANSI256: "189", ANSI: "7"}},
		{"muted", p.SubText, lipgloss.CompleteColor{TrueColor: "#9399b2", ANSI256: "103", ANSI: "8"}},
		{"faint", p.Faint, lipgloss.CompleteColor{TrueColor: "#45475a", ANSI256: "239", ANSI: "8"}},
		{"secondary", p.Secondary, lipgloss.CompleteColor{TrueColor: "#45475a", ANSI256: "239", ANSI: "8"}},
		{"surface", p.Surface, lipgloss.CompleteColor{TrueColor: "#232636", ANSI256: "235", ANSI: "0"}},
		{"accent", p.Highlight, lipgloss.CompleteColor{TrueColor: "#f9e2af", ANSI256: "223", ANSI: "11"}},
		{"unread", p.Primary, lipgloss.CompleteColor{TrueColor: "#89b4fa", ANSI256: "111", ANSI: "12"}},
		{"ok", p.OK, lipgloss.CompleteColor{TrueColor: "#a6e3a1", ANSI256: "151", ANSI: "10"}},
		{"danger", p.Danger, lipgloss.CompleteColor{TrueColor: "#f38ba8", ANSI256: "211", ANSI: "9"}},
		{"snooze", p.Snooze, lipgloss.CompleteColor{TrueColor: "#fab387", ANSI256: "216", ANSI: "3"}},
		{"tag", p.Tag, lipgloss.CompleteColor{TrueColor: "#cba6f7", ANSI256: "183", ANSI: "13"}},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, completeColor(t, tc.color), tc.name)
	}
	require.Len(t, p.Accounts, 2)
	assert.Equal(t, lipgloss.CompleteColor{TrueColor: "#94e2d5", ANSI256: "116", ANSI: "14"}, completeColor(t, p.Accounts[0]))
	assert.Equal(t, lipgloss.CompleteColor{TrueColor: "#f5c2e7", ANSI256: "218", ANSI: "5"}, completeColor(t, p.Accounts[1]))
}

func TestStylesIgnoreLegacyThemeDefaults(t *testing.T) {
	defaults := DefaultStyles().Palette
	legacy := StylesFromTheme(config.ThemeConfig{
		Name:      "dark",
		Primary:   "#ff00ff", // any case
		Secondary: "#00FFFF",
		Text:      "#F6F6F6",
		SubText:   "#b8b8b8",
		Highlight: "#FFFFFF",
		Faint:     "#4A4A4A",
	}).Palette
	assert.Equal(t, defaults, legacy, "values older versions wrote into every config mean unset")

	custom := StylesFromTheme(config.ThemeConfig{
		Text:     "#123456",
		Surface:  "236",
		Danger:   "#ff0000",
		Accounts: []string{"#010101", " ", "#020202", "#030303"},
	}).Palette
	assert.Equal(t, lipgloss.Color("#123456"), custom.Text, "a user's colour is used as given")
	assert.Equal(t, lipgloss.Color("236"), custom.Surface)
	assert.Equal(t, lipgloss.Color("#ff0000"), custom.Danger)
	assert.Equal(t, defaults.OK, custom.OK)
	assert.Equal(t, []lipgloss.TerminalColor{lipgloss.Color("#010101"), lipgloss.Color("#020202"), lipgloss.Color("#030303")}, custom.Accounts)
}

func TestAccountColorsCycleByConfigOrder(t *testing.T) {
	m := testModel()
	m.accountNames = []string{"work", "personal", "side"}
	p := m.styles.Palette

	assert.Equal(t, p.Accounts[0], accountColor(m, "work"))
	assert.Equal(t, p.Accounts[1], accountColor(m, "Personal"), "account ids compare case-insensitively")
	assert.Equal(t, p.Accounts[0], accountColor(m, "side"), "the colours repeat after the last one")
	assert.Equal(t, p.SubText, accountColor(m, "unknown"))
}

// backgroundModals opens each modal text input that used to swallow every
// message while it was open.
func backgroundModals() map[string]func(m Model) Model {
	return map[string]func(m Model) Model{
		"compose": func(m Model) Model {
			m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Draft", Body: "text"}, focusBody)
			m.composeEditing = true
			m.applyComposeFocus()
			return m
		},
		"command line": func(m Model) Model {
			m.state = stateList
			m.openCommandPrompt()
			return m
		},
		"AI block": func(m Model) Model {
			if m.assistant == nil {
				m.assistant = &draftAssistantStub{}
			}
			m.openReply(*m.messages[0], false, "Reply")
			m.composeEditing = false
			m.openAIBlock(true)
			return m
		},
	}
}

func modalStillOpen(m Model, name string) bool {
	switch name {
	case "compose":
		return m.state == stateCompose
	case "command line":
		return m.commandActive
	case "AI block":
		return m.state == stateCompose && m.aiBlock == aiRequest
	}
	return false
}

// TestBackgroundMessagesFlowWhileComposing guards D45: compose, the command
// line and the AI prompt own the keyboard, but outbox flushes, maintenance,
// AI results and the mail watch must still be handled while they are open.
func TestBackgroundMessagesFlowWhileComposing(t *testing.T) {
	for name, open := range backgroundModals() {
		t.Run(name, func(t *testing.T) {
			base := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
			base.width, base.height = 120, 40

			// The maintenance tick starts an outbox pass.
			m, cmd := updateModelWithCmd(t, open(base), maintenanceTickMsg{})
			require.NotNil(t, cmd, "%s: the maintenance tick must schedule its work", name)
			assert.True(t, m.outboxFlushing, "%s: the outbox pass must start", name)
			assert.True(t, modalStillOpen(m, name), "%s: a background message must not close it", name)

			// The pass reports back and the flag clears.
			m = updateModel(t, m, outboxFlushedMsg{report: models.OutboxReport{Sent: 1}})
			assert.False(t, m.outboxFlushing, "%s: the outbox result must land", name)
			assert.Equal(t, "Message sent", m.statusMessage)
			assert.True(t, modalStillOpen(m, name))

			// A new-mail notice re-arms the watch.
			watcher := &watcherStub{}
			m.watcher = watcher
			m, cmd = updateModelWithCmd(t, m, mailArrivedMsg{})
			require.NotNil(t, cmd, "%s: the watch must be re-armed", name)
			_, isArrival := cmd().(mailArrivedMsg)
			assert.True(t, isArrival)
			assert.Equal(t, 1, watcher.calls)
			assert.True(t, modalStillOpen(m, name))

			// An AI result lands. Started from the list, it opens compose
			// when compose is closed, but never replaces the draft the user
			// has open (R1: it used to overwrite it).
			draft := &models.Message{AccountID: "personal", From: "me@example.com", Subject: "Re: Subject 1", Body: "AI text"}
			userDraft := m.activeDraft
			m.aiGenerating = true
			m = updateModel(t, m, aiDraftGeneratedMsg{draft: draft, title: "AI Reply", status: "AI reply ready", focusIndex: 3})
			assert.False(t, m.aiGenerating, "%s: the AI result must land", name)
			assert.Equal(t, stateCompose, m.state)
			require.NotNil(t, m.activeDraft)
			switch name {
			case "compose":
				assert.Same(t, userDraft, m.activeDraft, "the open draft must survive")
				assert.Equal(t, "Draft", m.activeDraft.Subject)
				assert.Equal(t, "text", m.bodyInput.Value())
				assert.Contains(t, m.statusMessage, "another draft is open")
			case "AI block":
				// The reply the AI block belongs to is a draft too.
				assert.Same(t, userDraft, m.activeDraft, "the open reply must survive")
				assert.Contains(t, m.statusMessage, "another draft is open")
				assert.True(t, modalStillOpen(m, name))
			default:
				assert.Equal(t, "Re: Subject 1", m.activeDraft.Subject)
				// Compose owns the keyboard now: the command line is closed,
				// so enter cannot run a half-typed command over the AI draft.
				assert.False(t, m.commandActive, "%s: the command line must close when compose opens", name)
				assert.False(t, m.searchInput.Focused())
			}
		})
	}
}

// TestAIResultClosesTheCommandLineItOpensComposeUnder is S1a-R1-1 (b): a
// command typed on `:` while the AI works must not run inside the compose
// the AI result opens.
func TestAIResultClosesTheCommandLineItOpensComposeUnder(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.width, m.height = 120, 40
	m.prepareAIGeneration("AI reply")
	m.openCommandPrompt()
	m = typeString(t, m, "inbox")
	require.True(t, m.commandActive)

	draft := &models.Message{AccountID: "personal", Subject: "Re: Subject 1", Body: "AI text"}
	m = updateModel(t, m, aiDraftGeneratedMsg{token: m.aiRequestToken, draft: draft, title: "AI Reply", status: "AI reply ready", focusIndex: 3})
	require.Equal(t, stateCompose, m.state)
	assert.False(t, m.commandActive)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, stateCompose, m.state, "enter must not run the abandoned `:inbox` and drop the AI draft")
	require.NotNil(t, m.activeDraft)
	assert.Equal(t, "Re: Subject 1", m.activeDraft.Subject)
}

// TestLateAIResultNeverReplacesAnotherDraft is the reviewer's R1 scenario:
// `:reply-ai` runs, the user opens a new message and types, then the AI result
// arrives. The user's draft must survive.
func TestLateAIResultNeverReplacesAnotherDraft(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.width, m.height = 120, 40
	m.prepareAIGeneration("AI reply")
	token := m.aiRequestToken

	m = updateModel(t, m, keyRune('c'))
	require.Equal(t, stateCompose, m.state)
	m.toInput.SetValue("boss@example.com")
	m.subjectInput.SetValue("My own mail")
	m.bodyInput.SetValue("Long text I typed")
	userDraft := m.activeDraft

	late := &models.Message{AccountID: "personal", Subject: "Re: Subject 1", To: []string{"x@example.com"}, Body: "AI text"}
	m = updateModel(t, m, aiDraftGeneratedMsg{token: token, draft: late, title: "AI Reply", status: "AI reply ready", focusIndex: 3})

	assert.False(t, m.aiGenerating, "the spinner stops")
	assert.Same(t, userDraft, m.activeDraft)
	assert.Equal(t, "boss@example.com", m.toInput.Value())
	assert.Equal(t, "My own mail", m.subjectInput.Value())
	assert.Equal(t, "Long text I typed", m.bodyInput.Value())
	assert.NotEqual(t, "AI reply ready", m.statusMessage)

	// A result from a superseded request is ignored, even with compose closed.
	m = testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.prepareAIGeneration("AI reply")
	stale := m.aiRequestToken
	m.prepareAIGeneration("AI reply")
	m = updateModel(t, m, aiDraftGeneratedMsg{token: stale, draft: late, status: "AI reply ready", focusIndex: 3})
	assert.Equal(t, stateList, m.state, "a stale result opens nothing")
	assert.True(t, m.aiGenerating, "the newer request is still running")
	m = updateModel(t, m, aiDraftFailedMsg{token: stale, err: assert.AnError})
	assert.False(t, m.statusError, "a stale failure is ignored too")
	assert.True(t, m.aiGenerating)
}

// TestBackgroundStatusDisarmsComposeDiscard is R2: a background status that
// replaces the "Unsaved draft … esc discard" warning must not leave the next
// esc armed to discard a draft the user was not warned about.
func TestBackgroundStatusDisarmsComposeDiscard(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.width, m.height = 120, 40
	m = updateModel(t, m, keyRune('c'))
	require.Equal(t, stateCompose, m.state)
	m.activeDraft.To = []string{"boss@example.com"} // an unsaved edit
	m.composeEditing = true

	esc := tea.KeyMsg{Type: tea.KeyEsc}
	m = updateModel(t, m, esc) // leave insert mode
	m = updateModel(t, m, esc) // arm the discard
	require.True(t, m.composeDiscardArmed)
	require.Contains(t, m.statusMessage, "Unsaved draft")

	m = updateModel(t, m, syncCompletedMsg{count: 3, manual: true})
	assert.False(t, m.composeDiscardArmed, "the warning is gone, so the discard is disarmed")

	m = updateModel(t, m, esc)
	assert.Equal(t, stateCompose, m.state, "the draft is not discarded")
	assert.True(t, m.composeDiscardArmed)
	assert.Contains(t, m.statusMessage, "Unsaved draft", "the warning is shown again")

	// A background message that leaves the warning alone keeps the arm.
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 121, Height: 40})
	assert.True(t, m.composeDiscardArmed)
	m = updateModel(t, m, esc)
	assert.Equal(t, stateList, m.state, "the second esc after the warning discards")
}

// TestComposeAIInsideComposeUpdatesThatDraft: `:compose-ai` run inside compose
// targets the open draft, so its result replaces that same draft.
func TestComposeAIInsideComposeUpdatesThatDraft(t *testing.T) {
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Subject: "Kickoff", Body: "Here is a kickoff draft."}}
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.assistant = assistant
	m.width, m.height = 120, 40
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", To: []string{"team@example.com"}}, 3)

	m.openCommandPrompt()
	m.searchInput.SetValue("compose-ai Draft a kickoff note")
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	require.True(t, m.aiGenerating)
	require.Equal(t, stateCompose, m.state)

	m = updateModel(t, m, cmd())
	require.Len(t, assistant.requests, 1)

	assert.False(t, m.aiGenerating)
	assert.Equal(t, stateCompose, m.state)
	assert.Equal(t, "Kickoff", m.subjectInput.Value())
	assert.Contains(t, m.bodyInput.Value(), "Here is a kickoff draft.")
	assert.Equal(t, "AI draft ready", m.statusMessage)
}

func TestBackgroundMessagesStillFeedTheFocusedInput(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.openCommandPrompt()
	typed := typeString(t, m, "inb")
	require.Equal(t, "inb", typed.searchInput.Value())

	// A window resize used to be swallowed by the open prompt.
	resized := updateModel(t, typed, tea.WindowSizeMsg{Width: 101, Height: 33})
	assert.Equal(t, 101, resized.width)
	assert.Equal(t, 33, resized.height)
	assert.True(t, resized.commandActive)
	assert.Equal(t, "inb", resized.searchInput.Value())
}

// TestBackgroundMessagesFeedTheBlinkOfTheFocusedInput is the "for blink" half
// of D45: a cursor blink message reaches the focused input of compose, the
// command line and the AI prompt, and the input's next blink is scheduled.
func TestBackgroundMessagesFeedTheBlinkOfTheFocusedInput(t *testing.T) {
	for name, open := range backgroundModals() {
		t.Run(name, func(t *testing.T) {
			base := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
			base.width, base.height = 120, 40
			m := open(base)

			// cursor.Blink is the message a focused input's blink starts with;
			// an input that receives it schedules the next blink.
			next, cmd := updateModelWithCmd(t, m, cursor.Blink())
			assert.NotNil(t, cmd, "%s: the blink must reach the focused input and schedule the next one", name)
			assert.True(t, modalStillOpen(next, name))
		})
	}
}

// TestBackgroundMessagesFlowWhileSearching is R6: the `/` prompt owns the
// keyboard only, so AI results and trash pushes land while it is open.
func TestBackgroundMessagesFlowWhileSearching(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.width, m.height = 120, 40
	m.openSearchPrompt()
	m = typeString(t, m, "anna")
	require.True(t, m.searchActive)

	m.prepareAIGeneration("AI reply")
	draft := &models.Message{AccountID: "personal", Subject: "Re: Subject 1", Body: "AI text"}
	m = updateModel(t, m, aiDraftGeneratedMsg{token: m.aiRequestToken, draft: draft, title: "AI Reply", status: "AI reply ready", focusIndex: 3})
	assert.False(t, m.aiGenerating, "the spinner stops")
	assert.Equal(t, stateCompose, m.state, "the AI result opens compose")
	// The search is committed the way enter commits it: the prompt gives up
	// the keyboard and the typed query stays applied.
	assert.False(t, m.searchActive, "the `/` prompt must not stay open behind compose")
	assert.False(t, m.searchInput.Focused())
	assert.Equal(t, "anna", m.searchQuery)
	for range 3 {
		if m.state == stateList {
			break
		}
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	}
	require.Equal(t, stateList, m.state)
	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, "anna", m.searchInput.Value(), "j moves in the list, it does not type into the search")
	assert.False(t, m.searchActive)

	m = testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList
	m.openSearchPrompt()
	m = typeString(t, m, "anna")
	m = updateModel(t, m, trashPushedMsg{id: "msg-1", err: assert.AnError})
	assert.True(t, m.statusError, "the server-move error is shown")
	assert.True(t, m.searchActive)
	assert.Equal(t, "anna", m.searchInput.Value(), "the typed query survives")
}

func TestUndoExpiryUsesTokenNotText(t *testing.T) {
	newModel := func() Model {
		m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
		m.state = stateList
		return m
	}

	// The status the undo window armed is cleared when it expires.
	archived, _ := updateModelWithCmd(t, newModel(), keyRune('a'))
	require.NotNil(t, archived.pendingUndo)
	require.Contains(t, archived.statusMessage, "archived")
	token := archived.pendingUndo.token
	expired := updateModel(t, archived, undoExpiredMsg{token: token})
	assert.Nil(t, expired.pendingUndo)
	assert.Empty(t, expired.statusMessage)

	// A newer status survives, even one with the same words.
	archived, _ = updateModelWithCmd(t, newModel(), keyRune('a'))
	token = archived.pendingUndo.token
	archived.setStatus("Message archived. Press u to undo")
	kept := updateModel(t, archived, undoExpiredMsg{token: token})
	assert.Nil(t, kept.pendingUndo)
	assert.Equal(t, "Message archived. Press u to undo", kept.statusMessage)

	// A snooze's status has other words but is armed the same way.
	snoozed, _ := newModel().snoozeSelected(time.Now().Add(2 * time.Hour))
	require.NotNil(t, snoozed.pendingUndo)
	require.Contains(t, snoozed.statusMessage, "Snoozed until")
	cleared := updateModel(t, snoozed, undoExpiredMsg{token: snoozed.pendingUndo.token})
	assert.Empty(t, cleared.statusMessage)

	// A stale token changes nothing.
	archived, _ = updateModelWithCmd(t, newModel(), keyRune('a'))
	stale := updateModel(t, archived, undoExpiredMsg{token: archived.pendingUndo.token + 1})
	assert.NotNil(t, stale.pendingUndo)
	assert.Contains(t, stale.statusMessage, "archived")
}

func TestSetOKMarksCompletedActions(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.state = stateList

	archived, _ := updateModelWithCmd(t, m, keyRune('a'))
	assert.Equal(t, statusKindOK, archived.statusKind)
	assert.Equal(t, "Message archived. Press u to undo", archived.statusMessage, "the message string is kept")

	read := updateModel(t, m, keyRune('m'))
	assert.Equal(t, statusKindOK, read.statusKind)

	synced := updateModel(t, m, syncCompletedMsg{count: 2, manual: true})
	assert.Equal(t, statusKindOK, synced.statusKind)
	assert.Equal(t, "Synced 2 messages", synced.statusMessage)

	sent := updateModel(t, m, outboxFlushedMsg{report: models.OutboxReport{Sent: 2}})
	assert.Equal(t, statusKindOK, sent.statusKind)

	failed := updateModel(t, m, syncCompletedMsg{err: assert.AnError})
	assert.Equal(t, statusKindError, failed.statusKind)
	assert.True(t, failed.statusError)

	info := m
	info.setStatus("Opening example.com…")
	assert.Equal(t, statusKindInfo, info.statusKind)
	assert.False(t, info.statusError)

	pending := m
	pending.setPending("Sending in 10s — u to undo")
	assert.Equal(t, statusKindPending, pending.statusKind)

	cleared := archived
	cleared.clearStatus()
	assert.Equal(t, statusKindInfo, cleared.statusKind)
	assert.Empty(t, cleared.statusMessage)
	assert.Zero(t, cleared.statusUndoToken)
}

func TestRenderStatusSlotShowsKindGlyphs(t *testing.T) {
	m := testModel()
	assert.Empty(t, renderStatusSlot(m, 80, tierWide), "nothing to show")

	m.setOK("Message archived. Press u to undo")
	assert.Equal(t, "✓ Message archived. Press u to undo ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))

	// While the undo window is open the slot says "u undo" once: the kept
	// message string (D8) loses its own undo tail on screen only.
	m.pendingUndo = &undoState{token: 1}
	assert.Equal(t, "✓ Message archived · u undo ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	assert.Equal(t, "Message archived. Press u to undo", m.statusMessage, "the stored string is kept")
	m.setOK("Snoozed until tomorrow 09:00 — u undoes")
	assert.Equal(t, "✓ Snoozed until tomorrow 09:00 · u undo ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	m.pendingUndo = nil
	m.pendingSend = &pendingSend{}
	m.setPending("Sending in 10s — u to undo")
	assert.Equal(t, "⇡ Sending in 10s · u undo ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	m.pendingSend = nil

	m.setError("smtp: i/o timeout")
	assert.Equal(t, "✗ smtp: i/o timeout ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	m.setRetryError("Sync failed: i/o timeout")
	assert.Equal(t, "✗ Sync failed: i/o timeout · ctrl+r retry ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	m.setError("smtp: i/o timeout")
	assert.Equal(t, "✗ smtp: i/o timeout ", ansi.Strip(renderStatusSlot(m, 80, tierWide)), "a new status drops the retry hint")

	m.setPending("Sending in 5s")
	assert.Equal(t, "⇡ Sending in 5s ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))

	// `.` repeats the last action on the selection.
	m.state = stateList
	m.lastAction = repeatableActionArchive
	m.setOK("Message archived. Press u to undo")
	m.pendingUndo = &undoState{token: 2}
	assert.Equal(t, "✓ Message archived · u undo · . repeat ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	m.pendingUndo = nil
	m.lastAction = repeatableActionNone

	m.setStatus("Opening example.com…")
	assert.Equal(t, "Opening example.com… ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))

	m.clearStatus()
	m.lastSyncAt = time.Date(2026, 11, 10, 14, 25, 0, 0, time.Local)
	assert.Equal(t, "✓ synced 14:25 ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))
	assert.Equal(t, "✓ 14:25 ", ansi.Strip(renderStatusSlot(m, 80, tierMedium)))
	assert.Empty(t, renderStatusSlot(m, 80, tierNarrow), "no idle stamp below 100 columns")

	m.syncing = true
	assert.Equal(t, loadingFrames[0]+" syncing ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))

	m.setOK("a very long message that does not fit")
	assert.LessOrEqual(t, lipgloss.Width(renderStatusSlot(m, 12, tierWide)), 12)
}

func TestLastSyncAtSetOnSuccessfulSync(t *testing.T) {
	at := time.Date(2026, 11, 10, 14, 25, 0, 0, time.Local)
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.now = func() time.Time { return at }

	m.config = &config.Config{Accounts: []config.AccountConfig{{Name: "work"}}}
	m.syncer = &syncerStub{}
	refreshing := m
	_ = refreshing.refreshMailboxCmd()
	assert.True(t, refreshing.syncing, "a refresh with a syncer starts a sync")

	failed := updateModel(t, refreshing, syncCompletedMsg{err: assert.AnError})
	assert.False(t, failed.syncing)
	assert.True(t, failed.lastSyncAt.IsZero(), "a failed sync is not a sync")

	synced := updateModel(t, refreshing, syncCompletedMsg{count: 1})
	assert.False(t, synced.syncing)
	assert.Equal(t, at, synced.lastSyncAt)

	// NewModel marks the sync Init is about to start.
	t.Setenv("POSTERO_CONFIG_DIR", t.TempDir())
	started := NewModel(Dependencies{
		Config:  &config.Config{Accounts: []config.AccountConfig{{Name: "work", Email: "me@work.example.com"}}},
		Service: &messageServiceStub{},
		Syncer:  &syncerStub{},
	})
	assert.True(t, started.syncing)
	idle := NewModel(Dependencies{
		Config:  &config.Config{Accounts: []config.AccountConfig{{Name: "work", Email: "me@work.example.com"}}},
		Service: &messageServiceStub{},
	})
	assert.False(t, idle.syncing, "without a syncer nothing syncs")
}

// TestBackgroundSyncStaysQuietAndSyncsAreCounted covers R5 and R8: Init and
// IDLE syncs do not post "Synced N messages" (the idle stamp says it), and the
// busy label stays while any of several overlapping syncs is still running.
func TestBackgroundSyncStaysQuietAndSyncsAreCounted(t *testing.T) {
	at := time.Date(2026, 11, 10, 14, 25, 0, 0, time.Local)
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.now = func() time.Time { return at }
	m.config = &config.Config{Accounts: []config.AccountConfig{{Name: "work"}}}
	m.syncer = &syncerStub{}

	background := m.syncAccountsCmd(false)
	require.NotNil(t, background)
	bgMsg, ok := background().(syncCompletedMsg)
	require.True(t, ok)
	assert.False(t, bgMsg.manual)

	_ = m.refreshMailboxCmd() // ctrl+r while the background sync runs
	require.Equal(t, 2, m.syncsInFlight)

	m = updateModel(t, m, bgMsg)
	assert.True(t, m.syncing, "the manual sync is still running")
	assert.Equal(t, "syncing", m.busyLabel())
	assert.Equal(t, "Syncing accounts...", m.statusMessage, "a background sync posts no status")
	assert.Equal(t, at, m.lastSyncAt)

	m = updateModel(t, m, syncCompletedMsg{count: 2, manual: true})
	assert.False(t, m.syncing)
	assert.Equal(t, "Synced 2 messages", m.statusMessage)

	// Idle after a background sync: the slot shows the stamp.
	m.clearStatus()
	m = updateModel(t, m, syncCompletedMsg{count: 5})
	assert.Empty(t, m.statusMessage)
	m.messagesLoading = false // the follow-up reload has landed
	assert.Equal(t, "✓ synced 14:25 ", ansi.Strip(renderStatusSlot(m, 80, tierWide)))

	// A background failure is still reported, with the retry hint.
	m = updateModel(t, m, syncCompletedMsg{err: assert.AnError})
	assert.True(t, m.statusError)
	assert.True(t, m.statusRetry)
	assert.False(t, m.syncing, "a stray completion never goes negative")
	assert.Zero(t, m.syncsInFlight)
}

func TestCurrentFolderHasNoAccountSuffix(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.activeAccountID = "personal"

	require.Equal(t, "Inbox • personal", currentMailboxTitle(m), "the display title carries the scope")
	assert.Equal(t, "Inbox", m.currentFolder())

	// With an account scope, archive drops the row at once instead of waiting
	// for the reload.
	before := len(m.messages)
	archived, _ := updateModelWithCmd(t, m, keyRune('a'))
	assert.Len(t, archived.messages, before-1)
	assert.Equal(t, []string{"msg-1"}, service.archiveCalls)

	m.sidebarItems = []string{"Inbox", "Sent", "Trash", "", "Accounts:", "  work"}
	for cursor, want := range []string{"Inbox", "Sent", "Trash", "Inbox", "Inbox", "Inbox"} {
		m.sidebarCursor = cursor
		assert.Equal(t, want, m.currentFolder(), "cursor %d", cursor)
	}
	m.sidebarCursor = 99
	assert.Equal(t, "Inbox", m.currentFolder())
}

func TestThreadCountsLoadAfterMailboxCounts(t *testing.T) {
	messages := sampleMessages()
	messages = append(messages, &models.Message{
		ID: "msg-1-reply", AccountID: "personal", ThreadID: "thread-1", Subject: "Re: Subject 1",
		From: "me@example.com", Labels: []string{"sent"}, IsRead: true, Date: time.Date(2026, 3, 21, 9, 0, 0, 0, time.UTC),
	})
	service := &messageServiceStub{inbox: messages}
	m := testModelWithService(service)
	m.state = stateList
	m.allMessages, m.messages = nil, nil

	// The page load keeps its batch shape: the load, then the counts.
	m.prepareFreshMessageFetch()
	batch, ok := m.fetchMessages()().(tea.BatchMsg)
	require.True(t, ok)
	m, next := updateModelWithCmd(t, m, resolveBatchMsgForTests(batch))
	require.NotNil(t, next)
	counts, isCounts := next().(mailboxCountsMsg)
	require.True(t, isCounts, "the mailbox counts still follow the page load")

	// The counts fire the thread counts.
	m, next = updateModelWithCmd(t, m, counts)
	require.NotNil(t, next, "the mailbox counts must fire the thread counts")
	threads, isThreads := next().(threadCountsMsg)
	require.True(t, isThreads)

	m = updateModel(t, m, threads)
	assert.Equal(t, 2, m.threadCounts[threadCountKey("personal", "thread-1")])
	assert.Equal(t, 1, m.threadCounts[threadCountKey("personal", "thread-2")])
	assert.Zero(t, m.threadCounts[threadCountKey("work", "thread-1")], "thread ids are per account")

	// Each loaded page is counted once: counts that arrive again without a
	// new page count nothing (R9).
	_, next = updateModelWithCmd(t, m, counts)
	assert.Nil(t, next, "no page was loaded since the last count")

	// An appended page counts only its own conversations.
	page := []*models.Message{{ID: "older", AccountID: "work", ThreadID: "thread-9", Date: time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)}}
	m = updateModel(t, m, messagesLoadedMsg{messages: page, appendPage: true, scopeKey: m.currentMessageScopeKey()})
	_, next = updateModelWithCmd(t, m, counts)
	require.NotNil(t, next)
	threads, isThreads = next().(threadCountsMsg)
	require.True(t, isThreads)
	assert.Len(t, threads.counts, 1, "only the appended page's thread is counted")
	assert.Contains(t, threads.counts, threadCountKey("work", "thread-9"))
}

func TestChromeGlyphsAreWidthStable(t *testing.T) {
	for _, r := range chromeGlyphs {
		glyph := string(r)
		assert.Equal(t, 1, ansi.StringWidth(glyph), "%q (U+%04X) must measure 1 cell", glyph, r)
		assert.Equal(t, 1, lipgloss.Width(glyph), "%q (U+%04X) must measure 1 cell", glyph, r)
		assert.True(t, isChromeGlyph(r))
	}
	for _, glyph := range []string{"★", "✓", "✗", "✎", "⚠", "❯", "⧗"} {
		assert.Contains(t, chromeGlyphs, glyph)
	}
	assert.False(t, isChromeGlyph('a'))

	// Drawn as chrome, a glyph is kept as is and never followed by VS16.
	m := testModel()
	m.setOK("Draft saved")
	slot := renderStatusSlot(m, 80, tierWide)
	assert.Contains(t, slot, "✓")
	starred := &models.Message{ID: "s", IsRead: true, IsStarred: true}
	glyph, _ := rowGlyph(m, starred)
	assert.Equal(t, "★", glyph)
	frame := m.accentFrame([]string{"⚠ ✎ ⧗ ❯"}, 20, "")
	for _, out := range []string{slot, glyph, frame} {
		assert.NotContains(t, out, "️")
	}
	assert.Contains(t, ansi.Strip(frame), "⚠ ✎ ⧗ ❯")

	// Mail content is still sanitised.
	assert.Equal(t, "*", sanitizeCellText("★"))
	assert.Equal(t, 3, pessimisticWidth("★ ✓"), "chrome glyphs count as one cell in the width scan")
}

func TestAttachmentWord(t *testing.T) {
	file := func(name string) *models.Attachment { return &models.Attachment{Filename: name} }
	cases := []struct {
		name string
		msg  *models.Message
		want string
	}{
		{"none", &models.Message{}, ""},
		{"nil", nil, ""},
		{"pdf", &models.Message{Attachments: []*models.Attachment{file("договор_v3.pdf")}}, "pdf"},
		{"upper case", &models.Message{Attachments: []*models.Attachment{file("INV-2026-10.PDF")}}, "pdf"},
		{"ics", &models.Message{Attachments: []*models.Attachment{file("invite.ics")}}, "ics"},
		{"markdown is just a file", &models.Message{Attachments: []*models.Attachment{file("CHANGELOG-0.9-draft.md")}}, "1 file"},
		{"key is just a file", &models.Message{Attachments: []*models.Attachment{file("stand-key.asc")}}, "1 file"},
		{"no extension", &models.Message{Attachments: []*models.Attachment{file("README")}}, "1 file"},
		{"two", &models.Message{Attachments: []*models.Attachment{file("a.pdf"), file("b.pdf")}}, "2 files"},
		{"inline parts do not count", &models.Message{Attachments: []*models.Attachment{
			file("a.pdf"), {Filename: "logo.png", Inline: true},
		}}, "pdf"},
		{"only inline", &models.Message{Attachments: []*models.Attachment{{Filename: "logo.png", Inline: true}}}, ""},
		{"summary row", &models.Message{AttachmentSummary: []models.AttachmentInfo{{Filename: "a.zip"}, {Filename: "b.zip"}, {Filename: "c"}}}, "3 files"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, attachmentWord(tc.msg), tc.name)
	}
}

func TestAttachmentInfosNeverFillAttachments(t *testing.T) {
	summary := &models.Message{AttachmentSummary: []models.AttachmentInfo{{Filename: "a.pdf", Size: 10}}}
	assert.Equal(t, summary.AttachmentSummary, attachmentInfos(summary))
	assert.Nil(t, summary.Attachments, "the summary must never become loaded attachments")

	loaded := &models.Message{
		Attachments:       []*models.Attachment{{Filename: "full.pdf", Size: 3, Data: []byte("pdf")}},
		AttachmentSummary: []models.AttachmentInfo{{Filename: "stale.pdf"}},
	}
	assert.Equal(t, []models.AttachmentInfo{{Filename: "full.pdf", Size: 3}}, attachmentInfos(loaded), "loaded blobs win")

	clone := cloneMessage(summary)
	assert.Equal(t, summary.AttachmentSummary, clone.AttachmentSummary)
	assert.Nil(t, clone.Attachments)
}

func TestRowGlyphPriority(t *testing.T) {
	m := testModel()
	p := m.styles.Palette
	invite := &models.CalendarEvent{Method: "REQUEST", UID: "u", Organizer: "o@example.com"}
	cases := []struct {
		name   string
		folder int // sidebar cursor: 0 Inbox, 2 Drafts, 5 Spam
		msg    *models.Message
		glyph  string
		color  lipgloss.TerminalColor
	}{
		{"spam", 0, &models.Message{IsSpam: true}, "⚠", p.Danger},
		{"spam inside Spam", 5, &models.Message{IsSpam: true, IsRead: true}, "", p.Text},
		{"broken signature", 0, &models.Message{IsRead: true, Meta: models.MessageMeta{Crypto: &models.CryptoStatus{Signed: true, SignatureError: "bad"}}}, "⚠", p.Danger},
		{"opaque signature", 0, &models.Message{IsRead: true, Meta: models.MessageMeta{Crypto: &models.CryptoStatus{Signed: true, SignatureError: "opaque: no key"}}}, "", p.Text},
		{"invitation outranks unread", 0, &models.Message{Meta: models.MessageMeta{Calendar: invite}}, "◆", p.Highlight},
		{"outbox", 0, &models.Message{IsRead: true, Labels: []string{models.OutboxLabel}}, "⇡", p.Snooze},
		{"snoozed", 0, &models.Message{IsRead: true, Labels: []string{models.SnoozedLabel}, Meta: models.MessageMeta{SnoozedUntil: time.Now()}}, "⧗", p.Snooze},
		{"draft", 0, &models.Message{IsDraft: true}, "✎", p.SubText},
		{"draft inside Drafts", 2, &models.Message{IsDraft: true}, "", p.Text},
		{"unread", 0, &models.Message{}, "●", p.Primary},
		{"starred", 0, &models.Message{IsRead: true, IsStarred: true}, "★", p.Highlight},
		{"starred outranks unread", 0, &models.Message{IsStarred: true}, "★", p.Highlight},
		{"answered", 0, &models.Message{IsRead: true, Flags: models.MessageFlags{Answered: true}}, "↩", p.SubText},
		{"signed", 0, &models.Message{IsRead: true, Meta: models.MessageMeta{Crypto: &models.CryptoStatus{Signed: true, SignatureValid: true}}}, "✓", p.OK},
		{"plain", 0, &models.Message{IsRead: true}, "", p.Text},
	}
	for _, tc := range cases {
		m.sidebarCursor = tc.folder
		glyph, color := rowGlyph(m, tc.msg)
		assert.Equal(t, tc.glyph, glyph, tc.name)
		assert.Equal(t, tc.color, color, tc.name)
	}
}

func TestWidthTier(t *testing.T) {
	for width, want := range map[int]tier{0: tierTiny, 59: tierTiny, 60: tierNarrow, 99: tierNarrow, 100: tierMedium, 119: tierMedium, 120: tierWide, 300: tierWide} {
		assert.Equal(t, want, widthTier(width), "width %d", width)
	}
}

func TestOverlayHelpers(t *testing.T) {
	base := strings.Join([]string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc"}, "\n")
	out := overlayAt(base, "XY\nZW", 1, 3)
	assert.Equal(t, []string{"aaaaaaaaaa", "bbbXYbbbbb", "cccZWccccc"}, strings.Split(ansi.Strip(out), "\n"))
	clipped := overlayAt(base, "1\n2\n3", 2, 0)
	assert.Equal(t, []string{"aaaaaaaaaa", "bbbbbbbbbb", "1ccccccccc"}, strings.Split(ansi.Strip(clipped), "\n"), "rows below the base are dropped")

	centered := overlayCenter("ab\ncd", "X", 4, 3)
	assert.Equal(t, []string{"ab", "cX", "    "}, strings.Split(ansi.Strip(centered), "\n"))

	forceColorProfile(t)
	m := testModel()
	styled := lipgloss.NewStyle().Foreground(m.styles.Palette.Danger).Render("alert") + "\n" +
		lipgloss.NewStyle().Foreground(m.styles.Palette.OK).Render("status")
	dimmed := m.dimScreen(styled, false)
	assert.Equal(t, "alert\nstatus", ansi.Strip(dimmed))
	faint := strings.TrimPrefix(bgParam(t, m.styles.Palette.Faint), "4")
	assert.Contains(t, dimmed, "3"+faint, "the backdrop is drawn in faint")
	kept := m.dimScreen(styled, true)
	assert.True(t, strings.HasSuffix(kept, lipgloss.NewStyle().Foreground(m.styles.Palette.OK).Render("status")), "the last row stays as it was")
}

func TestAccentFrame(t *testing.T) {
	m := testModel()
	frame := m.accentFrame([]string{"hello", "a line that is far too long for the frame"}, 20, "help")
	rows := strings.Split(ansi.Strip(frame), "\n")
	require.Len(t, rows, 4)
	for i, row := range rows {
		assert.Equal(t, 20, lipgloss.Width(row), "row %d: %q", i, row)
	}
	assert.Equal(t, "╭─ help ───────────╮", rows[0])
	assert.Equal(t, "│ hello            │", rows[1])
	assert.True(t, strings.HasSuffix(rows[2], "… │"), "a long line is cut: %q", rows[2])
	assert.Equal(t, "╰──────────────────╯", rows[3])

	plain := strings.Split(ansi.Strip(m.accentFrame(nil, 6, "")), "\n")
	assert.Equal(t, []string{"╭────╮", "╰────╯"}, plain)
}
