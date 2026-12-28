package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func newTestRepository(t *testing.T) *Repository {
	t.Helper()
	repo, err := NewRepository(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	return repo.(*Repository)
}

func TestSaveRoundTripsAttachments(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	message := &models.Message{
		ID:      "att-1",
		Subject: "With attachment",
		To:      []string{"rcpt@example.com"},
		Body:    "body",
		Attachments: []*models.Attachment{
			{Filename: "report.txt", MimeType: "text/plain", Size: 7, Data: []byte("payload")},
		},
	}
	require.NoError(t, repo.Save(ctx, message))

	loaded, err := repo.GetByID(ctx, "att-1")
	require.NoError(t, err)
	require.Len(t, loaded.Attachments, 1)
	assert.Equal(t, "report.txt", loaded.Attachments[0].Filename)
	assert.Equal(t, "text/plain", loaded.Attachments[0].MimeType)
	assert.Equal(t, []byte("payload"), loaded.Attachments[0].Data)
}

func TestSaveIsIdempotentByID(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	var seeded int
	require.NoError(t, repo.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&seeded))

	message := &models.Message{ID: "stable-1", Subject: "First", Body: "body"}
	require.NoError(t, repo.Save(ctx, message))
	message.Subject = "Updated"
	require.NoError(t, repo.Save(ctx, message))

	var count int
	require.NoError(t, repo.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&count))
	assert.Equal(t, seeded+1, count, "saving the same id twice must not create duplicates")

	loaded, err := repo.GetByID(ctx, "stable-1")
	require.NoError(t, err)
	assert.Equal(t, "Updated", loaded.Subject)
}

func TestSaveBatchPersistsAllInOneTransaction(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	batch := []*models.Message{
		{ID: "batch-1", Subject: "One", Body: "a"},
		{ID: "batch-2", Subject: "Two", Body: "b"},
		{ID: "batch-3", Subject: "Three", Body: "c"},
	}
	require.NoError(t, repo.SaveBatch(ctx, batch))

	for _, want := range batch {
		loaded, err := repo.GetByID(ctx, want.ID)
		require.NoError(t, err)
		assert.Equal(t, want.Subject, loaded.Subject)
	}

	// Idempotent: re-saving the same batch must not duplicate rows.
	require.NoError(t, repo.SaveBatch(ctx, batch))
	var count int
	require.NoError(t, repo.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages").Scan(&count))
	assert.Equal(t, len(batch), count)

	assert.NoError(t, repo.SaveBatch(ctx, nil), "empty batch is a no-op")
}

func TestListAndSearchSkipAttachmentBlobs(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	require.NoError(t, repo.Save(ctx, &models.Message{
		ID:      "att-2",
		Subject: "With attachment",
		Body:    "body",
		Labels:  []string{"inbox"},
		Attachments: []*models.Attachment{
			{Filename: "report.txt", MimeType: "text/plain", Data: []byte("payload")},
		},
	}))

	listed, err := repo.List(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Nil(t, listed[0].Attachments, "list rows must stay summaries")

	found, err := repo.Search(ctx, models.SearchCriteria{Query: "attachment", Limit: 10})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Nil(t, found[0].Attachments, "search rows must stay summaries")

	full, err := repo.GetByID(ctx, "att-2")
	require.NoError(t, err)
	require.Len(t, full.Attachments, 1)
	assert.Equal(t, []byte("payload"), full.Attachments[0].Data)
}

func TestSearchReturnsAttachmentSummaryWithoutBlobs(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	require.NoError(t, repo.Save(ctx, &models.Message{
		ID:      "att-sum",
		Subject: "Contract",
		Labels:  []string{"inbox"},
		Attachments: []*models.Attachment{
			{Filename: "contract_v3.pdf", MimeType: "application/pdf", Size: 212 * 1024, Data: []byte("pdf bytes")},
			{Filename: "logo.png", MimeType: "image/png", Size: 42, Data: []byte("png"), Inline: true},
		},
	}))
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "no-att", Subject: "Plain", Labels: []string{"inbox"}}))
	require.NoError(t, repo.Save(ctx, &models.Message{
		ID: "empty-att", Subject: "Cleared", Labels: []string{"inbox"}, Attachments: []*models.Attachment{},
	}))

	found, err := repo.Search(ctx, models.SearchCriteria{Labels: []string{"inbox"}, Limit: 10})
	require.NoError(t, err)
	byID := map[string]*models.Message{}
	for _, msg := range found {
		byID[msg.ID] = msg
	}
	require.Len(t, byID, 3)

	withFiles := byID["att-sum"]
	assert.Nil(t, withFiles.Attachments, "the metadata must never be loaded as attachments")
	assert.Equal(t, []models.AttachmentInfo{
		{Filename: "contract_v3.pdf", Size: 212 * 1024, MimeType: "application/pdf"},
		{Filename: "logo.png", Size: 42, MimeType: "image/png", Inline: true},
	}, withFiles.AttachmentSummary)
	assert.Nil(t, byID["no-att"].AttachmentSummary)
	assert.Nil(t, byID["empty-att"].AttachmentSummary)

	// Saving a row loaded with only the summary keeps the stored blobs.
	withFiles.Subject = "Contract (read)"
	require.NoError(t, repo.Save(ctx, withFiles))
	full, err := repo.GetByID(ctx, "att-sum")
	require.NoError(t, err)
	assert.Equal(t, "Contract (read)", full.Subject)
	require.Len(t, full.Attachments, 2)
	assert.Equal(t, []byte("pdf bytes"), full.Attachments[0].Data)
	assert.Equal(t, []byte("png"), full.Attachments[1].Data)
}

func TestSaveWithNilAttachmentsKeepsStoredBlobs(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	require.NoError(t, repo.Save(ctx, &models.Message{
		ID:      "att-3",
		Subject: "Original",
		Attachments: []*models.Attachment{
			{Filename: "keep.txt", MimeType: "text/plain", Data: []byte("keep me")},
		},
	}))

	// Simulate restoring a summary snapshot (loaded without attachments).
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "att-3", Subject: "Restored"}))

	full, err := repo.GetByID(ctx, "att-3")
	require.NoError(t, err)
	assert.Equal(t, "Restored", full.Subject)
	require.Len(t, full.Attachments, 1, "nil attachments must not wipe stored blobs")
	assert.Equal(t, "keep.txt", full.Attachments[0].Filename)

	// An explicit empty slice clears them.
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "att-3", Subject: "Cleared", Attachments: []*models.Attachment{}}))
	full, err = repo.GetByID(ctx, "att-3")
	require.NoError(t, err)
	assert.Empty(t, full.Attachments)
}

// TestCountMatchesSearchForTheSameCriteria is the guarantee the mailbox
// counters rest on: whatever a listing returns, Count reports the same
// population — including the unread badge the menu bar shows.
func TestCountMatchesSearchForTheSameCriteria(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()

	messages := []*models.Message{
		{ID: "u1", AccountID: "personal", Subject: "unread one", Labels: []string{"inbox"}},
		{ID: "u2", AccountID: "personal", Subject: "unread two", Labels: []string{"inbox"}},
		{ID: "r1", AccountID: "personal", Subject: "read", Labels: []string{"inbox"}, IsRead: true},
		{ID: "s1", AccountID: "personal", Subject: "spam", Labels: []string{"inbox"}, IsSpam: true},
		{ID: "t1", AccountID: "personal", Subject: "trashed", Labels: []string{"inbox"}, IsDeleted: true},
		{ID: "o1", AccountID: "work", Subject: "other account", Labels: []string{"inbox"}},
	}
	for _, message := range messages {
		require.NoError(t, repo.Save(ctx, message))
	}

	unreadInbox := models.MailboxInbox.UnreadCriteria("personal")
	count, err := repo.Count(ctx, unreadInbox)
	require.NoError(t, err)
	assert.Equal(t, 2, count, "spam, trashed, read and other-account mail are not waiting for you")

	found, err := repo.Search(ctx, unreadInbox)
	require.NoError(t, err)
	assert.Len(t, found, count, "Count and Search must agree on the same criteria")

	// Pagination bounds the listing but must not bound the reported total.
	paged := unreadInbox
	paged.Limit = 1
	pagedFound, err := repo.Search(ctx, paged)
	require.NoError(t, err)
	assert.Len(t, pagedFound, 1)

	pagedCount, err := repo.Count(ctx, paged)
	require.NoError(t, err)
	assert.Equal(t, 2, pagedCount, "a page size is not a mailbox size")
}

func TestSearchTreatsWildcardsLiterally(t *testing.T) {
	repo, err := NewRepository(":memory:")
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "otp", Subject: "Your code", Body: "code is 482913"}))
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "pct", Subject: "Sale 50% off", Body: "under_score"}))

	for _, probe := range []string{"code is 4_2", "code is %", "code is _", "4%3"} {
		found, err := repo.Search(ctx, models.SearchCriteria{Query: probe})
		require.NoError(t, err)
		assert.Emptyf(t, found, "%q must not work as a wildcard probe", probe)
	}
	for _, literal := range []string{"50%", "under_score", "code is 48"} {
		found, err := repo.Search(ctx, models.SearchCriteria{Query: literal})
		require.NoError(t, err)
		assert.Lenf(t, found, 1, "%q is still found as literal text", literal)
	}
}
