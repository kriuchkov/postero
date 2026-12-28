package tui

import (
	"sort"
	"strconv"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/core/models"
)

// pickerTop is the screen row the @ picker's top border sits on.
const pickerTop = 2

// pickerReservedKeys never become tag hotkeys: they move (j/k), close (q) or
// pick an account (1–9) inside the picker.
const pickerReservedKeys = "jkq0123456789"

type pickerRowKind int

const (
	pickerRowAll pickerRowKind = iota
	pickerRowAccount
	pickerRowTag
)

// pickerRow is one selectable row of the @ picker.
type pickerRow struct {
	kind   pickerRowKind
	value  string // account name or tag
	label  string
	hotkey rune
	count  int
}

// tagRow is a user tag with its hotkey (0 when no key is left for it) and how
// many loaded messages carry it.
type tagRow struct {
	value  string
	count  int
	hotkey rune
}

// pickerRows are the picker's selectable rows: All accounts, the accounts in
// config order, then the tags.
func pickerRows(m Model) []pickerRow {
	rows := []pickerRow{{kind: pickerRowAll, label: "All accounts"}}
	for _, name := range m.accountNames {
		rows = append(rows, pickerRow{kind: pickerRowAccount, value: name, label: name})
	}
	for _, tag := range pickerTags(m) {
		rows = append(rows, pickerRow{kind: pickerRowTag, value: tag.value, label: "#" + tag.value, hotkey: tag.hotkey, count: tag.count})
	}
	return rows
}

// openPicker shows the @ picker with the cursor on the active scope.
func (m *Model) openPicker() {
	m.clearPendingCount()
	m.pickerOpen = true
	m.pickerCursor = 0
	rows := pickerRows(*m)
	account := strings.TrimSpace(m.activeAccountID)
	tag := strings.TrimSpace(m.activeTagID)
	for index, row := range rows {
		if (row.kind == pickerRowAccount && account != "" && strings.EqualFold(row.value, account)) ||
			(row.kind == pickerRowTag && account == "" && tag != "" && strings.EqualFold(row.value, tag)) {
			m.pickerCursor = index
			break
		}
	}
}

// updatePicker handles a key while the @ picker is open (D12).
func (m Model) updatePicker(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	rows := pickerRows(m)
	switch {
	case keyMatches(msg, m.keys.Esc) || isSingleRune(msg, '@') || isSingleRune(msg, 'q'):
		m.pickerOpen = false
		return m, nil
	case matchesDown(msg, m.keys.Down):
		m.pickerCursor = min(m.pickerCursor+1, len(rows)-1)
		return m, nil
	case matchesUp(msg, m.keys.Up):
		m.pickerCursor = max(m.pickerCursor-1, 0)
		return m, nil
	case keyMatches(msg, m.keys.Enter):
		if m.pickerCursor >= 0 && m.pickerCursor < len(rows) {
			return m, m.applyPickerRow(rows[m.pickerCursor])
		}
		return m, nil
	}
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return m, nil
	}
	key := msg.Runes[0]
	if key >= '1' && key <= '9' {
		if index := int(key - '1'); index < len(m.accountNames) {
			return m, m.applyPickerRow(pickerRow{kind: pickerRowAccount, value: m.accountNames[index]})
		}
		return m, nil
	}
	// Look the hotkey up in the rows already built.
	if tag, ok := pickerTagByHotkey(rows, key); ok {
		return m, m.applyPickerRow(pickerRow{kind: pickerRowTag, value: tag})
	}
	return m, nil
}

// applyPickerRow sets the scope a row stands for, closes the picker and
// reloads the list. The tab stays: the scope does not depend on it.
func (m *Model) applyPickerRow(row pickerRow) tea.Cmd {
	m.pickerOpen = false
	switch row.kind {
	case pickerRowAll:
		if strings.TrimSpace(m.activeAccountID) == "" {
			return nil
		}
		m.activeAccountID = ""
		m.setStatus("Account scope cleared")
	case pickerRowAccount:
		if strings.EqualFold(strings.TrimSpace(m.activeAccountID), row.value) {
			return nil
		}
		m.activeAccountID = row.value
		m.clearStatus()
	case pickerRowTag:
		if strings.EqualFold(strings.TrimSpace(m.activeTagID), row.value) {
			// Choosing the active tag again clears it.
			m.activeTagID = ""
			m.setStatus("Tag filter cleared")
		} else {
			m.activeTagID = row.value
			m.setStatus("Tag selected: " + strings.ReplaceAll(row.value, "_", " "))
		}
	}
	m.exitVisualMode()
	m.beginNewView()
	return m.fetchMessages()
}

// pickerWidth is the picker's outer width for rows: clamp(longest label + 12,
// 28, W−4), where the upper bound wins on a narrow screen so the box never
// leaves it.
func (m Model) pickerWidth(rows []pickerRow) int {
	longest := 0
	for _, row := range rows {
		longest = max(longest, lipgloss.Width(row.label))
	}
	upper := max(m.width-4, 2)
	return min(max(longest+12, 28), upper)
}

// renderPicker draws the @ picker: an accent rounded frame with the ACCOUNTS
// and TAGS sections and its own key row (spec-main §2.14). It returns the box
// and its width, or "" when the screen has no row for it.
func (m Model) renderPicker() (string, int) {
	p := m.styles.Palette
	rows := pickerRows(m)
	width := m.pickerWidth(rows)
	inner := width - 2
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	heading := lipgloss.NewStyle().Bold(true).Foreground(p.SubText)
	text := lipgloss.NewStyle().Foreground(p.Text)

	activeAccount := strings.TrimSpace(m.activeAccountID)
	activeTag := strings.TrimSpace(m.activeTagID)

	type line struct {
		content string
		cursor  bool
	}
	var lines []line
	plain := func(content string) { lines = append(lines, line{content: content}) }
	plain(heading.Render(" ACCOUNTS"))
	tagsStarted := false
	for index, row := range rows {
		selected := index == m.pickerCursor
		var bg lipgloss.Style
		if selected {
			bg = lipgloss.NewStyle().Background(p.Surface)
		} else {
			bg = lipgloss.NewStyle()
		}
		bar := bg.Render(" ")
		if selected {
			bar = bg.Foreground(p.Highlight).Render(glyphBar)
		}
		var cells string
		switch row.kind {
		case pickerRowAll:
			style := bg.Foreground(p.Text).Bold(activeAccount == "")
			cells = bar + bg.Render(" ") + style.Render(row.label)
		case pickerRowAccount:
			style := bg.Foreground(accountColor(m, row.value)).Bold(strings.EqualFold(row.value, activeAccount))
			cells = bar + bg.Render(" ") + style.Render(row.label)
		case pickerRowTag:
			if !tagsStarted {
				tagsStarted = true
				plain("")
				plain(heading.Render(" TAGS"))
			}
			hotkey := bg.Render(" ")
			if row.hotkey != 0 {
				hotkey = bg.Foreground(p.Highlight).Render(string(unicode.ToLower(row.hotkey)))
			}
			label := bg.Foreground(p.Tag).Bold(strings.EqualFold(row.value, activeTag)).Render(ansi.Truncate(row.label, max(inner-10, 1), "…"))
			count := bg.Foreground(p.SubText).Render(strconv.Itoa(row.count))
			left := bar + bg.Render(" ") + hotkey + bg.Render("  ") + label
			gap := max(inner-lipgloss.Width(left)-lipgloss.Width(count)-1, 1)
			cells = left + bg.Render(strings.Repeat(" ", gap)) + count + bg.Render(" ")
		}
		cells = ansi.Truncate(cells, inner, "")
		if pad := inner - lipgloss.Width(cells); pad > 0 {
			cells += bg.Render(strings.Repeat(" ", pad))
		}
		lines = append(lines, line{content: cells, cursor: selected})
	}
	plain("")
	footer := " " + muted.Render("enter") + text.Render(" select") + "   " + muted.Render("esc") + text.Render(" close")

	// Keep the box between the header and the key line (rows 2…H−2): window
	// the rows around the cursor, and drop the in-box key row (the key line
	// lists the same keys) when even one row would not fit beside it.
	room := m.height - 1 - pickerTop
	if room < 2 {
		return "", width
	}
	bodyRoom := room - 3
	tail := []line{{content: footer}}
	if bodyRoom < 1 {
		bodyRoom = room - 2
		tail = nil
	}
	body := lines
	if len(body) > bodyRoom {
		cursor := 0
		for index, l := range body {
			if l.cursor {
				cursor = index
			}
		}
		start := clampInt(cursor-bodyRoom/2, 0, max(len(body)-bodyRoom, 0))
		body = body[start:min(start+bodyRoom, len(body))]
	}

	contents := make([]string, 0, len(body)+len(tail))
	for _, l := range append(body, tail...) {
		contents = append(contents, l.content)
	}
	return roundedFrame(contents, inner+2, frameStyle{color: m.styles.Palette.Highlight}), width
}

// pickerTags lists the user tags of the loaded mail (system labels left
// out), sorted by name, each with a hotkey. Tags have no list of their own:
// they come from the messages of the last non-tag view, so choosing a tag
// does not shrink the list.
func pickerTags(m Model) []tagRow {
	tagCounts := make(map[string]int)
	source := m.sidebarTagSource
	if len(source) == 0 {
		source = m.allMessages
	}
	for _, msg := range source {
		if msg == nil {
			continue
		}
		for _, label := range msg.Labels {
			if models.IsSystemMailboxLabel(label) {
				continue
			}
			tagCounts[label]++
		}
	}
	if len(tagCounts) == 0 {
		return nil
	}
	ordered := make([]string, 0, len(tagCounts))
	for label := range tagCounts {
		ordered = append(ordered, label)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return strings.ToLower(ordered[i]) < strings.ToLower(ordered[j])
	})
	assignedHotkeys := make(map[rune]struct{}, len(ordered)+len(pickerReservedKeys))
	for _, reserved := range pickerReservedKeys {
		assignedHotkeys[reserved] = struct{}{}
	}

	rows := make([]tagRow, 0, len(ordered))
	for _, label := range ordered {
		rows = append(rows, tagRow{
			value:  label,
			count:  tagCounts[label],
			hotkey: tagHotkey(label, assignedHotkeys),
		})
	}
	return rows
}

// pickerTagByHotkey is the tag among the picker rows whose hotkey is key (any
// case). A tag with no hotkey (0) is never found.
func pickerTagByHotkey(rows []pickerRow, key rune) (string, bool) {
	needle := unicode.ToLower(key)
	for _, row := range rows {
		if row.kind == pickerRowTag && row.hotkey != 0 && unicode.ToLower(row.hotkey) == needle {
			return row.value, true
		}
	}
	return "", false
}

// tagHotkey picks the first letter or digit of label that is not
// taken yet (assigned holds the taken ones, lower case, and the reserved
// keys), otherwise the first free letter a–z, otherwise 0: no hotkey, so two
// tags never share one.
func tagHotkey(label string, assigned map[rune]struct{}) rune {
	for _, candidate := range tagHotkeyCandidates(label) {
		key := unicode.ToLower(candidate)
		if _, exists := assigned[key]; exists {
			continue
		}
		assigned[key] = struct{}{}
		return unicode.ToUpper(candidate)
	}
	for candidate := 'a'; candidate <= 'z'; candidate++ {
		if _, exists := assigned[candidate]; exists {
			continue
		}
		assigned[candidate] = struct{}{}
		return unicode.ToUpper(candidate)
	}
	return 0
}

func tagHotkeyCandidates(label string) []rune {
	seen := map[rune]struct{}{}
	candidates := make([]rune, 0, len(label))
	for _, r := range label {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			continue
		}
		lower := unicode.ToLower(r)
		if _, exists := seen[lower]; exists {
			continue
		}
		seen[lower] = struct{}{}
		candidates = append(candidates, unicode.ToUpper(r))
	}
	return candidates
}
