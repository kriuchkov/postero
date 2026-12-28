package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

// frameModel is the B fixture of the frame tests: every folder in the store,
// two accounts and an agent with two pending proposals.
func frameModel() Model {
	m := agentModel(&messageServiceStub{inbox: sampleMessages()}, &agentServiceStub{})
	m.sidebarItems = append([]string{}, folderMailboxes...)
	m.sidebarCursor = 0
	m.agentPanel.pending = 2
	return m
}

func headerRowsAt(m Model, width int) (string, string) {
	m.width = width
	row0, row1 := tabStrip(m, width)
	return ansi.Strip(row0), ansi.Strip(row1)
}

func TestTabStripTiers(t *testing.T) {
	m := frameModel()

	row0, _ := headerRowsAt(m, 160)
	assert.True(t, strings.HasPrefix(row0, " postero    Inbox    Snoozed    Drafts    Sent    Outbox    Archive    Spam    Trash "), row0)
	assert.True(t, strings.HasSuffix(row0, "All accounts ▾ "), row0)
	assert.Equal(t, 160, lipgloss.Width(row0))

	row0, _ = headerRowsAt(m, 100)
	assert.True(t, strings.HasPrefix(row0, " postero    Inbox    Snoozed    Drafts    Sent    ⋯ ▾ "), row0)
	assert.NotContains(t, row0, "Outbox")
	assert.True(t, strings.HasSuffix(row0, "All accounts ▾ "), row0)

	row0, _ = headerRowsAt(m, 60)
	assert.True(t, strings.HasPrefix(row0, " postero    Inbox ▾ "), row0)
	assert.NotContains(t, row0, "Snoozed")
	assert.True(t, strings.HasSuffix(row0, "All ▾ "), row0)

	row0, _ = headerRowsAt(m, 59)
	assert.True(t, strings.HasPrefix(row0, " Inbox ▾ · ◆ 2"), row0)
	assert.NotContains(t, row0, "postero")
	assert.NotContains(t, row0, "All")

	// Without an agent the tiny row is the tab alone.
	m.agent = nil
	row0, _ = headerRowsAt(m, 40)
	assert.Equal(t, " Inbox ▾", strings.TrimRight(row0, " "))
}

func TestTabStripHiddenActiveTabShowsInOverflow(t *testing.T) {
	m := frameModel()
	m.sidebarCursor = folderStoreIndex(m, "Trash")
	require.GreaterOrEqual(t, m.sidebarCursor, 0)

	row0, row1 := headerRowsAt(m, 100)
	assert.True(t, strings.HasPrefix(row0, " postero    Inbox    Snoozed    Drafts    Sent    Trash ▾ "), row0)
	assert.NotContains(t, row0, "⋯", "the overflow tab names the hidden active tab")

	// The overflow tab is underlined like any tab: five ━ runs.
	assert.Len(t, thickRuns(row1), 5)

	// A visible active tab leaves the overflow tab as ⋯ ▾.
	m.sidebarCursor = folderStoreIndex(m, "Sent")
	row0, _ = headerRowsAt(m, 100)
	assert.Contains(t, row0, "    Sent    ⋯ ▾ ")
}

// thickRuns are the [start, end) rune columns of the ━ runs of a ruler.
func thickRuns(ruler string) [][2]int {
	var runs [][2]int
	start := -1
	col := 0
	for _, r := range ruler {
		switch {
		case r == '━' && start < 0:
			start = col
		case r != '━' && start >= 0:
			runs = append(runs, [2]int{start, col})
			start = -1
		}
		col++
	}
	if start >= 0 {
		runs = append(runs, [2]int{start, col})
	}
	return runs
}

func TestRulerUnderlineMatchesTabWidths(t *testing.T) {
	m := frameModel()
	for _, width := range []int{160, 100, 60} {
		row0, row1 := headerRowsAt(m, width)
		require.Equal(t, utf8.RuneCountInString(row0), utf8.RuneCountInString(row1), "both rows are %d cells", width)
		runs := thickRuns(row1)
		require.NotEmpty(t, runs)
		cols := []rune(row0)
		for _, run := range runs {
			label := string(cols[run[0]:run[1]])
			assert.True(t, strings.HasPrefix(label, " ") && strings.HasSuffix(label, " "),
				"at %d the run %v underlines a whole ` Name ` tab, got %q", width, run, label)
			assert.NotEqual(t, ' ', cols[run[0]+1], "at %d the run %v starts at a label", width, run)
		}
		// The brand block and the gaps between tabs are thin rules.
		assert.Equal(t, strings.Repeat("─", brandBlock), string([]rune(row1)[:brandBlock]))
		for index := 1; index < len(runs); index++ {
			assert.Equal(t, "──", string([]rune(row1)[runs[index-1][1]:runs[index][0]]))
		}
	}

	// At 160 the tabs sit where the board puts them (spec-main §2.3).
	_, row1 := headerRowsAt(m, 160)
	runs := thickRuns(row1)
	require.Len(t, runs, 8)
	assert.Equal(t, [2]int{11, 18}, runs[0], "` Inbox ` is cols 11–17")
	assert.Equal(t, [2]int{78, 85}, runs[7], "` Trash ` is cols 78–84")
}

func TestRulerSummaryFitForms(t *testing.T) {
	m := frameModel()
	m.mailboxCounts = mailboxCountsMsg{total: 10, unread: 3, scopeTotal: 46, valid: true}
	summary := func(room int, wt tier) string { return ansi.Strip(rulerSummary(m, room, wt)) }

	forms := []string{
		" ◆ 2 agent proposals ─ 10 messages · 3 unread ──",
		" ◆ 2 proposals ─ 10 · 3 unread ──",
		" ◆ 2 ─ 3 unread ──",
		" ◆ 2 ──",
		"──",
	}
	for _, form := range forms {
		assert.Equal(t, form, summary(lipgloss.Width(form), tierWide), "room for exactly %q", form)
		assert.Equal(t, form, summary(lipgloss.Width(form)+1, tierWide))
	}
	assert.Empty(t, summary(1, tierWide))
	assert.Equal(t, forms[2], summary(200, tierMedium), "below 120 the summary starts at form 3")
	assert.Equal(t, forms[2], summary(200, tierNarrow))
	assert.Equal(t, " 3 unread ──", summary(200, tierTiny), "below 60 the ◆ sits in row 0")

	// Singular forms.
	m.agentPanel.pending = 1
	m.mailboxCounts = mailboxCountsMsg{total: 1, unread: 1, scopeTotal: 1, valid: true}
	assert.Equal(t, " ◆ 1 agent proposal ─ 1 message · 1 unread ──", summary(200, tierWide))

	// 0 unread: the count names messages in every form.
	m.agent = nil
	m.mailboxCounts = mailboxCountsMsg{total: 10, unread: 0, scopeTotal: 10, valid: true}
	assert.Equal(t, " 10 messages ──", summary(200, tierWide))
	assert.Equal(t, " 10 messages ──", summary(200, tierMedium))

	// While searching: the query, and `N of M`; the query goes before the counts.
	m.searchQuery = "invoice"
	m.mailboxCounts = mailboxCountsMsg{total: 4, unread: 2, scopeTotal: 46, valid: true}
	assert.Equal(t, " / invoice ─ 4 of 46 messages · 2 unread ──", summary(200, tierWide))
	assert.Equal(t, " / invoice ─ 4 of 46 · 2 unread ──", summary(lipgloss.Width(" / invoice ─ 4 of 46 · 2 unread ──"), tierWide))
	assert.Equal(t, " / invoice ─ 2 unread ──", summary(lipgloss.Width(" / invoice ─ 2 unread ──"), tierWide),
		"the counts shrink before the query goes")
	assert.Equal(t, " 2 unread ──", summary(lipgloss.Width(" 2 unread ──"), tierWide), "then the query goes")
	m.mailboxCounts = mailboxCountsMsg{total: 1, unread: 0, scopeTotal: 10, valid: true}
	assert.Equal(t, " / invoice ─ 1 of 10 messages ──", summary(200, tierWide), "the noun goes with the scope total")
	m.mailboxCounts = mailboxCountsMsg{total: 0, unread: 0, scopeTotal: 1, valid: true}
	assert.Equal(t, " / invoice ─ 0 of 1 message ──", summary(200, tierWide))
	m.mailboxCounts = mailboxCountsMsg{total: 4, unread: 2, scopeTotal: 46, valid: true}
	assert.Equal(t, " / invoice ─ 2 unread ──", summary(200, tierTiny), "below 60 the query still shows")
	m.searchQuery = "Billing"
	assert.Equal(t, " / Billing ──", summary(lipgloss.Width(" / Billing ──"), tierTiny),
		"the whole query while it fits, before it is cut (FR1-R3)")
	assert.Equal(t, " / Billing ──", summary(19, tierTiny))
	assert.Equal(t, " / Billi… ──", summary(lipgloss.Width(" / Billing ──")-1, tierTiny), "then cut")
	m.searchQuery = "договор"
	assert.Equal(t, " / договор ──", summary(lipgloss.Width(" / договор ──"), tierTiny))
	m.searchQuery = "договор поставки оборудования"
	assert.Equal(t, " / догов… ─ 2 unread ──", summary(lipgloss.Width(" / догов… ─ 2 unread ──"), tierTiny), "cut short first")
	m.searchQuery = "invoice"

	// While a fresh view loads no count belongs to it.
	m.searchQuery = ""
	m.mailboxCounts.valid = false
	m.messagesLoading = true
	assert.Equal(t, "──", summary(200, tierWide))
}

func TestHeaderChipForms(t *testing.T) {
	m := frameModel()
	chip := func(wt tier) string { return ansi.Strip(scopeChip(m, wt)) }

	assert.Equal(t, "All accounts ▾ ", chip(tierWide))
	assert.Equal(t, "All accounts ▾ ", chip(tierMedium))
	assert.Equal(t, "All ▾ ", chip(tierNarrow))
	assert.Empty(t, chip(tierTiny), "below 60 there is no chip")

	m.activeAccountID = "work"
	assert.Equal(t, "work ▾ ", chip(tierWide))
	assert.Equal(t, "work ▾ ", chip(tierNarrow))

	m.activeTagID = "invoices"
	assert.Equal(t, "work · #invoices ▾ ", chip(tierWide))

	m.activeAccountID = ""
	assert.Equal(t, "#invoices ▾ ", chip(tierWide))

	// The chip is right-aligned on row 0.
	m.activeAccountID = "work"
	row0, _ := headerRowsAt(m, 160)
	assert.True(t, strings.HasSuffix(row0, "work · #invoices ▾ "), row0)
}

func TestPickerReservedKeysNeverHotkeys(t *testing.T) {
	var msgs []*models.Message
	tags := []string{"jobs", "kids", "queue", "2fa", "journal", "kanban", "quotes", "9to5", "news"}
	// More tags than free keys: the ones past the last free key get none,
	// so no two tags share a hotkey.
	for index := range 30 {
		tags = append(tags, fmt.Sprintf("tag%02d_label", index))
	}
	for _, tag := range tags {
		msgs = append(msgs, &models.Message{ID: tag, AccountID: "personal", Labels: []string{"inbox", tag}})
	}
	m := testModelWithService(&messageServiceStub{inbox: msgs})

	seen := map[rune]string{}
	without := 0
	for _, tag := range pickerTags(m) {
		if tag.hotkey == 0 {
			without++
			continue
		}
		assert.NotContains(t, pickerReservedKeys, string(tag.hotkey), "#%s got the reserved key %q", tag.value, tag.hotkey)
		previous, dup := seen[tag.hotkey]
		assert.False(t, dup, "#%s and #%s share %q", tag.value, previous, tag.hotkey)
		seen[tag.hotkey] = tag.value
	}
	assert.NotEmpty(t, seen)
	assert.Positive(t, without, "the tags past the free keys have no hotkey")
	_, found := pickerTagByHotkey(pickerRows(m), 0)
	assert.False(t, found, "no hotkey picks no tag")

	// Inside the picker j/k move and q closes; none picks a tag.
	m.state = stateList
	m = updateModel(t, m, keyRune('@'))
	moved := updateModel(t, m, keyRune('j'))
	assert.True(t, moved.pickerOpen)
	assert.Equal(t, 1, moved.pickerCursor)
	assert.Empty(t, moved.activeTagID)
	closed := updateModel(t, m, keyRune('q'))
	assert.False(t, closed.pickerOpen)
	assert.Empty(t, closed.activeTagID)
}

func TestHelpOverlayListsAllGroups(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 80
	m.state = stateList
	m = updateModel(t, m, keyRune('?'))
	require.True(t, m.helpOpen)

	view := ansi.Strip(m.View())
	groups := m.keys.FullHelp()
	require.Len(t, helpGroupNames, len(groups), "every FullHelp group has a name")
	for _, name := range helpGroupNames {
		assert.Contains(t, view, strings.ToUpper(name))
	}
	for _, group := range groups {
		for _, binding := range group {
			if help := binding.Help(); help.Key != "" {
				assert.Contains(t, view, help.Desc, "help lists %q", help.Key)
			}
		}
	}
	assert.Contains(t, view, "╭", "an accent frame")
	assert.Contains(t, lastRow(m.View()), "j/k scroll")

	// esc closes it and nothing else changes.
	closed := updateModel(t, m, keyRune('?'))
	assert.False(t, closed.helpOpen)
	assert.Equal(t, stateList, closed.state)
}

func TestKeyLineDropsItemsByPriority(t *testing.T) {
	m := testModel()
	items := browseKeyItems(m, tierWide)
	full := keyItemsWidth(items)

	// Each step down drops the next key of the drop order.
	order := []string{"q", "p", "@", "tab", "z", "d", "/", "space", "a", "r"}
	room := full
	for index, key := range order {
		before := fitKeyItems(items, room)
		require.NotEqual(t, -1, indexKeyItem(before, key), "%q is still there", key)
		room = keyItemsWidth(before) - 1
		after := fitKeyItems(items, room)
		assert.Equal(t, -1, indexKeyItem(after, key), "%q goes at step %d", key, index)
		for _, later := range order[index+1:] {
			assert.NotEqual(t, -1, indexKeyItem(after, later), "%q stays while %q goes", later, key)
		}
	}
	kept := fitKeyItems(items, room)
	assert.Equal(t, []string{"enter read", "? help"}, keyItemNames(kept))

	// The status wins over every other key, but `enter read` and `? help`
	// always stay (spec-main §2.12): a long status is cut with `…` instead,
	// and the line keeps its 1-cell gutter.
	for _, width := range []int{60, 40} {
		m.width, m.height = width, 24
		m.setError(strings.Repeat("connection refused ", 4))
		line := ansi.Strip(renderKeyLine(m, width))
		assert.Equal(t, width, lipgloss.Width(line))
		assert.True(t, strings.HasPrefix(line, " enter read   ? help   "), "%d: %q", width, line)
		assert.Contains(t, line, "✗ connection ")
		assert.Contains(t, line, "…", "%d: the status is cut", width)
		assert.NotContains(t, line, "r reply", "%d: other keys give way to the status", width)
	}
}

func TestStatusSlotForms(t *testing.T) {
	m := testModel()
	m.lastSyncAt = time.Date(2026, 3, 20, 14, 25, 0, 0, time.Local)
	slot := func(wt tier) string { return ansi.Strip(renderStatusSlot(m, 80, wt)) }

	assert.Equal(t, "✓ synced 14:25 ", slot(tierWide))
	assert.Equal(t, "✓ 14:25 ", slot(tierMedium))
	assert.Empty(t, slot(tierNarrow))

	m.setRetryError("sync failed")
	assert.Equal(t, "✗ sync failed · ctrl+r retry ", slot(tierWide))

	m.clearStatus()
	m.lastSyncAt = time.Time{}
	m.pendingUndo = &undoState{token: 1}
	assert.Equal(t, "u undo ", slot(tierNarrow))
	m.setOK("Moved to Trash")
	assert.Equal(t, "✓ Moved to Trash · u undo ", slot(tierWide))
}

func TestHelpSitsInTheDFrame(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m = updateModel(t, m, keyRune('?'))
	require.True(t, m.helpOpen)

	rows := strings.Split(ansi.Strip(m.View()), "\n")
	require.Len(t, rows, 36)
	// spec-main §3.1 at 160×36: rows 3–32, cols 8–151.
	assert.True(t, strings.HasPrefix(string([]rune(rows[3])[8:]), "╭─ help "), rows[3])
	assert.Equal(t, '╮', []rune(rows[3])[151], rows[3])
	assert.Equal(t, '╰', []rune(rows[32])[8], rows[32])
	assert.Equal(t, '╯', []rune(rows[32])[151], rows[32])
	// Rows outside the help frame are the list's: the header, row 2, the
	// focus box's bottom border (row 33), the blank row and the key line.
	plain := m
	plain.helpOpen = false
	base := strings.Split(ansi.Strip(plain.View()), "\n")
	for _, row := range []int{0, 1, 2, 33, 34} {
		assert.Equal(t, base[row], rows[row], "row %d is not covered by help", row)
	}
	for _, row := range []int{0, 1, 2, 34, 35} {
		assert.NotContains(t, rows[row], "╭", "row %d stays clear", row)
		assert.NotContains(t, rows[row], "╰", "row %d stays clear", row)
	}

	// Every group fits at 160×36 without scrolling, so nothing says "more".
	view := strings.Join(rows, "\n")
	for _, name := range helpGroupNames {
		assert.Contains(t, view, strings.ToUpper(name))
	}
	assert.NotContains(t, view, "more ")
	assert.Equal(t, 0, m.helpMaxOffset())

	// The keys the key line advertises are listed under the same words.
	for _, pattern := range []string{
		`enter +read`, `d +trash`, `z +snooze`, `a +archive`, `r +reply`, `←→ +tabs`, `tab/⇧tab +next/previous mailbox`,
		`@ +account`, `/ +search`, `\? +help`, `q +quit`, `m +read/unread`, `F +star/unstar`, `V +select a range`,
		`g \+ key +go to`, `n/N +next/previous hit`, `: +commands`,
		// S1b-F5: the B keys with no binding of their own are listed too.
		`esc +clear search/tag/account`, `0/\$ +top/bottom`,
	} {
		assert.Regexp(t, pattern, view)
	}
}

func TestHelpScrollsWhenItDoesNotFit(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 16
	m = updateModel(t, m, keyRune('?'))

	rows := strings.Split(ansi.Strip(m.View()), "\n")
	// Below 30 rows the frame starts on row 2 and ends above the key line.
	assert.True(t, strings.HasPrefix(string([]rune(rows[2])[2:]), "╭─ help "), rows[2])
	assert.Contains(t, rows[14], "↓ more")
	require.Positive(t, m.helpMaxOffset())

	for range m.helpMaxOffset() + 3 {
		m = updateModel(t, m, keyRune('j'))
	}
	assert.Equal(t, m.helpMaxOffset(), m.helpOffset, "j stops at the end")
	rows = strings.Split(ansi.Strip(m.View()), "\n")
	assert.Contains(t, rows[14], "↑ more")
	assert.Contains(t, strings.Join(rows, "\n"), "APP", "the last group is reachable")
}

func TestPickerNeverLeavesTheScreen(t *testing.T) {
	m := testModel()
	m.state = stateList
	for _, size := range []struct{ w, h int }{{24, 8}, {20, 5}, {26, 10}, {30, 6}} {
		m.width, m.height = size.w, size.h
		opened := updateModel(t, m, keyRune('@'))
		box, width := opened.renderPicker()
		assert.LessOrEqual(t, width, size.w-2, "%dx%d", size.w, size.h)
		assert.LessOrEqual(t, len(strings.Split(box, "\n")), size.h-1-pickerTop, "%dx%d: the box ends above the key line", size.w, size.h)
		for line := range strings.SplitSeq(opened.View(), "\n") {
			assert.LessOrEqual(t, lipgloss.Width(line), size.w, "%dx%d", size.w, size.h)
		}
	}
}

func TestNewViewDropsThePreviousCounts(t *testing.T) {
	counted := func() Model {
		m := frameModel()
		m.width, m.height = 160, 36
		m.state = stateList
		m.mailboxCounts = mailboxCountsMsg{total: 10, unread: 3, valid: true}
		return m
	}
	ruler := func(m Model) string {
		_, row1 := headerRowsAt(m, 160)
		return row1
	}
	require.Contains(t, ruler(counted()), "10 messages · 3 unread")

	// g s (switchMailbox) loads Sent: Inbox's totals must not show under it.
	m := updateModel(t, counted(), keyRune('g'))
	m, _ = updateModelWithCmd(t, m, keyRune('s'))
	assert.Equal(t, "Sent", m.currentFolder())
	assert.False(t, m.mailboxCounts.valid)
	assert.NotContains(t, ruler(m), "10 messages")

	// esc clearing an applied search loads the mailbox again.
	m = counted()
	m.searchQuery = "invoice"
	m, _ = updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.False(t, m.mailboxCounts.valid)

	// A debounced search that fires is a new view too.
	m = counted()
	m.searchQuery = "invoice"
	m.searchDebouncing = true
	m.searchToken = 4
	m, _ = updateModelWithCmd(t, m, searchDebounceMsg{token: 4, query: "invoice"})
	assert.False(t, m.mailboxCounts.valid)

	// Refresh reloads the same view and keeps its counts until new ones land.
	m = counted()
	m.prepareFreshMessageFetch()
	assert.True(t, m.mailboxCounts.valid)
}

func TestUserBoundKeysWinOverFixedKeys(t *testing.T) {
	// (Config trims keys, so space cannot be bound there.)
	for _, bound := range []rune{'?', '@'} {
		m := testModel()
		m.state = stateList
		m.keys = keyMapFromConfig(config.KeybindingsConfig{MarkRead: string(bound)})
		m.messages[0].IsRead = false

		m, _ = updateModelWithCmd(t, m, keyRune(bound))
		assert.False(t, m.helpOpen, "mark_read %q", bound)
		assert.False(t, m.pickerOpen, "mark_read %q", bound)
		assert.Equal(t, "Message marked as read", m.statusMessage, "mark_read %q keeps its action", bound)
	}
}

func TestTabSwitchShowsTheNewTabLoading(t *testing.T) {
	m := frameModel()
	m.width, m.height = 160, 36
	m.state = stateList
	m.setStatus("No messages found")

	m, _ = updateModelWithCmd(t, m, keyRune('l'))
	require.True(t, m.messagesLoading)
	keyLine := ansi.Strip(renderKeyLine(m, m.width))
	assert.NotContains(t, keyLine, "No messages found", "the old view's status is gone")
	assert.True(t, strings.HasSuffix(keyLine, " loading "), keyLine)

	// An error stays: it still needs the user's attention.
	m = frameModel()
	m.width, m.height = 160, 36
	m.setRetryError("Sync failed: timeout")
	m, _ = updateModelWithCmd(t, m, keyRune('l'))
	assert.Contains(t, ansi.Strip(renderKeyLine(m, m.width)), "✗ Sync failed: timeout")
}

func TestVisualModeShowsAStatusAfterItsBadge(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m.state = stateList
	m.setOK("Synced 3 messages")

	m = updateModel(t, m, keyRune('V'))
	require.True(t, m.visualActive)
	keyLine := ansi.Strip(renderKeyLine(m, m.width))
	assert.True(t, strings.HasSuffix(keyLine, "-- VISUAL -- 1 selected "), "entering visual mode leaves only the badge: %q", keyLine)

	// A swallowed key sets no status of its own.
	m = updateModel(t, m, keyRune('r'))
	assert.True(t, m.visualActive)
	assert.Empty(t, m.statusMessage)

	// A status set during visual mode is drawn after the badge.
	m.setError("smtp: i/o timeout")
	keyLine = ansi.Strip(renderKeyLine(m, m.width))
	assert.True(t, strings.HasSuffix(keyLine, "-- VISUAL -- 1 selected · ✗ smtp: i/o timeout "), keyLine)
}

// TestTabKeySwitchesMailboxes: tab and shift+tab step through the mailbox
// tabs as l and h do (a count steps several); in R tab does not switch.
func TestTabKeySwitchesMailboxes(t *testing.T) {
	fresh := func() Model {
		m := frameModel()
		m.width, m.height = 160, 36
		m.state = stateList
		return m
	}
	press := func(m Model, msgs ...tea.Msg) Model {
		for _, msg := range msgs {
			m, _ = updateModelWithCmd(t, m, msg)
		}
		return m
	}
	tab, backTab := tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyShiftTab}
	home := fresh().currentFolder()

	next := press(fresh(), tab)
	assert.Equal(t, press(fresh(), keyRune('l')).currentFolder(), next.currentFolder(), "tab: the next mailbox, as l")
	assert.NotEqual(t, home, next.currentFolder())
	assert.Equal(t, home, press(next, backTab).currentFolder(), "shift+tab: back")
	assert.Equal(t, press(fresh(), keyRune('h')).currentFolder(), press(fresh(), backTab).currentFolder(), "shift+tab as h")
	assert.Equal(t, press(fresh(), keyRune('2'), keyRune('l')).currentFolder(), press(fresh(), keyRune('2'), tab).currentFolder(),
		"2 tab: two mailboxes on")

	reader := fresh()
	reader.state = stateContent
	assert.Equal(t, home, press(reader, tab).currentFolder(), "the reader keeps its mailbox")
}
