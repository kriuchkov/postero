package imap

import (
	"context"
	"time"

	imapclient "github.com/emersion/go-imap/client"
	"github.com/go-faster/errors"
)

const (
	// idleRestart restarts IDLE before servers drop an idle connection
	// (RFC 2177 asks clients to re-issue it at least every 29 minutes).
	idleRestart = 25 * time.Minute
	// idlePoll is how often a server without IDLE is polled instead.
	idlePoll = time.Minute
)

// WaitForMail holds the connection in IMAP IDLE on a mailbox and returns once
// the server announces more messages than it had — new mail — or ctx ends.
// It needs a connection of its own: an idling connection runs no commands.
func (r *Repository) WaitForMail(ctx context.Context, mailbox string) error {
	if !r.connected || r.client == nil {
		return ErrNotConnected
	}
	status, err := r.client.Select(mailbox, true)
	if err != nil {
		return errors.Wrapf(err, "select mailbox %s", mailbox)
	}
	known := status.Messages

	updates := make(chan imapclient.Update, 32)
	r.client.Updates = updates
	defer func() { r.client.Updates = nil }()

	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.client.Idle(stop, &imapclient.IdleOptions{LogoutTimeout: idleRestart, PollInterval: idlePoll})
	}()
	finish := func(result error) error {
		close(stop)
		if err := <-done; err != nil && result == nil {
			return errors.Wrap(err, "leave idle")
		}
		return result
	}

	for {
		select {
		case <-ctx.Done():
			return finish(ctx.Err())
		case err := <-done:
			if err == nil {
				return errors.New("the server ended idle")
			}
			return errors.Wrap(err, "idle")
		case update := <-updates:
			mailboxUpdate, ok := update.(*imapclient.MailboxUpdate)
			if !ok || mailboxUpdate.Mailbox == nil {
				continue // flag changes and expunges are not new mail
			}
			if mailboxUpdate.Mailbox.Messages > known {
				return finish(nil)
			}
			known = mailboxUpdate.Mailbox.Messages
		}
	}
}
