package agent

import (
	"context"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/compose"
	pformat "github.com/kriuchkov/postero/pkg/format"
)

// CreateDraft writes a draft labelled ai-draft: a reply when ReplyToID is set
// (threaded, recipients and subject from the original unless given), else a
// new message, which needs recipients.
func (s *Service) CreateDraft(ctx context.Context, draft models.AgentDraft) (models.AgentMessage, error) {
	result, ids, err := s.createDraft(ctx, draft)
	s.record(ctx, "create_draft", newDraftArgs("", draft), ids, err)
	return result, err
}

// UpdateDraft changes a draft the agent wrote. Only the fields given change.
// A human's draft, a queued or sent message, and a draft waiting for a send
// decision cannot be changed.
func (s *Service) UpdateDraft(ctx context.Context, id string, draft models.AgentDraft) (models.AgentMessage, error) {
	result, err := s.updateDraft(ctx, id, draft)
	s.record(ctx, "update_draft", newDraftArgs(id, draft), nonEmpty(result.ID), err)
	return result, err
}

func (s *Service) createDraft(ctx context.Context, draft models.AgentDraft) (models.AgentMessage, []string, error) {
	if err := s.require(models.AgentTierDraft); err != nil {
		return models.AgentMessage{}, nil, err
	}
	fields, err := parseDraftFields(draft)
	if err != nil {
		return models.AgentMessage{}, nil, err
	}

	request := &models.CreateMessageRequest{Labels: []string{models.AgentDraftLabel}}
	var ids []string
	if replyTo := strings.TrimSpace(draft.ReplyToID); replyTo != "" {
		original, err := s.fetchVisible(ctx, replyTo)
		if err != nil {
			return models.AgentMessage{}, nil, err
		}
		ids = append(ids, original.ID)
		reply := compose.BuildReply(s.quoteSource(original), compose.ReplyOptions{ReplyAll: draft.ReplyAll, Body: fields.body})
		request.AccountID = original.AccountID
		request.To, request.Cc = reply.To, reply.Cc
		request.Subject, request.Body = reply.Subject, reply.Body
		request.ThreadID, request.Meta = reply.ThreadID, reply.Meta()
	} else {
		if len(fields.to) == 0 {
			return models.AgentMessage{}, nil, invalid("a new message needs at least one recipient")
		}
		request.AccountID = s.defaultAccount()
		request.Body = fields.body
	}
	// The draft names the address it will leave from, so the From a human
	// approves is the From that is sent, not whatever the transport would fall
	// back to (an SMTP login that is not an address).
	request.From = s.senderAddress(request.AccountID)
	// A list given empty clears it: "reply all, but no Cc" is a real request.
	if fields.to != nil {
		request.To = fields.to
	}
	if fields.cc != nil {
		request.Cc = fields.cc
	}
	if fields.subject != "" {
		request.Subject = fields.subject
	}
	if len(request.To)+len(request.Cc) > models.AgentMaxRecipients {
		return models.AgentMessage{}, ids, invalid("a draft may have at most %d recipients", models.AgentMaxRecipients)
	}

	created, err := s.messages.ComposeMessage(ctx, request)
	if err != nil {
		return models.AgentMessage{}, ids, errors.Wrap(err, "compose draft")
	}
	return s.view(created, true), append(ids, created.ID), nil
}

// quoteSource is the original as the agent saw it — neutralized and redacted —
// for quoting in a reply. The agent picks the recipients of its drafts, so
// quoting the raw original would let it mail out a sign-in code or reset link
// it was never shown.
func (s *Service) quoteSource(original *models.Message) *models.Message {
	source := *original
	source.Subject = s.sanitizeHeader(original.Subject).text
	source.Body = s.sanitizeBody(original).text
	source.HTML = ""
	return &source
}

// defaultAccount is the account a new message is written from: the first
// allowed one, or none (the app's default) when every account is allowed.
func (s *Service) defaultAccount() string {
	if len(s.policy.Accounts) > 0 {
		return s.policy.Accounts[0]
	}
	return ""
}

func (s *Service) updateDraft(ctx context.Context, id string, draft models.AgentDraft) (models.AgentMessage, error) {
	if err := s.require(models.AgentTierDraft); err != nil {
		return models.AgentMessage{}, err
	}
	fields, err := parseDraftFields(draft)
	if err != nil {
		return models.AgentMessage{}, err
	}
	request := &models.UpdateMessageRequest{}
	if fields.body != "" {
		request.Body = &fields.body
	}
	if fields.to != nil {
		request.To = &fields.to
	}
	if fields.cc != nil {
		request.Cc = &fields.cc
	}
	if fields.subject != "" {
		request.Subject = &fields.subject
	}
	if request.Body == nil && request.To == nil && request.Cc == nil && request.Subject == nil {
		return models.AgentMessage{}, invalid("nothing to update")
	}

	unlock, err := s.lockLedger(ctx)
	if err != nil {
		return models.AgentMessage{}, err
	}
	defer unlock()

	current, err := s.fetchAgentDraft(ctx, id)
	if err != nil {
		return models.AgentMessage{}, err
	}
	pending, err := s.pendingSend(ctx, current.ID)
	if err != nil {
		return models.AgentMessage{}, err
	}
	if pending != nil {
		return models.AgentMessage{}, invalid("draft %s is waiting for a send decision (proposal %s)", current.ID, pending.ID)
	}
	if request.To != nil || request.Cc != nil {
		to, cc := current.To, current.Cc
		if request.To != nil {
			to = *request.To
		}
		if request.Cc != nil {
			cc = *request.Cc
		}
		if len(to)+len(cc)+len(current.Bcc) > models.AgentMaxRecipients {
			return models.AgentMessage{}, invalid("a draft may have at most %d recipients", models.AgentMaxRecipients)
		}
	}

	updated, err := s.messages.UpdateDraft(ctx, current.ID, request)
	if err != nil {
		return models.AgentMessage{}, errors.Wrap(err, "update draft")
	}
	return s.view(updated, true), nil
}

// draftFields are the checked, cleaned fields of an AgentDraft. A nil list
// means "not given"; an empty, non-nil one means "clear it".
type draftFields struct {
	to      []string
	cc      []string
	subject string
	body    string
}

func parseDraftFields(draft models.AgentDraft) (draftFields, error) {
	if utf8.RuneCountInString(draft.Body) > models.AgentMaxDraftBodyRunes {
		return draftFields{}, invalid("the body is longer than %d characters", models.AgentMaxDraftBodyRunes)
	}
	if !utf8.ValidString(draft.Body) {
		return draftFields{}, invalid("the body is not valid UTF-8")
	}
	to, err := parseAddresses("to", draft.To)
	if err != nil {
		return draftFields{}, err
	}
	cc, err := parseAddresses("cc", draft.Cc)
	if err != nil {
		return draftFields{}, err
	}
	if len(to)+len(cc) > models.AgentMaxRecipients {
		return draftFields{}, invalid("a draft may have at most %d recipients", models.AgentMaxRecipients)
	}
	subject := cleanText(draft.Subject, models.AgentMaxSubjectRunes)
	return draftFields{to: to, cc: cc, subject: subject, body: cleanBody(draft.Body)}, nil
}

// parseAddresses checks recipient addresses an agent wrote. Each entry may be
// a list ("a@x, B <b@y>"); every address in it must parse. Line breaks are
// refused outright: they are how a header gets injected.
//
// A list that was given stays non-nil even when nothing is left in it, so an
// explicit empty list reaches the draft as "clear it" rather than being
// mistaken for "not given" — which would keep a recipient the agent removed
// and report success.
func parseAddresses(field string, values []string) ([]string, error) {
	if values == nil {
		return nil, nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, invalid("%s address %q contains a line break", field, clip(value))
		}
		list, err := mail.ParseAddressList(value)
		if err != nil {
			return nil, invalid("%s address %q is not valid", field, clip(value))
		}
		for _, address := range list {
			if address.Name == "" {
				out = append(out, address.Address)
				continue
			}
			out = append(out, pformat.AddressForHumans(address))
		}
	}
	return out, nil
}

func newDraftArgs(id string, draft models.AgentDraft) draftArgs {
	return draftArgs{
		ID:        clip(id),
		ReplyToID: clip(draft.ReplyToID),
		ReplyAll:  draft.ReplyAll,
		To:        clipAll(draft.To),
		Cc:        clipAll(draft.Cc),
		Subject:   clip(draft.Subject),
		Body:      clip(draft.Body),
	}
}
