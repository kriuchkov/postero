package tui

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/format"
)

// R is the whole message on its own screen (spec-rw §1–§2, D29–D33): under
// the header, the THREAD rails of its conversation, a rule, the subject with
// the from and to rows and the meta rows, then the text in a column of at
// most 100 cells with LINKS and FILES beside it (≥ 120 columns) or under it.
// Everything here reads caches that syncContentViewport fills: View never
// queries the store or lays a body out.

// readerSides is the left and right margin of R's rows: content runs from
// col 2 to col W−3.
const readerSides = 2

// readerRenderOpts are the options R lays its text out with: the link list
// apart (R places it in LINKS) and the palette's colours for the link
// markers, the misleading-link marker, quotes, the notice and rules.
func (m Model) readerRenderOpts() readerOpts {
	p := m.styles.Palette
	return readerOpts{
		notes: notesSeparate,
		colours: readerColours{
			text:    sgrOpen(lipgloss.NewStyle().Foreground(p.Text)),
			marker:  sgrOpen(lipgloss.NewStyle().Foreground(p.Primary)),
			warning: sgrOpen(lipgloss.NewStyle().Foreground(p.Danger)),
			muted:   sgrOpen(lipgloss.NewStyle().Foreground(p.SubText)),
			rule:    sgrOpen(lipgloss.NewStyle().Foreground(p.Faint)),
		},
	}
}

// readerNotesFor are the numbered links of message id, as the last layout
// found them (nil when the cache belongs to another message).
func (m Model) readerNotesFor(id string) []readerNote {
	if id == "" || id != m.readerNotesID {
		return nil
	}
	return m.readerNotes
}

// readerFiles are the files of message id from the extras cache.
func (m Model) readerFiles(id string) []models.AttachmentInfo {
	if id == "" || id != m.extrasFor {
		return nil
	}
	return m.extrasFiles
}

// renderReader draws R's body region: the rows between the ruler and the key
// line, height rows of width cells.
func renderReader(m Model, width, height int) string {
	msg, ok := m.selectedMessagePtr()
	if !ok {
		p := m.styles.Palette
		empty := lipgloss.JoinVertical(lipgloss.Left,
			lipgloss.NewStyle().Bold(true).Foreground(p.Text).Render("No message selected"),
			lipgloss.NewStyle().Foreground(p.SubText).Render("Pick a tab with ←→ and a message with j/k."),
		)
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, empty)
	}
	g := readerGeom(m)
	rows := make([]string, 0, height)
	if g.blankTop {
		rows = append(rows, "")
	}
	if g.thread {
		rows = append(rows, renderThreadTitle(m, width))
		if g.rails > 0 {
			rows = append(rows, renderThreadBlock(m, msg, width, g.collapse)...)
		}
		if g.rule {
			rule := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint).Render(strings.Repeat(glyphRuleThin, max(width-2, 0)))
			rows = append(rows, "", " "+rule, "")
		} else {
			rows = append(rows, "")
		}
	}
	labelW := readerLabelWidth(m, msg, g)
	rows = append(rows, renderReaderTitle(m, msg, width, g))
	if g.from {
		rows = append(rows, renderFromRow(m, msg, width, labelW))
	}
	if g.to {
		rows = append(rows, renderToRow(m, msg, width, labelW))
	}
	rows = append(rows, renderMetaRows(m, msg, width, labelW, g.meta)...)
	if g.blankAfter {
		rows = append(rows, "")
	}
	rows = append(rows, renderReaderBody(m, msg, g, width)...)
	return fitBlock(strings.Join(rows, "\n"), width, height)
}

// cellPainter builds one row run by run, each run fully styled, with an
// optional background on every run (the selected rail row).
type cellPainter struct {
	sb   strings.Builder
	used int
	bg   lipgloss.TerminalColor
}

func (c *cellPainter) paint(text string, fg lipgloss.TerminalColor, bold bool) {
	if text == "" {
		return
	}
	style := lipgloss.NewStyle().Foreground(fg)
	if c.bg != nil {
		style = style.Background(c.bg)
	}
	if bold {
		style = style.Bold(true)
	}
	c.sb.WriteString(style.Render(text))
	c.used += lipgloss.Width(text)
}

// padTo fills the row with spaces up to col.
func (c *cellPainter) padTo(col int, fg lipgloss.TerminalColor) {
	if col > c.used {
		c.paint(strings.Repeat(" ", col-c.used), fg, false)
	}
}

func (c *cellPainter) parts(parts []rowPart) {
	for _, part := range parts {
		c.paint(part.text, part.fg, part.bold)
	}
}

// renderThreadTitle is ` THREAD · N` in bold muted, with `t thread` on the
// right, and `   j/k in thread` after it while the whole conversation shows
// (D29).
func renderThreadTitle(m Model, width int) string {
	p := m.styles.Palette
	total := m.extrasThreadTotal
	left := []rowPart{{text: " THREAD " + glyphDot + " " + strconv.Itoa(total), fg: p.SubText, bold: true}}
	forms := [][]rowPart{
		{{text: "t", fg: p.SubText}, {text: " thread", fg: p.Text}, {text: "   ", fg: p.Text}, {text: "j/k", fg: p.SubText}, {text: " in thread ", fg: p.Text}},
		{{text: "t", fg: p.SubText}, {text: " thread ", fg: p.Text}},
	}
	if !m.threadView {
		forms = forms[1:]
	}
	for _, right := range forms {
		if partsWidth(left)+2+partsWidth(right) <= width {
			return spreadParts(left, right, width)
		}
	}
	return renderParts(fitParts(left, width))
}

// readerRailCols are the cells of a rail row: the sender, the files and the
// date fields (0 when the column is not drawn); the subject takes the rest.
type readerRailCols struct {
	sender, files, date int
	short               bool // the narrow date form (`14:23`, `6 Nov`)
}

// railColumns lays a rail row out by width tier (spec-rw §1.3, §2): ≥ 120
// sender 18, files 18, date 14; 100–119 sender 16, date 14; below 100
// sender 14 and a 7-cell date.
func railColumns(w int) readerRailCols {
	switch widthTier(w) {
	case tierWide:
		return readerRailCols{sender: 18, files: 18, date: 14}
	case tierMedium:
		return readerRailCols{sender: 16, date: 14}
	case tierNarrow:
		return readerRailCols{sender: 14, date: 7, short: true}
	case tierTiny:
	}
	return readerRailCols{sender: clampInt((w-6)/3, 4, 14), date: 7, short: true}
}

// renderThreadBlock draws the THREAD rails of msg's conversation.
func renderThreadBlock(m Model, msg *models.Message, width int, collapse bool) []string {
	rows := threadRailRows(m.extrasThread, msg.ID, m.extrasThreadTotal, m.clock(), m.ownAddresses(), collapse)
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, renderRailRow(m, row, width))
	}
	return out
}

// renderRailRow draws one rail row (spec-rw §1.3): gutter, rail, dot,
// sender, subject and preview, files and date. The current message has the
// accent ▌ and ●, a bold sender and subject and the surface background
// across the row; another unread message has an unread ● and a bold sender.
func renderRailRow(m Model, row railRow, width int) string {
	p := m.styles.Palette
	c := &cellPainter{}
	if row.more > 0 {
		c.paint(" ", p.Text, false)
		c.paint(" "+glyphFrameV+" ", p.Faint, false)
		c.paint(glyphMore+" "+strconv.Itoa(row.more)+" more", p.SubText, false)
		c.padTo(width, p.Text)
		return ansi.Truncate(c.sb.String(), width, "")
	}
	if row.current {
		c.bg = p.Surface
		c.paint(glyphBar, p.Highlight, false)
	} else {
		c.paint(" ", p.Text, false)
	}
	c.paint(" "+row.glyph+" ", p.Faint, false)
	switch {
	case row.current:
		c.paint(glyphUnread+" ", p.Highlight, false)
	case row.unread:
		c.paint(glyphUnread+" ", p.Primary, false)
	default:
		c.paint(glyphThreadOther+" ", p.SubText, false)
	}
	cols := railColumns(width)
	col := 6
	c.paint(truncateText(row.sender, max(cols.sender-1, 1)), p.Text, row.current || row.unread)
	col += cols.sender
	c.padTo(col, p.Text)

	flex := max(width-col-cols.files-cols.date, 0)
	subjectColour := p.SubText
	if row.current {
		subjectColour = p.Text
	}
	parts := []rowPart{{text: row.subject, fg: subjectColour, bold: row.current}}
	if row.preview != "" {
		parts = append(parts, rowPart{text: " " + glyphDash + " " + row.preview, fg: p.SubText})
	}
	c.parts(fitParts(parts, max(flex-2, 0)))
	col += flex
	c.padTo(col, p.Text)

	if cols.files > 0 {
		c.paint(truncateText(row.files, cols.files-1), p.SubText, false)
		col += cols.files
		c.padTo(col, p.Text)
	}
	date := row.date
	if cols.short {
		date = row.shortDate
	}
	date = truncateText(date, max(cols.date-1, 1))
	c.padTo(col+max(cols.date-1-lipgloss.Width(date), 0), p.Text)
	c.paint(date, p.SubText, false)
	c.padTo(width, p.Text)
	return ansi.Truncate(c.sb.String(), width, "")
}

// readerPosition is `3 of 3 in thread`: where msg sits in its date-ordered
// conversation, or "" for a single message (or one the load left out).
func readerPosition(m Model, msg *models.Message) string {
	if msg.ID != m.extrasFor || m.extrasThreadTotal < 2 {
		return ""
	}
	for i, mate := range m.extrasThread {
		if mate != nil && mate.ID == msg.ID {
			return strconv.Itoa(i+1) + " of " + strconv.Itoa(m.extrasThreadTotal) + " in thread"
		}
	}
	return ""
}

// readerScrollPercent is ` NN%` of the body read so far, or "" while the
// whole body fits.
func readerScrollPercent(m Model, g readerGeometry) string {
	total := contentLineCount(m.wrappedBody)
	if g.bodyRows < 1 || total <= g.bodyRows {
		return ""
	}
	offset := clampInt(m.contentViewport.YOffset, 0, total-g.bodyRows)
	return strconv.Itoa(min(100, (offset+g.bodyRows)*100/total)) + "%"
}

// renderReaderTitle is the subject in bold text from col 2, with the
// position in the thread (and ` · NN%` while the body overflows) in muted on
// the right, ending two cells before the edge.
func renderReaderTitle(m Model, msg *models.Message, width int, g readerGeometry) string {
	p := m.styles.Palette
	inner := max(width-2*readerSides, 0)
	subject := sanitizeCellText(strings.TrimSpace(msg.Subject))
	if subject == "" {
		subject = "(No Subject)"
	}
	var right []string
	if position := readerPosition(m, msg); position != "" {
		right = append(right, position)
	}
	if pct := readerScrollPercent(m, g); pct != "" {
		right = append(right, pct)
	}
	rightText := strings.Join(right, " "+glyphDot+" ")
	var rightParts []rowPart
	room := inner
	if rightText != "" && inner-lipgloss.Width(rightText)-2 >= min(lipgloss.Width(subject), 12) {
		rightParts = []rowPart{{text: rightText, fg: p.SubText}}
		room = inner - lipgloss.Width(rightText) - 2
	}
	left := fitParts([]rowPart{{text: subject, fg: p.Text, bold: true}}, room)
	return strings.Repeat(" ", readerSides) + spreadParts(left, rightParts, inner)
}

// readerLabelWidth is the label field of the header rows: 6 cells, or the
// longest label drawn plus 2, so every value starts in the same column.
func readerLabelWidth(m Model, msg *models.Message, g readerGeometry) int {
	width := 6
	rows := readerMetaRows(msg, m.clock())
	for _, row := range rows[:min(g.meta, len(rows))] {
		width = max(width, lipgloss.Width(strings.ToLower(row.label))+2)
	}
	return width
}

// readerLabel is a header row's label in muted, padded to the label field.
func readerLabel(m Model, label string, labelW int) rowPart {
	return rowPart{text: padCells(label, labelW), fg: m.styles.Palette.SubText}
}

// renderFromRow is `from  ` + the name in text and ` <address>` in muted,
// with the full date (`Tue 10 Nov 2026 14:23`) on the right.
func renderFromRow(m Model, msg *models.Message, width, labelW int) string {
	inner := max(width-2*readerSides, 0)
	return strings.Repeat(" ", readerSides) + fromRow(m, msg, inner, readerLabel(m, "from", labelW), readerDateLayout)
}

// fromRow is a from row of D and R at width cells: label, the sender's name
// in text and ` <address>` in muted, with the date in longLayout on the
// right. The date goes last (D31: it is the reader's only date): a narrow
// row first shortens the date (`10 Nov 14:23`), then the address's local
// part (`<notif…@github.example.com>`, the domain kept whole), then cuts the
// name with `…` (at least 8 cells, down to 4 for the address), then drops
// the name for the bare address, and only then cuts the row.
func fromRow(m Model, msg *models.Message, width int, label rowPart, longLayout string) string {
	p := m.styles.Palette
	name, address := senderParts(msg.From)
	row := func(name, address string) []rowPart {
		parts := []rowPart{label}
		if name != "" {
			parts = append(parts, rowPart{text: name, fg: p.Text})
			if address != "" {
				parts = append(parts, rowPart{text: " <" + address + ">", fg: p.SubText})
			}
		} else if address != "" {
			parts = append(parts, rowPart{text: address, fg: p.Text})
		}
		return parts
	}
	now := m.clock()
	when := msg.Date.In(now.Location())
	shortLayout := "2 Jan 15:04"
	if when.Year() != now.Year() {
		shortLayout = "2 Jan 2006"
	}
	long := []rowPart{{text: when.Format(longLayout), fg: p.SubText}}
	short := []rowPart{{text: when.Format(shortLayout), fg: p.SubText}}
	fits := func(left, date []rowPart) bool { return partsWidth(left)+2+partsWidth(date) <= width }

	full := row(name, address)
	for _, date := range [][]rowPart{long, short} {
		if fits(full, date) {
			return spreadParts(full, date, width)
		}
	}
	if address != "" {
		room := width - 2 - partsWidth(short) - partsWidth([]rowPart{label}) // the name and ` <address>`
		nameW := lipgloss.Width(name)
		if shorter, ok := shortenAddress(address, room-nameW-3); ok { // ` <` and `>`
			return spreadParts(row(name, shorter), short, width)
		}
		// The name gives way before it goes: the most of it (8 cells down
		// to 4) that still leaves the address its domain, plus whatever the
		// address does not need.
		for keep := min(8, nameW-1); keep >= 4; keep-- {
			if shorter, ok := shortenAddress(address, room-keep-3); ok {
				cut := strings.TrimRight(ansi.Truncate(name, room-3-lipgloss.Width(shorter)-1, ""), " ") + "…"
				return spreadParts(row(cut, shorter), short, width)
			}
		}
		if shorter, ok := shortenAddress(address, room); ok {
			return spreadParts(row("", shorter), short, width)
		}
	}
	if room := width - 2 - partsWidth(short); room >= partsWidth([]rowPart{label})+4 {
		return spreadParts(fitParts(full, room), short, width)
	}
	return renderParts(fitParts(full, width))
}

// shortenAddress fits an address in room cells by cutting its local part
// with `…` and keeping `@domain` whole, the part that says who sent it. It
// reports false when not even one letter of the local part fits.
func shortenAddress(address string, room int) (string, bool) {
	if lipgloss.Width(address) <= room {
		return address, true
	}
	at := strings.LastIndex(address, "@")
	if at <= 0 {
		return "", false
	}
	domain := address[at:]
	keep := room - lipgloss.Width(domain) - 1
	if keep < 1 {
		return "", false
	}
	return ansi.Truncate(address[:at], keep, "") + "…" + domain, true
}

// renderToRow is `to    ` + the recipients (own addresses read `me`),
// ` · cc …`, the account in its colour (with two or more accounts), the
// signature state while no crypto row says it, `⚠ spam` and the user's
// #tags, joined with ` · `, all muted but the account, spam and tags. When
// the row is too long the to and cc lists are cut first.
func renderToRow(m Model, msg *models.Message, width, labelW int) string {
	p := m.styles.Palette
	muted := func(text string) rowPart { return rowPart{text: text, fg: p.SubText} }
	sep := muted(" " + glyphDot + " ")
	inner := max(width-2*readerSides, 0)

	var people []rowPart
	if to := m.recipientList(msg.To); to != "" {
		people = append(people, muted(to))
	}
	if cc := m.recipientList(msg.Cc); cc != "" {
		if len(people) > 0 {
			people = append(people, sep)
		}
		people = append(people, muted("cc "+cc))
	}
	var fixed [][]rowPart
	if account := sanitizeCellText(strings.TrimSpace(msg.AccountID)); len(m.accountNames) >= 2 && account != "" {
		fixed = append(fixed, []rowPart{{text: account, fg: accountColor(m, msg.AccountID)}})
	}
	if msg.Meta.Crypto == nil {
		fixed = append(fixed, []rowPart{muted("not signed")})
	}
	if msg.IsSpam {
		fixed = append(fixed, []rowPart{{text: glyphWarn + " spam", fg: p.Danger}})
	}
	for _, label := range msg.Labels {
		if trimmed := strings.TrimSpace(label); trimmed != "" && !models.IsSystemMailboxLabel(trimmed) {
			fixed = append(fixed, []rowPart{{text: "#" + sanitizeCellText(trimmed), fg: p.Tag}})
		}
	}
	var tail []rowPart
	for _, segment := range fixed {
		tail = append(tail, sep)
		tail = append(tail, segment...)
	}
	if len(people) == 0 && len(tail) > 0 {
		tail = tail[1:]
	}
	label := readerLabel(m, "to", labelW)
	room := inner - partsWidth([]rowPart{label}) - partsWidth(tail)
	if len(people) > 0 && room >= 4 && partsWidth(people) > room {
		people = fitPartsMarked(people, room)
	}
	parts := append(append([]rowPart{label}, people...), tail...)
	return strings.Repeat(" ", readerSides) + renderParts(fitPartsMarked(parts, inner))
}

// renderMetaRows are the first count of the message's extra header rows
// (D31): lowercase labels, the values verbatim, in their tone's colour — a
// warning in danger, a good row in ok after `✓ `, a quiet one in muted.
func renderMetaRows(m Model, msg *models.Message, width, labelW, count int) []string {
	p := m.styles.Palette
	inner := max(width-2*readerSides, 0)
	rows := readerMetaRows(msg, m.clock())
	out := make([]string, 0, count)
	for _, row := range rows[:min(count, len(rows))] {
		value := sanitizeCellText(row.value)
		colour := p.Text
		switch row.tone {
		case toneWarning:
			colour = p.Danger
		case toneGood:
			colour, value = p.OK, glyphCheck+" "+value
		case toneQuiet:
			colour = p.SubText
		case toneNormal:
		}
		parts := []rowPart{readerLabel(m, strings.ToLower(row.label), labelW), {text: value, fg: colour}}
		out = append(out, strings.Repeat(" ", readerSides)+renderParts(fitParts(parts, inner)))
	}
	return out
}

// readerDateLayout is the from-row date of D and R: one form for the same
// field in both (`Mon 9 Nov 2026 18:20`, the day without a leading zero as
// on R's rails).
const readerDateLayout = "Mon 2 Jan 2006 15:04"

// renderReaderBody is the body area: the text column scrolled by the
// viewport and, with the side column, the faint divider and LINKS and FILES
// beside it.
func renderReaderBody(m Model, msg *models.Message, g readerGeometry, width int) []string {
	if g.bodyRows < 1 {
		return nil
	}
	content := m.wrappedBody
	if m.renderedBodyID != msg.ID || m.wrappedBodyWidth != g.wrapW || m.wrappedBodyExpand != m.expandURLs {
		// A stale cache (the sync has not run for this size yet) draws the
		// text without the sections rather than nothing.
		content = renderReaderDocument(m.currentMessageDocument(), g.wrapW, m.expandURLs, m.readerRenderOpts()).body
	}
	lines := strings.Split(content, "\n")
	offset := clampInt(m.contentViewport.YOffset, 0, max(len(lines)-g.bodyRows, 0))
	var side []string
	if g.sideShown {
		side = renderSideColumn(m, msg, g)
	}
	text := sgrOpen(lipgloss.NewStyle().Foreground(m.styles.Palette.Text))
	divider := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint).Render(glyphFrameV)
	out := make([]string, 0, g.bodyRows)
	for i := range g.bodyRows {
		line := ""
		if offset+i < len(lines) {
			line = lines[offset+i]
		}
		if line != "" && text != "" {
			line = text + line + "\x1b[0m"
		}
		row := strings.Repeat(" ", readerSides) + padCells(ansi.Truncate(line, g.textW, ""), g.textW)
		if g.sideShown {
			sideRow := ""
			if i < len(side) {
				sideRow = side[i]
			}
			row += divider + "  " + padCells(ansi.Truncate(sideRow, g.sideW, ""), g.sideW)
		}
		out = append(out, ansi.Truncate(row, width, ""))
	}
	return out
}

// renderSideColumn is the side column's rows (spec-rw §1.7): LINKS, a blank
// row, FILES, laid out to end two cells before the edge. When they need more
// rows than the body has, FILES stays whole and LINKS is cut, ending in
// `⋯ N more   L links`.
func renderSideColumn(m Model, msg *models.Message, g readerGeometry) []string {
	w := max(g.sideW-2, 1)
	groups := readerLinkGroups(m, msg, w)
	files := readerFileRows(m, msg, w)
	var links []string
	for _, group := range groups {
		links = append(links, group...)
	}
	need := len(files)
	if len(groups) > 0 {
		need += 1 + len(links)
		if len(files) > 0 {
			need++
		}
	}
	if need <= g.bodyRows || len(groups) == 0 {
		return joinSections(readerLinksSection(m, msg, w, links), files)
	}
	budget := g.bodyRows - len(files) - 1 // the LINKS title
	if len(files) > 0 {
		budget-- // the blank row between the sections
	}
	var kept []string
	shown := 0
	for _, group := range groups {
		if len(kept)+len(group) > budget-1 {
			break
		}
		kept = append(kept, group...)
		shown++
	}
	if shown == 0 {
		// No room for a link: the section is its heading alone, with the
		// count and the key that lists them (`LINKS   3 · L links`).
		if budget >= 0 {
			return joinSections([]string{readerLinksHeading(m, msg, w)}, files)
		}
		return files
	}
	kept = append(kept, overflowRow(m, len(groups)-shown, "L", "links", w))
	return joinSections(readerLinksSection(m, msg, w, kept), files)
}

// joinSections puts a blank row between the LINKS and FILES rows.
func joinSections(links, files []string) []string {
	if len(links) == 0 || len(files) == 0 {
		return append(links, files...)
	}
	return append(append(links, ""), files...)
}

// readerLinksSection is the LINKS title row (the count on the right) over
// rows, or nothing without links.
func readerLinksSection(m Model, msg *models.Message, width int, rows []string) []string {
	notes := m.readerNotesFor(msg.ID)
	if len(notes) == 0 {
		return nil
	}
	return append([]string{readerSectionTitle(m, "LINKS", len(notes), width)}, rows...)
}

// readerLinksHeading is the LINKS title with the count and `· L links` on
// the right, for a section with no room for its links.
func readerLinksHeading(m Model, msg *models.Message, width int) string {
	p := m.styles.Palette
	count := strconv.Itoa(len(m.readerNotesFor(msg.ID)))
	return spreadParts([]rowPart{{text: "LINKS", fg: p.SubText, bold: true}}, []rowPart{
		{text: count + " " + glyphDot + " L", fg: p.SubText}, {text: " links", fg: p.Text},
	}, width)
}

// readerSectionTitle is `LINKS` / `FILES` in bold muted with the count in
// muted at the right end.
func readerSectionTitle(m Model, name string, count, width int) string {
	p := m.styles.Palette
	return spreadParts([]rowPart{{text: name, fg: p.SubText, bold: true}}, []rowPart{{text: strconv.Itoa(count), fg: p.SubText}}, width)
}

// shortURL is a link's destination without the scheme and, as asked,
// without `www.` (D's form) or a trailing slash (R's form).
func shortURL(raw string, stripWWW, stripSlash bool) string {
	short := raw
	for _, prefix := range []string{"https://", "http://"} {
		if len(short) >= len(prefix) && strings.EqualFold(short[:len(prefix)], prefix) {
			short = short[len(prefix):]
			break
		}
	}
	if stripWWW && len(short) >= 4 && strings.EqualFold(short[:4], "www.") {
		short = short[4:]
	}
	if stripSlash {
		short = strings.TrimSuffix(short, "/")
	}
	return sanitizeCellText(short)
}

// readerShortURL is R's form of a link's destination: no scheme, no
// trailing slash.
func readerShortURL(raw string) string { return shortURL(raw, false, true) }

// warnedLinkRows are a misleading link's rows, the same in D's and R's LINKS
// (boards D and R): `[3] calendar.example.com (!)` with `[3]` and `(!)` in
// danger and the text the sender chose in muted, then `    →
// track.example.net: text names another site` in danger. A host spelled with
// non-Latin letters shows its destination and says so instead.
func warnedLinkRows(m Model, note readerNote, width int) []string {
	p := m.styles.Palette
	number := "[" + strconv.Itoa(note.number) + "]"
	host := sanitizeCellText(displayHost(note.url))
	shown := sanitizeCellText(note.label)
	reason := "text names another site"
	if !note.misleading {
		shown = readerShortURL(note.url)
		reason = "non-Latin letters in address"
	}
	tail := []rowPart{{text: " ", fg: p.Text}, {text: "(!)", fg: p.Danger}}
	label := fitParts([]rowPart{{text: shown, fg: p.SubText}}, max(width-lipgloss.Width(number)-1-partsWidth(tail), 1))
	first := append(append([]rowPart{{text: number, fg: p.Danger}, {text: " ", fg: p.Text}}, label...), tail...)
	// The warning is never cut: it wraps under the arrow.
	rows := []string{renderParts(fitParts(first, width))}
	danger := lipgloss.NewStyle().Foreground(p.Danger)
	warning := glyphArrow + " " + host + ": " + reason
	for i, line := range strings.Split(ansi.Wrap(warning, max(width-6, 1), ""), "\n") {
		indent := "      "
		if i == 0 {
			indent = "    "
		}
		rows = append(rows, danger.Render(ansi.Truncate(indent+strings.TrimSpace(line), width, "")))
	}
	return rows
}

// linkFoldMin is how many links to one host fold into a single LINKS row.
const linkFoldMin = 3

// linkEntry is one entry of a LINKS section: a numbered link, or — numbers
// set — every link to one host.
type linkEntry struct {
	note    readerNote
	numbers []int
	host    string
}

// linkEntries are the entries LINKS lists for notes. When linkFoldMin or more
// links go to one host, they fold into one `[1–41] host` entry where the first
// of them stood: a newsletter routes every link through its click tracker, and
// forty rows of one host say less than one. A misleading link or a non-Latin
// host never folds — its warning keeps its own rows — and the full list stays
// a key away (L).
func linkEntries(notes []readerNote) []linkEntry {
	count := map[string]int{}
	for _, note := range notes {
		if !note.misleading && !note.nonLatin {
			count[normalizeHost(urlHost(note.url))]++
		}
	}
	entries := make([]linkEntry, 0, len(notes))
	folded := map[string]int{} // host → its entry
	for _, note := range notes {
		host := normalizeHost(urlHost(note.url))
		if note.misleading || note.nonLatin || host == "" || count[host] < linkFoldMin {
			entries = append(entries, linkEntry{note: note})
			continue
		}
		if i, ok := folded[host]; ok {
			entries[i].numbers = append(entries[i].numbers, note.number)
			continue
		}
		folded[host] = len(entries)
		entries = append(entries, linkEntry{note: note, numbers: []int{note.number}, host: host})
	}
	return entries
}

// numberRanges writes ascending numbers as ranges: `1–3,5,7–9`.
func numberRanges(numbers []int) string {
	var sb strings.Builder
	for i := 0; i < len(numbers); {
		j := i
		for j+1 < len(numbers) && numbers[j+1] == numbers[j]+1 {
			j++
		}
		if sb.Len() > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(numbers[i]))
		if j > i {
			sb.WriteString("–")
			sb.WriteString(strconv.Itoa(numbers[j]))
		}
		i = j + 1
	}
	return sb.String()
}

// foldedLinkRow is a folded entry's row: `[1–41] api.example.com`.
func foldedLinkRow(m Model, entry linkEntry, width int) string {
	p := m.styles.Palette
	return renderParts(fitParts([]rowPart{
		{text: "[" + numberRanges(entry.numbers) + "]", fg: p.Primary}, {text: " ", fg: p.Text},
		{text: sanitizeCellText(entry.host), fg: p.SubText},
	}, width))
}

// readerLinkGroups are the rows of each LINKS entry (linkEntries) at width
// cells: one row `[1] docs.example.com/…` (the full URL over continuation
// rows indented 4 with U on, which lists every link apart), one `[1–41]
// host` row for a folded host, or two rows for a misleading link (`[3]
// calendar.example.com (!)` and `    → track.example.net: text names another
// site`, in danger) or a host spelled with non-Latin letters.
func readerLinkGroups(m Model, msg *models.Message, width int) [][]string {
	p := m.styles.Palette
	notes := m.readerNotesFor(msg.ID)
	var entries []linkEntry
	if m.expandURLs {
		for _, note := range notes {
			entries = append(entries, linkEntry{note: note})
		}
	} else {
		entries = linkEntries(notes)
	}
	groups := make([][]string, 0, len(entries))
	for _, entry := range entries {
		note := entry.note
		number := "[" + strconv.Itoa(note.number) + "]"
		switch {
		case len(entry.numbers) > 1:
			groups = append(groups, []string{foldedLinkRow(m, entry, width)})
		case note.misleading || note.nonLatin:
			groups = append(groups, warnedLinkRows(m, note, width))
		case m.expandURLs:
			full := sanitizeCellText(note.url)
			prefix := []rowPart{{text: number, fg: p.Primary}, {text: " ", fg: p.Text}}
			var rows []string
			for full != "" {
				chunk := ansi.Truncate(full, max(width-partsWidth(prefix), 1), "")
				if chunk == "" {
					_, size := utf8.DecodeRuneInString(full)
					chunk = full[:size]
				}
				rows = append(rows, renderParts(append(prefix, rowPart{text: chunk, fg: p.SubText})))
				full = full[len(chunk):]
				prefix = []rowPart{{text: "    ", fg: p.Text}}
			}
			groups = append(groups, rows)
		default:
			parts := []rowPart{{text: number, fg: p.Primary}, {text: " ", fg: p.Text}, {text: readerShortURL(note.url), fg: p.SubText}}
			groups = append(groups, []string{renderParts(fitParts(parts, width))})
		}
	}
	return groups
}

// readerFileRows is the FILES section at width cells: the title, one row per
// file (its name in text, the size right-aligned in a field as wide as the
// widest size, at least 6), and `s save all   v pick one`.
func readerFileRows(m Model, msg *models.Message, width int) []string {
	files := m.readerFiles(msg.ID)
	if len(files) == 0 {
		return nil
	}
	p := m.styles.Palette
	sizes := make([]string, len(files))
	field := 6
	for i, file := range files {
		sizes[i] = sizeLabel(int(file.Size))
		field = max(field, lipgloss.Width(sizes[i]))
	}
	rows := []string{readerSectionTitle(m, "FILES", len(files), width)}
	for i, file := range files {
		size := []rowPart{{text: strings.Repeat(" ", field-lipgloss.Width(sizes[i])) + sizes[i], fg: p.SubText}}
		name := fitParts([]rowPart{{text: sanitizeCellText(file.Filename), fg: p.Text}}, max(width-field-2, 1))
		rows = append(rows, spreadParts(name, size, width))
	}
	rows = append(rows, renderParts(fitParts([]rowPart{
		{text: "s", fg: p.SubText}, {text: " save all   ", fg: p.Text},
		{text: "v", fg: p.SubText}, {text: " pick one", fg: p.Text},
	}, width)))
	return rows
}

// readerSectionsUnder are LINKS and FILES for the text column (below 120
// columns, or whenever the side column is not drawn): a blank row, LINKS, a
// blank row, FILES, at width cells. They scroll with the text.
func readerSectionsUnder(m Model, msg *models.Message, width int) []string {
	var links []string
	for _, group := range readerLinkGroups(m, msg, width) {
		links = append(links, group...)
	}
	sections := joinSections(readerLinksSection(m, msg, width, links), readerFileRows(m, msg, width))
	if len(sections) == 0 {
		return nil
	}
	return append([]string{""}, sections...)
}

// readerPeople counts the distinct senders of a conversation: addresses
// compared case-insensitively, the user's own addresses as one person.
func readerPeople(thread []*models.Message, own map[string]bool) int {
	seen := map[string]bool{}
	for _, msg := range thread {
		if msg == nil {
			continue
		}
		address := strings.ToLower(strings.TrimSpace(format.ExtractEmail(msg.From)))
		if address == "" {
			address = strings.ToLower(strings.TrimSpace(msg.From))
		}
		if own[address] {
			address = "\x00me"
		}
		seen[address] = true
	}
	return len(seen)
}
