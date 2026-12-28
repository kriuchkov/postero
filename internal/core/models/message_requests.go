package models

import "time"

// CreateMessageRequest contains fields required to create a new draft.
type CreateMessageRequest struct {
	AccountID   string        `json:"account_id,omitempty"`
	From        string        `json:"from,omitempty"`
	Subject     string        `json:"subject"`
	To          []string      `json:"to"`
	Cc          []string      `json:"cc,omitempty"`
	Bcc         []string      `json:"bcc,omitempty"`
	Body        string        `json:"body"`
	HTML        string        `json:"html,omitempty"`
	Labels      []string      `json:"labels,omitempty"`
	Attachments []*Attachment `json:"attachments,omitempty"`
	// ThreadID and Meta carry a reply's place in its conversation (and its
	// In-Reply-To/References headers) from the draft to the sent message.
	ThreadID string      `json:"thread_id,omitempty"`
	Meta     MessageMeta `json:"meta,omitzero"`
}

// UpdateMessageRequest contains fields that may be updated on an existing draft.
type UpdateMessageRequest struct {
	AccountID *string   `json:"account_id,omitempty"`
	From      *string   `json:"from,omitempty"`
	Subject   *string   `json:"subject"`
	To        *[]string `json:"to"`
	Cc        *[]string `json:"cc"`
	Bcc       *[]string `json:"bcc"`
	Body      *string   `json:"body"`
	// Attachments, when set, replace the draft's files (an empty list
	// removes them all); nil keeps the files it has.
	Attachments *[]*Attachment `json:"attachments,omitempty"`
}

// SearchCriteria represents message search parameters.
type SearchCriteria struct {
	Query     string
	Subject   string
	From      string
	To        string
	Body      string
	Since     *time.Time
	Before    *time.Time
	IsRead    *bool
	IsSpam    *bool
	IsDraft   *bool
	IsStarred *bool
	IsDeleted *bool
	AccountID string
	// ThreadID limits the result to one conversation.
	ThreadID string
	Labels   []string
	// PinnedFirst lists pinned messages ahead of the rest, each group newest
	// first. It orders the result and filters nothing.
	PinnedFirst bool
	Limit       int
	Offset      int
}
