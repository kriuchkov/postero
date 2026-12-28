package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// composeRows renders m and returns its plain rows.
func composeRows(t *testing.T, m Model) []string {
	t.Helper()
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	require.Len(t, rows, m.height)
	return rows
}

// composeRowWith is the first plain row that starts with prefix.
func composeRowWith(rows []string, prefix string) string {
	for _, row := range rows {
		if strings.HasPrefix(row, prefix) {
			return row
		}
	}
	return ""
}

func TestComposeCcFieldEditableAndSynced(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), knownAddresses: []string{
		"Anna Petrova <anna@example.com>", "Andrew <andrew@example.com>",
	}}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.state = stateList
	m = updateModel(t, m, keyRune('c'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	require.Equal(t, focusCc, m.focusIndex, "tab reaches cc after to")
	m = updateModel(t, m, keyRune('i'))
	require.True(t, m.composeEditing)
	require.True(t, m.ccInput.Focused())

	m = typeString(t, m, "an")
	rows := composeRows(t, m)
	cc := composeRowWith(rows, glyphBar+"  cc")
	require.NotEmpty(t, cc, "the focused cc row has the bar: %q", rows)
	assert.True(t, strings.HasSuffix(cc, "tab Anna Petrova <anna@example.com> · Andrew <andrew@example.com>  "),
		"completions are right-aligned on the cc row, ending at col W-3: %q", cc)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "Anna Petrova <anna@example.com>, ", m.ccInput.Value(), "tab completes cc")
	assert.Equal(t, []string{"Anna Petrova <anna@example.com>"}, m.activeDraft.Cc, "cc is synced into the draft")
	assert.Empty(t, m.activeDraft.To)

	m = typeString(t, m, "bob@example.com")
	assert.Equal(t, []string{"Anna Petrova <anna@example.com>", "bob@example.com"}, m.activeDraft.Cc)

	// An address on the cc line is not offered for to again.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, keyRune('k'))
	require.Equal(t, focusTo, m.focusIndex)
	m = updateModel(t, m, keyRune('i'))
	m = typeString(t, m, "an")
	assert.Equal(t, []string{"Andrew <andrew@example.com>"}, m.recipientSuggestions())
}

func TestComposeFilesRowSkippedByFocus(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 30
	m.state = stateList
	m = updateModel(t, m, keyRune('c'))

	seen := map[int]bool{}
	for range 2 * len(composeFocusOrder) {
		seen[m.focusIndex] = true
		files := composeRowWith(composeRows(t, m), "   files    ")
		assert.Equal(t, "   files    "+glyphDash+"   :attach adds a file", strings.TrimRight(files, " "),
			"files is a read-only row, never focused; it says how to add one")
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	}
	assert.Len(t, seen, len(composeFocusOrder), "tab visits account, to, cc, subject and body only")

	// A bcc row shows only when Bcc is set.
	bcc := composeRowWith(composeRows(t, m), "   bcc")
	assert.Empty(t, bcc)
	m.activeDraft.Bcc = []string{"hidden@example.com"}
	bcc = composeRowWith(composeRows(t, m), "   bcc")
	assert.Contains(t, bcc, "hidden@example.com")
}

func TestComposeReturnsToReaderAfterReply(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.state = stateList
	m.listCursor = 1
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateContent, m.state)

	m = updateModel(t, m, keyRune('r'))
	require.Equal(t, stateCompose, m.state)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc}) // leave writing mode
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateContent, m.state, "esc returns to R where the reply was opened (D42)")
	assert.Equal(t, "msg-2", m.currentMessageID())
	require.NotNil(t, cmd)
	m = updateModel(t, m, cmd())
	assert.Equal(t, "msg-2", m.currentMessageID(), "the reload keeps the message")

	// ctrl+o saves and returns there too; from the list it returns to the list.
	m = updateModel(t, m, keyRune('r'))
	m = typeString(t, m, "Thanks")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})
	assert.Equal(t, stateContent, m.state)
	assert.Equal(t, "Draft saved", m.statusMessage)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateList, m.state)
	m = updateModel(t, m, keyRune('r'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, m.state)
}

func TestComposeLayoutSizesStoredTextarea(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m.state = stateList
	m = updateModel(t, m, keyRune('r'))

	g := composeGeom(m)
	assert.Equal(t, 100, m.bodyInput.Width(), "the stored textarea wraps at the drawn width, not 40")
	assert.Equal(t, g.editor, m.bodyInput.Height(), "and is as tall as the editor")
	assert.Empty(t, m.bodyInput.Prompt)
	assert.Equal(t, g.valueW-1, m.toInput.Width)

	m = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
	assert.Equal(t, 75, m.bodyInput.Width(), "a resize lays compose out again")
	assert.Equal(t, composeGeom(m).editor, m.bodyInput.Height())

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, keyRune('A'))
	assert.Equal(t, composeGeom(m).editor, m.bodyInput.Height(), "the AI block takes rows from the editor")
}

// classifyComposeRows is classifyComposeRowsWith without a wrap cache.
func classifyComposeRows(lines []string, width, boundary int) []composeRow {
	return classifyComposeRowsWith(nil, lines, width, boundary)
}

// composeCursorRow is composeCursorRowWith without a wrap cache.
func composeCursorRow(lines []string, width, line, rowOffset int) int {
	return composeCursorRowWith(nil, lines, width, line, rowOffset)
}

func TestClassifyComposeRows(t *testing.T) {
	long := strings.Repeat("word ", 9) + "end" // 48 cells: three rows at 20
	cases := []struct {
		name      string
		lines     []string
		width     int
		boundary  int
		wantRows  int
		wantQuote []bool
		wantGap   []bool
	}{
		{
			name: "no quote", lines: []string{"Hello", "", "-- ", "Anna"}, width: 20, boundary: -1,
			wantRows: 4, wantQuote: []bool{false, false, false, false},
		},
		{
			name: "long wrapped line at the boundary", lines: []string{"Hi", "", long, "> quoted"}, width: 20, boundary: 2,
			wantRows: 6, wantQuote: []bool{false, false, true, true, true, true},
		},
		{
			name: "long user line before the quote", lines: []string{long, "On Tue, Anna wrote:", "> x"}, width: 20, boundary: 1,
			wantRows: 5, wantQuote: []bool{false, false, false, true, true},
		},
		{
			name: "blank separator above the quote", lines: []string{"Hi", "", "-- ", "Anna", "", "", "On Tue, Anna wrote:", "> x"},
			width: 20, boundary: 6, wantRows: 8,
			wantQuote: []bool{false, false, false, false, false, false, true, true},
			wantGap:   []bool{false, false, false, false, true, true, false, false},
		},
		{
			name: "no gap without a quote", lines: []string{"Hi", "", ""}, width: 20, boundary: -1,
			wantRows: 3, wantQuote: []bool{false, false, false}, wantGap: []bool{false, false, false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := classifyComposeRows(tc.lines, tc.width, tc.boundary)
			require.Len(t, rows, tc.wantRows)
			for index, row := range rows {
				assert.Equal(t, tc.wantQuote[index], row.quote, "row %d %q", index, string(row.runes))
				if tc.wantGap != nil {
					assert.Equal(t, tc.wantGap[index], row.gap, "row %d %q: gap", index, string(row.runes))
				}
				assert.LessOrEqual(t, ansi.StringWidth(string(row.runes)), tc.width, "row %d", index)
			}
		})
	}

	// The rows break exactly where the textarea moves its cursor.
	m := testModel()
	m.bodyInput.Prompt = ""
	m.bodyInput.SetWidth(20)
	m.bodyInput.SetValue("Hi\n\n" + long + "\n> quoted")
	lines := strings.Split(m.bodyInput.Value(), "\n")
	rows := classifyComposeRows(lines, m.bodyInput.Width(), 2)
	assert.Equal(t, len(rows)-1, composeCursorRow(lines, m.bodyInput.Width(), m.bodyInput.Line(), m.bodyInput.LineInfo().RowOffset),
		"the cursor at the end is on the last row")
	m.bodyInput.CursorUp()
	require.Equal(t, 2, m.bodyInput.Line(), "up once: the long line")
	offset := m.bodyInput.LineInfo().RowOffset
	assert.Less(t, offset, 3, "the long line is three rows")
	assert.Equal(t, 2+offset, composeCursorRow(lines, m.bodyInput.Width(), m.bodyInput.Line(), offset),
		"two rows above it (Hi and the blank line), then the row inside it")

	// Every row of a wrapped quoted line carries the quote marker; only the
	// first row has it in the value.
	quoted := classifyComposeRows([]string{"Hi", "", ">> " + long}, 20, 2)
	require.Greater(t, len(quoted), 3)
	assert.Empty(t, quoted[2].marker, "the first row has its own >>")
	for _, row := range quoted[3:] {
		assert.Equal(t, ">> ", row.marker)
	}
	assert.Equal(t, "> ", quoteMarker("> x"))
	assert.Equal(t, "> > ", quoteMarker("> > x"))
	assert.Empty(t, quoteMarker("On Tue, Anna wrote:"))

	// Both scrolled cases keep the cursor row on screen.
	assert.Equal(t, 0, composeWindowOffset(0, 2, 5, 20), "cursor inside the window: no scroll")
	assert.Equal(t, 6, composeWindowOffset(0, 10, 5, 20), "cursor below: scroll down to it")
	assert.Equal(t, 3, composeWindowOffset(8, 3, 5, 20), "cursor above: scroll up to it")
	assert.Equal(t, 0, composeWindowOffset(7, 2, 5, 4), "a short body never leaves blank rows on top")
}

func TestComposeDraftSavedOnlyWhenCleanAndPersisted(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-7"}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.now = func() time.Time { return time.Date(2026, 11, 10, 14, 23, 0, 0, time.Local) }
	m.state = stateList
	m = updateModel(t, m, keyRune('c'))
	assert.NotContains(t, composeRows(t, m)[1], "draft saved", "a new draft was never stored")

	m = updateModel(t, m, keyRune(':'))
	m.searchInput.SetValue("w")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, "draft-7", m.activeDraft.ID)
	ruler := composeRows(t, m)[1]
	assert.True(t, strings.HasSuffix(ruler, " draft saved 14:23 ──"), "the ruler names the save: %q", ruler)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	m = updateModel(t, m, keyRune('i'))
	m = typeString(t, m, "x")
	assert.NotContains(t, composeRows(t, m)[1], "draft saved", "unsaved changes hide it")

	// A reopened draft shows the draft's own date.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m.enterComposeState(&models.Message{ID: "draft-1", AccountID: "personal", Subject: "Hi",
		Date: time.Date(2026, 11, 9, 9, 5, 0, 0, time.Local)}, focusTo)
	assert.Contains(t, composeRows(t, m)[1], " draft saved 09:05 ")

	// The main way back into a draft: enter on its row in Drafts.
	stored := &models.Message{ID: "draft-1", AccountID: "personal", Subject: "Hi", IsDraft: true,
		Labels: []string{"draft"}, Date: time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local)}
	m = testModelWithService(&messageServiceStub{inbox: []*models.Message{stored}})
	m.width, m.height = 120, 30
	m.now = func() time.Time { return time.Date(2026, 11, 10, 14, 23, 0, 0, time.Local) }
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateCompose, m.state, "enter on a draft opens W")
	assert.Contains(t, composeRows(t, m)[1], " draft saved 12:00 ", "the draft's own date, reached through enter")
}

func TestComposeHeaderLabels(t *testing.T) {
	for title, label := range map[string]string{
		"Reply": "Reply", "AI Reply": "Reply", "Reply all": "Reply all", "AI Reply all": "Reply all",
		"Forward": "Forward", "Draft": "Draft", "Composer": "Compose", "AI Compose": "Compose", "": "Compose",
	} {
		m := testModel()
		m.width, m.height = 120, 30
		m.enterComposeState(&models.Message{AccountID: "work", Subject: "Hi"}, focusTo)
		m.setComposeTitle(title)
		rows := composeRows(t, m)
		assert.True(t, strings.HasPrefix(rows[0], " postero    "+label+" "), "%q → %q: %q", title, label, rows[0])
		assert.True(t, strings.HasSuffix(rows[0], "from work <work@example.com> ▾ "), rows[0])
		assert.True(t, strings.HasPrefix(rows[1], strings.Repeat(glyphRuleThin, brandBlock)+strings.Repeat(glyphRuleThick, len(label)+2)+glyphRuleThin),
			"the label is underlined: %q", rows[1])
	}
}

func TestComposeKeyLinePerModeAndField(t *testing.T) {
	reply := func() Model {
		m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
		m.assistant = &draftAssistantStub{}
		m.width, m.height = 160, 36
		m.state = stateList
		return updateModel(t, m, keyRune('r'))
	}
	keys := func(m Model) string {
		m.clearStatus()
		return strings.TrimRight(lastRow(ansi.Strip(m.View())), " ")
	}

	m := reply()
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   esc normal", keys(m), "writing in the body")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   tab next field   i edit field   A ai reply   esc close", keys(m), "normal mode")

	m = updateModel(t, m, keyRune('k'))
	m = updateModel(t, m, keyRune('i'))
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   enter next field   esc normal", keys(m), "writing in a field")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, keyRune('g'))
	m = updateModel(t, m, keyRune('g'))
	require.Equal(t, focusAccount, m.focusIndex)
	assert.Equal(t, " h/l account   tab next field   ctrl+x send   ctrl+o save draft   esc close", keys(m), "the account selector")

	m = updateModel(t, m, keyRune('A'))
	assert.Equal(t, " enter generate   esc cancel", keys(m), "the AI request")
	m.aiPromptInput.SetValue("ok")
	m, _ = updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m.focusIndex = focusBody
	assert.True(t, strings.HasPrefix(keys(m), " ctrl+x send   ctrl+o save draft   tab next field   i edit field   esc cancel   "),
		"while generating: no A, esc cancels: %q", keys(m))
	assert.True(t, strings.HasSuffix(keys(m), " AI reply"), "the spinner names the request: %q", keys(m))
	m.aiBlock = aiDone
	assert.Contains(t, keys(m), "A ai reply   esc close", "an inserted draft: the key line keeps the board's esc close (spec-rw §4.14)")
	assert.NotContains(t, keys(m), "esc hide", "esc hide lives in the block's title only")

	// A new message and a forward have no A (D43).
	n := testModel()
	n.width, n.height = 160, 36
	n.state = stateList
	n = updateModel(t, n, keyRune('f'))
	n = updateModel(t, n, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   tab next field   i edit field   esc close", keys(n))
	n = updateModel(t, n, keyRune('A'))
	assert.Equal(t, aiHidden, n.aiBlock, "A does nothing in a forward")
}

func TestComposeKeyLineDropOrder(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.assistant = &draftAssistantStub{}
	m.width, m.height = 160, 36
	m.state = stateList
	m = updateModel(t, m, keyRune('r'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m.setOK("Draft saved")

	full := " ctrl+x send   ctrl+o save draft   tab next field   i edit field   A ai reply   esc close"
	steps := []struct {
		width int
		keys  string
	}{
		{width: 160, keys: full},
		{width: 100, keys: " ctrl+x send   ctrl+o save draft   tab next field   A ai reply   esc close"},
		{width: 86, keys: " ctrl+x send   ctrl+o save draft   A ai reply   esc close"},
		{width: 70, keys: " ctrl+x send   ctrl+o save draft   esc close"},
		{width: 50, keys: " ctrl+x send   esc close"},
	}
	for _, step := range steps {
		m.width = step.width
		row := lastRow(ansi.Strip(m.View()))
		assert.Equal(t, step.width, ansi.StringWidth(row))
		assert.True(t, strings.HasPrefix(row, step.keys+"   "), "%d: %q", step.width, row)
		assert.True(t, strings.HasSuffix(row, "✓ Draft saved "), "%d: the status stays: %q", step.width, row)
		if step.keys != full {
			assert.NotContains(t, row, "i edit field", "%d: i goes first", step.width)
		}
	}
}

// TestComposeHintGivesWayAtNarrowWidths: at 40 columns the completion hint
// is cut with `…` (or left out) so the label and the typed text stay.
func TestComposeHintGivesWayAtNarrowWidths(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), knownAddresses: []string{"Anna Petrova <anna@example.com>"}}
	for _, width := range []int{40, 30} {
		m := testModelWithService(service)
		m.width, m.height = width, 20
		m.enterComposeState(&models.Message{AccountID: "personal", To: []string{}}, focusTo)
		m.composeEditing = false
		m = updateModel(t, m, keyRune('i'))
		m = typeString(t, m, "an")
		require.NotEmpty(t, m.recipientSuggestions())
		row := composeRowWith(composeRows(t, m), "▌  to")
		require.NotEmpty(t, row, "%d: the to label stays", width)
		assert.Contains(t, row, "an", "%d: the typed text stays: %q", width, row)
		assert.LessOrEqual(t, lipgloss.Width(row), width)
		if strings.Contains(row, "tab ") {
			assert.Contains(t, row, "…", "%d: a hint that does not fit is cut with …: %q", width, row)
		}
	}
}

// TestComposeLongToLineWithHintKeepsCursorVisible types a to line longer
// than the row while completions show: the text being typed and the cursor
// stay in view, a 2-cell gap on the surface comes before the right-aligned
// hint, and the stored input is as wide as the value drawn.
func TestComposeLongToLineWithHintKeepsCursorVisible(t *testing.T) {
	forceColorProfile(t)
	service := &messageServiceStub{inbox: sampleMessages(), knownAddresses: []string{
		"Anna Petrova <anna@example.com>", "Andrew <andrew@example.com>",
	}}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{}}, focusTo)
	m.composeEditing = false
	m = updateModel(t, m, keyRune('i'))
	typed := "boris.longname@example.org, carol.longname@example.org, dmitry@example.org, an"
	for _, r := range typed {
		m = updateModel(t, m, keyRune(r))
	}
	require.NotEmpty(t, m.recipientSuggestions())

	row := composeRowWith(composeRows(t, m), "▌  to")
	require.NotEmpty(t, row)
	assert.Equal(t, 120, lipgloss.Width(row))
	hint := "tab Anna Petrova <anna@example.com> · Andrew <andrew@example.com>"
	assert.True(t, strings.HasSuffix(row, hint+"  "), "the hint ends at col 117: %q", row)
	before := strings.TrimSuffix(row, hint+"  ")
	assert.True(t, strings.HasSuffix(before, "  "), "a 2-cell gap before the hint: %q", row)
	assert.Contains(t, before, "dmitry@example.org, an", "the text being typed stays in view: %q", row)

	valueRoom := composeValueRoom(max(m.width-composeValueCol-2, 1), hint)
	assert.Equal(t, valueRoom-1, m.toInput.Width, "the stored input is as wide as the value drawn")

	// The whole focused row, gap included, is on the surface (spec-rw §3.3).
	m.toInput.Cursor.SetMode(cursor.CursorHide)
	surface := bgParam(t, m.styles.Palette.Surface)
	for line := range strings.SplitSeq(m.View(), "\n") {
		if strings.HasPrefix(ansi.Strip(line), "▌  to") {
			assertEveryCellHasBackground(t, line, surface, m.width)
		}
	}

	// Once the hint goes, the input widens back and still shows the end.
	m = updateModel(t, m, keyRune('x'))
	require.Empty(t, m.recipientSuggestions())
	assert.Equal(t, max(m.width-composeValueCol-2, 1)-1, m.toInput.Width)
	row = composeRowWith(composeRows(t, m), "▌  to")
	assert.Contains(t, row, "dmitry@example.org, anx", "the end of the line stays in view: %q", row)
}

// TestComposeRowTextSanitizesEveryRow: width-unsafe runes are replaced on
// every row, even when the replacements keep the rune count, and the cursor
// block lands on the rune the textarea's cursor is on.
func TestComposeRowTextSanitizesEveryRow(t *testing.T) {
	m := testModel()
	style := lipgloss.NewStyle()
	row := []rune("plain \u2714\ufe0f and \u26a0\ufe0f")
	want := sanitizeCellText(string(row))
	require.NotEqual(t, want, string(row), "the sample has width-unsafe runes")
	assert.Equal(t, want, ansi.Strip(composeRowText(row, style, -1, m.styles.Palette)))

	// The cursor on the `a` of "and": everything before it is sanitized on
	// its own, so the block is drawn on that `a`.
	at := strings.Index(string(row), "and")
	cursor := len([]rune(string(row)[:at]))
	drawn := composeRowText(row, style, cursor, m.styles.Palette)
	assert.Equal(t, want, ansi.Strip(drawn))
	before := sanitizeCellText(string(row[:cursor]))
	assert.Equal(t, "and", ansi.Strip(drawn)[len(before):len(before)+3])
}

// TestComposeDeepQuoteHidesNoText: a continuation row of a `> > ` or `>> `
// quoted line carries a marker that fits the spare cells right of the wrap
// width, so no body text is cut off the row at narrow widths (FR1-R1).
func TestComposeDeepQuoteHidesNoText(t *testing.T) {
	// Unique tokens of varied width, so rows end at many columns, plus one
	// word longer than any row, which the textarea breaks hard.
	tokens := make([]string, 0, 60)
	for index := range 60 {
		tokens = append(tokens, fmt.Sprintf("%d%s", index, strings.Repeat("ж", index%7)))
	}
	long := strings.Join(tokens, " ")
	value := "Hi\n\nOn Tue, Anna wrote:\n> > " + long + "\n>> " + long + " " + strings.Repeat("ю", 130) + " конец"
	for width := 40; width <= 120; width++ {
		m := testModel()
		m.width, m.height = width, 30
		m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"anna@example.com"}}, focusBody)
		m.bodyInput.SetValue(value)
		m.layoutCompose()
		g := composeGeom(m)
		g.editor = 400
		seen := map[string]int{}
		var broken strings.Builder
		inQuote, quoted := false, 0
		for _, line := range composeBodyLines(m, g, m.width) {
			plain := ansi.Strip(line)
			require.LessOrEqual(t, lipgloss.Width(plain), width, "%d: %q", width, plain)
			for field := range strings.FieldsSeq(plain) {
				seen[field]++
				if strings.Trim(field, "ю") == "" {
					broken.WriteString(field)
				}
			}
			if inQuote && strings.TrimSpace(plain) != "" {
				quoted++
				assert.True(t, strings.HasPrefix(plain, "   >"), "%d: a quoted row carries a marker: %q", width, plain)
			}
			inQuote = inQuote || strings.Contains(plain, "wrote:")
		}
		assert.Greater(t, quoted, 4, "%d: the quote wraps", width)
		for _, token := range tokens {
			assert.Equal(t, 2, seen[token], "%d: %q is on screen in both quoted lines", width, token)
		}
		assert.Equal(t, strings.Repeat("ю", 130), broken.String(), "%d: the hard-broken word is whole", width)
		assert.Equal(t, 1, seen["конец"], "%d: the last word stays", width)
	}
	assert.Equal(t, "> ", fitQuoteMarker("> > ", 2))
	assert.Equal(t, ">> ", fitQuoteMarker(">> ", 3))
	assert.Equal(t, ">> ", fitQuoteMarker(">>> ", 3))
	assert.Equal(t, ">", fitQuoteMarker(">> ", 1))
	assert.Empty(t, fitQuoteMarker(">> ", 0))
}
