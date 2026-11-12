package message

import (
	"context"
	"time"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

// Snooze takes a message out of the inbox until the given time.
func (s *Service) Snooze(ctx context.Context, id string, until time.Time) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.Labels = addUniqueLabels(filterLabels(msg.Labels, string(models.MailboxInbox)), models.SnoozedLabel)
	msg.Meta.SnoozedUntil = until
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// WakeSnoozed returns every snoozed message whose time has come to the inbox,
// unread, so it surfaces like new mail.
func (s *Service) WakeSnoozed(ctx context.Context, now time.Time) (int, error) {
	notDeleted := false
	snoozed, err := s.repository.Search(ctx, models.SearchCriteria{
		Labels:    []string{models.SnoozedLabel},
		IsDeleted: &notDeleted,
	})
	if err != nil {
		return 0, err
	}
	woken := 0
	for _, summary := range snoozed {
		if summary.Meta.SnoozedUntil.After(now) {
			continue
		}
		msg, err := s.repository.GetByID(ctx, summary.ID)
		if err != nil || msg == nil {
			continue
		}
		msg.Labels = addUniqueLabels(filterLabels(msg.Labels, models.SnoozedLabel), string(models.MailboxInbox))
		msg.Meta.SnoozedUntil = time.Time{}
		msg.IsRead = false
		msg.Flags.Seen = false
		if err := s.repository.Save(ctx, msg); err != nil {
			return woken, err
		}
		woken++
	}
	return woken, nil
}
