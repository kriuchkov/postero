// Package maildoc turns an untrusted mail body into a small typed document that
// a renderer can draw without parsing text a second time.
//
// Mail is written by strangers. Converting HTML to a Markdown string and then
// parsing that string again lets text in the message pose as markup: a plain
// "[bank.com](https://evil)" becomes a link, a literal "**" turns bold. In a
// typed document text from the message is only ever text; structure comes only
// from tags this package recognised, and only the ones on its allowlist.
//
// The conversion is also a filter. Content the sender hid from a mail client is
// dropped rather than revealed, remote images are never fetched, only http(s)
// links stay clickable, and the input is bounded so a hostile message cannot
// make parsing or rendering arbitrarily expensive. What was removed is counted
// in Stats, so a reader can say so instead of filtering silently.
package maildoc

import (
	"regexp"
	"strings"
)

// BlockKind is the type of a block-level element.
type BlockKind int

const (
	BlockParagraph BlockKind = iota
	BlockHeading
	BlockList
	BlockQuote
	BlockPre
	BlockTable
	BlockRule
)

// Block is one block-level element. Which fields are set depends on Kind.
type Block struct {
	Kind BlockKind
	// SpaceBefore marks a visible gap above the block in the original layout
	// (margins, padding, spacer cells), which a reader shows as a blank line.
	// Gaps between the items of a list are not kept: a list reads one item to
	// a line.
	SpaceBefore bool
	// Inlines is the content of a paragraph or heading.
	Inlines []Inline
	// Level is a heading's level, 1–6.
	Level int
	// Ordered, Start and Items describe a list; each item is its own blocks, so
	// items can hold paragraphs, quotes and nested lists.
	Ordered bool
	Start   int
	Items   [][]Block
	// Children is a quote's content.
	Children []Block
	// Text is preformatted text, whitespace kept.
	Text string
	// Rows is a data table; layout tables never become a BlockTable.
	Rows [][]Cell
}

// Cell is one table cell.
type Cell struct {
	Inlines []Inline
	Header  bool
}

// InlineKind is the type of an inline element.
type InlineKind int

const (
	InlineText InlineKind = iota
	InlineLink
	InlineImage
	InlineBreak
)

// Style is a set of text attributes.
type Style uint8

const (
	Bold Style = 1 << iota
	Italic
	Underline
	Strike
	Code
	// Muted marks small print: <small>, or a tiny inline font size.
	Muted
)

// Inline is one run of inline content.
type Inline struct {
	Kind InlineKind
	// Text is the run's text, a link's label, or an image's alt text.
	Text  string
	Style Style
	// URL is a link's target; it is always http or https.
	URL string
	// Bare marks a link whose label is its own URL (a URL written in text).
	Bare bool
	// Button marks a link styled as a call-to-action button.
	Button bool
}

// Stats counts what the conversion removed or did not load.
type Stats struct {
	// HiddenElements counts elements dropped because the sender hid them.
	HiddenElements int
	// RemoteImages counts images that would be fetched from the network.
	RemoteImages int
	// EmbeddedImages counts images carried inside the message (cid:, data:).
	EmbeddedImages int
	// TrackingPixels counts 1×1 images, which exist only to report an open.
	TrackingPixels int
	// Truncated is set when a size, node or depth limit cut the input short.
	Truncated bool
}

// Document is a parsed mail body.
type Document struct {
	Blocks []Block
	Stats  Stats
}

// Limits bound the work a single message can cause.
const (
	// MaxInputBytes is the largest body parsed; the rest is cut off.
	MaxInputBytes = 2 << 20
	maxNodes      = 50_000
	maxDepth      = 128
	maxQuoteDepth = 16
	maxTableRows  = 200
	maxTableCols  = 12
)

// attributionPattern matches the line a mail client writes above a quote
// ("On Tue, Ivan wrote:", "Вт, 22 сент. Иван пишет:").
var attributionPattern = regexp.MustCompile(`(?i)(wrote|написал[аи]?|пишет|a écrit|schrieb|escribió|scrisse)\s*:\s*$`)

// WithoutQuotedTail returns the document without the quote of earlier mail a
// reply ends with — and the "… wrote:" line above it — for showing a
// conversation, where every earlier message is already on screen.
func (d *Document) WithoutQuotedTail() *Document {
	blocks := append([]Block(nil), d.Blocks...)
	for len(blocks) > 1 && blocks[len(blocks)-1].Kind == BlockQuote {
		blocks = blocks[:len(blocks)-1]
		if len(blocks) == 0 || blocks[len(blocks)-1].Kind != BlockParagraph {
			continue
		}
		// The attribution is the paragraph's last line; the reply may share
		// the paragraph (plain text keeps blank lines inside one).
		last := blocks[len(blocks)-1]
		cut := len(last.Inlines)
		for cut > 0 && last.Inlines[cut-1].Kind != InlineBreak {
			cut--
		}
		if !attributionPattern.MatchString(plainText(last.Inlines[cut:])) {
			continue
		}
		kept := last.Inlines[:cut]
		for len(kept) > 0 && kept[len(kept)-1].Kind == InlineBreak {
			kept = kept[:len(kept)-1]
		}
		if len(kept) == 0 {
			blocks = blocks[:len(blocks)-1]
			continue
		}
		last.Inlines = kept
		blocks[len(blocks)-1] = last
	}
	return &Document{Blocks: blocks, Stats: d.Stats}
}

// OnlyLink returns the link a paragraph or heading consists of when it holds
// nothing else — no other text, image or second link; blank text and line
// breaks around the link don't count. Newsletters wrap whole blocks in a link.
func (b Block) OnlyLink() (Inline, bool) {
	if b.Kind != BlockParagraph && b.Kind != BlockHeading {
		return Inline{}, false
	}
	var link Inline
	found := false
	for _, inline := range b.Inlines {
		switch {
		case inline.Kind == InlineBreak:
		case inline.Kind == InlineText && strings.TrimSpace(inline.Text) == "":
		case inline.Kind == InlineLink && !found:
			link, found = inline, true
		default:
			return Inline{}, false
		}
	}
	return link, found
}

// echoWindow is how many text blocks at the top of a message may repeat its
// subject: a newsletter's headline comes under a logo and a row of links.
const echoWindow = 4

// WithoutEchoes returns the document without the blocks a newsletter repeats
// for its layout rather than its content: a block that is only a link labelled
// like the text block above it (a logo's alt text over the same name), and,
// near the top, a block that only repeats the subject, which the reader shows
// already. Text that is not a link is never dropped as a repeat, and the
// subject is dropped once and never when it is all the message says.
func (d *Document) WithoutEchoes(subject string) *Document {
	want := echoKey(subject)
	texts := 0
	for _, block := range d.Blocks {
		if isTextBlock(block) && echoKey(plainText(block.Inlines)) != "" {
			texts++
		}
	}
	blocks := make([]Block, 0, len(d.Blocks))
	previous := ""  // the text of the block above, "" after any other kind
	seen := 0       // text blocks looked at, for echoWindow
	spaced := false // a dropped block's gap, kept for the next block
	subjectGone := false
	for _, block := range d.Blocks {
		if !isTextBlock(block) {
			block.SpaceBefore = block.SpaceBefore || spaced
			blocks, previous, spaced = append(blocks, block), "", false
			continue
		}
		key := echoKey(plainText(block.Inlines))
		seen++
		_, onlyLink := block.OnlyLink()
		repeat := key != "" && key == previous && onlyLink
		echo := key != "" && key == want && !subjectGone && seen <= echoWindow && texts > 1
		if repeat || echo {
			spaced = spaced || block.SpaceBefore
			subjectGone = subjectGone || echo
			continue
		}
		block.SpaceBefore = block.SpaceBefore || spaced
		blocks, previous, spaced = append(blocks, block), key, false
	}
	return &Document{Blocks: blocks, Stats: d.Stats}
}

func isTextBlock(block Block) bool {
	return block.Kind == BlockParagraph || block.Kind == BlockHeading
}

// echoKey is text as WithoutEchoes compares it: case and spacing ignored.
func echoKey(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
