package tui

import "strings"

// renderHeader is the two header rows of B, D and R: the tab row and the
// ruler (tabs.go). W draws its own two rows (compose_view.go).
func renderHeader(m Model, width int) string {
	row0, row1 := tabStrip(m, width)
	return row0 + "\n" + row1
}

func currentMailboxTitle(m Model) string {
	if tag := strings.TrimSpace(m.activeTagID); tag != "" {
		title := strings.ReplaceAll(tag, "_", " ")
		if scope := activeAccountScopeLabel(m); scope != "" {
			return title + " • " + scope
		}
		return title
	}
	item := m.currentFolder()
	if scope := activeAccountScopeLabel(m); scope != "" {
		return item + " • " + scope
	}
	return item
}

func activeAccountScopeLabel(m Model) string {
	return strings.TrimSpace(m.activeAccountID)
}
