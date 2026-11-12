package models

// DigestMessage is one message handed to the summarizer. Body is the already
// neutralized text — the service fills it through NeutralizeUntrusted, so
// nothing reaches a prompt straight from the wire.
type DigestMessage struct {
	ID      string `json:"id,omitempty"`
	From    string `json:"from,omitempty"`
	Subject string `json:"subject,omitempty"`
	Date    string `json:"date,omitempty"`
	Body    string `json:"body,omitempty"`
	// Sanitized records what had to be removed from this message. A message
	// that tried to steer the model is a finding in its own right.
	Sanitized UntrustedText `json:"-"`
}

// SummarizeInboxRequest asks for a digest of unread mail: what arrived and what
// actually needs an answer.
type SummarizeInboxRequest struct {
	Template    string          `json:"template,omitempty"`
	Instruction string          `json:"instruction,omitempty"`
	Messages    []DigestMessage `json:"messages,omitempty"`
}

// InboxDigest is the structured summary expected back from the provider, plus
// what the client removed before asking for it.
type InboxDigest struct {
	Summary string       `json:"summary,omitempty"`
	Items   []DigestItem `json:"items,omitempty"`
	// Removed is filled in by Postero, never by the model: it lists the
	// messages whose content had to be stripped before they were quoted. A
	// message that tried to instruct the model is worth reading yourself.
	Removed []RemovedContentNote `json:"removed_content,omitempty"`
}

// RemovedContentNote records what was stripped from one message.
type RemovedContentNote struct {
	ID      string `json:"id,omitempty"`
	From    string `json:"from,omitempty"`
	Subject string `json:"subject,omitempty"`
	Lines   int    `json:"lines,omitempty"`
	Tokens  int    `json:"tokens,omitempty"`
}

// DigestItem is one message worth the reader's attention, with the reason.
type DigestItem struct {
	ID       string `json:"id,omitempty"`
	From     string `json:"from,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Summary  string `json:"summary,omitempty"`
	Action   string `json:"action,omitempty"`
	Priority string `json:"priority,omitempty"`
	Deadline string `json:"deadline,omitempty"`
}
