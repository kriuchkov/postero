package message

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/compose"
)

type Service struct {
	repository  ports.MessageRepository
	smtpFactory func(accountID string) (ports.SMTPRepository, error)
	imapFactory func(accountID string) (ports.IMAPRepository, error)
	unsubscribe ports.UnsubscribeClient
	crypto      ports.MessageCrypto

	// trashLocks serialises one account's server trash moves (account ID →
	// *sync.Mutex): a burst of deletes opens one connection after another,
	// not all at once, which a server may refuse.
	trashLocks sync.Map
	// connectRetry are the waits before each new attempt to reach a server
	// that could not be reached; nil means defaultConnectRetry.
	connectRetry []time.Duration
}

// defaultConnectRetry: two more attempts, 1s and 3s after the failed one.
func defaultConnectRetry() []time.Duration {
	return []time.Duration{time.Second, 3 * time.Second}
}

func NewService(repository ports.MessageRepository) *Service {
	return &Service{repository: repository}
}

func NewServiceWithSMTP(repository ports.MessageRepository, smtpFactory func(accountID string) (ports.SMTPRepository, error)) *Service {
	return &Service{repository: repository, smtpFactory: smtpFactory}
}

// NewServiceWithTransports wires both per-account mail transports: SMTP for
// sending and IMAP for pushing local actions (e.g. trash moves) to the server.
func NewServiceWithTransports(
	repository ports.MessageRepository,
	smtpFactory func(accountID string) (ports.SMTPRepository, error),
	imapFactory func(accountID string) (ports.IMAPRepository, error),
) *Service {
	return &Service{repository: repository, smtpFactory: smtpFactory, imapFactory: imapFactory}
}

// WithCrypto enables decrypting OpenPGP and S/MIME mail.
func (s *Service) WithCrypto(crypto ports.MessageCrypto) *Service {
	s.crypto = crypto
	return s
}

// WithUnsubscribeClient enables one-click unsubscribing.
func (s *Service) WithUnsubscribeClient(client ports.UnsubscribeClient) *Service {
	s.unsubscribe = client
	return s
}

func (s *Service) GetMessage(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

func (s *Service) ListMessages(ctx context.Context, limit, offset int) ([]*models.Message, error) {
	messages, err := s.repository.List(ctx, limit, offset)
	if err != nil {
		return nil, err
	}

	result := make([]*models.Message, len(messages))
	for i, msg := range messages {
		result[i] = cloneMessage(msg)
	}
	return result, nil
}

func (s *Service) SearchMessages(ctx context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	messages, err := s.repository.Search(ctx, criteria)
	if err != nil {
		return nil, err
	}

	result := make([]*models.Message, len(messages))
	for i, msg := range messages {
		result[i] = cloneMessage(msg)
	}
	return result, nil
}

// CountMessages returns how many messages match the criteria, ignoring
// pagination — the honest total behind a paged list.
func (s *Service) CountMessages(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	return s.repository.Count(ctx, criteria)
}

func (s *Service) ComposeMessage(ctx context.Context, request *models.CreateMessageRequest) (*models.Message, error) {
	msg := &models.Message{
		AccountID:   request.AccountID,
		Subject:     request.Subject,
		From:        request.From,
		To:          request.To,
		Cc:          request.Cc,
		Bcc:         request.Bcc,
		Body:        request.Body,
		HTML:        request.HTML,
		Attachments: cloneAttachments(request.Attachments),
		Date:        time.Now(),
		Labels:      addUniqueLabels(request.Labels, "draft"),
		IsDraft:     true,
		ThreadID:    request.ThreadID,
		Meta:        request.Meta.Clone(),
	}
	msg.Flags.Draft = true

	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

func (s *Service) SendMessage(ctx context.Context, id string) error {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if msg == nil {
		return coreerrors.MessageNotFound(id)
	}
	if err := checkSendable(msg); err != nil {
		return err
	}
	// Fix the Message-ID before sending, so the stored copy and the one the
	// recipient holds agree — replies to it then thread back here.
	if msg.Meta.MessageID == "" {
		msg.Meta.MessageID = models.GenerateMessageID(msg.From, msg.ID)
	}
	if s.smtpFactory != nil {
		smtpRepo, err := s.smtpFactory(msg.AccountID)
		if err != nil {
			return err
		}
		if smtpRepo != nil {
			defer smtpRepo.Disconnect(ctx) //nolint:errcheck // best-effort disconnect after send.
			if err := smtpRepo.Send(ctx, msg); err != nil {
				return err
			}
		}
	}

	msg.IsDraft = false
	msg.Flags.Draft = false
	msg.IsRead = true
	msg.Date = time.Now()
	msg.Labels = filterLabels(filterLabels(msg.Labels, "draft"), models.OutboxLabel)
	msg.Labels = addUniqueLabels(msg.Labels, "sent")
	msg.Meta.SendAt = time.Time{}
	msg.Meta.SendError = ""
	return s.repository.Save(ctx, msg)
}

// DeleteMessage deletes a message.
func (s *Service) DeleteMessage(ctx context.Context, id string) error {
	return s.repository.Delete(ctx, id)
}

// ReplyToMessage creates a reply draft.
func (s *Service) ReplyToMessage(ctx context.Context, messageID string, body string) (*models.Message, error) {
	original, err := s.repository.GetByID(ctx, messageID)
	if err != nil {
		return nil, err
	}
	if original == nil {
		return nil, coreerrors.MessageNotFound(messageID)
	}

	draft := compose.BuildReply(original, compose.ReplyOptions{Body: body})
	reply := &models.Message{
		AccountID: original.AccountID,
		Subject:   draft.Subject,
		To:        draft.To,
		Cc:        draft.Cc,
		Body:      draft.Body,
		ThreadID:  draft.ThreadID,
		Meta:      draft.Meta(),
		Date:      time.Now(),
		Labels:    []string{"draft"},
		IsDraft:   true,
	}
	reply.Flags.Draft = true

	if err := s.repository.Save(ctx, reply); err != nil {
		return nil, err
	}
	return cloneMessage(reply), nil
}

// ForwardMessage creates a forward draft.
func (s *Service) ForwardMessage(ctx context.Context, messageID string, to []string) (*models.Message, error) {
	original, err := s.repository.GetByID(ctx, messageID)
	if err != nil {
		return nil, err
	}
	if original == nil {
		return nil, coreerrors.MessageNotFound(messageID)
	}

	draft := compose.BuildForward(original, to, "")
	forward := &models.Message{
		AccountID:   original.AccountID,
		Subject:     draft.Subject,
		To:          draft.To,
		Body:        draft.Body,
		HTML:        original.HTML,
		ThreadID:    draft.ThreadID,
		Date:        time.Now(),
		Labels:      []string{"draft"},
		IsDraft:     true,
		Attachments: compose.ForwardFiles(original),
	}
	forward.Flags.Draft = true

	if err := s.repository.Save(ctx, forward); err != nil {
		return nil, err
	}
	return cloneMessage(forward), nil
}

// UpdateDraft updates a draft message.
func (s *Service) UpdateDraft(ctx context.Context, id string, request *models.UpdateMessageRequest) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}

	if request.Subject != nil {
		msg.Subject = *request.Subject
	}
	if request.AccountID != nil {
		msg.AccountID = *request.AccountID
	}
	if request.From != nil {
		msg.From = *request.From
	}
	if request.Body != nil {
		msg.Body = *request.Body
	}
	if request.To != nil {
		msg.To = *request.To
	}
	if request.Cc != nil {
		msg.Cc = *request.Cc
	}
	if request.Bcc != nil {
		msg.Bcc = *request.Bcc
	}
	if request.Attachments != nil {
		// An empty, non-nil list is what tells the store to drop the files.
		msg.Attachments = append([]*models.Attachment{}, cloneAttachments(*request.Attachments)...)
	}
	msg.Date = time.Now()

	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// ReplyAllToMessage creates a reply-all draft.
func (s *Service) ReplyAllToMessage(ctx context.Context, originalID string, body string) (*models.Message, error) {
	original, err := s.repository.GetByID(ctx, originalID)
	if err != nil {
		return nil, err
	}
	if original == nil {
		return nil, coreerrors.MessageNotFound(originalID)
	}

	draft := compose.BuildReply(original, compose.ReplyOptions{ReplyAll: true, Body: body})
	reply := &models.Message{
		AccountID: original.AccountID,
		Subject:   draft.Subject,
		To:        draft.To,
		Cc:        draft.Cc,
		Body:      draft.Body,
		ThreadID:  draft.ThreadID,
		Meta:      draft.Meta(),
		Date:      time.Now(),
		Labels:    []string{"draft"},
		IsDraft:   true,
	}
	reply.Flags.Draft = true

	if err := s.repository.Save(ctx, reply); err != nil {
		return nil, err
	}
	return cloneMessage(reply), nil
}

// ToggleStar toggles the starred status.
func (s *Service) ToggleStar(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.IsStarred = !msg.IsStarred
	msg.Flags.Flagged = msg.IsStarred
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// TogglePin pins a message to the top of its lists, or unpins it. The pin
// lives in the local store only: IMAP has no flag for it.
func (s *Service) TogglePin(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.IsPinned = !msg.IsPinned
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// MarkAsRead marks a message as read.
func (s *Service) MarkAsRead(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	if msg.IsRead {
		return cloneMessage(msg), nil
	}
	msg.IsRead = true
	msg.Flags.Seen = true
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// MarkAsUnread marks a message unread again, to come back to it. Like the
// other flags it changes the local copy; a sync keeps it until the server's
// own flag changes.
func (s *Service) MarkAsUnread(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	if !msg.IsRead {
		return cloneMessage(msg), nil
	}
	msg.IsRead = false
	msg.Flags.Seen = false
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// checkSendable refuses a message no server would take: one with nobody to go
// to, or with more files than mail servers accept.
func checkSendable(msg *models.Message) error {
	if !models.HasRecipients(msg) {
		return coreerrors.NoRecipients()
	}
	if total := models.AttachmentBytes(msg.Attachments); total > models.MaxAttachmentBytes {
		return coreerrors.AttachmentsTooLarge(total, models.MaxAttachmentBytes)
	}
	return nil
}

// ToggleDelete toggles the deleted status in the local store only, so the
// action is instant. Propagating a trash move to the IMAP server is a separate,
// slower step — PushTrashMove — that callers run inline (CLI) or in the
// background (TUI). Un-trashing stays local-only: after a server move the
// message's UID in the trash mailbox is unknown, so there is nothing to address
// a move-back with.
func (s *Service) ToggleDelete(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.IsDeleted = !msg.IsDeleted
	// The server move is owed from here on, not from its first failure: quitting
	// while it waits leaves it to the next sync. Restored here, it is off.
	msg.Meta.TrashPending = msg.IsDeleted && s.onServer(msg)
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// PushTrashMove propagates a locally trashed message to the IMAP server and
// records its new server location. It no-ops (without error) when the message
// is no longer trashed — e.g. the user undid the delete before the push ran —
// or when it has no server copy to move. A move that fails marks the message
// TrashPending, and the next sync of its account moves it (syncer).
func (s *Service) PushTrashMove(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	if !msg.IsDeleted {
		return cloneMessage(msg), nil
	}
	trash, err := s.moveToServerTrash(ctx, msg)
	if err != nil {
		s.markTrashPending(ctx, id)
		return nil, err
	}
	if trash == "" {
		return cloneMessage(msg), nil
	}
	// The move took a round-trip (or several); read the message again so an
	// undo made meanwhile is not overwritten with the copy read above.
	current, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	current.Mailbox = trash
	// The server assigned the message a new UID in the trash mailbox (unknown
	// without COPYUID tracking); clear ours so later server operations never
	// address the old mailbox with a stale UID.
	current.UID = 0
	current.Meta.TrashPending = false
	if err := s.repository.Save(ctx, current); err != nil {
		return nil, err
	}
	return cloneMessage(current), nil
}

// markTrashPending leaves a failed move to the next sync, if the message is
// still trashed. It is best effort: the move's error is what gets reported.
func (s *Service) markTrashPending(ctx context.Context, id string) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil || msg == nil || !msg.IsDeleted || msg.Meta.TrashPending {
		return
	}
	msg.Meta.TrashPending = true
	_ = s.repository.Save(ctx, msg)
}

// moveToServerTrash pushes a trash move to the owning account's IMAP server and
// returns the trash mailbox name. Messages without a server copy (uid 0 —
// drafts, demo mail, rows synced before UIDs were stored) and setups without an
// IMAP transport are skipped: the move stays local-only, as before.
func (s *Service) moveToServerTrash(ctx context.Context, msg *models.Message) (string, error) {
	if !s.onServer(msg) {
		return "", nil
	}
	lock := s.trashLock(msg.AccountID)
	lock.Lock()
	defer lock.Unlock()

	imapRepo, err := s.connectIMAP(ctx, msg.AccountID)
	if err != nil {
		return "", err
	}
	if imapRepo == nil {
		return "", nil
	}
	defer imapRepo.Disconnect(ctx) //nolint:errcheck // best-effort cleanup after the move.

	trash, err := imapRepo.MoveToTrash(ctx, msg.Mailbox, msg.UID)
	if err != nil {
		return "", err
	}
	return trash, nil
}

// onServer reports whether msg has a server copy this service can move.
func (s *Service) onServer(msg *models.Message) bool {
	return s.imapFactory != nil && msg.UID != 0 && strings.TrimSpace(msg.Mailbox) != ""
}

// trashLock is the lock of one account's server trash moves.
func (s *Service) trashLock(accountID string) *sync.Mutex {
	value, _ := s.trashLocks.LoadOrStore(accountID, &sync.Mutex{})
	lock, _ := value.(*sync.Mutex)
	return lock
}

// connectIMAP opens the account's IMAP session. A server that cannot be
// reached at all (refused, timed out) is tried again after each
// connectRetry wait: nothing happened there, so a retry is safe. Any other
// failure (a wrong password) is returned at once.
func (s *Service) connectIMAP(ctx context.Context, accountID string) (ports.IMAPRepository, error) {
	waits := s.connectRetry
	if waits == nil {
		waits = defaultConnectRetry()
	}
	for attempt := 0; ; attempt++ {
		repo, err := s.imapFactory(accountID)
		if err == nil || !errors.Is(err, coreerrors.ErrConnectionFailed) || attempt >= len(waits) {
			return repo, err
		}
		timer := time.NewTimer(waits[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, err
		case <-timer.C:
		}
	}
}

// ArchiveMessage removes a message from inbox and marks it as archived.
func (s *Service) ArchiveMessage(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.Labels = filterLabels(msg.Labels, "inbox")
	msg.Labels = addUniqueLabels(msg.Labels, "archive")
	msg.IsRead = true
	msg.Flags.Seen = true
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// MarkAsSpam marks a message as spam and removes it from inbox.
func (s *Service) MarkAsSpam(ctx context.Context, id string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.IsSpam = true
	msg.Flags.Junk = true
	msg.Labels = filterLabels(msg.Labels, "inbox")
	msg.Labels = addUniqueLabels(msg.Labels, "spam")
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

// RestoreMessage restores a message snapshot after an undo operation.
func (s *Service) RestoreMessage(ctx context.Context, snapshot *models.Message) (*models.Message, error) {
	if snapshot == nil {
		return nil, coreerrors.SnapshotNil()
	}

	message := cloneMessage(snapshot)
	message.Flags = models.MessageFlags{
		Seen:    snapshot.IsRead,
		Flagged: snapshot.IsStarred,
		Draft:   snapshot.IsDraft,
		Deleted: snapshot.IsDeleted,
		Junk:    snapshot.IsSpam,
	}

	if err := s.repository.Save(ctx, message); err != nil {
		return nil, err
	}
	return cloneMessage(message), nil
}

// AddLabel adds a label to a message.
func (s *Service) AddLabel(ctx context.Context, id, label string) (*models.Message, error) {
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	msg.Labels = addUniqueLabels(msg.Labels, label)
	if err := s.repository.Save(ctx, msg); err != nil {
		return nil, err
	}
	return cloneMessage(msg), nil
}

func cloneMessage(msg *models.Message) *models.Message {
	if msg == nil {
		return nil
	}

	result := &models.Message{
		ID:        msg.ID,
		AccountID: msg.AccountID,
		Subject:   msg.Subject,
		From:      msg.From,
		To:        append([]string{}, msg.To...),
		Cc:        append([]string{}, msg.Cc...),
		Bcc:       append([]string{}, msg.Bcc...),
		Body:      msg.Body,
		HTML:      msg.HTML,
		Date:      msg.Date,
		Flags:     msg.Flags,
		UID:       msg.UID,
		Mailbox:   msg.Mailbox,
		Labels:    append([]string{}, msg.Labels...),
		ThreadID:  msg.ThreadID,
		IsRead:    msg.IsRead,
		IsSpam:    msg.IsSpam,
		IsDraft:   msg.IsDraft,
		IsStarred: msg.IsStarred,
		IsPinned:  msg.IsPinned,
		IsDeleted: msg.IsDeleted,
		Size:      msg.Size,
		Meta:      msg.Meta.Clone(),
		// A list row's files by name: the rows come without their data.
		AttachmentSummary: slices.Clone(msg.AttachmentSummary),
	}

	result.Attachments = cloneAttachments(msg.Attachments)

	return result
}

func cloneAttachments(attachments []*models.Attachment) []*models.Attachment {
	if len(attachments) == 0 {
		return nil
	}

	cloned := make([]*models.Attachment, 0, len(attachments))
	for _, att := range attachments {
		if att == nil {
			continue
		}
		cloned = append(cloned, &models.Attachment{
			Filename:  att.Filename,
			Size:      att.Size,
			MimeType:  att.MimeType,
			Data:      append([]byte{}, att.Data...),
			ContentID: att.ContentID,
			Inline:    att.Inline,
		})
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func addUniqueLabels(existing []string, labels ...string) []string {
	seen := make(map[string]struct{}, len(existing))
	result := append([]string{}, existing...)
	for _, label := range existing {
		seen[strings.ToLower(label)] = struct{}{}
	}
	for _, label := range labels {
		key := strings.ToLower(strings.TrimSpace(label))
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, label)
	}
	return result
}

func filterLabels(labels []string, remove string) []string {
	filtered := make([]string, 0, len(labels))
	for _, label := range labels {
		if strings.EqualFold(label, remove) {
			continue
		}
		filtered = append(filtered, label)
	}
	return filtered
}
