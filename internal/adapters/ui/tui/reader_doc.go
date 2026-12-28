package tui

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/pkg/maildoc"
)

// collapsedURLLen is the length above which a bare URL is shown as just its host
// (with "/…" when it has a path), hiding the long query soup by default. The full
// URL always stays the hyperlink target, so a click still opens it in full.
const collapsedURLLen = 50

// noteLabelWidth bounds a link's text in the link list, so the destination
// stays on the same line as the text that points at it.
const noteLabelWidth = 32

// readerView is a message body laid out for the reader: its lines, already
// wrapped to the viewport, and the links they contain. text is the body
// followed by the numbered link list; body is the same without the list, and
// notes are the listed links on their own, for a view that shows them apart
// (D's LINKS section).
type readerView struct {
	text  string
	body  string
	notes []readerNote
	links []readerLink
}

// readerNote is one numbered link of the link list under a body.
type readerNote struct {
	number int
	label  string
	url    string
	// misleading: the link text names another site than the target;
	// nonLatin: the target host is spelled with non-Latin letters.
	misleading, nonLatin bool
}

// readerLink is one link in a message body: the text the sender chose, the URL
// it really opens, and its footnote number (0 for a URL written out in the
// text, which needs no footnote — it shows its own destination).
type readerLink struct {
	label  string
	url    string
	number int
}

// readerNotesPlacement says where renderReaderDocument puts the list of
// numbered links.
type readerNotesPlacement int

const (
	// notesInline lists the numbered links under the body, in text.
	notesInline readerNotesPlacement = iota
	// notesSeparate leaves them out of text: the caller places notes itself
	// (R's LINKS section beside or under the text).
	notesSeparate
)

// readerColours are the SGR openers the reader draws its own marks with: the
// body text (restored after a mark), link markers (`[1]`), a misleading link's
// `[1 !]`, muted text (quotes and the notice) and lines (rules, in the
// palette's faint). The zero value keeps the plain attributes: a bold
// `[1 !]`, a plain `>`, a faint notice and rule.
type readerColours struct {
	text, marker, warning, muted, rule string
}

// readerOpts tunes renderReaderDocument; the zero value is the plain layout
// with the link list under the body.
type readerOpts struct {
	notes   readerNotesPlacement
	colours readerColours
	// foldedQuote is how many lines of quoted earlier mail were folded off
	// the end of the document; a notice line says so where they were.
	foldedQuote int
}

// renderReaderDocument lays a document out for the reader. Every style comes
// from here — none from the message — and every line is self-contained: it
// opens the styles and hyperlink it continues and closes them at its end, so a
// line can be prefixed (quote marks, list indents), scrolled or overlaid alone.
//
// Links keep their text inline, followed by a footnote number, and the numbered
// links are listed with the host each one really goes to (the full URL when
// expand is true): under the body, or apart in notes (opts.notes). Link text
// can say anything, so the list is where the destination is shown, and a link
// whose text names a site other than its target is flagged in both places.
func renderReaderDocument(doc *maildoc.Document, width int, expand bool, opts readerOpts) readerView {
	width = max(width, 1)
	r := &readerRenderer{expand: expand, seen: map[string]int{}, colours: opts.colours, base: opts.colours.text}
	var lines []string
	if notice := statsNotice(doc.Stats); notice != "" {
		if muted := opts.colours.muted; muted != "" {
			lines = append(lines, wrapLines(muted+notice+r.restore(), width)...)
		} else {
			lines = append(lines, wrapLines(faint(notice), width)...)
		}
		lines = append(lines, "")
	}
	lines = append(lines, r.blocks(doc.Blocks, width)...)
	if opts.foldedQuote > 0 {
		notice := foldedQuoteNotice(opts.foldedQuote)
		lines = append(lines, "")
		if muted := opts.colours.muted; muted != "" {
			lines = append(lines, wrapLines(muted+notice+r.restore(), width)...)
		} else {
			lines = append(lines, wrapLines(faint(notice), width)...)
		}
	}
	view := readerView{body: strings.Join(lines, "\n"), links: r.links}
	if notes := r.linkNotes(width); len(notes) > 0 && opts.notes == notesInline {
		lines = append(lines, "")
		lines = append(lines, notes...)
	}
	view.text = strings.Join(lines, "\n")
	for _, link := range r.links {
		if link.number == 0 {
			continue
		}
		view.notes = append(view.notes, readerNote{
			number: link.number, label: link.label, url: link.url,
			misleading: link.misleading(), nonLatin: !isASCII(urlHost(link.url)),
		})
	}
	return view
}

// renderReaderDocumentHead is the beginning of a document as plain text for
// the focus box: the blocks rendered as the reader renders them (so links get
// the same footnote numbers), with blank lines dropped, quoted blocks dropped
// when skipQuotes is set (their links are still numbered), joined into one
// flow and word-wrapped at width. It stops once it has enough text for
// maxLines, and the last line ends in ` …` when the text goes on.
func renderReaderDocumentHead(doc *maildoc.Document, width, maxLines int, skipQuotes bool) []string {
	if doc == nil || width < 1 || maxLines < 1 {
		return nil
	}
	r := &readerRenderer{seen: map[string]int{}}
	budget := width * (maxLines + 1)
	var words []string
	size := 0
	more := false
	for _, block := range doc.Blocks {
		if size > budget {
			more = true
			break
		}
		switch {
		case block.Kind == maildoc.BlockQuote && skipQuotes:
			r.blocks(block.Children, width) // numbers the quote's links, as the reader does
			continue
		case block.Kind == maildoc.BlockRule:
			continue
		}
		for _, line := range r.block(block, width) {
			for word := range strings.FieldsSeq(ansi.Strip(line)) {
				words = append(words, word)
				size += ansi.StringWidth(word) + 1
			}
		}
	}
	if len(words) == 0 {
		return nil
	}
	lines := strings.Split(ansi.Wrap(strings.Join(words, " "), width, ""), "\n")
	if len(lines) > maxLines {
		lines, more = lines[:maxLines], true
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	if more {
		// Make room for ` …` by dropping whole words from the end; a single
		// word wider than that is cut.
		last := lines[len(lines)-1]
		for lipgloss.Width(last)+2 > width {
			cut := strings.LastIndex(last, " ")
			if cut <= 0 {
				last = ansi.Truncate(last, max(width-2, 0), "")
				break
			}
			last = strings.TrimRight(last[:cut], " ")
		}
		lines[len(lines)-1] = last + " …"
	}
	return lines
}

type readerRenderer struct {
	expand bool
	links  []readerLink
	// seen maps a numbered link's URL to its entry in links: every link to
	// the same place shares one number, whatever its text says.
	seen    map[string]int
	notes   int // footnote numbers handed out
	id      int // hyperlink ids handed out
	colours readerColours
	// base is the foreground a mark hands back to: the text colour, or the
	// muted colour inside a quote ("" when no colours are set).
	base string
	// markerOnly is set while a block that is nothing but one link is drawn:
	// only its `[n]` is the hyperlink, not the text (see block).
	markerOnly bool
}

// restore is the sequence that hands the foreground back after a mark.
func (r *readerRenderer) restore() string {
	if r.base != "" {
		return r.base
	}
	return "\x1b[39m"
}

func (r *readerRenderer) blocks(blocks []maildoc.Block, width int) []string {
	var lines []string
	for _, block := range blocks {
		if block.SpaceBefore && len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, r.block(block, width)...)
	}
	return lines
}

// textBlock lays out a paragraph or heading. A block that is nothing but one
// link — how newsletters wrap their every line — gets its hyperlink on the
// `[n]` alone: terminals underline hyperlinked text (iTerm2, Ghostty), which
// would underline the whole message. A link inside a sentence keeps its text
// clickable, and a button stays a clickable chip.
func (r *readerRenderer) textBlock(block maildoc.Block, extra maildoc.Style, width int) []string {
	if link, ok := block.OnlyLink(); ok && !link.Bare && !link.Button {
		r.markerOnly = true
		defer func() { r.markerOnly = false }()
	}
	return wrapLines(r.inlines(block.Inlines, extra), width)
}

func (r *readerRenderer) block(block maildoc.Block, width int) []string {
	switch block.Kind {
	case maildoc.BlockParagraph:
		return r.textBlock(block, 0, width)
	case maildoc.BlockHeading:
		return r.textBlock(block, maildoc.Bold, width)
	case maildoc.BlockList:
		var lines []string
		for i, item := range block.Items {
			marker := "• "
			if block.Ordered {
				marker = strconv.Itoa(block.Start+i) + ". "
			}
			indent := lipgloss.Width(marker)
			if indent >= width {
				marker, indent = "", 0
			}
			lines = append(lines, prefixLines(r.blocks(item, width-indent), marker, strings.Repeat(" ", indent))...)
		}
		return lines
	case maildoc.BlockQuote:
		if width < 3 {
			return r.blocks(block.Children, width)
		}
		muted := r.colours.muted
		if muted == "" {
			// Without colours the mark is plain: the caller colours the
			// whole quoted line (D draws it muted, `>` included).
			return prefixLines(r.blocks(block.Children, width-2), "> ", "> ")
		}
		// A quote is muted throughout, marks inside it included: each line
		// opens the muted colour with its `> ` and closes it at its end.
		saved := r.base
		r.base = muted
		lines := r.blocks(block.Children, width-2)
		r.base = saved
		for i, line := range lines {
			lines[i] = muted + "> " + line + "\x1b[39m"
		}
		return lines
	case maildoc.BlockPre:
		var lines []string
		for line := range strings.SplitSeq(sanitizeWidthText(block.Text, true), "\n") {
			lines = append(lines, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
		}
		return lines
	case maildoc.BlockTable:
		return r.table(block.Rows, width)
	case maildoc.BlockRule:
		if rule := r.colours.rule; rule != "" {
			return []string{rule + strings.Repeat("─", width) + r.restore()}
		}
		return []string{faint(strings.Repeat("─", width))}
	}
	return nil
}

func prefixLines(lines []string, first, rest string) []string {
	for i := range lines {
		if i == 0 {
			lines[i] = first + lines[i]
		} else {
			lines[i] = rest + lines[i]
		}
	}
	return lines
}

func (r *readerRenderer) inlines(inlines []maildoc.Inline, extra maildoc.Style) string {
	var sb strings.Builder
	for _, inline := range inlines {
		style := inline.Style | extra
		switch inline.Kind {
		case maildoc.InlineText:
			sb.WriteString(styled(sanitizeWidthText(inline.Text, false), style))
		case maildoc.InlineBreak:
			sb.WriteByte('\n')
		case maildoc.InlineImage:
			sb.WriteString(styled("[img: "+sanitizeWidthText(inline.Text, false)+"]", maildoc.Muted))
		case maildoc.InlineLink:
			sb.WriteString(r.link(inline, style))
		}
	}
	return sb.String()
}

// link renders a link as an OSC 8 hyperlink to its full URL. A URL written in
// the text is labelled by itself (compacted to its host when long); any other
// link keeps its text and gets a footnote number, drawn as a reverse-video
// chip when the mail styled it as a button. Links to the same URL share a
// number; when one of them names another site in its text, the listed link
// takes that text, so the list warns about it as the marker does.
func (r *readerRenderer) link(inline maildoc.Inline, style maildoc.Style) string {
	target := terminalSafeURL(inline.URL)
	if target == "" {
		return styled(sanitizeWidthText(inline.Text, false), style)
	}
	if inline.Bare {
		label := target
		if !r.expand {
			label = collapseURL(target)
		}
		r.links = append(r.links, readerLink{label: target, url: target})
		return r.hyperlink(target, styled(sanitizeWidthText(label, false), style))
	}

	link := readerLink{label: sanitizeWidthText(inline.Text, false), url: target}
	if index, ok := r.seen[target]; ok {
		link.number = r.links[index].number
		if link.misleading() && !r.links[index].misleading() {
			r.links[index].label = link.label
		}
	} else {
		link.number = r.nextNumber()
		r.seen[target] = len(r.links)
		r.links = append(r.links, link)
	}
	label := styled(link.label, style)
	if inline.Button {
		label = "\x1b[7m " + link.label + " \x1b[27m"
	}
	marker := r.footnoteMarker(link.number, link.misleading())
	if r.markerOnly {
		return label + " " + r.hyperlink(target, strings.TrimPrefix(marker, " "))
	}
	return r.hyperlink(target, label+marker)
}

func (r *readerRenderer) nextNumber() int {
	r.notes++
	return r.notes
}

func (r *readerRenderer) hyperlink(target, label string) string {
	r.id++
	return ansi.SetHyperlink(target, "id=pstr"+strconv.Itoa(r.id)) + label + ansi.ResetHyperlink()
}

// linkNotes lists the numbered links with where each one really goes: the
// host, or the full URL when expand is true. A host spelled with non-Latin
// letters is flagged, since that is how a look-alike domain ("раураl.com" in
// Cyrillic) passes for the real one.
func (r *readerRenderer) linkNotes(width int) []string {
	var lines []string
	for _, note := range r.links {
		if note.number == 0 {
			continue
		}
		if len(lines) == 0 {
			lines = append(lines, faint("Links "+strings.Repeat("─", 12)))
		}
		target := displayHost(note.url)
		if r.expand {
			target = note.url
		}
		line := "[" + strconv.Itoa(note.number) + "] " + truncateText(note.label, noteLabelWidth) +
			" → " + r.hyperlink(note.url, sanitizeWidthText(target, false))
		switch {
		case note.misleading():
			line += " " + styled("(!) text names another site", maildoc.Bold)
		case !isASCII(urlHost(note.url)):
			line += " " + styled("(!) non-Latin letters in address", maildoc.Bold)
		}
		lines = append(lines, wrapLines(line, width)...)
	}
	return lines
}

// table draws a data table as aligned columns when it fits the width, and as
// one "Header: value · …" line per row when it does not.
func (r *readerRenderer) table(rows [][]maildoc.Cell, width int) []string {
	rendered := make([][]string, len(rows))
	columns := 0
	for i, row := range rows {
		for _, cell := range row {
			extra := maildoc.Style(0)
			if cell.Header {
				extra = maildoc.Bold
			}
			text := strings.ReplaceAll(r.inlines(cell.Inlines, extra), "\n", " ")
			rendered[i] = append(rendered[i], text)
		}
		columns = max(columns, len(row))
	}
	widths := make([]int, columns)
	for _, row := range rendered {
		for c, cell := range row {
			widths[c] = max(widths[c], lipgloss.Width(cell))
		}
	}
	total := 3 * (columns - 1)
	for _, w := range widths {
		total += w
	}
	separator := faint(" │ ")

	if total > width {
		header := []string(nil)
		if isHeaderRow(rows[0]) {
			header, rendered = rendered[0], rendered[1:]
		}
		var lines []string
		for _, row := range rendered {
			parts := make([]string, len(row))
			for c, cell := range row {
				parts[c] = cell
				if c < len(header) && ansi.Strip(header[c]) != "" {
					parts[c] = header[c] + ": " + cell
				}
			}
			lines = append(lines, wrapLines(strings.Join(parts, faint(" · ")), width)...)
		}
		return lines
	}

	var lines []string
	for i, row := range rendered {
		cells := make([]string, columns)
		for c := range cells {
			cell := ""
			if c < len(row) {
				cell = row[c]
			}
			if c < columns-1 {
				cell += strings.Repeat(" ", widths[c]-lipgloss.Width(cell))
			}
			cells[c] = cell
		}
		lines = append(lines, strings.Join(cells, separator))
		if i == 0 && isHeaderRow(rows[0]) {
			rule := make([]string, columns)
			for c, w := range widths {
				rule[c] = strings.Repeat("─", w)
			}
			lines = append(lines, faint(strings.Join(rule, "─┼─")))
		}
	}
	return lines
}

func isHeaderRow(row []maildoc.Cell) bool {
	for _, cell := range row {
		if !cell.Header {
			return false
		}
	}
	return len(row) > 0
}

// foldedQuoteNotice is the line R shows where a reply's quote was folded.
func foldedQuoteNotice(lines int) string {
	noun := "lines"
	if lines == 1 {
		noun = "line"
	}
	return glyphQuoteFold + " quoted text folded (" + strconv.Itoa(lines) + " " + noun + ") · Q shows it"
}

// statsNotice says what the conversion kept from the reader, so filtering is
// never silent.
func statsNotice(stats maildoc.Stats) string {
	var parts []string
	add := func(count int, one, many string) {
		switch {
		case count == 1:
			parts = append(parts, "1 "+one)
		case count > 1:
			parts = append(parts, strconv.Itoa(count)+" "+many)
		}
	}
	add(stats.RemoteImages, "remote image not loaded", "remote images not loaded")
	add(stats.EmbeddedImages, "embedded image (B to view)", "embedded images (B to view)")
	add(stats.TrackingPixels, "tracking pixel removed", "tracking pixels removed")
	add(stats.HiddenElements, "hidden block removed", "hidden blocks removed")
	if stats.Truncated {
		parts = append(parts, "message too large, shown in part")
	}
	return strings.Join(parts, " · ")
}

// styled wraps text in the SGR attributes of style, closing exactly those
// attributes afterwards — never a full reset, which would clobber the reader's
// foreground colour.
func styled(text string, style maildoc.Style) string {
	if text == "" || style == 0 {
		return text
	}
	var on, off []string
	switch {
	case style&maildoc.Bold != 0:
		on, off = append(on, "1"), append(off, "22")
	case style&maildoc.Muted != 0:
		on, off = append(on, "2"), append(off, "22")
	}
	if style&maildoc.Italic != 0 {
		on, off = append(on, "3"), append(off, "23")
	}
	if style&maildoc.Underline != 0 {
		on, off = append(on, "4"), append(off, "24")
	}
	if style&maildoc.Strike != 0 {
		on, off = append(on, "9"), append(off, "29")
	}
	if len(on) == 0 {
		return text
	}
	return "\x1b[" + strings.Join(on, ";") + "m" + text + "\x1b[" + strings.Join(off, ";") + "m"
}

func faint(text string) string {
	return styled(text, maildoc.Muted)
}

// wrapLines soft-wraps text to width and makes every resulting line
// self-contained (see balanceLines).
func wrapLines(text string, width int) []string {
	return balanceLines(strings.Split(wrapToWidth(text, width), "\n"))
}

// wrapToWidth soft-wraps text to width, breaking overly long tokens (e.g. URLs)
// so the reader never runs a line off the right edge of the viewport.
func wrapToWidth(text string, width int) string {
	if width < 1 {
		return text
	}
	return ansi.Wrap(text, width, "")
}

var (
	sgrSequence       = regexp.MustCompile(`\x1b\[([0-9;]*)m`)
	hyperlinkSequence = regexp.MustCompile(`\x1b\]8;([^;\x07]*);([^\x07]*)\x07`)
)

// balanceLines makes each line carry its own styling: attributes, a
// foreground colour and a hyperlink still open at the end of a line are
// closed there and reopened at the start of the next. Only the sequences this
// renderer emits are tracked.
func balanceLines(lines []string) []string {
	active := map[string]bool{} // SGR attribute codes currently on
	link := ""                  // the open hyperlink's opening sequence
	fg := ""                    // the open foreground's opening sequence
	order := []string{"1", "2", "3", "4", "7", "9"}
	offCode := map[string]string{"1": "22", "2": "22", "3": "23", "4": "24", "7": "27", "9": "29"}
	for i, line := range lines {
		var prefix strings.Builder
		for _, code := range order {
			if active[code] {
				prefix.WriteString("\x1b[" + code + "m")
			}
		}
		prefix.WriteString(fg)
		prefix.WriteString(link)

		for _, match := range sgrSequence.FindAllStringSubmatch(line, -1) {
			codes := strings.Split(match[1], ";")
			for c := 0; c < len(codes); c++ {
				switch code := codes[c]; {
				case code == "" || code == "0":
					clear(active)
					fg = ""
				case code == "38":
					// 38;5;N or 38;2;R;G;B: the arguments are not attributes.
					n := 3
					if c+1 < len(codes) && codes[c+1] == "2" {
						n = 5
					}
					end := min(c+n, len(codes))
					fg = "\x1b[" + strings.Join(codes[c:end], ";") + "m"
					c = end - 1
				case code == "48" || code == "58":
					if c+1 < len(codes) && codes[c+1] == "2" {
						c += 4
					} else {
						c += 2
					}
				case code == "39":
					fg = ""
				case len(code) == 2 && (code[0] == '3' || code[0] == '9') && code[1] >= '0' && code[1] <= '7':
					fg = "\x1b[" + code + "m"
				case code == "1", code == "2", code == "3", code == "4", code == "7", code == "9":
					active[code] = true
				case code == "22":
					active["1"], active["2"] = false, false
				case code == "23", code == "24", code == "27", code == "29":
					for on, off := range offCode {
						if off == code {
							active[on] = false
						}
					}
				}
			}
		}
		for _, match := range hyperlinkSequence.FindAllStringSubmatch(line, -1) {
			if match[2] == "" {
				link = ""
			} else {
				link = match[0]
			}
		}

		var suffix strings.Builder
		if link != "" {
			suffix.WriteString(ansi.ResetHyperlink())
		}
		if fg != "" {
			suffix.WriteString("\x1b[39m")
		}
		closed := map[string]bool{}
		for _, code := range order {
			if active[code] && !closed[offCode[code]] {
				suffix.WriteString("\x1b[" + offCode[code] + "m")
				closed[offCode[code]] = true
			}
		}
		lines[i] = prefix.String() + line + suffix.String()
	}
	return lines
}

// terminalSafeURL returns target with anything that could break out of an
// OSC 8 sequence removed — control characters, including ESC and BEL — or ""
// when what remains is not an http(s) URL.
func terminalSafeURL(target string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, target)
	lower := strings.ToLower(clean)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return ""
	}
	return clean
}

func collapseURL(raw string) string {
	if lipgloss.Width(raw) <= collapsedURLLen {
		return raw
	}
	s := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	host, _, hasPath := strings.Cut(s, "/")
	switch {
	case host == "":
		return truncateText(raw, collapsedURLLen)
	case hasPath:
		return host + "/…" // there is a path/query we are hiding
	default:
		return host
	}
}

// footnoteMarker is the inline reference to a listed link: " [3]", or " [3 !]"
// when the link text names a different site than its target. With colours
// set the marker is in the marker colour and `[3 !]` in the warning colour;
// without them `[3 !]` is bold.
func (r *readerRenderer) footnoteMarker(number int, misleading bool) string {
	text := "[" + strconv.Itoa(number) + "]"
	colour := r.colours.marker
	if misleading {
		text = "[" + strconv.Itoa(number) + " !]"
		colour = r.colours.warning
	}
	if colour == "" {
		if misleading {
			return " " + styled(text, maildoc.Bold)
		}
		return " " + text
	}
	return " " + colour + text + r.restore()
}

// misleading reports whether the link text names a site — "promo.example",
// "https://bank.com/login" — other than the one the link opens. A subdomain of
// the named site is fine; anything else is how phishing mail reads.
func (l readerLink) misleading() bool {
	match := domainLabelPattern.FindStringSubmatch(strings.TrimRight(l.label, ".,;:!?"))
	if match == nil || fileExtensions[strings.ToLower(match[2])] {
		return false
	}
	named, actual := normalizeHost(match[1]), normalizeHost(urlHost(l.url))
	return actual == "" || (actual != named && !strings.HasSuffix(actual, "."+named))
}

// domainLabelPattern matches link text that is entirely a domain or URL (group
// 1 the host, group 2 its top-level label). Text that merely mentions a domain
// ("details at site.ru") is prose, not a claim about the target.
var domainLabelPattern = regexp.MustCompile(`(?i)^(?:https?://)?((?:[\p{L}\p{N}-]+\.)+(\p{L}{2,}))(?:[:/?#]\S*)?$`)

// fileExtensions are "top-level labels" that are really file names ("report.pdf")
// linked to wherever the file is hosted — not a claim about the site.
var fileExtensions = map[string]bool{
	"pdf": true, "doc": true, "docx": true, "xls": true, "xlsx": true, "ppt": true, "pptx": true,
	"csv": true, "txt": true, "zip": true, "rar": true, "html": true, "htm": true,
	"jpg": true, "jpeg": true, "png": true, "gif": true, "mp3": true, "mp4": true,
}

func urlHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

// displayHost is the host a URL opens, falling back to the raw URL when there
// is none.
func displayHost(raw string) string {
	if host := urlHost(raw); host != "" {
		return strings.ToLower(host)
	}
	return raw
}

func normalizeHost(host string) string {
	return strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(host), "."), "www.")
}

func isASCII(text string) bool {
	for _, r := range text {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}
