package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// forceColorProfile makes lipgloss emit ANSI colour codes deterministically so
// the tests can inspect the rendered background. It is not parallel-safe (global
// renderer state), so callers must not use t.Parallel.
func forceColorProfile(t *testing.T) {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
}

// bgParam renders a probe with color as its background under the current
// colour profile and returns the SGR background parameter lipgloss emits for
// it ("48;5;235" under ANSI256, "48;2;35;38;54" under true colour), so escape
// asserts never depend on how a palette value is spelled.
func bgParam(t *testing.T, color lipgloss.TerminalColor) string {
	t.Helper()
	probe := lipgloss.NewStyle().Background(color).Render("x")
	start := strings.Index(probe, "\x1b[")
	require.GreaterOrEqual(t, start, 0, "probe has no escape: %q", probe)
	end := strings.Index(probe[start:], "m")
	require.Positive(t, end, "probe escape is not terminated: %q", probe)
	params := strings.Split(probe[start+2:start+end], ";")
	for i, param := range params {
		if param != "48" || i+1 >= len(params) {
			continue
		}
		switch params[i+1] {
		case "5":
			require.Less(t, i+2, len(params))
			return strings.Join(params[i:i+3], ";")
		case "2":
			require.Less(t, i+4, len(params))
			return strings.Join(params[i:i+5], ";")
		}
	}
	t.Fatalf("probe %q has no background parameter", probe)
	return ""
}

func cardMessage() *models.Message {
	return &models.Message{
		ID:      "card-1",
		From:    "Alexander Morgan <am@example.com>",
		Subject: "test subject",
		Body:    "hello world preview text",
		Date:    time.Date(2026, 7, 31, 21, 19, 0, 0, time.UTC),
		Labels:  []string{"inbox"},
		IsRead:  true,
	}
}

// rowAt renders msg as a list row of width w in the given cursor mode, with
// the account column of m.
func rowAt(m Model, msg *models.Message, w int, mode listCursorMode) string {
	return renderMessageRow(m, msg, listRowColumns(m, w), mode)
}

// TestSelectedCardHasSolidBackgroundOnEveryRow guards the regression where the
// selected row's fill was broken up by ANSI resets, leaving gaps that let the
// terminal background show through — including a transparent sliver at the
// accent bar. A row is one line now: every visible cell, the ▌ cell and the
// padding included, must carry the surface background.
func TestSelectedCardHasSolidBackgroundOnEveryRow(t *testing.T) {
	forceColorProfile(t)
	m := testModel()
	surface := bgParam(t, m.styles.Palette.Surface)

	for _, w := range []int{160, 110, 80, 44} {
		rendered := rowAt(m, cardMessage(), w, listCursorActive)
		require.NotContains(t, rendered, "\n", "a row is one line (w=%d)", w)
		assert.Equal(t, w, lipgloss.Width(rendered), "the row fills the width (w=%d)", w)
		assertEveryCellHasBackground(t, rendered, surface, w)
		assert.Contains(t, rendered, surface+"m▌", "the ▌ cell carries the surface background (w=%d)", w)
	}

	// An unselected row has no fill at all.
	unselected := rowAt(m, cardMessage(), 160, listCursorNone)
	assert.NotContains(t, unselected, surface, "unselected row must not be filled")
}

// assertEveryCellHasBackground walks a rendered line and requires that every
// visible cell is drawn while the background parameter bg is set.
func assertEveryCellHasBackground(t *testing.T, line, bg string, w int) {
	t.Helper()
	sgr := regexp.MustCompile(`^\x1b\[([0-9;]*)m`)
	active := false
	cells := 0
	for i := 0; i < len(line); {
		if loc := sgr.FindStringSubmatchIndex(line[i:]); loc != nil {
			params := line[i+loc[2] : i+loc[3]]
			switch {
			case params == "" || params == "0":
				active = false
			case strings.Contains(params, bg):
				active = true
			}
			i += loc[1]
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if !active {
			t.Errorf("w=%d: cell %d (%q) has no surface background\n  %q", w, cells, r, line)
			return
		}
		cells++
		i += size
	}
}

// TestSelectedCardKeepsSenderAndDateOnOneLine guards the "date поехало"
// regression: the sender and the date share the row, the date is the list's
// format (D22) and right-aligned with a trailing space.
func TestSelectedCardKeepsSenderAndDateOnOneLine(t *testing.T) {
	m := testModel()
	m.now = func() time.Time { return time.Date(2026, 8, 3, 9, 0, 0, 0, time.UTC) }

	for _, w := range []int{160, 100, 60} {
		row := ansi.Strip(rowAt(m, cardMessage(), w, listCursorActive))
		assert.True(t, strings.HasPrefix(row, "▌  Alexander Mor"), "w=%d: the sender starts the row: %q", w, row)
		assert.True(t, strings.HasSuffix(row, "31 Jul "), "w=%d: the date ends the row: %q", w, row)
		assert.Equal(t, w, lipgloss.Width(row))
	}
}

// TestCardHeightStableAcrossStateAndSelection guards the layout jump the user
// saw when reading a message or moving the cursor: a row is one line of the
// full width in every state.
func TestCardHeightStableAcrossStateAndSelection(t *testing.T) {
	m := testModel()

	read := cardMessage()
	read.IsRead = true
	unread := cardMessage()
	unread.IsRead = false

	for _, msg := range []*models.Message{read, unread} {
		for _, mode := range []listCursorMode{listCursorNone, listCursorActive, listCursorVisual} {
			row := rowAt(m, msg, 120, mode)
			assert.Equal(t, 1, lipgloss.Height(row))
			assert.Equal(t, 120, lipgloss.Width(row))
		}
	}
}

func TestUnreadDotShownOnlyForUnread(t *testing.T) {
	m := testModel()

	unread := cardMessage()
	unread.IsRead = false
	read := cardMessage()
	read.IsRead = true

	assert.Contains(t, ansi.Strip(rowAt(m, unread, 120, listCursorNone)), "●", "unread messages show a dot")
	assert.NotContains(t, ansi.Strip(rowAt(m, read, 120, listCursorNone)), "●", "read messages have no dot")
}

// TestCardHasNoInterCardMargin: rows are one line each, and within a section
// message rows follow each other with no blank row between them.
func TestCardHasNoInterCardMargin(t *testing.T) {
	m := testModel()
	day := cardMessage().Date
	m.messages = []*models.Message{
		{ID: "a", From: "a@example.com", Subject: "A", Body: "B", Date: day, IsRead: true},
		{ID: "b", From: "b@example.com", Subject: "B", Body: "B", Date: day.Add(-time.Hour), IsRead: true},
		{ID: "c", From: "me@example.com", To: []string{"c@example.com"}, Subject: "C", Body: "B", Date: day.Add(-2 * time.Hour), IsRead: true, IsDraft: true},
	}
	lines := strings.Split(ansi.Strip(renderList(m, 120, 10)), "\n")
	at := func(token string) int {
		for i, line := range lines {
			if strings.Contains(line, token) {
				return i
			}
		}
		return -1
	}
	first := at("a@example.com")
	require.Positive(t, first)
	assert.Equal(t, first+1, at("b@example.com"))
	assert.Equal(t, first+2, at("c@example.com"), "a draft row is one row too")
}

// TestCardShowsAccountTagInMixedList: with several accounts and no account
// scope, each row names its owner in the account column (≥ 100 columns);
// scoping to one account, having a single account, or a width below 100
// drops it.
func TestCardShowsAccountTagInMixedList(t *testing.T) {
	m := testModel()
	m.accountNames = []string{"personal", "work"}
	msg := cardMessage()
	msg.AccountID = "work"

	for _, mode := range []listCursorMode{listCursorNone, listCursorActive} {
		assert.Contains(t, ansi.Strip(rowAt(m, msg, 160, mode)), "  work  ", "mixed list names the account (mode %v)", mode)
		assert.Contains(t, ansi.Strip(rowAt(m, msg, 100, mode)), "  work ", "the 4-letter label at 100–119 (mode %v)", mode)
	}
	assert.NotContains(t, ansi.Strip(rowAt(m, msg, 99, listCursorNone)), "work", "no account column below 100")

	m.activeAccountID = "work"
	assert.NotContains(t, ansi.Strip(rowAt(m, msg, 160, listCursorNone)), "work", "an account-scoped list needs no account")

	m.activeAccountID = ""
	m.accountNames = []string{"work"}
	assert.NotContains(t, ansi.Strip(rowAt(m, msg, 160, listCursorNone)), "work", "a single-account list needs no account")
}

// TestCardStripsEmojiVariationSelectors guards the frame-shift bug: VS16/VS15
// make terminals render a glyph wider or narrower than lipgloss measures it, so
// a subject like "🏖️" wraps the row and shifts the whole frame during scroll.
func TestCardStripsEmojiVariationSelectors(t *testing.T) {
	m := testModel()
	msg := cardMessage()
	msg.Subject = "Важное \u2764\ufe0f письмо \U0001F381"
	msg.From = "Отель \U0001F3D6\ufe0f <hotel@example.com>"
	msg.Body = "Пляж \U0001F3D6\ufe0f ждёт \u200d\u200b"

	clean := ansi.Strip(rowAt(m, msg, 160, listCursorNone))
	assert.NotContains(t, clean, "\ufe0f", "variation selectors must be stripped from row text")
	assert.NotContains(t, clean, "\u200d", "zero-width joiners must be stripped from row text")
	assert.NotContains(t, clean, "\u200b", "zero-width spaces must be stripped from row text")
	// Narrow-measured pictographs (❤ U+2764, 🏖 U+1F3D6) render two cells on
	// macOS terminals while measuring one — they must go entirely.
	assert.NotContains(t, clean, "\u2764", "narrow-measured pictographs must be dropped")
	assert.NotContains(t, clean, "\U0001F3D6", "narrow-measured pictographs must be dropped")
	assert.Contains(t, clean, "\U0001F381", "wide-measured emoji are width-stable and survive")
}

// TestSanitizeWidthTextDropsControlRunes: tabs expand to a tab stop and \r
// rewinds the cursor — both corrupt the frame no matter what the width math
// says, so no control rune may survive into rendered text.
func TestSanitizeWidthTextDropsControlRunes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "a bc", sanitizeCellText("a\tb\rc"), "tab becomes a space, carriage return is dropped")
	assert.Equal(t, "one two", sanitizeCellText("one\ntwo"))
	assert.Equal(t, "line1\nline2 x", sanitizeWidthText("line1\r\nline2\tx", true))
	assert.Equal(t, "clean", sanitizeWidthText("clean", true))
}

// TestSanitizeKeepsPredictableSymbols: the width allowlist must not eat glyphs
// that render exactly one cell everywhere — arrows, box drawing and geometric
// shapes are common in real subject lines, and the TUI draws its own frame with
// them.
func TestSanitizeKeepsPredictableSymbols(t *testing.T) {
	t.Parallel()

	for _, keep := range []string{"\u2192", "\u2500", "\u258c", "\u25cf", "\u2264", "\u2116", "\u20bd"} {
		assert.Equal(t, keep, sanitizeCellText(keep), "%q renders one predictable cell and must survive", keep)
	}
	for _, drop := range []string{"\U0001F3D6", "\ufe0f", "\u200d"} {
		assert.Empty(t, sanitizeCellText(drop), "%q has an unpredictable width and must be dropped", drop)
	}
	// Symbols that carry meaning become text instead of vanishing.
	assert.Equal(t, "(!) Внимание", sanitizeCellText("\u26a0\ufe0f Внимание"))
	assert.Equal(t, "<3", sanitizeCellText("\u2764"))
	// Wide-measured emoji stay: measured width and rendered width agree.
	assert.Equal(t, "\U0001F381", sanitizeCellText("\U0001F381"))
}
