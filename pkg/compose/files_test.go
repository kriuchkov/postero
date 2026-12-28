package compose

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestForwardFilesCopiesFilesNotInlineParts(t *testing.T) {
	original := &models.Message{Attachments: []*models.Attachment{
		{Filename: "invoice.pdf", MimeType: "application/pdf", Size: 3, Data: []byte("pdf")},
		{Filename: "logo.png", MimeType: "image/png", Inline: true, ContentID: "logo", Data: []byte("png")},
		{Filename: "unloaded.txt"},
		nil,
	}}

	files := ForwardFiles(original)
	require.Len(t, files, 1)
	assert.Equal(t, "invoice.pdf", files[0].Filename)
	files[0].Data[0] = 'X'
	assert.Equal(t, []byte("pdf"), original.Attachments[0].Data, "the forward holds a copy")
}

func TestMentionsAttachment(t *testing.T) {
	for _, body := range []string{
		"Hi, the report is attached.",
		"See the attachment",
		"Отчёт во вложении.",
		"Прикрепляю договор",
		"Die Rechnung anbei.",
		"Voici la pièce jointe.",
	} {
		assert.True(t, MentionsAttachment(body), body)
	}
	for _, body := range []string{
		"Thanks, see you tomorrow.",
		"Sounds good.\n\nOn Tue, 24 Nov 2026, Ivan wrote:\n> the file is attached",
		"> I attached the file\nGot it, thanks",
		"FYI\n\n---------- Forwarded message ----------\nSee the attachment",
		"The detachment arrives on Monday.", // only whole words count
	} {
		assert.False(t, MentionsAttachment(body), body)
	}
}
