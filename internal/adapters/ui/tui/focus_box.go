package tui

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/format"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// The focus box sits under the list (spec-main §2.10, D24): the selected
// message's header line in the top border, then the beginning of its text.
// It keeps a fixed height, so the list never moves while the cursor does.

// focusInnerWidth is the text width inside a focus box drawn at width w: the
// box covers cols 1…w−2 and has `│ ` and ` │` inside that.
func focusInnerWidth(w int) int {
	return max(w-6, 1)
}

// focusEncryptedText is the body of the box for an encrypted message.
const focusEncryptedText = "encrypted " + glyphDash + " D decrypts it for reading"

// renderFocusBox draws the box for the selected message in rows rows (the
// border included) at width w. The body comes from the excerpt cache filled
// by syncFocusBox; a stale cache draws blank lines rather than parsing the
// body inside View.
func renderFocusBox(m Model, w, rows int) string {
	msg, ok := m.selectedMessagePtr()
	if !ok || rows < 3 || w < 8 {
		return ""
	}
	bw := w - 2
	inner := focusInnerWidth(w)
	body := focusBodyLines(m, msg, inner, rows-2)
	for len(body) < rows-2 {
		body = append(body, "")
	}
	// The frame is in the accent of the selection bar, which it belongs to,
	// with a 1-column margin outside on both sides.
	frame := roundedFrame(body[:rows-2], bw, frameStyle{
		color: m.styles.Palette.Highlight, title: renderParts(fitTitle(m, msg, bw-6)), pad: 1,
	})
	lines := strings.Split(frame, "\n")
	for i, line := range lines {
		lines[i] = " " + line + " "
	}
	return strings.Join(lines, "\n")
}

// selectedMessagePtr is the message under the cursor.
func (m Model) selectedMessagePtr() (*models.Message, bool) {
	if m.listCursor < 0 || m.listCursor >= len(m.messages) || m.messages[m.listCursor] == nil {
		return nil, false
	}
	return m.messages[m.listCursor], true
}

// renderParts draws parts, each run in its own colour.
func renderParts(parts []rowPart) string {
	var sb strings.Builder
	for _, part := range parts {
		style := lipgloss.NewStyle().Foreground(part.fg)
		if part.bold {
			style = style.Bold(true)
		}
		sb.WriteString(style.Render(part.text))
	}
	return sb.String()
}

// fitTitle picks the widest title form that fits room cells: the full one,
// then the short one, then the short one cut with `…`.
func fitTitle(m Model, msg *models.Message, room int) []rowPart {
	if full := focusTitleParts(m, msg, true); partsWidth(full) <= room {
		return full
	}
	return fitParts(focusTitleParts(m, msg, false), max(room, 1))
}

// focusTitleParts is the box title. The full form:
// `focus  Анна Петрова <anna@…> → me · cc legal@… · work · Tue 10 Nov 14:23 · thread 3 · договор_v3.pdf`;
// the short form drops the address, the cc and the thread and uses the
// list's date: `focus  Анна Петрова → me · work · 14:23 · договор_v3.pdf`.
// The account shows only with two or more accounts configured (D25).
func focusTitleParts(m Model, msg *models.Message, full bool) []rowPart {
	p := m.styles.Palette
	muted := func(text string) rowPart { return rowPart{text: text, fg: p.SubText} }
	name, address := senderParts(msg.From)
	parts := []rowPart{{text: "focus", fg: p.SubText, bold: true}, muted("  "), {text: name, fg: p.Highlight, bold: true}}
	if full && address != "" {
		parts = append(parts, muted(" <"+address+">"))
	}
	if to := m.recipientList(msg.To); to != "" {
		parts = append(parts, muted(" "+glyphArrow+" "+to))
	}
	sep := " " + glyphDot + " "
	if cc := m.recipientList(msg.Cc); full && cc != "" {
		parts = append(parts, muted(sep+"cc "+cc))
	}
	if account := sanitizeCellText(strings.TrimSpace(msg.AccountID)); len(m.accountNames) >= 2 && account != "" {
		parts = append(parts, muted(sep), rowPart{text: account, fg: accountColor(m, msg.AccountID)})
	}
	now := m.clock()
	if full {
		parts = append(parts, muted(sep+msg.Date.In(now.Location()).Format("Mon 02 Jan 15:04")))
		if count := m.threadCount(msg); count >= 2 {
			parts = append(parts, muted(sep+"thread "+strconv.Itoa(count)))
		}
	} else {
		parts = append(parts, muted(sep+listDate(now, msg.Date, widthTier(m.width))))
	}
	switch files := attachmentFiles(msg); len(files) {
	case 0:
	case 1:
		parts = append(parts, muted(sep+sanitizeCellText(files[0].Filename)))
	default:
		parts = append(parts, muted(sep+strconv.Itoa(len(files))+" files"))
	}
	return parts
}

// senderParts splits a From header into the display name and the address.
// With no name, the address is the name and there is no separate address.
func senderParts(from string) (string, string) {
	from = strings.TrimSpace(from)
	name := sanitizeCellText(senderName(from))
	if name == "" {
		name = "Unknown sender"
	}
	address := ""
	if strings.Contains(from, "<") {
		address = sanitizeCellText(format.ExtractEmail(from))
	}
	if address == name {
		address = ""
	}
	return name, address
}

// ownAddresses is the set of the user's account addresses, lower-cased.
func (m Model) ownAddresses() map[string]bool {
	own := map[string]bool{}
	for _, email := range m.accountEmails {
		if email = strings.ToLower(strings.TrimSpace(email)); email != "" {
			own[email] = true
		}
	}
	return own
}

// personLabel is how an address reads in a row: `me` for one of the user's
// own accounts (own is ownAddresses), else the display name or address.
func personLabel(own map[string]bool, address string) string {
	if own[strings.ToLower(format.ExtractEmail(address))] {
		return "me"
	}
	return sanitizeCellText(senderName(address))
}

// recipientList joins recipients with `, `: a recipient that is one of the
// user's own accounts reads `me`, anyone else their name (or address).
func (m Model) recipientList(recipients []string) string {
	own := m.ownAddresses()
	var out []string
	seen := map[string]bool{}
	for _, recipient := range recipients {
		recipient = strings.TrimSpace(recipient)
		if recipient == "" {
			continue
		}
		label := personLabel(own, recipient)
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		out = append(out, label)
	}
	return strings.Join(out, ", ")
}

// footnotePattern finds the link markers of a focus excerpt: `[1]`, `[3 !]`.
var footnotePattern = regexp.MustCompile(`\[\d+(?: !)?\]`)

// focusBodyLines are the body lines of the box: the cached excerpt with its
// link markers in the unread colour (a misleading link's `[N !]` in danger,
// as in R), or the encrypted notice.
func focusBodyLines(m Model, msg *models.Message, inner, count int) []string {
	p := m.styles.Palette
	if focusShowsEncrypted(m, msg) {
		return []string{lipgloss.NewStyle().Foreground(p.SubText).Render(truncateText(focusEncryptedText, inner))}
	}
	if m.focusFor != msg.ID || m.focusWidth != inner || m.focusCount != count {
		return nil
	}
	text := lipgloss.NewStyle().Foreground(p.Text)
	marker := lipgloss.NewStyle().Foreground(p.Primary)
	warning := lipgloss.NewStyle().Foreground(p.Danger)
	lines := make([]string, 0, len(m.focusLines))
	for _, line := range m.focusLines {
		var sb strings.Builder
		last := 0
		for _, loc := range footnotePattern.FindAllStringIndex(line, -1) {
			if loc[0] > last {
				sb.WriteString(text.Render(line[last:loc[0]]))
			}
			if found := line[loc[0]:loc[1]]; strings.HasSuffix(found, " !]") {
				sb.WriteString(warning.Render(found))
			} else {
				sb.WriteString(marker.Render(found))
			}
			last = loc[1]
		}
		if last < len(line) {
			sb.WriteString(text.Render(line[last:]))
		}
		lines = append(lines, sb.String())
	}
	return lines
}

// focusShowsEncrypted: an encrypted message that has not been decrypted in
// this session shows a notice instead of its (unreadable) text. Only a
// decryption preview (one that carries the body) counts as decrypted.
func focusShowsEncrypted(m Model, msg *models.Message) bool {
	crypto := msg.Meta.Crypto
	if crypto == nil || !crypto.Encrypted {
		return false
	}
	return m.preview == nil || m.preview.messageID != msg.ID || m.preview.body == nil
}

// syncFocusBox fills the excerpt cache for the selected message from body,
// its parsed text. It is cached per message, width and line count, so a
// resize or a move re-renders only the head of one document; reset forces
// it (a reload may have changed the message).
func (m *Model) syncFocusBox(body *maildoc.Document, reset bool) {
	g := browseLayout(*m)
	msg, ok := m.selectedMessagePtr()
	if g.focusRows == 0 || !ok {
		m.focusLines, m.focusFor, m.focusWidth, m.focusCount = nil, "", 0, 0
		return
	}
	width := focusInnerWidth(m.width)
	if !reset && msg.ID == m.focusFor && width == m.focusWidth && g.focusLines == m.focusCount {
		return
	}
	m.focusFor, m.focusWidth, m.focusCount = msg.ID, width, g.focusLines
	m.focusLines = nil
	if body == nil || focusShowsEncrypted(*m, msg) {
		return
	}
	m.focusLines = renderReaderDocumentHead(body, width, g.focusLines, true)
}
