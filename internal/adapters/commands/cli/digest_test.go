package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// TestDigestReadsUnreadMailOnly pins the scope of the digest: it summarizes
// unread inbox mail and nothing else. Read mail is already triaged, and drafts,
// spam and trash are not inbox at all.
func TestDigestReadsUnreadMailOnly(t *testing.T) {
	t.Parallel()

	criteria := digestCriteria("personal", 25)

	require.NotNil(t, criteria.IsRead, "the digest must filter on the read flag")
	assert.False(t, *criteria.IsRead, "only unread mail is summarized")
	assert.Equal(t, []string{"inbox"}, criteria.Labels)
	assert.Equal(t, "personal", criteria.AccountID)
	assert.Equal(t, 25, criteria.Limit)

	require.NotNil(t, criteria.IsDeleted)
	assert.False(t, *criteria.IsDeleted)
	require.NotNil(t, criteria.IsDraft)
	assert.False(t, *criteria.IsDraft)
	require.NotNil(t, criteria.IsSpam)
	assert.False(t, *criteria.IsSpam)
}

// TestDigestSkipsReadMessages guards the filter itself: a read message must not
// pass the digest criteria even though it sits in the same inbox.
func TestDigestSkipsReadMessages(t *testing.T) {
	t.Parallel()

	criteria := digestCriteria("", 10)
	unread := &models.Message{ID: "u1", Labels: []string{"inbox"}}
	read := &models.Message{ID: "r1", Labels: []string{"inbox"}, IsRead: true}

	assert.True(t, models.MatchesCriteria(unread, criteria))
	assert.False(t, models.MatchesCriteria(read, criteria), "read mail is out of scope")
}
