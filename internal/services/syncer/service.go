package syncer

import (
	"context"
	"strings"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	defaultMailbox    = "INBOX"
	defaultFetchLimit = 50
)

// Service implements ports.AccountSyncer on top of an IMAP transport and the
// local message store.
type Service struct {
	store       ports.MessageRepository
	imapFactory func() ports.IMAPRepository
	rules       []models.MailRule
	crypto      ports.MessageCrypto
}

func NewService(store ports.MessageRepository, imapFactory func() ports.IMAPRepository) *Service {
	return &Service{store: store, imapFactory: imapFactory}
}

// WithCrypto verifies the signatures of signed mail as it is synced.
func (s *Service) WithCrypto(crypto ports.MessageCrypto) *Service {
	s.crypto = crypto
	return s
}

// WithRules files newly synced mail by the given rules.
func (s *Service) WithRules(rules []models.MailRule) *Service {
	s.rules = rules
	return s
}

// SyncAccounts pulls every target mailbox and persists the fetched messages.
// It returns the synced messages so callers can report per-message details.
func (s *Service) SyncAccounts(ctx context.Context, targets []models.SyncTarget) ([]*models.Message, error) {
	if s.store == nil || s.imapFactory == nil {
		return nil, errors.New("syncer is not fully configured")
	}

	var synced []*models.Message
	for _, target := range targets {
		messages, err := s.syncTarget(ctx, target)
		if err != nil {
			return synced, err
		}
		synced = append(synced, messages...)
	}
	return synced, nil
}

func (s *Service) syncTarget(ctx context.Context, target models.SyncTarget) ([]*models.Message, error) {
	repo := s.imapFactory()
	if repo == nil {
		return nil, errors.New("imap repository factory returned nil")
	}

	if err := repo.Connect(
		ctx,
		target.Host,
		target.Port,
		target.Username,
		target.Password,
		target.AuthType,
		target.TLS,
	); err != nil {
		return nil, errors.Wrapf(err, "connect imap for %s", target.AccountName)
	}
	defer repo.Disconnect(ctx) //nolint:errcheck // best-effort cleanup after sync.

	mailbox := strings.TrimSpace(target.Mailbox)
	if mailbox == "" {
		mailbox = defaultMailbox
	}
	limit := target.Limit
	if limit <= 0 {
		limit = defaultFetchLimit
	}

	messages, err := repo.Fetch(ctx, mailbox, limit)
	if err != nil {
		return nil, errors.Wrapf(err, "fetch messages for %s", target.AccountName)
	}

	for _, msg := range messages {
		s.adoptMessage(msg, target.AccountName)
		if !s.mergeLocalState(ctx, msg) {
			// Rules file mail once, when it first arrives; after that the
			// user's own moves are what count.
			models.ApplyRules(s.rules, msg)
		}
		s.verifySignature(ctx, msg)
	}
	if err := s.persist(ctx, target.AccountName, messages); err != nil {
		return nil, err
	}
	s.pushPendingTrash(ctx, repo, target.AccountName)

	return messages, nil
}

// pushPendingTrash moves the account's messages whose trash move is still owed
// (TrashPending, set by the message service) to the server's trash,
// over the sync's own connection. A move that fails again stays pending for
// the next sync; it never fails the sync.
func (s *Service) pushPendingTrash(ctx context.Context, repo ports.IMAPRepository, accountName string) {
	deleted := true
	trashed, err := s.store.Search(ctx, models.SearchCriteria{AccountID: accountName, IsDeleted: &deleted})
	if err != nil {
		return
	}
	for _, listed := range trashed {
		if listed == nil || !listed.Meta.TrashPending {
			continue
		}
		// Search may return summaries; save the full message.
		msg, err := s.store.GetByID(ctx, listed.ID)
		if err != nil || msg == nil || !msg.IsDeleted || !msg.Meta.TrashPending {
			continue
		}
		if msg.UID == 0 || strings.TrimSpace(msg.Mailbox) == "" {
			// Nothing on the server to move.
			msg.Meta.TrashPending = false
			_ = s.store.Save(ctx, msg)
			continue
		}
		trash, err := repo.MoveToTrash(ctx, msg.Mailbox, msg.UID)
		if err != nil {
			continue
		}
		// Read again after the round-trip: an undo made meanwhile stands.
		msg, err = s.store.GetByID(ctx, listed.ID)
		if err != nil || msg == nil {
			continue
		}
		msg.Mailbox, msg.UID = trash, 0
		msg.Meta.TrashPending = false
		_ = s.store.Save(ctx, msg)
	}
}

// batchSaver is an optional capability: a store that can persist many messages
// in a single transaction. sqlite implements it; the JSON backend does not, and
// falls back to per-message Save.
type batchSaver interface {
	SaveBatch(ctx context.Context, messages []*models.Message) error
}

func (s *Service) persist(ctx context.Context, accountName string, messages []*models.Message) error {
	if bs, ok := s.store.(batchSaver); ok {
		if err := bs.SaveBatch(ctx, messages); err != nil {
			return errors.Wrapf(err, "persist synced messages for %s", accountName)
		}
		return nil
	}
	for _, msg := range messages {
		if err := s.store.Save(ctx, msg); err != nil {
			return errors.Wrapf(err, "persist synced message %s", msg.ID)
		}
	}
	return nil
}

// adoptMessage stamps a fetched message with the owning account and mailbox labels.
func (s *Service) adoptMessage(msg *models.Message, accountName string) {
	msg.AccountID = accountName
	// Message identifiers (both UID-derived "imap-" fallbacks and RFC Message-IDs)
	// are only unique within one account, so scope every ID by account. Otherwise
	// the same message delivered to two accounts (identical Message-ID) would
	// collide into a single row and flip account_id on each sync.
	// Threads are scoped the same way: a conversation is filed under its root
	// Message-ID, which also names the root message itself.
	if msg.ThreadID == "" {
		msg.ThreadID = msg.ID
	}
	msg.ID = scopeMessageID(msg.ID, accountName)
	msg.ThreadID = scopeMessageID(msg.ThreadID, accountName)
	if msg.IsDraft {
		msg.Labels = append(msg.Labels, "draft")
	} else {
		msg.Labels = append(msg.Labels, "inbox")
	}
}

// mergeLocalState carries local-only message state from the stored copy onto a
// freshly fetched one, so persisting the fetch doesn't undo the user's actions.
// It reports whether a stored copy existed.
// IMAP is fetch-only for now — moving a message to trash, archiving, marking as
// spam/read/starred all happen purely in the local store and never reach the
// server — so without this merge every sync would resurrect trashed messages
// back into the inbox (the upsert overwrites labels and flags wholesale). The
// server stays authoritative for content; the local copy for state.
func (s *Service) mergeLocalState(ctx context.Context, msg *models.Message) bool {
	// What the server says now is the baseline the next sync compares with.
	server := models.ServerFlags{Seen: msg.IsRead, Flagged: msg.IsStarred}
	msg.Meta.ServerFlags = &server
	existing, err := s.store.GetByID(ctx, msg.ID)
	if err != nil || existing == nil {
		return false
	}
	msg.IsDeleted = msg.IsDeleted || existing.IsDeleted
	msg.IsSpam = msg.IsSpam || existing.IsSpam
	// Read and starred can be set and cleared both here and on another
	// client (a phone), so they merge against the last fetch.
	var lastSeen, lastFlagged *bool
	if last := existing.Meta.ServerFlags; last != nil {
		lastSeen, lastFlagged = &last.Seen, &last.Flagged
	}
	msg.IsRead = mergeFlag(server.Seen, existing.IsRead, lastSeen)
	msg.IsStarred = mergeFlag(server.Flagged, existing.IsStarred, lastFlagged)
	// The server has no pin; the stored one stands.
	msg.IsPinned = existing.IsPinned
	msg.Flags.Deleted = msg.IsDeleted
	msg.Flags.Junk = msg.IsSpam
	msg.Flags.Seen = msg.IsRead
	msg.Flags.Flagged = msg.IsStarred
	// Local labels are authoritative: they encode archive moves and user tags,
	// and the fetch path only ever stamps the mailbox label (adoptMessage), so
	// taking the stored set loses nothing from the server.
	if len(existing.Labels) > 0 {
		msg.Labels = append([]string{}, existing.Labels...)
	}
	// A signature already found valid stays valid; one that could not be
	// checked is checked again, since the signer's key may have been
	// imported since.
	if existing.Meta.Crypto != nil && existing.Meta.Crypto.SignatureValid {
		msg.Meta.Crypto = existing.Meta.Crypto
		msg.Signed = nil
	}
	// Snoozing, answers to invitations and a trash move still owed to the
	// server are local-only too.
	msg.Meta.SnoozedUntil = existing.Meta.SnoozedUntil
	msg.Meta.TrashPending = existing.Meta.TrashPending
	if msg.Meta.Calendar != nil && existing.Meta.Calendar != nil {
		msg.Meta.Calendar.Response = existing.Meta.Calendar.Response
	}
	return true
}

// mergeFlag decides a flag the user sets both here and on other clients: the
// local value stands until the server's changes from what the last fetch saw,
// and then the server's is the newer one. Without a last fetch on record (mail
// stored before it was kept), a flag set on either side stays set.
func mergeFlag(server, local bool, last *bool) bool {
	switch {
	case last == nil:
		return server || local
	case server == *last:
		return local
	default:
		return server
	}
}

// scopeMessageID prefixes a message ID with the owning account so IDs stay unique
// across accounts. The "imap-" fallback prefix is kept at the front so downstream
// ID heuristics keep recognizing UID-derived messages.
func scopeMessageID(id, accountName string) string {
	if id == "" || accountName == "" {
		return id
	}
	if after, ok := strings.CutPrefix(id, "imap-"); ok {
		return "imap-" + accountName + "-" + after
	}
	return accountName + "-" + id
}

// verifySignature checks a signed message against the local keyring and
// records the verdict. The signed bytes are dropped afterwards: they are only
// carried for this check and never stored.
func (s *Service) verifySignature(ctx context.Context, msg *models.Message) {
	signed := msg.Signed
	msg.Signed = nil
	if signed == nil || s.crypto == nil || msg.Meta.Crypto == nil {
		return
	}
	verdict := s.crypto.Verify(ctx, *signed)
	msg.Meta.Crypto.SignatureValid = verdict.Valid
	msg.Meta.Crypto.Signer = verdict.Signer
	msg.Meta.Crypto.SignatureError = verdict.Problem
}
