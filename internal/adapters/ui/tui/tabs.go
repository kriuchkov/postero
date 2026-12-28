package tui

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// folderTabs is the board's tab order. The folder store (sidebarItems) keeps
// production order; only the folders present there are drawn.
var folderTabs = []string{"Inbox", "Snoozed", "Drafts", "Sent", "Outbox", "Archive", "Spam", "Trash"}

// brandText is the app name at the start of row 0, and brandBlock the cells
// it takes with its gap (the ruler draws ─ under them).
const (
	brandText  = " postero"
	brandBlock = 11
	// overflowTabs is how many tabs the 100–119 tier draws before ⋯ ▾.
	overflowTabs = 4
)

// currentFolder is the folder the list shows ("Inbox", "Sent", …), without
// any account or tag suffix. sidebarItems/sidebarCursor are the folder store;
// a row that is not a folder means the Inbox.
func (m Model) currentFolder() string {
	if m.sidebarCursor >= 0 && m.sidebarCursor < len(m.sidebarItems) {
		item := strings.TrimSpace(m.sidebarItems[m.sidebarCursor])
		for _, folder := range folderMailboxes {
			if strings.EqualFold(item, folder) {
				return folder
			}
		}
	}
	return "Inbox"
}

// visibleTabs are the folders drawn as tabs: board order, present in the
// folder store.
func visibleTabs(m Model) []string {
	tabs := make([]string, 0, len(folderTabs))
	for _, folder := range folderTabs {
		if folderStoreIndex(m, folder) >= 0 {
			tabs = append(tabs, folder)
		}
	}
	return tabs
}

// folderStoreIndex is the row of folder in the folder store, or -1.
func folderStoreIndex(m Model, folder string) int {
	for index, item := range m.sidebarItems {
		if strings.EqualFold(strings.TrimSpace(item), folder) {
			return index
		}
	}
	return -1
}

// switchTab moves delta tabs in board order (←/→, h/l, with a count). It
// clamps at the ends and shows no status: the tab change is visible.
func (m *Model) switchTab(delta int) tea.Cmd {
	tabs := visibleTabs(*m)
	if len(tabs) == 0 || delta == 0 {
		return nil
	}
	current := max(indexFold(tabs, m.currentFolder()), 0)
	next := clampInt(current+delta, 0, len(tabs)-1)
	if next == current {
		return nil
	}
	return m.selectFolder(tabs[next])
}

// selectFolder shows folder in the list: switchMailbox without its status
// text. The account scope and the tag carry over to the new tab. A status
// left from the previous view is cleared so the slot shows the new tab
// loading; errors and a send in flight stay.
func (m *Model) selectFolder(folder string) tea.Cmd {
	index := folderStoreIndex(*m, folder)
	if index < 0 {
		return nil
	}
	m.exitVisualMode()
	m.closePreview()
	m.sidebarCursor = index
	m.leaveReader()
	if m.statusKind == statusKindInfo || m.statusKind == statusKindOK {
		m.clearStatus()
	}
	m.beginNewView()
	return m.fetchMessages()
}

func indexFold(values []string, needle string) int {
	for index, value := range values {
		if strings.EqualFold(value, needle) {
			return index
		}
	}
	return -1
}

// tabForm is how the tab row is drawn: every tab, four tabs and an overflow
// tab, the active tab alone with ▾, or (below 60) the active tab without the
// app name and the chip.
type tabForm int

const (
	tabFormAll tabForm = iota
	tabFormOverflow
	tabFormSingle
	tabFormTiny
)

func tabFormFor(wt tier) tabForm {
	switch wt {
	case tierWide:
		return tabFormAll
	case tierMedium:
		return tabFormOverflow
	case tierNarrow:
		return tabFormSingle
	case tierTiny:
	}
	return tabFormTiny
}

// tabCell is one tab of row 0 and the run of row 1 under it.
type tabCell struct {
	text   string // rendered row-0 cells
	width  int
	active bool
}

// tabStrip is the header: row 0 with the app name, the folder tabs and the
// scope chip, and row 1, the ruler with the tab underlines and the summary
// (spec-main §2.3, §2.4, §4.1).
func tabStrip(m Model, w int) (string, string) {
	if w <= 0 {
		return "", ""
	}
	wt := widthTier(w)
	form := tabFormFor(wt)
	chip := scopeChip(m, wt)
	tabs := tabCells(m, form)
	if form != tabFormTiny {
		// A long chip (`work · #invoices ▾`) takes the next narrower tab form.
		for form < tabFormSingle && brandBlock+tabCellsWidth(tabs)+2+lipgloss.Width(chip) > w {
			form++
			tabs = tabCells(m, form)
		}
		if room := w - brandBlock - tabCellsWidth(tabs) - 2; lipgloss.Width(chip) > room {
			chip = ansi.Truncate(chip, max(room, 0), "…")
		}
	}

	p := m.styles.Palette
	faint := lipgloss.NewStyle().Foreground(p.Faint)
	accent := lipgloss.NewStyle().Foreground(p.Highlight)

	var row0, row1 strings.Builder
	used := 0
	if form != tabFormTiny {
		row0.WriteString(lipgloss.NewStyle().Bold(true).Foreground(p.Text).Render(brandText))
		row0.WriteString(strings.Repeat(" ", brandBlock-len(brandText)))
		row1.WriteString(faint.Render(strings.Repeat(glyphRuleThin, brandBlock)))
		used = brandBlock
	}
	for index, tab := range tabs {
		if index > 0 {
			row0.WriteString("  ")
			row1.WriteString(faint.Render(strings.Repeat(glyphRuleThin, 2)))
			used += 2
		}
		row0.WriteString(tab.text)
		underline := faint
		if tab.active {
			underline = accent
		}
		row1.WriteString(underline.Render(strings.Repeat(glyphRuleThick, tab.width)))
		used += tab.width
	}

	top := row0.String()
	if gap := w - lipgloss.Width(top) - lipgloss.Width(chip); gap > 0 {
		top += strings.Repeat(" ", gap)
	}
	top = ansi.Truncate(top+chip, w, "")

	summary := rulerSummary(m, w-used-1, wt)
	fill := max(w-used-lipgloss.Width(summary), 0)
	ruler := row1.String() + faint.Render(strings.Repeat(glyphRuleThin, fill)) + summary
	return top, ansi.Truncate(ruler, w, "")
}

func tabCellsWidth(tabs []tabCell) int {
	width := 0
	for index, tab := range tabs {
		if index > 0 {
			width += 2
		}
		width += tab.width
	}
	return width
}

// tabCells builds the tabs of one form: ` Name ` each, the active one bold
// text and the others muted.
func tabCells(m Model, form tabForm) []tabCell {
	p := m.styles.Palette
	activeStyle := lipgloss.NewStyle().Bold(true).Foreground(p.Text)
	mutedStyle := lipgloss.NewStyle().Foreground(p.SubText)
	current := m.currentFolder()
	label := func(name string, active bool) tabCell {
		text := " " + name + " "
		style := mutedStyle
		if active {
			style = activeStyle
		}
		return tabCell{text: style.Render(text), width: lipgloss.Width(text), active: active}
	}

	switch form {
	case tabFormAll, tabFormOverflow:
		visible := visibleTabs(m)
		shown := visible
		if form == tabFormOverflow && len(visible) > overflowTabs+1 {
			shown = visible[:overflowTabs]
		}
		cells := make([]tabCell, 0, len(shown)+1)
		for _, name := range shown {
			cells = append(cells, label(name, strings.EqualFold(name, current)))
		}
		if len(shown) < len(visible) {
			// The overflow tab names the active tab when it is one of the
			// hidden ones.
			if indexFold(shown, current) < 0 {
				text := " " + current + " "
				cells = append(cells, tabCell{
					text:   activeStyle.Render(text) + mutedStyle.Render(glyphDropDown+" "),
					width:  lipgloss.Width(text) + 2,
					active: true,
				})
			} else {
				text := " " + glyphMore + " " + glyphDropDown + " "
				cells = append(cells, tabCell{text: mutedStyle.Render(text), width: lipgloss.Width(text)})
			}
		}
		return cells
	case tabFormSingle, tabFormTiny:
		text := " " + current + " "
		cell := tabCell{
			text:   activeStyle.Render(text) + mutedStyle.Render(glyphDropDown+" "),
			width:  lipgloss.Width(text) + 2,
			active: true,
		}
		if form == tabFormTiny {
			// Below 60 there is no chip: a scope other than all rides in
			// row 0 instead, ` Inbox ▾ · work`, so it is never invisible.
			account, tag := activeAccountScopeLabel(m), strings.TrimSpace(m.activeTagID)
			switch {
			case account != "":
				cell.text += mutedStyle.Render(glyphDot+" ") + accountChipLabel(m, account) + " "
			case tag != "":
				cell.text += mutedStyle.Render(glyphDot+" ") + tagChipLabel(m, tag) + " "
			}
		}
		if form == tabFormTiny && m.agent != nil && m.agentPanel.pending > 0 {
			// Below 60 the ◆ count rides in row 0: ` Inbox ▾ · ◆ 2`.
			cell.text += mutedStyle.Render(glyphDot+" ") +
				lipgloss.NewStyle().Bold(true).Foreground(p.Highlight).Render(glyphWaiting+" "+strconv.Itoa(m.agentPanel.pending))
		}
		return []tabCell{cell}
	}
	return nil
}

// scopeChip is the right end of row 0: the account scope and the tag filter
// the @ picker sets, followed by ` ▾ `. Below 60 columns there is none.
func scopeChip(m Model, wt tier) string {
	if wt == tierTiny {
		return ""
	}
	p := m.styles.Palette
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	account := activeAccountScopeLabel(m)
	tag := strings.TrimSpace(m.activeTagID)
	var label string
	switch {
	case account != "" && tag != "":
		label = accountChipLabel(m, account) + muted.Render(" "+glyphDot+" ") + tagChipLabel(m, tag)
	case account != "":
		label = accountChipLabel(m, account)
	case tag != "":
		label = tagChipLabel(m, tag)
	default:
		text := "All accounts"
		if wt == tierNarrow {
			text = "All"
		}
		label = lipgloss.NewStyle().Bold(true).Foreground(p.Text).Render(text)
	}
	return label + muted.Render(" "+glyphDropDown+" ")
}

func accountChipLabel(m Model, account string) string {
	return lipgloss.NewStyle().Bold(true).Foreground(accountColor(m, account)).Render(account)
}

func tagChipLabel(m Model, tag string) string {
	return lipgloss.NewStyle().Bold(true).Foreground(m.styles.Palette.Tag).Render("#" + tag)
}

// agentHintForms are the ◆ summary's agent part, from widest to narrowest.
func agentHintForms(pending int) []string {
	noun := "proposals"
	if pending == 1 {
		noun = "proposal"
	}
	count := strconv.Itoa(pending)
	return []string{
		glyphWaiting + " " + count + " agent " + noun,
		glyphWaiting + " " + count + " " + noun,
		glyphWaiting + " " + count,
	}
}

// rulerCounts are the active tab's totals: store counts when they are valid,
// otherwise the loaded list. known is false while a fresh view is loading and
// no count belongs to it yet.
type rulerCountsInfo struct {
	total, unread, scopeTotal int
	known                     bool
}

func rulerCounts(m Model) rulerCountsInfo {
	if m.mailboxCounts.valid {
		return rulerCountsInfo{total: m.mailboxCounts.total, unread: m.mailboxCounts.unread, scopeTotal: m.mailboxCounts.scopeTotal, known: true}
	}
	info := rulerCountsInfo{total: len(m.messages), scopeTotal: len(m.allMessages), known: !m.messagesLoading}
	for _, msg := range m.messages {
		if msg != nil && !msg.IsRead {
			info.unread++
		}
	}
	return info
}

func messagesNoun(count int) string {
	if count == 1 {
		return "message"
	}
	return "messages"
}

// rulerSummary is the right end of the ruler, in the widest of its forms
// that fits room cells (spec-main §2.4): the ◆ agent proposals, the search
// query, the counts, and a closing `──`. Below 120 columns the board starts
// at the compact form (` ◆ 2 ─ 3 unread ──`); below 60 the ◆ sits in row 0.
func rulerSummary(m Model, room int, wt tier) string {
	if room <= 0 {
		return ""
	}
	p := m.styles.Palette
	faint := lipgloss.NewStyle().Foreground(p.Faint)
	agentStyle := lipgloss.NewStyle().Bold(true).Foreground(p.Highlight)
	textStyle := lipgloss.NewStyle().Foreground(p.Text)
	muted := lipgloss.NewStyle().Foreground(p.SubText)

	counts := rulerCounts(m)
	query := strings.TrimSpace(m.searchQuery)
	agentForms := []string(nil)
	if m.agent != nil && m.agentPanel.pending > 0 && wt != tierTiny {
		agentForms = agentHintForms(m.agentPanel.pending)
	}

	// countForm gives the count part of form 1, 2 or 3.
	countForm := func(form int) string {
		if !counts.known {
			return ""
		}
		total := strconv.Itoa(counts.total)
		if query != "" {
			total += " of " + strconv.Itoa(counts.scopeTotal)
		}
		unread := ""
		if counts.unread > 0 {
			unread = strconv.Itoa(counts.unread) + " unread"
		}
		noun := messagesNoun(counts.total)
		if query != "" {
			// `1 of 10 messages`: the noun goes with the scope total.
			noun = messagesNoun(counts.scopeTotal)
		}
		switch {
		case form == 1 || unread == "":
			text := total + " " + noun
			if form == 1 && unread != "" {
				text += " " + glyphDot + " " + unread
			}
			return text
		case form == 2:
			return total + " " + glyphDot + " " + unread
		}
		return unread
	}

	thread := readerThreadSummary(m)
	if thread != "" {
		// R shows its conversation instead of the tab's counts (D33), in
		// full at every width while it fits.
		countForm = func(int) string { return thread }
	}

	build := func(agent, search, count string) string {
		var parts []string
		if agent != "" {
			parts = append(parts, agentStyle.Render(" "+agent+" "))
		}
		if search != "" {
			parts = append(parts, textStyle.Render(" / "+search+" "))
		}
		if count != "" {
			parts = append(parts, muted.Render(" "+count+" "))
		}
		return strings.Join(parts, faint.Render(glyphRuleThin)) + faint.Render(strings.Repeat(glyphRuleThin, 2))
	}
	agentForm := func(form int) string {
		if len(agentForms) == 0 {
			return ""
		}
		return agentForms[min(form, len(agentForms))-1]
	}

	var candidates []string
	first := 1
	if wt != tierWide {
		first = 3
	}
	// R's shorter thread forms: `thread · N messages`, then `thread · N`.
	var threadShort []string
	if thread != "" {
		n := strconv.Itoa(m.extrasThreadTotal)
		threadShort = []string{
			"thread " + glyphDot + " " + n + " " + messagesNoun(m.extrasThreadTotal),
			"thread " + glyphDot + " " + n,
		}
	}
	if wt == tierTiny {
		if query != "" {
			// Below 60 the query still shows, whole while it fits, then cut
			// short before it goes, so an active search is never invisible.
			candidates = append(candidates, build("", query, countForm(3)), build("", query, ""),
				build("", truncateText(query, 6), countForm(3)), build("", truncateText(query, 6), ""))
		}
		candidates = append(candidates, build("", "", countForm(3)))
		for _, short := range threadShort {
			candidates = append(candidates, build("", "", short))
		}
	} else {
		for _, withQuery := range []bool{true, false} {
			if withQuery && query == "" {
				continue
			}
			search := ""
			if withQuery {
				search = query
			}
			for form := first; form <= 3; form++ {
				candidates = append(candidates, build(agentForm(form), search, countForm(form)))
			}
		}
		for _, short := range threadShort {
			candidates = append(candidates, build(agentForm(3), "", short))
		}
		candidates = append(candidates, build(agentForm(3), "", ""))
	}
	candidates = append(candidates, faint.Render(strings.Repeat(glyphRuleThin, 2)))
	for _, candidate := range candidates {
		if lipgloss.Width(candidate) <= room {
			return candidate
		}
	}
	return ""
}

// readerThreadSummary is R's ruler summary for a conversation:
// `thread · 3 messages · 2 people`, where people counts the distinct senders
// (the user's own addresses as one). It is "" outside R and for a single
// message, which keep the tab's counts.
func readerThreadSummary(m Model) string {
	msg, ok := m.selectedMessagePtr()
	if m.state != stateContent || !ok || msg.ID != m.extrasFor || m.extrasThreadTotal < 2 {
		return ""
	}
	people := readerPeople(m.extrasThread, m.ownAddresses())
	noun := "people"
	if people == 1 {
		noun = "person"
	}
	return "thread " + glyphDot + " " + strconv.Itoa(m.extrasThreadTotal) + " " + messagesNoun(m.extrasThreadTotal) +
		" " + glyphDot + " " + strconv.Itoa(people) + " " + noun
}
