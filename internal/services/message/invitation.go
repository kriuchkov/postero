package message

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/ical"
)

// RespondToInvitation sends the attendee's answer to a meeting invitation to
// its organizer, as an iTIP REPLY the organizer's calendar applies itself.
func (s *Service) RespondToInvitation(ctx context.Context, id, from string, response models.CalendarResponse) error {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if msg == nil {
		return coreerrors.MessageNotFound(id)
	}
	event := msg.Meta.Calendar
	if !event.IsInvitation() {
		return errors.New("this message carries no invitation to answer")
	}
	attendee := from
	if parsed, err := mail.ParseAddress(from); err == nil {
		attendee = parsed.Address
	}
	if !strings.Contains(attendee, "@") {
		return errors.Errorf("cannot answer an invitation from %q: no address", from)
	}

	draft, err := s.ComposeMessage(ctx, &models.CreateMessageRequest{
		AccountID: msg.AccountID,
		From:      from,
		To:        []string{event.Organizer},
		Subject:   responseVerb(response) + ": " + event.Summary,
		Body:      fmt.Sprintf("%s has %s the invitation to %q.", attendee, strings.ToLower(responseVerb(response)), event.Summary),
		Attachments: []*models.Attachment{{
			Filename: "reply.ics",
			MimeType: "text/calendar; method=REPLY; charset=utf-8",
			Data:     ical.Reply(event, attendee, response, time.Now()),
		}},
		ThreadID: msg.ThreadID,
	})
	if err != nil {
		return err
	}
	if err := s.SendMessage(ctx, draft.ID); err != nil {
		return err
	}

	// Remember the answer on the invitation, so the reader shows it.
	msg, err = s.repository.GetByID(ctx, id)
	if err != nil || msg == nil || msg.Meta.Calendar == nil {
		return err
	}
	msg.Meta.Calendar.Response = response
	return s.repository.Save(ctx, msg)
}

func responseVerb(response models.CalendarResponse) string {
	switch response {
	case models.CalendarAccept:
		return "Accepted"
	case models.CalendarDecline:
		return "Declined"
	case models.CalendarTentative:
		return "Tentative"
	default:
		return "Answered"
	}
}
