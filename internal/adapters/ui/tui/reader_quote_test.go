package tui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func quotedReply() *models.Message {
	return &models.Message{
		ID: "reply", AccountID: "personal", From: "Ivan <ivan@example.com>", Subject: "Re: Plan", Date: time.Now(),
		Labels: []string{"inbox"},
		Body: "Works for me, see you on Monday.\n\nOn Tue, 24 Nov 2026, User wrote:\n" +
			"> Shall we meet on Monday?\n> The room is booked from ten.\n> Bring the draft.",
	}
}

func readerText(m Model) string { return ansi.Strip(m.View()) }

func TestReaderFoldsTheQuotedTail(t *testing.T) {
	m := readerModelWith(t, quotedReply())

	view := readerText(m)
	assert.Contains(t, view, "Works for me, see you on Monday.")
	assert.NotContains(t, view, "Shall we meet on Monday?")
	assert.NotContains(t, view, "User wrote:", "the attribution folds with the quote")
	assert.Contains(t, view, "▸ quoted text folded (3 lines) · Q shows it")

	m = updateModel(t, m, keyRune('Q'))
	view = readerText(m)
	assert.Equal(t, "Quote shown", m.statusMessage)
	assert.Contains(t, view, "Shall we meet on Monday?")
	assert.Contains(t, view, "User wrote:")
	assert.NotContains(t, view, "quoted text folded")

	m = updateModel(t, m, keyRune('Q'))
	assert.Equal(t, "Quote folded", m.statusMessage)
	assert.NotContains(t, readerText(m), "Shall we meet on Monday?")

	// Shown, then R is left: it is folded the next time.
	m = updateModel(t, m, keyRune('Q'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateList, m.state)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateContent, m.state)
	assert.NotContains(t, readerText(m), "Shall we meet on Monday?")
}

func TestReaderKeepsWhatIsNotATail(t *testing.T) {
	onlyQuote := quotedReply()
	onlyQuote.Body = "> Shall we meet on Monday?\n> The room is booked from ten."
	m := readerModelWith(t, onlyQuote)
	assert.Contains(t, readerText(m), "Shall we meet on Monday?", "a message that is only a quote is not folded away")
	m = updateModel(t, m, keyRune('Q'))
	assert.Equal(t, "No quoted text to fold", m.statusMessage)

	bottomPosted := quotedReply()
	bottomPosted.Body = "> Shall we meet on Monday?\n\nYes, Monday works."
	m = readerModelWith(t, bottomPosted)
	view := readerText(m)
	assert.Contains(t, view, "Shall we meet on Monday?")
	assert.NotContains(t, view, "quoted text folded")
}

func TestPreviewShowsTheWholeMessage(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: []*models.Message{quotedReply()}})
	m.width, m.height = 120, 40
	m.state = stateList
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)
	view := readerText(m)
	assert.Contains(t, view, "Shall we meet on Monday?", "D shows the message as it is")
	assert.NotContains(t, view, "quoted text folded")
}
