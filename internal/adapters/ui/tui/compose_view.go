package tui

import (
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	rw "github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// composeFieldRow is one header field row of W (spec-rw §3.3).
type composeFieldRow int

const (
	rowTo composeFieldRow = iota
	rowCc
	rowBcc
	rowSubject
	rowFiles
)

// W's geometry constants (spec-rw §3).
const (
	// composeTextMax is the widest the body text runs.
	composeTextMax = 100
	// composeValueCol is where the field values start (after `▌  label    `).
	composeValueCol = 12
	// composeLabelCells is the field label's padded width.
	composeLabelCells = 9
	// composeMinEditor is the fewest body rows W keeps by dropping spacing
	// and rows above it.
	composeMinEditor = 3
	// composeUnlaidWidth is the body's wrap width before the first size.
	composeUnlaidWidth = 40
)

// configureComposeInputs styles the field inputs and the AI block's input
// for W: no prompt, text on the surface of the focused row, an accent
// cursor.
func (m *Model) configureComposeInputs() {
	p := m.styles.Palette
	for _, input := range []*textinput.Model{&m.toInput, &m.ccInput, &m.subjectInput} {
		input.Prompt = ""
		input.TextStyle = lipgloss.NewStyle().Foreground(p.Text).Background(p.Surface)
		input.PlaceholderStyle = lipgloss.NewStyle().Foreground(p.SubText).Background(p.Surface)
		input.Cursor.Style = lipgloss.NewStyle().Foreground(p.Highlight)
		input.Cursor.TextStyle = lipgloss.NewStyle().Foreground(p.Text).Background(p.Surface)
	}
	m.aiPromptInput.Prompt = ""
	m.aiPromptInput.Placeholder = aiRequestPlaceholder
	m.aiPromptInput.TextStyle = lipgloss.NewStyle().Foreground(p.Text)
	m.aiPromptInput.PlaceholderStyle = lipgloss.NewStyle().Foreground(p.SubText)
	m.aiPromptInput.Cursor.Style = lipgloss.NewStyle().Foreground(p.Highlight)
	m.bodyInput.Prompt = ""
	m.bodyInput.ShowLineNumbers = false
}

// layoutCompose sizes the stored inputs for the terminal: the body's wrap
// width and height, the field widths and the AI input. It runs when compose
// opens, on a resize and when the AI block changes size, so cursor movement
// by visual row follows what is drawn.
func (m *Model) layoutCompose() {
	m.bodyInput.Prompt = ""
	m.bodyInput.ShowLineNumbers = false
	if m.width <= 0 || m.height <= 0 {
		m.bodyInput.SetWidth(composeUnlaidWidth)
		return
	}
	g := composeGeom(*m)
	m.bodyInput.SetWidth(g.textW)
	m.bodyInput.SetHeight(max(g.editor, 1))
	m.sizeComposeFieldInputs()
	fitComposeInput(&m.aiPromptInput, aiPromptWidth(*m, m.width, g.aiCollapsed))
	m.syncComposeBody()
}

// setBodyValueAt replaces the body and puts the cursor at logical line line,
// rune column col.
func (m *Model) setBodyValueAt(value string, line, col int) {
	lines := strings.Split(value, "\n")
	line = max(0, min(line, len(lines)-1))
	runes := []rune(lines[line])
	col = max(0, min(col, len(runes)))
	before := strings.Join(append(append([]string{}, lines[:line]...), string(runes[:col])), "\n")
	after := strings.TrimPrefix(value, before)
	m.bodyInput.SetValue(after)
	m.moveReplyCursorToStart()
	m.bodyInput.InsertString(before)
	m.syncComposeBody()
}

// composeRow is one display row of the body: the runes the textarea wraps
// the logical line into at the wrap width, which logical line it belongs to,
// whether it is part of the quote, and whether it is a blank line between
// the user's last line and the quote (drawn plain, as the board leaves the
// separator above the quote).
type composeRow struct {
	runes []rune
	line  int
	quote bool
	gap   bool
	// marker is the quote marker (`> `, `>> `) drawn in front of a
	// soft-wrapped continuation row of a quoted line, so every row of the
	// quote carries it; it is never part of the value.
	marker string
}

// composeWrapCacheMax bounds the wrap cache; it starts over when full.
const composeWrapCacheMax = 8192

// composeWrapCache remembers how each logical line of the body wraps at the
// current width, so a keystroke in a long body does not wrap every line
// again (Update and View both need the rows). It is shared by the copies of
// the model, as the textarea's own memo is; nil means no cache.
type composeWrapCache struct {
	width int
	rows  map[string][][]rune
}

func newComposeWrapCache() *composeWrapCache {
	return &composeWrapCache{rows: map[string][][]rune{}}
}

// wrap is textareaWrap(line, width), from the cache when it can be. The rows
// it returns are shared and must not be changed.
func (c *composeWrapCache) wrap(line string, width int) [][]rune {
	width = max(width, 1)
	if c == nil {
		return textareaWrap([]rune(line), width)
	}
	if c.width != width || len(c.rows) >= composeWrapCacheMax {
		c.width = width
		c.rows = make(map[string][][]rune, len(c.rows))
	}
	if rows, ok := c.rows[line]; ok {
		return rows
	}
	rows := textareaWrap([]rune(line), width)
	c.rows[line] = rows
	return rows
}

// classifyComposeRowsWith wraps the body's logical lines exactly as the
// textarea does and marks every row from the quote boundary on (a logical
// line index, -1 for none) as quote, and the blank lines just above the
// boundary as the gap. It replaces classifying the textarea's View rows
// (plan §6.3, see the S4 report): the rows are drawn from the value, so a
// blank line and the textarea's end-of-buffer padding can not be confused.
func classifyComposeRowsWith(cache *composeWrapCache, lines []string, width, boundary int) []composeRow {
	gapFrom := boundary
	for boundary >= 0 && gapFrom > 0 && strings.TrimSpace(lines[gapFrom-1]) == "" {
		gapFrom--
	}
	rows := make([]composeRow, 0, len(lines))
	for index, line := range lines {
		quote := boundary >= 0 && index >= boundary
		gap := !quote && boundary >= 0 && index >= gapFrom
		marker := ""
		if quote {
			marker = quoteMarker(line)
		}
		for part, wrapped := range cache.wrap(line, width) {
			row := composeRow{runes: wrapped, line: index, quote: quote, gap: gap}
			if part > 0 {
				row.marker = marker
			}
			rows = append(rows, row)
		}
	}
	return rows
}

// quoteMarker is a quoted line's leading `>` run with one space after it
// (`> `, `>> `, `> > `), or "" for a line that does not start with `>`.
func quoteMarker(line string) string {
	if !strings.HasPrefix(line, ">") {
		return ""
	}
	end := 0
	for end < len(line) && (line[end] == '>' || line[end] == ' ') {
		end++
	}
	return strings.TrimRight(line[:end], " ") + " "
}

// composeLeadCells is the width of the gutter in front of every body row.
const composeLeadCells = 3

// fitQuoteMarker is marker cut down to room cells, the spare cells between
// the wrap width and the row's end: the full marker when it fits, else a run
// of `>` with a space after it as wide as room allows (`> ` at the usual two
// spare cells), so a continuation row of a deep quote still shows it is
// quoted without hiding body text.
func fitQuoteMarker(marker string, room int) string {
	switch {
	case marker == "" || room <= 0:
		return ""
	case lipgloss.Width(marker) <= room:
		return marker
	case room == 1:
		return ">"
	}
	depth := strings.Count(marker, ">")
	return strings.Repeat(">", min(depth, room-1)) + " "
}

// composeCursorRowWith is the display row the textarea's cursor is on.
func composeCursorRowWith(cache *composeWrapCache, lines []string, width, line, rowOffset int) int {
	row := 0
	for index := 0; index < line && index < len(lines); index++ {
		row += len(cache.wrap(lines[index], width))
	}
	return row + rowOffset
}

// composeWindowOffset is the first body row shown: the previous offset moved
// just enough to keep the cursor row visible, within the rows there are.
func composeWindowOffset(offset, cursor, height, total int) int {
	if height <= 0 {
		return 0
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+height {
		offset = cursor - height + 1
	}
	return max(0, min(offset, total-height))
}

// syncComposeBody keeps composeBodyOffset so the cursor row is on screen.
func (m *Model) syncComposeBody() {
	if m.state != stateCompose {
		return
	}
	g := composeGeom(*m)
	lines := strings.Split(m.bodyInput.Value(), "\n")
	width := m.bodyInput.Width()
	total := 0
	for _, line := range lines {
		total += len(m.composeWrap.wrap(line, width))
	}
	cursor := composeCursorRowWith(m.composeWrap, lines, width, m.bodyInput.Line(), m.bodyInput.LineInfo().RowOffset)
	m.composeBodyOffset = composeWindowOffset(m.composeBodyOffset, cursor, max(g.editor, 1), total)
}

// textareaWrap is bubbles v0.21.0 textarea's wrap (MIT, Copyright (c) 2020
// Charmbracelet, Inc), copied because it is private: W draws the body rows
// itself and must break them where the textarea moves its cursor.
//
//nolint:nestif // kept as upstream wrote it.
func textareaWrap(runes []rune, width int) [][]rune {
	var (
		lines  = [][]rune{{}}
		word   = []rune{}
		row    int
		spaces int
	)
	for _, r := range runes {
		if unicode.IsSpace(r) {
			spaces++
		} else {
			word = append(word, r)
		}
		if spaces > 0 {
			if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces > width {
				row++
				lines = append(lines, []rune{})
			}
			lines[row] = append(lines[row], word...)
			lines[row] = append(lines[row], []rune(strings.Repeat(" ", spaces))...)
			spaces = 0
			word = nil
		} else {
			lastCharLen := rw.RuneWidth(word[len(word)-1])
			if uniseg.StringWidth(string(word))+lastCharLen > width {
				if len(lines[row]) > 0 {
					row++
					lines = append(lines, []rune{})
				}
				lines[row] = append(lines[row], word...)
				word = nil
			}
		}
	}
	if uniseg.StringWidth(string(lines[row]))+uniseg.StringWidth(string(word))+spaces >= width {
		lines = append(lines, []rune{})
		lines[row+1] = append(lines[row+1], word...)
		spaces++
		lines[row+1] = append(lines[row+1], []rune(strings.Repeat(" ", spaces))...)
	} else {
		lines[row] = append(lines[row], word...)
		spaces++
		lines[row] = append(lines[row], []rune(strings.Repeat(" ", spaces))...)
	}
	return lines
}

// renderCompose draws W at the terminal size: exactly m.height rows of
// m.width cells (spec-rw §3).
func renderCompose(m Model) string {
	w, h := m.width, m.height
	rows := []string{fitBlock(composeHeader(m, w), w, min(headerRows, h))}
	if mid := h - headerRows - 1; mid > 0 {
		rows = append(rows, fitBlock(strings.Join(composeMiddle(m, w), "\n"), w, mid))
	}
	if h > headerRows {
		rows = append(rows, fitBlock(renderKeyLine(m, w), w, 1))
	}
	return strings.Join(rows, "\n")
}

// composeMiddle is everything between the header and the key line.
func composeMiddle(m Model, w int) []string {
	if m.activeDraft == nil {
		return []string{"", " " + lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render("Loading draft...")}
	}
	g := composeGeom(m)
	var rows []string
	if g.blankTop {
		rows = append(rows, "")
	}
	for _, field := range g.fields {
		rows = append(rows, composeFieldLine(m, g, field, w))
	}
	if g.rule {
		rule := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint).Render(strings.Repeat(glyphRuleThin, max(w-2, 0)))
		rows = append(rows, " "+rule)
	}
	if g.blankAfterRule {
		rows = append(rows, "")
	}
	rows = append(rows, composeBodyLines(m, g, w)...)
	if g.aiRows > 0 {
		rows = append(rows, renderAIBlock(m, w, g.aiCollapsed)...)
	}
	if g.blankAboveKeys {
		rows = append(rows, "")
	}
	return rows
}

// composeHeaderLabel maps composeTitle to the header's label (D39).
func composeHeaderLabel(title string) string {
	switch strings.TrimSpace(title) {
	case "Reply", "AI Reply":
		return "Reply"
	case "Reply all", "AI Reply all":
		return "Reply all"
	case "Forward":
		return "Forward"
	case "Draft":
		return "Draft"
	}
	return "Compose"
}

// composeSender is the account the draft is sent from and its address.
func composeSender(m Model) (string, string) {
	if m.activeDraft == nil {
		return "", ""
	}
	accountID := firstNonEmptyTrimmed(m.activeDraft.AccountID, m.defaultAcctID)
	return accountID, strings.TrimSpace(m.senderForAccount(accountID))
}

// composeHeader is W's two header rows: ` postero` and the label, with
// `from <account> <addr> ▾` at the right end (the account selector, on a
// surface while focused); then the ruler with the label underlined and
// `draft saved HH:MM` for a stored draft with nothing unsaved.
func composeHeader(m Model, w int) string {
	p := m.styles.Palette
	bold := lipgloss.NewStyle().Bold(true).Foreground(p.Text)
	faint := lipgloss.NewStyle().Foreground(p.Faint)
	label := " " + composeHeaderLabel(m.composeTitle) + " "
	left := bold.Render(brandText) + strings.Repeat(" ", max(brandBlock-len(brandText), 0)) + bold.Render(label)

	right := ""
	for _, candidate := range composeFromSegments(m) {
		if lipgloss.Width(left)+1+lipgloss.Width(candidate) <= w {
			right = candidate
			break
		}
	}
	row0 := padCells(left, max(w-lipgloss.Width(right), 0)) + right

	labelW := lipgloss.Width(label)
	ruler := faint.Render(strings.Repeat(glyphRuleThin, brandBlock)) +
		lipgloss.NewStyle().Foreground(p.Highlight).Render(strings.Repeat(glyphRuleThick, labelW))
	saved := ""
	if stamp := composeSavedStamp(m); stamp != "" {
		saved = lipgloss.NewStyle().Foreground(p.SubText).Render(" draft saved "+stamp+" ") + faint.Render(strings.Repeat(glyphRuleThin, 2))
	}
	fill := w - brandBlock - labelW - lipgloss.Width(saved)
	if fill < 1 {
		saved, fill = "", w-brandBlock-labelW
	}
	ruler += faint.Render(strings.Repeat(glyphRuleThin, max(fill, 0))) + saved
	return row0 + "\n" + ruler
}

// composeFromSegments are the forms of the header's account selector,
// widest first: `from work <addr> ▾ `, then `from work ▾ `.
func composeFromSegments(m Model) []string {
	p := m.styles.Palette
	account, address := composeSender(m)
	if account == "" && address == "" {
		return nil
	}
	focused := m.focusIndex == focusAccount && m.aiBlock != aiRequest
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	accountStyle := lipgloss.NewStyle().Foreground(accountColor(m, account))
	if focused {
		muted = muted.Background(p.Surface)
		accountStyle = accountStyle.Background(p.Surface).Bold(true)
	}
	segment := func(withAddress bool) string {
		out := muted.Render("from ")
		switch {
		case account == "":
			out += accountStyle.Render(address)
		case withAddress && address != "":
			out += accountStyle.Render(account) + muted.Render(" <"+address+">")
		default:
			out += accountStyle.Render(account)
		}
		return out + muted.Render(" "+glyphDropDown+" ")
	}
	return []string{segment(true), segment(false)}
}

// composeSavedStamp is the time a stored draft was last saved, "" while it
// has unsaved changes or was never stored (D36).
func composeSavedStamp(m Model) string {
	if m.activeDraft == nil || strings.TrimSpace(m.activeDraft.ID) == "" || m.hasUnsavedComposeChanges() {
		return ""
	}
	at := m.composeSavedAt
	if at.IsZero() {
		at = m.activeDraft.Date
	}
	if at.IsZero() {
		return ""
	}
	return at.In(time.Local).Format("15:04")
}

// composeFieldLine draws one field row: `▌` and the surface when focused,
// the muted label, the value (the input while it is edited), and the
// recipient completions right-aligned on a to or cc row being typed into.
func composeFieldLine(m Model, g composeGeometry, field composeFieldRow, w int) string {
	p := m.styles.Palette
	target, focusable := composeFieldFocus(field)
	focused := focusable && m.focusIndex == target && m.aiBlock != aiRequest
	base := lipgloss.NewStyle()
	if focused {
		base = base.Background(p.Surface)
	}
	muted := base.Foreground(p.SubText)
	text := base.Foreground(p.Text)

	gutter := base.Render(" ")
	if focused {
		gutter = base.Foreground(p.Highlight).Render(glyphBar)
	}
	names := map[composeFieldRow]string{rowTo: "to", rowCc: "cc", rowBcc: "bcc", rowSubject: "subject", rowFiles: "files"}
	line := gutter + base.Render("  ") + muted.Render(padCells(names[field], composeLabelCells))

	hint := composeFieldHint(m, field, focused, muted, text, g.valueW)
	valueRoom := composeValueRoom(g.valueW, hint)

	var value string
	switch {
	case focused && m.composeEditing:
		input := m.subjectInput
		switch field {
		case rowTo:
			input = m.toInput
		case rowCc:
			input = m.ccInput
		case rowBcc, rowSubject, rowFiles:
		}
		// Update sizes the stored input the same way
		// (sizeComposeFieldInputs); this only matters for a model that
		// skipped it, and works on the copy.
		fitComposeInput(&input, valueRoom-1)
		value = ansi.Truncate(input.View(), valueRoom, "")
	case field == rowSubject:
		value = text.Render(ansi.Truncate(sanitizeCellText(m.activeDraft.Subject), valueRoom, "…"))
	case field == rowFiles:
		value = composeFilesValue(m, muted, valueRoom)
	default:
		recipients := m.activeDraft.To
		switch field {
		case rowCc:
			recipients = m.activeDraft.Cc
		case rowBcc:
			recipients = m.activeDraft.Bcc
		case rowTo, rowSubject, rowFiles:
		}
		value = composeRecipientsValue(recipients, text, muted, valueRoom)
	}
	line += value
	if hint != "" {
		// The gap before the hint is on the row's surface (spec-rw §3.3).
		end := w - 2 - lipgloss.Width(hint)
		line = ansi.Truncate(line, end, "")
		if pad := end - lipgloss.Width(line); pad > 0 {
			line += base.Render(strings.Repeat(" ", pad))
		}
		line += hint
	}
	line = ansi.Truncate(line, w, "")
	if focused {
		if pad := w - lipgloss.Width(line); pad > 0 {
			line += base.Render(strings.Repeat(" ", pad))
		}
	}
	return line
}

// composeFieldHint is the recipient completions, `tab a@b · c@d`, shown
// right-aligned on the focused to or cc row; "" for any other row.
//
// The hint is the first thing to give way: the value keeps
// composeHintValueMin cells, the hint is cut with `…` to what is left of the
// value column, and it goes when fewer than composeHintMin cells remain.
func composeFieldHint(m Model, field composeFieldRow, focused bool, muted, text lipgloss.Style, valueW int) string {
	if !focused || (field != rowTo && field != rowCc) {
		return ""
	}
	suggestions := m.recipientSuggestions()
	if len(suggestions) == 0 {
		return ""
	}
	room := valueW - 2 - composeHintValueMin
	if room < composeHintMin {
		return ""
	}
	hint := muted.Render("tab ") + text.Render(sanitizeCellText(strings.Join(suggestions, " "+glyphDot+" ")))
	return ansi.Truncate(hint, room, "…")
}

// composeHintValueMin is what a to or cc value keeps beside the completion
// hint; composeHintMin is the narrowest hint worth showing.
const (
	composeHintValueMin = 10
	composeHintMin      = 10
)

// composeValueRoom is the cells a field value gets: the value column, less
// the hint and the 2-cell gap before it when a hint shows.
func composeValueRoom(valueW int, hint string) int {
	if hint == "" {
		return valueW
	}
	return max(valueW-lipgloss.Width(hint)-2, 1)
}

// fitComposeInput sets a field input's width and windows its value again
// for it, so the cursor stays in view. textinput only re-windows when the
// cursor leaves the window, which a narrower width alone does not do: move
// the cursor to the end (a window that ends there) and back.
func fitComposeInput(input *textinput.Model, width int) {
	width = max(width, 1)
	if input.Width == width {
		return
	}
	pos := input.Position()
	input.Width = width
	input.CursorEnd()
	input.SetCursor(pos)
}

// sizeComposeFieldInputs sizes the stored to, cc and subject inputs to the
// width they are drawn at: the value column, less the recipient hint on the
// focused row. Update runs it after every message in compose, so the
// input's own windowing on the next key uses the drawn width.
func (m *Model) sizeComposeFieldInputs() {
	if m.width <= 0 || m.activeDraft == nil {
		return
	}
	valueW := max(m.width-composeValueCol-2, 1)
	plain := lipgloss.NewStyle()
	for _, field := range []composeFieldRow{rowTo, rowCc, rowSubject} {
		target, _ := composeFieldFocus(field)
		focused := m.focusIndex == target && m.aiBlock != aiRequest
		width := composeValueRoom(valueW, composeFieldHint(*m, field, focused, plain, plain, valueW)) - 1
		switch field {
		case rowTo:
			fitComposeInput(&m.toInput, width)
		case rowCc:
			fitComposeInput(&m.ccInput, width)
		case rowSubject:
			fitComposeInput(&m.subjectInput, width)
		case rowBcc, rowFiles:
		}
	}
}

// composeFieldFocus is the focus index of a field row; bcc and files are
// read-only rows that focus skips (D35).
func composeFieldFocus(field composeFieldRow) (int, bool) {
	switch field {
	case rowTo:
		return focusTo, true
	case rowCc:
		return focusCc, true
	case rowSubject:
		return focusSubject, true
	case rowBcc, rowFiles:
	}
	return 0, false
}

// composeRecipientsValue shows recipients as `Name <addr>`: the name in
// text, the address muted, joined with `, `.
func composeRecipientsValue(values []string, text, muted lipgloss.Style, room int) string {
	parts := make([]string, 0, len(values))
	for _, raw := range trimRecipients(values) {
		parsed, err := mail.ParseAddress(raw)
		switch {
		case err != nil:
			parts = append(parts, text.Render(sanitizeCellText(raw)))
		case strings.TrimSpace(parsed.Name) != "":
			parts = append(parts, text.Render(sanitizeCellText(parsed.Name))+muted.Render(" <"+sanitizeCellText(parsed.Address)+">"))
		default:
			parts = append(parts, text.Render(sanitizeCellText(parsed.Address)))
		}
	}
	return ansi.Truncate(strings.Join(parts, text.Render(", ")), room, "…")
}

// composeFilesValue lists the draft's files with their sizes, or a muted `—`
// and how to add one.
func composeFilesValue(m Model, muted lipgloss.Style, room int) string {
	infos := attachmentInfos(m.activeDraft)
	names := make([]string, 0, len(infos))
	for _, info := range infos {
		if strings.TrimSpace(info.Filename) != "" {
			names = append(names, sanitizeCellText(info.Filename)+" "+sizeLabel(int(info.Size)))
		}
	}
	if len(names) == 0 {
		return muted.Render(ansi.Truncate(glyphDash+"   :attach adds a file", room, "…"))
	}
	return muted.Render(ansi.Truncate(strings.Join(names, ", "), room, "…"))
}

// composeBodyLines draws the editor's g.editor rows (D37): the user's text
// behind the accent `▌` gutter on the surface while the body is focused,
// the quote muted with no background, and the cursor as an accent block.
func composeBodyLines(m Model, g composeGeometry, w int) []string {
	p := m.styles.Palette
	value := m.bodyInput.Value()
	lines := strings.Split(value, "\n")
	width := m.bodyInput.Width()
	rows := classifyComposeRowsWith(m.composeWrap, lines, width, quoteBoundaryLine(value))
	cursor := composeCursorRowWith(m.composeWrap, lines, width, m.bodyInput.Line(), m.bodyInput.LineInfo().RowOffset)
	offset := composeWindowOffset(m.composeBodyOffset, cursor, max(g.editor, 1), len(rows))

	bodyFocused := m.focusIndex == focusBody && m.aiBlock != aiRequest
	surface := lipgloss.NewStyle().Background(p.Surface)
	out := make([]string, 0, g.editor)
	for index := offset; index < offset+g.editor; index++ {
		if index >= len(rows) {
			out = append(out, "")
			continue
		}
		row := rows[index]
		textStyle := lipgloss.NewStyle().Foreground(p.Text)
		if row.quote {
			textStyle = lipgloss.NewStyle().Foreground(p.SubText)
		}
		lead := "   "
		// The blank separator above the quote stays plain unless the
		// cursor is on it (spec-rw §3.4, the board's rows 10–15).
		gutter := !row.quote && bodyFocused && (!row.gap || row.line == m.bodyInput.Line())
		if gutter {
			textStyle = textStyle.Background(p.Surface)
			lead = surface.Foreground(p.Highlight).Render(glyphBar) + surface.Render("  ")
		}
		text := composeRowText(row.runes, textStyle, -1, p)
		if bodyFocused && index == cursor {
			text = composeRowText(row.runes, textStyle, m.bodyInput.LineInfo().ColumnOffset, p)
		}
		line := lead + text
		if marker := fitQuoteMarker(row.marker, w-composeLeadCells-width); marker != "" {
			// The marker goes in the spare cells right of the wrap width,
			// so it never pushes body text off the row.
			line = ansi.Truncate(lead+textStyle.Render(marker)+text, w, "")
		}
		if gutter {
			if pad := w - lipgloss.Width(line); pad > 0 {
				line += surface.Render(strings.Repeat(" ", pad))
			}
		}
		out = append(out, line)
	}
	return out
}

// composeRowText renders a body row in style, with the cursor block at rune
// column cursor (-1 for none). The row is untrusted text and always goes
// through sanitizeCellText; with a cursor, the parts before, under and
// after it are sanitized apart, so the block stays on the rune the
// textarea's cursor is on.
func composeRowText(runes []rune, style lipgloss.Style, cursor int, p Palette) string {
	if cursor < 0 {
		clean := []rune(sanitizeCellText(string(runes)))
		return style.Render(strings.TrimRight(string(clean), " ")) + composeTrailing(clean, style)
	}
	cursorStyle := lipgloss.NewStyle().Background(p.Highlight).Foreground(p.Surface)
	at := " "
	before, after := string(runes), ""
	if cursor < len(runes) {
		before, at, after = string(runes[:cursor]), string(runes[cursor]), string(runes[cursor+1:])
	}
	if at = sanitizeCellText(at); at == "" {
		// A rune the sanitizer drops (a variation selector): the block
		// still shows.
		at = " "
	}
	return style.Render(sanitizeCellText(before)) + cursorStyle.Render(at) + style.Render(sanitizeCellText(after))
}

// composeTrailing keeps a row's trailing spaces in style (so the surface
// runs under them) without styling an empty string.
func composeTrailing(runes []rune, style lipgloss.Style) string {
	trimmed := len(strings.TrimRight(string(runes), " "))
	if spaces := len(string(runes)) - trimmed; spaces > 0 {
		return style.Render(strings.Repeat(" ", spaces))
	}
	return ""
}
