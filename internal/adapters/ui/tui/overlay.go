package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// overlayCenter composites box centered on top of base, keeping the base visible
// around it. base is expected to be width×height cells.
func overlayCenter(base, box string, width, height int) string {
	if width <= 0 || height <= 0 {
		return base
	}
	boxLines := strings.Split(box, "\n")
	top := max((height-len(boxLines))/2, 0)
	left := max((width-lipgloss.Width(box))/2, 0)
	return overlayAt(padRows(base, width, height), box, top, left)
}

// overlayAt composites box with its top-left corner at row top, column left
// of base. Rows of box that fall outside base are dropped; base keeps its
// styling around the box.
func overlayAt(base, box string, top, left int) string {
	lines := strings.Split(base, "\n")
	boxLines := strings.Split(box, "\n")
	boxWidth := lipgloss.Width(box)
	left = max(left, 0)
	for i, boxLine := range boxLines {
		row := top + i
		if row < 0 || row >= len(lines) {
			continue
		}
		lines[row] = spliceLine(lines[row], boxLine, left, boxWidth)
	}
	return strings.Join(lines, "\n")
}

// padRows makes base at least height rows, padding with blank rows of width
// cells.
func padRows(base string, width, height int) string {
	lines := strings.Split(base, "\n")
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

// spliceLine replaces insW cells starting at column col of base with ins,
// preserving the ANSI styling on either side.
func spliceLine(base, ins string, col, insW int) string {
	leftPart := ansi.Truncate(base, col, "")
	if pad := col - lipgloss.Width(leftPart); pad > 0 {
		leftPart += strings.Repeat(" ", pad)
	}
	rightPart := ansi.TruncateLeft(base, col+insW, "")
	return leftPart + "\x1b[0m" + ins + "\x1b[0m" + rightPart
}

// dimScreen redraws a frame as a backdrop: its text with every colour and
// link stripped, in the faint colour. With keepLastRow the last row (a status
// or the ":" prompt) stays as it was.
func (m Model) dimScreen(base string, keepLastRow bool) string {
	faint := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint)
	lines := strings.Split(base, "\n")
	for i, line := range lines {
		if keepLastRow && i == len(lines)-1 {
			continue
		}
		plain := ansi.Strip(line)
		if strings.TrimSpace(plain) == "" {
			lines[i] = plain
			continue
		}
		lines[i] = faint.Render(plain)
	}
	return strings.Join(lines, "\n")
}

// panelWidth is the width of a window over B, D or R (links, files, a
// prompt, the agent panel): the screen less 8 cells, between 44 and maxW,
// but never wider than the screen less a cell on each side, so its frame
// always closes on screen.
func panelWidth(screen, maxW int) int {
	return max(min(clampInt(screen-8, 44, maxW), screen-2), 4)
}

// frameStyle is how roundedFrame draws a box: the border colour, a title
// in the top border (`╭─ title ───╮`, already styled), a footer in the
// bottom border (`╰─ ↓ more ───╯`, already styled), the cells between the
// border and the content (0 or 1), and what marks a content line that had
// to be cut ("…", or "" to cut silently).
type frameStyle struct {
	color  lipgloss.TerminalColor
	title  string
	footer string
	pad    int
	tail   string
}

// roundedFrame is every rounded box of the TUI (the D frame, help, the
// windows over D and R, the picker, the focus box, the AI block): lines
// inside `╭╮╰╯─│` in s.color, each line padded or cut to the inner width, so
// the box is exactly width cells wide.
func roundedFrame(lines []string, width int, s frameStyle) string {
	width = max(width, 2+2*s.pad)
	inner := width - 2 - 2*s.pad
	border := lipgloss.NewStyle().Foreground(s.color)

	top := border.Render(glyphCornerTL + strings.Repeat(glyphRuleThin, width-2) + glyphCornerTR)
	if s.title != "" && width >= 7 {
		title := ansi.Truncate(s.title, width-6, "…")
		fill := max(width-5-lipgloss.Width(title), 1)
		top = border.Render(glyphCornerTL+glyphRuleThin+" ") + title + border.Render(" "+strings.Repeat(glyphRuleThin, fill)+glyphCornerTR)
	}
	bottom := border.Render(glyphCornerBL + strings.Repeat(glyphRuleThin, width-2) + glyphCornerBR)
	if s.footer != "" && width >= lipgloss.Width(s.footer)+4 {
		fill := width - 3 - lipgloss.Width(s.footer)
		bottom = border.Render(glyphCornerBL+glyphRuleThin) + s.footer + border.Render(strings.Repeat(glyphRuleThin, fill)+glyphCornerBR)
	}

	side := border.Render(glyphFrameV)
	gap := strings.Repeat(" ", s.pad)
	rows := make([]string, 0, len(lines)+2)
	rows = append(rows, top)
	for _, line := range lines {
		cell := ansi.Truncate(line, inner, s.tail)
		if fill := inner - lipgloss.Width(cell); fill > 0 {
			cell += strings.Repeat(" ", fill)
		}
		rows = append(rows, side+gap+cell+gap+side)
	}
	rows = append(rows, bottom)
	return strings.Join(rows, "\n")
}

// accentFrame draws lines inside a rounded border in the accent colour, with
// no fill: "│ " + line + " │", each line padded or cut to width−4 cells, so
// the frame is exactly width cells wide. A title sits in the top border as
// "╭─ title ───╮".
func (m Model) accentFrame(lines []string, width int, title string) string {
	style := frameStyle{color: m.styles.Palette.Highlight, pad: 1, tail: "…"}
	if title = strings.TrimSpace(title); title != "" {
		style.title = lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight).Render(title)
	}
	return roundedFrame(lines, width, style)
}
