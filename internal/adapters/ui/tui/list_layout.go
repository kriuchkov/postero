package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type listCursorMode int

const (
	listCursorNone listCursorMode = iota
	listCursorActive
	listCursorVisual
)

// renderList draws B's list at width×height: the column header (when the
// layout has one), then the window of display rows that keeps the cursor
// visible, then — while a further page loads — the loading row in the last
// list row. With no messages it shows the loading row or the empty state at
// the first list row.
func renderList(m Model, width, height int) string {
	if height < 1 || width < 1 {
		return ""
	}
	cols := listRowColumns(m, width)
	lines := make([]string, 0, height)
	if height > 1 && cols.tier == tierWide && browseLayout(m).colHeader {
		lines = append(lines, renderColumnHeader(m, cols))
	}
	n := height - len(lines)

	if len(m.messages) == 0 {
		lines = append(lines, renderEmptyList(m, width, n)...)
		return fitBlock(strings.Join(lines, "\n"), width, height)
	}

	rows := buildListRows(m)
	shown := listMessageRows(m, n)
	start := listWindowStart(m.listOffset, listCursorRow(rows, m.listCursor), len(rows), shown)
	for index := start; index < len(rows) && index < start+shown; index++ {
		row := rows[index]
		switch row.kind {
		case listRowSection:
			lines = append(lines, renderSectionRow(m, row.label, width))
		case listRowBlank:
			lines = append(lines, strings.Repeat(" ", width))
		case listRowMessage:
			lines = append(lines, renderMessageRow(m, m.messages[row.msgIndex], cols, currentListCursorMode(m, row.msgIndex)))
		}
	}
	if shown < n {
		for len(lines) < height-1 {
			lines = append(lines, strings.Repeat(" ", width))
		}
		lines = append(lines, renderListLoadingRow(m, width))
	}
	return fitBlock(strings.Join(lines, "\n"), width, height)
}

// renderEmptyList is the list body without messages: the loading row, or
// the empty state, at col 3 of the first list row.
func renderEmptyList(m Model, width, rows int) []string {
	if m.messagesLoading {
		return []string{renderListLoadingRow(m, width)}
	}
	title, subtitle := emptyMailbox(m)
	if strings.TrimSpace(m.searchQuery) != "" {
		title = "No matches"
		subtitle = "Refine the filter or press Esc to clear search."
	}
	const indent = "   "
	room := max(width-len(indent)-1, 1)
	titleStyle := lipgloss.NewStyle().Foreground(m.styles.Palette.Text).Bold(true)
	mutedStyle := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText)
	lines := []string{indent + titleStyle.Render(truncateText(title, room))}
	wrapped := strings.Split(ansi.Wrap(subtitle, room, ""), "\n")
	for index, line := range wrapped {
		if len(lines) >= rows {
			break
		}
		if len(lines) == rows-1 && index < len(wrapped)-1 {
			// The last row that fits: cut what is left with `…`.
			line = ansi.Truncate(strings.Join(wrapped[index:], " "), room, "…")
		}
		lines = append(lines, indent+mutedStyle.Render(line))
	}
	return lines
}

// emptyMailbox says what an empty folder means: a sync can fill the folders
// the server keeps, while Drafts, Outbox and Snoozed fill from here.
func emptyMailbox(m Model) (string, string) {
	if strings.TrimSpace(m.activeTagID) == "" {
		switch m.currentFolder() {
		case "Drafts":
			return "No drafts", "c writes a message; it stays here until you send it."
		case "Outbox":
			return "Nothing waiting to be sent", ":send-at in compose schedules a message."
		case "Snoozed":
			return "Nothing snoozed", "z hides a message until a time you pick."
		}
	}
	if len(m.accountNames) == 0 {
		return "No messages", "No account yet — run :setup to add one."
	}
	return "No messages", "Press ctrl+r to sync, or try another mailbox."
}

// renderListLoadingRow is the spinner (accent) and `Loading mailbox...`,
// `Loading more messages...` or their search forms (muted), at col 3.
func renderListLoadingRow(m Model, width int) string {
	frame := loadingFrames[m.loadingFrame%len(loadingFrames)]
	searching := strings.TrimSpace(m.searchQuery) != ""
	label := " Loading mailbox..."
	switch {
	case m.fetchOffset > 0 && searching:
		label = " Searching more messages..."
	case m.fetchOffset > 0:
		label = " Loading more messages..."
	case searching:
		label = " Searching mailbox..."
	}
	room := max(width-rowLead, 0)
	text := ansi.Truncate(frame+label, room, "…")
	// The spinner frame is accented only when it survived the cut whole;
	// a cut text is muted throughout, so no style splits a rune.
	frameText, rest := "", text
	if strings.HasPrefix(text, frame) {
		frameText, rest = frame, text[len(frame):]
	}
	line := strings.Repeat(" ", min(rowLead, width)) +
		lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight).Render(frameText) +
		lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render(rest)
	return padCells(line, width)
}

// currentListCursorMode is how row index is drawn: the cursor row is active,
// the rest of a visual range is visual, every other row plain.
func currentListCursorMode(m Model, index int) listCursorMode {
	if m.visualActive && m.state == stateList {
		if lo, hi := visualRange(m); index >= lo && index <= hi {
			if index == m.listCursor {
				return listCursorActive
			}
			return listCursorVisual
		}
	}
	if index == m.listCursor {
		return listCursorActive
	}
	return listCursorNone
}
