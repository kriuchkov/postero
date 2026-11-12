package maildoc

import (
	"regexp"
	"strings"
)

// bareURLPattern matches an http(s) URL written in plain text.
var bareURLPattern = regexp.MustCompile(`https?://[^\s<>"()]+`)

// FromText parses a plain-text mail body. Nothing in it is read as markup — a
// "**" or "[text](url)" stays literal text — except the two conventions of
// plain-text mail itself: ">" quoting and URLs written out in full.
func FromText(text string) *Document {
	doc := &Document{}
	if len(text) > MaxInputBytes {
		text = text[:MaxInputBytes]
		doc.Stats.Truncated = true
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	doc.Blocks = tightenLists(textBlocks(strings.Split(strings.Trim(text, "\n"), "\n"), 0))
	return doc
}

// textBlocks splits lines into paragraphs and ">" quotes, recursing into each
// quote one level down. Blank lines inside a paragraph are kept: plain-text
// mail spaces its paragraphs with them.
func textBlocks(lines []string, depth int) []Block {
	var blocks []Block
	for start := 0; start < len(lines); {
		quoted := depth < maxQuoteDepth && isQuoted(lines[start])
		end := start
		for end < len(lines) && (depth < maxQuoteDepth && isQuoted(lines[end])) == quoted {
			end++
		}
		run := lines[start:end]
		start = end
		if quoted {
			inner := make([]string, len(run))
			for i, line := range run {
				inner[i] = unquote(line)
			}
			if children := textBlocks(trimBlankLines(inner), depth+1); len(children) > 0 {
				blocks = append(blocks, Block{Kind: BlockQuote, Children: children})
			}
			continue
		}
		if inlines := textInlines(trimBlankLines(run)); len(inlines) > 0 {
			blocks = append(blocks, Block{Kind: BlockParagraph, Inlines: inlines})
		}
	}
	return blocks
}

func isQuoted(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " "), ">")
}

func unquote(line string) string {
	line = strings.TrimPrefix(strings.TrimLeft(line, " "), ">")
	return strings.TrimPrefix(line, " ")
}

func trimBlankLines(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// textInlines turns lines into text runs and line breaks, with URLs written in
// the text made into bare links.
func textInlines(lines []string) []Inline {
	var out []Inline
	for i, line := range lines {
		if i > 0 {
			out = append(out, Inline{Kind: InlineBreak})
		}
		line = strings.TrimRight(line, " \t")
		last := 0
		for _, match := range bareURLPattern.FindAllStringIndex(line, -1) {
			url := strings.TrimRight(line[match[0]:match[1]], ".,;:!?'")
			if last < match[0] {
				out = append(out, Inline{Kind: InlineText, Text: line[last:match[0]]})
			}
			out = append(out, Inline{Kind: InlineLink, Text: url, URL: url, Bare: true})
			last = match[0] + len(url)
		}
		if last < len(line) {
			out = append(out, Inline{Kind: InlineText, Text: line[last:]})
		}
	}
	return out
}
