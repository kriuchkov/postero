package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStarKeyStarsAndUnstars(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages[0].IsRead = true

	m = updateModel(t, m, keyRune('F'))
	assert.Equal(t, []string{"msg-1"}, service.starCalls)
	assert.True(t, m.messages[0].IsStarred)
	assert.Equal(t, "Starred", m.statusMessage)
	glyph, _ := rowGlyph(m, m.messages[0])
	assert.Equal(t, glyphStar, glyph)

	m = updateModel(t, m, keyRune('F'))
	assert.False(t, m.messages[0].IsStarred)
	assert.Equal(t, "Star removed", m.statusMessage)
}

// TestMarkUnreadInThePreviewStays: D marks what it shows read, but m there
// marks it unread again, and neither D nor the reload after it undoes that.
func TestMarkUnreadInThePreviewStays(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.width, m.height = 120, 32
	m.state = stateList

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	require.True(t, m.previewOpen)
	require.True(t, m.messages[0].IsRead, "D marks the message it opens read")

	m, cmd := updateModelWithCmd(t, m, keyRune('m'))
	assert.True(t, m.previewOpen, "m keeps D open")
	assert.False(t, m.messages[0].IsRead)
	assert.Equal(t, glyphUnread, m.previewGlyph.glyph, "D's title shows the unread dot again")
	m = runCmd(t, m, resolveCmdForTests(cmd))
	assert.False(t, m.messages[0].IsRead, "the reload does not mark it read again")
	assert.Equal(t, []string{"msg-1"}, service.markReadCalls)
	assert.Contains(t, ansi.Strip(m.View()), "Message marked as unread")
}

func TestMarkOverASelectionToggles(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages[0].IsRead = false
	m.messages[1].IsRead = true

	// Any unread message in the range: all of it is marked read.
	m = updateModel(t, m, keyRune('V'))
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('m'))
	assert.True(t, m.messages[0].IsRead)
	assert.True(t, m.messages[1].IsRead)
	assert.Equal(t, "2 messages marked as read", m.statusMessage)

	// All of it read: all of it is marked unread.
	m = updateModel(t, m, keyRune('k'))
	m = updateModel(t, m, keyRune('V'))
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('m'))
	assert.False(t, m.messages[0].IsRead)
	assert.False(t, m.messages[1].IsRead)
	assert.Equal(t, "2 messages marked as unread", m.statusMessage)
}
