package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestReaderStepsToTheNeighbours(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := readerWith(service)
	require.GreaterOrEqual(t, len(m.messages), 2)
	m.messages[1].IsRead = false

	m = updateModel(t, m, keyRune('J'))
	assert.Equal(t, stateContent, m.state, "J stays in the reader")
	assert.Equal(t, 1, m.listCursor)
	assert.True(t, m.messages[1].IsRead, "the message J opens is read")
	assert.Equal(t, m.messages[1].ID, m.contentMessageID)

	m = updateModel(t, m, keyRune('K'))
	assert.Equal(t, 0, m.listCursor)
	m = updateModel(t, m, keyRune('K'))
	assert.Equal(t, 0, m.listCursor)
	assert.Equal(t, "That was the first message", m.statusMessage)

	for range len(m.messages) {
		m = updateModel(t, m, keyRune('J'))
	}
	assert.Equal(t, len(m.messages)-1, m.listCursor)
	assert.Equal(t, "That was the last message", m.statusMessage)
}

func TestSpaceInTheReaderPagesThenMovesOn(t *testing.T) {
	long := sampleLongMessage()[0]
	long.Body = strings.Repeat("A line of the long message.\n\n", 60)
	next := &models.Message{ID: "next", AccountID: "personal", Subject: "Next", From: "b@example.com", Body: "Short", Labels: []string{"inbox"}}
	service := &messageServiceStub{inbox: []*models.Message{long, next}}
	m := readerWith(service)
	require.Equal(t, long.ID, m.messages[0].ID)

	m = updateModel(t, m, spaceKey)
	assert.Equal(t, 0, m.listCursor, "space pages the message first")
	assert.Positive(t, m.contentViewport.YOffset)

	for range 20 {
		if m.contentViewport.AtBottom() {
			break
		}
		m = updateModel(t, m, spaceKey)
	}
	require.True(t, m.contentViewport.AtBottom())
	assert.Equal(t, 0, m.listCursor)

	m = updateModel(t, m, spaceKey)
	assert.Equal(t, 1, m.listCursor, "at the end, space opens the next message")
	assert.Equal(t, stateContent, m.state)
	assert.Equal(t, 0, m.contentViewport.YOffset, "the next message starts at its top")
}

func TestJAndKStepThePreviewToo(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.width, m.height = 120, 32
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)

	m = updateModel(t, m, keyRune('J'))
	assert.True(t, m.previewOpen)
	assert.Equal(t, 1, m.listCursor)
	m = updateModel(t, m, keyRune('K'))
	assert.Equal(t, 0, m.listCursor)
}
