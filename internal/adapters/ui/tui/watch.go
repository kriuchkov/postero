package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// watchRetryDelay is how long the TUI waits before watching again after the
// watcher failed (offline, server hiccup).
const watchRetryDelay = time.Minute

type mailArrivedMsg struct{ err error }

type watchRetryMsg struct{}

// watchMailCmd waits, over IMAP IDLE, until new mail arrives. Only one watch
// runs at a time: each result starts the next.
func (m Model) watchMailCmd() tea.Cmd {
	if m.watcher == nil {
		return nil
	}
	watcher := m.watcher
	return func() tea.Msg {
		return mailArrivedMsg{err: watcher.WaitForMail(context.Background())}
	}
}

// handleMailArrived syncs when the server announced new mail, then watches
// again; a failed watch is retried after a pause.
func (m Model) handleMailArrived(msg mailArrivedMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		return m, tea.Tick(watchRetryDelay, func(time.Time) tea.Msg { return watchRetryMsg{} })
	}
	cmds := []tea.Cmd{m.watchMailCmd()}
	if m.canSyncAccounts() {
		cmds = append(cmds, m.syncAccountsCmd(false))
	}
	return m, tea.Batch(cmds...)
}
