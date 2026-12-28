package models

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageCreation(t *testing.T) {
	msg := &Message{
		ID:      "1",
		Subject: "Test Email",
		From:    "sender@example.com",
		To:      []string{"recipient@example.com"},
		Date:    time.Now(),
		IsRead:  false,
	}

	assert.Equal(t, "1", msg.ID)
	assert.Equal(t, "Test Email", msg.Subject)
	assert.Equal(t, "sender@example.com", msg.From)
	assert.Equal(t, []string{"recipient@example.com"}, msg.To)
	assert.False(t, msg.Date.IsZero())
	assert.False(t, msg.IsRead)
}

func TestSummarizeAttachmentsDropsDataAndIsNeverSerialized(t *testing.T) {
	assert.Nil(t, SummarizeAttachments(nil))
	assert.Nil(t, SummarizeAttachments([]*Attachment{nil}))

	summary := SummarizeAttachments([]*Attachment{
		{Filename: "a.pdf", Size: 10, MimeType: "application/pdf", Data: []byte("blob")},
		{Filename: "logo.png", MimeType: "image/png", Inline: true},
	})
	assert.Equal(t, []AttachmentInfo{
		{Filename: "a.pdf", Size: 10, MimeType: "application/pdf"},
		{Filename: "logo.png", MimeType: "image/png", Inline: true},
	}, summary)

	encoded, err := json.Marshal(&Message{ID: "m", AttachmentSummary: summary})
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "a.pdf", "the summary is read-only and never persisted")
}
