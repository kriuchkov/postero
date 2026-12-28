package message

import (
	"context"
	"slices"
	"strings"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

// Unsubscribe leaves the mailing list a message came from, the safest way
// the list offers (models.Unsubscribe.Method): a one-click POST, else the
// list's unsubscribe address. It never visits a web page itself: for a list
// that offers only one, the URL comes back for the user to open knowingly.
func (s *Service) Unsubscribe(ctx context.Context, id, from string) (models.UnsubscribeResult, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return models.UnsubscribeResult{}, err
	}
	if msg == nil {
		return models.UnsubscribeResult{}, coreerrors.MessageNotFound(id)
	}
	return s.leaveList(ctx, msg, from, msg.Meta.Unsubscribe.Method())
}

// UnsubscribeVia leaves the list by the given method, which the list must
// offer. It is how the user picks another way after one failed (RFC 2369:
// another URL is used only if the first one failed).
func (s *Service) UnsubscribeVia(ctx context.Context, id, from string, method models.UnsubscribeMethod) (models.UnsubscribeResult, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return models.UnsubscribeResult{}, err
	}
	if msg == nil {
		return models.UnsubscribeResult{}, coreerrors.MessageNotFound(id)
	}
	if !slices.Contains(msg.Meta.Unsubscribe.Methods(), method) {
		return models.UnsubscribeResult{Method: method}, errors.New("the list does not offer that way to unsubscribe")
	}
	return s.leaveList(ctx, msg, from, method)
}

func (s *Service) leaveList(
	ctx context.Context,
	msg *models.Message,
	from string,
	method models.UnsubscribeMethod,
) (models.UnsubscribeResult, error) {
	target := msg.Meta.Unsubscribe
	result := models.UnsubscribeResult{Method: method}

	switch result.Method {
	case models.UnsubscribeNone:
		return result, errors.New("this message offers no way to unsubscribe")
	case models.UnsubscribeWeb:
		result.Target = target.HTTPS
		return result, nil
	case models.UnsubscribeOneClick:
		if s.unsubscribe == nil {
			return result, errors.New("one-click unsubscribe is not available")
		}
		result.Target = target.HTTPS
		if err := s.unsubscribe.OneClick(ctx, target.HTTPS); err != nil {
			return result, err
		}
	case models.UnsubscribeMail:
		mailto, ok := target.MailtoTarget()
		if !ok {
			return result, errors.Errorf("the list's unsubscribe address %q is not usable", target.Mailto)
		}
		result.Target = mailto.Address
		if err := s.sendUnsubscribeMail(ctx, msg, from, mailto); err != nil {
			return result, err
		}
	}

	msg.Labels = addUniqueLabels(msg.Labels, models.UnsubscribedLabel)
	if err := s.repository.Save(ctx, msg); err != nil {
		return result, err
	}
	return result, nil
}

func (s *Service) sendUnsubscribeMail(ctx context.Context, original *models.Message, from string, mailto models.MailtoTarget) error {
	body := strings.TrimSpace(mailto.Body)
	if body == "" {
		body = "unsubscribe"
	}
	draft, err := s.ComposeMessage(ctx, &models.CreateMessageRequest{
		AccountID: original.AccountID,
		From:      from,
		To:        []string{mailto.Address},
		Subject:   mailto.Subject,
		Body:      body,
	})
	if err != nil {
		return err
	}
	return s.SendMessage(ctx, draft.ID)
}
