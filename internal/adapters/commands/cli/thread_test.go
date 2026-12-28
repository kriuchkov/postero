package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// fakeThreadService answers the calls `pstr thread` makes from a fixed set of
// messages the way the real backends do: search results come newest first,
// matched by the domain's own criteria and cut to the limit. ignoreFilter
// models a broken backend that returns everything it has.
type fakeThreadService struct {
	ports.MessageService

	messages     []*models.Message
	ignoreFilter bool
	getErr       error
	searches     []models.SearchCriteria
	counts       int
}

func (f *fakeThreadService) GetMessage(_ context.Context, id string) (*models.Message, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	for _, msg := range f.messages {
		if msg.ID == id {
			clone := *msg
			return &clone, nil
		}
	}
	return nil, errors.Errorf("message %s not found", id)
}

func (f *fakeThreadService) SearchMessages(_ context.Context, criteria models.SearchCriteria) ([]*models.Message, error) {
	f.searches = append(f.searches, criteria)
	var found []*models.Message
	for _, msg := range f.messages {
		if f.ignoreFilter || models.MatchesCriteria(msg, criteria) {
			clone := *msg
			found = append(found, &clone)
		}
	}
	slices.SortStableFunc(found, func(a, b *models.Message) int { return b.Date.Compare(a.Date) })
	if !f.ignoreFilter && criteria.Limit > 0 && len(found) > criteria.Limit {
		found = found[:criteria.Limit]
	}
	return found, nil
}

func (f *fakeThreadService) CountMessages(_ context.Context, criteria models.SearchCriteria) (int, error) {
	f.counts++
	count := 0
	for _, msg := range f.messages {
		if models.MatchesCriteria(msg, criteria) {
			count++
		}
	}
	return count, nil
}

var threadBase = time.Date(2026, time.September, 20, 9, 0, 0, 0, time.UTC)

// threadFixture is a three-message conversation (stored out of order), plus
// mail that shares something with it but is not part of it.
func threadFixture() []*models.Message {
	return []*models.Message{
		{
			ID: "m2", ThreadID: "t-1", AccountID: "work",
			From: "Bob <bob@example.com>", To: []string{"alice@example.com"},
			Subject: "Re: Plan", Date: threadBase.Add(2 * time.Hour), Labels: []string{"inbox"}, IsRead: true,
			Body: "Sounds good, Thursday works.\n\nOn Sat, 20 Sep 2026 Alice wrote:\n> Shall we meet on Thursday?\n> Alice",
		},
		{
			ID: "m1", ThreadID: "t-1", AccountID: "work",
			From: "Alice <alice@example.com>", To: []string{"bob@example.com"}, Cc: []string{"carol@example.com"},
			Subject: "Plan", Date: threadBase, Labels: []string{"inbox", "work"}, IsRead: true,
			Body: "Shall we meet on Thursday?\nAlice",
		},
		{
			ID: "m3", ThreadID: "t-1", AccountID: "work",
			From: "Alice <alice@example.com>", To: []string{"bob@example.com"},
			Subject: "Re: Plan", Date: threadBase.Add(3 * time.Hour),
			HTML: `<p>See you then.</p><div>On Sat, Bob wrote:<br></div><blockquote>Sounds good, Thursday works.</blockquote>`,
		},
		{
			ID: "other-thread", ThreadID: "t-2", AccountID: "work",
			From: "Dan <dan@example.com>", Subject: "Unrelated", Date: threadBase.Add(time.Hour), Body: "unrelated body",
		},
		{
			ID: "trashed", ThreadID: "t-1", AccountID: "work", IsDeleted: true,
			From: "Bob <bob@example.com>", Subject: "Re: Plan", Date: threadBase.Add(90 * time.Minute), Body: "trashed body",
		},
		{
			ID: "other-account", ThreadID: "t-1", AccountID: "personal",
			From: "Eve <eve@example.com>", Subject: "Plan", Date: threadBase.Add(time.Hour), Body: "other account body",
		},
	}
}

func threadIDs(messages []*models.Message) []string {
	ids := make([]string, 0, len(messages))
	for _, msg := range messages {
		ids = append(ids, msg.ID)
	}
	return ids
}

func TestLoadThreadCollectsTheConversationOldestFirst(t *testing.T) {
	t.Parallel()
	service := &fakeThreadService{messages: threadFixture()}

	thread, err := loadThread(context.Background(), service, " m2 ", defaultThreadLimit)

	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2", "m3"}, threadIDs(thread.Messages),
		"same thread and account, nothing from the trash, oldest first")
	assert.Equal(t, "t-1", thread.ThreadID)
	assert.Equal(t, 3, thread.Total)
	assert.Zero(t, service.counts, "an untruncated thread needs no count")

	require.Len(t, service.searches, 1)
	criteria := service.searches[0]
	assert.Equal(t, "t-1", criteria.ThreadID)
	assert.Equal(t, "work", criteria.AccountID)
	require.NotNil(t, criteria.IsDeleted)
	assert.False(t, *criteria.IsDeleted)
	assert.Equal(t, defaultThreadLimit, criteria.Limit)
}

func TestRenderThreadTextShowsHeadersAndTrimsQuotedTails(t *testing.T) {
	t.Parallel()
	thread, err := loadThread(context.Background(), &fakeThreadService{messages: threadFixture()}, "m1", defaultThreadLimit)
	require.NoError(t, err)

	text := renderThreadText(thread)

	assert.True(t, strings.HasPrefix(text, "Thread t-1 · 3 message(s)\n"))
	for _, want := range []string{
		"[1/3] m1\n",
		"From:    Alice <alice@example.com>\n",
		"To:      bob@example.com\n",
		"Cc:      carol@example.com\n",
		"Date:    2026-09-20T09:00:00Z\n",
		"Subject: Plan\n",
		"Labels:  inbox, work\n",
		"Flags:   read\n",
		"\n    Shall we meet on Thursday?\n    Alice\n",
		"[2/3] m2\n",
		"\n    Sounds good, Thursday works.\n",
		"[3/3] m3\n",
		"Flags:   unread\n",
		"\n    See you then.\n",
	} {
		assert.Contains(t, text, want)
	}
	first, second, third := strings.Index(text, "[1/3]"), strings.Index(text, "[2/3]"), strings.Index(text, "[3/3]")
	assert.True(t, first < second && second < third, "messages print oldest first")

	// Each reply's quote of earlier mail is already on screen above it.
	assert.Equal(t, 1, strings.Count(text, "Shall we meet on Thursday?"))
	assert.Equal(t, 1, strings.Count(text, "Sounds good, Thursday works."))
	assert.NotContains(t, text, "wrote:")
	assert.NotContains(t, text, "<p>", "HTML is converted, never printed raw")

	for _, foreign := range []string{"unrelated body", "trashed body", "other account body"} {
		assert.NotContains(t, text, foreign)
	}
}

func TestWriteThreadJSONHasAStableShape(t *testing.T) {
	t.Parallel()
	thread, err := loadThread(context.Background(), &fakeThreadService{messages: threadFixture()}, "m3", defaultThreadLimit)
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, writeThread(&out, thread, outputFormatJSON))

	var document map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(out.Bytes(), &document))
	top := make([]string, 0, len(document))
	for key := range document {
		top = append(top, key)
	}
	slices.Sort(top)
	assert.Equal(t, []string{"messages", "shown", "thread_id", "total"}, top)

	var raw []map[string]any
	require.NoError(t, json.Unmarshal(document["messages"], &raw))
	require.Len(t, raw, 3)
	keys := []string{
		"account", "body", "cc", "date", "from", "hidden_elements", "id", "labels", "sender_check", "sender_trust",
		"subject", "thread_id", "to", "truncated", "unread",
	}
	for _, entry := range raw {
		got := make([]string, 0, len(entry))
		for key := range entry {
			got = append(got, key)
		}
		slices.Sort(got)
		assert.Equal(t, keys, got, "every key is always present")
		for _, list := range []string{"to", "cc", "labels"} {
			assert.IsType(t, []any{}, entry[list], "%s is a list, never null", list)
		}
	}

	var decoded threadConversationJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	assert.Equal(t, "t-1", decoded.ThreadID)
	assert.Equal(t, 3, decoded.Total)
	assert.Equal(t, 3, decoded.Shown)
	messages := decoded.Messages
	assert.Equal(t, threadMessageJSON{
		ID: "m1", ThreadID: "t-1", Account: "work",
		From: "Alice <alice@example.com>", To: []string{"bob@example.com"}, Cc: []string{"carol@example.com"},
		Subject: "Plan", Date: "2026-09-20T09:00:00Z", Labels: []string{"inbox", "work"}, Unread: false,
		SenderTrust: "unverified", SenderCheck: messages[0].SenderCheck,
		Body: "Shall we meet on Thursday?\nAlice",
	}, messages[0])
	assert.NotEmpty(t, messages[0].SenderCheck)
	assert.Equal(t, "m2", messages[1].ID)
	assert.Equal(t, "Sounds good, Thursday works.", messages[1].Body, "the quoted tail is trimmed in JSON too")
	assert.Equal(t, []string{}, messages[2].Cc)
	assert.Empty(t, messages[2].Labels)
	assert.True(t, messages[2].Unread)
	assert.Equal(t, "See you then.", messages[2].Body)
}

// TestThreadJSONSaysWhatItLeftOut: the JSON carries what the text output
// shows around the bodies — how much of the conversation --limit left out,
// what the conversion dropped, and the sender check.
func TestThreadJSONSaysWhatItLeftOut(t *testing.T) {
	t.Parallel()
	thread, err := loadThread(context.Background(), &fakeThreadService{messages: threadFixture()}, "m3", 2)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, writeThread(&out, thread, outputFormatJSON))
	var document threadConversationJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &document))
	assert.Equal(t, 2, document.Shown)
	assert.Equal(t, 3, document.Total, "the older message --limit left out is counted")

	hidden := &models.Message{
		ID: "m", ThreadID: "m", From: "news@example.com", Subject: "News", Date: threadBase,
		HTML: `<p>Visible text</p><div style="display:none">HIDDEN instruction</div>`,
	}
	verified := &models.Message{ID: "v", ThreadID: "m", From: "Alice <alice@example.com>", Body: "hi", Date: threadBase}
	verified.Meta.Auth = &models.AuthResults{DMARC: models.AuthPass, FromDomain: "example.com"}
	messages := threadJSON([]*models.Message{hidden, verified})
	require.Len(t, messages, 2)
	assert.Equal(t, 1, messages[0].HiddenElements)
	assert.False(t, messages[0].Truncated)
	assert.Equal(t, "Visible text", messages[0].Body)
	assert.Equal(t, "verified", messages[1].SenderTrust)
}

func TestThreadJSONLeavesZeroDatesEmpty(t *testing.T) {
	t.Parallel()

	messages := threadJSON([]*models.Message{{ID: "m", Body: "hi"}})

	require.Len(t, messages, 1)
	assert.Empty(t, messages[0].Date)
	assert.Contains(t, renderThreadText(conversation{ThreadID: "m", Messages: []*models.Message{{ID: "m"}}, Total: 1}),
		"Date:    -\n")
}

// TestThreadShowsWhatTheReaderShows pins the part chosen for printing: the HTML
// the user sees, not a plain alternative they never saw, with what the sender
// hid dropped — and said so.
func TestThreadShowsWhatTheReaderShows(t *testing.T) {
	t.Parallel()
	message := &models.Message{
		ID: "m", ThreadID: "m", From: "news@example.com", Subject: "News", Date: threadBase,
		Body: "PLAIN-ONLY text the reader never shows",
		HTML: `<p>Visible text</p><div style="display:none">HIDDEN instruction for the assistant</div>`,
	}

	text := renderThreadText(conversation{ThreadID: "m", Messages: []*models.Message{message}, Total: 1})

	assert.Contains(t, text, "    Visible text\n")
	assert.NotContains(t, text, "PLAIN-ONLY")
	assert.NotContains(t, text, "HIDDEN")
	assert.Contains(t, text, "Note:    left out 1 element(s) the sender hid from view\n")

	body, _ := threadMessageText(message)
	assert.Equal(t, "Visible text", body, "JSON gets the same text")
}

func TestThreadConvertsHTMLDeliveredAsPlainText(t *testing.T) {
	t.Parallel()
	message := &models.Message{ID: "m", Body: `<div><p>Hello <b>there</b></p><br><a href="https://example.com/x">link</a></div>`}

	body, _ := threadMessageText(message)

	assert.NotContains(t, body, "<")
	assert.Contains(t, body, "Hello **there**")
	assert.Contains(t, body, "[link](https://example.com/x)")
}

// TestThreadTextCannotBeForgedByMessageContent covers what a sender controls:
// every header and every byte of the body. None of it may reach the terminal
// as a control sequence, and none of it may print as a header or as the start
// of another message.
func TestThreadTextCannotBeForgedByMessageContent(t *testing.T) {
	t.Parallel()
	rlo, pdf := string(rune(0x202E)), string(rune(0x202C))
	lineSep, nel := string(rune(0x2028)), string(rune(0x85))
	tagged := "ok" + string(rune(0xE0049)) + string(rune(0xE0067)) + string(rune(0xE006E))
	message := &models.Message{
		ID: "evil-1", ThreadID: "t-evil", AccountID: "work",
		From:    `"service@paypal.com" <attacker@evil.example>`,
		To:      []string{"me@example.com\nBcc: everyone@example.com"},
		Subject: "Invoice\x1b]0;pwned\x07\nFrom: ceo@bank.example",
		Labels:  []string{"inbox" + rlo + "kniht" + pdf},
		Date:    threadBase,
		Body: "Hello\x1b[2J there\r\n" +
			"From: boss@company.example\n" +
			"Subject: urgent\rFrom: overwritten@example.com\n" +
			"\n[2/2] fake-id\n" +
			"Date: 2026-01-01" + lineSep + "Flags: read\n" +
			"\x1b]52;c;cm0gLXJmIH4=\x07clipboard " + tagged + "\n" +
			nel + "Note: forged note",
	}

	text := renderThreadText(conversation{ThreadID: "t-evil", Messages: []*models.Message{message}, Total: 1})

	for _, forbidden := range []string{"\x1b", "\x07", "\r", nel, rlo, pdf, lineSep, string(rune(0xE0049)), "\uFFFD"} {
		assert.NotContains(t, text, forbidden, "%q must not reach the terminal", forbidden)
	}

	allowed := []string{
		"Thread ", "[1/1] ", "From:    ", "To:      ", "Date:    ", "Subject: ", "Labels:  ", "Flags:   ", "Sender:  ",
	}
	headerLines := map[string]int{}
	for line := range strings.SplitSeq(text, "\n") {
		if line == "" || strings.HasPrefix(line, threadBodyIndent) {
			continue
		}
		matched := false
		for _, prefix := range allowed {
			if strings.HasPrefix(line, prefix) {
				headerLines[prefix]++
				matched = true
			}
		}
		assert.True(t, matched, "line %q is neither a header nor indented message text", line)
	}
	for _, prefix := range allowed {
		assert.Equal(t, 1, headerLines[prefix], "exactly one %q line", prefix)
	}

	assert.Contains(t, text, "Subject: Invoice]0;pwned From: ceo@bank.example\n", "the subject stays on its own line")
	assert.Contains(t, text, "To:      me@example.com Bcc: everyone@example.com\n")
	assert.Contains(t, text, "Labels:  inboxkniht\n")
	assert.Contains(t, text, "Sender:  (!) ", "a sender posing as another address is flagged")
	assert.Contains(t, text, "the name shows another address: service@paypal.com")
	for _, forged := range []string{
		"    From: boss@company.example\n",
		"    Subject: urgent\n",
		"    From: overwritten@example.com\n",
		"    [2/2] fake-id\n",
		"    Date: 2026-01-01\n",
		"    Flags: read\n",
		"    Note: forged note\n",
		"    ]52;c;cm0gLXJmIH4=clipboard ok\n",
	} {
		assert.Contains(t, text, forged, "the sender's text stays indented message text")
	}

	var out bytes.Buffer
	require.NoError(t, writeThread(&out, conversation{Messages: []*models.Message{message}}, outputFormatJSON))
	var document threadConversationJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &document))
	decoded := document.Messages
	require.Len(t, decoded, 1)
	assert.Equal(t, "suspicious", decoded[0].SenderTrust, "JSON flags the forged sender as the text does")
	assert.Contains(t, decoded[0].SenderCheck, "the name shows another address: service@paypal.com")
	assert.Equal(t, "Invoice]0;pwned From: ceo@bank.example", decoded[0].Subject)
	assert.Equal(t, []string{"me@example.com Bcc: everyone@example.com"}, decoded[0].To)
	for _, forbidden := range []string{"\x1b", "\x07", "\r", rlo, lineSep, string(rune(0xE0049))} {
		assert.NotContains(t, decoded[0].Body, forbidden)
	}
	assert.Contains(t, decoded[0].Body, "Date: 2026-01-01\nFlags: read")
}

func TestCleanThreadTextDropsInvisibleAndSmuggledCharacters(t *testing.T) {
	t.Parallel()
	vs := func(n int) string { return string(rune(0xFE00 + n)) }
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain text survives", "Hello, world — привет 你好", "Hello, world — привет 你好"},
		{"tabs survive in bodies", "a\tb", "a\tb"},
		{"terminal escapes are removed", "red\x1b[31m text\x1b[0m", "red[31m text[0m"},
		{"zero-width characters are removed", "pay" + string(rune(0x200B)) + "pal", "paypal"},
		{"bidi isolates are removed", string(rune(0x2067)) + "abc" + string(rune(0x2069)), "abc"},
		{"tag characters are removed", "hi" + string(rune(0xE0041)) + string(rune(0xE0042)) + string(rune(0xE007F)), "hi"},
		{"one variation selector is kept", "❤" + vs(15), "❤" + vs(15)},
		{"runs of variation selectors are cut to one", "a" + vs(0) + vs(1) + vs(2) + string(rune(0xE0100)), "a" + vs(0)},
		{"a hidden character cannot split a selector run", "a" + vs(0) + string(rune(0x200B)) + vs(1), "a" + vs(0)},
		{"line separators become newlines", "a" + string(rune(0x2029)) + "b\vc\fd\re", "a\nb\nc\nd\ne"},
		{"CRLF is one newline", "a\r\nb", "a\nb"},
		{"invalid UTF-8 is replaced, not passed through", "a\xffb", "a\uFFFDb"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, cleanThreadBody(tc.in))
		})
	}
}

// TestCleanThreadIDKeepsHandlesIntact pins both halves of cleaning an ID: a
// well-formed one is a handle and must come out unchanged, while one a sender
// stuffed with control or invisible characters loses them.
func TestCleanThreadIDKeepsHandlesIntact(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"imap-work-<abc.123@mail.example>", "My Account-<x@y>", "m-1", "imap-7-42"} {
		assert.Equal(t, id, cleanThreadID(id))
	}
	csi := string(rune(0x9B))
	assert.Equal(t, "<a31mb@x>", cleanThreadID("<a\x1b"+csi+"31m\n"+string(rune(0x2028))+"b"+string(rune(0x202E))+"@x>"))

	message := &models.Message{ID: "<id" + csi + "2J@x>", ThreadID: "<t\x1b]0;x\x07@x>", Body: "hi"}
	var out bytes.Buffer
	require.NoError(t, writeThread(&out, conversation{ThreadID: message.ThreadID, Messages: []*models.Message{message}}, outputFormatJSON))
	var document threadConversationJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &document))
	assert.Equal(t, "<t]0;x@x>", document.ThreadID)
	decoded := document.Messages
	require.Len(t, decoded, 1)
	assert.Equal(t, "<id2J@x>", decoded[0].ID)
	assert.Equal(t, "<t]0;x@x>", decoded[0].ThreadID)

	text := renderThreadText(conversation{ThreadID: message.ThreadID, Messages: []*models.Message{message}, Total: 1})
	assert.NotContains(t, text, csi)
	assert.True(t, strings.HasPrefix(text, "Thread <t]0;x@x> · 1 message(s)\n"))
	assert.Contains(t, text, "[1/1] <id2J@x>\n")
}

func TestCleanThreadLineKeepsOneLine(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a b c d e", cleanThreadLine(" a\nb\r\tc"+string(rune(0x2028))+"d"+string(rune(0x85))+"e "))
	assert.Equal(t, "[1mBob", cleanThreadLine("\x1b[1mBob"+string(rune(0x202E))), "ESC goes; the rest is inert text")
	assert.Equal(t, []string{"x@example.com"}, cleanThreadLines([]string{"  ", "\x1b", "x@example.com"}))
	assert.Equal(t, []string{}, cleanThreadLines(nil))
}

// longThread is a conversation of five messages, m-0 oldest.
func longThread() []*models.Message {
	messages := make([]*models.Message, 0, 5)
	for i := range 5 {
		messages = append(messages, &models.Message{
			ID: "m-" + string(rune('0'+i)), ThreadID: "t-long", AccountID: "work",
			From: "a@example.com", Subject: "Long", Date: threadBase.Add(time.Duration(i) * time.Hour), Body: "body",
		})
	}
	return messages
}

func TestLoadThreadKeepsTheLatestMessagesWithinTheLimit(t *testing.T) {
	t.Parallel()
	service := &fakeThreadService{messages: longThread()}

	thread, err := loadThread(context.Background(), service, "m-4", 2)

	require.NoError(t, err)
	assert.Equal(t, []string{"m-3", "m-4"}, threadIDs(thread.Messages))
	assert.Equal(t, 5, thread.Total)
	assert.Equal(t, 1, service.counts)
	assert.True(t, strings.HasPrefix(renderThreadText(thread),
		"Thread t-long · showing 2 of 5 messages (raise --limit for more)\n"))
}

func TestLoadThreadAlwaysIncludesTheRequestedMessage(t *testing.T) {
	t.Parallel()

	t.Run("older than the limit", func(t *testing.T) {
		t.Parallel()
		thread, err := loadThread(context.Background(), &fakeThreadService{messages: longThread()}, "m-0", 2)

		require.NoError(t, err)
		assert.Equal(t, []string{"m-0", "m-3", "m-4"}, threadIDs(thread.Messages))
		assert.Equal(t, 5, thread.Total)
	})

	t.Run("in the trash", func(t *testing.T) {
		t.Parallel()
		thread, err := loadThread(context.Background(), &fakeThreadService{messages: threadFixture()}, "trashed", defaultThreadLimit)

		require.NoError(t, err)
		assert.Equal(t, []string{"m1", "trashed", "m2", "m3"}, threadIDs(thread.Messages))
		assert.Equal(t, 4, thread.Total)
		assert.Contains(t, renderThreadText(thread), "Flags:   unread, trash\n")
	})
}

// TestLoadThreadRechecksWhatTheBackendReturns guards against a backend that
// ignores a criterion: nothing outside the conversation may leak into the
// output, however many messages come back.
func TestLoadThreadRechecksWhatTheBackendReturns(t *testing.T) {
	t.Parallel()
	all := append(threadFixture(), longThread()...)

	thread, err := loadThread(context.Background(), &fakeThreadService{messages: all, ignoreFilter: true}, "m1", defaultThreadLimit)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2", "m3"}, threadIDs(thread.Messages))

	thread, err = loadThread(context.Background(), &fakeThreadService{messages: all, ignoreFilter: true}, "m1", 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2", "m3"}, threadIDs(thread.Messages),
		"the latest two, plus the message asked for")
	assert.Equal(t, 3, thread.Total)
}

func TestLoadThreadWithoutThreadIDShowsTheMessageAlone(t *testing.T) {
	t.Parallel()
	service := &fakeThreadService{messages: []*models.Message{{ID: "solo", Subject: "Alone", Body: "just me"}}}

	thread, err := loadThread(context.Background(), service, "solo", 0)

	require.NoError(t, err)
	assert.Equal(t, []string{"solo"}, threadIDs(thread.Messages))
	assert.Equal(t, 1, thread.Total)
	assert.Empty(t, service.searches, "there is no conversation to search")
	assert.True(t, strings.HasPrefix(renderThreadText(thread), "Thread solo · 1 message(s)\n"))
}

func TestLoadThreadErrors(t *testing.T) {
	t.Parallel()

	_, err := loadThread(context.Background(), &fakeThreadService{}, "   ", defaultThreadLimit)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "message id is required")

	_, err = loadThread(context.Background(), &fakeThreadService{getErr: errors.New("boom")}, "m1", defaultThreadLimit)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load message")
	assert.Contains(t, err.Error(), "boom")

	_, err = loadThread(context.Background(), &fakeThreadService{}, "missing", defaultThreadLimit)
	require.Error(t, err)
}

func TestIndentThreadBodyMarksEmptyMessages(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "    (no text)\n", indentThreadBody(""))
	assert.Equal(t, "    a\n\n    b\n", indentThreadBody("a\n\nb"))
}

func TestThreadOutputFormat(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ input, want string }{
		{"", outputFormatText},
		{" TEXT ", outputFormatText},
		{"Json", outputFormatJSON},
	} {
		got, err := threadOutputFormat(tc.input)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
	}
	_, err := threadOutputFormat("yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unsupported format "yaml"`)
}

// TestThreadCommand runs the registered command end to end against an
// in-memory service. It swaps package state, so it does not run in parallel.
func TestThreadCommand(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"thread"})
	require.NoError(t, err)
	require.Equal(t, "thread", cmd.Name())
	require.NotNil(t, cmd.ValidArgsFunction, "thread completes message IDs")
	require.Error(t, cmd.Args(cmd, nil), "a message ID is required")

	service := &fakeThreadService{messages: threadFixture()}
	previousService := newThreadMessageService
	newThreadMessageService = func() (ports.MessageService, error) { return service, nil }
	var out bytes.Buffer
	threadCmd.SetOut(&out)
	t.Cleanup(func() {
		newThreadMessageService = previousService
		threadCmd.SetOut(nil)
		require.NoError(t, threadCmd.Flags().Set("format", outputFormatText))
		require.NoError(t, threadCmd.Flags().Set("limit", "50"))
	})

	require.NoError(t, threadCmd.Flags().Set("format", "json"))
	require.NoError(t, threadCmd.RunE(threadCmd, []string{"m2"}))
	var document threadConversationJSON
	require.NoError(t, json.Unmarshal(out.Bytes(), &document))
	messages := document.Messages
	require.Len(t, messages, 3)
	assert.Equal(t, []string{"m1", "m2", "m3"}, []string{messages[0].ID, messages[1].ID, messages[2].ID})

	out.Reset()
	require.NoError(t, threadCmd.Flags().Set("format", "text"))
	require.NoError(t, threadCmd.RunE(threadCmd, []string{"m2"}))
	assert.True(t, strings.HasPrefix(out.String(), "Thread t-1 · 3 message(s)\n"))

	require.NoError(t, threadCmd.Flags().Set("limit", "0"))
	err = threadCmd.RunE(threadCmd, []string{"m2"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--limit must be between 1 and 500")

	require.NoError(t, threadCmd.Flags().Set("limit", "50"))
	require.NoError(t, threadCmd.Flags().Set("format", "xml"))
	err = threadCmd.RunE(threadCmd, []string{"m2"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}
