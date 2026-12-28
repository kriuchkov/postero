package tray

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

type serviceStub struct {
	ports.MessageService

	criteria models.SearchCriteria
	count    int
	err      error
	calls    int
}

func (s *serviceStub) CountMessages(_ context.Context, criteria models.SearchCriteria) (int, error) {
	s.criteria = criteria
	s.calls++
	return s.count, s.err
}

type syncerStub struct {
	calls    int
	err      error
	deadline bool
}

func (s *syncerStub) SyncAll(ctx context.Context) ([]*models.Message, error) {
	s.calls++
	_, s.deadline = ctx.Deadline()
	return nil, s.err
}

// TestRefreshCountsUnreadInbox pins what the badge means: unread mail in the
// inbox, asked of the store through the domain's own definition.
func TestRefreshCountsUnreadInbox(t *testing.T) {
	t.Parallel()

	service := &serviceStub{count: 7}
	c := newController(Dependencies{Service: service})

	c.refresh(context.Background())

	assert.Equal(t, 7, c.st.unread)
	require.NotNil(t, service.criteria.IsRead)
	assert.False(t, *service.criteria.IsRead, "the badge counts unread mail")
	assert.Equal(t, []string{"inbox"}, service.criteria.Labels, "and only the inbox")
	require.NotNil(t, service.criteria.IsDeleted)
	assert.False(t, *service.criteria.IsDeleted, "trashed mail is not waiting for you")
}

func TestSyncPullsThenRecountsUnderATimeout(t *testing.T) {
	t.Parallel()

	service := &serviceStub{count: 2}
	syncer := &syncerStub{}
	c := newController(Dependencies{Service: service, Syncer: syncer})

	c.sync(context.Background())

	assert.Equal(t, 1, syncer.calls)
	assert.True(t, syncer.deadline, "a stuck server must not wedge the tray")
	assert.Equal(t, 1, service.calls, "a sync is followed by a recount")
	assert.Equal(t, 2, c.st.unread)
	assert.False(t, c.st.lastSync.IsZero())
}

// TestSyncFailureIsRememberedNotFatal: the tray runs unattended, so a failed
// sync becomes a menu line and the icon keeps working.
func TestSyncFailureIsRememberedNotFatal(t *testing.T) {
	t.Parallel()

	syncer := &syncerStub{err: errors.New("dial tcp: no route to host")}
	c := newController(Dependencies{Service: &serviceStub{count: 4}, Syncer: syncer})

	c.sync(context.Background())

	assert.True(t, c.st.lastSync.IsZero(), "a failed sync is not a sync")
	assert.Contains(t, c.statusLine(), "Sync failed")
	assert.Equal(t, 4, c.st.unread, "the count still refreshes from the local store")
}

func TestTitleIsQuietOnAnEmptyInbox(t *testing.T) {
	t.Parallel()

	c := newController(Dependencies{})
	assert.Empty(t, c.title(), "a clean inbox shows the icon alone")

	c.st.unread = 12
	assert.Equal(t, "12", c.title())

	loud := newController(Dependencies{ShowZero: true})
	assert.Equal(t, "0", loud.title(), "show_zero keeps the badge visible")
}

func TestTooltipAndStatusLineDescribeTheState(t *testing.T) {
	t.Parallel()

	c := newController(Dependencies{})
	assert.Equal(t, "Postero — no unread mail", c.tooltip())

	c.st.unread = 1
	assert.Equal(t, "Postero — 1 unread message", c.tooltip())

	c.st.unread = 3
	assert.Equal(t, "Postero — 3 unread messages", c.tooltip())

	c.st.lastSync = time.Now().Add(-90 * time.Second)
	assert.Contains(t, c.statusLine(), "synced 1m ago")
}

func TestDefaultSyncIntervalIsFiveMinutes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, defaultSyncInterval, newController(Dependencies{}).deps.Interval)
	assert.Equal(t, countInterval, newController(Dependencies{}).countEvery,
		"the local recount runs far more often than the network sync")
	assert.Equal(t, 30*time.Second, newController(Dependencies{Interval: 30 * time.Second}).deps.Interval)
}

func TestHumanizeSince(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "just now", humanizeSince(5*time.Second))
	assert.Equal(t, "3m ago", humanizeSince(3*time.Minute))
	assert.Equal(t, "2h ago", humanizeSince(2*time.Hour))
	assert.Equal(t, "1d ago", humanizeSince(25*time.Hour))
}
