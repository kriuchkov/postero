package message

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/internal/core/ports/mocks"
)

type smtpStub struct {
	sent []*models.Message
}

func (s *smtpStub) Connect(_ context.Context, _ string, _ int, _ string, _ string, _ string, _ bool) error {
	return nil
}

func (s *smtpStub) Disconnect(_ context.Context) error {
	return nil
}

func (s *smtpStub) Send(_ context.Context, message *models.Message) error {
	s.sent = append(s.sent, message)
	return nil
}

func (s *smtpStub) IsConnected() bool {
	return true
}

func TestComposeMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)

	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil &&
			message.Subject == "Hello" &&
			message.From == "sender@example.com" &&
			message.IsDraft &&
			len(message.Attachments) == 1 &&
			message.Attachments[0].Filename == "note.txt"
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.ComposeMessage(context.Background(), &models.CreateMessageRequest{
		AccountID:   "personal",
		From:        "sender@example.com",
		To:          []string{"recipient@example.com"},
		Subject:     "Hello",
		Body:        "Body",
		Attachments: []*models.Attachment{{Filename: "note.txt", Size: 4, MimeType: "text/plain", Data: []byte("test")}},
	})

	require.NoError(t, err)
	assert.NotNil(t, msg)
	assert.Equal(t, "Hello", msg.Subject)
	assert.Equal(t, "sender@example.com", msg.From)
	assert.True(t, msg.IsDraft)
	require.Len(t, msg.Attachments, 1)
	assert.Equal(t, "note.txt", msg.Attachments[0].Filename)
}

func TestGetMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)

	expectedMessage := &models.Message{
		ID:      "1",
		Subject: "Test",
		From:    "test@example.com",
		To:      []string{"recipient@example.com"},
	}

	repo.On("GetByID", context.Background(), "1").Return(expectedMessage, nil)

	svc := NewService(repo)
	msg, err := svc.GetMessage(context.Background(), "1")

	require.NoError(t, err)
	assert.Equal(t, "Test", msg.Subject)
}

func TestGetMessagePreservesCoreFields(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)

	expectedMessage := &models.Message{
		ID:        "message-1",
		AccountID: "personal",
		Subject:   "Test",
		From:      "test@example.com",
		To:        []string{"recipient@example.com"},
		Labels:    []string{"inbox"},
		IsDeleted: true,
	}

	repo.On("GetByID", context.Background(), "message-1").Return(expectedMessage, nil)

	svc := NewService(repo)
	msg, err := svc.GetMessage(context.Background(), "message-1")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.Equal(t, "message-1", msg.ID)
	assert.Equal(t, "personal", msg.AccountID)
	assert.Equal(t, "test@example.com", msg.From)
	assert.Equal(t, []string{"recipient@example.com"}, msg.To)
	assert.Equal(t, []string{"inbox"}, msg.Labels)
	assert.True(t, msg.IsDeleted)
}

func TestSendMessageUsesSMTPTransport(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	messageModel := &models.Message{
		ID:        "draft-1",
		AccountID: "personal",
		From:      "sender@example.com",
		To:        []string{"recipient@example.com"},
		Subject:   "Hello",
		Body:      "Body",
		IsDraft:   true,
		Labels:    []string{"draft"},
	}
	repo.On("GetByID", context.Background(), "draft-1").Return(messageModel, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil && message.ID == "draft-1" && !message.IsDraft && containsLabel(message.Labels, "sent")
	})).Return(nil)

	smtpRepo := &smtpStub{}
	svc := NewServiceWithSMTP(repo, func(accountID string) (ports.SMTPRepository, error) {
		assert.Equal(t, "personal", accountID)
		return smtpRepo, nil
	})

	err := svc.SendMessage(context.Background(), "draft-1")

	require.NoError(t, err)
	assert.Len(t, smtpRepo.sent, 1)
	assert.Equal(t, "draft-1", smtpRepo.sent[0].ID)
}

func TestSendMessageReturnsMessageNotFoundDomainError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	err := svc.SendMessage(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
	assert.EqualError(t, err, "message missing not found: message not found")
}

func TestArchiveMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	messageModel := &models.Message{
		ID:      "msg-1",
		Labels:  []string{"inbox", "important"},
		IsRead:  false,
		Flags:   models.MessageFlags{},
		Subject: "Hello",
	}
	repo.On("GetByID", context.Background(), "msg-1").Return(messageModel, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil && containsLabel(message.Labels, "archive") && !containsLabel(message.Labels, "inbox") && message.IsRead &&
			message.Flags.Seen
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.ArchiveMessage(context.Background(), "msg-1")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.Contains(t, msg.Labels, "archive")
	assert.NotContains(t, msg.Labels, "inbox")
}

func TestMarkAsRead(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	messageModel := &models.Message{
		ID:      "msg-1",
		IsRead:  false,
		Flags:   models.MessageFlags{},
		Subject: "Hello",
	}
	repo.On("GetByID", context.Background(), "msg-1").Return(messageModel, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil && message.IsRead && message.Flags.Seen
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.MarkAsRead(context.Background(), "msg-1")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.True(t, msg.IsRead)
}

func TestMarkAsUnread(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "msg-1").Return(&models.Message{
		ID: "msg-1", IsRead: true, Flags: models.MessageFlags{Seen: true},
	}, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil && !message.IsRead && !message.Flags.Seen
	})).Return(nil)

	msg, err := NewService(repo).MarkAsUnread(context.Background(), "msg-1")

	require.NoError(t, err)
	assert.False(t, msg.IsRead)
}

func TestMarkAsUnreadSkipsSaveForUnreadMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "msg-2").Return(&models.Message{ID: "msg-2"}, nil)

	msg, err := NewService(repo).MarkAsUnread(context.Background(), "msg-2")

	require.NoError(t, err)
	assert.False(t, msg.IsRead)
	repo.AssertNotCalled(t, "Save", mock.Anything, mock.Anything)
}

func TestToggleStarKeepsTheFlagInStep(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "msg-3").Return(&models.Message{ID: "msg-3"}, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message.IsStarred && message.Flags.Flagged
	})).Return(nil)

	msg, err := NewService(repo).ToggleStar(context.Background(), "msg-3")

	require.NoError(t, err)
	assert.True(t, msg.IsStarred)
}

func TestTogglePin(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	stored := &models.Message{ID: "msg-1", Subject: "Contract"}
	repo.On("GetByID", context.Background(), "msg-1").Return(stored, nil)
	repo.On("Save", context.Background(), mock.Anything).Return(nil)

	svc := NewService(repo)
	pinned, err := svc.TogglePin(context.Background(), "msg-1")
	require.NoError(t, err)
	assert.True(t, pinned.IsPinned)
	assert.True(t, stored.IsPinned, "the pin is saved")

	unpinned, err := svc.TogglePin(context.Background(), "msg-1")
	require.NoError(t, err)
	assert.False(t, unpinned.IsPinned, "a second toggle unpins")
	assert.False(t, stored.Flags.Flagged, "a pin is not the IMAP flag")
}

func TestTogglePinReportsAMissingMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "gone").Return(nil, nil)

	_, err := NewService(repo).TogglePin(context.Background(), "gone")
	require.Error(t, err)
}

func TestMarkAsSpam(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	messageModel := &models.Message{
		ID:      "msg-1",
		Labels:  []string{"inbox", "important"},
		Subject: "Hello",
	}
	repo.On("GetByID", context.Background(), "msg-1").Return(messageModel, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil && message.IsSpam && message.Flags.Junk && containsLabel(message.Labels, "spam") &&
			!containsLabel(message.Labels, "inbox")
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.MarkAsSpam(context.Background(), "msg-1")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.True(t, msg.IsSpam)
	assert.Contains(t, msg.Labels, "spam")
	assert.NotContains(t, msg.Labels, "inbox")
}

func TestRestoreMessagePersistsSnapshotState(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Save", context.Background(), mock.MatchedBy(func(message *models.Message) bool {
		return message != nil &&
			message.ID == "msg-1" &&
			!message.IsDeleted &&
			!message.IsSpam &&
			containsLabel(message.Labels, "inbox") &&
			!containsLabel(message.Labels, "archive")
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.RestoreMessage(context.Background(), &models.Message{
		ID:        "msg-1",
		AccountID: "personal",
		Subject:   "Hello",
		From:      "sender@example.com",
		To:        []string{"me@example.com"},
		Body:      "Body",
		Labels:    []string{"inbox"},
		IsRead:    true,
		IsSpam:    false,
		IsDeleted: false,
	})

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.False(t, msg.IsDeleted)
	assert.False(t, msg.IsSpam)
	assert.Contains(t, msg.Labels, "inbox")
}

func containsLabel(labels []string, expected string) bool {
	return slices.Contains(labels, expected)
}

func TestGetMessageReturnsErrorFromRepository(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "bad").Return((*models.Message)(nil), errors.New("db error"))

	svc := NewService(repo)
	_, err := svc.GetMessage(context.Background(), "bad")

	require.Error(t, err)
	assert.EqualError(t, err, "db error")
}

func TestListMessagesReturnsClonedMessages(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("List", context.Background(), 10, 5).Return([]*models.Message{
		{ID: "m1", Subject: "First", Labels: []string{"inbox"}},
		{ID: "m2", Subject: "Second", Labels: []string{"sent"}},
	}, nil)

	svc := NewService(repo)
	msgs, err := svc.ListMessages(context.Background(), 10, 5)

	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Equal(t, "m1", msgs[0].ID)
	assert.Equal(t, "m2", msgs[1].ID)
}

func TestListMessagesReturnsErrorFromRepository(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("List", context.Background(), 10, 0).Return(([]*models.Message)(nil), errors.New("list error"))

	svc := NewService(repo)
	_, err := svc.ListMessages(context.Background(), 10, 0)

	require.Error(t, err)
	assert.EqualError(t, err, "list error")
}

func TestSearchMessagesReturnsErrorFromRepository(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Search", context.Background(), mock.AnythingOfType("models.SearchCriteria")).
		Return(([]*models.Message)(nil), errors.New("search error"))

	svc := NewService(repo)
	_, err := svc.SearchMessages(context.Background(), models.SearchCriteria{Query: "hello"})

	require.Error(t, err)
	assert.EqualError(t, err, "search error")
}

func TestComposeMessageReturnsErrorWhenSaveFails(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Save", context.Background(), mock.Anything).Return(errors.New("save failed"))

	svc := NewService(repo)
	_, err := svc.ComposeMessage(context.Background(), &models.CreateMessageRequest{
		AccountID: "personal",
		From:      "me@example.com",
		To:        []string{"you@example.com"},
		Subject:   "Hello",
		Body:      "Body",
	})

	require.Error(t, err)
	assert.EqualError(t, err, "save failed")
}

func TestSendMessageWithoutSMTPFactoryOnlySaves(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	messageModel := &models.Message{
		ID:        "draft-2",
		AccountID: "personal",
		From:      "sender@example.com",
		To:        []string{"recipient@example.com"},
		Subject:   "Hello",
		Body:      "Body",
		IsDraft:   true,
		Labels:    []string{"draft"},
	}
	repo.On("GetByID", context.Background(), "draft-2").Return(messageModel, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "draft-2" && !m.IsDraft && containsLabel(m.Labels, "sent")
	})).Return(nil)

	svc := NewService(repo)
	err := svc.SendMessage(context.Background(), "draft-2")

	require.NoError(t, err)
}

func TestSendMessageReturnsErrorWhenSMTPFactoryFails(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "draft-3").Return(&models.Message{
		ID: "draft-3", AccountID: "personal", To: []string{"bob@example.com"}, IsDraft: true, Labels: []string{"draft"},
	}, nil)

	svc := NewServiceWithSMTP(repo, func(_ string) (ports.SMTPRepository, error) {
		return nil, errors.New("smtp factory error")
	})
	err := svc.SendMessage(context.Background(), "draft-3")

	require.Error(t, err)
	assert.EqualError(t, err, "smtp factory error")
}

func TestDeleteMessageCallsRepository(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Delete", context.Background(), "msg-del").Return(nil)

	svc := NewService(repo)
	err := svc.DeleteMessage(context.Background(), "msg-del")

	require.NoError(t, err)
}

func TestDeleteMessageReturnsErrorFromRepository(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Delete", context.Background(), "msg-bad").Return(errors.New("delete failed"))

	svc := NewService(repo)
	err := svc.DeleteMessage(context.Background(), "msg-bad")

	require.Error(t, err)
	assert.EqualError(t, err, "delete failed")
}

func TestReplyToMessageBuildsReplyDraft(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	original := &models.Message{
		ID:       "orig-1",
		Subject:  "Hello",
		From:     "sender@example.com",
		To:       []string{"me@example.com"},
		Body:     "Original body",
		ThreadID: "thread-1",
	}
	repo.On("GetByID", context.Background(), "orig-1").Return(original, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.IsDraft && strings.Contains(m.Subject, "Re:")
	})).Return(nil)

	svc := NewService(repo)
	reply, err := svc.ReplyToMessage(context.Background(), "orig-1", "My reply")

	require.NoError(t, err)
	require.NotNil(t, reply)
	assert.Contains(t, reply.Subject, "Re:")
	assert.True(t, reply.IsDraft)
	assert.Equal(t, "thread-1", reply.ThreadID)
}

func TestReplyToMessageReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ReplyToMessage(context.Background(), "missing", "reply")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestReplyToMessageReturnsRepositoryError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "err-id").Return((*models.Message)(nil), errors.New("repo error"))

	svc := NewService(repo)
	_, err := svc.ReplyToMessage(context.Background(), "err-id", "reply")

	require.Error(t, err)
	assert.EqualError(t, err, "repo error")
}

func TestForwardMessageBuildsForwardDraft(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	original := &models.Message{
		ID:      "orig-2",
		Subject: "Meeting",
		From:    "boss@example.com",
		To:      []string{"me@example.com"},
		Body:    "Please attend.",
	}
	repo.On("GetByID", context.Background(), "orig-2").Return(original, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.IsDraft && strings.Contains(m.Subject, "Fwd:")
	})).Return(nil)

	svc := NewService(repo)
	fwd, err := svc.ForwardMessage(context.Background(), "orig-2", []string{"colleague@example.com"})

	require.NoError(t, err)
	require.NotNil(t, fwd)
	assert.Contains(t, fwd.Subject, "Fwd:")
	assert.True(t, fwd.IsDraft)
}

func TestForwardMessageCarriesTheFiles(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "orig-3").Return(&models.Message{
		ID: "orig-3", Subject: "Invoice", From: "billing@example.com", Body: "See the invoice.",
		Attachments: []*models.Attachment{
			{Filename: "invoice.pdf", MimeType: "application/pdf", Data: []byte("pdf")},
			{Filename: "logo.png", MimeType: "image/png", Inline: true, Data: []byte("png")},
		},
	}, nil)
	var saved *models.Message
	repo.On("Save", context.Background(), mock.Anything).Run(func(args mock.Arguments) {
		saved = args.Get(1).(*models.Message)
	}).Return(nil)

	_, err := NewService(repo).ForwardMessage(context.Background(), "orig-3", []string{"accounts@example.com"})

	require.NoError(t, err)
	require.NotNil(t, saved)
	require.Len(t, saved.Attachments, 1, "the file goes along; the inline logo does not")
	assert.Equal(t, "invoice.pdf", saved.Attachments[0].Filename)
}

func TestSearchKeepsTheFileNames(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	criteria := models.SearchCriteria{Limit: 10}
	repo.On("Search", context.Background(), criteria).Return([]*models.Message{{
		ID: "with-file", AttachmentSummary: []models.AttachmentInfo{{Filename: "report.pdf", Size: 36}},
	}}, nil)

	found, err := NewService(repo).SearchMessages(context.Background(), criteria)

	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, []models.AttachmentInfo{{Filename: "report.pdf", Size: 36}}, found[0].AttachmentSummary,
		"the list's files column and a reopened draft name the files from it")
}

func TestUpdateDraftReplacesOrClearsTheFiles(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	draft := &models.Message{ID: "draft-files", IsDraft: true, Attachments: []*models.Attachment{{Filename: "old.txt", Data: []byte("o")}}}
	repo.On("GetByID", context.Background(), "draft-files").Return(draft, nil)
	repo.On("Save", context.Background(), mock.Anything).Return(nil)
	svc := NewService(repo)

	files := []*models.Attachment{{Filename: "new.txt", Data: []byte("n")}}
	updated, err := svc.UpdateDraft(context.Background(), "draft-files", &models.UpdateMessageRequest{Attachments: &files})
	require.NoError(t, err)
	require.Len(t, updated.Attachments, 1)
	assert.Equal(t, "new.txt", updated.Attachments[0].Filename)

	none := []*models.Attachment{}
	_, err = svc.UpdateDraft(context.Background(), "draft-files", &models.UpdateMessageRequest{Attachments: &none})
	require.NoError(t, err)
	assert.NotNil(t, draft.Attachments, "an empty list, not nil, so the store drops the files")
	assert.Empty(t, draft.Attachments)

	draft.Attachments = []*models.Attachment{{Filename: "kept.txt", Data: []byte("k")}}
	subject := "Kept"
	_, err = svc.UpdateDraft(context.Background(), "draft-files", &models.UpdateMessageRequest{Subject: &subject})
	require.NoError(t, err)
	require.Len(t, draft.Attachments, 1, "no Attachments in the request keeps what the draft has")
	assert.Equal(t, "kept.txt", draft.Attachments[0].Filename)
}

func TestForwardMessageReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ForwardMessage(context.Background(), "missing", nil)

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestUpdateDraftAppliesPartialFields(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	existing := &models.Message{
		ID:      "draft-upd",
		Subject: "Old subject",
		Body:    "Old body",
		From:    "me@example.com",
		To:      []string{"old@example.com"},
	}
	newSubject := "New subject"
	newBody := "New body"

	repo.On("GetByID", context.Background(), "draft-upd").Return(existing, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "draft-upd" && m.Subject == "New subject" && m.Body == "New body"
	})).Return(nil)

	svc := NewService(repo)
	updated, err := svc.UpdateDraft(context.Background(), "draft-upd", &models.UpdateMessageRequest{
		Subject: &newSubject,
		Body:    &newBody,
	})

	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.Equal(t, "New subject", updated.Subject)
	assert.Equal(t, "New body", updated.Body)
	assert.Equal(t, "me@example.com", updated.From)
}

func TestUpdateDraftReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.UpdateDraft(context.Background(), "missing", &models.UpdateMessageRequest{})

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestReplyAllToMessageBuildsReplyAllDraft(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	original := &models.Message{
		ID:       "orig-3",
		Subject:  "Team update",
		From:     "boss@example.com",
		To:       []string{"me@example.com", "team@example.com"},
		Cc:       []string{"ceo@example.com"},
		Body:     "Please read.",
		ThreadID: "thread-3",
	}
	repo.On("GetByID", context.Background(), "orig-3").Return(original, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.IsDraft && strings.Contains(m.Subject, "Re:")
	})).Return(nil)

	svc := NewService(repo)
	reply, err := svc.ReplyAllToMessage(context.Background(), "orig-3", "Got it")

	require.NoError(t, err)
	require.NotNil(t, reply)
	assert.Contains(t, reply.Subject, "Re:")
	assert.True(t, reply.IsDraft)
	assert.Equal(t, "thread-3", reply.ThreadID)
}

func TestReplyAllToMessageReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ReplyAllToMessage(context.Background(), "missing", "reply")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestToggleStarTogglesOnAndOff(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	msg := &models.Message{ID: "msg-star", IsStarred: false}
	repo.On("GetByID", context.Background(), "msg-star").Return(msg, nil).Once()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "msg-star" && m.IsStarred
	})).Return(nil).Once()

	svc := NewService(repo)
	starred, err := svc.ToggleStar(context.Background(), "msg-star")

	require.NoError(t, err)
	assert.True(t, starred.IsStarred)

	msg.IsStarred = true
	repo.On("GetByID", context.Background(), "msg-star").Return(msg, nil).Once()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "msg-star" && !m.IsStarred
	})).Return(nil).Once()

	unstarred, err := svc.ToggleStar(context.Background(), "msg-star")
	require.NoError(t, err)
	assert.False(t, unstarred.IsStarred)
}

func TestToggleStarReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ToggleStar(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestMarkAsReadSkipsSaveForAlreadyReadMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "msg-read").Return(&models.Message{
		ID:     "msg-read",
		IsRead: true,
	}, nil)

	svc := NewService(repo)
	msg, err := svc.MarkAsRead(context.Background(), "msg-read")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.True(t, msg.IsRead)
	repo.AssertNotCalled(t, "Save")
}

func TestMarkAsReadReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.MarkAsRead(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestToggleDeleteTogglesOnAndOff(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	msg := &models.Message{ID: "msg-del-toggle", IsDeleted: false}
	repo.On("GetByID", context.Background(), "msg-del-toggle").Return(msg, nil).Once()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "msg-del-toggle" && m.IsDeleted
	})).Return(nil).Once()

	svc := NewService(repo)
	deleted, err := svc.ToggleDelete(context.Background(), "msg-del-toggle")
	require.NoError(t, err)
	assert.True(t, deleted.IsDeleted)

	msg.IsDeleted = true
	repo.On("GetByID", context.Background(), "msg-del-toggle").Return(msg, nil).Once()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "msg-del-toggle" && !m.IsDeleted
	})).Return(nil).Once()

	restored, err := svc.ToggleDelete(context.Background(), "msg-del-toggle")
	require.NoError(t, err)
	assert.False(t, restored.IsDeleted)
}

type imapStub struct {
	moved        []string // "<mailbox>/<uid>" per MoveToTrash call
	moveErr      error
	trashName    string
	disconnected bool
}

func (s *imapStub) Connect(_ context.Context, _ string, _ int, _, _ string, _ string, _ bool) error {
	return nil
}
func (s *imapStub) Disconnect(_ context.Context) error { s.disconnected = true; return nil }
func (s *imapStub) Fetch(_ context.Context, _ string, _ int) ([]*models.Message, error) {
	return nil, nil
}
func (s *imapStub) IsConnected() bool { return true }
func (s *imapStub) MoveToTrash(_ context.Context, mailbox string, uid uint32) (string, error) {
	if s.moveErr != nil {
		return "", s.moveErr
	}
	s.moved = append(s.moved, fmt.Sprintf("%s/%d", mailbox, uid))
	if s.trashName == "" {
		return "Trash", nil
	}
	return s.trashName, nil
}

func imapFactoryFor(stub *imapStub) func(string) (ports.IMAPRepository, error) {
	return func(string) (ports.IMAPRepository, error) { return stub, nil }
}

// TestToggleDeleteNeverTouchesTheServer: the toggle is the instant, local half
// of a delete — the network round-trip lives in PushTrashMove.
func TestToggleDeleteNeverTouchesTheServer(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "m1").
		Return(&models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX"}, nil).Once()
	repo.On("Save", context.Background(), mock.Anything).Return(nil).Once()

	imap := &imapStub{}
	svc := NewServiceWithTransports(repo, nil, imapFactoryFor(imap))

	deleted, err := svc.ToggleDelete(context.Background(), "m1")
	require.NoError(t, err)
	assert.True(t, deleted.IsDeleted)
	assert.True(t, deleted.Meta.TrashPending, "the server move is owed at once, so quitting before it runs leaves it to the sync")
	assert.Empty(t, imap.moved)
}

// TestToggleDeleteOwesNoMoveWithoutAServerCopy: a draft has nothing to move.
func TestToggleDeleteOwesNoMoveWithoutAServerCopy(t *testing.T) {
	repo := newMemRepo(&models.Message{ID: "d1", AccountID: "work", IsDraft: true})
	svc := NewServiceWithTransports(repo, nil, imapFactoryFor(&imapStub{}))

	deleted, err := svc.ToggleDelete(context.Background(), "d1")
	require.NoError(t, err)
	assert.True(t, deleted.IsDeleted)
	assert.False(t, deleted.Meta.TrashPending)
}

// TestPushTrashMoveMovesOnServer: pushing a locally trashed message must move
// it on the IMAP server and record the new server location (trash mailbox, UID
// unknown → 0).
func TestPushTrashMoveMovesOnServer(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	msg := &models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true}
	// Read before the move and again after it.
	repo.On("GetByID", context.Background(), "m1").Return(msg, nil).Twice()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.IsDeleted && m.Mailbox == "Deleted Items" && m.UID == 0 && !m.Meta.TrashPending
	})).Return(nil).Once()

	imap := &imapStub{trashName: "Deleted Items"}
	svc := NewServiceWithTransports(repo, nil, imapFactoryFor(imap))

	pushed, err := svc.PushTrashMove(context.Background(), "m1")
	require.NoError(t, err)
	assert.Equal(t, "Deleted Items", pushed.Mailbox)
	assert.Zero(t, pushed.UID)
	assert.Equal(t, []string{"INBOX/42"}, imap.moved)
	assert.True(t, imap.disconnected, "the per-action IMAP connection must be closed")
}

// TestPushTrashMoveSurfacesServerFailure: a failed server move must surface as
// an error, so the caller can report it honestly; the message keeps its
// server location and is marked for the next sync to move.
func TestPushTrashMoveSurfacesServerFailure(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	msg := &models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true}
	repo.On("GetByID", context.Background(), "m1").Return(msg, nil).Twice()
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.IsDeleted && m.Meta.TrashPending && m.Mailbox == "INBOX" && m.UID == 42
	})).Return(nil).Once()

	imap := &imapStub{moveErr: errors.New("server unavailable")}
	svc := NewServiceWithTransports(repo, nil, imapFactoryFor(imap))

	_, err := svc.PushTrashMove(context.Background(), "m1")
	require.ErrorContains(t, err, "server unavailable")
}

// unreachableFactory fails to connect failures times, then hands out stub.
func unreachableFactory(failures int, stub *imapStub, calls *int) func(string) (ports.IMAPRepository, error) {
	return func(string) (ports.IMAPRepository, error) {
		*calls++
		if *calls <= failures {
			return nil, coreerrors.ConnectionFailed("imap.example:993", syscall.ECONNREFUSED)
		}
		return stub, nil
	}
}

// TestPushTrashMoveRetriesAnUnreachableServer: a refused connection (a server
// shrugging off a burst) is tried again; nothing happened there yet.
func TestPushTrashMoveRetriesAnUnreachableServer(t *testing.T) {
	repo := newMemRepo(&models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true})
	imap, calls := &imapStub{}, 0
	svc := NewServiceWithTransports(repo, nil, unreachableFactory(2, imap, &calls))
	svc.connectRetry = []time.Duration{0, 0}

	_, err := svc.PushTrashMove(context.Background(), "m1")
	require.NoError(t, err)
	assert.Equal(t, 3, calls, "two refusals, then the third attempt connects")
	assert.Equal(t, []string{"INBOX/42"}, imap.moved)
	assert.Equal(t, "Trash", repo.messages["m1"].Mailbox)
	assert.False(t, repo.messages["m1"].Meta.TrashPending)
}

// TestPushTrashMoveLeavesAnUnreachableServerToTheNextSync: once the retries
// run out, the error names the server and the message waits for the sync.
func TestPushTrashMoveLeavesAnUnreachableServerToTheNextSync(t *testing.T) {
	repo := newMemRepo(&models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true})
	imap, calls := &imapStub{}, 0
	svc := NewServiceWithTransports(repo, nil, unreachableFactory(100, imap, &calls))
	svc.connectRetry = []time.Duration{0, 0}

	_, err := svc.PushTrashMove(context.Background(), "m1")
	require.ErrorIs(t, err, coreerrors.ErrConnectionFailed)
	assert.Equal(t, "can't reach imap.example:993: connection refused", err.Error())
	assert.Equal(t, 3, calls, "the first attempt and two retries")
	assert.Empty(t, imap.moved)
	pending := repo.messages["m1"]
	assert.True(t, pending.IsDeleted && pending.Meta.TrashPending)
	assert.Equal(t, "INBOX", pending.Mailbox)
	assert.Equal(t, uint32(42), pending.UID)
}

// TestPushTrashMoveDoesNotRetryOtherFailures: a wrong password is not
// knocked on again.
func TestPushTrashMoveDoesNotRetryOtherFailures(t *testing.T) {
	repo := newMemRepo(&models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true})
	calls := 0
	svc := NewServiceWithTransports(repo, nil, func(string) (ports.IMAPRepository, error) {
		calls++
		return nil, errors.New("login imap: authentication failed")
	})
	svc.connectRetry = []time.Duration{0, 0}

	_, err := svc.PushTrashMove(context.Background(), "m1")
	require.Error(t, err)
	assert.Equal(t, 1, calls)
	assert.True(t, repo.messages["m1"].Meta.TrashPending)
}

// lockedRepo makes memRepo safe for the concurrent pushes below.
type lockedRepo struct {
	*memRepo

	mu sync.Mutex
}

func (r *lockedRepo) GetByID(ctx context.Context, id string) (*models.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memRepo.GetByID(ctx, id)
}

func (r *lockedRepo) Save(ctx context.Context, msg *models.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memRepo.Save(ctx, msg)
}

// sessionIMAP counts open sessions across all its copies.
type sessionIMAP struct {
	imapStub

	open, peak *int32
}

func (s *sessionIMAP) MoveToTrash(context.Context, string, uint32) (string, error) {
	time.Sleep(2 * time.Millisecond)
	return "Trash", nil
}

func (s *sessionIMAP) Disconnect(context.Context) error {
	atomic.AddInt32(s.open, -1)
	return nil
}

// TestPushTrashMoveOpensOneSessionPerAccountAtATime: a burst of deletes (5d,
// or d held down) must not open a connection per message at once.
func TestPushTrashMoveOpensOneSessionPerAccountAtATime(t *testing.T) {
	var messages []*models.Message
	for i := range 5 {
		messages = append(
			messages,
			&models.Message{ID: fmt.Sprintf("m%d", i), AccountID: "work", UID: uint32(40 + i), Mailbox: "INBOX", IsDeleted: true},
		)
	}
	repo := &lockedRepo{memRepo: newMemRepo(messages...)}
	var open, peak int32
	svc := NewServiceWithTransports(repo, nil, func(string) (ports.IMAPRepository, error) {
		now := atomic.AddInt32(&open, 1)
		for {
			seen := atomic.LoadInt32(&peak)
			if now <= seen || atomic.CompareAndSwapInt32(&peak, seen, now) {
				break
			}
		}
		return &sessionIMAP{open: &open, peak: &peak}, nil
	})

	var wg sync.WaitGroup
	for _, msg := range messages {
		wg.Go(func() {
			_, err := svc.PushTrashMove(context.Background(), msg.ID)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), atomic.LoadInt32(&peak), "one session at a time for one account")
	for _, msg := range messages {
		assert.Equal(t, "Trash", repo.messages[msg.ID].Mailbox)
	}
}

// TestPushTrashMoveKeepsAnUndoMadeDuringTheMove: the message is read again
// after the round-trip, so an undo made meanwhile is not overwritten.
func TestPushTrashMoveKeepsAnUndoMadeDuringTheMove(t *testing.T) {
	repo := newMemRepo(&models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true, Labels: []string{"inbox"}})
	svc := NewServiceWithTransports(repo, nil, func(string) (ports.IMAPRepository, error) {
		// The user presses u while the connection opens.
		restored := cloneMessage(repo.messages["m1"])
		restored.IsDeleted = false
		repo.messages["m1"] = restored
		return &imapStub{}, nil
	})

	_, err := svc.PushTrashMove(context.Background(), "m1")
	require.NoError(t, err)
	assert.False(t, repo.messages["m1"].IsDeleted, "the undo stands")
	assert.Equal(t, "Trash", repo.messages["m1"].Mailbox, "and the record says where the server copy went")
}

// TestToggleDeleteRestoreCancelsAPendingMove: restoring a message here drops
// the server move it was still owed.
func TestToggleDeleteRestoreCancelsAPendingMove(t *testing.T) {
	pending := &models.Message{ID: "m1", AccountID: "work", UID: 42, Mailbox: "INBOX", IsDeleted: true}
	pending.Meta.TrashPending = true
	repo := newMemRepo(pending)
	svc := NewService(repo)

	restored, err := svc.ToggleDelete(context.Background(), "m1")
	require.NoError(t, err)
	assert.False(t, restored.IsDeleted)
	assert.False(t, repo.messages["m1"].Meta.TrashPending)
}

// TestPushTrashMoveSkipsWhenNothingToMove: the push no-ops for messages that
// were un-trashed before it ran (the undo race) and for messages without a
// server copy (uid 0: drafts, demo mail, pre-uid rows).
func TestPushTrashMoveSkipsWhenNothingToMove(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "undone").
		Return(&models.Message{ID: "undone", AccountID: "work", UID: 42, Mailbox: "INBOX"}, nil).Once()
	repo.On("GetByID", context.Background(), "local").
		Return(&models.Message{ID: "local", AccountID: "work", IsDeleted: true}, nil).Once()

	imap := &imapStub{}
	svc := NewServiceWithTransports(repo, nil, imapFactoryFor(imap))

	undone, err := svc.PushTrashMove(context.Background(), "undone")
	require.NoError(t, err)
	assert.False(t, undone.IsDeleted)

	local, err := svc.PushTrashMove(context.Background(), "local")
	require.NoError(t, err)
	assert.True(t, local.IsDeleted)

	assert.Empty(t, imap.moved, "no server call without a trashed message and a server copy")
	repo.AssertNotCalled(t, "Save", mock.Anything, mock.Anything)
}

func TestToggleDeleteReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ToggleDelete(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestArchiveMessageReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.ArchiveMessage(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestMarkAsSpamReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.MarkAsSpam(context.Background(), "missing")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestRestoreMessageReturnsErrorForNilSnapshot(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	svc := NewService(repo)

	_, err := svc.RestoreMessage(context.Background(), nil)

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrSnapshotNil)
}

func TestAddLabelAddsNewLabelToMessage(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "msg-lbl").Return(&models.Message{
		ID:     "msg-lbl",
		Labels: []string{"inbox"},
	}, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.ID == "msg-lbl" && containsLabel(m.Labels, "important") && containsLabel(m.Labels, "inbox")
	})).Return(nil)

	svc := NewService(repo)
	msg, err := svc.AddLabel(context.Background(), "msg-lbl", "important")

	require.NoError(t, err)
	require.NotNil(t, msg)
	assert.Contains(t, msg.Labels, "important")
	assert.Contains(t, msg.Labels, "inbox")
}

func TestAddLabelReturnsNotFoundError(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("GetByID", context.Background(), "missing").Return((*models.Message)(nil), nil)

	svc := NewService(repo)
	_, err := svc.AddLabel(context.Background(), "missing", "important")

	require.Error(t, err)
	require.ErrorIs(t, err, coreerrors.ErrMessageNotFound)
}

func TestAddUniqueLabelsDeduplicatesCaseInsensitive(t *testing.T) {
	result := addUniqueLabels([]string{"Inbox", "sent"}, "inbox", "SENT", "archive")

	assert.Equal(t, []string{"Inbox", "sent", "archive"}, result)
}

func TestFilterLabelsRemovesMatchingLabel(t *testing.T) {
	result := filterLabels([]string{"inbox", "important", "INBOX"}, "inbox")

	assert.Equal(t, []string{"important"}, result)
}

func TestComposeMessageKeepsTheConversation(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	repo.On("Save", context.Background(), mock.Anything).Return(nil)
	svc := NewService(repo)

	meta := models.MessageMeta{InReplyTo: "b@x", References: []string{"a@x", "b@x"}}
	draft, err := svc.ComposeMessage(context.Background(), &models.CreateMessageRequest{
		Subject: "Re: Plan", To: []string{"a@example.com"}, ThreadID: "work-<a@x>", Meta: meta,
	})
	require.NoError(t, err)
	assert.Equal(t, "work-<a@x>", draft.ThreadID)
	assert.Equal(t, meta, draft.Meta)
}

func TestReplyToMessageCarriesThreadingHeaders(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	original := &models.Message{
		ID: "work-<b@x>", AccountID: "work", ThreadID: "work-<a@x>", From: "a@example.com", Subject: "Plan",
		Meta: models.MessageMeta{MessageID: "b@x", References: []string{"a@x"}},
	}
	repo.On("GetByID", context.Background(), "work-<b@x>").Return(original, nil)
	repo.On("Save", context.Background(), mock.Anything).Return(nil)

	reply, err := NewService(repo).ReplyToMessage(context.Background(), "work-<b@x>", "ok")
	require.NoError(t, err)
	assert.Equal(t, "b@x", reply.Meta.InReplyTo)
	assert.Equal(t, []string{"a@x", "b@x"}, reply.Meta.References)
}

func TestSendMessageFixesTheMessageIDBeforeSending(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	draft := &models.Message{ID: "draft-9", AccountID: "work", From: "me@example.com", To: []string{"a@example.com"}, IsDraft: true}
	repo.On("GetByID", context.Background(), "draft-9").Return(draft, nil)
	repo.On("Save", context.Background(), mock.MatchedBy(func(m *models.Message) bool {
		return m.Meta.MessageID == "draft-9@example.com"
	})).Return(nil)
	smtpRepo := &smtpStub{}
	svc := NewServiceWithSMTP(repo, func(string) (ports.SMTPRepository, error) { return smtpRepo, nil })

	require.NoError(t, svc.SendMessage(context.Background(), "draft-9"))
	require.Len(t, smtpRepo.sent, 1)
	assert.Equal(t, "draft-9@example.com", smtpRepo.sent[0].Meta.MessageID, "the stored copy and the sent one share the ID")
}

// TestSendingRefusesMoreFilesThanServersTake: such a message (a forward of a
// large one) would come back from the server, or wait in the outbox for good.
func TestSendingRefusesMoreFilesThanServersTake(t *testing.T) {
	half := make([]byte, models.MaxAttachmentBytes/2+1)
	draft := &models.Message{
		ID: "big", To: []string{"anna@example.com"}, IsDraft: true, Labels: []string{"draft"},
		Attachments: []*models.Attachment{{Filename: "a.bin", Data: half}, {Filename: "b.bin", Data: half}},
	}
	repo := newMemRepo(draft)
	smtpCalled := false
	svc := NewServiceWithSMTP(repo, func(string) (ports.SMTPRepository, error) {
		smtpCalled = true
		return nil, errors.New("no SMTP for a message that is too large")
	})

	err := svc.SendMessage(context.Background(), "big")
	require.ErrorIs(t, err, coreerrors.ErrAttachmentsTooLarge)
	assert.Equal(t, "the files come to 25.0 MB, over the limit of 25 MB: more than mail servers take", err.Error())
	_, err = svc.QueueMessage(context.Background(), "big", time.Now())
	require.ErrorIs(t, err, coreerrors.ErrAttachmentsTooLarge)

	assert.False(t, smtpCalled)
	assert.True(t, repo.messages["big"].IsDraft, "it stays a draft, files and all")
	assert.Len(t, repo.messages["big"].Attachments, 2)
}

func TestSendingNeedsARecipient(t *testing.T) {
	repo := mocks.NewMockMessageRepository(t)
	draft := &models.Message{ID: "draft-empty", To: []string{" "}, Subject: "Hello", IsDraft: true, Labels: []string{"draft"}}
	repo.On("GetByID", context.Background(), "draft-empty").Return(draft, nil)
	smtpCalled := false
	svc := NewServiceWithSMTP(repo, func(string) (ports.SMTPRepository, error) {
		smtpCalled = true
		return nil, errors.New("no SMTP for a message without recipients")
	})

	err := svc.SendMessage(context.Background(), "draft-empty")
	require.ErrorIs(t, err, coreerrors.ErrNoRecipients)

	// Nor does it go to the outbox, to fail there on every retry.
	_, err = svc.QueueMessage(context.Background(), "draft-empty", time.Now())
	require.ErrorIs(t, err, coreerrors.ErrNoRecipients)

	assert.False(t, smtpCalled)
	repo.AssertNotCalled(t, "Save", mock.Anything, mock.Anything)
}
