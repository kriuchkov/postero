package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// keyItem is one entry of the key line: a key (muted) and its action (text).
type keyItem struct {
	key, action string
	// id names the item for the drop orders when key is a rebindable one
	// (keymap.go keyMapFromConfig): the default key. "" means key.
	id string
	// keep marks an item that stays while keys are dropped to make room; only
	// the status slot can push it out.
	keep bool
}

// keyLineGap separates key line items; keyLineMinGap is the least space
// between the last item and the status slot.
const (
	keyLineGap    = "   "
	keyLineMinGap = 3
)

// renderKeyLine is the last row: the keys of the active layer on the left and
// the status slot on the right (spec-main §2.12). It is one row, no border.
func renderKeyLine(m Model, width int) string {
	if width <= 0 {
		return ""
	}
	if m.commandActive {
		// The command prompt takes the whole row; the placeholder lists the
		// commands in full (a zero-width input would show only its first
		// rune).
		return " " + inputViewAt(m.searchInput, width-1)
	}
	if m.searchActive {
		return renderSearchKeyLine(m, width)
	}

	panel := panelLayerActive(m)
	if m.state == stateContent && !m.helpOpen && !m.pickerOpen && !panel {
		return renderReaderKeyLine(m, width)
	}
	if m.state == stateCompose && !panel {
		return renderComposeKeyLine(m, width)
	}

	wt := widthTier(width)
	var items []keyItem
	switch {
	case panel:
		items = panelKeyItems(m)
	case m.pickerOpen:
		items = []keyItem{{key: "j/k", action: "move", keep: true}, {key: "enter", action: "select", keep: true}, {key: "esc", action: "close", keep: true}}
	case m.helpOpen:
		items = []keyItem{{key: "j/k", action: "scroll", keep: true}, {key: "esc", action: "close", keep: true}}
	case m.visualActive:
		items = visualKeyItems(m)
	default:
		items = browseKeyItems(m, wt)
	}
	// The status gives way before the kept keys (`enter read`, `? help`):
	// it gets what they leave, and is cut with `…` to fit.
	slot := keyLineSlot(m, slotRoom(width, items), wt)
	slotWidth := lipgloss.Width(slot)
	room := width
	if slotWidth > 0 {
		room = width - slotWidth - keyLineMinGap
	}
	items = fitKeyItems(items, room)
	left := renderKeyItems(m, items)
	if slot == "" {
		return left
	}
	return padCells(left, width-slotWidth) + slot
}

// slotRoom is the most the status slot may take on a key line of width
// cells: what the kept keys leave, less the gap before the slot.
func slotRoom(width int, items []keyItem) int {
	var kept []keyItem
	for _, item := range items {
		if item.keep {
			kept = append(kept, item)
		}
	}
	return max(width-keyItemsWidth(kept)-keyLineMinGap, 0)
}

// panelLayerActive reports a window over B, D, R or W that has the keys:
// the agent panel, the link or file list, or a choice prompt.
func panelLayerActive(m Model) bool {
	return m.agentPanel.active || m.linkPanelActive || m.choice != nil || m.attachmentPanelActive
}

// panelKeyItems are the keys of the window on top, in the order the keys
// reach them (update.go): the agent panel, links, a prompt, files. The key
// line describes that layer, not the screen under it.
func panelKeyItems(m Model) []keyItem {
	move := keyItem{key: "j/k", action: "move"}
	closeKey := keyItem{key: "esc", action: "close", keep: true}
	switch {
	case m.agentPanel.active:
		// y and n stay inside the panel, next to what they decide.
		return []keyItem{move, closeKey}
	case m.linkPanelActive:
		return []keyItem{move, {key: "enter", action: "open", keep: true}, {key: "y", action: "copy"}, closeKey}
	case m.choice != nil:
		keys := make([]string, 0, len(m.choice.options))
		for _, option := range m.choice.options {
			keys = append(keys, string(option.key))
		}
		return []keyItem{{key: strings.Join(keys, "/"), action: "choose", keep: true}, {key: "esc", action: "cancel", keep: true}}
	case m.attachmentPanelActive:
		return []keyItem{move, {key: "enter", action: "open", keep: true}, {key: "s", action: "save"}, closeKey}
	}
	return nil
}

// readerKeyItems are R's keys, in the board's order (spec-rw §1.8, D33).
func readerKeyItems(m Model) []keyItem {
	return []keyItem{
		{key: "j/k", action: "scroll"}, {key: "J/K", action: "next"}, {key: "t", action: "thread"},
		boundKey(m.keys.Reply, "r", "reply"),
		{key: "R", action: "all"}, boundKey(m.keys.Forward, "f", "forward"), {key: "A", action: "ai reply"},
		{key: "L", action: "links"}, {key: "v", action: "files"}, {key: "B", action: "safe view"},
		{key: "D", action: "decrypt"}, {key: "a", action: "archive"}, {key: "z", action: "snooze"}, pinKey(m),
	}
}

// pinKey is p's key: `p pin`, or `p unpin` on a pinned message.
func pinKey(m Model) keyItem {
	item := keyItem{key: "p", action: "pin"}
	if msg, ok := m.selectedMessagePtr(); ok && msg.IsPinned {
		item.action = "unpin"
	}
	return item
}

// readerKeyDropOrder is the order R's key line drops keys in when it does
// not fit (spec-rw §1.8); `esc back` never goes.
var readerKeyDropOrder = []string{"p", "z", "a", "D", "B", "R", "f", "v", "L", "t", "A", "J/K", "r", "j/k"}

// renderReaderKeyLine is R's key line: the keys on the left, then the status
// and `esc back` at the right end, 3 cells apart. Keys go in
// readerKeyDropOrder until the row fits; the idle sync stamp shows only when
// it fits beside every key, and a status longer than what is left is cut
// with `…`.
func renderReaderKeyLine(m Model, width int) string {
	p := m.styles.Palette
	back := lipgloss.NewStyle().Foreground(p.SubText).Render("esc") + lipgloss.NewStyle().Foreground(p.Text).Render(" back") + " "
	backW := lipgloss.Width(back)
	idle := m.statusMessage == "" && m.busyLabel() == "" && len(statusSuffixes(m)) == 0
	// One cell stays free at the left edge: the line never starts at col 0.
	status := strings.TrimSuffix(renderStatusSlot(m, max(width-backW-keyLineMinGap-1, 0), widthTier(width)), " ")
	items := readerKeyItems(m)
	fits := func(items []keyItem, statusW int) bool {
		used := keyItemsWidth(items) + backW
		if statusW > 0 {
			used += statusW + keyLineMinGap
			if len(items) > 0 {
				used += keyLineMinGap
			}
		} else if len(items) > 0 {
			used += keyLineMinGap
		}
		return used <= width
	}
	if status != "" && idle && !fits(items, lipgloss.Width(status)) {
		status = ""
	}
	statusW := lipgloss.Width(status)
	items = dropKeyItems(items, readerKeyDropOrder, func(items []keyItem) bool { return fits(items, statusW) })
	if status != "" && !fits(items, statusW) {
		room := max(width-backW-keyLineMinGap-1, 0)
		status = ansi.Truncate(status, room, "…")
	}
	right := back
	if status != "" {
		right = status + strings.Repeat(" ", keyLineMinGap) + back
	}
	if lipgloss.Width(right) > width {
		return ansi.Truncate(right, width, "")
	}
	left := renderKeyItems(m, items)
	return padCells(left, width-lipgloss.Width(right)) + right
}

// renderKeyItems draws items as ` key action   key action`.
func renderKeyItems(m Model, items []keyItem) string {
	if len(items) == 0 {
		return ""
	}
	muted := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText)
	text := lipgloss.NewStyle().Foreground(m.styles.Palette.Text)
	parts := make([]string, 0, len(items))
	for _, item := range items {
		part := muted.Render(item.key)
		if item.action != "" {
			part += text.Render(" " + item.action)
		}
		parts = append(parts, part)
	}
	return " " + strings.Join(parts, keyLineGap)
}

func keyItemsWidth(items []keyItem) int {
	if len(items) == 0 {
		return 0
	}
	width := 1 + len(keyLineGap)*(len(items)-1)
	for _, item := range items {
		width += lipgloss.Width(item.key)
		if item.action != "" {
			width += 1 + lipgloss.Width(item.action)
		}
	}
	return width
}

// fitKeyItems drops items until they fit room cells: first those without
// keep, in the order the list gives (dropOrder sorts B's items so), then the
// kept ones from the right. The status always wins.
func fitKeyItems(items []keyItem, room int) []keyItem {
	items = append([]keyItem{}, items...)
	for keyItemsWidth(items) > room {
		drop := -1
		for _, name := range keyDropOrder {
			if index := indexKeyItem(items, name); index >= 0 && !items[index].keep {
				drop = index
				break
			}
		}
		if drop < 0 {
			for index, item := range slices.Backward(items) {
				if !item.keep {
					drop = index
					break
				}
			}
		}
		if drop < 0 {
			drop = len(items) - 1
		}
		if drop < 0 {
			break
		}
		items = append(items[:drop], items[drop+1:]...)
	}
	return items
}

// keyDropOrder is the order B drops keys in when the line is too narrow
// (spec-main §2.12); `enter read` and `? help` stay.
var keyDropOrder = []string{"q", "p", "@", "tab", "z", "d", "/", "space", "a", "r"}

// dropKeyItems drops the keys named in order, one at a time, until fits
// holds for what is left (R and W's drop orders).
func dropKeyItems(items []keyItem, order []string, fits func([]keyItem) bool) []keyItem {
	for _, name := range order {
		if fits(items) {
			break
		}
		if index := indexKeyItem(items, name); index >= 0 {
			items = append(items[:index], items[index+1:]...)
		}
	}
	return items
}

func indexKeyItem(items []keyItem, key string) int {
	for index, item := range items {
		if item.id == key || (item.id == "" && item.key == key) {
			return index
		}
	}
	return -1
}

// boundKey is a key line item for a binding the user may rebind: the
// binding's own key (as the ? help shows it), with defaultKey as its id for
// the drop orders.
func boundKey(binding key.Binding, defaultKey, action string) keyItem {
	shown := binding.Help().Key
	if shown == "" {
		shown = defaultKey
	}
	return keyItem{key: shown, action: action, id: defaultKey}
}

// browseKeyItems are B's keys for a width tier (spec-main §2.12).
func browseKeyItems(m Model, wt tier) []keyItem {
	enter := keyItem{key: "enter", action: "read", keep: true}
	if footerHasSelection(m) && m.messages[m.listCursor].IsDraft {
		enter.action = "edit"
	}
	help := keyItem{key: "?", action: "help", keep: true}
	reply := boundKey(m.keys.Reply, "r", "reply")
	archive := keyItem{key: "a", action: "archive"}
	search := boundKey(m.keys.Search, "/", "search")
	preview := keyItem{key: "space", action: "preview"}
	if !footerHasSelection(m) {
		// Nothing selected: only the keys that work without a message.
		items := []keyItem{{key: "tab", action: "mailbox"}, boundKey(m.keys.Refresh, "ctrl+r", "sync")}
		if wt == tierWide {
			items = append(items, keyItem{key: "@", action: "account"}, search)
		}
		items = append(items, help)
		if wt == tierWide {
			items = append(items, boundKey(m.keys.Quit, "q", "quit"))
		}
		return items
	}
	// In Trash, d deletes for good.
	trash := boundKey(m.keys.Delete, "d", "trash")
	if m.isTrashSelection() {
		trash.action = "delete"
	}
	switch wt {
	case tierWide:
		return []keyItem{
			enter, preview, reply, archive, trash,
			{key: "z", action: "snooze"},
			pinKey(m),
			{key: "tab", action: "mailbox"},
			{key: "@", action: "account"},
			search, help,
			boundKey(m.keys.Quit, "q", "quit"),
		}
	case tierMedium:
		return []keyItem{enter, preview, reply, archive, trash, search, help}
	case tierNarrow, tierTiny:
	}
	return []keyItem{enter, reply, archive, help}
}

func visualKeyItems(m Model) []keyItem {
	return []keyItem{
		{key: "j/k", action: "extend", keep: true},
		boundKey(m.keys.Delete, "d", "trash"),
		{key: "a", action: "archive"},
		{key: "!", action: "spam"},
		boundKey(m.keys.MarkRead, "m", "read"),
		{key: "esc", action: "cancel", keep: true},
	}
}

// keyLineSlot is the right end of the key line: the visual-mode badge (with
// any status set during visual mode after it) or the status slot (status.go).
func keyLineSlot(m Model, maxW int, wt tier) string {
	maxW = max(maxW, 0)
	if maxW == 0 {
		return ""
	}
	if m.visualActive {
		lo, hi := visualRange(m)
		badge := lipgloss.NewStyle().Bold(true).Foreground(m.styles.Palette.Highlight).
			Render(fmt.Sprintf("-- VISUAL -- %d selected", hi-lo+1))
		if m.statusMessage != "" {
			text := lipgloss.NewStyle().Foreground(m.styles.Palette.Text)
			badge += text.Render(" · ") + strings.Join(statusMessageSegments(m), "")
		}
		badge += " "
		if lipgloss.Width(badge) > maxW {
			return ansi.Truncate(badge, maxW, "…")
		}
		return badge
	}
	return renderStatusSlot(m, maxW, wt)
}

// renderSearchKeyLine is the row while `/` is typed: the input on the left,
// then how the search runs and its keys on the right. The right side drops
// the search mode first, then the keys, so the input keeps 20 cells.
func renderSearchKeyLine(m Model, width int) string {
	muted := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText)
	keys := "enter apply " + glyphDot + " esc clear " + glyphDot + " n/N move "
	mode := "backend search"
	switch {
	case m.searchDebouncing:
		mode += " " + glyphDot + " waiting"
	case m.messagesLoading:
		mode += " " + glyphDot + " loading"
	}
	hint := ""
	for _, candidate := range []string{mode + keyLineGap + keys, keys} {
		if lipgloss.Width(candidate)+20 <= width {
			hint = muted.Render(candidate)
			break
		}
	}
	room := width - lipgloss.Width(hint)
	input := " " + inputViewAt(m.searchInput, room-1)
	input = ansi.Truncate(input, max(room-1, 0), "")
	return padCells(input, room) + hint
}

// inputViewAt draws a one-line input in width cells, prompt included. Only
// an empty input's placeholder needs the width: the input's own windowing
// of a typed value is left as Update set it.
func inputViewAt(input textinput.Model, width int) string {
	if input.Value() == "" {
		input.Width = max(width-lipgloss.Width(input.Prompt)-1, 1)
	}
	return input.View()
}

func footerHasSelection(m Model) bool {
	return len(m.messages) > 0 && m.listCursor >= 0 && m.listCursor < len(m.messages) && m.messages[m.listCursor] != nil
}

// composeKeyItems are W's keys for the mode, the focused field and the AI
// block (spec-rw §3.7).
func composeKeyItems(m Model) []keyItem {
	send := keyItem{key: "ctrl+x", action: "send", keep: true}
	save := keyItem{key: "ctrl+o", action: "save draft"}
	switch {
	case m.aiBlock == aiRequest:
		return []keyItem{{key: "enter", action: "generate", keep: true}, {key: "esc", action: "cancel", keep: true}}
	case m.composeEditing && m.focusIndex == focusBody:
		return []keyItem{send, save, {key: "esc", action: "normal", keep: true}}
	case m.composeEditing:
		return []keyItem{send, save, {key: "enter", action: "next field"}, {key: "esc", action: "normal", keep: true}}
	}
	// With the block done or failed, esc still hides it first (D41), but
	// the key line keeps the board's `esc close` next to the block's own
	// `esc hide` (spec-rw §4.14). Only a running request reads `esc cancel`.
	esc := keyItem{key: "esc", action: "close", keep: true}
	if m.aiBlock == aiGenerating {
		esc.action = "cancel"
	}
	if m.focusIndex == focusAccount {
		return []keyItem{{key: "h/l", action: "account"}, {key: "tab", action: "next field"}, send, save, esc}
	}
	items := []keyItem{send, save, {key: "tab", action: "next field"}, {key: "i", action: "edit field"}}
	if m.composeOriginal != nil && m.assistant != nil && m.aiBlock != aiGenerating {
		// A answers replies only (D43), and only with an assistant set.
		items = append(items, keyItem{key: "A", action: "ai reply"})
	}
	return append(items, esc)
}

// composeKeyDropOrder is the order W's key line drops keys in when it does
// not fit (spec-rw §3.7); `ctrl+x send` and `esc` stay.
var composeKeyDropOrder = []string{"i", "tab", "A", "h/l", "enter", "ctrl+o"}

// renderComposeKeyLine is W's key line: the keys on the left and the status
// slot on the right. Keys go in composeKeyDropOrder until the row fits; the
// idle sync stamp shows only when it fits beside every key.
func renderComposeKeyLine(m Model, width int) string {
	if width <= 0 {
		return ""
	}
	items := composeKeyItems(m)
	idle := m.statusMessage == "" && m.busyLabel() == "" && len(statusSuffixes(m)) == 0
	// The status gives way before the kept keys (`ctrl+x send`, `esc`).
	slot := renderStatusSlot(m, slotRoom(width, items), widthTier(width))
	fits := func(items []keyItem, slotW int) bool {
		used := keyItemsWidth(items)
		if slotW > 0 {
			used += keyLineMinGap + slotW
		}
		return used <= width
	}
	if slot != "" && idle && !fits(items, lipgloss.Width(slot)) {
		slot = ""
	}
	slotW := lipgloss.Width(slot)
	items = dropKeyItems(items, composeKeyDropOrder, func(items []keyItem) bool { return fits(items, slotW) })
	room := width
	if slotW > 0 {
		room = width - slotW - keyLineMinGap
	}
	items = fitKeyItems(items, room)
	left := renderKeyItems(m, items)
	if slot == "" {
		return left
	}
	return padCells(left, width-slotW) + slot
}
