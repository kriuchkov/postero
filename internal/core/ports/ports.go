package ports

import (
	"context"
	"time"

	"github.com/kriuchkov/postero/internal/core/models"
)

// DraftAssistant defines AI-assisted draft generation.
type DraftAssistant interface {
	GenerateDraft(ctx context.Context, request models.GenerateDraftRequest) (*models.GeneratedDraft, error)
}

// InboxSummarizer turns unread mail into a digest of what needs a reaction.
// It is separate from DraftAssistant because summarizing is a read-only
// capability over untrusted content: nothing it produces is ever executed.
type InboxSummarizer interface {
	SummarizeInbox(ctx context.Context, request models.SummarizeInboxRequest) (*models.InboxDigest, error)
}

// PromptCompletionProvider defines a provider-neutral text completion boundary.
type PromptCompletionProvider interface {
	CompletePrompt(ctx context.Context, request models.PromptCompletionRequest) (string, error)
}

// AccountSyncer pulls remote mailboxes into the local message store.
type AccountSyncer interface {
	SyncAccounts(ctx context.Context, targets []models.SyncTarget) ([]*models.Message, error)
}

// MailboxSyncer synchronises every configured account into the local store and
// returns the resulting messages. It is the high-level capability the UI drives;
// the composition root binds it to the concrete accounts/config.
type MailboxSyncer interface {
	SyncAll(ctx context.Context) ([]*models.Message, error)
}

// MailWatcher waits for new mail to arrive on any account (IMAP IDLE), so
// the UI can sync when mail comes instead of on a timer. WaitForMail returns
// nil when new mail arrived and an error when watching is not possible.
type MailWatcher interface {
	WaitForMail(ctx context.Context) error
}

// RuleApplier files mail already in the store by filing rules — the same
// rules sync applies to new mail, run over what arrived before they existed.
type RuleApplier interface {
	ApplyRules(ctx context.Context, rules []models.MailRule, scope models.SearchCriteria, dryRun bool) (models.RuleReport, error)
}

// MailboxSeeder loads sample messages into the local store so the app can be
// explored without a real account.
type MailboxSeeder interface {
	SeedDemo(ctx context.Context) ([]*models.Message, error)
}

// MessageRepository defines the interface for message persistence
type MessageRepository interface {
	// GetByID retrieves a message by its ID
	GetByID(ctx context.Context, id string) (*models.Message, error)

	// List retrieves messages with optional filtering
	List(ctx context.Context, limit, offset int) ([]*models.Message, error)

	// Search searches messages based on criteria
	Search(ctx context.Context, criteria models.SearchCriteria) ([]*models.Message, error)

	// Count returns how many messages match the criteria, ignoring its Limit
	// and Offset. Callers use it to report mailbox totals without paging the
	// whole mailbox into memory.
	Count(ctx context.Context, criteria models.SearchCriteria) (int, error)

	// Save persists a message
	Save(ctx context.Context, message *models.Message) error

	// Delete removes a message
	Delete(ctx context.Context, id string) error

	// MarkAsRead marks a message as read
	MarkAsRead(ctx context.Context, id string) error

	// MarkAsSpam marks a message as spam
	MarkAsSpam(ctx context.Context, id string) error
}

// MessageService defines the interface for message business logic
type MessageService interface {
	// GetMessage retrieves a message by ID
	GetMessage(ctx context.Context, id string) (*models.Message, error)

	// ListMessages retrieves a list of messages
	ListMessages(ctx context.Context, limit, offset int) ([]*models.Message, error)

	// SearchMessages searches for messages
	SearchMessages(ctx context.Context, criteria models.SearchCriteria) ([]*models.Message, error)

	// CountMessages returns how many messages match the criteria, ignoring
	// pagination — the honest mailbox total behind a paged list.
	CountMessages(ctx context.Context, criteria models.SearchCriteria) (int, error)

	// ComposeMessage creates a new message draft
	ComposeMessage(ctx context.Context, request *models.CreateMessageRequest) (*models.Message, error)

	// SendMessage sends a message
	SendMessage(ctx context.Context, id string) error

	// DeleteMessage deletes a message
	DeleteMessage(ctx context.Context, id string) error

	// ReplyToMessage creates a reply to a message
	ReplyToMessage(ctx context.Context, messageID string, body string) (*models.Message, error)

	// ForwardMessage forwards a message
	ForwardMessage(ctx context.Context, messageID string, to []string) (*models.Message, error)

	ReplyAllToMessage(ctx context.Context, originalID string, body string) (*models.Message, error)
	UpdateDraft(ctx context.Context, id string, request *models.UpdateMessageRequest) (*models.Message, error)

	ToggleStar(ctx context.Context, id string) (*models.Message, error)
	// TogglePin pins a message to the top of its lists, or unpins it.
	TogglePin(ctx context.Context, id string) (*models.Message, error)
	MarkAsRead(ctx context.Context, id string) (*models.Message, error)
	// MarkAsUnread marks a message unread again, to come back to it.
	MarkAsUnread(ctx context.Context, id string) (*models.Message, error)
	ToggleDelete(ctx context.Context, id string) (*models.Message, error)
	// PushTrashMove propagates a locally trashed message to the IMAP server.
	// It is split from ToggleDelete so the (slow) network round-trip can run
	// outside the UI loop; it no-ops when the message is no longer trashed or
	// has no server copy.
	PushTrashMove(ctx context.Context, id string) (*models.Message, error)
	ArchiveMessage(ctx context.Context, id string) (*models.Message, error)
	MarkAsSpam(ctx context.Context, id string) (*models.Message, error)
	RestoreMessage(ctx context.Context, snapshot *models.Message) (*models.Message, error)
	AddLabel(ctx context.Context, id, label string) (*models.Message, error)

	// Unsubscribe leaves the mailing list a message came from, by the safest
	// way the list offers (see models.Unsubscribe.Method). A list that only
	// offers a web page is not acted on: the result carries the URL for the
	// user to open. from is the address an unsubscribe mail is sent from.
	Unsubscribe(ctx context.Context, id, from string) (models.UnsubscribeResult, error)

	// UnsubscribeVia leaves the list by one of the ways it offers
	// (models.Unsubscribe.Methods), for when the user picks another after the
	// first one failed.
	UnsubscribeVia(ctx context.Context, id, from string, method models.UnsubscribeMethod) (models.UnsubscribeResult, error)

	// RespondToInvitation answers the meeting invitation a message carries,
	// sending the iTIP reply to its organizer from the given address.
	RespondToInvitation(ctx context.Context, id, from string, response models.CalendarResponse) error

	// Snooze hides a message from the inbox until the given time;
	// WakeSnoozed brings back every message whose time has come.
	Snooze(ctx context.Context, id string, until time.Time) (*models.Message, error)
	WakeSnoozed(ctx context.Context, now time.Time) (int, error)

	// QueueMessage moves a draft to the outbox, to be sent at sendAt (now for
	// an ordinary send, which leaves a moment to undo it; later for a
	// scheduled one). CancelQueued turns it back into a draft. FlushOutbox
	// sends what is due, retrying failures with a growing delay.
	QueueMessage(ctx context.Context, id string, sendAt time.Time) (*models.Message, error)
	CancelQueued(ctx context.Context, id string) (*models.Message, error)
	FlushOutbox(ctx context.Context, now time.Time) (models.OutboxReport, error)

	// KnownAddresses lists the addresses mail has been exchanged with, most
	// used first, for completing recipients.
	KnownAddresses(ctx context.Context, limit int) ([]string, error)
	// DecryptMessage opens an encrypted message for reading. The plaintext is
	// returned, never stored.
	DecryptMessage(ctx context.Context, id string) (*models.Message, error)
}

// UnsubscribeClient performs a one-click unsubscribe (RFC 8058): a bare HTTPS
// POST to the list's URL, without cookies and without fetching or rendering
// any page (a moved endpoint gets the same POST again).
type UnsubscribeClient interface {
	OneClick(ctx context.Context, url string) error
}

// MessageCrypto checks, opens and protects OpenPGP and S/MIME mail with the
// local keyring. Key material never passes through it: signing and decrypting
// happen inside the keyring's own tools, which ask for passphrases themselves.
type MessageCrypto interface {
	// Verify checks a signature against the public keys the keyring holds.
	Verify(ctx context.Context, signed models.SignedPart) models.SignatureResult
	// Decrypt opens an encrypted message ("pgp" or "smime") for reading.
	Decrypt(ctx context.Context, kind string, ciphertext []byte) (models.DecryptedContent, error)
	// CanEncrypt reports whether every recipient has a valid encryption key
	// of the kind ("pgp" or "smime").
	CanEncrypt(ctx context.Context, kind string, recipients []string) bool
	// Sign makes a detached signature over data: armored OpenPGP, or a
	// binary (DER) CMS signature for S/MIME.
	Sign(ctx context.Context, kind, key string, data []byte) ([]byte, error)
	// Encrypt encrypts data to the recipients — armored OpenPGP, signed too
	// when signKey is set, or binary CMS enveloped data for S/MIME (sign
	// first, separately, to sign S/MIME).
	Encrypt(ctx context.Context, kind string, recipients []string, signKey string, data []byte) ([]byte, error)
}

// AgentService is what an AI agent may do with the mailbox, bounded by an
// AgentPolicy. Every read returns sanitized AgentMessages (mail is untrusted
// input); every call is recorded in the audit log. Decide is for humans only:
// adapters that face an agent (the MCP server) must never expose it.
type AgentService interface {
	Policy() models.AgentPolicy

	// Read tier.
	Search(ctx context.Context, query models.AgentQuery) ([]models.AgentMessage, error)
	Read(ctx context.Context, id string) (models.AgentMessage, error)
	Thread(ctx context.Context, id string) ([]models.AgentMessage, error)

	// Draft tier: an agent writes drafts labelled ai-draft and may edit only
	// those.
	CreateDraft(ctx context.Context, draft models.AgentDraft) (models.AgentMessage, error)
	UpdateDraft(ctx context.Context, id string, draft models.AgentDraft) (models.AgentMessage, error)

	// Organize tier: applied at once, or held as a proposal when the policy
	// says so. Unsubscribe is always a proposal.
	Organize(ctx context.Context, proposal models.Proposal) (models.Proposal, error)

	// Send tier: asks for an ai-draft to be sent; always a proposal.
	RequestSend(ctx context.Context, draftID, reason string) (models.Proposal, error)

	// Refused records a request refused before it reached any of the calls
	// above — a tool the policy switches off, a tool that does not exist,
	// arguments that do not validate — so the audit log shows what an agent
	// tried, not only what it was allowed to do.
	Refused(ctx context.Context, action, reason string)

	Proposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error)
	// Decide approves (applies) or rejects a pending proposal. Human only.
	Decide(ctx context.Context, id string, approve bool) (models.Proposal, error)
	Audit(ctx context.Context, limit int) ([]models.AuditEntry, error)
}

// AgentLedger stores what agents asked for and did: proposals awaiting a
// decision and the audit log.
type AgentLedger interface {
	SaveProposal(ctx context.Context, proposal models.Proposal) error
	GetProposal(ctx context.Context, id string) (*models.Proposal, error)
	// ListProposals returns proposals with the status (all when empty),
	// newest first.
	ListProposals(ctx context.Context, status models.ProposalStatus) ([]models.Proposal, error)
	AppendAudit(ctx context.Context, entry models.AuditEntry) error
	// ListAudit returns the most recent entries first.
	ListAudit(ctx context.Context, limit int) ([]models.AuditEntry, error)
}

// Triager runs one AI triage pass over new unread mail. Its only effects are
// pending proposals and ai-drafts, and it remembers what it considered, so the
// next pass looks only at mail that arrived since.
type Triager interface {
	Run(ctx context.Context) (models.TriageReport, error)
}

// IMAPRepository defines the interface for IMAP operations
type IMAPRepository interface {
	// Connect establishes a connection to the IMAP server
	Connect(ctx context.Context, host string, port int, username, password string, authType string, useTLS bool) error

	// Disconnect closes the IMAP connection
	Disconnect(ctx context.Context) error

	// Fetch retrieves messages from a mailbox
	Fetch(ctx context.Context, mailbox string, limit int) ([]*models.Message, error)

	// MoveToTrash moves a message (identified by its UID within mailbox) into the
	// server's trash mailbox and returns the trash mailbox name it resolved.
	MoveToTrash(ctx context.Context, mailbox string, uid uint32) (string, error)

	// IsConnected returns whether the connection is active
	IsConnected() bool
}

// SMTPRepository defines the interface for SMTP operations
type SMTPRepository interface {
	// Connect establishes a connection to the SMTP server
	Connect(ctx context.Context, host string, port int, username, password string, authType string, useTLS bool) error

	// Disconnect closes the SMTP connection
	Disconnect(ctx context.Context) error

	// Send sends an email message
	Send(ctx context.Context, message *models.Message) error

	// IsConnected returns whether the connection is active
	IsConnected() bool
}
