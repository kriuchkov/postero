package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestPinnedMessagesComeFirstWhenAsked(t *testing.T) {
	t.Parallel()
	repo := newTestRepository(t)
	ctx := context.Background()
	day := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	for i, id := range []string{"new", "mid", "old", "oldest"} {
		msg := &models.Message{ID: id, AccountID: "pin", Date: day.AddDate(0, 0, -i), Labels: []string{"inbox"}}
		msg.IsPinned = id == "old" || id == "oldest"
		require.NoError(t, repo.Save(ctx, msg))
	}

	ids := func(criteria models.SearchCriteria) []string {
		criteria.AccountID = "pin"
		messages, err := repo.Search(ctx, criteria)
		require.NoError(t, err)
		out := make([]string, 0, len(messages))
		for _, msg := range messages {
			out = append(out, msg.ID)
		}
		return out
	}
	assert.Equal(t, []string{"new", "mid", "old", "oldest"}, ids(models.SearchCriteria{}), "by date unless asked")
	assert.Equal(t, []string{"old", "oldest", "new", "mid"}, ids(models.SearchCriteria{PinnedFirst: true}))
	assert.Equal(t, []string{"oldest", "new"}, ids(models.SearchCriteria{PinnedFirst: true, Limit: 2, Offset: 1}), "pages follow the same order")

	loaded, err := repo.GetByID(ctx, "old")
	require.NoError(t, err)
	assert.True(t, loaded.IsPinned, "the pin is stored")
}

// TestOpeningAnOlderDatabaseAddsThePinColumn: a store made before pins
// existed opens, and its messages read as not pinned.
func TestOpeningAnOlderDatabaseAddsThePinColumn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `CREATE TABLE messages (
		id TEXT PRIMARY KEY, account_id TEXT, subject TEXT, from_addr TEXT, to_addrs TEXT, cc_addrs TEXT,
		bcc_addrs TEXT, body TEXT, html TEXT, date DATETIME, labels TEXT, thread_id TEXT,
		is_read BOOLEAN, is_spam BOOLEAN, is_draft BOOLEAN, is_starred BOOLEAN, size INTEGER,
		flags_seen BOOLEAN, flags_answered BOOLEAN, flags_flagged BOOLEAN, flags_draft BOOLEAN,
		flags_deleted BOOLEAN, flags_junk BOOLEAN)`)
	require.NoError(t, err)
	_, err = db.ExecContext(context.Background(), `INSERT INTO messages VALUES
		('legacy', 'acct', 'Old', 'a@example.com', '[]', '[]', '[]', 'body', '', '2026-01-02 03:04:05', '["inbox"]', 'legacy',
		 1, 0, 0, 1, 10, 1, 0, 1, 0, 0, 0)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	repoAny, err := NewRepository(path)
	require.NoError(t, err)
	repo := repoAny.(*Repository)
	t.Cleanup(func() { _ = repo.Close() })

	legacy, err := repo.GetByID(context.Background(), "legacy")
	require.NoError(t, err)
	assert.False(t, legacy.IsPinned)
	assert.True(t, legacy.IsStarred)

	listed, err := repo.Search(context.Background(), models.SearchCriteria{PinnedFirst: true})
	require.NoError(t, err)
	require.Len(t, listed, 1)
}
