package models

import (
	"net/mail"
	"regexp"
	"strings"
	"time"
)

// MessageMeta is what a message's headers say beyond the envelope — how it
// threads, who vouches for the sender, how to leave the list, what event it
// carries — plus the local-only scheduling state of snoozed and queued mail.
type MessageMeta struct {
	// MessageID is the RFC 5322 Message-ID, without angle brackets.
	MessageID string `json:"message_id,omitempty"`
	// InReplyTo and References place the message in its conversation, as
	// Message-IDs without angle brackets, oldest reference first.
	InReplyTo  string   `json:"in_reply_to,omitempty"`
	References []string `json:"references,omitempty"`
	// ReplyTo is the Reply-To header, when the sender set one.
	ReplyTo []string `json:"reply_to,omitempty"`

	Auth        *AuthResults   `json:"auth,omitempty"`
	Unsubscribe *Unsubscribe   `json:"unsubscribe,omitempty"`
	Calendar    *CalendarEvent `json:"calendar,omitempty"`
	Crypto      *CryptoStatus  `json:"crypto,omitempty"`

	// SnoozedUntil is when a snoozed message returns to the inbox.
	SnoozedUntil time.Time `json:"snoozed_until,omitzero"`
	// SendAt, SendAttempts and SendError track a message in the outbox: when
	// it is due, how often sending failed, and the last failure.
	SendAt       time.Time `json:"send_at,omitzero"`
	SendAttempts int       `json:"send_attempts,omitempty"`
	SendError    string    `json:"send_error,omitempty"`
	// TrashPending marks a message trashed here whose move to the server's
	// trash has not happened yet (it runs, or it failed); the next sync of its
	// account moves it.
	TrashPending bool `json:"trash_pending,omitempty"`
	// ServerFlags is what the server said of the read and starred flags at
	// the last fetch, so a sync tells a change made here (kept) from one
	// made on another client since (taken). Nil for mail never fetched.
	ServerFlags *ServerFlags `json:"server_flags,omitempty"`
}

// ServerFlags are the flags a server reported for a message.
type ServerFlags struct {
	Seen    bool `json:"seen"`
	Flagged bool `json:"flagged"`
}

// Clone returns a deep copy.
func (m MessageMeta) Clone() MessageMeta {
	clone := m
	clone.References = append([]string(nil), m.References...)
	clone.ReplyTo = append([]string(nil), m.ReplyTo...)
	if m.Auth != nil {
		auth := *m.Auth
		clone.Auth = &auth
	}
	if m.Unsubscribe != nil {
		unsubscribe := *m.Unsubscribe
		clone.Unsubscribe = &unsubscribe
	}
	if m.Calendar != nil {
		event := *m.Calendar
		event.Attendees = append([]string(nil), m.Calendar.Attendees...)
		clone.Calendar = &event
	}
	if m.Crypto != nil {
		crypto := *m.Crypto
		clone.Crypto = &crypto
	}
	if m.ServerFlags != nil {
		flags := *m.ServerFlags
		clone.ServerFlags = &flags
	}
	return clone
}

// maxReferences bounds the References header of a reply. RFC 5322 suggests
// trimming long chains; the first (root) and the most recent entries matter.
const maxReferences = 20

var messageIDPattern = regexp.MustCompile(`<([^<>\s]+)>`)

// NormalizeMessageID strips the angle brackets and surrounding space of a
// Message-ID ("<a@b>" → "a@b").
func NormalizeMessageID(id string) string {
	return strings.Trim(strings.TrimSpace(id), "<>")
}

// ParseMessageIDs extracts the Message-IDs of a References or In-Reply-To
// header value, in order, without angle brackets.
func ParseMessageIDs(value string) []string {
	var ids []string
	for _, match := range messageIDPattern.FindAllStringSubmatch(value, -1) {
		ids = append(ids, match[1])
	}
	if len(ids) == 0 {
		if id := NormalizeMessageID(value); id != "" && !strings.ContainsAny(id, " \t") {
			ids = append(ids, id)
		}
	}
	return ids
}

// ThreadRoot is the Message-ID a conversation is filed under: the first
// reference (the message that started it), else the one it replies to, else
// the message itself.
func (m MessageMeta) ThreadRoot() string {
	switch {
	case len(m.References) > 0:
		return m.References[0]
	case m.InReplyTo != "":
		return m.InReplyTo
	default:
		return m.MessageID
	}
}

// RFCMessageID is the message's RFC Message-ID without angle brackets. Mail
// stored before headers were kept carries it only inside its ID
// ("<account>-<id@host>"), so it is recovered from there.
func (m *Message) RFCMessageID() string {
	if m == nil {
		return ""
	}
	if m.Meta.MessageID != "" {
		return m.Meta.MessageID
	}
	id := strings.TrimPrefix(m.ID, m.AccountID+"-")
	if strings.HasPrefix(id, "<") && strings.HasSuffix(id, ">") && strings.Contains(id, "@") {
		return NormalizeMessageID(id)
	}
	return ""
}

// ReplyHeaders are the threading headers of a reply to original: it answers
// the original's Message-ID and carries its reference chain forward.
func ReplyHeaders(original *Message) (string, []string) {
	parent := original.RFCMessageID()
	references := append([]string(nil), original.Meta.References...)
	if len(references) == 0 && original.Meta.InReplyTo != "" {
		references = append(references, original.Meta.InReplyTo)
	}
	if parent != "" {
		references = append(references, parent)
	}
	if len(references) > maxReferences {
		references = append(references[:1], references[len(references)-maxReferences+1:]...)
	}
	return parent, references
}

// GenerateMessageID makes a Message-ID (without angle brackets) for mail sent
// from this client: the local ID at the sender's domain, so a synced copy of
// the sent message keeps the same identity. An empty local ID gives "".
func GenerateMessageID(from, localID string) string {
	domain := "postero.local"
	if address, err := mail.ParseAddress(from); err == nil {
		if at := strings.LastIndex(address.Address, "@"); at >= 0 && at < len(address.Address)-1 {
			domain = address.Address[at+1:]
		}
	}
	local := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\r' || r == '\n' {
			return '-'
		}
		return r
	}, NormalizeMessageID(localID))
	if local == "" {
		return "" // the caller supplies a unique local part; the domain keeps no clock
	}
	if strings.Contains(local, "@") {
		return local // already a full msg-id (e.g. inherited from a synced draft)
	}
	return local + "@" + domain
}
