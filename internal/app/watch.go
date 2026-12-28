package app

import (
	"context"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/adapters/mail/imap"
	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const watchedMailbox = "INBOX"

// mailWatcher idles on every account's INBOX at once and reports the first
// one that receives mail.
type mailWatcher struct {
	cfg *config.Config
}

// NewMailWatcher returns a watcher over the configured accounts, or nil when
// there is nothing to watch.
func NewMailWatcher(cfg *config.Config) ports.MailWatcher {
	if cfg == nil || len(cfg.Accounts) == 0 {
		return nil
	}
	return &mailWatcher{cfg: cfg}
}

func (w *mailWatcher) WaitForMail(ctx context.Context) error {
	targets, err := syncTargetsFromConfig(w.cfg, "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make(chan error, len(targets))
	for _, target := range targets {
		go func() {
			repo, isIMAP := imap.NewRepository().(*imap.Repository)
			if !isIMAP {
				results <- errors.New("the imap adapter cannot watch")
				return
			}
			if err := repo.Connect(
				ctx,
				target.Host,
				target.Port,
				target.Username,
				target.Password,
				target.AuthType,
				target.TLS,
			); err != nil {
				results <- errors.Wrapf(err, "watch %s", target.AccountName)
				return
			}
			defer repo.Disconnect(context.WithoutCancel(ctx)) //nolint:errcheck // best-effort cleanup.
			results <- repo.WaitForMail(ctx, watchedMailbox)
		}()
	}

	// The first account with new mail wins; watching fails only when every
	// account failed.
	var lastErr error
	for range targets {
		err := <-results
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
	}
	return lastErr
}
