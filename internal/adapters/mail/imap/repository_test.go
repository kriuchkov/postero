package imap

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestEnvelopeMessageID(t *testing.T) {
	t.Parallel()

	t.Run("prefers rfc message id", func(t *testing.T) {
		t.Parallel()
		envelope := &goimap.Envelope{MessageId: " <abc@example.com> "}
		assert.Equal(t, "<abc@example.com>", envelopeMessageID(envelope, 100, 7, 1))
	})

	t.Run("falls back to stable uid id", func(t *testing.T) {
		t.Parallel()
		envelope := &goimap.Envelope{}
		first := envelopeMessageID(envelope, 100, 7, 1)
		second := envelopeMessageID(envelope, 100, 7, 2)
		assert.Equal(t, "imap-100-7", first)
		assert.Equal(t, first, second, "same uidvalidity+uid must map to the same id across syncs")
	})

	t.Run("uses sequence number without uid", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "imap-100-seq-3", envelopeMessageID(nil, 100, 0, 3))
	})
}

const crlf = "\r\n"

func mimeMessage(lines ...string) string {
	return strings.Join(lines, crlf) + crlf
}

func TestReadMessageBodyPlainText(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"From: alice@example.com",
		"To: bob@example.com",
		"Subject: Plain",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Hello, plain world.",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	body, html, atts := parsed.Plain, parsed.HTML, parsed.Attachments
	require.NoError(t, err)
	assert.Equal(t, "Hello, plain world."+crlf, body)
	assert.Empty(t, html)
	assert.Empty(t, atts)
}

func TestReadMessageBodyMultipartAlternative(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"From: alice@example.com",
		"Subject: Alt",
		"MIME-Version: 1.0",
		`Content-Type: multipart/alternative; boundary="alt"`,
		"",
		"--alt",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"plain variant",
		"--alt",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>rich variant</p>",
		"--alt--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	body, html, atts := parsed.Plain, parsed.HTML, parsed.Attachments
	require.NoError(t, err)
	assert.Contains(t, body, "plain variant")
	assert.Contains(t, html, "<p>rich variant</p>")
	assert.Empty(t, atts)
}

func TestReadMessageBodyFirstTextPartWins(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Subject: Two texts",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="mix"`,
		"",
		"--mix",
		"Content-Type: text/plain",
		"",
		"first",
		"--mix",
		"Content-Type: text/plain",
		"",
		"second",
		"--mix--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	body := parsed.Plain
	require.NoError(t, err)
	assert.Contains(t, body, "first")
	assert.NotContains(t, body, "second")
}

func TestReadMessageBodyBase64Attachment(t *testing.T) {
	t.Parallel()

	payload := base64.StdEncoding.EncodeToString([]byte("attachment payload"))
	raw := mimeMessage(
		"Subject: With attachment",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="mix"`,
		"",
		"--mix",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"See attached.",
		"--mix",
		"Content-Type: application/octet-stream",
		"Content-Transfer-Encoding: base64",
		`Content-Disposition: attachment; filename="report.bin"`,
		"",
		payload,
		"--mix--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	body, atts := parsed.Plain, parsed.Attachments
	require.NoError(t, err)
	assert.Contains(t, body, "See attached.")
	require.Len(t, atts, 1)
	assert.Equal(t, "report.bin", atts[0].Filename)
	assert.Equal(t, "application/octet-stream", atts[0].MimeType)
	assert.Equal(t, []byte("attachment payload"), atts[0].Data)
	assert.Equal(t, int64(len("attachment payload")), atts[0].Size)
}

func TestReadMessageBodyAttachmentWithoutFilename(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Subject: Nameless",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="mix"`,
		"",
		"--mix",
		"Content-Type: text/plain",
		"",
		"body",
		"--mix",
		"Content-Type: application/pdf",
		"Content-Disposition: attachment",
		"",
		"%PDF-fake",
		"--mix--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	atts := parsed.Attachments
	require.NoError(t, err)
	require.Len(t, atts, 1)
	assert.Equal(t, "unnamed_attachment", atts[0].Filename)
}

func TestReadMessageBodyQuotedPrintable(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Subject: QP",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Caf=C3=A9 =E2=80=94 encoded",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	body := parsed.Plain
	require.NoError(t, err)
	assert.Contains(t, body, "Café — encoded")
}

func TestReadMessageBodyMalformedFallsBackToRaw(t *testing.T) {
	t.Parallel()

	raw := "this is not a mime header" + crlf + "just text"

	parsed, err := readMessage(strings.NewReader(raw))
	body, html, atts := parsed.Plain, parsed.HTML, parsed.Attachments
	require.Error(t, err, "malformed input must surface a parse error")
	assert.Empty(t, html)
	assert.Empty(t, atts)
	_ = body // raw fallback content depends on how far the reader got
}

func TestToModelMessageMapsEnvelopeFlagsAndBody(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Content-Type: text/plain; charset=utf-8",
		"",
		"parsed body",
	)
	section := &goimap.BodySectionName{}
	date := time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC)
	imapMsg := &goimap.Message{
		SeqNum:       4,
		Uid:          7,
		Size:         321,
		InternalDate: date,
		Flags:        []string{goimap.SeenFlag, goimap.FlaggedFlag, goimap.AnsweredFlag},
		Envelope: &goimap.Envelope{
			Subject:   "Mapped",
			MessageId: "<mapped@example.com>",
			From: []*goimap.Address{
				{PersonalName: "Alice", MailboxName: "alice", HostName: "example.com"},
			},
			To: []*goimap.Address{
				{MailboxName: "bob", HostName: "example.com"},
				nil,
			},
			Cc: []*goimap.Address{
				{MailboxName: "", HostName: ""},
			},
		},
		Body: map[*goimap.BodySectionName]goimap.Literal{
			section: bytes.NewBufferString(raw),
		},
	}

	result, err := toModelMessage(imapMsg, section, "INBOX", 100)
	require.NoError(t, err)

	assert.Equal(t, "<mapped@example.com>", result.ID)
	assert.Equal(t, uint32(7), result.UID, "the server UID must be kept for write-backs")
	assert.Equal(t, "INBOX", result.Mailbox)
	assert.Equal(t, "<mapped@example.com>", result.ThreadID)
	assert.Equal(t, "Mapped", result.Subject)
	assert.Equal(t, "Alice <alice@example.com>", result.From)
	assert.Equal(t, []string{"bob@example.com"}, result.To)
	assert.Empty(t, result.Cc, "empty addresses must be dropped")
	assert.Contains(t, result.Body, "parsed body")
	assert.Equal(t, date, result.Date)
	assert.Equal(t, int64(321), result.Size)
	assert.True(t, result.IsRead)
	assert.True(t, result.IsStarred)
	assert.False(t, result.IsDraft)
	assert.False(t, result.IsDeleted)
	assert.True(t, result.Flags.Answered)
	assert.True(t, result.Flags.Seen)
}

func TestToModelMessageWithoutEnvelopeFails(t *testing.T) {
	t.Parallel()

	_, err := toModelMessage(nil, &goimap.BodySectionName{}, "INBOX", 1)
	require.Error(t, err)

	_, err = toModelMessage(&goimap.Message{}, &goimap.BodySectionName{}, "INBOX", 1)
	require.Error(t, err)
}

func TestToModelMessageFallbackIDAndThread(t *testing.T) {
	t.Parallel()

	imapMsg := &goimap.Message{
		SeqNum:   2,
		Uid:      9,
		Envelope: &goimap.Envelope{Subject: "No message id"},
	}

	result, err := toModelMessage(imapMsg, &goimap.BodySectionName{}, "INBOX", 55)
	require.NoError(t, err)
	assert.Equal(t, "imap-55-9", result.ID)
	assert.Equal(t, "imap-55-9", result.ThreadID, "thread id must fall back to the stable id")
}

func TestConnectRefusesPlaintextForNonLoopback(t *testing.T) {
	t.Parallel()
	repo := &Repository{}
	err := repo.Connect(t.Context(), "imap.example.com", 143, "user", "pass", "plain", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleartext")
	assert.False(t, repo.IsConnected())
}

func TestIsLoopbackHost(t *testing.T) {
	t.Parallel()
	assert.True(t, isLoopbackHost("localhost"))
	assert.True(t, isLoopbackHost("127.0.0.1"))
	assert.True(t, isLoopbackHost("::1"))
	assert.False(t, isLoopbackHost("imap.gmail.com"))
	assert.False(t, isLoopbackHost("8.8.8.8"))
}

func TestReadMessageBodyKeepsEmbeddedImagesByContentID(t *testing.T) {
	t.Parallel()

	payload := base64.StdEncoding.EncodeToString([]byte("PNGDATA"))
	raw := mimeMessage(
		"Subject: Inline image",
		"MIME-Version: 1.0",
		`Content-Type: multipart/related; boundary="rel"`,
		"",
		"--rel",
		"Content-Type: text/html; charset=utf-8",
		"",
		`<p>Logo: <img src="cid:logo@example"></p>`,
		"--rel",
		"Content-Type: image/png",
		"Content-Transfer-Encoding: base64",
		"Content-ID: <logo@example>",
		"",
		payload,
		"--rel",
		"Content-Type: image/gif",
		"",
		"GIF-without-content-id",
		"--rel--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	html, atts := parsed.HTML, parsed.Attachments
	require.NoError(t, err)
	assert.Contains(t, html, "cid:logo@example")
	require.Len(t, atts, 2)
	assert.Equal(t, "logo@example", atts[0].ContentID)
	assert.True(t, atts[0].Inline)
	assert.Equal(t, "image/png", atts[0].MimeType)
	assert.Equal(t, []byte("PNGDATA"), atts[0].Data)
	assert.False(t, atts[1].Inline, "an image nothing can reference stays an ordinary attachment")
}

func TestReadMessageKeepsThreadingAndSenderHeaders(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Subject: Re: Plan",
		"Message-ID: <c@x>",
		"In-Reply-To: <b@x>",
		"References: <a@x>",
		" <b@x>",
		"Reply-To: Billing <billing@elsewhere.example>",
		"Authentication-Results: mx.example.net; spf=pass smtp.mailfrom=bank.example;",
		" dkim=fail header.d=other.example; dkim=pass (2048-bit key) header.i=@bank.example; dmarc=pass header.from=bank.example",
		"Authentication-Results: forged.example; dkim=pass header.d=evil.example; dmarc=pass",
		"List-Unsubscribe: <http://plain.example/u>, <https://list.example/u?id=1>, <mailto:leave@list.example?subject=bye>",
		"List-Unsubscribe-Post: List-Unsubscribe=One-Click",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"body",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	require.NoError(t, err)
	meta := parsed.Meta
	assert.Equal(t, "b@x", meta.InReplyTo)
	assert.Equal(t, []string{"a@x", "b@x"}, meta.References)
	assert.Equal(t, []string{`"Billing" <billing@elsewhere.example>`}, meta.ReplyTo)
	require.NotNil(t, meta.Auth)
	assert.Equal(t, models.AuthResults{
		Server: "mx.example.net", SPF: "pass", DKIM: "pass", DMARC: "pass", DKIMDomain: "bank.example", FromDomain: "bank.example",
	}, *meta.Auth, "only the topmost header, written by the receiving server, is believed")
	require.NotNil(t, meta.Unsubscribe)
	assert.Equal(t, models.Unsubscribe{HTTPS: "https://list.example/u?id=1", Mailto: "mailto:leave@list.example?subject=bye", OneClick: true}, *meta.Unsubscribe)
}

func TestReadMessageParsesInvitations(t *testing.T) {
	t.Parallel()

	raw := mimeMessage(
		"Subject: Invitation",
		"MIME-Version: 1.0",
		`Content-Type: multipart/alternative; boundary="alt"`,
		"",
		"--alt",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"You are invited",
		"--alt",
		"Content-Type: text/calendar; charset=utf-8; method=REQUEST",
		"",
		"BEGIN:VCALENDAR",
		"METHOD:REQUEST",
		"BEGIN:VEVENT",
		"UID:evt-1",
		"SUMMARY:Planning",
		"DTSTART:20260925T090000Z",
		"ORGANIZER;CN=Ivan:mailto:ivan@example.com",
		"END:VEVENT",
		"END:VCALENDAR",
		"--alt--",
	)

	parsed, err := readMessage(strings.NewReader(raw))
	require.NoError(t, err)
	require.NotNil(t, parsed.Meta.Calendar)
	assert.Equal(t, "Planning", parsed.Meta.Calendar.Summary)
	assert.True(t, parsed.Meta.Calendar.IsInvitation())
}

func TestThreadIDForFilesUnderTheRoot(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "<a@x>", threadIDFor(models.MessageMeta{MessageID: "c@x", References: []string{"a@x", "b@x"}}))
	assert.Equal(t, "<c@x>", threadIDFor(models.MessageMeta{MessageID: "c@x"}))
	assert.Empty(t, threadIDFor(models.MessageMeta{}))
}
