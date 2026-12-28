package tui

import (
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/format"
)

// The list in B is a flat sequence of one-row display rows: a section header
// (TODAY · 4), the blank row before every section but the first, and one row
// per message (spec-main §2.7, §2.8). listCursor stays a message index; only
// the list window translates it to a display row.

type listRowKind int

const (
	listRowSection listRowKind = iota
	listRowBlank
	listRowMessage
)

// listRow is one display row of the list.
type listRow struct {
	kind listRowKind
	// msgIndex is the message a listRowMessage row shows (index in m.messages).
	msgIndex int
	// label is a section header's text, `TODAY · 4`.
	label string
}

// daySection is the day bucket a message is listed under.
type daySection int

const (
	sectionToday daySection = iota
	sectionYesterday
	sectionEarlier
	// sectionPinned heads the list: pinned mail, whatever its day.
	sectionPinned
)

var sectionNames = [...]string{"TODAY", "YESTERDAY", "EARLIER", "PINNED"}

// messageSection buckets date by the local calendar day of now: today (or
// later), yesterday, or anything older.
func messageSection(now, date time.Time) daySection {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	local := date.In(now.Location())
	switch {
	case !local.Before(today):
		return sectionToday
	case !local.Before(today.AddDate(0, 0, -1)):
		return sectionYesterday
	}
	return sectionEarlier
}

// listSection is the section a message is listed under: PINNED for pinned
// mail, else its day.
func listSection(now time.Time, msg *models.Message) daySection {
	switch {
	case msg == nil:
		return sectionEarlier
	case msg.IsPinned:
		return sectionPinned
	}
	return messageSection(now, msg.Date)
}

// buildListRows lays the loaded messages out as display rows. A section
// starts wherever the day bucket changes (the list is sorted by date, pinned
// mail first under PINNED, so each bucket appears once); its header counts the loaded messages under it, with
// a `+` on the last one while more pages exist (D22).
func buildListRows(m Model) []listRow {
	if len(m.messages) == 0 {
		return nil
	}
	now := m.clock()
	rows := make([]listRow, 0, len(m.messages)+6)
	var headers, counts []int
	previous := daySection(-1)
	for index, msg := range m.messages {
		section := listSection(now, msg)
		if index == 0 || section != previous {
			if index > 0 {
				rows = append(rows, listRow{kind: listRowBlank})
			}
			headers = append(headers, len(rows))
			counts = append(counts, 0)
			rows = append(rows, listRow{kind: listRowSection, label: sectionNames[section]})
			previous = section
		}
		counts[len(counts)-1]++
		rows = append(rows, listRow{kind: listRowMessage, msgIndex: index})
	}
	for i, at := range headers {
		label := rows[at].label + " " + glyphDot + " " + strconv.Itoa(counts[i])
		if i == len(headers)-1 && m.hasMoreMessages {
			label += "+"
		}
		rows[at].label = label
	}
	return rows
}

// listCursorRow is the display row of message index cursor, or -1.
func listCursorRow(rows []listRow, cursor int) int {
	for index, row := range rows {
		if row.kind == listRowMessage && row.msgIndex == cursor {
			return index
		}
	}
	return -1
}

// listScrollOff is how many rows the window keeps around the cursor (D23).
const listScrollOff = 2

// listWindowStart is the first display row of an n-row window over total
// rows that starts at offset and keeps cursorRow visible with a scroll-off of
// listScrollOff rows. It is pure, so View (with a value receiver) and
// syncListWindow (which stores the result) agree.
func listWindowStart(offset, cursorRow, total, n int) int {
	if n <= 0 || total <= n {
		return 0
	}
	if cursorRow >= 0 {
		off := min(listScrollOff, (n-1)/2)
		if cursorRow-off < offset {
			offset = cursorRow - off
		}
		if cursorRow+off >= offset+n {
			offset = cursorRow + off - n + 1
		}
	}
	return clampInt(offset, 0, total-n)
}

// listMessageRows is how many of the list body's rows show list rows: the
// last one carries the loading-more row while a further page loads.
func listMessageRows(m Model, rows int) int {
	if m.messagesLoading && len(m.messages) > 0 && rows > 1 {
		return rows - 1
	}
	return rows
}

// syncListWindow stores the list window for the current cursor, layout and
// rows. It runs from syncContentViewport: on cursor moves, loads and resizes.
func (m *Model) syncListWindow() {
	rows := buildListRows(*m)
	n := listMessageRows(*m, browseLayout(*m).listRows)
	m.listOffset = listWindowStart(m.listOffset, listCursorRow(rows, m.listCursor), len(rows), n)
}

// rowCols are the cell widths of a message row's columns for one width tier
// (D19). A zero width means the column is not drawn. from and subject keep
// their last cell blank, so text never touches the next column.
type rowCols struct {
	tier    tier
	width   int
	from    int
	subject int
	files   int
	account int
	date    int
	// preview is whether the subject cell carries the preview and hints.
	preview bool
}

// Fixed parts of a row: the bar (1) and the glyph cell (2).
const rowLead = 3

// rowColumns sizes a row of width w: at ≥120 bar 1 · glyph 2 · from 22 ·
// subject W−53 · files 10 · account 10 · date 8; at 100–119 from 16, account
// 6, date 8; at 60–99 from 15 and date 7; below 60 from min(15, (W−3)/3) and
// the subject. Without the account column the subject takes its width.
func rowColumns(t tier, w int, showAccount bool) rowCols {
	c := rowCols{tier: t, width: w}
	switch t {
	case tierWide:
		c.from, c.files, c.date, c.preview = 22, 10, 8, true
		if showAccount {
			c.account = 10
		}
	case tierMedium:
		c.from, c.date, c.preview = 16, 8, true
		if showAccount {
			c.account = 6
		}
	case tierNarrow:
		c.from, c.date = 15, 7
	case tierTiny:
		c.from = max(min(15, (w-rowLead)/3), 1)
	}
	c.subject = max(w-rowLead-c.from-c.files-c.account-c.date, 1)
	return c
}

// showAccountColumn: the list can mix accounts (two or more configured, no
// account scope), so each row names its account (D25).
func showAccountColumn(m Model) bool {
	return len(m.accountNames) >= 2 && strings.TrimSpace(m.activeAccountID) == ""
}

// listRowColumns is the column layout of the list at width w.
func listRowColumns(m Model, w int) rowCols {
	return rowColumns(widthTier(w), w, showAccountColumn(m))
}

// rowPart is a run of a row with its own colour.
type rowPart struct {
	text string
	fg   lipgloss.TerminalColor
	bold bool
}

func partsWidth(parts []rowPart) int {
	width := 0
	for _, part := range parts {
		width += lipgloss.Width(part.text)
	}
	return width
}

// fitParts cuts parts to at most room cells. The part that does not fit is
// truncated with `…` in its own colour and nothing follows it.
func fitParts(parts []rowPart, room int) []rowPart {
	out := make([]rowPart, 0, len(parts))
	used := 0
	for _, part := range parts {
		width := lipgloss.Width(part.text)
		if used+width <= room {
			out = append(out, part)
			used += width
			continue
		}
		if left := room - used; left > 0 {
			part.text = ansi.Truncate(part.text, left, "…")
			out = append(out, part)
		}
		break
	}
	return out
}

// senderDisplay is the sender column: the display name, or the address when
// there is none.
func senderDisplay(msg *models.Message) string {
	sender := sanitizeCellText(senderName(msg.From))
	if strings.TrimSpace(sender) == "" {
		return "Unknown sender"
	}
	return sender
}

// ownMailFolder reports Sent, Drafts and Outbox, the folders of mail the
// user writes: their rows name who it goes to, under a `to` column.
func ownMailFolder(m Model) bool {
	if strings.TrimSpace(m.activeTagID) != "" {
		return false
	}
	switch m.currentFolder() {
	case "Sent", "Drafts", "Outbox":
		return true
	}
	return false
}

// writtenByUser reports mail the user wrote: a draft, a queued or a sent
// message.
func writtenByUser(msg *models.Message) bool {
	return msg.IsDraft || models.HasLabel(msg.Labels, "sent") || models.HasLabel(msg.Labels, models.OutboxLabel)
}

// recipientLabels are who a message goes to (to, cc, then bcc), once each,
// as personLabel names them. The user's own addresses count only for mail
// sent to nobody else (`me`).
func (m Model) recipientLabels(msg *models.Message) []string {
	own := m.ownAddresses()
	var labels []string
	seen := map[string]bool{}
	toSelf := false
	for _, list := range [][]string{msg.To, msg.Cc, msg.Bcc} {
		for _, address := range list {
			if strings.TrimSpace(address) == "" {
				continue
			}
			if own[strings.ToLower(format.ExtractEmail(address))] {
				toSelf = true
				continue
			}
			if label := personLabel(own, address); label != "" && !seen[label] {
				seen[label] = true
				labels = append(labels, label)
			}
		}
	}
	if len(labels) == 0 && toSelf {
		return []string{"me"}
	}
	return labels
}

// personCell is a row's person column, at most width cells: the sender, or
// for mail the user wrote who it goes to, the first recipient and how many
// more (`Ivan Petrov +2`). Outside Sent, Drafts and Outbox an arrow says the
// name is a recipient (`→ Ivan`).
func personCell(m Model, msg *models.Message, width int) string {
	folder := ownMailFolder(m)
	if !folder && !writtenByUser(msg) {
		return truncateText(senderDisplay(msg), width)
	}
	prefix := ""
	if !folder {
		prefix = glyphArrow + " "
	}
	labels := m.recipientLabels(msg)
	if len(labels) == 0 {
		return truncateText(prefix+"(no recipient)", width)
	}
	more := ""
	if len(labels) > 1 {
		more = " +" + strconv.Itoa(len(labels)-1)
	}
	room := width - lipgloss.Width(prefix) - lipgloss.Width(more)
	if room < 4 {
		return truncateText(prefix+labels[0]+more, width)
	}
	return prefix + truncateText(labels[0], room) + more
}

// listDate is a row's date (D22): `15:04` today and yesterday, `02 Jan`
// earlier this year, `Jan'06` for other years (`2006` below 100 columns).
// No form is wider than 6 cells: the date column is 8 cells with its last
// one blank, so a 7-cell date would touch an account label that fills its
// column (`  personal`, `  work`).
func listDate(now, date time.Time, t tier) string {
	local := date.In(now.Location())
	if messageSection(now, date) != sectionEarlier {
		return local.Format("15:04")
	}
	if local.Year() == now.Year() {
		return local.Format("02 Jan")
	}
	if t >= tierMedium {
		return local.Format("Jan'06")
	}
	return local.Format("2006")
}

// threadCount is the size of msg's conversation from the background cache
// (D7), or 0 when it is not known.
func (m Model) threadCount(msg *models.Message) int {
	if msg == nil || strings.TrimSpace(msg.ThreadID) == "" {
		return 0
	}
	return m.threadCounts[threadCountKey(msg.AccountID, msg.ThreadID)]
}

// accountLabel is the account column of a row: the name (≤ 8 cells) at ≥120,
// four letters at 100–119 (three letters and the account's number when two
// accounts share the first four), and nothing when the column is hidden.
func accountLabel(m Model, msg *models.Message, t tier) string {
	if msg == nil || !showAccountColumn(m) {
		return ""
	}
	account := sanitizeCellText(strings.TrimSpace(msg.AccountID))
	if account == "" {
		return ""
	}
	switch t {
	case tierWide:
		return truncateText(account, 8)
	case tierMedium:
		return accountAbbreviation(m, account)
	case tierNarrow, tierTiny:
	}
	return ""
}

// accountAbbreviation is the 4-letter account label of the 100–119 tier.
func accountAbbreviation(m Model, account string) string {
	prefix := func(name string, n int) string {
		runes := []rune(strings.TrimSpace(name))
		if len(runes) > n {
			runes = runes[:n]
		}
		return string(runes)
	}
	short := prefix(account, 4)
	position := -1
	collides := false
	for index, name := range m.accountNames {
		if strings.EqualFold(strings.TrimSpace(name), account) {
			position = index
			continue
		}
		if strings.EqualFold(prefix(sanitizeCellText(name), 4), short) {
			collides = true
		}
	}
	if collides && position >= 0 {
		return truncateText(prefix(account, 3)+strconv.Itoa(position+1), 4)
	}
	return truncateText(short, 4)
}

// eventWhen is an event's time: `Thu 12 Nov 15:00–16:00` as a list row
// shows it, `Thu 12 Nov 2026 15:00–16:00` withYear (R, D, the I prompt). A
// nil loc keeps the event's own zone.
func eventWhen(event *models.CalendarEvent, loc *time.Location, withYear bool) string {
	if event == nil || event.Start.IsZero() {
		return ""
	}
	start, end := event.Start, event.End
	if loc != nil {
		start, end = start.In(loc), end.In(loc)
	}
	day := "Mon 02 Jan"
	if withYear {
		day += " 2006"
	}
	if event.AllDay {
		return start.Format(day)
	}
	when := start.Format(day + " 15:04")
	if !event.End.IsZero() {
		if end.Year() == start.Year() && end.YearDay() == start.YearDay() {
			when += "–" + end.Format("15:04")
		} else {
			when += " – " + end.Format("Mon 02 Jan 15:04")
		}
	}
	return when
}

// subjectCellParts composes the subject cell (D21): the subject, the first
// user tag as ` #tag`, the thread size ` (N)`, then ` — ` and the preview
// with the `I answer` / `X unsubscribe` hint. Its text is at most cw−1
// cells; the preview is cut first so the hint survives, then the tag and
// the thread size go, and the subject is cut last.
func subjectCellParts(m Model, msg *models.Message, c rowCols, cw int) []rowPart {
	p := m.styles.Palette
	unread := !msg.IsRead && !msg.IsDraft
	room := max(cw-1, 0)

	subject := sanitizeCellText(strings.TrimSpace(msg.Subject))
	if subject == "" {
		subject = "(No Subject)"
	}
	// The subject is cut only when it alone overflows; the tag and the thread
	// size follow it only when they fit whole.
	head := fitParts([]rowPart{{text: subject, fg: p.Text, bold: unread}}, room)
	headWidth := partsWidth(head)
	var extras []rowPart
	if tag := sanitizeCellText(listMessageTag(msg)); tag != "" {
		extras = append(extras, rowPart{text: " #" + tag, fg: p.Tag})
	}
	if count := m.threadCount(msg); count >= 2 {
		extras = append(extras, rowPart{text: " (" + strconv.Itoa(count) + ")", fg: p.SubText})
	}
	for _, extra := range extras {
		if width := lipgloss.Width(extra.text); headWidth+width <= room {
			head = append(head, extra)
			headWidth += width
		}
	}
	if headWidth >= room || !c.preview {
		return head
	}

	preview, hint := subjectPreview(m, msg)
	if preview == "" && len(hint) == 0 {
		return head
	}
	hintWidth := partsWidth(hint)
	const dash = " " + glyphDash + " "
	if preview != "" {
		previewRoom := room - headWidth - lipgloss.Width(dash) - hintWidth
		if previewRoom >= 2 {
			preview = truncateText(preview, previewRoom)
			parts := append(head, rowPart{text: dash + preview, fg: p.SubText})
			return append(parts, hint...)
		}
	}
	// No room for a preview: keep the hint after the subject when it fits.
	if len(hint) > 0 && headWidth+hintWidth <= room {
		return append(head, hint...)
	}
	return head
}

// subjectPreview is the preview text of a row and its hint parts. An
// invitation waiting for an answer shows its time and `I answer`; a list
// mail that can be left adds `X unsubscribe`; an encrypted message reads
// `encrypted`.
func subjectPreview(m Model, msg *models.Message) (string, []rowPart) {
	p := m.styles.Palette
	hint := func(key, action string) []rowPart {
		return []rowPart{
			{text: " " + glyphDot + " ", fg: p.SubText},
			{text: key, fg: p.Highlight},
			{text: " " + action, fg: p.SubText},
		}
	}
	if event := msg.Meta.Calendar; event.IsInvitation() && event.Status != "CANCELLED" && event.Method != "CANCEL" {
		text := "invitation"
		if when := eventWhen(event, m.clock().Location(), false); when != "" {
			text += ": " + when
		}
		if event.Response != "" {
			return text + " " + glyphDot + " you " + strings.ToLower(string(event.Response)), nil
		}
		return text, hint("I", "answer")
	}
	// An encrypted body is armour, not text: the row says so, as the focus
	// box does, and never shows the ciphertext.
	preview := "encrypted"
	if crypto := msg.Meta.Crypto; crypto == nil || !crypto.Encrypted {
		preview = sanitizeCellText(previewLine(msg.Body, 200))
	}
	if msg.Meta.Unsubscribe.Method() != models.UnsubscribeNone && !models.HasLabel(msg.Labels, models.UnsubscribedLabel) {
		return preview, hint("X", "unsubscribe")
	}
	return preview, nil
}

// attachmentFiles are a message's attachments that are files, not parts the
// body shows inline.
func attachmentFiles(msg *models.Message) []models.AttachmentInfo {
	var files []models.AttachmentInfo
	for _, info := range attachmentInfos(msg) {
		if !info.Inline {
			files = append(files, info)
		}
	}
	return files
}

// renderMessageRow draws one message row at c.width cells. Every run carries
// its own complete style; a selected or visual row puts the surface
// background on every run, the bar and the padding included, so the fill
// has no gaps (a run without it would let the terminal show through).
func renderMessageRow(m Model, msg *models.Message, c rowCols, mode listCursorMode) string {
	p := m.styles.Palette
	highlighted := mode == listCursorActive || mode == listCursorVisual
	row := &cellPainter{}
	if highlighted {
		row.bg = p.Surface
	}
	paint := row.paint
	pad := func(to int) { row.padTo(to, p.Text) }
	if msg == nil {
		pad(c.width)
		return row.sb.String()
	}
	unread := !msg.IsRead && !msg.IsDraft

	switch mode {
	case listCursorActive:
		paint(glyphBar, p.Highlight, false)
	case listCursorVisual:
		paint(glyphBar, p.SubText, false)
	case listCursorNone:
		paint(" ", p.Text, false)
	}
	glyph, glyphColor := rowGlyph(m, msg)
	if glyph == "" {
		glyph = " "
	}
	paint(glyph, glyphColor, glyph == glyphWaiting)
	pad(rowLead)

	col := rowLead
	paint(personCell(m, msg, c.from-1), p.Text, unread)
	col += c.from
	pad(col)

	for _, part := range subjectCellParts(m, msg, c, c.subject) {
		paint(part.text, part.fg, part.bold)
	}
	col += c.subject
	pad(col)

	if c.files > 0 {
		paint("  "+truncateText(attachmentWord(msg), c.files-2), p.SubText, false)
		col += c.files
		pad(col)
	}
	if c.account > 0 {
		paint("  "+accountLabel(m, msg, c.tier), accountColor(m, msg.AccountID), false)
		col += c.account
		pad(col)
	}
	if c.date > 0 {
		date := listDate(m.clock(), msg.Date, c.tier)
		pad(col + max(c.date-1-lipgloss.Width(date), 0))
		paint(date, p.SubText, false)
	}
	pad(c.width)
	return row.sb.String()
}

// renderSectionRow draws a section header: ` TODAY · 4`, muted and bold.
func renderSectionRow(m Model, label string, width int) string {
	style := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Bold(true)
	return style.Render(truncateText(" "+label, width)) + strings.Repeat(" ", max(width-lipgloss.Width(" "+label), 0))
}

// renderColumnHeader draws the column labels over the rows (≥ 120 only):
// `from`, `subject`, `files`, `account` (when the column shows) and `date`,
// each where its column's text starts.
func renderColumnHeader(m Model, c rowCols) string {
	var sb strings.Builder
	sb.WriteString(strings.Repeat(" ", rowLead))
	person := "from"
	if ownMailFolder(m) {
		person = "to"
	}
	sb.WriteString(padCells(person, c.from))
	sb.WriteString(padCells("subject", c.subject))
	if c.files > 0 {
		sb.WriteString(padCells("  files", c.files))
	}
	if c.account > 0 {
		sb.WriteString(padCells("  account", c.account))
	}
	if c.date > 0 {
		sb.WriteString(strings.Repeat(" ", max(c.date-1-len("date"), 0)) + "date ")
	}
	line := padCells(ansi.Truncate(sb.String(), c.width, ""), c.width)
	return lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render(line)
}
