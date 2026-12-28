package tui

import (
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// tier is a band of terminal widths; each band drops columns and keys.
type tier int

const (
	tierTiny   tier = iota // < 60 columns
	tierNarrow             // 60–99
	tierMedium             // 100–119
	tierWide               // ≥ 120
)

// widthTier maps a terminal width to its tier.
func widthTier(w int) tier {
	switch {
	case w >= 120:
		return tierWide
	case w >= 100:
		return tierMedium
	case w >= 60:
		return tierNarrow
	}
	return tierTiny
}

// headerRows is the height of the header: the tab row and the ruler.
const headerRows = 2

// browseGeometry is where B's parts go on screen (spec-main §2.1, §4.5). Rows
// are 0-based screen rows.
type browseGeometry struct {
	// listTop is the first row of the list body, below the blank row 2 and
	// the column header (when they are drawn).
	listTop int
	// listRows is how many rows the list body has.
	listRows int
	// colHeader is the column header on row 3 (W ≥ 120).
	colHeader bool
	// focusRows and focusLines size the focus box (its rows including the
	// border, and its body lines); both are 0 when it is hidden.
	focusRows, focusLines int
	// blankAboveFocus is the blank row between the list and the focus box,
	// drawn whenever the box is.
	blankAboveFocus bool
	// blankAboveKeys is the blank row H−2.
	blankAboveKeys bool
	// keyRow is the key line, always the last row.
	keyRow int
}

// browseLayout computes B's geometry for m's terminal size. View and Update
// (H/M/L, the list window) use the same numbers.
func browseLayout(m Model) browseGeometry {
	w, h := m.width, m.height
	g := browseGeometry{keyRow: max(h-1, 0)}
	top := headerRows
	if h >= 16 {
		top++ // row 2 stays blank
		// No column header over an empty list.
		g.colHeader = widthTier(w) == tierWide && len(m.messages) > 0
	}
	if g.colHeader {
		top++
	}
	g.listTop = top
	if h >= 24 {
		g.blankAboveKeys = true
		if w >= 60 && len(m.messages) > 0 && m.listCursor >= 0 && m.listCursor < len(m.messages) {
			g.focusLines = 2
			if h >= 32 {
				g.focusLines = 3
			}
			g.focusRows = g.focusLines + 2
			g.blankAboveFocus = true
		}
	}
	g.listRows = g.keyRow - g.listTop - g.focusRows
	for _, blank := range []bool{g.blankAboveFocus, g.blankAboveKeys} {
		if blank {
			g.listRows--
		}
	}
	g.listRows = max(g.listRows, 0)
	return g
}

// focusTop is the screen row of the focus box's top border: under the list
// and the blank row that separates the two.
func (g browseGeometry) focusTop() int {
	top := g.listTop + g.listRows
	if g.blankAboveFocus {
		top++
	}
	return top
}

// bodyRows is the height between the header and the key line, where the
// list, the reader and compose are drawn.
func bodyRows(m Model) int {
	return max(m.height-headerRows-1, 0)
}

// fitBlock makes s exactly h rows of exactly w cells: longer rows are cut,
// shorter rows are padded with spaces, missing rows are blank.
func fitBlock(s string, w, h int) string {
	if h <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	for i, line := range lines {
		width := lipgloss.Width(line)
		if width > w {
			line = ansi.Truncate(line, w, "")
			width = lipgloss.Width(line)
		}
		lines[i] = line + strings.Repeat(" ", max(w-width, 0))
	}
	return strings.Join(lines, "\n")
}

// padCells pads s with spaces to w cells.
func padCells(s string, w int) string {
	if pad := w - lipgloss.Width(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

// readerBodyWidth is the width and height the reader's body is laid out
// for: R's wrap width (readerGeom's wrapW) in the reader, D's message column
// while D is open, and the focus box's width in the list. Update (for the
// cached wrap) and View use the same numbers, so the cache always matches
// what is drawn.
func readerBodyWidth(m Model) (int, int) {
	switch {
	case m.state == stateContent:
		g := readerGeom(m)
		return g.wrapW, max(g.bodyRows, 1)
	case m.previewOpen:
		g := previewGeom(m)
		return max(g.leftW, 1), max(g.bodyRows, 1)
	}
	return focusInnerWidth(m.width), max(bodyRows(m), 1)
}

// readerTextMax is the widest R's text column gets (spec-rw §1.6).
const readerTextMax = 100

// readerSideMin is the narrowest R's side column (LINKS, FILES) may be.
const readerSideMin = 36

// readerMinBody is the body height R's low-terminal steps aim for (§1.10).
const readerMinBody = 6

// readerGeometry is where R's parts go (spec-rw §1.1, §1.6, §1.7, §1.10).
// Rows are 0-based screen rows; the header takes rows 0–1 and the key line
// the last row.
type readerGeometry struct {
	// textW is the text column's width (it starts at col 2). With the side
	// column, the divider sits at col 2+textW and the side column's content
	// (sideW cells) starts 3 cells later.
	textW, sideW int
	sideShown    bool
	// wrapW is the width the text is wrapped to: textW, or one cell less
	// beside the side column, so a full line never touches the divider.
	wrapW int
	// blankTop is the blank row under the ruler.
	blankTop bool
	// thread is the THREAD title row; rails are the rail rows under it
	// (collapse forces their 5-row form); rule is the blank, rule, blank
	// block under them (one blank row without it).
	thread   bool
	rails    int
	collapse bool
	rule     bool
	// from, to and meta are the header rows under the title; meta counts
	// the extra rows (agent, sender, crypto, …) that are drawn.
	from, to bool
	meta     int
	// blankAfter is the blank row above the body; blankAboveKeys the one
	// above the key line.
	blankAfter, blankAboveKeys bool
	// bodyTop and bodyRows place the body area.
	bodyTop, bodyRows int
}

// readerTopRows is how many rows the geometry puts above the body, from the
// row under the ruler.
func (g readerGeometry) readerTopRows() int {
	n := 1 // the title row
	add := func(on bool, rows int) {
		if on {
			n += rows
		}
	}
	add(g.blankTop, 1)
	add(g.thread, 1+g.rails)
	if g.thread {
		n++ // the blank row (or the first row of the rule block)
		add(g.rule, 2)
	}
	add(g.from, 1)
	add(g.to, 1)
	n += g.meta
	add(g.blankAfter, 1)
	return n
}

// readerGeom computes R's geometry for m's terminal size and the selected
// message: its thread (loaded with the extras), its meta rows and whether it
// has links or files for the side column. A short terminal applies the
// spec-rw §1.10 steps in order until the body has 6 rows: collapse the rails
// to 5 rows, shrink the rule block to one blank row and drop the blank row
// above the key line, hide the rails, keep only the first meta row. Below
// that the blank rows, the THREAD row, the meta rows, the to row and the
// from row go, so the body keeps a row as long as the title fits.
func readerGeom(m Model) readerGeometry {
	w, h := m.width, m.height
	g := readerGeometry{blankTop: true, from: true, to: true, blankAfter: true, blankAboveKeys: true}

	g.textW = max(min(readerTextMax, w-4), 1)
	msg, ok := m.selectedMessagePtr()
	if ok && w >= 120 && (len(m.readerNotesFor(msg.ID)) > 0 || len(m.readerFiles(msg.ID)) > 0) {
		g.sideShown = true
		g.textW = min(readerTextMax, w-2-3-readerSideMin)
		g.sideW = w - (2 + g.textW) - 3
	}
	g.wrapW = g.textW
	if g.sideShown {
		g.wrapW = max(g.textW-1, 1)
	}

	loaded, total := 0, 0
	if ok && msg.ID == m.extrasFor {
		loaded, total = len(m.extrasThread), m.extrasThreadTotal
	}
	if total >= 2 {
		g.thread, g.rule = true, true
		g.rails = railCount(loaded, total, false)
	}
	if ok {
		g.meta = len(readerMetaRows(msg, m.clock()))
	}

	avail := max(h-headerRows-1, 0)
	body := func() int {
		rows := avail - g.readerTopRows()
		if g.blankAboveKeys {
			rows--
		}
		return rows
	}
	steps := []func(){
		func() {
			if loaded > 5 && !g.collapse {
				g.collapse = true
				g.rails = railCount(loaded, total, true)
			}
		},
		func() { g.rule, g.blankAboveKeys = false, false },
		func() { g.rails = 0 },
		func() { g.meta = min(g.meta, 1) },
	}
	for _, step := range steps {
		if body() >= readerMinBody {
			break
		}
		step()
	}
	last := []func(){
		func() { g.blankTop = false },
		func() { g.blankAfter = false },
		func() { g.thread, g.rails, g.rule = false, 0, false },
		func() { g.meta = 0 },
		func() { g.to = false },
		func() { g.from = false },
	}
	for _, step := range last {
		if body() >= 1 {
			break
		}
		step()
	}
	g.bodyTop = headerRows + g.readerTopRows()
	g.bodyRows = max(body(), 0)
	return g
}

// railCount is how many rail rows a thread of loaded messages (total in
// all) draws: every message, or the 5-row form for 10 or more (or for more
// than 5 when collapse is set).
func railCount(loaded, total int, collapse bool) int {
	if loaded < 2 && total < 2 {
		return 0
	}
	if loaded > 5 && (collapse || loaded >= railCollapseAt || total >= railCollapseAt) {
		return 5
	}
	return loaded
}

// previewGeometry is where D sits and how its frame is divided (spec-main
// §3.1, §3.3). Rows and columns are 0-based screen cells.
type previewGeometry struct {
	// top, left, width and height place the frame (border included); a
	// height below 2 means D has no room to draw.
	top, left, width, height int
	// inner is the content width inside `│ ` and ` │`.
	inner int
	// bodyRows is how many rows the body (and the sections) get.
	bodyRows int
	// two splits the body into the message (leftW) and the sections
	// (rightW) with a 4-cell gap; otherwise the sections follow the body.
	two           bool
	leftW, rightW int
	// The fixed rows inside the frame. A short terminal drops the bottom
	// rule, then the top rule, the to row and the from row, then the key row
	// and the title, so the body keeps at least one row as long as it can.
	showFrom, showTo, ruleTop, ruleBottom, showKey, showTitle bool
}

// previewColumnGap separates D's two body columns.
const previewColumnGap = 4

// previewGeom computes D's frame for m's terminal size: left 8 / 2 / 0 and
// width W−16 / W−4 / W by width tier (≥ 120, 60–119, < 60); top 3 / 2 / 0
// and height H−6 / H−3 / H by height (≥ 30, 20–29, < 20). Two columns from
// an inner width of 100: L = round(0.6·(iw−4)), R = iw−4−L.
func previewGeom(m Model) previewGeometry {
	w, h := m.width, m.height
	g := previewGeometry{width: w, height: h}
	switch {
	case w >= 120:
		g.left, g.width = 8, w-16
	case w >= 60:
		g.left, g.width = 2, w-4
	}
	switch {
	case h >= 30:
		g.top, g.height = 3, h-6
	case h >= 20:
		g.top, g.height = 2, h-3
	}
	if m.commandActive && g.top+g.height > h-1 {
		// Below 20 rows D covers the last row; while the `:` prompt is open
		// D gives that row back, so the prompt stays readable.
		g.height = h - 1 - g.top
	}
	g.width, g.height = max(g.width, 0), max(g.height, 0)
	g.inner = max(g.width-4, 0)
	if g.height < 2 || g.width < 5 {
		g.height = 0
		return g
	}

	g.showTitle, g.showFrom, g.showTo, g.ruleTop, g.ruleBottom, g.showKey = true, true, true, true, true, true
	interior := g.height - 2
	fixed := 6
	for _, drop := range []*bool{&g.ruleBottom, &g.ruleTop, &g.showTo, &g.showFrom} {
		if fixed+1 <= interior {
			break
		}
		*drop = false
		fixed--
	}
	if fixed > interior {
		g.showKey = false
		fixed--
	}
	if fixed > interior {
		g.showTitle = false
		fixed--
	}
	g.bodyRows = max(interior-fixed, 0)

	if g.inner >= 100 {
		g.two = true
		g.leftW = int(math.Round(0.6 * float64(g.inner-previewColumnGap)))
		g.rightW = g.inner - previewColumnGap - g.leftW
	} else {
		g.leftW = g.inner
	}
	return g
}

// composeGeometry is W's layout for the terminal size, the fields shown and
// the AI block's state.
type composeGeometry struct {
	blankTop, rule, blankAfterRule, blankAboveKeys bool

	fields      []composeFieldRow
	editor      int // body rows
	aiRows      int // 0, 1 (collapsed) or aiBlockRowsFull
	aiCollapsed bool
	textW       int // the body's wrap width
	valueW      int // a field value's width
}

func (g composeGeometry) fixedRows() int {
	n := len(g.fields) + g.aiRows
	for _, on := range []bool{g.blankTop, g.rule, g.blankAfterRule, g.blankAboveKeys} {
		if on {
			n++
		}
	}
	return n
}

// composeGeom lays W out: the header, a blank row, the field rows, the
// rule, a blank row, the editor, the AI block, a blank row and the key line.
// An inserted draft's block folds to one row when the editor would get fewer
// than aiCollapseBelow rows; on low terminals spacing and the files and rule
// rows go, in that order, while the editor has fewer than composeMinEditor.
func composeGeom(m Model) composeGeometry {
	w, h := m.width, m.height
	g := composeGeometry{blankTop: true, rule: true, blankAfterRule: true, blankAboveKeys: true}
	g.fields = []composeFieldRow{rowTo, rowCc}
	if m.activeDraft != nil && len(trimRecipients(m.activeDraft.Bcc)) > 0 {
		g.fields = append(g.fields, rowBcc)
	}
	g.fields = append(g.fields, rowSubject, rowFiles)
	if m.state == stateCompose && m.aiBlock != aiHidden {
		g.aiRows = aiBlockRowsFull
	}
	editor := func() int { return h - headerRows - 1 - g.fixedRows() }
	if (m.aiBlock == aiDone || m.aiBlock == aiFailed) && g.aiRows > 0 && editor() < aiCollapseBelow {
		g.aiRows, g.aiCollapsed = 1, true
	}
	drops := []func(){
		func() { g.blankAboveKeys = false },
		func() { g.blankAfterRule = false },
		func() { g.blankTop = false },
		func() {
			if last := len(g.fields) - 1; last >= 0 && g.fields[last] == rowFiles {
				g.fields = g.fields[:last]
			}
		},
		func() { g.rule = false },
		func() {
			if g.aiRows > 1 {
				g.aiRows, g.aiCollapsed = 1, true
			}
		},
	}
	for _, drop := range drops {
		if editor() >= composeMinEditor {
			break
		}
		drop()
	}
	g.editor = max(editor(), 0)
	g.textW = max(min(composeTextMax, w-5), 1)
	g.valueW = max(w-composeValueCol-2, 1)
	return g
}

// clampInt bounds value to [minValue, maxValue].
func clampInt(value, minValue, maxValue int) int {
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}
