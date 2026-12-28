//go:build darwin && cgo

package tray

import (
	"context"
	"fmt"
	"time"

	"fyne.io/systray"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/ports"
)

// Run shows the menu bar icon and blocks until the user quits it. Two clocks
// drive it: a cheap local recount so the badge follows what you read in the
// TUI, and the configured sync that actually fetches mail.
func Run(ctx context.Context, deps Dependencies) error {
	lock, ok := acquireSingleInstanceLock()
	if !ok {
		return errors.New("the Postero menu bar icon is already running")
	}
	if lock != nil {
		defer lock.Close()
	}

	c := newController(deps)
	systray.Run(func() { c.onReady(ctx) }, func() {})
	return nil
}

func (c *controller) onReady(ctx context.Context) {
	icon := trayIconPNG()
	// A template icon is masked by its alpha channel, so macOS recolors it for
	// the light/dark menu bar instead of us shipping two images.
	systray.SetTemplateIcon(icon, icon)
	systray.SetTooltip(c.tooltip())

	status := systray.AddMenuItem(c.statusLine(), "")
	status.Disable()
	systray.AddSeparator()
	syncNow := systray.AddMenuItem("Sync now", "Fetch new mail from every account")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "Stop the Postero menu bar icon")

	render := func() {
		systray.SetTitle(c.title())
		systray.SetTooltip(c.tooltip())
		status.SetTitle(c.statusLine())
	}

	// Show what the local store already knows before the first sync lands, so
	// the icon is never blank while the network is slow.
	c.refresh(ctx)
	render()

	go func() {
		syncTicker := time.NewTicker(c.deps.Interval)
		countTicker := time.NewTicker(c.countEvery)
		defer syncTicker.Stop()
		defer countTicker.Stop()

		c.sync(ctx)
		render()

		arrived := make(chan struct{}, 1)
		if c.deps.Watcher != nil {
			go watch(ctx, c.deps.Watcher, arrived)
		}

		for {
			select {
			case <-ctx.Done():
				systray.Quit()
				return
			case <-quit.ClickedCh:
				systray.Quit()
				return
			case <-syncNow.ClickedCh:
				status.SetTitle("Syncing…")
				c.sync(ctx)
				render()
			case <-syncTicker.C:
				c.sync(ctx)
				render()
			case <-arrived:
				c.sync(ctx)
				render()
			case <-countTicker.C:
				c.maintain(ctx)
				c.refresh(ctx)
				render()
			}
		}
	}()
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
