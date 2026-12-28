package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// pinInbox is five inbox messages, oldest first, with a service behind them.
func pinInbox(t *testing.T) (Model, *messageServiceStub, []*models.Message) {
	t.Helper()
	inbox := manyDraftMessages(5)
	for _, msg := range inbox {
		msg.IsDraft = false
		msg.Labels = []string{"inbox"}
	}
	service := &messageServiceStub{inbox: inbox}
	m := testModelWithService(service)
	m.width, m.height = 160, 36
	m.state = stateList
	m = reloadList(t, m, m.fetchMessages())
	require.Len(t, m.messages, len(inbox))
	return m, service, inbox
}

// reloadList runs cmd and applies the list pages it loads.
func reloadList(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for _, msg := range drainCmd(t, cmd) {
		if page, ok := msg.(messagesLoadedMsg); ok {
			m = updateModel(t, m, page)
		}
	}
	return m
}

func sectionLabels(m Model) []string {
	var labels []string
	for _, row := range buildListRows(m) {
		if row.kind == listRowSection {
			labels = append(labels, row.label)
		}
	}
	return labels
}

// TestPinKeyMovesTheMessageToTheTop: p pins the message under the cursor,
// which moves into PINNED at the top with the cursor on it; p again puts it
// back among the days.
func TestPinKeyMovesTheMessageToTheTop(t *testing.T) {
	m, service, inbox := pinInbox(t)
	m.listCursor = 3
	target := m.currentMessageID()
	place := m.listCursor

	m, cmd := updateModelWithCmd(t, m, keyRune('p'))
	m = reloadList(t, m, cmd)
	assert.True(t, service.inbox[indexOfID(inbox, target)].IsPinned, "the pin is saved")
	assert.Equal(t, target, m.messages[0].ID, "the pinned message heads the list")
	assert.Equal(t, target, m.currentMessageID(), "the cursor goes with it")
	assert.Equal(t, "Pinned to the top", m.statusMessage)
	labels := sectionLabels(m)
	require.NotEmpty(t, labels)
	assert.Equal(t, "PINNED · 1", labels[0])
	assert.Contains(t, ansi.Strip(m.View()), "PINNED · 1")
	assert.Contains(t, keyItemNames(browseKeyItems(m, tierWide)), "p unpin", "the key says what it does now")

	m, cmd = updateModelWithCmd(t, m, keyRune('p'))
	m = reloadList(t, m, cmd)
	assert.False(t, service.inbox[indexOfID(inbox, target)].IsPinned)
	assert.Equal(t, target, m.messages[place].ID, "unpinned, it goes back to its day")
	assert.Equal(t, target, m.currentMessageID())
	assert.Equal(t, "Unpinned", m.statusMessage)
	assert.NotContains(t, sectionLabels(m)[0], "PINNED")
	assert.Contains(t, keyItemNames(browseKeyItems(m, tierWide)), "p pin")
}

// TestPinKeyInPreviewKeepsTheMessageOnScreen: p in D pins the message D
// shows, and D goes on showing it.
func TestPinKeyInPreviewKeepsTheMessageOnScreen(t *testing.T) {
	m, _, _ := pinInbox(t)
	m.listCursor = 2
	target := m.currentMessageID()
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)

	m, cmd := updateModelWithCmd(t, m, keyRune('p'))
	m = reloadList(t, m, cmd)
	assert.True(t, m.previewOpen, "p does not close D")
	assert.Equal(t, target, m.currentMessageID(), "D still shows the same message")
	assert.True(t, m.messages[m.listCursor].IsPinned)
	assert.Equal(t, "1 of 1 pinned", previewPosition(m), "D counts the message within PINNED")
	assert.Contains(t, ansi.Strip(previewKeyRow(m, previewGeom(m))), "p unpin")
}

// TestPinKeyInReader: p in R pins the message being read.
func TestPinKeyInReader(t *testing.T) {
	m, _, _ := pinInbox(t)
	m.listCursor = 1
	target := m.currentMessageID()
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateContent, m.state)

	m, cmd := updateModelWithCmd(t, m, keyRune('p'))
	m = reloadList(t, m, cmd)
	assert.Equal(t, stateContent, m.state)
	assert.Equal(t, target, m.currentMessageID())
	assert.True(t, m.messages[m.listCursor].IsPinned)
	assert.Contains(t, keyItemNames(readerKeyItems(m)), "p unpin")
}

func indexOfID(messages []*models.Message, id string) int {
	for index, msg := range messages {
		if msg.ID == id {
			return index
		}
	}
	return -1
}
