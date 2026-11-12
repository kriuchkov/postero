package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/go-faster/errors"
	"github.com/spf13/cobra"

	appcore "github.com/kriuchkov/postero/internal/app"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/htmlmd"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

const (
	// defaultThreadLimit matches how much of a conversation the TUI reader
	// lays out, so `pstr thread` and the `t` view show the same messages.
	defaultThreadLimit = 50
	// maxThreadLimit bounds a single run: a mailing-list thread can hold
	// thousands of messages, and dumping them all into a terminal — or into an
	// agent's context window — helps no one.
	maxThreadLimit = 500
	// threadBodyIndent is put in front of every line of message text. Headers
	// and separators are the only thing printed at column 0, so text written by
	// a sender can never pass itself off as a header ("From: ceo@bank.com") or
	// as the start of another message in the conversation.
	threadBodyIndent = "    "
	// threadNoText stands in for a message with no text at all.
	threadNoText = "(no text)"
)

var (
	threadFormat string
	threadLimit  int
)

// newThreadMessageService opens the message service the thread command reads
// from. It is a variable so tests can hand the command an in-memory service.
var newThreadMessageService = func() (ports.MessageService, error) {
	service, _, err := appcore.NewMessageService()
	return service, err
}

var threadCmd = &cobra.Command{
	Use:   "thread [id]",
	Short: "Print the whole conversation a message belongs to",
	Long: `Print every message of the conversation a message belongs to, oldest first.
Each message is shown with its headers and its text; the quote of earlier mail a
reply ends with is left out, since those messages are printed above it. HTML is
converted to Markdown-ish text the way the reader shows it: content the sender
hid is dropped, not revealed.

Mail is written by strangers. Terminal control sequences, invisible characters
and bidi overrides are removed from everything printed, and in text output the
message text is indented, so nothing inside a message can pose as a header or
as another message.

--format json prints one stable object:
{thread_id, total, shown, messages}. total is how many messages the
conversation holds; when it is larger than shown, --limit left the older ones
out. Each message is
{id, thread_id, account, from, to, cc, subject, date, labels, unread,
sender_trust, sender_check, hidden_elements, truncated, body}: anyone can join a
conversation by naming one of its messages, so sender_trust ("verified",
"unverified" or "suspicious") and sender_check (the reason) tell a forged
message from a real one, and hidden_elements and truncated say what the text
leaves out.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeMessageIDs,
	RunE: func(cmd *cobra.Command, args []string) error {
		format, err := threadOutputFormat(threadFormat)
		if err != nil {
			return err
		}
		if threadLimit < 1 || threadLimit > maxThreadLimit {
			return errors.Errorf("--limit must be between 1 and %d", maxThreadLimit)
		}

		service, err := newThreadMessageService()
		if err != nil {
			return err
		}
		thread, err := loadThread(commandContext(), service, args[0], threadLimit)
		if err != nil {
			return err
		}
		return writeThread(cmd.OutOrStdout(), thread, format)
	},
}

// conversation is a thread as the command prints it: its messages oldest
// first, and how many the conversation holds in all — more than were loaded
// when --limit cut it short.
type conversation struct {
	ThreadID string
	Messages []*models.Message
	Total    int
}

// threadConversationJSON is `pstr thread --format json`: the messages and how
// much of the conversation they are. Every key is always present (no
// omitempty, lists are [] rather than null) so a script or an agent can rely on
// the shape without probing for fields.
type threadConversationJSON struct {
	ThreadID string `json:"thread_id"`
	// Total is how many messages the conversation holds; more than Shown when
	// --limit left the older ones out.
	Total    int                 `json:"total"`
	Shown    int                 `json:"shown"`
	Messages []threadMessageJSON `json:"messages"`
}

// threadMessageJSON is one message of `pstr thread --format json`. It carries
// what the text output shows around the body too: the sender check — anyone
// can join a conversation through References, so a forged message can sit
// between real ones — and what the conversion left out of the text.
type threadMessageJSON struct {
	ID       string   `json:"id"`
	ThreadID string   `json:"thread_id"`
	Account  string   `json:"account"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	Cc       []string `json:"cc"`
	Subject  string   `json:"subject"`
	Date     string   `json:"date"`
	Labels   []string `json:"labels"`
	Unread   bool     `json:"unread"`
	// SenderTrust is "verified", "unverified" or "suspicious"; SenderCheck
	// says why.
	SenderTrust string `json:"sender_trust"`
	SenderCheck string `json:"sender_check"`
	// HiddenElements counts what the sender hid from view and the text leaves
	// out; Truncated means the message was too large and was cut short.
	HiddenElements int    `json:"hidden_elements"`
	Truncated      bool   `json:"truncated"`
	Body           string `json:"body"`
}

func threadOutputFormat(value string) (string, error) {
	switch format := strings.ToLower(strings.TrimSpace(value)); format {
	case "", outputFormatText:
		return outputFormatText, nil
	case outputFormatJSON:
		return outputFormatJSON, nil
	default:
		return "", errors.Errorf("unsupported format %q", value)
	}
}

// loadThread loads the conversation of message id, oldest first, the way the
// TUI thread view does: same thread, same account, nothing from the trash, and
// at most limit messages — the latest ones.
func loadThread(ctx context.Context, service ports.MessageService, id string, limit int) (conversation, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return conversation{}, errors.New("message id is required")
	}
	if limit < 1 {
		limit = defaultThreadLimit
	}
	anchor, err := service.GetMessage(ctx, id)
	if err != nil {
		return conversation{}, errors.Wrap(err, "load message")
	}
	if anchor == nil {
		return conversation{}, errors.Errorf("message %q not found", id)
	}
	if strings.TrimSpace(anchor.ThreadID) == "" {
		return conversation{ThreadID: anchor.ID, Messages: []*models.Message{anchor}, Total: 1}, nil
	}

	notDeleted := false
	criteria := models.SearchCriteria{ThreadID: anchor.ThreadID, AccountID: anchor.AccountID, IsDeleted: &notDeleted}
	paged := criteria
	paged.Limit = limit
	found, err := service.SearchMessages(ctx, paged)
	if err != nil {
		return conversation{}, errors.Wrap(err, "load conversation")
	}

	// Every result is checked against the thread again. A backend that
	// dropped a criterion would otherwise pour unrelated mail — other
	// conversations, other accounts, the trash — into the output, and from
	// there into whatever agent asked for one thread.
	messages := make([]*models.Message, 0, len(found)+1)
	seen := make(map[string]bool, len(found)+1)
	for _, msg := range found {
		if msg == nil || seen[msg.ID] || !models.MatchesCriteria(msg, criteria) {
			continue
		}
		seen[msg.ID] = true
		messages = append(messages, msg)
	}
	sortThread(messages)

	total := len(messages)
	if len(found) >= limit {
		// The count only refines the "showing N of M" line; a failure here is
		// not worth failing the whole command over.
		if count, countErr := service.CountMessages(ctx, criteria); countErr == nil {
			total = max(total, count)
		}
	}
	if len(messages) > limit {
		messages = messages[len(messages)-limit:]
		seen = make(map[string]bool, len(messages))
		for _, msg := range messages {
			seen[msg.ID] = true
		}
	}

	// The conversation is asked for through one message, so that message is
	// always part of the answer — even from the trash, or when it is older
	// than the latest --limit messages.
	if !seen[anchor.ID] {
		if !models.MatchesCriteria(anchor, criteria) {
			total++ // in the trash: outside what CountMessages counted
		}
		messages = append(messages, anchor)
		sortThread(messages)
	}

	return conversation{ThreadID: anchor.ThreadID, Messages: messages, Total: max(total, len(messages))}, nil
}

// sortThread orders a conversation oldest first; the ID breaks ties so the
// output is the same on every run.
func sortThread(messages []*models.Message) {
	slices.SortStableFunc(messages, func(a, b *models.Message) int {
		if order := a.Date.Compare(b.Date); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func writeThread(out io.Writer, thread conversation, format string) error {
	if format == outputFormatJSON {
		return writeJSON(out, threadConversation(thread))
	}
	_, err := io.WriteString(out, renderThreadText(thread))
	return err
}

// threadConversation is the JSON document for a conversation.
func threadConversation(thread conversation) threadConversationJSON {
	messages := threadJSON(thread.Messages)
	return threadConversationJSON{
		ThreadID: cleanThreadID(thread.ThreadID),
		Total:    max(thread.Total, len(messages)),
		Shown:    len(messages),
		Messages: messages,
	}
}

// threadJSON maps a conversation onto the stable JSON shape, every field
// cleaned like the text output. JSON escaping alone is not enough: it leaves
// C1 controls and bidi overrides in place, and `jq -r` prints them raw.
func threadJSON(messages []*models.Message) []threadMessageJSON {
	out := make([]threadMessageJSON, 0, len(messages))
	for _, msg := range messages {
		if msg == nil {
			continue
		}
		body, stats := threadMessageText(msg)
		trust, check := threadSenderCheck(msg)
		out = append(out, threadMessageJSON{
			ID:             cleanThreadID(msg.ID),
			ThreadID:       cleanThreadID(msg.ThreadID),
			Account:        cleanThreadLine(msg.AccountID),
			From:           cleanThreadLine(msg.From),
			To:             cleanThreadLines(msg.To),
			Cc:             cleanThreadLines(msg.Cc),
			Subject:        cleanThreadLine(msg.Subject),
			Date:           threadDate(msg.Date),
			Labels:         cleanThreadLines(msg.Labels),
			Unread:         !msg.IsRead,
			SenderTrust:    trust,
			SenderCheck:    check,
			HiddenElements: stats.HiddenElements,
			Truncated:      stats.Truncated,
			Body:           body,
		})
	}
	return out
}

// threadSenderCheck is the sender check in words: the trust level and the
// reason, whose warnings quote the From line and are cleaned like it.
func threadSenderCheck(msg *models.Message) (string, string) {
	check := models.CheckSender(msg)
	line := check.Summary
	if len(check.Warnings) > 0 {
		line += "; " + strings.Join(check.Warnings, "; ")
	}
	switch check.Trust {
	case models.SenderVerified:
		return "verified", cleanThreadLine(line)
	case models.SenderSuspicious:
		return "suspicious", cleanThreadLine(line)
	case models.SenderUnverified:
		return "unverified", cleanThreadLine(line)
	}
	return "unverified", cleanThreadLine(line)
}

// renderThreadText prints a conversation git-log style: headers at column 0,
// message text indented beneath them.
func renderThreadText(thread conversation) string {
	var builder strings.Builder
	shown := len(thread.Messages)
	threadID := fallbackText(cleanThreadID(thread.ThreadID), "-")
	if thread.Total > shown {
		fmt.Fprintf(&builder, "Thread %s · showing %d of %d messages (raise --limit for more)\n", threadID, shown, thread.Total)
	} else {
		fmt.Fprintf(&builder, "Thread %s · %d message(s)\n", threadID, shown)
	}

	for i, msg := range thread.Messages {
		if msg == nil {
			continue
		}
		builder.WriteString("\n")
		body, stats := threadMessageText(msg)
		fmt.Fprintf(&builder, "[%d/%d] %s\n", i+1, shown, cleanThreadID(msg.ID))
		writeThreadHeaders(&builder, msg, threadBodyNotes(stats))
		builder.WriteString("\n")
		builder.WriteString(indentThreadBody(body))
	}
	return builder.String()
}

func writeThreadHeaders(builder *strings.Builder, msg *models.Message, notes []string) {
	field := func(name, value string) {
		fmt.Fprintf(builder, "%-8s %s\n", name+":", value)
	}
	field("From", fallbackText(cleanThreadLine(msg.From), "-"))
	if to := cleanThreadLines(msg.To); len(to) > 0 {
		field("To", strings.Join(to, ", "))
	}
	if cc := cleanThreadLines(msg.Cc); len(cc) > 0 {
		field("Cc", strings.Join(cc, ", "))
	}
	field("Date", fallbackText(threadDate(msg.Date), "-"))
	field("Subject", fallbackText(cleanThreadLine(msg.Subject), "(no subject)"))
	if labels := cleanThreadLines(msg.Labels); len(labels) > 0 {
		field("Labels", strings.Join(labels, ", "))
	}
	field("Flags", renderMessageFlags(msg))
	// Anyone can join a conversation by naming one of its Message-IDs in
	// References, so a forged message can sit between real ones. That is
	// exactly when the sender check is worth a line.
	if check := models.CheckSender(msg); check.Trust == models.SenderSuspicious {
		line := check.Summary
		if len(check.Warnings) > 0 {
			line += "; " + strings.Join(check.Warnings, "; ")
		}
		field("Sender", "(!) "+cleanThreadLine(line))
	}
	for _, note := range notes {
		field("Note", note)
	}
}

// threadBodyNotes says what the conversion left out of a message, so the
// filtering is visible instead of silent.
func threadBodyNotes(stats maildoc.Stats) []string {
	var notes []string
	if stats.HiddenElements > 0 {
		notes = append(notes, fmt.Sprintf("left out %d element(s) the sender hid from view", stats.HiddenElements))
	}
	if stats.Truncated {
		notes = append(notes, "the message is too large and was cut short")
	}
	return notes
}

// threadMessageText is the text of one message in a conversation: HTML turned
// into Markdown-ish text, without the quote of earlier mail a reply ends with,
// and cleaned of anything that is not printable text.
func threadMessageText(msg *models.Message) (string, maildoc.Stats) {
	doc := threadDocument(msg).WithoutQuotedTail()
	return cleanThreadBody(doc.Markdown()), doc.Stats
}

// threadDocument picks the part of a message to show the way the TUI reader
// does. The HTML part wins when there is one: it is what the user sees, and
// the parser drops what the sender hid in it. Printing the plain alternative
// instead would hand a reader — or an agent — text the user never saw, which
// is precisely where a hidden instruction would be put.
func threadDocument(msg *models.Message) *maildoc.Document {
	htmlBody, plainBody := msg.HTML, msg.Body
	// Some servers deliver HTML in the plain field, or the "plain" alternative
	// is itself HTML; raw tags are never shown.
	if htmlmd.LooksLikeHTML(plainBody) {
		if strings.TrimSpace(htmlBody) == "" {
			htmlBody = plainBody
		}
		plainBody = ""
	}
	switch {
	case strings.TrimSpace(htmlBody) != "":
		return maildoc.FromHTML(htmlBody)
	case strings.TrimSpace(plainBody) != "":
		return maildoc.FromText(plainBody)
	default:
		return &maildoc.Document{}
	}
}

func threadDate(date time.Time) string {
	if date.IsZero() {
		return ""
	}
	return date.Format(time.RFC3339)
}

func indentThreadBody(body string) string {
	if strings.TrimSpace(body) == "" {
		return threadBodyIndent + threadNoText + "\n"
	}
	var builder strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if strings.TrimSpace(line) != "" {
			builder.WriteString(threadBodyIndent)
			builder.WriteString(line)
		}
		builder.WriteString("\n")
	}
	return builder.String()
}

// cleanThreadBody keeps message text printable. Control characters go: ESC
// starts terminal sequences that can recolor, retitle or rewrite the screen
// and reach the clipboard, and a bare carriage return jumps back to column 0,
// past the indentation that marks the line as message text. Line and
// paragraph separators become plain newlines, so every line the terminal shows
// is a line that gets indented.
func cleanThreadBody(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var builder strings.Builder
	builder.Grow(len(text))
	var previous rune
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
		case r == '\r' || r == '\v' || r == '\f' || r == 0x85 || r == 0x2028 || r == 0x2029:
			r = '\n'
		case dropUntrustedRune(r, previous):
			continue
		}
		builder.WriteRune(r)
		previous = r
	}
	return strings.TrimSpace(builder.String())
}

// cleanThreadLine is cleanThreadBody for a header: one line, every run of
// whitespace (newlines included) collapsed to a single space, so a header
// value cannot break onto a line of its own.
func cleanThreadLine(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	var previous rune
	for _, r := range value {
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case dropUntrustedRune(r, previous):
			continue
		}
		builder.WriteRune(r)
		previous = r
	}
	return strings.Join(strings.Fields(builder.String()), " ")
}

// cleanThreadID cleans a message or thread ID. IDs come from the Message-ID
// and References headers, so the sender picks them; but they are also handles
// a caller passes back to other commands, so unlike a header value nothing
// else is touched — a well-formed ID comes out exactly as it went in.
func cleanThreadID(id string) string {
	var builder strings.Builder
	builder.Grow(len(id))
	var previous rune
	for _, r := range id {
		if dropUntrustedRune(r, previous) || (unicode.IsSpace(r) && r != ' ') {
			continue
		}
		builder.WriteRune(r)
		previous = r
	}
	return builder.String()
}

func cleanThreadLines(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if cleaned := cleanThreadLine(value); cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

// dropUntrustedRune reports whether a character of mail text is removed before
// printing: control characters (terminal escapes), characters that render as
// nothing but change how text reads (zero-width joiners, bidi overrides that
// make a line display differently from how it reads), and the two ways of
// smuggling text a human cannot see but a model reads — Unicode tag
// characters, which spell out ASCII invisibly, and runs of variation
// selectors, which encode bytes after a visible character. A single variation
// selector is kept: that is how emoji and CJK variants are written.
func dropUntrustedRune(r, previous rune) bool {
	switch {
	case unicode.IsControl(r):
		return true
	case r >= 0x200B && r <= 0x200F, // zero width space … right-to-left mark
		r >= 0x202A && r <= 0x202E,   // bidi embeddings and overrides
		r >= 0x2060 && r <= 0x2064,   // word joiner, invisible operators
		r >= 0x2066 && r <= 0x2069,   // bidi isolates
		r == 0x061C,                  // arabic letter mark
		r == 0xFEFF,                  // zero width no-break space
		r >= 0xE0000 && r <= 0xE007F: // tag characters
		return true
	case isVariationSelector(r):
		return isVariationSelector(previous)
	default:
		return false
	}
}

func isVariationSelector(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
}

func init() {
	threadCmd.Flags().StringVar(&threadFormat, "format", outputFormatText, "output format: text or json")
	threadCmd.Flags().IntVar(&threadLimit, "limit", defaultThreadLimit,
		fmt.Sprintf("maximum number of messages to print, the latest (1-%d)", maxThreadLimit))
	_ = threadCmd.RegisterFlagCompletionFunc("format", staticCompletion(outputFormatText, outputFormatJSON))
	rootCmd.AddCommand(threadCmd)
}
