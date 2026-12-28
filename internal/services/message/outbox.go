package message

import (
	"context"
	"time"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

// QueueMessage moves a draft into the outbox, due at sendAt. The Message-ID is
// fixed here so a later retry sends the very same message.
func (s *Service) QueueMessage(ctx context.Context, id string, sendAt time.Time) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	// Refused here, not by the SMTP server minutes later from the outbox.
	if err := checkSendable(msg); err != nil {
		return nil, err
	}
	if msg.Meta.MessageID == "" {
		msg.Meta.MessageID = models.GenerateMessageID(msg.From, msg.ID)
	}
	msg.IsDraft = false
	msg.Flags.Draft = false
	msg.Labels = addUniqueLabels(filterLabels(msg.Labels, "draft"), models.OutboxLabel)
	msg.Meta.SendAt = sendAt
	msg.Meta.SendAttempts = 0
	msg.Meta.SendError = ""
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// CancelQueued takes a message out of the outbox and makes it a draft again —
// the undo of a send, or the cancel of a scheduled one.
func (s *Service) CancelQueued(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	if !models.HasLabel(msg.Labels, models.OutboxLabel) {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.IsDraft = true
	msg.Flags.Draft = true
	msg.Labels = addUniqueLabels(filterLabels(msg.Labels, models.OutboxLabel), "draft")
	msg.Meta.SendAt = time.Time{}
	msg.Meta.SendAttempts = 0
	msg.Meta.SendError = ""
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// FlushOutbox sends every queued message that is due. A failure keeps the
// message in the outbox with the error and a later due time, so a laptop that
// was offline sends its mail once it is back.
func (s *Service) FlushOutbox(ctx context.Context, now time.Time) (models.OutboxReport, error) {
	var report models.OutboxReport
	notDeleted := false
	queued, err := s.repository.Search(ctx, models.SearchCriteria{
		Labels:    []string{models.OutboxLabel},
		IsDeleted: &notDeleted,
	})
	if err != nil {
		return report, err
	}
	for _, summary := range queued {
		if summary.Meta.SendAt.After(now) {
			continue
		}
		msg, claimed, err := s.claimForSending(ctx, summary.ID, now)
		if err != nil {
			return report, err
		}
		if !claimed {
			continue
		}
		if err := s.SendMessage(ctx, msg.ID); err != nil {
			report.Failed++
			report.LastError = err.Error()
			if saveErr := s.recordSendFailure(ctx, msg.ID, err, now); saveErr != nil {
				return report, saveErr
			}
			continue
		}
		report.Sent++
	}
	return report, nil
}

// sendLease is how long a claimed message is left alone by other passes.
// The TUI and the menu bar icon both flush the outbox; the one that claims a
// message first pushes its due time out, so the other skips it instead of
// sending it a second time.
const sendLease = 5 * time.Minute

// claimForSending re-reads a queued message and, if it is still queued and
// due, moves its due time past the lease before it is sent.
func (s *Service) claimForSending(ctx context.Context, id string, now time.Time) (*models.Message, bool, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil || msg == nil {
		return nil, false, nil //nolint:nilerr // gone since the search: nothing to send.
	}
	if !models.HasLabel(msg.Labels, models.OutboxLabel) || msg.Meta.SendAt.After(now) {
		return nil, false, nil
	}
	msg.Meta.SendAt = now.Add(sendLease)
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, false, err
	}
	return msg, true, nil
}

func (s *Service) recordSendFailure(ctx context.Context, id string, sendErr error, now time.Time) error {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil || msg == nil {
		return err
	}
	msg.Meta.SendAttempts++
	msg.Meta.SendError = sendErr.Error()
	msg.Meta.SendAt = models.NextSendAttempt(now, msg.Meta.SendAttempts)
	return s.repository.Save(ctx, msg)
}
