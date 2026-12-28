package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// TestSelectedCardIsContiguousInList guards the regression where the
// highlighted row's full-width background made the list re-wrap each row,
// inserting blank filled lines (a segmented accent bar, a patchy fill). The
// selection is now exactly one ▌ row, as wide as the list.
func TestSelectedCardIsContiguousInList(t *testing.T) {
	m := testModel()
	base := time.Date(2026, 8, 3, 14, 23, 0, 0, time.UTC)
	m.messages = []*models.Message{
		{ID: "m1", From: "Коммуналка <billing@example.com>", Subject: "Тестовая квитанция, март", Body: "Счёт", Date: base, IsRead: true},
		{ID: "m2", From: "someone@example.com", Subject: "Second", Body: "body", Date: base, IsRead: false},
	}
	m.allMessages = append([]*models.Message{}, m.messages...)
	m.state = stateList
	m.listCursor = 0

	for _, width := range []int{44, 80, 120} {
		lines := strings.Split(ansi.Strip(renderList(m, width, 20)), "\n")
		var barRows []int
		for i, line := range lines {
			if strings.Contains(line, "▌") {
				barRows = append(barRows, i)
			}
		}
		require.Lenf(t, barRows, 1, "w=%d: one ▌ row", width)
		row := lines[barRows[0]]
		assert.Equalf(t, width, lipgloss.Width(row), "w=%d: the row spans the list", width)
		assert.Containsf(t, row, "Коммуналка", "w=%d", width)
		assert.Containsf(t, lines[barRows[0]+1], "someone@exa", "w=%d: the next message follows directly", width)
	}
}

// TestReaderWrapsLongProse guards that long prose lines are soft-wrapped to the
// viewport width instead of running off the right edge.
func TestReaderWrapsLongProse(t *testing.T) {
	longLine := strings.Repeat("some readable words here ", 30)
	m := testModel()
	m.width, m.height = 120, 40
	m.state = stateContent
	m.messages = []*models.Message{{
		ID: "wrap-1", From: "Sender <s@example.com>", Subject: "Prose",
		Body: longLine, Date: time.Now(),
	}}
	m.listCursor = 0
	m.syncContentViewport(true)

	bodyWidth, _ := readerBodyWidth(m)
	require.Equal(t, readerTextMax, bodyWidth, "R's text column stops at 100 cells on a wide screen")

	lines := strings.Split(m.wrappedMessageBody(bodyWidth), "\n")
	require.Greater(t, len(lines), 1, "long prose must wrap onto multiple lines")
	for i, line := range lines {
		assert.LessOrEqualf(t, lipgloss.Width(line), bodyWidth,
			"reader line %d exceeds viewport width (%d): %q", i, bodyWidth, line)
	}
}

// TestReaderCollapsesLongURL guards the default: a long bare URL is shown as just
// its host (hiding the long query), while the full URL stays the OSC 8 target so a
// click still opens it in full.
func TestReaderCollapsesLongURL(t *testing.T) {
	longURL := "https://links.newsletter.example.com/Link?messageId=" + strings.Repeat("A", 120)
	out := wrapReaderBody("Pay here: "+longURL+" thanks", 60, false)

	visible := ansi.Strip(out)
	assert.Contains(t, visible, "links.newsletter.example.com", "the host must stay visible")
	assert.NotContains(t, visible, strings.Repeat("A", 20), "the long query must be hidden from the visible text")
	assert.LessOrEqual(t, lipgloss.Width(visible), 60, "the collapsed line must fit without wrapping")

	// The full URL is still the hyperlink target, and the link is closed.
	assert.Contains(t, out, ";"+longURL+"\x07", "the full URL must remain the hyperlink target")
	assert.Contains(t, out, "\x1b]8;;\x07", "the hyperlink must be closed")
}

// TestReaderMarkdownLinkShowsAnchorText guards that a Markdown link collapses to
// its anchor text (not the raw URL), still targeting the full URL.
func TestReaderMarkdownLinkShowsAnchorText(t *testing.T) {
	url := "https://pay.example.com/receipts/view?format=pdf&data=" + strings.Repeat("B", 60)
	out := renderHTMLBody(`<a href="`+url+`">Оплатить</a>`, 60, false)

	visible := ansi.Strip(out)
	assert.Contains(t, visible, "Оплатить", "the anchor text must be shown")
	assert.NotContains(t, visible, "receipts/view", "the raw URL must be hidden from the visible text")
	assert.Contains(t, out, ";"+url+"\x07", "the anchor must target the full URL")
}

// TestReaderKeepsShortURLVisible guards that a short URL is not needlessly
// collapsed — it stays readable in full.
func TestReaderKeepsShortURLVisible(t *testing.T) {
	url := "https://a.example/x"
	out := wrapReaderBody("Open "+url, 60, false)
	assert.Contains(t, ansi.Strip(out), url, "a short URL should stay visible in full")
}

// TestReaderRendersBoldAndItalic guards that Markdown emphasis becomes ANSI
// bold/italic and the "**"/"*" markers are dropped from the visible text.
func TestReaderRendersBoldAndItalic(t *testing.T) {
	out := renderHTMLBody("A <b>bold word</b> and <i>italic</i> here", 80, false)

	assert.Contains(t, out, "\x1b[1m", "bold must be emitted as ANSI bold")
	assert.Contains(t, out, "\x1b[3m", "italic must be emitted as ANSI italic")
	// It must toggle attributes, not full-reset (which would clobber the colour).
	assert.NotContains(t, out, "\x1b[0m", "emphasis must not use a full SGR reset")

	visible := ansi.Strip(out)
	assert.NotContains(t, visible, "**", "the bold markers must be dropped")
	assert.Equal(t, "A bold word and italic here", strings.TrimSpace(visible))
}

// TestReaderBoldSurvivesWrapping guards that a bold span broken across a soft-wrap
// stays bold on every continuation line in the rendered reader (the viewport
// re-emits the active SGR per line).
func TestReaderBoldSurvivesWrapping(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.state = stateContent
	m.messages = []*models.Message{{
		ID: "b", From: "S <s@x.com>", Subject: "T",
		HTML: "<b>" + strings.Repeat("слово ", 30) + "</b>", Date: time.Now(),
	}}
	m.listCursor = 0
	m.syncContentViewport(true)

	view := renderContent(m, 60, 24)

	boldLines := 0
	for i, line := range strings.Split(view, "\n") {
		if !strings.Contains(ansi.Strip(line), "слово") {
			continue
		}
		assert.Containsf(t, line, "\x1b[1m", "wrapped bold line %d must remain bold", i)
		boldLines++
	}
	require.Greater(t, boldLines, 1, "the bold span must actually wrap across lines")
}

// TestReaderExpandShowsFullURL guards that the expanded mode reveals the full URL
// as visible (selectable/copyable) text, still wrapped to width.
func TestReaderExpandShowsFullURL(t *testing.T) {
	longURL := "https://links.newsletter.example.com/Link?messageId=" + strings.Repeat("A", 120)
	out := wrapReaderBody("Pay here: "+longURL+" thanks", 40, true)

	joined := strings.ReplaceAll(ansi.Strip(out), "\n", "")
	joined = strings.ReplaceAll(joined, " ", "")
	assert.Contains(t, joined, longURL, "expanded mode must show the full URL text")
	for i, line := range strings.Split(out, "\n") {
		assert.LessOrEqualf(t, lipgloss.Width(line), 40, "expanded line %d must still wrap to width", i)
	}
}

// TestToggleURLsKeyRevealsAndHidesInReader guards the reader key: 'U' flips
// between collapsed (host/anchor) and expanded (full URL) rendering.
func TestToggleURLsKeyRevealsAndHidesInReader(t *testing.T) {
	longURL := "https://links.newsletter.example.com/Link?messageId=" + strings.Repeat("A", 120)
	m := testModel()
	m.width, m.height = 120, 40
	m.state = stateContent
	m.messages = []*models.Message{{
		ID: "u1", From: "Sender <s@example.com>", Subject: "Pay",
		Body: "Pay here: " + longURL, Date: time.Now(),
	}}
	m.listCursor = 0
	m.syncContentViewport(true)

	bodyWidth, _ := readerBodyWidth(m)
	require.Equal(t, readerTextMax, bodyWidth, "R's text column stops at 100 cells on a wide screen")

	collapsed := ansi.Strip(m.wrappedMessageBody(bodyWidth))
	require.NotContains(t, collapsed, strings.Repeat("A", 30), "URLs start collapsed")

	m = updateModel(t, m, keyRune('U'))
	assert.True(t, m.expandURLs, "U enables full URLs")
	expanded := strings.ReplaceAll(ansi.Strip(m.wrappedMessageBody(bodyWidth)), "\n", "")
	assert.Contains(t, strings.ReplaceAll(expanded, " ", ""), longURL, "U reveals the full URL")

	m = updateModel(t, m, keyRune('U'))
	assert.False(t, m.expandURLs, "U again collapses URLs")
}

// TestReaderListsLinksAsFootnotes guards the footnote rendering: a Markdown link
// keeps its text inline with a number, the numbered list under the body shows
// where each link really goes, and repeated links share one number.
func TestReaderListsLinksAsFootnotes(t *testing.T) {
	body := `Read the <a href="https://clicks.tracker.example/c/1?x=` + strings.Repeat("A", 60) + `">Условия использования</a>` +
		` and <a href="https://promo.example/services">Сервисы</a>, again <a href="https://promo.example/services">Сервисы</a>.`
	out := renderHTMLBody(body, 100, false)
	visible := ansi.Strip(out)

	assert.Contains(t, visible, "Условия использования [1]")
	assert.Contains(t, visible, "again Сервисы [2].", "a repeated link reuses its number")
	assert.NotContains(t, visible, "[3]")
	assert.Contains(t, visible, "Links ─")
	assert.Contains(t, visible, "[1] Условия использования → clicks.tracker.example")
	assert.Contains(t, visible, "[2] Сервисы → promo.example")
	assert.NotContains(t, visible, strings.Repeat("A", 20), "the list shows the host, not the query")
	assert.NotContains(t, visible, "(!)")

	expanded := strings.ReplaceAll(ansi.Strip(renderHTMLBody(body, 100, true)), "\n", "")
	assert.Contains(t, expanded, "→ https://promo.example/services", "expanded mode lists full URLs")
}

// TestReaderFlagsLinkTextNamingAnotherSite guards the phishing check: link text
// that is itself a domain must match the host the link opens (or a parent of it).
func TestReaderFlagsLinkTextNamingAnotherSite(t *testing.T) {
	cases := []struct {
		label, url string
		flagged    bool
	}{
		{"promo.example", "https://clicks.tracker.example/c/1", true},
		{"https://bank.com/login", "https://bank.com.evil.example/login", true},
		{"раураl.com", "https://paypal.com/", true}, // Cyrillic look-alike text
		{"<b>yandex.ru</b>", "https://evil.example/", true},
		{"yandex.ru", "https://mail.yandex.ru/inbox", false},
		{"www.example.com", "https://example.com/", false},
		{"promo.example.", "https://promo.example/", false},
		{"Подробнее на site.ru", "https://track.example/", false}, // prose, not a claim
		{"report.pdf", "https://cdn.example/files/1", false},      // a file name
		{"Открыть", "https://track.example/", false},
	}
	for _, tc := range cases {
		out := ansi.Strip(renderHTMLBody(`<a href="`+tc.url+`">`+tc.label+`</a>`, 200, false))
		if tc.flagged {
			assert.Containsf(t, out, "[1 !]", "%q → %s must be flagged inline", tc.label, tc.url)
			assert.Containsf(t, out, "(!) text names another site", "%q → %s must be flagged in the list", tc.label, tc.url)
		} else {
			assert.NotContainsf(t, out, "(!)", "%q → %s must not be flagged", tc.label, tc.url)
		}
	}
}

// TestReaderFlagsNonLatinHost guards that a target host spelled with non-Latin
// letters is called out in the link list.
func TestReaderFlagsNonLatinHost(t *testing.T) {
	out := ansi.Strip(renderHTMLBody(`<a href="https://раураl.com/login">Войти</a>`, 200, false))
	assert.Contains(t, out, "(!) non-Latin letters in address")
}

// TestReaderRendersHeadings guards that a heading is shown bold, with no "#"
// markers, and that a "#" in plain text is left alone.
func TestReaderRendersHeadings(t *testing.T) {
	out := renderHTMLBody("<p>intro</p><h4>Что в программе</h4><p>body #1 stays</p>", 80, false)
	assert.Contains(t, out, "\x1b[1mЧто в программе\x1b[22m")
	assert.Equal(t, "intro\n\nЧто в программе\n\nbody #1 stays", ansi.Strip(out), "paragraph and heading margins become blank lines")
}

// TestReaderShowsListsOneItemToALine guards that the margins a mail puts
// between list items — paragraphs, a list per item, blank lines in plain text —
// do not reach the reader, while the gap above and below the list stays.
func TestReaderShowsListsOneItemToALine(t *testing.T) {
	out := renderHTMLBody(`<p>Возьмите с собой:</p><p>— палатку</p><p>— спальник</p><p>Подробнее на сайте.</p>`, 80, false)
	assert.Equal(t, "Возьмите с собой:\n\n— палатку\n— спальник\n\nПодробнее на сайте.", ansi.Strip(out))

	out = renderHTMLBody(`<h3>Особенности</h3><ul><li>Длина маршрута</li></ul><ul><li>Привал у реки</li></ul>`, 80, false)
	assert.Equal(t, "Особенности\n\n• Длина маршрута\n• Привал у реки", ansi.Strip(out))

	out = wrapReaderBody("Программа:\n\n• лекции\n\n• практика", 80, false)
	assert.Equal(t, "Программа:\n\n• лекции\n• практика", ansi.Strip(out))
}

func renderHTMLBody(body string, width int, expand bool) string {
	return renderReaderDocument(maildoc.FromHTML(body), width, expand, readerOpts{}).text
}

// TestReaderShowsPlainTextMarkupLiterally guards against sender text posing as
// markup: in a plain-text body "[bank.com](https://evil)" is not a link labelled
// "bank.com", and "**" does not turn bold.
func TestReaderShowsPlainTextMarkupLiterally(t *testing.T) {
	out := wrapReaderBody("[bank.com](https://evil.example/login) and **not bold**", 200, false)
	visible := ansi.Strip(out)
	assert.Contains(t, visible, "[bank.com](https://evil.example/login) and **not bold**")
	assert.NotContains(t, out, "\x1b[1m", "plain text must not turn bold")
	assert.NotContains(t, visible, "Links", "a URL written out in text needs no footnote")
}

// TestReaderStripsControlCharactersFromLinkTargets guards the OSC 8 hyperlink
// against a target that tries to close it early and inject its own escapes.
func TestReaderStripsControlCharactersFromLinkTargets(t *testing.T) {
	out := renderHTMLBody(`<a href="https://ok.example/&#27;]8;;&#7;&#27;]52;c;cHduZWQ=&#7;">x</a>`, 80, false)
	assert.NotContains(t, out, "\x1b]52", "no clipboard-write escape may survive")
	assert.Equal(t, 2*2, strings.Count(out, "\x1b]8;"), "only the link's own open/close sequences (inline and in the list)")
}

// The helpers below lay a body out the way the reader did before R had its
// own layout (layOutReaderBody); only the wrap tests use them.

// wrapReaderBody lays out a plain-text body for the reader. Plain text is never
// read as markup: a "**" or "[text](url)" in it stays literal.
func wrapReaderBody(text string, width int, expand bool) string {
	return renderReaderDocument(maildoc.FromText(text), width, expand, readerOpts{}).text
}

// wrappedMessageBody returns the selected message body laid out for width. It
// serves the cache populated by syncContentViewport when it still matches, so
// View() (every keystroke/tick) does not re-render a large body each frame.
func (m Model) wrappedMessageBody(width int) string {
	if width > 0 && width == m.wrappedBodyWidth && m.wrappedBodyExpand == m.expandURLs &&
		m.currentMessageID() == m.renderedBodyID {
		return m.wrappedBody
	}
	return renderReaderDocument(m.currentMessageDocument(), width, m.expandURLs, readerOpts{}).text
}
