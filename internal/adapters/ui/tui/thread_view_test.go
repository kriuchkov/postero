package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func conversation() []*models.Message {
	base := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	return []*models.Message{
		{
			ID: "work-<c@x>", AccountID: "work", ThreadID: "work-<a@x>", From: "Ivan <ivan@example.com>",
			Subject: "Re: Plan", Date: base.Add(2 * time.Hour), Labels: []string{"inbox"},
			Body: "Thursday at 15:00 then.\n\nOn Tue, Me wrote:\n> Thursday?\n> > Can we meet?",
			Meta: models.MessageMeta{MessageID: "c@x", InReplyTo: "b@x", References: []string{"a@x", "b@x"}},
		},
		{
			ID: "work-<a@x>", AccountID: "work", ThreadID: "work-<a@x>", From: "Ivan <ivan@example.com>",
			Subject: "Plan", Date: base, Labels: []string{"inbox"}, Body: "Can we meet?",
			Meta: models.MessageMeta{MessageID: "a@x"},
		},
		{
			ID: "sent-1", AccountID: "work", ThreadID: "work-<a@x>", From: "Me <me@example.com>",
			Subject: "Re: Plan", Date: base.Add(time.Hour), Labels: []string{"sent"},
			Body: "Thursday?\n\nOn Mon, Ivan wrote:\n> Can we meet?",
		},
	}
}

// TestReplyFromTheTUIKeepsTheConversation guards the bug where a reply saved
// from the composer lost its thread and threading headers on the way to the
// store, so the recipient's client showed it as a new conversation.
func TestReplyFromTheTUIKeepsTheConversation(t *testing.T) {
	service := &messageServiceStub{inbox: conversation()[:1], composedDraftID: "draft-1"}
	m := testModelWithService(service)
	m.state = stateList

	m = updateModel(t, m, keyRune('r'))
	require.Equal(t, stateCompose, m.state)
	updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})

	require.Len(t, service.composeCalls, 1)
	saved := service.composeCalls[0]
	assert.Equal(t, "work-<a@x>", saved.ThreadID)
	assert.Equal(t, "c@x", saved.Meta.InReplyTo)
	assert.Equal(t, []string{"a@x", "b@x", "c@x"}, saved.Meta.References)
}

// TestConversationViewShowsTheWholeThread drives t in the reader: the single
// message says it is part of a conversation, and t lays the conversation out
// oldest first, each reply without the quote of what is already above it.
func TestConversationViewShowsTheWholeThread(t *testing.T) {
	service := &messageServiceStub{inbox: conversation()}
	m := testModelWithService(service)
	m.width, m.height = 120, 50
	m.state = stateContent
	m.listCursor = 0
	m.syncContentViewport(true)

	single := strings.Join(strings.Fields(ansi.Strip(m.wrappedBody)), " ")
	assert.Contains(t, single, "Part of a conversation of 3 messages — t shows it all")

	m = updateModel(t, m, keyRune('t'))
	require.True(t, m.threadView)
	thread := ansi.Strip(m.wrappedBody)
	first := strings.Index(thread, "Can we meet?")
	second := strings.Index(thread, "Me · ")
	third := strings.Index(thread, "› Ivan · ")
	require.True(t, first >= 0 && second > first && third > second, "oldest first, the open message marked:\n%s", thread)
	assert.Equal(t, 1, strings.Count(thread, "Can we meet?"), "quotes of earlier mail are not repeated")
	assert.NotContains(t, thread, "wrote:")
	assertNoHorizontalOverflow(t, "thread", m.View(), m.width)

	m = updateModel(t, m, keyRune('t'))
	assert.False(t, m.threadView)
}
