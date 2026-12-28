package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWindowsUseTheDFrameLanguage: the windows over B, D and R (links,
// files, a prompt, the agent panel) are drawn like D (spec-main §1.4): a
// rounded accent border with no Surface fill, a bold muted heading, and the
// keys of the window on the key line instead of inside it.
func TestWindowsUseTheDFrameLanguage(t *testing.T) {
	forceColorProfile(t)
	m := readerModel(t, 160)
	surface := bgParam(t, m.styles.Palette.Surface)
	accent := lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight).Render(glyphCornerTL)
	accent = accent[:strings.Index(accent, glyphCornerTL)+len(glyphCornerTL)]

	m = updateModel(t, m, keyRune('L'))
	require.True(t, m.linkPanelActive)
	panel := m.renderLinkPanel()
	assert.True(t, strings.HasPrefix(panel, accent), "an accent ╭: %q", panel[:min(len(panel), 40)])
	assert.NotContains(t, panel, surface, "no Surface fill")
	assert.NotContains(t, ansi.Strip(panel), "esc close", "the keys are on the key line")
	assert.Regexp(t, `LINKS +1 `, ansi.Strip(panel))
	assert.True(t, strings.HasPrefix(lastRow(ansi.Strip(m.View())), " j/k move   enter open   y copy   esc close"), lastRow(ansi.Strip(m.View())))

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, keyRune('v'))
	require.True(t, m.attachmentPanelActive)
	assert.NotContains(t, m.renderAttachmentPanel(), surface)
	assert.True(t, strings.HasPrefix(lastRow(ansi.Strip(m.View())), " j/k move   enter open   s save   esc close"))

	// Snooze over B: the key line describes the prompt, not B.
	b, _ := previewModel(t)
	b = updateModel(t, b, keyRune('z'))
	require.NotNil(t, b.choice)
	assert.NotContains(t, b.renderChoice(), surface)
	keys := lastRow(ansi.Strip(b.View()))
	assert.Regexp(t, `^ 1/2/3/4 choose   esc cancel`, keys)
	assert.NotContains(t, keys, "enter read")
}

// TestWindowsStayClosedAtNarrowWidths: at 40 columns every window's frame
// closes on screen (FIN-F2).
func TestWindowsStayClosedAtNarrowWidths(t *testing.T) {
	for _, width := range []int{40, 30} {
		m := readerModel(t, width)
		for _, open := range []tea.KeyMsg{keyRune('L'), keyRune('v'), keyRune('z')} {
			opened := updateModel(t, m, open)
			var box string
			switch {
			case opened.linkPanelActive:
				box = opened.renderLinkPanel()
			case opened.attachmentPanelActive:
				box = opened.renderAttachmentPanel()
			case opened.choice != nil:
				box = opened.renderChoice()
			default:
				t.Fatalf("%d: %s opened nothing", width, open)
			}
			lines := strings.Split(ansi.Strip(box), "\n")
			for i, line := range lines {
				assert.LessOrEqual(t, lipgloss.Width(line), width-2, "%d %s row %d: %q", width, open, i, line)
				last := []rune(line)[len([]rune(line))-1]
				assert.Contains(t, "│╮╯", string(last), "%d %s row %d closes: %q", width, open, i, line)
			}
		}
	}

	// Below 20 rows D covers row H−1: a window over D puts its keys in D's
	// key row, and D keeps its bottom border (FR1-R2).
	for _, size := range [][2]int{{160, 16}, {100, 18}, {60, 19}, {40, 16}} {
		for _, open := range []tea.KeyMsg{keyRune('L'), keyRune('v'), keyRune('z')} {
			m, _ := previewModel(t)
			m.width, m.height = size[0], size[1]
			m = updateModel(t, m, spaceKey)
			require.True(t, m.previewOpen)
			m = updateModel(t, m, open)
			require.True(t, panelLayerActive(m), "%v %s opens a window", size, open)
			rows := strings.Split(ansi.Strip(m.View()), "\n")
			require.Len(t, rows, size[1])
			g := previewGeom(m)
			bottom := ansi.Cut(rows[size[1]-1], g.left, g.left+g.width)
			assert.Regexp(t, `^╰─+╯$`, bottom, "%v %s: D's bottom border stays on row H−1", size, open)
			keyRow := ansi.Cut(rows[size[1]-2], g.left, g.left+g.width)
			assert.Regexp(t, `^│ .*esc (close|cancel).* │$`, keyRow, "%v %s: the window's keys in D's key row", size, open)
			assert.NotContains(t, keyRow, "neighbour", "%v %s: not D's own keys", size, open)
		}
	}
}

// TestHelpSitsOverADimmedBackdrop: like D, the ? window dims the screen
// behind it (D27), and keeps the key line, which describes the help.
func TestHelpSitsOverADimmedBackdrop(t *testing.T) {
	forceColorProfile(t)
	m, _ := previewModel(t)
	before := strings.Split(m.View(), "\n")
	m = updateModel(t, m, keyRune('?'))
	require.True(t, m.helpOpen)
	rows := strings.Split(m.View(), "\n")
	faint := lipgloss.NewStyle().Foreground(m.styles.Palette.Faint).Render("x")
	faintOpen := faint[:strings.Index(faint, "x")]
	for _, i := range []int{0, 4, 5} {
		left := ansi.Truncate(rows[i], 8, "")
		assert.True(t, strings.HasPrefix(left, faintOpen) || strings.TrimSpace(ansi.Strip(left)) == "",
			"row %d left of the window is dimmed: %q", i, left)
		assert.NotEqual(t, ansi.Truncate(before[i], 8, ""), left, "row %d changed", i)
	}
	assert.Contains(t, ansi.Strip(rows[len(rows)-1]), "j/k scroll   esc close")
	assert.NotContains(t, rows[len(rows)-1], faintOpen+" j/k", "the key line keeps its colours")
}
