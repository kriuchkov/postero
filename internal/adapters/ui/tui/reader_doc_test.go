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
	"github.com/kriuchkov/postero/pkg/maildoc"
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
	assert.Equal(t, "1 remote image not loaded · 1 embedded image (B to view) · 1 tracking pixel removed · 1 hidden block removed", first)

	many := ansi.Strip(renderHTMLBody(`<img src="https://cdn/a.png"><img src="https://cdn/b.png"><img src="https://t/p.gif" height="1"><img src="https://t/q.gif" height="1"><p>Body</p>`, 200, false))
	first, _, _ = strings.Cut(many, "\n")
	assert.Equal(t, "2 remote images not loaded · 2 tracking pixels removed", first)
}

// TestReaderLinesAreSelfContained guards balanceLines: a bold span or link that
// wraps is closed at the end of each line and reopened on the next, so a quote
// mark prefixed to a line cannot pick up — or cut off — the body's styling.
// The link sits inside a sentence: a block that is only a link hyperlinks its
// marker alone (TestReaderBlockLinkHyperlinksTheMarker).
func TestReaderLinesAreSelfContained(t *testing.T) {
	out := renderHTMLBody(`<blockquote><b>See <a href="https://ex.example/`+strings.Repeat("p", 20)+`">`+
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

// hyperlinkedText is the visible text of every OSC 8 span in out, in order.
func hyperlinkedText(out string) []string {
	var spans []string
	for _, part := range strings.Split(out, "\x1b]8;id=")[1:] {
		_, rest, _ := strings.Cut(part, "\x07")
		inside, _, _ := strings.Cut(rest, ansi.ResetHyperlink())
		spans = append(spans, ansi.Strip(inside))
	}
	return spans
}

// TestReaderBlockLinkHyperlinksTheMarker guards how a newsletter reads:
// terminals underline hyperlinked text, so a block that is only a link
// hyperlinks its `[n]` alone, while a link inside a sentence and a button
// stay clickable as a whole.
func TestReaderBlockLinkHyperlinksTheMarker(t *testing.T) {
	out := renderHTMLBody(`<p><a href="https://t.example/1">Brand Plus</a></p>
<p>Read <a href="https://ex.example/terms">the terms</a> first.</p>
<table><tr><td bgcolor="#fc0"><a href="https://t.example/2">Renew</a></td></tr></table>`, 60, false)

	assert.Contains(t, ansi.Strip(out), "Brand Plus [1]")
	assert.Equal(t, []string{"[1]", "the terms [2]", " Renew  [3]"}, hyperlinkedText(out)[:3])
}

// TestReaderNumbersLinksByTarget guards the footnotes: every link to one URL
// shares a number, and when one of them names another site the listed link
// carries that text, so the list warns as its marker does.
func TestReaderNumbersLinksByTarget(t *testing.T) {
	view := renderReaderDocument(maildoc.FromHTML(`<p>Pay <a href="https://evil.example/x">here</a> or
<a href="https://evil.example/x">paypal.com</a>, see <a href="https://ex.example/help">help</a>.</p>`), 200, false, readerOpts{})

	visible := ansi.Strip(view.body)
	assert.Contains(t, visible, "here [1]")
	assert.Contains(t, visible, "paypal.com [1 !]")
	assert.Contains(t, visible, "help [2]")
	require.Len(t, view.notes, 2)
	assert.True(t, view.notes[0].misleading, "the list warns about the link that names another site")
	assert.Equal(t, "paypal.com", view.notes[0].label)
}

// TestLinksFoldAHostManyLinksGoTo guards LINKS for a newsletter: three or more
// links to one host are one `[1,3–4,6] host` row where the first stood; a
// misleading link keeps its own warned rows, and U lists every link apart.
func TestLinksFoldAHostManyLinksGoTo(t *testing.T) {
	assert.Equal(t, "1–3,5,7–9", numberRanges([]int{1, 2, 3, 5, 7, 8, 9}))

	msg := &models.Message{ID: "promo", Subject: "Offer", HTML: `<p>Hi</p>
<p><a href="https://click.example/a">One</a></p><p><a href="https://shop.example/">Shop</a></p>
<p><a href="https://click.example/b">Two</a></p><p><a href="https://click.example/c">Three</a></p>
<p><a href="https://click.example/d">bank.example</a></p><p><a href="https://click.example/e">Four</a></p>`}
	m := readerModelWith(t, msg)

	var rows []string
	for _, group := range readerLinkGroups(m, msg, 60) {
		rows = append(rows, ansi.Strip(strings.Join(group, "\n")))
	}
	require.Len(t, rows, 3)
	assert.Equal(t, "[1,3–4,6] click.example", rows[0])
	assert.Equal(t, "[2] shop.example", rows[1])
	assert.Contains(t, rows[2], "[5] bank.example (!)", "a misleading link is never folded")

	m.expandURLs = true
	m.syncContentViewport(true)
	assert.Len(t, readerLinkGroups(m, msg, 60), 6, "with U on every link is listed apart")
}

// TestReaderDropsNewsletterEchoes guards the HTML reader: the subject repeated
// as a headline and a link repeating the line above it are gone.
func TestReaderDropsNewsletterEchoes(t *testing.T) {
	msg := &models.Message{ID: "promo", Subject: "Special price until December 1", HTML: `
<p><a href="https://t.example/1"><img src="https://cdn.example/logo.png" alt="Brand Plus"></a></p>
<p><a href="https://t.example/2">Brand Plus</a></p>
<h2><a href="https://t.example/3">Special price until December 1</a></h2>
<p>Thanks for staying with us.</p>`}
	visible := ansi.Strip(renderReaderDocument(testModel().getFilteredDocument(msg), 80, false, readerOpts{}).body)

	assert.Equal(t, 1, strings.Count(visible, "Brand Plus"))
	assert.NotContains(t, visible, "Special price")
	assert.Contains(t, visible, "Thanks for staying with us.")
}
