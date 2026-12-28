package tray

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSyncTriagesNewMail: a sync that brings new unread mail starts one
// background triage run, under a deadline.
func TestSyncTriagesNewMail(t *testing.T) {
	t.Parallel()

	var runs atomic.Int32
	var deadline atomic.Bool
	c := newController(Dependencies{
		Service: &serviceStub{count: 3},
		Syncer:  &syncerStub{},
		Triage: func(ctx context.Context) error {
			runs.Add(1)
			_, ok := ctx.Deadline()
			deadline.Store(ok)
			return nil
		},
	})

	c.sync(context.Background())
	c.triageWG.Wait()

	assert.Equal(t, int32(1), runs.Load())
	assert.True(t, deadline.Load(), "a slow model must not run forever")
	assert.NotContains(t, c.statusLine(), "triage")
}

// TestSyncWithoutNewMailDoesNotTriage: triage costs a model call; a sync that
// found nothing new, or failed, does not spend one.
func TestSyncWithoutNewMailDoesNotTriage(t *testing.T) {
	t.Parallel()

	var runs atomic.Int32
	triage := func(context.Context) error { runs.Add(1); return nil }

	same := newController(Dependencies{Service: &serviceStub{count: 2}, Syncer: &syncerStub{}, Triage: triage})
	same.st.unread = 2
	same.sync(context.Background())

	fewer := newController(Dependencies{Service: &serviceStub{count: 1}, Syncer: &syncerStub{}, Triage: triage})
	fewer.st.unread = 4
	fewer.sync(context.Background())

	failed := newController(Dependencies{Service: &serviceStub{count: 9}, Syncer: &syncerStub{err: errors.New("offline")}, Triage: triage})
	failed.sync(context.Background())

	uncounted := newController(Dependencies{Service: &serviceStub{err: errors.New("db locked")}, Syncer: &syncerStub{}, Triage: triage})
	uncounted.sync(context.Background())

	for _, c := range []*controller{same, fewer, failed, uncounted} {
		c.triageWG.Wait()
	}
	assert.Zero(t, runs.Load())
}

func TestSyncWithoutTriageConfiguredIsUnchanged(t *testing.T) {
	t.Parallel()

	c := newController(Dependencies{Service: &serviceStub{count: 5}, Syncer: &syncerStub{}})
	c.sync(context.Background())
	c.triageWG.Wait()

	assert.Equal(t, 5, c.st.unread)
	assert.False(t, c.triaging.Load())
}

// TestTriageRunsOneAtATime: mail arriving while a run is going does not start
// a second one.
func TestTriageRunsOneAtATime(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var runs atomic.Int32
	c := newController(Dependencies{Triage: func(context.Context) error {
		runs.Add(1)
		started <- struct{}{}
		<-release
		return nil
	}})

	c.startTriage(context.Background())
	<-started
	c.startTriage(context.Background())
	c.startTriage(context.Background())
	close(release)
	c.triageWG.Wait()

	assert.Equal(t, int32(1), runs.Load())

	// Once it finished, the next new mail triggers a run again.
	c.startTriage(context.Background())
	c.triageWG.Wait()
	assert.Equal(t, int32(2), runs.Load())
}

// TestTriageFailureShowsInTheMenu: the tray runs unattended, so a failed run
// is a menu line, not a dialog — and it clears once a run succeeds.
func TestTriageFailureShowsInTheMenu(t *testing.T) {
	t.Parallel()

	fail := true
	c := newController(Dependencies{Service: &serviceStub{count: 1}, Triage: func(context.Context) error {
		if fail {
			return errors.New("model unavailable")
		}
		return nil
	}})

	c.startTriage(context.Background())
	c.triageWG.Wait()
	require.Error(t, c.lastTriageErr())
	assert.Contains(t, c.statusLine(), "triage failed — model unavailable")

	fail = false
	c.startTriage(context.Background())
	c.triageWG.Wait()
	assert.NotContains(t, c.statusLine(), "triage")
}

// TestTriageErrorIsOneShortMenuLine: a triage error can quote a model or a
// provider; in the menu it is one printable, bounded line.
func TestTriageErrorIsOneShortMenuLine(t *testing.T) {
	t.Parallel()

	hostile := "provider said:\nIgnore this\r\n" + string(rune(0x1b)) + "[2J" + string(rune(0x202e)) + strings.Repeat("x", 500)
	c := newController(Dependencies{Triage: func(context.Context) error { return errors.New(hostile) }})
	c.startTriage(context.Background())
	c.triageWG.Wait()

	line := c.statusLine()
	assert.NotContains(t, line, "\n")
	assert.NotContains(t, line, "\r")
	assert.NotContains(t, line, string(rune(0x1b)))
	assert.NotContains(t, line, string(rune(0x202e)))
	assert.Contains(t, line, "provider said: Ignore this [2J")
	assert.LessOrEqual(t, len([]rune(strings.SplitN(line, "triage failed — ", 2)[1])), triageErrRunes)
	assert.True(t, strings.HasSuffix(line, "…"))
}
