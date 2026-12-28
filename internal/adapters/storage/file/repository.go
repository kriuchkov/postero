package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

type Repository struct {
	basePath string
}

func NewRepository(basePath string) (ports.MessageRepository, error) {
	if err := os.MkdirAll(basePath, 0o700); err != nil {
		return nil, err
	}

	return &Repository{
		basePath: basePath,
	}, nil
}

func (r *Repository) GetByID(ctx context.Context, id string) (*models.Message, error) {
	path := r.messagePath(id)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, coreerrors.MessageNotFound(id)
		}
		return nil, errors.Wrap(err, "read message file")
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	var message models.Message
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, errors.Wrap(err, "decode message file")
	}
	return &message, nil
}

func (r *Repository) List(ctx context.Context, limit, offset int) ([]*models.Message, error) {
	messages, err := r.loadAllMessages(ctx)
	if err != nil {
		return nil, err
	}
	return paginateMessages(messages, limit, offset), nil
}

func (r *Repository) Search(ctx context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	messages, err := r.loadAllMessages(ctx)
	if err != nil {
		return nil, err
	}

	filtered := make([]*models.Message, 0, len(messages))
	for _, message := range messages {
		if models.MatchesCriteria(message, criteria) {
			// The same read-only metadata the sqlite backend gives list rows.
			message.AttachmentSummary = models.SummarizeAttachments(message.Attachments)
			filtered = append(filtered, message)
		}
	}

	if criteria.PinnedFirst {
		models.SortPinnedFirst(filtered)
	}
	return paginateMessages(filtered, criteria.Limit, criteria.Offset), nil
}

// Count reports how many messages match the criteria, ignoring Limit/Offset.
func (r *Repository) Count(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	messages, err := r.loadAllMessages(ctx)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, message := range messages {
		if models.MatchesCriteria(message, criteria) {
			count++
		}
	}
	return count, nil
}

func (r *Repository) Save(ctx context.Context, message *models.Message) error {
	if message == nil {
		return errors.New("message is nil")
	}
	if strings.TrimSpace(message.ID) == "" {
		message.ID = "msg-" + time.Now().Format("20060102150405.000000000")
	}
	if message.Date.IsZero() {
		message.Date = time.Now()
	}
	if strings.TrimSpace(message.ThreadID) == "" {
		message.ThreadID = message.ID
	}
	message.Flags.Seen = message.IsRead
	message.Flags.Junk = message.IsSpam
	message.Flags.Draft = message.IsDraft
	message.Flags.Flagged = message.IsStarred
	message.Flags.Deleted = message.IsDeleted

	data, err := json.MarshalIndent(message, "", "  ")
	if err != nil {
		return errors.Wrap(err, "marshal message")
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	path := r.messagePath(message.ID)
	tempPath := path + ".tmp"
	if err := os.WriteFile(tempPath, data, 0o600); err != nil {
		return errors.Wrap(err, "write temp message file")
	}
	if err := os.Rename(tempPath, path); err != nil {
		return errors.Wrap(err, "replace message file")
	}
	return nil
}

func (r *Repository) Delete(ctx context.Context, id string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	if err := os.Remove(r.messagePath(id)); err != nil {
		if os.IsNotExist(err) {
			return coreerrors.MessageNotFound(id)
		}
		return errors.Wrap(err, "delete message file")
	}
	return nil
}

func (r *Repository) MarkAsRead(ctx context.Context, id string) error {
	message, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	message.IsRead = true
	message.Flags.Seen = true
	return r.Save(ctx, message)
}

func (r *Repository) MarkAsSpam(ctx context.Context, id string) error {
	message, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	message.IsSpam = true
	message.Flags.Junk = true
	return r.Save(ctx, message)
}

func (r *Repository) loadAllMessages(ctx context.Context) ([]*models.Message, error) {
	entries, err := os.ReadDir(r.basePath)
	if err != nil {
		return nil, errors.Wrap(err, "read message directory")
	}

	messages := make([]*models.Message, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		data, readErr := os.ReadFile(filepath.Join(r.basePath, entry.Name()))
		if readErr != nil {
			return nil, errors.Wrap(readErr, "read message entry")
		}
		var message models.Message
		if err := json.Unmarshal(data, &message); err != nil {
			return nil, errors.Wrap(err, "decode message entry")
		}
		messages = append(messages, &message)
	}

	sort.Slice(messages, func(left, right int) bool {
		if messages[left].Date.Equal(messages[right].Date) {
			return messages[left].ID < messages[right].ID
		}
		return messages[left].Date.After(messages[right].Date)
	})

	return messages, nil
}

func (r *Repository) messagePath(id string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(id)))
	return filepath.Join(r.basePath, hex.EncodeToString(sum[:])+".json")
}

func paginateMessages(messages []*models.Message, limit, offset int) []*models.Message {
	if offset >= len(messages) {
		return []*models.Message{}
	}
	if offset < 0 {
		offset = 0
	}
	end := len(messages)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return append([]*models.Message{}, messages[offset:end]...)
}
