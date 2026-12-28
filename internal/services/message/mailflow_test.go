package message

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// memRepo is an in-memory store that answers searches through the domain's
// own criteria matching, like the file backend does.
type memRepo struct {
	messages map[string]*models.Message
	saves    int
}

func newMemRepo(messages ...*models.Message) *memRepo {
	repo := &memRepo{messages: map[string]*models.Message{}}
	for _, msg := range messages {
		repo.messages[msg.ID] = cloneMessage(msg)
	}
	return repo
}

func (r *memRepo) GetByID(_ context.Context, id string) (*models.Message, error) {
	msg, ok := r.messages[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return cloneMessage(msg), nil
}

func (r *memRepo) List(context.Context, int, int) ([]*models.Message, error) { return nil, nil }

func (r *memRepo) Search(_ context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	var found []*models.Message
	for _, msg := range r.messages {
		if models.MatchesCriteria(msg, criteria) {
			found = append(found, cloneMessage(msg))
		}
	}
	return found, nil
}

func (r *memRepo) Count(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	found, _ := r.Search(ctx, criteria)
	return len(found), nil
}

func (r *memRepo) Save(_ context.Context, msg *models.Message) error {
	if msg.ID == "" {
		msg.ID = "msg-" + time.Now().Format("150405.000000000")
	}
	r.messages[msg.ID] = cloneMessage(msg)
	r.saves++
	return nil
}

func (r *memRepo) Delete(_ context.Context, id string) error { delete(r.messages, id); return nil }
func (r *memRepo) MarkAsRead(context.Context, string) error  { return nil }
func (r *memRepo) MarkAsSpam(context.Context, string) error  { return nil }

type failingSMTP struct{ smtpStub }

func (s *failingSMTP) Send(context.Context, *models.Message) error {
	return errors.New("connection refused")
}

type oneClickStub struct {
	urls []string
	err  error
}

func (s *oneClickStub) OneClick(_ context.Context, url string) error {
	s.urls = append(s.urls, url)
	return s.err
}

func serviceWith(repo *memRepo, smtp ports.SMTPRepository) *Service {
	return NewServiceWithSMTP(repo, func(string) (ports.SMTPRepository, error) { return smtp, nil })
}

func TestUnsubscribePicksTheSafestMethod(t *testing.T) {
	list := func(id string, u *models.Unsubscribe) *models.Message {
		return &models.Message{
			ID:        id,
			AccountID: "work",
			From:      "News <news@list.example>",
			Labels:    []string{"inbox"},
			Meta:      models.MessageMeta{Unsubscribe: u},
		}
	}
	repo := newMemRepo(
		list("one-click", &models.Unsubscribe{HTTPS: "https://list.example/u", Mailto: "mailto:leave@list.example", OneClick: true}),
		list("mail", &models.Unsubscribe{HTTPS: "https://list.example/u", Mailto: "mailto:leave@list.example?subject=stop%20please"}),
		list("web", &models.Unsubscribe{HTTPS: "https://list.example/page"}),
		list("none", nil),
	)
	smtp := &smtpStub{}
	oneClick := &oneClickStub{}
	svc := serviceWith(repo, smtp).WithUnsubscribeClient(oneClick)
	ctx := context.Background()

	result, err := svc.Unsubscribe(ctx, "one-click", "me@work.example")
	require.NoError(t, err)
	assert.Equal(t, models.UnsubscribeOneClick, result.Method)
	assert.Equal(t, []string{"https://list.example/u"}, oneClick.urls)
	assert.Empty(t, smtp.sent, "one-click needs no mail")
	assert.Contains(t, repo.messages["one-click"].Labels, "unsubscribed")

	result, err = svc.Unsubscribe(ctx, "mail", "me@work.example")
	require.NoError(t, err)
	assert.Equal(t, "leave@list.example", result.Target)
	require.Len(t, smtp.sent, 1)
	assert.Equal(t, []string{"leave@list.example"}, smtp.sent[0].To)
	assert.Equal(t, "stop please", smtp.sent[0].Subject)
	assert.Equal(t, "me@work.example", smtp.sent[0].From)

	result, err = svc.Unsubscribe(ctx, "web", "me@work.example")
	require.NoError(t, err)
	assert.Equal(t, models.UnsubscribeWeb, result.Method)
	assert.Equal(t, "https://list.example/page", result.Target)
	assert.NotContains(t, repo.messages["web"].Labels, "unsubscribed", "nothing was done for a web-only list")
	assert.Len(t, oneClick.urls, 1, "the web page is never requested by Postero")

	_, err = svc.Unsubscribe(ctx, "none", "me@work.example")
	assert.Error(t, err)
}

func TestUnsubscribeViaAnotherWayAfterOneClickFails(t *testing.T) {
	list := func(id string, target *models.Unsubscribe) *models.Message {
		return &models.Message{
			ID:        id,
			AccountID: "work",
			From:      "News <news@list.example>",
			Labels:    []string{"inbox"},
			Meta:      models.MessageMeta{Unsubscribe: target},
		}
	}
	repo := newMemRepo(
		list("both", &models.Unsubscribe{HTTPS: "https://list.example/u", Mailto: "mailto:leave@list.example", OneClick: true}),
		list("web-only", &models.Unsubscribe{HTTPS: "https://list.example/page"}),
	)
	smtp := &smtpStub{}
	oneClick := &oneClickStub{err: errors.New("list.example answered 404 Not Found")}
	svc := serviceWith(repo, smtp).WithUnsubscribeClient(oneClick)
	ctx := context.Background()

	_, err := svc.Unsubscribe(ctx, "both", "me@work.example")
	require.Error(t, err)
	assert.NotContains(t, repo.messages["both"].Labels, "unsubscribed", "a failed request leaves no mark")
	assert.Empty(t, smtp.sent, "nothing else is sent without the user picking it")
	assert.Equal(t, []models.UnsubscribeMethod{models.UnsubscribeOneClick, models.UnsubscribeMail, models.UnsubscribeWeb},
		repo.messages["both"].Meta.Unsubscribe.Methods())

	result, err := svc.UnsubscribeVia(ctx, "both", "me@work.example", models.UnsubscribeMail)
	require.NoError(t, err)
	assert.Equal(t, models.UnsubscribeMail, result.Method)
	assert.Equal(t, "leave@list.example", result.Target)
	require.Len(t, smtp.sent, 1)
	assert.Contains(t, repo.messages["both"].Labels, "unsubscribed")

	_, err = svc.UnsubscribeVia(ctx, "web-only", "me@work.example", models.UnsubscribeMail)
	require.Error(t, err, "a way the list does not offer is refused")
	_, err = svc.UnsubscribeVia(ctx, "web-only", "me@work.example", models.UnsubscribeOneClick)
	require.Error(t, err)
	assert.Len(t, oneClick.urls, 1, "only the first, failed request was posted")
}

func TestOutboxQueueCancelAndFlush(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	repo := newMemRepo(
		&models.Message{ID: "d1", From: "me@work.example", To: []string{"a@x.example"}, IsDraft: true, Labels: []string{"draft"}},
		&models.Message{ID: "d2", From: "me@work.example", To: []string{"b@x.example"}, IsDraft: true, Labels: []string{"draft"}},
	)
	smtp := &smtpStub{}
	svc := serviceWith(repo, smtp)
	ctx := context.Background()

	queued, err := svc.QueueMessage(ctx, "d1", now.Add(10*time.Second))
	require.NoError(t, err)
	assert.False(t, queued.IsDraft)
	assert.Equal(t, []string{"outbox"}, queued.Labels)
	assert.Equal(t, "d1@work.example", queued.Meta.MessageID, "fixed before any attempt, so a retry sends the same message")

	_, err = svc.QueueMessage(ctx, "d2", now.Add(time.Hour))
	require.NoError(t, err)

	report, err := svc.FlushOutbox(ctx, now)
	require.NoError(t, err)
	assert.Equal(t, models.OutboxReport{}, report, "nothing is due yet")

	report, err = svc.FlushOutbox(ctx, now.Add(11*time.Second))
	require.NoError(t, err)
	assert.Equal(t, 1, report.Sent)
	require.Len(t, smtp.sent, 1)
	assert.Equal(t, "d1", smtp.sent[0].ID)
	sent := repo.messages["d1"]
	assert.Equal(t, []string{"sent"}, sent.Labels)
	assert.True(t, sent.Meta.SendAt.IsZero())

	back, err := svc.CancelQueued(ctx, "d2")
	require.NoError(t, err)
	assert.True(t, back.IsDraft)
	assert.Equal(t, []string{"draft"}, back.Labels)
	_, err = svc.CancelQueued(ctx, "d1")
	assert.Error(t, err, "a sent message cannot be unsent")
}

func TestOutboxRetriesFailuresLater(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	repo := newMemRepo(
		&models.Message{ID: "d1", To: []string{"a@x.example"}, Labels: []string{"outbox"}, Meta: models.MessageMeta{SendAt: now}},
	)
	svc := serviceWith(repo, &failingSMTP{})

	report, err := svc.FlushOutbox(context.Background(), now)
	require.NoError(t, err)
	assert.Equal(t, 1, report.Failed)
	assert.Contains(t, report.LastError, "connection refused")
	stuck := repo.messages["d1"]
	assert.Contains(t, stuck.Labels, "outbox", "a failed message stays queued")
	assert.Equal(t, 1, stuck.Meta.SendAttempts)
	assert.Equal(t, now.Add(time.Minute), stuck.Meta.SendAt)

	report, _ = svc.FlushOutbox(context.Background(), now.Add(30*time.Second))
	assert.Zero(t, report.Failed, "not retried before its time")
}

func TestOutboxClaimKeepsTwoProcessesFromSendingTwice(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	repo := newMemRepo(&models.Message{ID: "d1", Labels: []string{"outbox"}, Meta: models.MessageMeta{SendAt: now}})
	svc := NewService(repo)

	_, first, err := svc.claimForSending(context.Background(), "d1", now)
	require.NoError(t, err)
	_, second, err := svc.claimForSending(context.Background(), "d1", now)
	require.NoError(t, err)
	assert.True(t, first)
	assert.False(t, second, "the second pass sees the lease and leaves the message alone")
}

func TestSnoozeAndWake(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	repo := newMemRepo(&models.Message{ID: "m1", IsRead: true, Labels: []string{"inbox", "work"}})
	svc := NewService(repo)
	ctx := context.Background()

	snoozed, err := svc.Snooze(ctx, "m1", now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []string{"work", "snoozed"}, snoozed.Labels)
	assert.False(t, models.MailboxInbox.Contains(snoozed))
	assert.True(t, models.MailboxSnoozed.Contains(snoozed))

	woken, err := svc.WakeSnoozed(ctx, now.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Zero(t, woken)

	woken, err = svc.WakeSnoozed(ctx, now.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, woken)
	back := repo.messages["m1"]
	assert.True(t, models.MailboxInbox.Contains(back))
	assert.False(t, back.IsRead, "it comes back like new mail")
	assert.True(t, back.Meta.SnoozedUntil.IsZero())
}

func TestRespondToInvitationSendsAnITIPReply(t *testing.T) {
	repo := newMemRepo(&models.Message{
		ID: "inv", AccountID: "work", ThreadID: "work-<inv@x>", From: "Ivan <ivan@example.com>",
		Meta: models.MessageMeta{Calendar: &models.CalendarEvent{
			Method: "REQUEST", UID: "evt-1", Summary: "Planning", Organizer: "ivan@example.com",
			Start: time.Date(2026, 9, 25, 7, 0, 0, 0, time.UTC),
		}},
	})
	smtp := &smtpStub{}
	svc := serviceWith(repo, smtp)

	require.NoError(t, svc.RespondToInvitation(context.Background(), "inv", "Me <me@example.com>", models.CalendarAccept))
	require.Len(t, smtp.sent, 1)
	reply := smtp.sent[0]
	assert.Equal(t, []string{"ivan@example.com"}, reply.To)
	assert.Equal(t, "Accepted: Planning", reply.Subject)
	require.Len(t, reply.Attachments, 1)
	assert.Equal(t, "text/calendar; method=REPLY; charset=utf-8", reply.Attachments[0].MimeType)
	ics := string(reply.Attachments[0].Data)
	assert.Contains(t, ics, "ATTENDEE;PARTSTAT=ACCEPTED:mailto:me@example.com")
	assert.Contains(t, ics, "UID:evt-1")
	assert.Equal(t, models.CalendarAccept, repo.messages["inv"].Meta.Calendar.Response)

	repo.messages["plain"] = &models.Message{ID: "plain"}
	assert.Error(t, svc.RespondToInvitation(context.Background(), "plain", "me@example.com", models.CalendarAccept))
}

func TestKnownAddressesRankPeopleYouWriteTo(t *testing.T) {
	repo := newMemRepo(
		&models.Message{ID: "1", From: "Newsletter <news@shop.example>", Labels: []string{"inbox"}},
		&models.Message{ID: "2", From: "Newsletter <news@shop.example>", Labels: []string{"inbox"}},
		&models.Message{ID: "3", From: "me@example.com", To: []string{"Anna Petrova <anna@example.com>"}, Labels: []string{"sent"}},
		&models.Message{ID: "4", From: "ANNA@example.com", Labels: []string{"inbox"}},
	)
	addresses, err := NewService(repo).KnownAddresses(context.Background(), 10)
	require.NoError(t, err)
	require.Len(t, addresses, 2)
	assert.Equal(
		t,
		"Anna Petrova <anna@example.com>",
		addresses[0],
		"a person you wrote to outranks a newsletter, case-insensitively merged",
	)
	assert.Equal(t, "Newsletter <news@shop.example>", addresses[1])
}

type cryptoStub struct {
	ports.MessageCrypto

	ciphertext []byte
	content    models.DecryptedContent
}

func (c *cryptoStub) Decrypt(_ context.Context, _ string, ciphertext []byte) (models.DecryptedContent, error) {
	c.ciphertext = ciphertext
	return c.content, nil
}

func TestDecryptMessageOpensWithoutStoring(t *testing.T) {
	armored := "-----BEGIN PGP MESSAGE-----\nhQEM\n-----END PGP MESSAGE-----"
	repo := newMemRepo(
		&models.Message{
			ID:   "enc",
			Body: "",
			Meta: models.MessageMeta{Crypto: &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}},
			Attachments: []*models.Attachment{
				{Filename: "", Data: []byte("Version: 1")},
				{Filename: "encrypted.asc", Data: []byte(armored + "\n")},
			},
		},
		&models.Message{ID: "plain", Body: "hello"},
	)
	crypto := &cryptoStub{content: models.DecryptedContent{
		Body: "the secret", Signature: &models.SignatureResult{Valid: true, Signer: "Ivan <ivan@example.com>"},
	}}
	svc := NewService(repo).WithCrypto(crypto)

	opened, err := svc.DecryptMessage(context.Background(), "enc")
	require.NoError(t, err)
	assert.Equal(t, armored, string(crypto.ciphertext), "only the armored block is handed to gpg")
	assert.Equal(t, "the secret", opened.Body)
	assert.True(t, opened.Meta.Crypto.Decrypted)
	assert.True(t, opened.Meta.Crypto.SignatureValid)
	assert.NotContains(t, repo.messages["enc"].Body, "secret", "the plaintext is never stored")
	assert.Zero(t, repo.saves)

	_, err = svc.DecryptMessage(context.Background(), "plain")
	assert.Error(t, err)
}
