package file

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

func TestNewRepository(t *testing.T) {
	repo, err := NewRepository(t.TempDir())
	require.NoError(t, err)
	assert.NotNil(t, repo)
}

func TestRepositorySaveGetListAndSearch(t *testing.T) {
	repoAny, err := NewRepository(t.TempDir())
	require.NoError(t, err)
	repo := repoAny.(*Repository)
	ctx := context.Background()

	older := &models.Message{
		ID:        "msg-old",
		AccountID: "gmail",
		Subject:   "Older message",
		From:      "old@example.com",
		To:        []string{"me@example.com"},
		Body:      "old body",
		Labels:    []string{"inbox"},
		Date:      time.Date(2026, 3, 21, 10, 0, 0, 0, time.UTC),
	}
	newer := &models.Message{
		ID:        "msg-new",
		AccountID: "gmail",
		Subject:   "Sprint update",
		From:      "lead@example.com",
		To:        []string{"me@example.com"},
		Body:      "project status",
		Labels:    []string{"inbox", "work"},
		Date:      time.Date(2026, 3, 22, 10, 0, 0, 0, time.UTC),
	}

	require.NoError(t, repo.Save(ctx, older))
	require.NoError(t, repo.Save(ctx, newer))

	loaded, err := repo.GetByID(ctx, newer.ID)
	require.NoError(t, err)
	assert.Equal(t, newer.Subject, loaded.Subject)

	listed, err := repo.List(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, listed, 2)
	assert.Equal(t, newer.ID, listed[0].ID)
	assert.Equal(t, older.ID, listed[1].ID)

	results, err := repo.Search(ctx, models.SearchCriteria{Subject: "sprint", AccountID: "gmail", Labels: []string{"work"}})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, newer.ID, results[0].ID)
}

func TestRepositoryMutationsAndDelete(t *testing.T) {
	repoAny, err := NewRepository(t.TempDir())
	require.NoError(t, err)
	repo := repoAny.(*Repository)
	ctx := context.Background()

	message := &models.Message{
		ID:        "msg-1",
		AccountID: "personal",
		Subject:   "Hello",
		From:      "sender@example.com",
		To:        []string{"me@example.com"},
		Body:      "body",
		Date:      time.Now(),
	}
	require.NoError(t, repo.Save(ctx, message))

	require.NoError(t, repo.MarkAsRead(ctx, message.ID))
	require.NoError(t, repo.MarkAsSpam(ctx, message.ID))

	loaded, err := repo.GetByID(ctx, message.ID)
	require.NoError(t, err)
	assert.True(t, loaded.IsRead)
	assert.True(t, loaded.IsSpam)
	assert.True(t, loaded.Flags.Seen)
	assert.True(t, loaded.Flags.Junk)

	require.NoError(t, repo.Delete(ctx, message.ID))
	_, err = repo.GetByID(ctx, message.ID)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestSearchFillsAttachmentSummary(t *testing.T) {
	repo, err := NewRepository(t.TempDir())
	require.NoError(t, err)
	ctx := context.Background()

	require.NoError(t, repo.Save(ctx, &models.Message{
		ID:     "with-file",
		Labels: []string{"inbox"},
		Attachments: []*models.Attachment{
			{Filename: "invoice.pdf", MimeType: "application/pdf", Size: 1024, Data: []byte("pdf")},
		},
	}))
	require.NoError(t, repo.Save(ctx, &models.Message{ID: "plain", Labels: []string{"inbox"}}))

	found, err := repo.Search(ctx, models.SearchCriteria{Labels: []string{"inbox"}})
	require.NoError(t, err)
	require.Len(t, found, 2)
	byID := map[string]*models.Message{found[0].ID: found[0], found[1].ID: found[1]}
	assert.Equal(t, []models.AttachmentInfo{{Filename: "invoice.pdf", Size: 1024, MimeType: "application/pdf"}},
		byID["with-file"].AttachmentSummary)
	assert.Nil(t, byID["plain"].AttachmentSummary)

	// The summary is never written to disk.
	stored, err := repo.GetByID(ctx, "with-file")
	require.NoError(t, err)
	assert.Nil(t, stored.AttachmentSummary)
}

func TestSearchListsPinnedFirstWhenAsked(t *testing.T) {
	repoAny, err := NewRepository(t.TempDir())
	require.NoError(t, err)
	repo := repoAny.(*Repository)
	ctx := context.Background()
	day := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	for i, id := range []string{"new", "mid", "old"} {
		require.NoError(t, repo.Save(ctx, &models.Message{ID: id, Date: day.AddDate(0, 0, -i), IsPinned: id == "old"}))
	}

	ids := func(criteria models.SearchCriteria) []string {
		messages, err := repo.Search(ctx, criteria)
		require.NoError(t, err)
		out := make([]string, 0, len(messages))
		for _, msg := range messages {
			out = append(out, msg.ID)
		}
		return out
	}
	assert.Equal(t, []string{"new", "mid", "old"}, ids(models.SearchCriteria{}))
	assert.Equal(t, []string{"old", "new", "mid"}, ids(models.SearchCriteria{PinnedFirst: true}))
	assert.Equal(t, []string{"new"}, ids(models.SearchCriteria{PinnedFirst: true, Limit: 1, Offset: 1}))
}
