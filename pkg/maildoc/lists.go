package maildoc

import (
	"regexp"
	"slices"
	"strings"
)

// itemPattern matches a line written as a list item by hand: a number ("1."
// "2)"), a bullet or dash, or an emoji, then a space.
var itemPattern = regexp.MustCompile(
	`^[ \t\x{00A0}]*(?:(\d{1,3}[.)])|([•·∙▪▫◦●○■□◆◇▸▹►▶➤➢→⇒–—*+✓✔✗✘☑-])|(\p{So}))[\p{So}\p{Sk}\p{Mn}\x{200D}]*[ \t\x{00A0}]`,
)

// itemMarker names the kind of list item a line starts, or returns "" for a
// line that is not one. Numbered items are one kind, every emoji is one kind
// (a list often changes its emoji from line to line), and every other marker is
// its own kind.
func itemMarker(line string) string {
	match := itemPattern.FindStringSubmatch(line)
	switch {
	case match == nil:
		return ""
	case match[1] != "":
		return "1."
	case match[2] != "":
		return match[2]
	}
	return "emoji"
}

// tightenLists closes the gaps between the items of a list. Mail lays a list
// out with space between items — paragraph margins around "— item" lines, a
// list per item, blank lines in plain text — and a terminal reads better with
// one item to a line. A gap goes only where both sides are items of one kind:
// two lists in a row, or two lines that open with the same marker. The space
// above the first item and below the last one stays.
func tightenLists(blocks []Block) []Block {
	for i := range blocks {
		block := &blocks[i]
		switch block.Kind {
		case BlockParagraph:
			block.Inlines = tightenLines(block.Inlines)
		case BlockList:
			for j := range block.Items {
				block.Items[j] = tightenLists(block.Items[j])
			}
		case BlockQuote:
			block.Children = tightenLists(block.Children)
		case BlockHeading, BlockPre, BlockTable, BlockRule:
		}
		if i > 0 && block.SpaceBefore && continuesList(blocks[i-1], *block) {
			block.SpaceBefore = false
		}
	}
	return blocks
}

func continuesList(prev, next Block) bool {
	switch {
	case prev.Kind == BlockList && next.Kind == BlockList:
		return prev.Ordered == next.Ordered
	case prev.Kind == BlockParagraph && next.Kind == BlockParagraph:
		return sameItems(splitLines(prev.Inlines), splitLines(next.Inlines)[0])
	}
	return false
}

// tightenLines drops the blank lines between two items of a hand-written list
// inside one paragraph: stacked <br>s, or blank lines in plain text.
func tightenLines(inlines []Inline) []Inline {
	lines := splitLines(inlines)
	if len(lines) < 3 {
		return inlines
	}
	keep := make([][]Inline, 0, len(lines))
	for i := 0; i < len(lines); {
		if !isBlankLine(lines[i]) {
			keep = append(keep, lines[i])
			i++
			continue
		}
		end := i
		for end < len(lines) && isBlankLine(lines[end]) {
			end++
		}
		if i == 0 || end == len(lines) || !sameItems(lines[:i], lines[end]) {
			keep = append(keep, lines[i:end]...)
		}
		i = end
	}
	if len(keep) == len(lines) {
		return inlines
	}
	out := make([]Inline, 0, len(inlines))
	for i, line := range keep {
		if i > 0 {
			out = append(out, Inline{Kind: InlineBreak})
		}
		out = append(out, line...)
	}
	return out
}

// sameItems reports whether next opens an item of the kind the last item in
// before is. Lines indented under that item, as plain text wraps a long one,
// still belong to it.
func sameItems(before [][]Inline, next []Inline) bool {
	marker := itemMarker(lineText(next))
	if marker == "" {
		return false
	}
	for _, line := range slices.Backward(before) {
		text := lineText(line)
		if own := itemMarker(text); own != "" {
			return own == marker
		}
		if !strings.HasPrefix(text, " ") && !strings.HasPrefix(text, "\t") {
			return false
		}
	}
	return false
}

// splitLines cuts inline content at its line breaks; a blank line comes out
// as an empty line. There is always at least one line.
func splitLines(inlines []Inline) [][]Inline {
	lines := [][]Inline{nil}
	for _, inline := range inlines {
		if inline.Kind == InlineBreak {
			lines = append(lines, nil)
			continue
		}
		lines[len(lines)-1] = append(lines[len(lines)-1], inline)
	}
	return lines
}

func isBlankLine(line []Inline) bool {
	for _, inline := range line {
		if inline.Kind != InlineText || strings.TrimSpace(inline.Text) != "" {
			return false
		}
	}
	return true
}

// lineText is the text a line shows: its runs and its links' labels.
func lineText(line []Inline) string {
	var sb strings.Builder
	for _, inline := range line {
		if inline.Kind == InlineText || inline.Kind == InlineLink {
			sb.WriteString(inline.Text)
		}
	}
	return sb.String()
}
