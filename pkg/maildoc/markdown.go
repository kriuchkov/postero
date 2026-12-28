package maildoc

import (
	"regexp"
	"strconv"
	"strings"
)

var blankLines = regexp.MustCompile(`\n{2,}`)

// Markdown renders the document as Markdown-ish plain text, for places that
// want text rather than a rendered view: reply quoting and the AI digest. It
// keeps a single line pitch; the layout gaps in Block.SpaceBefore are for the
// reader. Link labels and targets are escaped so text from the message cannot
// close a link early and forge one of its own.
func (d *Document) Markdown() string {
	lines := blocksMarkdown(d.Blocks)
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n"))
}

func blocksMarkdown(blocks []Block) []string {
	var lines []string
	for _, block := range blocks {
		switch block.Kind {
		case BlockParagraph:
			lines = append(lines, strings.Split(inlinesMarkdown(block.Inlines), "\n")...)
		case BlockHeading:
			text := strings.ReplaceAll(inlinesMarkdown(block.Inlines), "\n", " ")
			lines = append(lines, strings.Repeat("#", block.Level)+" "+text)
		case BlockList:
			for i, item := range block.Items {
				marker := "- "
				if block.Ordered {
					marker = strconv.Itoa(block.Start+i) + ". "
				}
				lines = append(lines, prefixLines(blocksMarkdown(item), marker, "  ")...)
			}
		case BlockQuote:
			lines = append(lines, prefixLines(blocksMarkdown(block.Children), "> ", "> ")...)
		case BlockPre:
			lines = append(lines, strings.Split(block.Text, "\n")...)
		case BlockTable:
			for _, row := range block.Rows {
				cells := make([]string, len(row))
				for i, cell := range row {
					cells[i] = strings.ReplaceAll(inlinesMarkdown(cell.Inlines), "\n", " ")
				}
				lines = append(lines, strings.Join(cells, " | "))
			}
		case BlockRule:
			lines = append(lines, "---")
		}
	}
	return lines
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

func inlinesMarkdown(inlines []Inline) string {
	var sb strings.Builder
	for _, inline := range inlines {
		switch inline.Kind {
		case InlineText:
			sb.WriteString(emphasis(inline.Text, inline.Style))
		case InlineLink:
			if inline.Bare {
				sb.WriteString(inline.URL)
				continue
			}
			sb.WriteString("[" + escapeLabel(inline.Text) + "](" + escapeTarget(inline.URL) + ")")
		case InlineImage:
			sb.WriteString("[img: " + escapeLabel(inline.Text) + "]")
		case InlineBreak:
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

// emphasis wraps text in Markdown bold/italic markers, keeping its edge spaces
// outside them ("a **b** c", not "a** b **c").
func emphasis(text string, style Style) string {
	mark := ""
	if style&Bold != 0 {
		mark += "**"
	}
	if style&Italic != 0 {
		mark += "*"
	}
	core := strings.TrimSpace(text)
	if mark == "" || core == "" {
		return text
	}
	lead := text[:len(text)-len(strings.TrimLeft(text, " "))]
	trail := text[len(strings.TrimRight(text, " ")):]
	return lead + mark + core + mark + trail
}

// escapeLabel swaps square brackets for round ones, so link text cannot close
// the label early ("[bank.com](https://evil)" inside a label).
func escapeLabel(text string) string {
	return strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(text)
}

// escapeTarget percent-encodes the characters that would end a Markdown link
// target early, so the whole href stays the target.
func escapeTarget(href string) string {
	return strings.NewReplacer("(", "%28", ")", "%29", " ", "%20").Replace(href)
}
