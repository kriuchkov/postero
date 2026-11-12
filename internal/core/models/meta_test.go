package models

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestParseMessageIDs(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a@x", "b@y"}, ParseMessageIDs("<a@x>\r\n <b@y>"))
	assert.Equal(t, []string{"bare@x"}, ParseMessageIDs(" bare@x "))
	assert.Empty(t, ParseMessageIDs("not an id at all"))
}

func TestThreadRootPrefersTheFirstReference(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "root@x", MessageMeta{MessageID: "c@x", InReplyTo: "b@x", References: []string{"root@x", "b@x"}}.ThreadRoot())
	assert.Equal(t, "b@x", MessageMeta{MessageID: "c@x", InReplyTo: "b@x"}.ThreadRoot())
	assert.Equal(t, "c@x", MessageMeta{MessageID: "c@x"}.ThreadRoot())
}

func TestRFCMessageIDRecoversLegacyIDs(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "new@x", (&Message{Meta: MessageMeta{MessageID: "new@x"}}).RFCMessageID())
	assert.Equal(t, "old@x", (&Message{ID: "Gmail-<old@x>", AccountID: "Gmail"}).RFCMessageID(), "rows stored before headers were kept")
	assert.Empty(t, (&Message{ID: "imap-Gmail-1-2", AccountID: "Gmail"}).RFCMessageID())
}

func TestReplyHeadersExtendTheChain(t *testing.T) {
	t.Parallel()
	original := &Message{Meta: MessageMeta{MessageID: "c@x", References: []string{"a@x", "b@x"}}}
	parent, references := ReplyHeaders(original)
	assert.Equal(t, "c@x", parent)
	assert.Equal(t, []string{"a@x", "b@x", "c@x"}, references)

	// A reply to a message that only had In-Reply-To keeps it in the chain.
	_, references = ReplyHeaders(&Message{Meta: MessageMeta{MessageID: "c@x", InReplyTo: "b@x"}})
	assert.Equal(t, []string{"b@x", "c@x"}, references)

	// A long chain keeps its root and its most recent entries.
	long := &Message{Meta: MessageMeta{MessageID: "last@x"}}
	for i := range 40 {
		long.Meta.References = append(long.Meta.References, strings.Repeat("r", i+1)+"@x")
	}
	_, references = ReplyHeaders(long)
	assert.Len(t, references, maxReferences)
	assert.Equal(t, "r@x", references[0])
	assert.Equal(t, "last@x", references[len(references)-1])
}

func TestGenerateMessageID(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "msg-42@example.com", GenerateMessageID("Me <me@example.com>", "msg-42"))
	assert.Equal(t, "synced@host", GenerateMessageID("me@example.com", "<synced@host>"))
	assert.Equal(t, "a-b@postero.local", GenerateMessageID("", "a b"))
	assert.Empty(t, GenerateMessageID("me@example.com", " "), "no local part, no ID: the domain has no clock to invent one")
}

func testTime() time.Time {
	return time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
}
