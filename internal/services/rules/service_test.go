package rules

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// memStore is an in-memory store answering searches the way the real ones do
// (models.MatchesCriteria, newest first, Limit/Offset), so the service is
// tested without any storage adapter.
type memStore struct {
	messages map[string]*models.Message
}

func store(t *testing.T, messages ...*models.Message) *memStore {
	t.Helper()
	s := &memStore{messages: map[string]*models.Message{}}
	for _, msg := range messages {
		require.NoError(t, s.Save(context.Background(), msg))
	}
	return s
}

func clone(msg *models.Message) *models.Message {
	copied := *msg
	copied.Labels = append([]string(nil), msg.Labels...)
	return &copied
}

func (s *memStore) GetByID(_ context.Context, id string) (*models.Message, error) {
	msg, ok := s.messages[id]
	if !ok {
		return nil, coreerrors.MessageNotFound(id)
	}
	return clone(msg), nil
}

func (s *memStore) List(ctx context.Context, limit, offset int) ([]*models.Message, error) {
	return s.Search(ctx, models.SearchCriteria{Limit: limit, Offset: offset})
}

func (s *memStore) Search(_ context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	var found []*models.Message
	for _, msg := range s.messages {
		if models.MatchesCriteria(msg, criteria) {
			found = append(found, clone(msg))
		}
	}
	slices.SortFunc(found, func(a, b *models.Message) int { return strings.Compare(a.ID, b.ID) })
	if criteria.Offset >= len(found) {
		return nil, nil
	}
	found = found[criteria.Offset:]
	if criteria.Limit > 0 && len(found) > criteria.Limit {
		found = found[:criteria.Limit]
	}
	return found, nil
}

func (s *memStore) Count(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	criteria.Limit, criteria.Offset = 0, 0
	found, err := s.Search(ctx, criteria)
	return len(found), err
}

func (s *memStore) Save(_ context.Context, msg *models.Message) error {
	s.messages[msg.ID] = clone(msg)
	return nil
}

func (s *memStore) Delete(_ context.Context, id string) error {
	delete(s.messages, id)
	return nil
}

func (s *memStore) MarkAsRead(context.Context, string) error { return nil }
func (s *memStore) MarkAsSpam(context.Context, string) error { return nil }

var _ ports.MessageRepository = (*memStore)(nil)

func message(id, from string, labels ...string) *models.Message {
	return &models.Message{ID: id, From: from, Subject: "About " + id, Labels: labels, Date: time.Now()}
}

func shopRule() models.MailRule {
	return models.MailRule{Name: "shop", From: "@shop.example", Archive: true, MarkRead: true}
}

func TestApplyRulesDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	repo := store(t,
		message("a", "news@shop.example", "inbox"),
		message("b", "friend@example.com", "inbox"),
	)
	report, err := NewService(repo).ApplyRules(context.Background(), []models.MailRule{shopRule()}, models.MailboxInbox.Criteria(""), true)
	require.NoError(t, err)
	assert.Equal(t, 2, report.Considered)
	assert.Equal(t, 1, report.Changed)
	assert.Equal(t, map[string]int{"shop": 1}, report.ByRule)
	assert.Equal(t, []string{"About a"}, report.Examples["shop"])

	stored, err := repo.GetByID(context.Background(), "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"inbox"}, stored.Labels, "a dry run saves nothing")
}

func TestApplyRulesSavesAndSkipsTrashAndFiledMail(t *testing.T) {
	t.Parallel()
	trashed := message("t", "news@shop.example", "inbox")
	trashed.IsDeleted = true
	filed := message("f", "news@shop.example", "archive")
	filed.IsRead = true
	repo := store(t, message("a", "news@shop.example", "inbox"), trashed, filed)

	report, err := NewService(repo).ApplyRules(context.Background(), []models.MailRule{shopRule()}, models.MailboxAll.Criteria(""), false)
	require.NoError(t, err)
	assert.Equal(t, 2, report.Considered, "trashed mail is out of scope")
	assert.Equal(t, 1, report.Changed, "mail the rule already describes is not counted as changed")

	stored, err := repo.GetByID(context.Background(), "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"archive"}, stored.Labels)
	assert.True(t, stored.IsRead)
	untouched, err := repo.GetByID(context.Background(), "t")
	require.NoError(t, err)
	assert.Equal(t, []string{"inbox"}, untouched.Labels)
}

func TestApplyRulesCoversEveryPageWhileMovingMailOut(t *testing.T) {
	t.Parallel()
	var messages []*models.Message
	for i := range pageSize*2 + 7 {
		messages = append(messages, message(fmt.Sprintf("m%04d", i), "news@shop.example", "inbox"))
	}
	repo := store(t, messages...)

	report, err := NewService(repo).ApplyRules(context.Background(), []models.MailRule{shopRule()}, models.MailboxInbox.Criteria(""), false)
	require.NoError(t, err)
	assert.Equal(t, len(messages), report.Changed, "archiving mail out of the inbox must not skip pages")
	left, err := repo.Count(context.Background(), models.MailboxInbox.Criteria(""))
	require.NoError(t, err)
	assert.Zero(t, left)
}

func TestApplyRulesWithoutRulesDoesNothing(t *testing.T) {
	t.Parallel()
	report, err := NewService(
		store(t, message("a", "x@y.example", "inbox")),
	).ApplyRules(context.Background(), nil, models.MailboxInbox.Criteria(""), false)
	require.NoError(t, err)
	assert.Zero(t, report.Considered)
}
