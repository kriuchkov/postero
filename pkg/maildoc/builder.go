package maildoc

import (
	"strings"
	"unicode"
)

// builder accumulates inline runs into paragraphs and paragraphs into blocks.
type builder struct {
	blocks  []Block
	inlines []Inline
	// before is the vertical space, in pixels, waiting above the next block;
	// after collects space met while a paragraph is still open (the bottom
	// padding of a cell on its row), which lands below that paragraph.
	before, after float64
}

// space records vertical space from the layout at the current position.
func (b *builder) space(px float64) {
	if hasContent(b.inlines) {
		b.after = max(b.after, px)
		return
	}
	b.before = max(b.before, px)
}

// emit appends a finished block, marking it with the space collected above it.
func (b *builder) emit(block Block) {
	block.SpaceBefore = len(b.blocks) > 0 && b.before >= gapThreshold
	b.blocks = append(b.blocks, block)
	b.before, b.after = b.after, 0
}

func hasContent(inlines []Inline) bool {
	for _, inline := range inlines {
		if inline.Kind != InlineBreak && (inline.Kind != InlineText || strings.TrimSpace(inline.Text) != "") {
			return true
		}
	}
	return false
}

// text appends a run, merging it into the previous run of the same style and
// dropping a leading space where the line already ends in one.
func (b *builder) text(s string, style Style) {
	if strings.HasPrefix(s, " ") && b.endsWithSpace() {
		s = s[1:]
	}
	if s == "" {
		return
	}
	if n := len(b.inlines); n > 0 && b.inlines[n-1].Kind == InlineText && b.inlines[n-1].Style == style {
		b.inlines[n-1].Text += s
		return
	}
	b.inlines = append(b.inlines, Inline{Kind: InlineText, Text: s, Style: style})
}

// textWithURLs appends text, making the http(s) URLs written in it bare links.
func (b *builder) textWithURLs(s string, style Style) {
	last := 0
	for _, match := range bareURLPattern.FindAllStringIndex(s, -1) {
		url := strings.TrimRight(s[match[0]:match[1]], ".,;:!?'")
		b.text(s[last:match[0]], style)
		b.link(Inline{Kind: InlineLink, Text: url, URL: url, Style: style, Bare: true})
		last = match[0] + len(url)
	}
	b.text(s[last:], style)
}

func (b *builder) endsWithSpace() bool {
	if len(b.inlines) == 0 {
		return true
	}
	last := b.inlines[len(b.inlines)-1]
	switch last.Kind {
	case InlineBreak:
		return true
	case InlineText:
		return strings.HasSuffix(last.Text, " ")
	case InlineLink, InlineImage:
		return false
	}
	return false
}

func (b *builder) lineBreak() {
	b.inlines = append(b.inlines, Inline{Kind: InlineBreak})
}

func (b *builder) image(alt string) {
	b.inlines = append(b.inlines, Inline{Kind: InlineImage, Text: alt})
}

// link appends a link. Mail builders often split one link into adjacent anchors
// ("на" + "форум"), which would read as two links, so an anchor that follows
// one with the same target — directly or across a space — is folded into it.
// Different links that touch get a space between them.
func (b *builder) link(in Inline) {
	last := len(b.inlines) - 1
	gap := ""
	if last >= 0 && b.inlines[last].Kind == InlineText && strings.TrimSpace(b.inlines[last].Text) == "" {
		gap = " "
		last--
	}
	if last >= 0 && b.inlines[last].Kind == InlineLink && !b.inlines[last].Bare && !in.Bare && b.inlines[last].URL == in.URL {
		b.inlines[last].Text += gap + in.Text
		b.inlines[last].Button = b.inlines[last].Button || in.Button
		b.inlines = b.inlines[:last+1]
		return
	}
	if n := len(b.inlines); n > 0 && b.inlines[n-1].Kind == InlineLink {
		b.text(" ", 0)
	}
	b.inlines = append(b.inlines, in)
}

// flush closes the pending inline runs into a paragraph.
func (b *builder) flush() {
	inlines := trimInlines(b.inlines)
	b.inlines = nil
	if len(inlines) > 0 {
		b.emit(Block{Kind: BlockParagraph, Inlines: inlines})
		return
	}
	b.before, b.after = max(b.before, b.after), 0
}

func (b *builder) block(block Block) {
	b.flush()
	b.emit(block)
}

func (b *builder) finish() []Block {
	b.flush()
	return b.blocks
}

// trimInlines drops empty runs, the spaces at the edges of every line and the
// line breaks at the edges of the paragraph. Stacked <br>s keep at most one
// blank line between the lines they separate.
func trimInlines(in []Inline) []Inline {
	out := make([]Inline, 0, len(in))
	for _, inline := range in {
		if inline.Kind == InlineText && inline.Text == "" {
			continue
		}
		if inline.Kind == InlineBreak {
			trimTrailingSpace(&out)
			if len(out) == 0 || (len(out) > 1 && out[len(out)-1].Kind == InlineBreak && out[len(out)-2].Kind == InlineBreak) {
				continue
			}
		}
		if inline.Kind == InlineText && (len(out) == 0 || out[len(out)-1].Kind == InlineBreak) {
			inline.Text = strings.TrimLeft(inline.Text, " ")
			if inline.Text == "" {
				continue
			}
		}
		out = append(out, inline)
	}
	trimTrailingSpace(&out)
	for len(out) > 0 && out[len(out)-1].Kind == InlineBreak {
		out = out[:len(out)-1]
		trimTrailingSpace(&out)
	}
	return out
}

func trimTrailingSpace(out *[]Inline) {
	for len(*out) > 0 {
		last := &(*out)[len(*out)-1]
		if last.Kind != InlineText {
			return
		}
		last.Text = strings.TrimRight(last.Text, " ")
		if last.Text != "" {
			return
		}
		*out = (*out)[:len(*out)-1]
	}
}

// collapseSpace turns every run of whitespace into one space, and drops the
// invisible format characters (zero-width joiners, soft hyphens, the combining
// grapheme joiner) that preheader filler and spam padding are made of.
func collapseSpace(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = true
			continue
		case unicode.Is(unicode.Cf, r), r == '\u034F':
			continue
		}
		if space {
			sb.WriteByte(' ')
			space = false
		}
		sb.WriteRune(r)
	}
	if space {
		sb.WriteByte(' ')
	}
	return sb.String()
}

// plainText flattens inline runs to their visible text: a link's label, an
// image's alt text, a space for a line break.
func plainText(inlines []Inline) string {
	var sb strings.Builder
	for _, inline := range inlines {
		if inline.Kind == InlineBreak {
			sb.WriteByte(' ')
			continue
		}
		if inline.Kind == InlineImage {
			sb.WriteString(" " + inline.Text + " ")
			continue
		}
		sb.WriteString(inline.Text)
	}
	return strings.TrimSpace(collapseSpace(sb.String()))
}

// flattenBlocks joins the text of blocks into inline runs, for places that can
// hold only inline content (a link label, a table cell).
func flattenBlocks(blocks []Block, inlines []Inline) []Inline {
	out := []Inline{}
	var walk func(blocks []Block)
	walk = func(blocks []Block) {
		for _, block := range blocks {
			if len(out) > 0 {
				out = append(out, Inline{Kind: InlineText, Text: " "})
			}
			switch block.Kind {
			case BlockParagraph, BlockHeading:
				out = append(out, block.Inlines...)
			case BlockPre:
				out = append(out, Inline{Kind: InlineText, Text: collapseSpace(block.Text)})
			case BlockQuote:
				walk(block.Children)
			case BlockList:
				for _, item := range block.Items {
					walk(item)
				}
			case BlockTable:
				for _, row := range block.Rows {
					for _, cell := range row {
						out = append(out, cell.Inlines...)
						out = append(out, Inline{Kind: InlineText, Text: " "})
					}
				}
			case BlockRule:
			}
		}
	}
	walk(blocks)
	if len(out) > 0 && len(inlines) > 0 {
		out = append(out, Inline{Kind: InlineText, Text: " "})
	}
	return append(out, inlines...)
}
