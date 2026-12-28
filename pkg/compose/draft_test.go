package compose

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestBuildReplyReplyAllDedupesSelf(t *testing.T) {
	message := &models.Message{
		ID:      "msg-1",
		Subject: "Status Update",
		From:    "Alice <alice@example.com>",
		To:      []string{"me@example.com", "Bob <bob@example.com>"},
		Cc:      []string{"carol@example.com", "me@example.com"},
		Body:    "hello\nworld",
		Date:    time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC),
	}

	draft := BuildReply(message, ReplyOptions{ReplyAll: true, Self: []string{"me@example.com"}})

	assert.Equal(t, []string{"Alice <alice@example.com>", "Bob <bob@example.com>"}, draft.To)
	assert.Equal(t, []string{"<carol@example.com>"}, draft.Cc)
	assert.Equal(t, "Re: Status Update", draft.Subject)
	assert.Contains(t, draft.Body, "On Fri, 20 Mar 2026 10:00:00 +0000, Alice <alice@example.com> wrote:")
	assert.Contains(t, draft.Body, "> hello")
	assert.Contains(t, draft.Body, "> world")
}

func TestBuildReplyAppendsQuotedOriginalWhenBodyProvided(t *testing.T) {
	message := &models.Message{
		ID:      "msg-2",
		Subject: "Question",
		From:    "Alice <alice@example.com>",
		Body:    "hello\nworld",
		Date:    time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC),
	}

	draft := BuildReply(message, ReplyOptions{Body: "Thanks for the update."})

	assert.Contains(t, draft.Body, "Thanks for the update.\n\nOn Fri, 20 Mar 2026 10:00:00 +0000, Alice <alice@example.com> wrote:")
	assert.Contains(t, draft.Body, "> hello")
	assert.Contains(t, draft.Body, "> world")
}

func TestBuildReplyQuotesReadableTextNotRawHTML(t *testing.T) {
	message := &models.Message{
		ID:      "msg-html",
		Subject: "Invoice",
		From:    "Billing <billing@example.com>",
		Body:    `<!DOCTYPE html><html><head><style>p{color:red}</style></head><body><h1>Invoice</h1><p>Amount <b>1234</b></p></body></html>`,
		Date:    time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC),
	}

	draft := BuildReply(message, ReplyOptions{})

	// The quote must be readable text, never raw HTML tags or CSS.
	assert.NotContains(t, draft.Body, "<html")
	assert.NotContains(t, draft.Body, "<p>")
	assert.NotContains(t, draft.Body, "color:red")
	assert.Contains(t, draft.Body, "> # Invoice")
	assert.Contains(t, draft.Body, "**1234**")
}

func TestBuildReplyFallsBackToHTMLFieldWhenBodyEmpty(t *testing.T) {
	message := &models.Message{
		From: "a@example.com",
		HTML: "<p>Hello <b>world</b></p>",
		Date: time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC),
	}

	draft := BuildReply(message, ReplyOptions{})

	assert.NotContains(t, draft.Body, "<p>")
	assert.Contains(t, draft.Body, "> Hello **world**")
}

func TestBuildForwardPrefixesSubjectOnce(t *testing.T) {
	message := &models.Message{Subject: "Fwd: Existing", Body: "payload"}

	draft := BuildForward(message, []string{"user@example.com"}, "")

	assert.Equal(t, "Fwd: Existing", draft.Subject)
	assert.Equal(t, []string{"<user@example.com>"}, draft.To)
	assert.Contains(t, draft.Body, "Forwarded message")
	assert.Contains(t, draft.Body, "payload")
}

func TestBuildReplyThreadsTheReply(t *testing.T) {
	t.Parallel()
	original := &models.Message{
		ID: "Gmail-<b@x>", AccountID: "Gmail", ThreadID: "Gmail-<a@x>", From: "a@example.com", Subject: "Plan",
		Meta: models.MessageMeta{MessageID: "b@x", References: []string{"a@x"}},
	}
	draft := BuildReply(original, ReplyOptions{})
	assert.Equal(t, "b@x", draft.InReplyTo)
	assert.Equal(t, []string{"a@x", "b@x"}, draft.References)
	assert.Equal(t, "Gmail-<a@x>", draft.ThreadID)
	assert.Equal(t, models.MessageMeta{InReplyTo: "b@x", References: []string{"a@x", "b@x"}}, draft.Meta())
}

func TestBuildReplyGoesToReplyTo(t *testing.T) {
	message := &models.Message{
		ID:      "msg-list",
		Subject: "Release notes",
		From:    "Alice <alice@example.com>",
		To:      []string{"dev@lists.example.org", "me@example.com"},
		Cc:      []string{"bob@example.com"},
		Meta:    models.MessageMeta{ReplyTo: []string{"Dev list <dev@lists.example.org>"}},
	}

	reply := BuildReply(message, ReplyOptions{Self: []string{"me@example.com"}})
	assert.Equal(t, []string{"Dev list <dev@lists.example.org>"}, reply.To)
	assert.Empty(t, reply.Cc)

	// Reply all answers everyone the message went to, with Reply-To in the
	// sender's place: the list once, never the sender's own address.
	all := BuildReply(message, ReplyOptions{ReplyAll: true, Self: []string{"me@example.com"}})
	assert.Equal(t, []string{"Dev list <dev@lists.example.org>"}, all.To)
	assert.Equal(t, []string{"<bob@example.com>"}, all.Cc)

	// The quote still names who wrote it.
	assert.Contains(t, reply.Body, "Alice <alice@example.com> wrote:")
}

func TestBuildReplyWithoutReplyToGoesToTheSender(t *testing.T) {
	message := &models.Message{
		From: "Alice <alice@example.com>",
		Meta: models.MessageMeta{ReplyTo: []string{"  "}},
	}
	assert.Equal(t, []string{"Alice <alice@example.com>"}, BuildReply(message, ReplyOptions{}).To)
}

func TestBuildForwardLeavesOutMissingHeaders(t *testing.T) {
	message := &models.Message{ID: "m", From: "a@example.com", To: []string{"me@example.com"}, Subject: "Plan", Body: "payload"}

	assert.Equal(t, "---------- Forwarded message ----------\nFrom: a@example.com\nSubject: Plan\nTo: me@example.com\n\npayload",
		BuildForward(message, nil, "").Body)

	message.Cc = []string{"boss@example.com"}
	assert.Contains(t, BuildForward(message, nil, "").Body, "To: me@example.com\nCc: boss@example.com\n\npayload")
}
