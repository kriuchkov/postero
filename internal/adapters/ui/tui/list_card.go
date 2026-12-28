package tui

import (
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/htmlmd"
)

// sanitizeCellText makes a string width-stable for cell-based layout by
// dropping runes that make the terminal's cell width diverge from the measured
// width. A row lipgloss measured as exactly fitting then renders one cell
// wider, wraps in the terminal, and shifts the whole frame — the classic
// "everything doubles while scrolling" corruption. One mismatched line is
// enough: the renderer keeps diffing against the wrong screen afterwards.
func sanitizeCellText(s string) string {
	return sanitizeWidthText(s, false)
}

// sanitizeWidthText is the shared implementation: cells flatten newlines to
// spaces, the reader body keeps them. Tabs become single spaces (a terminal
// expands \t to the next tab stop — up to 8 cells — while the width math
// counts 1), and \r plus all other control characters are dropped outright (a
// stray carriage return sends the terminal cursor back to column 0 and the
// rest of the line overwrites the pane next to it).
func sanitizeWidthText(s string, keepNewlines bool) string {
	changed := false
	for _, r := range s {
		if widthSafeRune(r, keepNewlines) != r {
			changed = true
			break
		}
	}
	if !changed {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if text, ok := emojiText(r); ok {
			sb.WriteString(text)
			continue
		}
		if mapped := widthSafeRune(r, keepNewlines); mapped >= 0 {
			sb.WriteRune(mapped)
		}
	}
	return sb.String()
}

// emojiText stands in for the symbols whose terminal width cannot be trusted
// (see isWidthSafeRune) but whose meaning is worth keeping: a warning sign in
// a subject is information, not decoration.
func emojiText(r rune) (string, bool) {
	switch r {
	case '⚠':
		return "(!)", true
	case '✔', '✓', '☑':
		return "v", true
	case '✖', '✗', '✘':
		return "x", true
	case '➡':
		return "->", true
	case '⬅':
		return "<-", true
	case '✉':
		return "mail", true
	case '☎':
		return "tel", true
	case 'ℹ':
		return "(i)", true
	case '★', '☆':
		return "*", true
	case '♥', '❤':
		return "<3", true
	}
	return "", false
}

// widthSafeRune maps a rune to its width-stable replacement: itself when it is
// on the allowlist, a space for separator-like runes, or -1 (drop) otherwise.
//
// This is deliberately an ALLOWLIST, not a blocklist: every Unicode release
// (and every terminal) ships new glyphs whose rendered width disagrees with
// the measured width — variation selectors, narrow-classified emoji, tabs,
// stray carriage returns. Enumerating offenders is a losing game; enumerating
// the scripts and symbols whose cell width is actually predictable is short.
func widthSafeRune(r rune, keepNewlines bool) rune {
	switch r {
	case '\n':
		if keepNewlines {
			return '\n'
		}
		return ' '
	case '\t', '\u00A0': // tab and no-break space flatten to a plain space
		return ' '
	}
	if isWidthSafeRune(r) {
		return r
	}
	return -1
}

// isWidthSafeRune reports whether a rune's terminal cell width is predictable:
// narrow scripts and punctuation that always render one cell, wide CJK that
// always renders two, and pictographs only when the width libraries already
// measure them as two cells (matching how terminals draw them).
func isWidthSafeRune(r rune) bool {
	switch {
	// Narrow, one cell everywhere: ASCII, Latin (incl. extended), Greek,
	// Cyrillic, Armenian, common punctuation, currency (₽), letterlike (№ ™).
	case r >= 0x20 && r <= 0x7E,
		r >= 0xA1 && r <= 0x2AF,
		r >= 0x370 && r <= 0x58F,
		r >= 0x1E00 && r <= 0x1FFF,
		r >= 0x2010 && r <= 0x2027,
		r >= 0x2030 && r <= 0x205E,
		r >= 0x20A0 && r <= 0x20CF,
		r >= 0x2100 && r <= 0x2134:
		return true
	// Also narrow and predictable, and common in real subject lines: arrows
	// (→), math operators (±, ≤), enclosed alphanumerics (①), box drawing and
	// block elements (─ ▌ — the TUI draws its own frame with these), and
	// geometric shapes (● ▶).
	case r >= 0x2190 && r <= 0x22FF,
		r >= 0x2460 && r <= 0x24FF,
		r >= 0x2500 && r <= 0x25FF:
		return true
	// Wide, two cells everywhere: kana, CJK ideographs, hangul, fullwidth forms.
	case r >= 0x3040 && r <= 0x30FF,
		r >= 0x3400 && r <= 0x9FFF,
		r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xFF01 && r <= 0xFF60:
		return true
	// Pictographs and emoji: only when measured wide — a narrow-measured
	// pictograph (🏖 U+1F3D6, ❤ U+2764) is drawn two cells by macOS terminals
	// while the layout math places it as one, shifting the whole frame.
	case isPictographRune(r):
		return ansi.StringWidth(string(r)) == 2
	default:
		return false
	}
}

// isPictographRune reports whether a rune lives in an emoji/pictograph block —
// the glyphs whose terminal cell width agrees with the measured width least
// often. This is the single definition of that set: the sanitizer keeps only
// the ones already measured as two cells, and the width self-check measures the
// same set pessimistically. Two lists would drift apart.
func isPictographRune(r rune) bool {
	return (r >= 0x2300 && r <= 0x23FF) || // misc technical (⌚ ⏱)
		(r >= 0x2600 && r <= 0x27BF) || // misc symbols and dingbats (☀ ❤ ✈)
		(r >= 0x2B00 && r <= 0x2BFF) || // misc symbols and arrows (⭐ ⬛)
		(r >= 0x1F000 && r <= 0x1FAFF) || // emoji blocks (🏖 🎁)
		r == 0x303D || r == 0x3030 || // 〽 〰, emoji-presented CJK symbols
		(r >= 0xE000 && r <= 0xF8FF) // private use: width depends on the font
}

// previewLine builds the short, single-line card preview. It is deliberately
// cheap so it can run for every visible card each frame: it never scans more than
// a small bounded window of the body, strips HTML tags (and drops <style>/<script>
// content), and collapses whitespace. Full rendering lives in getFilteredBody.
func previewLine(body string, width int) string {
	maxRunes := width + 16 // a little slack before truncateText adds the ellipsis
	if htmlmd.LooksLikeHTML(body) {
		body = stripHTMLPreview(body, maxRunes)
	} else {
		body = collapseRunes(body, maxRunes)
	}
	// Drop Markdown emphasis/code markers so the one-line preview stays clean —
	// the reader renders "**bold**" as bold, but the list shows plain text.
	body = strings.NewReplacer("**", "", "`", "").Replace(body)
	if lipgloss.Width(body) > width {
		body = truncateText(body, width)
	}
	return body
}

// collapseRunes returns at most maxRunes runes of s with all whitespace
// collapsed to single spaces. Lines quoted with `>` are left out, so a reply
// previews its own text, as the focus excerpt does. It scans no more than
// previewScanCap bytes, so a huge quoted tail stays cheap.
func collapseRunes(s string, maxRunes int) string {
	if len(s) > previewScanCap {
		cut := previewScanCap
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	var b strings.Builder
	runes := 0
	for line := range strings.SplitSeq(s, "\n") {
		if runes >= maxRunes {
			break
		}
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), ">") {
			continue
		}
		for _, r := range line {
			if r == '\t' || r == '\r' {
				r = ' '
			}
			b.WriteRune(r)
			runes++
			if runes >= maxRunes {
				break
			}
		}
		b.WriteByte(' ')
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// previewScanCap bounds how many bytes of a body a row preview reads.
const previewScanCap = 8 << 10

// stripHTMLPreview extracts up to maxRunes runes of visible text from HTML,
// dropping tags and skipping <style>/<script> bodies. It is bounded by both
// maxRunes of output and an absolute byte cap so a huge document stays cheap.
func stripHTMLPreview(body string, maxRunes int) string {
	const scanCap = previewScanCap
	lower := strings.ToLower(body)
	var b strings.Builder
	inTag := false
	runes := 0
	for i := 0; i < len(body) && i < scanCap && runes < maxRunes; {
		switch {
		case strings.HasPrefix(lower[i:], "<style"):
			i = skipHTMLElement(lower, i, "</style>")
			continue
		case strings.HasPrefix(lower[i:], "<script"):
			i = skipHTMLElement(lower, i, "</script>")
			continue
		case strings.HasPrefix(lower[i:], "<blockquote"):
			i = skipBlockquote(lower, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(body[i:])
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteByte(' ') // element boundaries become spaces
		case !inTag:
			b.WriteRune(r)
			runes++
		}
		i += size
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// skipBlockquote returns the index after the blockquote that opens at i,
// nested quotes included, so a reply previews its own text.
func skipBlockquote(lower string, i int) int {
	depth := 0
	for i < len(lower) {
		next := strings.Index(lower[i:], "blockquote")
		if next < 0 {
			return len(lower)
		}
		at := i + next
		i = at + len("blockquote")
		switch {
		case at >= 1 && lower[at-1] == '<':
			depth++
		case at >= 2 && lower[at-2:at] == "</":
			depth--
			if depth <= 0 {
				if end := strings.IndexByte(lower[i:], '>'); end >= 0 {
					return i + end + 1
				}
				return len(lower)
			}
		}
	}
	return len(lower)
}

func skipHTMLElement(lower string, i int, closing string) int {
	if idx := strings.Index(lower[i:], closing); idx >= 0 {
		return i + idx + len(closing)
	}
	return len(lower)
}

func truncateText(value string, width int) string {
	// truncateText is the shared chokepoint for every single-line cell (card
	// rows, reader meta, popup fields) — sanitize here so no width-hazard rune
	// survives into a measured line.
	value = sanitizeCellText(value)
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	if width == 1 {
		return "…"
	}
	runes := []rune(value)
	// The visible prefix is at most `width` cells, and every rune is ≥1 cell, so
	// we never need to consider more than the first `width` runes. Slicing here
	// keeps the shrink loop O(width) instead of O(len(value)²) — critical when a
	// card preview is built from a large (e.g. HTML) message body.
	if len(runes) > width {
		runes = runes[:width]
	}
	for len(runes) > 0 {
		candidate := string(runes) + "…"
		if lipgloss.Width(candidate) <= width {
			return candidate
		}
		runes = runes[:len(runes)-1]
	}
	return "…"
}

func listMessageTag(msg *models.Message) string {
	if msg == nil {
		return ""
	}
	for _, label := range msg.Labels {
		trimmed := strings.TrimSpace(label)
		if trimmed == "" || models.IsSystemMailboxLabel(trimmed) {
			continue
		}
		return strings.ReplaceAll(trimmed, "_", " ")
	}
	return ""
}

// attachmentInfos describes a message's attachments: from the loaded blobs
// when there are any, otherwise from the read-only summary a list row
// carries. It never fills msg.Attachments — a non-empty Attachments means
// "blobs loaded" to the save and safe-view paths.
func attachmentInfos(msg *models.Message) []models.AttachmentInfo {
	if msg == nil {
		return nil
	}
	if msg.Attachments != nil {
		infos := models.SummarizeAttachments(msg.Attachments)
		// A part the store did not size is as big as its loaded data
		// (spec-rw §1.7), so FILES and the v panel agree.
		i := 0
		for _, attachment := range msg.Attachments {
			if attachment == nil {
				continue
			}
			infos[i].Size = int64(attachmentSize(attachment))
			i++
		}
		return infos
	}
	return msg.AttachmentSummary
}

// attachmentSize is a part's size in bytes: the size the store recorded, or
// the length of its loaded data when it recorded none.
func attachmentSize(attachment *models.Attachment) int {
	if attachment.Size > 0 {
		return int(attachment.Size)
	}
	return len(attachment.Data)
}

// attachmentWord is the files column of a list row: the extension of a single
// file of a well-known type ("pdf"), "1 file" for any other single file, and
// "N files" for more. Inline parts (images the body shows) do not count.
func attachmentWord(msg *models.Message) string {
	files := attachmentFiles(msg)
	switch len(files) {
	case 0:
		return ""
	case 1:
		if ext := strings.ToLower(strings.TrimPrefix(path.Ext(files[0].Filename), ".")); knownFileExtension(ext) {
			return ext
		}
		return "1 file"
	}
	return strconv.Itoa(len(files)) + " files"
}

// knownFileExtension lists the file types a row names by extension.
func knownFileExtension(ext string) bool {
	switch ext {
	case "pdf", "ics", "zip", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "csv", "png", "jpg", "jpeg", "gif":
		return true
	}
	return false
}
