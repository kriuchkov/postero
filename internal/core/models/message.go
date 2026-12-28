package models

import (
	"strings"
	"time"
)

// DemoAccountName labels demo messages so they are recognisable and never collide
// with a real account. DemoAccountEmail is the placeholder sender for demo mode.
// They live in the domain so both the seeder and the UI share one identity.
const (
	DemoAccountName  = "demo"
	DemoAccountEmail = "you@postero.demo"
)

// Message represents an email message in the system
type Message struct {
	ID        string       `json:"id,omitempty"`
	AccountID string       `json:"account_id,omitempty"`
	Subject   string       `json:"subject,omitempty"`
	From      string       `json:"from,omitempty"`
	To        []string     `json:"to,omitempty"`
	Cc        []string     `json:"cc,omitempty"`
	Bcc       []string     `json:"bcc,omitempty"`
	Body      string       `json:"body,omitempty"`
	HTML      string       `json:"html,omitempty"`
	Date      time.Time    `json:"date,omitzero"`
	Flags     MessageFlags `json:"flags,omitzero"`
	// UID and Mailbox locate the message on the IMAP server (UID is only unique
	// within one mailbox), so local actions can be pushed back to it. UID 0 means
	// the message has no server copy (drafts, demo mail, pre-UID rows).
	UID       uint32   `json:"uid,omitempty"`
	Mailbox   string   `json:"mailbox,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	ThreadID  string   `json:"thread_id,omitempty"`
	IsRead    bool     `json:"is_read,omitempty"`
	IsSpam    bool     `json:"is_spam,omitempty"`
	IsDraft   bool     `json:"is_draft,omitempty"`
	IsStarred bool     `json:"is_starred,omitempty"`
	// IsPinned keeps the message at the top of the lists it is in. It is
	// local: IMAP has no such flag, so a sync never sets or clears it.
	IsPinned    bool          `json:"is_pinned,omitempty"`
	IsDeleted   bool          `json:"is_deleted,omitempty"`
	Size        int64         `json:"size,omitempty"`
	Attachments []*Attachment `json:"attachments,omitempty"`
	// AttachmentSummary describes the attachments of a message loaded without
	// their blobs (a list or search row): names, sizes and types only. It is
	// read-only and never persisted. A non-nil Attachments means the blobs are
	// loaded, so this summary must never be copied into Attachments.
	AttachmentSummary []AttachmentInfo `json:"-"`
	// Meta holds what the headers say beyond the envelope (threading, sender
	// authentication, unsubscribe, invitations) and local scheduling state.
	Meta MessageMeta `json:"meta,omitzero"`
	// Signed carries a signed message's signature from the fetch to its
	// verification. It is transient: never stored, never serialized.
	Signed *SignedPart `json:"-"`
}

// MessageFlags represents IMAP message flags
type MessageFlags struct {
	Seen     bool `json:"seen,omitempty"`
	Answered bool `json:"answered,omitempty"`
	Flagged  bool `json:"flagged,omitempty"`
	Draft    bool `json:"draft,omitempty"`
	Deleted  bool `json:"deleted,omitempty"`
	Junk     bool `json:"junk,omitempty"`
}

// Attachment represents an email attachment
type Attachment struct {
	Filename string `json:"filename,omitempty"`
	Size     int64  `json:"size,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Data     []byte `json:"data,omitempty"`
	// ContentID is the part's Content-ID (without angle brackets), which an
	// HTML body references as "cid:<ContentID>".
	ContentID string `json:"content_id,omitempty"`
	// Inline marks a part embedded in the body (an image the HTML shows)
	// rather than a file attached to the message.
	Inline bool `json:"inline,omitempty"`
}

// AttachmentInfo is what a list row knows about one attachment: everything
// but its data.
type AttachmentInfo struct {
	Filename string
	Size     int64
	MimeType string
	Inline   bool
}

// SummarizeAttachments describes attachments without their data. It returns
// nil for no attachments.
func SummarizeAttachments(attachments []*Attachment) []AttachmentInfo {
	if len(attachments) == 0 {
		return nil
	}
	out := make([]AttachmentInfo, 0, len(attachments))
	for _, attachment := range attachments {
		if attachment == nil {
			continue
		}
		out = append(out, AttachmentInfo{
			Filename: attachment.Filename,
			Size:     attachment.Size,
			MimeType: attachment.MimeType,
			Inline:   attachment.Inline,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MaxAttachmentBytes is the most a message's attachments may come to: what
// the common mail servers accept (Gmail, Outlook and most hosts take 20–25 MB
// a message). A larger message is refused before it is sent, not by the
// server after it.
const MaxAttachmentBytes = 25 << 20

// AttachmentBytes is the size of the attachments' data together.
func AttachmentBytes(attachments []*Attachment) int64 {
	var total int64
	for _, attachment := range attachments {
		if attachment != nil {
			total += int64(len(attachment.Data))
		}
	}
	return total
}

// HasRecipients reports whether a message has anybody to go to: a non-blank
// to, cc or bcc address.
func HasRecipients(message *Message) bool {
	for _, list := range [][]string{message.To, message.Cc, message.Bcc} {
		for _, address := range list {
			if strings.TrimSpace(address) != "" {
				return true
			}
		}
	}
	return false
}

// Account represents an email account configuration
type Account struct {
	ID       string
	Name     string
	Email    string
	IMAPHost string
	IMAPPort int
	SMTPHost string
	SMTPPort int
	Username string
	Password string
	UseTLS   bool
}
