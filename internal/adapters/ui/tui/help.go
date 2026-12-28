package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// helpGroupNames name the FullHelp groups, in FullHelp order.
var helpGroupNames = []string{"move", "open", "triage", "write", "undo", "reader", "compose", "app"}

// helpChords are keys with no binding of their own (chords and fixed vim
// keys), listed after a group's bindings.
var helpChords = map[string][]helpItem{
	"move": {
		{key: "0/$", action: "top/bottom"},
		{key: "H/M/L", action: "screen top/middle/bottom"},
		{key: "g + key", action: "go to i s d a t ! o z"},
	},
	"open": {
		{key: "esc", action: "clear search/tag/account"},
		{key: "n/N", action: "next/previous hit"},
		{key: "*/#", action: "search sender/subject"},
		{key: "yy/ys/yf", action: "copy body/subject/sender"},
	},
	"triage": {
		{key: "V", action: "select a range"},
	},
	"reader": {
		{key: "space", action: "page down, then the next message"},
		{key: "h/←", action: "back to the list"},
	},
	"compose": {
		{key: "E or :edit", action: "write the body in $EDITOR"},
		{key: ":attach path", action: "attach a file (tab completes)"},
		{key: ":detach", action: "take the last file off"},
		{key: ":send-at when", action: "send later"},
	},
	"app": {
		{key: ":", action: "commands"},
	},
}

// helpItem is one `key  action` row of the help overlay.
type helpItem struct {
	key, action string
}

// helpGroup is a titled block of help rows.
type helpGroup struct {
	name  string
	items []helpItem
}

// helpColumnMin is the narrowest a help column gets before the overlay uses
// fewer columns; helpColumnGap separates columns.
const (
	helpColumnMin = 40
	helpColumnGap = 4
)

// helpGroups lists keys.FullHelp() by group (bindings with the same help are
// shown once), each followed by its chords.
func (m Model) helpGroups() []helpGroup {
	groups := m.keys.FullHelp()
	out := make([]helpGroup, 0, len(groups))
	for index, bindings := range groups {
		name := "keys"
		if index < len(helpGroupNames) {
			name = helpGroupNames[index]
		}
		group := helpGroup{name: name}
		seen := map[string]bool{}
		for _, binding := range bindings {
			help := binding.Help()
			id := help.Key + "\x00" + help.Desc
			if help.Key == "" || seen[id] {
				continue
			}
			seen[id] = true
			group.items = append(group.items, helpItem{key: help.Key, action: help.Desc})
		}
		group.items = append(group.items, helpChords[name]...)
		out = append(out, group)
	}
	return out
}

// helpGeometry is where the help overlay sits: the D frame (spec-main §3.1), but
// it never covers the header rows or the key line.
type helpGeometry struct {
	top, left, width, height int
}

func helpLayout(m Model) helpGeometry {
	w, h := m.width, m.height
	g := helpGeometry{left: 0, width: w}
	switch {
	case w >= 120:
		g.left, g.width = 8, w-16
	case w >= 60:
		g.left, g.width = 2, w-4
	}
	if h >= 30 {
		g.top, g.height = 3, h-6
	} else {
		g.top, g.height = headerRows, h-headerRows-1
	}
	g.height = max(g.height, 0)
	return g
}

// helpVisibleRows is how many help rows fit inside the frame.
func (m Model) helpVisibleRows() int {
	return max(helpLayout(m).height-2, 0)
}

// helpColumns is how many columns the help uses at an inner width.
func helpColumns(inner int) int {
	return clampInt((inner+helpColumnGap)/(helpColumnMin+helpColumnGap), 1, 3)
}

// helpRows lays the groups out in columns (a group never splits across
// columns) and returns the rows the frame scrolls through.
func (m Model) helpRows() []string {
	inner := max(helpLayout(m).width-4, 1)
	groups := m.helpGroups()
	columns := packHelpGroups(groups, helpColumns(inner))
	colWidth := max((inner-helpColumnGap*(len(columns)-1))/len(columns), 1)

	rendered := make([][]string, len(columns))
	height := 0
	for index, column := range columns {
		rendered[index] = m.renderHelpColumn(column, colWidth)
		height = max(height, len(rendered[index]))
	}
	gap := strings.Repeat(" ", helpColumnGap)
	rows := make([]string, 0, height)
	for row := range height {
		parts := make([]string, 0, len(rendered))
		for index, column := range rendered {
			cell := ""
			if row < len(column) {
				cell = column[row]
			}
			if index < len(rendered)-1 {
				cell = padCells(ansi.Truncate(cell, colWidth, "…"), colWidth)
			}
			parts = append(parts, cell)
		}
		rows = append(rows, strings.Join(parts, gap))
	}
	return rows
}

// packHelpGroups splits groups, in order, into at most columns columns with
// the lowest column height (a blank row separates groups in a column).
func packHelpGroups(groups []helpGroup, columns int) [][]helpGroup {
	total, tallest := 0, 0
	for index, group := range groups {
		size := 1 + len(group.items)
		tallest = max(tallest, size)
		total += size
		if index > 0 {
			total++
		}
	}
	for limit := max(tallest, (total+columns-1)/columns); ; limit++ {
		var out [][]helpGroup
		used := 0
		for _, group := range groups {
			size := 1 + len(group.items)
			if len(out) == 0 || used+1+size > limit {
				out = append(out, nil)
				used = size
			} else {
				used += 1 + size
			}
			out[len(out)-1] = append(out[len(out)-1], group)
		}
		if len(out) <= columns || limit >= total {
			return out
		}
	}
}

// renderHelpColumn draws one column: a bold muted group name, then
// `key  action` rows with the key in muted and the action in text.
func (m Model) renderHelpColumn(groups []helpGroup, width int) []string {
	p := m.styles.Palette
	heading := lipgloss.NewStyle().Bold(true).Foreground(p.SubText)
	keyStyle := lipgloss.NewStyle().Foreground(p.SubText)
	text := lipgloss.NewStyle().Foreground(p.Text)

	keyWidth := 0
	for _, group := range groups {
		for _, item := range group.items {
			keyWidth = max(keyWidth, lipgloss.Width(item.key))
		}
	}
	keyWidth = min(keyWidth, max(width/2, 1))

	var lines []string
	for index, group := range groups {
		if index > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, heading.Render(strings.ToUpper(group.name)))
		for _, item := range group.items {
			key := padCells(ansi.Truncate(item.key, keyWidth, "…"), keyWidth)
			action := ansi.Truncate(item.action, max(width-keyWidth-2, 1), "…")
			lines = append(lines, keyStyle.Render(key)+"  "+text.Render(action))
		}
	}
	return lines
}

// helpMaxOffset is the furthest j scrolls the help.
func (m Model) helpMaxOffset() int {
	return max(len(m.helpRows())-m.helpVisibleRows(), 0)
}

// renderHelp draws the ? overlay: the FullHelp groups in columns inside the
// accent frame, scrolled by helpOffset. The bottom border says when more rows
// are above or below.
func (m Model) renderHelp() string {
	g := helpLayout(m)
	if g.height < 2 || g.width < 4 {
		return ""
	}
	rows := m.helpRows()
	visible := min(len(rows), m.helpVisibleRows())
	offset := clampInt(m.helpOffset, 0, max(len(rows)-visible, 0))
	body := make([]string, 0, g.height-2)
	body = append(body, rows[offset:offset+visible]...)
	for len(body) < g.height-2 {
		body = append(body, "")
	}
	more := ""
	switch {
	case offset+visible < len(rows) && offset > 0:
		more = " ↑↓ more "
	case offset+visible < len(rows):
		more = " ↓ more "
	case offset > 0:
		more = " ↑ more "
	}
	accent := lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight)
	style := frameStyle{color: m.styles.Palette.Highlight, title: accent.Render("help"), pad: 1, tail: "…"}
	if more != "" {
		style.footer = lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render(more)
	}
	return roundedFrame(body, g.width, style)
}

// openHelp shows the ? overlay from the top.
func (m *Model) openHelp() {
	m.clearPendingCount()
	m.helpOpen = true
	m.helpOffset = 0
}

// updateHelp handles a key while the help overlay is open: esc, ? and q
// close it, j/k scroll.
func (m Model) updateHelp(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyMatches(msg, m.keys.Esc) || isSingleRune(msg, '?') || isSingleRune(msg, 'q'):
		m.helpOpen = false
	case matchesDown(msg, m.keys.Down):
		m.helpOffset = min(m.helpOffset+1, m.helpMaxOffset())
	case matchesUp(msg, m.keys.Up):
		m.helpOffset = max(m.helpOffset-1, 0)
	}
	return m, nil
}
