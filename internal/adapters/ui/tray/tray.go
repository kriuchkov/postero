// Package tray implements the menu bar (status bar) integration: an icon that
// shows how much unread mail is waiting and pulls new mail on a timer.
//
// The platform-specific rendering lives in tray_darwin.go; everything here is
// portable and testable without a status bar, so the sync/count logic is
// covered by ordinary unit tests.
package tray

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// defaultSyncInterval is how often the tray pulls new mail when the config
	// says nothing. Mail is not urgent enough to poll harder, and every sync is
	// a full IMAP round-trip per account.
	defaultSyncInterval = 5 * time.Minute
	// countInterval is the cheap local refresh: a COUNT against the local
	// store, so reading mail in the TUI updates the badge without waiting for
	// the next sync.
	countInterval = 20 * time.Second
	// syncTimeout bounds one sync round so an unreachable server cannot wedge
	// the tray until the process is killed.
	syncTimeout = 2 * time.Minute
	// triageTimeout bounds one background triage run: a model call over a
	// batch of mail, which can be slow but must not run forever.
	triageTimeout = 5 * time.Minute
)

// Dependencies carries the ports the tray needs, assembled by the composition
// root. The tray never builds its own repository or transport.
type Dependencies struct {
	Service  ports.MessageService
	Syncer   ports.MailboxSyncer
	Interval time.Duration
	// Watcher, when set, syncs as soon as a server announces new mail
	// instead of waiting for the next interval.
	Watcher ports.MailWatcher
	// ShowZero keeps the badge visible ("0") on an empty inbox; by default the
	// icon stands alone so a clean inbox is visually quiet.
	ShowZero bool
	// Triage, when set, runs after a sync that brought new unread mail. It
	// runs in the background, one run at a time, so a slow model never holds
	// up the menu.
	Triage func(ctx context.Context) error
}

// state is what the menu bar shows: the unread count plus the outcome of the
// last sync attempt.
type state struct {
	unread   int
	lastSync time.Time
	lastErr  error
}

// controller owns the tray's state and the two clocks that drive it.
type controller struct {
	deps Dependencies
	st   state
	// countEvery is the local recount cadence. It lives here rather than in the
	// platform loop so the timing policy stays with the rest of the logic.
	countEvery time.Duration

	// Background triage: at most one run at a time; its last error is read
	// by the menu from the platform loop, hence the mutex.
	triaging  atomic.Bool
	triageWG  sync.WaitGroup
	triageMu  sync.Mutex
	triageErr error
}

func newController(deps Dependencies) *controller {
	if deps.Interval <= 0 {
		deps.Interval = defaultSyncInterval
	}
	return &controller{deps: deps, countEvery: countInterval}
}

// refresh recounts unread mail from the local store. It is cheap (one COUNT)
// and never touches the network.
func (c *controller) refresh(ctx context.Context) {
	if c.deps.Service == nil {
		return
	}
	unread, err := c.deps.Service.CountMessages(ctx, models.MailboxInbox.UnreadCriteria(""))
	if err != nil {
		c.st.lastErr = err
		return
	}
	c.st.unread = unread
}

// sync pulls new mail from every configured account, then recounts. A failed
// sync is remembered for the menu instead of being surfaced as a dialog: the
// tray runs unattended, and a laptop that just woke up should not shout.
func (c *controller) sync(ctx context.Context) {
	if c.deps.Syncer == nil {
		return
	}
	syncCtx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()

	before := c.st.unread
	_, err := c.deps.Syncer.SyncAll(syncCtx)
	c.st.lastErr = err
	if err == nil {
		c.st.lastSync = time.Now()
	}
	c.refresh(ctx)
	if err == nil && c.st.lastErr == nil && c.st.unread > before {
		c.startTriage(ctx)
	}
}

// startTriage runs triage in the background unless a run is already going.
// New mail during a run is picked up by the next sync that brings more.
func (c *controller) startTriage(ctx context.Context) {
	if c.deps.Triage == nil || !c.triaging.CompareAndSwap(false, true) {
		return
	}
	c.triageWG.Go(func() {
		defer c.triaging.Store(false)
		runCtx, cancel := context.WithTimeout(ctx, triageTimeout)
		defer cancel()
		err := c.deps.Triage(runCtx)
		c.triageMu.Lock()
		c.triageErr = err
		c.triageMu.Unlock()
	})
}

func (c *controller) lastTriageErr() error {
	c.triageMu.Lock()
	defer c.triageMu.Unlock()
	return c.triageErr
}

// maintain does the time-driven work nothing else would do while the TUI is
// closed: it brings snoozed mail back to the inbox and sends what the outbox
// has due (scheduled mail, retries of failed sends).
func (c *controller) maintain(ctx context.Context) {
	if c.deps.Service == nil {
		return
	}
	now := time.Now()
	if _, err := c.deps.Service.WakeSnoozed(ctx, now); err != nil {
		c.st.lastErr = err
		return
	}
	report, err := c.deps.Service.FlushOutbox(ctx, now)
	switch {
	case err != nil:
		c.st.lastErr = err
	case report.Failed > 0:
		c.st.lastErr = fmt.Errorf("sending failed: %s", report.LastError)
	}
}

// watchRetryDelay is the pause after a failed watch before watching again.
const watchRetryDelay = time.Minute

// watch signals arrived on each new-mail announcement until ctx ends.
func watch(ctx context.Context, watcher ports.MailWatcher, arrived chan<- struct{}) {
	for ctx.Err() == nil {
		if err := watcher.WaitForMail(ctx); err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(watchRetryDelay):
			}
			continue
		}
		select {
		case arrived <- struct{}{}:
		default: // a sync is already pending
		}
	}
}

// title is the text next to the icon: the unread count, or nothing when the
// inbox is clean (a quiet menu bar is the point of a badge).
func (c *controller) title() string {
	if c.st.unread == 0 && !c.deps.ShowZero {
		return ""
	}
	return strconv.Itoa(c.st.unread)
}

// tooltip and statusLine describe the same state at two lengths: the tooltip is
// what hovering shows, the status line is the first (non-clickable) menu entry.
func (c *controller) tooltip() string {
	switch {
	case c.st.unread == 1:
		return "Postero — 1 unread message"
	case c.st.unread > 1:
		return fmt.Sprintf("Postero — %d unread messages", c.st.unread)
	default:
		return "Postero — no unread mail"
	}
}

func (c *controller) statusLine() string {
	if c.st.lastErr != nil {
		return "Sync failed — " + c.st.lastErr.Error()
	}
	line := c.tooltip()
	if !c.st.lastSync.IsZero() {
		line = fmt.Sprintf("%s · synced %s", line, humanizeSince(time.Since(c.st.lastSync)))
	}
	if err := c.lastTriageErr(); err != nil {
		line += " · triage failed — " + menuText(err.Error(), triageErrRunes)
	}
	return line
}

// triageErrRunes bounds a triage error in the menu: it can quote what a model
// or a provider answered, and a menu entry is one short line.
const triageErrRunes = 120

// menuText keeps text fit for a menu entry: printable, one line, bounded.
func menuText(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return text
}

// humanizeSince renders how long ago the last sync finished, at the resolution
// a person cares about when glancing at a menu.
func humanizeSince(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
