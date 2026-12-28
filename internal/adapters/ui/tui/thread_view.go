package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// maxThreadMessages bounds how much of a conversation the reader lays out.
const maxThreadMessages = 50

// threadMessages loads the conversation a message belongs to, oldest first.
// Trashed messages stay out of it, as they do out of every other view.
func (m Model) threadMessages(msg *models.Message) []*models.Message {
	if m.service == nil || msg == nil || strings.TrimSpace(msg.ThreadID) == "" {
		return nil
	}
	notDeleted := false
	thread, err := m.service.SearchMessages(context.Background(), models.SearchCriteria{
		ThreadID:  msg.ThreadID,
		AccountID: msg.AccountID,
		IsDeleted: &notDeleted,
		Limit:     maxThreadMessages,
	})
	if err != nil {
		return nil
	}
	slices.SortStableFunc(thread, func(a, b *models.Message) int { return a.Date.Compare(b.Date) })
	return thread
}

// threadSize counts the messages of a conversation without loading them.
func (m Model) threadSize(msg *models.Message) int {
	if m.service == nil || msg == nil || strings.TrimSpace(msg.ThreadID) == "" {
		return 0
	}
	notDeleted := false
	count, err := m.service.CountMessages(context.Background(), models.SearchCriteria{
		ThreadID:  msg.ThreadID,
		AccountID: msg.AccountID,
		IsDeleted: &notDeleted,
	})
	if err != nil {
		return 0
	}
	return count
}

// threadDocument lays a whole conversation out as one document: each message
// under a "sender · date" line, without the quote of earlier mail it ends
// with — those messages are already on screen above it.
func (m Model) threadDocument(thread []*models.Message, currentID string) *maildoc.Document {
	doc := &maildoc.Document{}
	own, now := m.ownAddresses(), m.clock()
	for i, msg := range thread {
		marker := ""
		if msg.ID == currentID {
			marker = "› "
		}
		header := maildoc.Block{
			Kind:        maildoc.BlockParagraph,
			SpaceBefore: i > 0,
			Inlines: []maildoc.Inline{
				// The same person and date as the rail beside it.
				{Kind: maildoc.InlineText, Text: marker + personLabel(own, msg.From), Style: maildoc.Bold},
				{Kind: maildoc.InlineText, Text: " · " + threadHeaderDate(now, msg.Date), Style: maildoc.Muted},
			},
		}
		if i > 0 {
			doc.Blocks = append(doc.Blocks, maildoc.Block{Kind: maildoc.BlockRule, SpaceBefore: true})
		}
		doc.Blocks = append(doc.Blocks, header)

		body := m.getFilteredDocument(msg).WithoutQuotedTail()
		for j, block := range body.Blocks {
			block.SpaceBefore = block.SpaceBefore && j > 0
			doc.Blocks = append(doc.Blocks, block)
		}
		addStats(&doc.Stats, body.Stats)
	}
	return doc
}

func addStats(total *maildoc.Stats, more maildoc.Stats) {
	total.HiddenElements += more.HiddenElements
	total.RemoteImages += more.RemoteImages
	total.EmbeddedImages += more.EmbeddedImages
	total.TrackingPixels += more.TrackingPixels
	total.Truncated = total.Truncated || more.Truncated
}

// railCollapseAt is the thread size from which the THREAD rails always show
// the 5-row form (spec-rw §1.3).
const railCollapseAt = 10

// railSlot is one visible row of the THREAD rails: a thread message (index)
// or, when more > 0, a collapsed row standing for that many messages.
type railSlot struct {
	index, more int
}

// collapseRail picks the rows of an n-message thread whose current message
// is at index c (0-based), in the 5-row form (spec-rw §1.3): the first and
// last messages, the current one, and `⋯ N more` rows for the rest. A thread
// of 5 or fewer shows every row.
func collapseRail(n, c int) []railSlot {
	if n <= 5 {
		slots := make([]railSlot, n)
		for i := range slots {
			slots[i] = railSlot{index: i}
		}
		return slots
	}
	c = clampInt(c, 0, n-1)
	switch {
	case c >= n-3:
		return []railSlot{{index: 0}, {more: n - 4}, {index: n - 3}, {index: n - 2}, {index: n - 1}}
	case c <= 2:
		return []railSlot{{index: 0}, {index: 1}, {index: 2}, {more: n - 4}, {index: n - 1}}
	}
	return []railSlot{{index: 0}, {more: c - 1}, {index: c}, {more: n - c - 2}, {index: n - 1}}
}

// railRow is one row of the THREAD rails, ready to lay out: the rail glyph,
// then either a collapsed `⋯ N more` row or a message with its fields.
type railRow struct {
	glyph string // ┌ ├ └
	more  int    // > 0: a collapsed row
	// The message fields: its sender (`me` for the user's own mail), subject,
	// one-line preview, files (a name or `N files`) and dates (the wide form
	// `today 14:23` / `6 Nov 10:02` and the narrow `14:23` / `6 Nov`).
	id, sender, subject, preview, files string
	date, shortDate                     string
	current, unread                     bool
}

// threadRailRows lays a conversation out as THREAD rail rows, oldest first
// (thread is sorted by date). total is the conversation's size, which may be
// more than the loaded messages; own holds the user's addresses (lower case).
// A thread of 10 or more, or any thread longer than 5 when collapse is set
// (a low terminal), shows the 5-row form. A single message has no rails.
func threadRailRows(thread []*models.Message, currentID string, total int, now time.Time, own map[string]bool, collapse bool) []railRow {
	messages := make([]*models.Message, 0, len(thread))
	current := -1
	for _, msg := range thread {
		if msg == nil {
			continue
		}
		if msg.ID == currentID {
			current = len(messages)
		}
		messages = append(messages, msg)
	}
	n := len(messages)
	if n < 2 && total < 2 {
		return nil
	}
	if current < 0 {
		current = n - 1
	}
	var slots []railSlot
	if collapse || n >= railCollapseAt || total >= railCollapseAt {
		slots = collapseRail(n, current)
	} else {
		slots = make([]railSlot, n)
		for i := range slots {
			slots[i] = railSlot{index: i}
		}
	}
	// Messages past the load cap are counted in the first collapsed row.
	if extra := total - n; extra > 0 {
		for i := range slots {
			if slots[i].more > 0 {
				slots[i].more += extra
				break
			}
		}
	}
	rows := make([]railRow, 0, len(slots))
	for i, slot := range slots {
		glyph := glyphRailMiddle
		switch i {
		case 0:
			glyph = glyphRailFirst
		case len(slots) - 1:
			glyph = glyphRailLast
		}
		if slot.more > 0 {
			rows = append(rows, railRow{glyph: glyph, more: slot.more})
			continue
		}
		msg := messages[slot.index]
		row := railRow{
			glyph: glyph, id: msg.ID,
			sender:  personLabel(own, msg.From),
			subject: sanitizeCellText(strings.TrimSpace(msg.Subject)),
			preview: railPreview(msg),
			current: slot.index == current,
			unread:  !msg.IsRead && !msg.IsDraft,
		}
		if strings.TrimSpace(row.sender) == "" {
			row.sender = "Unknown sender"
		}
		if row.subject == "" {
			row.subject = "(No Subject)"
		}
		switch files := attachmentFiles(msg); len(files) {
		case 0:
		case 1:
			row.files = sanitizeCellText(files[0].Filename)
		default:
			row.files = strconv.Itoa(len(files)) + " files"
		}
		row.date, row.shortDate = railDates(now, msg.Date)
		rows = append(rows, row)
	}
	return rows
}

// railPreview is a rail row's one-line preview: the list's preview of the
// message's own text, or `encrypted` for armour.
func railPreview(msg *models.Message) string {
	if crypto := msg.Meta.Crypto; crypto != nil && crypto.Encrypted {
		return "encrypted"
	}
	body := msg.Body
	if strings.TrimSpace(body) == "" {
		body = msg.HTML
	}
	return sanitizeCellText(previewLine(body, 200))
}

// railDates are a rail row's dates: `today 14:23`, `6 Nov 10:02` this year,
// `6 Nov 2025` before it; and the narrow forms `14:23`, `6 Nov`, `2025`.
// "yesterday" is never written: it does not fit the 13-cell column.
func railDates(now, date time.Time) (string, string) {
	local := date.In(now.Location())
	switch {
	case local.Year() == now.Year() && local.YearDay() == now.YearDay():
		return "today " + local.Format("15:04"), local.Format("15:04")
	case local.Year() == now.Year():
		return local.Format("2 Jan 15:04"), local.Format("2 Jan")
	}
	return local.Format("2 Jan 2006"), local.Format("2006")
}

// threadHeaderDate is the date over a message in the thread document: the
// rail's wide form (`today 14:23`, `6 Nov 10:02`, `6 Nov 2025`).
func threadHeaderDate(now, date time.Time) string {
	wide, _ := railDates(now, date)
	return wide
}

// senderName is the display name of an address, or the address itself.
func senderName(from string) string {
	from = strings.TrimSpace(from)
	if name, _, ok := strings.Cut(from, "<"); ok && strings.TrimSpace(name) != "" {
		return strings.Trim(strings.TrimSpace(name), `"`)
	}
	return strings.Trim(from, "<>")
}
