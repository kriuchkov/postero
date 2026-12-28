package syncer

import (
	"context"
	"testing"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

type imapStub struct {
	messages     []*models.Message
	connectErr   error
	connected    bool
	disconnected bool
	mailbox      string
	limit        int
}

func (s *imapStub) Connect(_ context.Context, _ string, _ int, _, _ string, _ string, _ bool) error {
	if s.connectErr != nil {
		return s.connectErr
	}
	s.connected = true
	return nil
}

func (s *imapStub) Disconnect(_ context.Context) error {
	s.disconnected = true
	return nil
}

func (s *imapStub) Fetch(_ context.Context, mailbox string, limit int) ([]*models.Message, error) {
	s.mailbox = mailbox
	s.limit = limit
	return s.messages, nil
}

func (s *imapStub) MoveToTrash(context.Context, string, uint32) (string, error) {
	return "Trash", nil
}

func (s *imapStub) IsConnected() bool { return s.connected }

type storeStub struct {
	saved   []*models.Message
	saveErr error
}

func (s *storeStub) GetByID(context.Context, string) (*models.Message, error) {
	return nil, errors.New("not implemented")
}
func (s *storeStub) List(context.Context, int, int) ([]*models.Message, error) {
	return nil, nil
}
func (s *storeStub) Count(context.Context, models.SearchCriteria) (int, error) {
	return 0, nil
}
func (s *storeStub) Search(context.Context, models.SearchCriteria) ([]*models.Message, error) {
	return nil, nil
}
func (s *storeStub) Save(_ context.Context, message *models.Message) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = append(s.saved, message)
	return nil
}
func (s *storeStub) Delete(context.Context, string) error     { return nil }
func (s *storeStub) MarkAsRead(context.Context, string) error { return nil }
func (s *storeStub) MarkAsSpam(context.Context, string) error { return nil }

func newTestService(store *storeStub, imap *imapStub) *Service {
	return NewService(store, func() ports.IMAPRepository { return imap })
}

func TestSyncAccountsAdoptsMessages(t *testing.T) {
	t.Parallel()

	imap := &imapStub{messages: []*models.Message{
		{ID: "imap-100-7", ThreadID: "imap-100-7"},
		{ID: "<rfc@example.com>", ThreadID: "<rfc@example.com>", IsDraft: true},
	}}
	store := &storeStub{}
	service := newTestService(store, imap)

	synced, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	require.Len(t, synced, 2)

	// Every ID is scoped by account: UID-derived IDs keep the imap- prefix in
	// front, RFC Message-IDs are prefixed with the account name.
	assert.Equal(t, "imap-work-100-7", synced[0].ID)
	assert.Equal(t, "imap-work-100-7", synced[0].ThreadID)
	assert.Equal(t, []string{"inbox"}, synced[0].Labels)
	assert.Equal(t, "work-<rfc@example.com>", synced[1].ID)
	assert.Equal(t, "work-<rfc@example.com>", synced[1].ThreadID)
	assert.Equal(t, []string{"draft"}, synced[1].Labels)
	for _, msg := range synced {
		assert.Equal(t, "work", msg.AccountID)
	}

	assert.Len(t, store.saved, 2)
	assert.Equal(t, "INBOX", imap.mailbox)
	assert.Equal(t, defaultFetchLimit, imap.limit)
	assert.True(t, imap.disconnected)
}

func TestSyncAccountsScopesSharedMessageIDPerAccount(t *testing.T) {
	t.Parallel()

	// The same newsletter (identical RFC Message-ID) delivered to two accounts
	// must not collide into one row.
	shared := "<news@example.com>"
	workID := scopeMessageID(shared, "work")
	homeID := scopeMessageID(shared, "home")
	assert.NotEqual(t, workID, homeID)
	assert.Equal(t, "work-<news@example.com>", workID)
	assert.Equal(t, "home-<news@example.com>", homeID)
}

type batchStore struct {
	storeStub

	batches [][]*models.Message
}

func (s *batchStore) SaveBatch(_ context.Context, messages []*models.Message) error {
	s.batches = append(s.batches, messages)
	s.saved = append(s.saved, messages...)
	return nil
}

func TestSyncAccountsUsesBatchSaverWhenAvailable(t *testing.T) {
	t.Parallel()

	imap := &imapStub{messages: []*models.Message{
		{ID: "imap-1-1"},
		{ID: "imap-1-2"},
	}}
	store := &batchStore{}
	service := NewService(store, func() ports.IMAPRepository { return imap })

	_, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	require.Len(t, store.batches, 1, "a batch-capable store must persist in one call")
	assert.Len(t, store.batches[0], 2)
}

type statefulStore struct {
	storeStub

	existing map[string]*models.Message
}

func (s *statefulStore) GetByID(_ context.Context, id string) (*models.Message, error) {
	return s.existing[id], nil
}

// TestSyncPreservesLocalMessageState guards the "deleted message resurrects
// into inbox" bug: local-only actions (trash/archive/spam/read/star) must
// survive a re-sync that fetches the same message from the server again.
func TestSyncPreservesLocalMessageState(t *testing.T) {
	t.Parallel()

	imap := &imapStub{messages: []*models.Message{
		{ID: "imap-100-1"},
		{ID: "imap-100-2"},
		{ID: "imap-100-3"},
	}}
	store := &statefulStore{existing: map[string]*models.Message{
		"imap-work-100-1": {ID: "imap-work-100-1", IsDeleted: true, Labels: []string{"inbox"}},
		"imap-work-100-2": {ID: "imap-work-100-2", IsRead: true, IsStarred: true, IsPinned: true, Labels: []string{"archive", "проект"}},
	}}
	service := NewService(store, func() ports.IMAPRepository { return imap })

	synced, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	require.Len(t, synced, 3)

	trashed := synced[0]
	assert.True(t, trashed.IsDeleted, "a locally trashed message must stay trashed after sync")
	assert.True(t, trashed.Flags.Deleted)

	archived := synced[1]
	assert.True(t, archived.IsRead)
	assert.True(t, archived.IsStarred)
	assert.True(t, archived.IsPinned, "the server has no pin, so the local one stays")
	assert.Equal(t, []string{"archive", "проект"}, archived.Labels,
		"local labels (archive moves, user tags) must survive sync; no inbox re-add")

	fresh := synced[2]
	assert.False(t, fresh.IsDeleted)
	assert.False(t, fresh.IsPinned)
	assert.Equal(t, []string{"inbox"}, fresh.Labels, "an unknown message is adopted into inbox as before")
}

// TestSyncKeepsWhatTheUserMarkedHere: mail marked unread or unstarred here
// stays so while the server still says what it said at the last fetch; a
// change made on another client since then wins.
func TestSyncKeepsWhatTheUserMarkedHere(t *testing.T) {
	t.Parallel()

	seen := &models.ServerFlags{Seen: true, Flagged: true}
	imap := &imapStub{messages: []*models.Message{
		{ID: "imap-100-1", IsRead: true, IsStarred: true}, // unchanged on the server
		{ID: "imap-100-2", IsRead: true},                  // read on a phone since
		{ID: "imap-100-3", IsRead: true},                  // stored before baselines
		{ID: "imap-100-4", IsStarred: true},               // new mail
		{ID: "imap-100-5"},                                // unread and unstarred on a phone since
	}}
	store := &statefulStore{existing: map[string]*models.Message{
		"imap-work-100-1": {ID: "imap-work-100-1", Meta: models.MessageMeta{ServerFlags: seen}},
		"imap-work-100-2": {ID: "imap-work-100-2", Meta: models.MessageMeta{ServerFlags: &models.ServerFlags{}}},
		"imap-work-100-3": {ID: "imap-work-100-3"},
		"imap-work-100-5": {ID: "imap-work-100-5", IsRead: true, IsStarred: true, Meta: models.MessageMeta{ServerFlags: seen}},
	}}
	service := NewService(store, func() ports.IMAPRepository { return imap })

	synced, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	require.Len(t, synced, 5)

	assert.False(t, synced[0].IsRead, "marked unread here, and the server has not changed")
	assert.False(t, synced[0].IsStarred, "unstarred here, and the server has not changed")
	assert.False(t, synced[0].Flags.Seen)
	assert.True(t, synced[1].IsRead, "read on another client after the last fetch")
	assert.True(t, synced[2].IsRead, "without a baseline a flag set on either side stays")
	assert.True(t, synced[3].IsStarred)
	assert.False(t, synced[4].IsRead, "marked unread on another client after the last fetch")
	assert.False(t, synced[4].IsStarred, "unstarred on another client after the last fetch")
	for _, msg := range synced {
		require.NotNil(t, msg.Meta.ServerFlags, "every fetch records the server's flags for the next one")
	}
	assert.Equal(t, models.ServerFlags{Seen: true, Flagged: true}, *synced[0].Meta.ServerFlags)
	assert.Equal(t, models.ServerFlags{Flagged: true}, *synced[3].Meta.ServerFlags)
}

func TestSyncAccountsHonorsTargetOverrides(t *testing.T) {
	t.Parallel()

	imap := &imapStub{}
	service := newTestService(&storeStub{}, imap)

	_, err := service.SyncAccounts(context.Background(), []models.SyncTarget{
		{AccountName: "work", Mailbox: "Archive", Limit: 10},
	})
	require.NoError(t, err)
	assert.Equal(t, "Archive", imap.mailbox)
	assert.Equal(t, 10, imap.limit)
}

func TestSyncAccountsPropagatesConnectError(t *testing.T) {
	t.Parallel()

	imap := &imapStub{connectErr: errors.New("dial failed")}
	service := newTestService(&storeStub{}, imap)

	_, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connect imap for work")
}

func TestSyncFilesRepliesUnderTheirConversation(t *testing.T) {
	t.Parallel()

	root := &models.Message{ID: "<a@x>", ThreadID: "<a@x>", Subject: "Plan"}
	reply := &models.Message{ID: "<b@x>", ThreadID: "<a@x>", Subject: "Re: Plan"}
	loose := &models.Message{ID: "imap-1-7", Subject: "No Message-ID"}
	store := &storeStub{}
	svc := NewService(store, func() ports.IMAPRepository { return &imapStub{messages: []*models.Message{root, reply, loose}} })

	_, err := svc.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)

	assert.Equal(t, "work-<a@x>", root.ID)
	assert.Equal(t, root.ID, root.ThreadID, "a conversation's first message names its thread")
	assert.Equal(t, root.ThreadID, reply.ThreadID)
	assert.Equal(t, "imap-work-1-7", loose.ThreadID)
}

func TestSyncFilesOnlyNewMailByRules(t *testing.T) {
	t.Parallel()

	imap := &imapStub{messages: []*models.Message{
		{ID: "<new@shop.example>", From: "news@shop.example"},
		{ID: "<old@shop.example>", From: "news@shop.example"},
	}}
	store := &statefulStore{existing: map[string]*models.Message{
		// The user moved this one back to the inbox by hand; a rule must not
		// file it away again on every sync.
		"work-<old@shop.example>": {ID: "work-<old@shop.example>", Labels: []string{"inbox"}},
	}}
	rule := models.MailRule{Name: "shop", From: "@shop.example", Archive: true}
	service := NewService(store, func() ports.IMAPRepository { return imap }).WithRules([]models.MailRule{rule})

	synced, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"archive"}, synced[0].Labels)
	assert.Equal(t, []string{"inbox"}, synced[1].Labels)
}

type verifierStub struct {
	ports.MessageCrypto

	checked int
}

func (v *verifierStub) Verify(context.Context, models.SignedPart) models.SignatureResult {
	v.checked++
	return models.SignatureResult{Valid: true, Signer: "Ivan <ivan@example.com>"}
}

func TestSyncVerifiesSignaturesOnce(t *testing.T) {
	t.Parallel()

	signed := func(id string) *models.Message {
		return &models.Message{
			ID: id, Signed: &models.SignedPart{Kind: models.CryptoPGP, Data: []byte("x"), Signature: []byte("sig")},
			Meta: models.MessageMeta{Crypto: &models.CryptoStatus{Kind: models.CryptoPGP, Signed: true}},
		}
	}
	imap := &imapStub{messages: []*models.Message{signed("<new@x>"), signed("<known@x>")}}
	store := &statefulStore{existing: map[string]*models.Message{
		"work-<known@x>": {ID: "work-<known@x>", Meta: models.MessageMeta{Crypto: &models.CryptoStatus{
			Kind: models.CryptoPGP, Signed: true, SignatureValid: true, Signer: "Anna",
		}}},
	}}
	verifier := &verifierStub{}
	service := NewService(store, func() ports.IMAPRepository { return imap }).WithCrypto(verifier)

	synced, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	assert.Equal(t, 1, verifier.checked, "a signature already found valid is not checked again")
	assert.True(t, synced[0].Meta.Crypto.SignatureValid)
	assert.Equal(t, "Ivan <ivan@example.com>", synced[0].Meta.Crypto.Signer)
	assert.Equal(t, "Anna", synced[1].Meta.Crypto.Signer)
	for _, msg := range synced {
		assert.Nil(t, msg.Signed, "signed bytes are dropped after the check")
	}
}

// memStore is a small working store: GetByID, Search and Save over a map.
type memStore struct {
	storeStub

	messages map[string]*models.Message
}

func (s *memStore) GetByID(_ context.Context, id string) (*models.Message, error) {
	msg, ok := s.messages[id]
	if !ok {
		return nil, errors.New("not found")
	}
	clone := *msg
	return &clone, nil
}

func (s *memStore) Search(_ context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	var found []*models.Message
	for _, msg := range s.messages {
		if models.MatchesCriteria(msg, criteria) {
			clone := *msg
			found = append(found, &clone)
		}
	}
	return found, nil
}

func (s *memStore) Save(_ context.Context, msg *models.Message) error {
	clone := *msg
	s.messages[msg.ID] = &clone
	return nil
}

// movingIMAP records trash moves and refuses the UID in failUID.
type movingIMAP struct {
	imapStub

	moved   []uint32
	failUID uint32
	onMove  func() // runs while the server moves the message
}

func (s *movingIMAP) MoveToTrash(_ context.Context, _ string, uid uint32) (string, error) {
	if uid == s.failUID {
		return "", errors.New("move failed")
	}
	s.moved = append(s.moved, uid)
	if s.onMove != nil {
		s.onMove()
	}
	return "Trash", nil
}

// TestSyncKeepsAnUndoMadeDuringATrashMove: a message restored here while the
// sync moves its server copy stays restored.
func TestSyncKeepsAnUndoMadeDuringATrashMove(t *testing.T) {
	t.Parallel()

	const id = "imap-work-100-7"
	trashed := &models.Message{ID: id, AccountID: "work", UID: 7, Mailbox: "INBOX", IsDeleted: true}
	trashed.Meta.TrashPending = true
	store := &memStore{messages: map[string]*models.Message{id: trashed}}
	imap := &movingIMAP{onMove: func() {
		restored := *store.messages[id]
		restored.IsDeleted, restored.Meta.TrashPending = false, false
		store.messages[id] = &restored
	}}
	service := NewService(store, func() ports.IMAPRepository { return imap })

	_, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)
	assert.Equal(t, []uint32{7}, imap.moved)
	assert.False(t, store.messages[id].IsDeleted, "the undo stands")
	assert.Equal(t, "Trash", store.messages[id].Mailbox, "and the record says where the server copy went")
}

// TestSyncMovesTrashThatFailedToReachTheServer: a message trashed here whose
// server move failed (TrashPending) is moved by the next sync, over the
// sync's own connection; trash from before that was never meant to move
// stays as it is, and a move that fails again stays pending.
func TestSyncMovesTrashThatFailedToReachTheServer(t *testing.T) {
	t.Parallel()

	pending := func(id string, uid uint32) *models.Message {
		msg := &models.Message{ID: id, AccountID: "work", UID: uid, Mailbox: "INBOX", IsDeleted: true, Labels: []string{"inbox"}}
		msg.Meta.TrashPending = true
		return msg
	}
	store := &memStore{messages: map[string]*models.Message{
		"imap-work-100-7": pending("imap-work-100-7", 7),
		"imap-work-100-9": pending("imap-work-100-9", 9),
		"old-trash":       {ID: "old-trash", AccountID: "work", UID: 8, Mailbox: "INBOX", IsDeleted: true},
		"other-account":   pending("other-account", 11),
	}}
	store.messages["other-account"].AccountID = "home"
	imap := &movingIMAP{failUID: 9}
	// The server still lists message 7 in INBOX; the sync fetches it again.
	imap.messages = []*models.Message{{ID: "imap-100-7", UID: 7, Mailbox: "INBOX"}}
	service := NewService(store, func() ports.IMAPRepository { return imap })

	_, err := service.SyncAccounts(context.Background(), []models.SyncTarget{{AccountName: "work"}})
	require.NoError(t, err)

	assert.Equal(t, []uint32{7}, imap.moved, "only this account's pending moves, and 9 failed")
	moved := store.messages["imap-work-100-7"]
	assert.True(t, moved.IsDeleted)
	assert.False(t, moved.Meta.TrashPending)
	assert.Equal(t, "Trash", moved.Mailbox)
	assert.Zero(t, moved.UID)

	assert.True(t, store.messages["imap-work-100-9"].Meta.TrashPending, "a move that failed again waits for the next sync")
	assert.Equal(t, "INBOX", store.messages["old-trash"].Mailbox, "trash that was never owed a move is left alone")
	assert.True(t, store.messages["other-account"].Meta.TrashPending)
}
