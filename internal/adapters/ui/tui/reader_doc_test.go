package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func visibleLines(out string) []string {
	return strings.Split(ansi.Strip(out), "\n")
}

// TestReaderDrawsQuotesListsAndPre guards the block layout: a `> ` mark per
// nesting level, list markers with hanging indents, and preformatted text kept.
func TestReaderDrawsQuotesListsAndPre(t *testing.T) {
	out := renderHTMLBody(`<p>Sure.</p><blockquote><p>Can we meet?</p><blockquote>Send the contract</blockquote></blockquote>
<ol><li>`+strings.Repeat("long item ", 6)+`</li><li>two<ul><li>nested</li></ul></li></ol>
<pre>a    b
  c</pre>`, 30, false)
	lines := visibleLines(out)

	assert.Contains(t, lines, "> Can we meet?")
	assert.Contains(t, lines, "> > Send the contract")
	assert.Contains(t, lines, "1. long item long item long")
	assert.Contains(t, lines, "   item long item long item", "a wrapped item hangs under its text")
	assert.Contains(t, lines, "2. two")
	assert.Contains(t, lines, "   • nested")
	assert.Contains(t, lines, "a    b")
	assert.Contains(t, lines, "  c")
	for i, line := range lines {
		assert.LessOrEqualf(t, lipgloss.Width(line), 30, "line %d overflows: %q", i, line)
	}
}

// TestReaderDrawsDataTables guards table layout: aligned columns when the table
// fits, "Header: value" rows when it does not.
func TestReaderDrawsDataTables(t *testing.T) {
	table := `<table><tr><th>Тариф</th><th>Скидка</th></tr><tr><td>100 ГБ</td><td>20%</td></tr><tr><td>1 ТБ</td><td>50%</td></tr></table>`

	wide := visibleLines(renderHTMLBody(table, 60, false))
	assert.Equal(t, []string{"Тариф  │ Скидка", "───────┼───────", "100 ГБ │ 20%", "1 ТБ   │ 50%"}, wide)

	narrow := visibleLines(renderHTMLBody(table, 12, false))
	assert.Contains(t, strings.Join(narrow, " "), "Тариф: 100 ГБ · Скидка: 20%")
	for i, line := range narrow {
		assert.LessOrEqualf(t, lipgloss.Width(line), 12, "line %d overflows: %q", i, line)
	}
}

// TestReaderDrawsButtonsAndSmallPrint guards the call-to-action chip and the
// faint rendering of small print.
func TestReaderDrawsButtonsAndSmallPrint(t *testing.T) {
	out := renderHTMLBody(`<table><tr><td bgcolor="#fc0"><a href="https://ex.example/r">Зарегистрироваться</a></td></tr></table>
<p><small>ООО «Пример», ОГРН 1</small></p>`, 60, false)

	assert.Contains(t, out, "\x1b[7m Зарегистрироваться \x1b[27m", "a button is a reverse-video chip")
	assert.Contains(t, out, "\x1b[2mООО «Пример», ОГРН 1\x1b[22m", "small print is faint")
	assert.Contains(t, ansi.Strip(out), " Зарегистрироваться  [1]")
}

// TestReaderSaysWhatWasRemoved guards the notice line: filtering is never silent.
func TestReaderSaysWhatWasRemoved(t *testing.T) {
	out := ansi.Strip(renderHTMLBody(`<div style="display:none">pre</div><img src="https://t/p.gif" width="1">
<img src="https://cdn/a.png" alt="A"><img src="cid:x"><p>Body</p>`, 200, false))
	first, _, _ := strings.Cut(out, "\n")
	assert.Equal(t, "1 remote images not loaded · 1 embedded images (B to view) · 1 tracking pixels removed · 1 hidden blocks removed", first)
}

// TestReaderLinesAreSelfContained guards balanceLines: a bold span or link that
// wraps is closed at the end of each line and reopened on the next, so a quote
// mark prefixed to a line cannot pick up — or cut off — the body's styling.
func TestReaderLinesAreSelfContained(t *testing.T) {
	out := renderHTMLBody(`<blockquote><b><a href="https://ex.example/`+strings.Repeat("p", 20)+`">`+
		strings.Repeat("слово ", 20)+`</a></b></blockquote>`, 30, false)

	quoted := 0
	for i, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(ansi.Strip(line), "> ") {
			continue // the link list under the body
		}
		quoted++
		assert.Containsf(t, line, "\x1b[1m", "line %d must reopen bold", i)
		assert.Containsf(t, line, "\x1b]8;id=", "line %d must reopen the link", i)
		assert.Equalf(t, strings.Count(line, "\x1b]8;id="), strings.Count(line, ansi.ResetHyperlink()),
			"line %d must close every link it opens: %q", i, line)
		assert.Equalf(t, strings.Count(line, "\x1b[1m")+strings.Count(line, "\x1b[2m"), strings.Count(line, "\x1b[22m"),
			"line %d must close every weight it opens: %q", i, line)
	}
	require.Greater(t, quoted, 2, "the quoted link must actually wrap")
}

func readerModelWith(t *testing.T, msg *models.Message) Model {
	t.Helper()
	m := testModel()
	m.width, m.height = 120, 40
	m.state = stateContent
	m.messages = []*models.Message{msg}
	m.allMessages = m.messages
	m.listCursor = 0
	m.syncContentViewport(true)
	return m
}

// TestLinkPanelOpensAndCopiesLinks drives the L panel: it lists every link in
// the message, moves with j/k, copies with y and opens with enter.
func TestLinkPanelOpensAndCopiesLinks(t *testing.T) {
	m := readerModelWith(t, &models.Message{
		ID: "links", From: "S <s@example.com>", Subject: "Links", Date: time.Now(),
		HTML: `<p><a href="https://clicks.tracker.example/c/1">promo.example</a> and https://plain.example/x</p>`,
	})
	require.Len(t, m.readerLinks, 2)

	var opened, copied string
	origOpen, origCopy := openExternal, clipboardWriteAll
	openExternal = func(target string) error { opened = target; return nil }
	clipboardWriteAll = func(text string) error { copied = text; return nil }
	t.Cleanup(func() { openExternal, clipboardWriteAll = origOpen, origCopy })

	m = updateModel(t, m, keyRune('L'))
	require.True(t, m.linkPanelActive)
	panel := ansi.Strip(m.View())
	assert.Regexp(t, `LINKS +2 `, panel)
	assert.Contains(t, panel, "promo.example (!)")
	assert.Contains(t, panel, "https://clicks.tracker.example/c/1", "the selected link's full URL is shown before opening")
	assert.Contains(t, panel, "(!) the link text names a different site")
	assertNoHorizontalOverflow(t, "link panel", m.View(), m.width)

	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('y'))
	assert.Equal(t, "https://plain.example/x", copied)

	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.False(t, m.linkPanelActive, "opening a link closes the panel")
	require.NotNil(t, cmd)
	result := cmd()
	assert.Equal(t, "https://plain.example/x", opened)
	assert.Equal(t, externalOpenedMsg{what: "link"}, result)
}

// TestLinkPanelKeysDoNotLeak guards the panel as a modal: keys that mean
// something in the reader (d delete, a archive) do nothing while it is open.
func TestLinkPanelKeysDoNotLeak(t *testing.T) {
	m := readerModelWith(t, &models.Message{
		ID: "modal", From: "S <s@example.com>", Subject: "Links", Date: time.Now(),
		HTML: `<a href="https://ex.example/">Go</a>`,
	})
	m = updateModel(t, m, keyRune('L'))
	m = updateModel(t, m, keyRune('d'))
	m = updateModel(t, m, keyRune('a'))
	assert.True(t, m.linkPanelActive)
	assert.Len(t, m.messages, 1, "no message action may run behind the panel")
	m = updateModel(t, m, keyRune('q'))
	assert.False(t, m.linkPanelActive)
}

// TestSafeViewWritesAPrivateSanitizedPage guards the B view's file: owner-only
// permissions in an owner-only directory, sanitized content with the cid:
// image inlined, and stale pages cleaned up.
func TestSafeViewWritesAPrivateSanitizedPage(t *testing.T) {
	base := t.TempDir()
	orig := userCacheDir
	userCacheDir = func() (string, error) { return base, nil }
	t.Cleanup(func() { userCacheDir = orig })
	now := time.Now()

	dir, err := privateDir("safe-view")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(base, "postero", "safe-view"), dir, "the user's own cache, never a shared temp dir")
	dirInfo, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	stale := filepath.Join(dir, "old-attachment.pdf")
	require.NoError(t, os.WriteFile(stale, []byte("old"), 0o600))
	require.NoError(t, os.Chtimes(stale, now.Add(-2*time.Hour), now.Add(-2*time.Hour)))

	path, err := writeSafeView(models.Message{
		ID: "m1", Subject: "Hello",
		HTML:        `<script>alert(1)</script><img src="cid:logo@x" alt="Logo"><img src="https://t.example/p.png">`,
		Attachments: []*models.Attachment{{ContentID: "logo@x", MimeType: "image/png", Data: []byte("PNG"), Inline: true}},
	}, dir, now)
	require.NoError(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	page, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(page), "<script")
	assert.NotContains(t, string(page), "t.example")
	assert.Contains(t, string(page), "data:image/png;base64,UE5H")

	_, err = os.Stat(stale)
	assert.True(t, os.IsNotExist(err), "files older than an hour are removed, whatever their type")
}

func TestPrivateDirRefusesASymlink(t *testing.T) {
	base := t.TempDir()
	orig := userCacheDir
	userCacheDir = func() (string, error) { return base, nil }
	t.Cleanup(func() { userCacheDir = orig })

	require.NoError(t, os.MkdirAll(filepath.Join(base, "postero"), 0o700))
	elsewhere := t.TempDir()
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(base, "postero", "safe-view")))
	_, err := privateDir("safe-view")
	require.Error(t, err, "a directory planted as a symlink must not receive mail")
}

// TestSafeViewKeyOpensTheBrowser drives B from the reader.
func TestSafeViewKeyOpensTheBrowser(t *testing.T) {
	m := readerModelWith(t, &models.Message{
		ID: "b1", From: "S <s@example.com>", Subject: "Safe", Date: time.Now(), HTML: "<p>hi</p>",
	})
	var opened string
	orig, origCache := openExternal, userCacheDir
	openExternal = func(target string) error { opened = target; return nil }
	cache := t.TempDir()
	userCacheDir = func() (string, error) { return cache, nil }
	t.Cleanup(func() { openExternal, userCacheDir = orig, origCache })

	_, cmd := updateModelWithCmd(t, m, keyRune('B'))
	require.NotNil(t, cmd)
	assert.Equal(t, externalOpenedMsg{what: "safe view"}, cmd())
	assert.True(t, strings.HasSuffix(opened, ".html"))
	t.Cleanup(func() { _ = os.Remove(opened) })
	assert.Equal(t, filepath.Join(cache, "postero", "safe-view"), filepath.Dir(opened))
}
