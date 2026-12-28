package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// View draws the screen top-down: the two header rows (tabs and ruler), the
// body, and the key line on the last row. Setup keeps its own screen.
func (m Model) View() string {
	if m.state == stateSetup {
		return renderSetupView(m)
	}
	if m.width == 0 || m.height == 0 {
		return "Initialising..."
	}

	w, h := m.width, m.height
	var root string
	if m.state == stateCompose {
		// W is one full-screen frame: header, fields, body, AI block, keys.
		root = renderCompose(m)
	} else {
		rows := make([]string, 0, 3)
		rows = append(rows, fitBlock(renderHeader(m, w), w, min(headerRows, h)))
		if body := bodyRows(m); body > 0 {
			rows = append(rows, fitBlock(renderBody(m, w, body), w, body))
		}
		if h > headerRows {
			rows = append(rows, fitBlock(renderKeyLine(m, w), w, 1))
		}
		root = strings.Join(rows, "\n")
	}

	// Safety net: never emit more than the terminal can show. The parts above
	// are cut to exactly m.width×m.height, but a pathologically small terminal
	// must degrade by clipping, not by wrapping into a garbled screen.
	screen := lipgloss.NewStyle().MaxWidth(w).MaxHeight(h).Render(root)
	if m.previewOpen && m.state == stateList {
		// D sits over the dimmed list, under every other overlay.
		screen = m.renderPreviewScreen(screen)
	}
	if m.pickerOpen {
		// The picker hangs under the chip: top on row 2, right border on col W−2.
		if box, boxWidth := m.renderPicker(); box != "" {
			screen = overlayAt(screen, box, pickerTop, max(w-1-boxWidth, 0))
		}
	}
	if m.helpOpen {
		// Help sits in the D frame, below the header and above the key line.
		if box := m.renderHelp(); box != "" {
			// Like D, the window sits over a dimmed backdrop (D27); the key
			// line, which describes the help, keeps its colours.
			g := helpLayout(m)
			screen = overlayAt(m.dimScreen(padRows(screen, w, h), h > headerRows), box, g.top, g.left)
		}
	}
	if m.linkPanelActive {
		screen = overlayCenter(screen, m.renderLinkPanel(), w, h)
	}
	if m.attachmentPanelActive {
		screen = overlayCenter(screen, m.renderAttachmentPanel(), w, h)
	}
	if m.choice != nil {
		screen = overlayCenter(screen, m.renderChoice(), w, h)
	}
	if m.agentPanel.active {
		screen = overlayCenter(screen, m.renderAgentPanel(), w, h)
	}
	previewKeys := false
	if m.previewOpen && m.state == stateList {
		g := previewGeom(m)
		previewKeys = g.showKey && previewCoversKeyLine(m, g)
	}
	if panelLayerActive(m) && !m.commandActive && h > headerRows && !previewKeys {
		// The key line describes the window on top, over D and W too. When
		// D covers row H−1 the keys go in D's key row (previewKeyRow), so
		// D's bottom border stays.
		lines := strings.Split(padRows(screen, w, h), "\n")
		lines[h-1] = fitBlock(renderKeyLine(m, w), w, 1)
		screen = strings.Join(lines, "\n")
	}
	return clipLines(screen, w)
}

// clipLines cuts every line of screen to width cells, so an overlay wider
// than a tiny terminal never makes a row wider than the screen.
func clipLines(screen string, width int) string {
	lines := strings.Split(screen, "\n")
	for index, line := range lines {
		if lipgloss.Width(line) > width {
			lines[index] = ansi.Truncate(line, width, "")
		}
	}
	return strings.Join(lines, "\n")
}

// renderBody is the part between the header and the key line: the list in
// B or the reader, each at full width.
func renderBody(m Model, width, height int) string {
	switch m.state {
	case stateContent:
		return renderContent(m, width, height)
	case stateList, stateSetup, stateCompose:
	}
	return renderBrowseBody(m, width, height)
}

// renderBrowseBody is B's body in browseLayout's rows: the blank row 2, the
// list (with the column header at ≥ 120), a blank row and the focus box, and
// the blank row above the key line.
func renderBrowseBody(m Model, width, height int) string {
	g := browseLayout(m)
	parts := make([]string, 0, 5)
	listRows := g.listRows
	if g.colHeader {
		listRows++
	}
	if above := g.listTop - headerRows - (listRows - g.listRows); above > 0 {
		parts = append(parts, fitBlock("", width, above))
	}
	if listRows > 0 {
		parts = append(parts, renderList(m, width, listRows))
	}
	if g.blankAboveFocus {
		parts = append(parts, fitBlock("", width, 1))
	}
	if g.focusRows > 0 {
		parts = append(parts, fitBlock(renderFocusBox(m, width, g.focusRows), width, g.focusRows))
	}
	return fitBlock(strings.Join(parts, "\n"), width, height)
}
