package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// D is the preview overlay over the list (spec-main §3, D26–D28): space opens
// it on the selected message, ↑/↓ and j/k show the neighbours without closing
// it, enter goes on to the reader, and esc, space and q close it. It is a flag
// over stateList, so list movement, paging and the actions keep working on
// the message it shows. The backdrop is the real list, dimmed.

// previewGlyphState is the row glyph of message id when D landed on it,
// before D marked it read: the title shows the state as it was found.
type previewGlyphState struct {
	id    string
	glyph string
	color lipgloss.TerminalColor
}

// previewSectionRows bounds the LINKS and THREAD sections; the rest is
// summed up in a `⋯ N more` row.
const previewSectionRows = 5

// previewAIText describes the A key in the AI section (D28).
const previewAIText = " " + glyphDash + " draft a reply from a short request"

// openPreview shows D for the selected message. Visual mode keeps space for
// itself (handleVisualKey swallows it), and an empty list has nothing to show.
func (m *Model) openPreview() {
	m.clearPendingCount()
	m.pendingMotion = ""
	if m.state != stateList || m.visualActive {
		return
	}
	if _, ok := m.selectedMessagePtr(); !ok {
		return
	}
	// D never lays out a thread (D32): its [N] numbers are the ones the L
	// panel opened from it lists, whatever way the list was reached.
	m.threadView = false
	m.previewOpen = true
	m.previewOffset = 0
	m.previewGlyph = previewGlyphState{}
	m.syncContentViewport(true)
}

// closePreview hides D and drops its caches.
func (m *Model) closePreview() {
	m.previewOpen = false
	m.previewOffset = 0
	m.previewGlyph = previewGlyphState{}
	m.previewLines, m.previewLinks, m.previewWidth, m.previewFor = nil, nil, 0, ""
	m.extrasFor, m.extrasThread, m.extrasThreadTotal, m.extrasFiles = "", nil, 0, nil
}

// landPreview runs first whenever the selection may have changed (from
// syncContentViewport). D closes when the list is gone, and a message D shows
// for the first time is marked read (D18) after its glyph is kept for the
// title. Every way D can come to show a message — opening it, ↑/↓, an action
// that advances, a reload — lands here.
func (m *Model) landPreview() {
	if !m.previewOpen {
		return
	}
	msg, ok := m.selectedMessagePtr()
	if m.state != stateList || !ok {
		m.closePreview()
		return
	}
	if msg.ID == m.previewGlyph.id {
		return
	}
	glyph, color := rowGlyph(*m, msg)
	m.previewGlyph = previewGlyphState{id: msg.ID, glyph: glyph, color: color}
	m.previewOffset = 0
	m.markSelectedMessageRead(context.Background())
}

// syncPreview fills D's caches for the selected message: the thread and the
// files (once per message), and the body laid out at D's body width from
// body, the message's own document. reset re-lays the body out.
func (m *Model) syncPreview(body *maildoc.Document, reset bool) {
	if !m.previewOpen {
		return
	}
	msg, ok := m.selectedMessagePtr()
	if !ok {
		return
	}
	m.loadMessageExtras(msg)
	width := max(previewGeom(*m).leftW, 1)
	if reset || msg.ID != m.previewFor || width != m.previewWidth || m.expandURLs != m.previewExpand {
		m.previewFor, m.previewWidth, m.previewExpand = msg.ID, width, m.expandURLs
		m.previewLines, m.previewLinks = previewBodyLines(*m, msg, body, width)
	}
	m.previewOffset = clampInt(m.previewOffset, 0, previewMaxOffset(*m))
}

// loadMessageExtras loads the conversation and the files of msg for D's
// sections, once per message. The thread query runs here, in Update, never
// in View.
func (m *Model) loadMessageExtras(msg *models.Message) {
	if msg == nil || msg.ID == m.extrasFor {
		return
	}
	m.extrasFor = msg.ID
	m.extrasThread = m.threadMessages(msg)
	m.extrasThreadTotal = len(m.extrasThread)
	if m.extrasThreadTotal >= maxThreadMessages {
		m.extrasThreadTotal = max(m.extrasThreadTotal, m.threadSize(msg))
	}
	m.extrasFiles = attachmentFiles(msg)
}

// previewBodyLines lays body out at width for D's message column: a blank
// first row, then the text in T, quoted lines in M and link markers in U (a
// misleading `[N !]` in DG). An encrypted message that is not decrypted shows
// a notice instead of its armour. It also returns the numbered links.
func previewBodyLines(m Model, msg *models.Message, body *maildoc.Document, width int) ([]string, []readerNote) {
	p := m.styles.Palette
	if focusShowsEncrypted(m, msg) {
		notice := lipgloss.NewStyle().Foreground(p.SubText).Render(truncateText(focusEncryptedText, width))
		return []string{"", notice}, nil
	}
	if body == nil {
		return []string{""}, nil
	}
	view := renderReaderDocument(body, width, m.expandURLs, readerOpts{})
	text := sgrOpen(lipgloss.NewStyle().Foreground(p.Text))
	quote := sgrOpen(lipgloss.NewStyle().Foreground(p.SubText))
	marker := sgrOpen(lipgloss.NewStyle().Foreground(p.Primary))
	warning := sgrOpen(lipgloss.NewStyle().Foreground(p.Danger))
	lines := []string{""}
	for line := range strings.SplitSeq(view.body, "\n") {
		if line == "" {
			lines = append(lines, "")
			continue
		}
		base := text
		if plain := ansi.Strip(line); strings.HasPrefix(plain, "> ") || plain == ">" {
			base = quote
		}
		lines = append(lines, colorBodyLine(line, base, marker, warning))
	}
	return lines, view.notes
}

// sgrOpen is the escape sequence style opens with under the current colour
// profile ("" when it emits none).
func sgrOpen(style lipgloss.Style) string {
	probe := style.Render("x")
	if at := strings.Index(probe, "x"); at > 0 {
		return probe[:at]
	}
	return ""
}

// colorBodyLine draws line in base, with its link markers in marker (or
// warning for `[N !]`). Markers inside a hyperlink's escape sequence (a URL
// that happens to contain `[1]`) are left alone.
func colorBodyLine(line, base, marker, warning string) string {
	if base == "" {
		return line
	}
	escapes := hyperlinkSequence.FindAllStringIndex(line, -1)
	inEscape := func(at int) bool {
		for _, span := range escapes {
			if at >= span[0] && at < span[1] {
				return true
			}
		}
		return false
	}
	var sb strings.Builder
	sb.WriteString(base)
	last := 0
	for _, loc := range footnotePattern.FindAllStringIndex(line, -1) {
		if inEscape(loc[0]) {
			continue
		}
		sb.WriteString(line[last:loc[0]])
		found := line[loc[0]:loc[1]]
		if strings.HasSuffix(found, " !]") && warning != "" {
			// The reader draws `[N !]` in bold; in D the danger colour is
			// the signal, and bold stays for the chrome (palette §1.2).
			sb.WriteString(warning + "\x1b[22m")
		} else {
			sb.WriteString(marker)
		}
		sb.WriteString(found)
		sb.WriteString(base)
		last = loc[1]
	}
	sb.WriteString(line[last:])
	sb.WriteString("\x1b[0m")
	return sb.String()
}

// previewContent is D's body area before scrolling: the message column and,
// with two columns, the sections beside it. With one column the sections
// follow the message after a blank row and scroll with it.
func previewContent(m Model) ([]string, []string) {
	g := previewGeom(m)
	body := []string{""}
	if msg, ok := m.selectedMessagePtr(); ok && msg.ID == m.previewFor {
		body = m.previewLines
	}
	if g.two {
		return body, previewSideColumn(m, g)
	}
	return append(append([]string{}, body...), previewSections(m, g.inner)...), nil
}

// previewMaxOffset is the furthest D's body scrolls.
func previewMaxOffset(m Model) int {
	left, _ := previewContent(m)
	return max(len(left)-previewGeom(m).bodyRows, 0)
}

// scrollPreview moves D's body by delta rows, within its bounds.
func (m *Model) scrollPreview(delta int) {
	m.previewOffset = clampInt(m.previewOffset+delta, 0, previewMaxOffset(*m))
}

// handlePreviewKey handles a key while D is open (D26). It runs before the
// count prefix and the list motions, so H, M, L, g and digits never reach
// the list. Keys D lists act on the shown message: some here, the rest by
// falling through (handled false) to the list's own handlers. Keys D does
// not list are swallowed.
func (m *Model) handlePreviewKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	// A y chord started in D finishes in the list handler (yy, ys, yf).
	if m.pendingMotion == "y" {
		if msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && strings.ContainsRune("ysf", msg.Runes[0]) {
			return false, nil
		}
		m.pendingMotion = ""
	}
	if m.pendingMotion == "g" {
		// gg scrolls to the top; the g + folder jumps stay in the list. A
		// closing key after a lone g still closes D; any other key is
		// swallowed, so `ga` never archives.
		m.pendingMotion = ""
		if isSingleRune(msg, 'g') {
			m.previewOffset = 0
			return true, nil
		}
		if !previewClosesOn(*m, msg) {
			return true, nil
		}
	}
	m.clearPendingCount()
	rows := max(previewGeom(*m).bodyRows, 1)

	switch {
	case previewClosesOn(*m, msg):
		m.closePreview()
		return true, nil
	case msg.Type == tea.KeyUp:
		// The arrows read: they scroll D's text a line, as in R. j/k (and
		// any other key bound to up/down) step to the neighbours.
		m.scrollPreview(-1)
		return true, nil
	case msg.Type == tea.KeyDown:
		m.scrollPreview(1)
		return true, nil
	case matchesUp(msg, m.keys.Up), keyMatches(msg, m.keys.PrevMessage):
		return true, m.previewStep(-1)
	case matchesDown(msg, m.keys.Down), keyMatches(msg, m.keys.NextMessage):
		return true, m.previewStep(1)
	case keyMatches(msg, m.keys.Enter):
		// The list's enter opens R (or edits a draft) and marks it read.
		m.closePreview()
		return false, nil
	case keyMatches(msg, m.keys.Links):
		m.openLinkPanel()
		return true, nil
	case keyMatches(msg, m.keys.Thread):
		m.openThreadFromPreview()
		return true, nil
	case keyMatches(msg, m.keys.ToggleURLs):
		m.expandURLs = !m.expandURLs
		m.syncContentViewport(false)
		if m.expandURLs {
			m.setStatus("Showing full URLs")
		} else {
			m.setStatus("Collapsed URLs")
		}
		return true, nil
	case keyMatches(msg, m.keys.HalfDown):
		m.scrollPreview(max(rows/2, 1))
		return true, nil
	case keyMatches(msg, m.keys.HalfUp):
		m.scrollPreview(-max(rows/2, 1))
		return true, nil
	case keyMatches(msg, m.keys.PageDown):
		m.scrollPreview(rows)
		return true, nil
	case keyMatches(msg, m.keys.PageUp):
		m.scrollPreview(-rows)
		return true, nil
	case isSingleRune(msg, 'g'):
		m.pendingMotion = "g"
		return true, nil
	case keyMatches(msg, m.keys.Bottom):
		m.previewOffset = previewMaxOffset(*m)
		return true, nil
	case keyMatches(msg, m.keys.Top):
		m.previewOffset = 0
		return true, nil
	case matchesReply(msg, m.keys.Reply), matchesReplyAll(msg, m.keys.ReplyAll),
		matchesForward(msg, m.keys.Forward), matchesCompose(msg, m.keys.Compose):
		// Compose replaces D; the list shows after it.
		m.closePreview()
		return false, nil
	case keyMatches(msg, m.keys.ReplyAI):
		// A opens the reply with the AI block (D38), which replaces D.
		// Without an assistant the list refuses A, and D stays with the
		// error under it.
		if m.assistant != nil {
			m.closePreview()
		}
		return false, nil
	case m.previewPassesThrough(msg):
		return false, nil
	}
	return true, nil
}

// previewClosesOn reports whether msg is one of D's closing keys: esc, space
// and q.
func previewClosesOn(m Model, msg tea.KeyMsg) bool {
	return keyMatches(msg, m.keys.Esc) || msg.Type == tea.KeySpace || isSingleRune(msg, ' ') || isSingleRune(msg, 'q')
}

// previewPassesThrough lists the keys that act on D's message through the
// list's handlers: the actions (a d ! z, with D showing the next message),
// the panels (v, P), save, safe view, decrypt, unsubscribe, invitation, mark
// read, pin, undo, repeat, yank, the command line, refresh and ctrl+c.
func (m Model) previewPassesThrough(msg tea.KeyMsg) bool {
	for _, binding := range []key.Binding{
		m.keys.Archive, m.keys.Delete, m.keys.Spam, m.keys.Snooze, m.keys.Files,
		m.keys.Download, m.keys.SafeView, m.keys.Decrypt, m.keys.Unsub, m.keys.Invite,
		m.keys.MarkRead, m.keys.Star, m.keys.Pin, m.keys.Undo, m.keys.Agent, m.keys.Refresh, m.keys.Quit,
	} {
		if keyMatches(msg, binding) {
			return true
		}
	}
	return matchesRepeat(msg, m.keys.Repeat) || isSingleRune(msg, ':') || isSingleRune(msg, 'y')
}

// previewStep shows the previous (−1) or next (+1) message in list order
// without closing D; at the end of a page the next one loads.
func (m *Model) previewStep(delta int) tea.Cmd {
	next := m.listCursor + delta
	if next >= 0 && next < len(m.messages) {
		m.listCursor = next
		m.onListCursorMoved()
	}
	return m.maybeFetchMoreMessages()
}

// openThreadFromPreview is t in D: R with the whole conversation.
func (m *Model) openThreadFromPreview() {
	m.closePreview()
	m.state = stateContent
	m.threadView = true
	m.markSelectedMessageRead(context.Background())
	m.syncContentViewport(true)
	m.setStatus(statusThreadOn)
}

// ── drawing ─────────────────────────────────────────────────────────────────

// renderPreviewScreen draws D over screen, the list frame: the frame dimmed
// (its last row kept, showing only the status or the `:` prompt, while one
// is active and the box leaves that row free), then D's box at previewGeom's
// place.
func (m Model) renderPreviewScreen(screen string) string {
	w, h := m.width, m.height
	g := previewGeom(m)
	// Below 20 rows D covers row H−1: the status then shows in D's key row
	// (previewKeyRow) and the margins beside the box stay dimmed. The `:`
	// prompt keeps row H−1, since previewGeom leaves it free while it is open.
	free := g.top+g.height <= h-1
	keep := m.commandActive || (m.statusMessage != "" && free)
	lines := strings.Split(padRows(screen, w, h), "\n")
	if keep && !m.commandActive && h > headerRows && len(lines) >= h {
		slot := renderStatusSlot(m, max(w-keyLineMinGap, 0), widthTier(w))
		lines[h-1] = padCells("", w-lipgloss.Width(slot)) + slot
	}
	base := m.dimScreen(strings.Join(lines, "\n"), keep)
	box := m.renderPreviewOverlay()
	if box == "" {
		return base
	}
	return overlayAt(base, box, g.top, g.left)
}

// renderPreviewOverlay draws D's box (spec-main §3.3): the title, from and to
// rows, a rule, the body (with the sections beside or under it), a rule and
// the key row, inside the accent frame. It reads only caches.
func (m Model) renderPreviewOverlay() string {
	g := previewGeom(m)
	msg, ok := m.selectedMessagePtr()
	if g.height < 2 || !ok {
		return ""
	}
	faintRule := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint).Render(strings.Repeat(glyphRuleThin, g.inner))
	lines := make([]string, 0, g.height-2)
	if g.showTitle {
		lines = append(lines, previewTitleRow(m, msg, g.inner))
	}
	if g.showFrom {
		lines = append(lines, previewFromRow(m, msg, g.inner))
	}
	if g.showTo {
		lines = append(lines, previewToRow(m, msg, g.inner))
	}
	if g.ruleTop {
		lines = append(lines, faintRule)
	}
	lines = append(lines, previewBodyRows(m, g)...)
	if g.ruleBottom {
		lines = append(lines, faintRule)
	}
	if g.showKey {
		lines = append(lines, previewKeyRow(m, g))
	}
	return m.accentFrame(lines, g.width, "")
}

// spreadParts puts left at the start and right at the end of width cells.
// When both do not fit, right goes and left is cut.
func spreadParts(left, right []rowPart, width int) string {
	lw, rw := partsWidth(left), partsWidth(right)
	if lw+rw > width {
		right, rw = nil, 0
		left = fitParts(left, width)
		lw = partsWidth(left)
	}
	return renderParts(left) + strings.Repeat(" ", max(width-lw-rw, 0)) + renderParts(right)
}

// previewPosition is `<i> of <n> <section>`: where the message sits in its
// day section of the loaded list (today, yesterday, earlier).
func previewPosition(m Model) string {
	now := m.clock()
	current := listSection(now, m.messages[m.listCursor])
	index, count := 0, 0
	for i, msg := range m.messages {
		if listSection(now, msg) != current {
			continue
		}
		count++
		if i <= m.listCursor {
			index++
		}
	}
	return strconv.Itoa(index) + " of " + strconv.Itoa(count) + " " + strings.ToLower(sectionNames[current])
}

// previewTitleRow is the state glyph (as D found it) and the subject in bold
// text, then `1 of 4 today · ↑↓ neighbour     space/esc close`. A narrow row
// drops ` · ↑↓ neighbour`, then the position, then shortens to `esc close`;
// the subject keeps 20 cells before anything on the right goes.
func previewTitleRow(m Model, msg *models.Message, width int) string {
	p := m.styles.Palette
	muted := func(text string) rowPart { return rowPart{text: text, fg: p.SubText} }
	text := func(text string) rowPart { return rowPart{text: text, fg: p.Text} }

	// A message with no state keeps the blank 2-cell glyph column, so the
	// subject stays put while ↑/↓ steps through the list.
	lead := []rowPart{text("  ")}
	if g := m.previewGlyph; g.id == msg.ID && g.glyph != "" {
		lead = []rowPart{{text: g.glyph, fg: g.color, bold: g.glyph == glyphWaiting}, text(" ")}
	}
	subject := sanitizeCellText(strings.TrimSpace(msg.Subject))
	if subject == "" {
		subject = "(No Subject)"
	}
	position := previewPosition(m)
	closeKeys := []rowPart{muted("space"), text("/"), muted("esc"), text(" close")}
	forms := [][]rowPart{
		append([]rowPart{muted(position + " " + glyphDot + " j/k neighbour     ")}, closeKeys...),
		append([]rowPart{muted(position + "     ")}, closeKeys...),
		closeKeys,
		{muted("esc"), text(" close")},
	}
	leadWidth, subjectWidth := partsWidth(lead), lipgloss.Width(subject)
	var right []rowPart
	for _, form := range forms {
		if leadWidth+min(subjectWidth, 20)+2+partsWidth(form) <= width {
			right = form
			break
		}
	}
	room := width - leadWidth
	if right != nil {
		room -= 2 + partsWidth(right)
	}
	left := append(lead, fitParts([]rowPart{{text: subject, fg: p.Text, bold: true}}, max(room, 0))...)
	return spreadParts(left, right, width)
}

// previewFromRow is `from  ` + the name in text + ` <address>` in muted, with
// the full date on the right. With no display name the address is the name.
func previewFromRow(m Model, msg *models.Message, width int) string {
	return fromRow(m, msg, width, rowPart{text: "from  ", fg: m.styles.Palette.SubText}, readerDateLayout)
}

// previewToRow is `to    ` + the recipients (own addresses read `me`), then
// ` · cc …`, the account (with two or more accounts), ` · thread N` (N ≥ 2)
// and the signature state, last. A narrow row drops the thread, then the cc,
// then the account, so the signature state stays in view; what still does
// not fit is cut with `…`.
func previewToRow(m Model, msg *models.Message, width int) string {
	p := m.styles.Palette
	muted := func(text string) rowPart { return rowPart{text: text, fg: p.SubText} }
	type segment struct {
		name  string
		parts []rowPart
	}
	var segments []segment
	if to := m.recipientList(msg.To); to != "" {
		segments = append(segments, segment{"to", []rowPart{muted(to)}})
	}
	if cc := m.recipientList(msg.Cc); cc != "" {
		segments = append(segments, segment{"cc", []rowPart{muted("cc " + cc)}})
	}
	if account := sanitizeCellText(strings.TrimSpace(msg.AccountID)); len(m.accountNames) >= 2 && account != "" {
		segments = append(segments, segment{"account", []rowPart{{text: account, fg: accountColor(m, msg.AccountID)}}})
	}
	if count := previewThreadTotal(m, msg); count >= 2 {
		segments = append(segments, segment{"thread", []rowPart{muted("thread " + strconv.Itoa(count))}})
	}
	segments = append(segments, segment{"crypto", previewCryptoParts(m, msg.Meta.Crypto)})

	join := func() []rowPart {
		parts := []rowPart{muted("to    ")}
		for i, seg := range segments {
			if i > 0 {
				parts = append(parts, muted(" "+glyphDot+" "))
			}
			parts = append(parts, seg.parts...)
		}
		return parts
	}
	parts := join()
	for _, drop := range []string{"thread", "cc", "account"} {
		if partsWidth(parts) <= width {
			break
		}
		for i, seg := range segments {
			if seg.name == drop {
				segments = append(segments[:i], segments[i+1:]...)
				parts = join()
				break
			}
		}
	}
	return renderParts(fitPartsMarked(parts, width))
}

// fitPartsMarked is fitParts that always marks a cut with `…`, also when
// the cut falls between two parts.
func fitPartsMarked(parts []rowPart, width int) []rowPart {
	if partsWidth(parts) <= width {
		return parts
	}
	out := fitParts(parts, width)
	if len(out) == 0 {
		return out
	}
	last := &out[len(out)-1]
	if !strings.HasSuffix(last.text, "…") {
		last.text = ansi.Truncate(last.text+" ", lipgloss.Width(last.text), "…")
	}
	return out
}

// previewThreadTotal is the size of msg's conversation: the loaded thread,
// or the list's cached count before it loads.
func previewThreadTotal(m Model, msg *models.Message) int {
	if msg.ID == m.extrasFor && m.extrasThreadTotal > 0 {
		return m.extrasThreadTotal
	}
	return m.threadCount(msg)
}

// previewCryptoParts is the signature part of the to row, in the cryptoRow
// wording: `not signed`, `✓ PGP signed by …`, `⚠ PGP signature: …` or
// `encrypted — D decrypts`.
func previewCryptoParts(m Model, status *models.CryptoStatus) []rowPart {
	p := m.styles.Palette
	if status == nil || (!status.Signed && !status.Encrypted) {
		return []rowPart{{text: "not signed", fg: p.SubText}}
	}
	kind := strings.ToUpper(sanitizeCellText(status.Kind))
	if kind == "SMIME" {
		kind = "S/MIME"
	}
	switch {
	case status.Signed && status.SignatureValid:
		return []rowPart{{text: glyphCheck, fg: p.OK}, {text: " " + kind + " signed by " + sanitizeCellText(status.Signer), fg: p.SubText}}
	case signatureBroken(status):
		return []rowPart{{text: glyphWarn + " " + kind + " signature: " + sanitizeCellText(status.SignatureError), fg: p.Danger}}
	case status.Encrypted:
		return []rowPart{{text: "encrypted " + glyphDash + " D decrypts", fg: p.SubText}}
	}
	return []rowPart{{text: kind + " signed " + glyphDot + " " + sanitizeCellText(status.SignatureError), fg: p.SubText}}
}

// previewBodyRows is the body area scrolled by previewOffset: g.bodyRows
// rows, the last reading `⋯ N more lines` while text is cut below.
func previewBodyRows(m Model, g previewGeometry) []string {
	left, right := previewContent(m)
	offset := clampInt(m.previewOffset, 0, max(len(left)-g.bodyRows, 0))
	gap := strings.Repeat(" ", previewColumnGap)
	rows := make([]string, 0, g.bodyRows)
	for i := range g.bodyRows {
		line := ""
		if offset+i < len(left) {
			line = left[offset+i]
		}
		if i == g.bodyRows-1 && offset+g.bodyRows < len(left) {
			more := len(left) - (offset + g.bodyRows - 1)
			// The chrome glyph never goes through truncateText (D4). The
			// scroll hint shows only where it fits whole.
			parts := []rowPart{
				{text: glyphMore, fg: m.styles.Palette.SubText},
				{text: fmt.Sprintf(" %d more lines", more), fg: m.styles.Palette.SubText},
			}
			hinted := append(append([]rowPart{}, parts...),
				rowPart{text: "   ↓", fg: m.styles.Palette.SubText},
				rowPart{text: " scroll", fg: m.styles.Palette.Text})
			if partsWidth(hinted) <= g.leftW {
				parts = hinted
			}
			line = renderParts(fitParts(parts, max(g.leftW, 1)))
		}
		if !g.two {
			rows = append(rows, line)
			continue
		}
		side := ""
		if i < len(right) {
			side = ansi.Truncate(right[i], g.rightW, "")
		}
		rows = append(rows, padCells(ansi.Truncate(line, g.leftW, ""), g.leftW)+gap+side)
	}
	return rows
}

// previewSections are D's LINKS, FILES, THREAD and AI sections at width
// cells: a blank row, then each section's header (name in bold muted, count
// on the right) and rows, a blank row between sections. Empty sections are
// left out.
func previewSections(m Model, width int) []string {
	out, _ := previewSectionLines(m, width)
	return out
}

// previewSideColumn is the right column of a two-column D: the sections,
// fitted to the body's rows. When they do not fit, the column ends in a muted
// `⋯ N more` row (N counts the rows left out), and a section header never
// ends the column without a row under it.
func previewSideColumn(m Model, g previewGeometry) []string {
	lines, headers := previewSectionLines(m, g.rightW)
	for len(lines) > g.bodyRows && len(lines) > 0 && lines[len(lines)-1] == "" {
		lines, headers = lines[:len(lines)-1], headers[:len(headers)-1]
	}
	if len(lines) <= g.bodyRows {
		return lines
	}
	if g.bodyRows < 1 {
		return nil
	}
	keep := g.bodyRows - 1
	for keep > 0 && (lines[keep-1] == "" || headers[keep-1]) {
		keep--
	}
	if keep == 0 && g.bodyRows >= 2 {
		keep = 1 // the blank row the sections open with
	}
	hidden := 0
	for i := keep; i < len(lines); i++ {
		if plain := ansi.Strip(lines[i]); plain != "" && !headers[i] && !strings.HasPrefix(plain, glyphMore) {
			hidden++
		}
	}
	// One overflow wording in D and R: `⋯ N more · <key> <what shows it>`;
	// enter opens R, which shows every section whole.
	return append(append([]string{}, lines[:keep]...), overflowRow(m, hidden, "enter", "full screen", g.rightW))
}

// previewSectionLines are previewSections' rows, with the header rows marked.
func previewSectionLines(m Model, width int) ([]string, []bool) {
	msg, ok := m.selectedMessagePtr()
	if !ok || width < 1 {
		return nil, nil
	}
	p := m.styles.Palette
	var out []string
	var headers []bool
	add := func(name, count string, rows []string) {
		if len(rows) == 0 {
			return
		}
		header := []rowPart{{text: name, fg: p.SubText, bold: true}}
		var countPart []rowPart
		if count != "" {
			countPart = []rowPart{{text: count, fg: p.SubText}}
		}
		out = append(out, "", spreadParts(header, countPart, width))
		out = append(out, rows...)
		headers = append(headers, false, true)
		headers = append(headers, make([]bool, len(rows))...)
	}
	if row, hasEvent := eventRow(msg.Meta.Calendar); hasEvent {
		// The event R shows on its event row, with I to answer it.
		add("EVENT", "", []string{renderParts(fitPartsMarked([]rowPart{{text: sanitizeCellText(row.value), fg: p.Text}}, width))})
	}
	if msg.ID == m.previewFor {
		add("LINKS", strconv.Itoa(len(m.previewLinks)), previewLinkRows(m, width))
	}
	if msg.ID == m.extrasFor {
		add("FILES", strconv.Itoa(len(m.extrasFiles)), previewFileRows(m, width))
		if m.extrasThreadTotal >= 2 {
			add("THREAD", strconv.Itoa(m.extrasThreadTotal), previewThreadRows(m, msg, width))
		}
	}
	if m.assistant != nil {
		add("AI", "", []string{renderParts(fitParts([]rowPart{
			{text: "A", fg: p.Highlight}, {text: previewAIText, fg: p.SubText},
		}, width))})
	}
	if len(out) > 0 {
		out = append(out, "")
		headers = append(headers, false)
	}
	return out, headers
}

// overflowRow is the row that ends a cut section in D and R: `⋯ N more ·
// L links` with the glyph, the count and the key muted and the action in
// text, fitted to width without cutting the glyph.
func overflowRow(m Model, hidden int, key, action string, width int) string {
	p := m.styles.Palette
	return renderParts(fitParts([]rowPart{
		{text: glyphMore, fg: p.SubText},
		{text: fmt.Sprintf(" %d more %s %s", hidden, glyphDot, key), fg: p.SubText},
		{text: " " + action, fg: p.Text},
	}, width))
}

// previewShortURL is D's form of a link's target: no scheme, no `www.`.
func previewShortURL(raw string) string { return shortURL(raw, true, false) }

// previewLinkRows are `[1] docs.example.com/…` rows, one `[1–41] host` row
// for a host many links go to (linkEntries); a link whose text names another
// site, or whose host is not Latin, takes R's two warned rows
// (warnedLinkRows).
func previewLinkRows(m Model, width int) []string {
	p := m.styles.Palette
	var rows []string
	entries := linkEntries(m.previewLinks)
	for i, entry := range entries {
		note := entry.note
		if i == previewSectionRows {
			rows = append(rows, overflowRow(m, len(entries)-i, "L", "links", width))
			break
		}
		if len(entry.numbers) > 1 {
			rows = append(rows, foldedLinkRow(m, entry, width))
			continue
		}
		if note.misleading || note.nonLatin {
			// The same warning, order and colours as R's LINKS.
			rows = append(rows, warnedLinkRows(m, note, width)...)
			continue
		}
		parts := []rowPart{{text: "[" + strconv.Itoa(note.number) + "]", fg: p.Primary}, {text: " ", fg: p.Text}}
		parts = append(parts, rowPart{text: previewShortURL(note.url), fg: p.SubText})
		rows = append(rows, renderParts(fitParts(parts, width)))
	}
	return rows
}

// previewFileRows: one file reads `name … 212 KB  s save`; several list
// name and size and end with `s save all   v pick one`.
func previewFileRows(m Model, width int) []string {
	p := m.styles.Palette
	muted := func(text string) rowPart { return rowPart{text: text, fg: p.SubText} }
	text := func(text string) rowPart { return rowPart{text: text, fg: p.Text} }
	var rows []string
	for _, file := range m.extrasFiles {
		right := []rowPart{muted(sizeLabel(int(file.Size)))}
		if len(m.extrasFiles) == 1 {
			right = append(right, muted("  s"), text(" save"))
		}
		name := []rowPart{text(sanitizeCellText(file.Filename))}
		if room := width - partsWidth(right) - 2; room >= 8 {
			name = fitParts(name, room)
		}
		rows = append(rows, spreadParts(name, right, width))
	}
	if len(m.extrasFiles) > 1 {
		rows = append(rows, renderParts(fitParts([]rowPart{
			muted("s"), text(" save all   "), muted("v"), text(" pick one"),
		}, width)))
	}
	return rows
}

// previewThreadRows are up to five messages of the conversation around the
// shown one, oldest first: `○ sender · subject` in muted for the others,
// `● sender · subject` in text for this one, the rails' short date on the
// right.
// Own messages say `me` (D28).
func previewThreadRows(m Model, msg *models.Message, width int) []string {
	p := m.styles.Palette
	thread := m.extrasThread
	current := 0
	for i, mate := range thread {
		if mate != nil && mate.ID == msg.ID {
			current = i
		}
	}
	start := clampInt(current-previewSectionRows/2, 0, max(len(thread)-previewSectionRows, 0))
	end := min(start+previewSectionRows, len(thread))
	own := m.ownAddresses()
	now := m.clock()
	var rows []string
	for _, mate := range thread[start:end] {
		if mate == nil {
			continue
		}
		who := personLabel(own, mate.From)
		subject := sanitizeCellText(strings.TrimSpace(mate.Subject))
		if subject == "" {
			subject = "(No Subject)"
		}
		glyph, glyphColor, textColor := glyphThreadOther, p.SubText, p.SubText
		if mate.ID == msg.ID {
			glyph, glyphColor, textColor = glyphUnread, p.Highlight, p.Text
		}
		// The rails' short date (`14:23` today, `7 Nov`, `2025`), as board
		// D draws it: the same message reads the same in D and R (FIN-F9).
		_, short := railDates(now, mate.Date)
		date := []rowPart{{text: short, fg: p.SubText}}
		left := fitParts([]rowPart{
			{text: glyph, fg: glyphColor},
			{text: " " + who + " " + glyphDot + " " + subject, fg: textColor},
		}, max(width-partsWidth(date)-2, 1))
		rows = append(rows, spreadParts(left, date, width))
	}
	if shown := end - start; m.extrasThreadTotal > shown {
		more := fmt.Sprintf("%s %d more %s t thread", glyphMore, m.extrasThreadTotal-shown, glyphDot)
		rows = append(rows, renderParts(fitParts([]rowPart{{text: more, fg: p.SubText}}, width)))
	}
	return rows
}

// previewKeyDropOrder is the order D's key row drops keys in when it does not
// fit (spec-main §3.3); r reply and a archive stay.
var previewKeyDropOrder = []string{"p", "v", "L", "z", "R", "f", "d", "A", "I", "j/k"}

// previewKeyRow is D's key row: the keys on the left, `enter full screen
// space close` on the right with a gap of at least 3. When it does not fit,
// the right group shortens to `enter full   space close`, then keys go by
// previewKeyDropOrder. While the key line is hidden under D (H < 20), a
// status takes the right group's place.
func previewKeyRow(m Model, g previewGeometry) string {
	if panelLayerActive(m) && previewCoversKeyLine(m, g) {
		// D covers row H−1, so the keys of the window on top (L, v, z, P)
		// take D's key row instead of breaking D's bottom border (FR1-R2).
		line := strings.TrimPrefix(renderKeyLine(m, g.inner+1), " ")
		return padCells(ansi.Truncate(line, g.inner, ""), g.inner)
	}
	items := []keyItem{
		{key: "j/k", action: "neighbour"}, boundKey(m.keys.Reply, "r", "reply"), {key: "R", action: "all"},
		boundKey(m.keys.Forward, "f", "forward"), {key: "a", action: "archive"}, boundKey(m.keys.Delete, "d", "trash"),
		{key: "z", action: "snooze"}, pinKey(m),
	}
	if msg, ok := m.selectedMessagePtr(); ok && invitationAwaitingAnswer(msg.Meta.Calendar) {
		items = append(items, keyItem{key: "I", action: "answer"})
	}
	if m.assistant != nil {
		items = append(items, keyItem{key: "A", action: "ai reply"})
	}
	if len(m.readerLinks) > 0 {
		items = append(items, keyItem{key: "L", action: "links"})
	}
	if msg, ok := m.selectedMessagePtr(); ok && len(attachmentFiles(msg)) > 0 {
		items = append(items, keyItem{key: "v", action: "files"})
	}
	rights := []string{
		previewKeyItems(m, []keyItem{{key: "enter", action: "full screen"}, {key: "space", action: "close"}}),
		previewKeyItems(m, []keyItem{{key: "enter", action: "full"}, {key: "space", action: "close"}}),
	}
	if previewCoversKeyLine(m, g) && m.statusMessage != "" {
		// The key line is under D: the status shows here instead.
		rights = []string{strings.TrimSuffix(renderStatusSlot(m, g.inner, widthTier(m.width)), " ")}
	}

	fits := func(right string) bool {
		return previewKeyItemsWidth(items)+keyLineMinGap+lipgloss.Width(right) <= g.inner
	}
	// The right group is chosen by the width alone, as if every optional
	// key (I, A, L, v) were there: stepping between messages never changes
	// its words, only which keys show.
	widest := append([]keyItem{}, items...)
	for _, optional := range []keyItem{{key: "I", action: "answer"}, {key: "A", action: "ai reply"}, {key: "L", action: "links"}, {key: "v", action: "files"}} {
		if indexKeyItem(widest, optional.key) < 0 {
			widest = append(widest, optional)
		}
	}
	right := rights[len(rights)-1]
	for _, candidate := range rights {
		if previewKeyItemsWidth(widest)+keyLineMinGap+lipgloss.Width(candidate) <= g.inner {
			right = candidate
			break
		}
	}
	for _, name := range previewKeyDropOrder {
		if fits(right) {
			break
		}
		if index := indexKeyItem(items, name); index >= 0 {
			items = append(items[:index], items[index+1:]...)
		}
	}
	if !fits(right) {
		right = previewKeyItems(m, []keyItem{{key: "space", action: "close"}})
		if !fits(right) {
			right = ""
		}
	}
	room := g.inner - lipgloss.Width(right)
	if right != "" {
		room -= keyLineMinGap
	}
	// Past the drop order whole keys go from the end; a key is never cut.
	for len(items) > 0 && previewKeyItemsWidth(items) > room {
		items = items[:len(items)-1]
	}
	left := previewKeyItems(m, items)
	return padCells(left, g.inner-lipgloss.Width(right)) + right
}

// previewCoversKeyLine reports whether D at g covers row H−1, the key line
// (below 20 rows, spec-main §3): what that row would show goes in D's key
// row instead.
func previewCoversKeyLine(m Model, g previewGeometry) bool {
	return g.top+g.height > m.height-1
}

// previewKeyItems draws items as `key action   key action`, keys in muted and
// actions in text, with no leading space.
func previewKeyItems(m Model, items []keyItem) string {
	return strings.TrimPrefix(renderKeyItems(m, items), " ")
}

func previewKeyItemsWidth(items []keyItem) int {
	return max(keyItemsWidth(items)-1, 0)
}
