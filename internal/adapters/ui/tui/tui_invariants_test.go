package tui

import (
	"fmt"
	"regexp"
	"slices"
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

// adversarialMessages returns the message shapes that have historically broken
// the TUI: an HTML-only mail whose markup lives in the plain Body field, a huge
// HTML document, Cyrillic sender/subject, an unbroken over-long subject, a mail
// with attachments, and unread/draft/spam states. The self-check renders every
// one of these through the real View() and asserts invariants, so regressions
// are caught here instead of by eye.
func adversarialMessages() []*models.Message {
	base := time.Date(2026, 8, 3, 14, 23, 0, 0, time.UTC)
	return []*models.Message{
		{
			ID: "htmlplain-1", AccountID: "personal", ThreadID: "t1",
			Subject: "Тестовая квитанция, март",
			From:    "Коммуналка <billing@example.ru>",
			To:      []string{"me@example.com"},
			// Server delivered HTML inside the plain Body field.
			Body:   `<!DOCTYPE HTML PUBLIC "-//W3C//DTD HTML 4.0 Transitional//EN"><html><head><style>td,p{color:red}</style></head><body><h1>Счёт за март</h1><p>Сумма 1234 руб</p></body></html>`,
			Labels: []string{"inbox"}, Date: base, IsRead: false,
		},
		{
			ID: "bightml-1", AccountID: "personal", ThreadID: "t2",
			Subject: "Big HTML newsletter",
			From:    "News <news@example.com>",
			Body:    bigHTMLBody(),
			Labels:  []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			ID: "cyr-1", AccountID: "personal", ThreadID: "t3",
			Subject: "Вход в аккаунт — подтверждение",
			From:    "Аккаунт <security@example.com>",
			Body:    "Здравствуйте! Кто-то вошёл в ваш аккаунт.",
			Labels:  []string{"inbox", "важное"}, Date: base, IsRead: false,
		},
		{
			ID: "longsubj-1", AccountID: "personal", ThreadID: "t4",
			Subject: strings.Repeat("VeryLongSubjectWithoutAnySpaces", 8),
			From:    "verylongsenderaddresswithoutspaces@some-really-long-domain.example.com",
			Body:    strings.Repeat("word ", 400),
			Labels:  []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			ID: "att-1", AccountID: "personal", ThreadID: "t5",
			Subject: "Invoice attached", From: "billing@example.com",
			Body:        "Please find the invoice attached.",
			Attachments: []*models.Attachment{{Filename: "invoice.pdf", MimeType: "application/pdf", Size: 20480}},
			Labels:      []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			ID: "draft-1", AccountID: "personal", ThreadID: "t6",
			Subject: "Draft in progress", From: "me@example.com",
			Body: "unfinished", Labels: []string{"drafts"}, Date: base, IsDraft: true,
		},
		{
			ID: "spam-1", AccountID: "personal", ThreadID: "t7",
			Subject: "You won!", From: "spam@example.com",
			Body: "<div>Click <a href='http://x'>here</a></div>", Labels: []string{"spam"}, Date: base, IsSpam: true,
		},
		{
			ID: "promo-1", AccountID: "personal", ThreadID: "t9",
			Subject: "Больше места по прежней стоимости",
			From:    "Облако 360 <hello@promo.example>",
			HTML:    promoHTMLBody(),
			Labels:  []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			ID: "rich-1", AccountID: "personal", ThreadID: "t10",
			Subject: "Re: договор",
			From:    "Иван <ivan@example.com>",
			HTML:    richHTMLBody(),
			Labels:  []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			ID: "phish-1", AccountID: "personal", ThreadID: "t11",
			Subject: "Ваш аккаунт будет заблокирован — подтвердите данные ⚠️",
			From:    `"support@bank.example" <security@bank-example.verify.example>`,
			Body:    "Подтвердите данные по ссылке.",
			Labels:  []string{"inbox", models.OutboxLabel}, Date: base,
			Meta: models.MessageMeta{
				Auth:        &models.AuthResults{SPF: "fail", DKIM: "fail", DMARC: "fail"},
				ReplyTo:     []string{"collector@elsewhere.example"},
				Unsubscribe: &models.Unsubscribe{HTTPS: "https://bank-example.verify.example/unsub"},
				Calendar: &models.CalendarEvent{Method: "REQUEST", UID: "u", Organizer: "x@y.example",
					Summary: strings.Repeat("Очень длинное название встречи ", 5), Start: base, End: base.Add(time.Hour)},
				Crypto:    &models.CryptoStatus{Kind: models.CryptoPGP, Signed: true, SignatureError: "the signature does not match the message — it was altered or forged"},
				SendAt:    base.Add(time.Hour),
				SendError: strings.Repeat("dial tcp: i/o timeout ", 4),
			},
		},
		{
			ID: "empty-1", AccountID: "personal", ThreadID: "t8",
			Subject: "", From: "", Body: "", Labels: []string{"inbox"}, Date: base, IsRead: true,
		},
		{
			// Mail from another year in an account whose name fills the
			// account column: the date must not run into the label.
			ID: "oldyear-1", AccountID: "personal", ThreadID: "t12",
			Subject: "Прошлогодний отчёт", From: "Архив <archive@example.com>",
			Body: "Отчёт за прошлый год.", Labels: []string{"inbox"}, IsRead: true,
			Date: time.Date(2025, 10, 3, 9, 0, 0, 0, time.UTC),
		},
	}
}

// promoHTMLBody is a marketing mail shaped like the real ones that motivated the
// link footnotes: a hidden preheader, a tracking pixel, rows of image-only
// tracking links, and link text naming a different site than its target.
func promoHTMLBody() string {
	var sb strings.Builder
	sb.WriteString(`<html><body><div style="display:none;max-height:0;overflow:hidden">Скрытый прехедер</div>`)
	sb.WriteString(`<img src="https://clicks.tracker.example/open/1.gif" width="1" height="1">`)
	sb.WriteString(`<h1>Новые тарифы для хранения семейных фотографий</h1><table><tr>`)
	for i := range 4 {
		fmt.Fprintf(&sb, `<td><a href="https://clicks.tracker.example/click/%d?h=%s"><img src="x.png"></a></td>`, i, strings.Repeat("f", 80))
	}
	sb.WriteString(`</tr></table><p><a href="https://clicks.tracker.example/click/9"><img src="b.png" alt="Открыть сайт"></a></p>`)
	sb.WriteString(`<p>Подробнее: <a href="https://clicks.tracker.example/click/10">promo.example</a>.</p>`)
	sb.WriteString(`<p><a href="https://clicks.tracker.example/click/11">Условия использования Облака 360</a></p></body></html>`)
	return sb.String()
}

// richHTMLBody exercises every block the reader draws: nested quotes, lists, a
// data table, preformatted text, a button, small print and an embedded image.
func richHTMLBody() string {
	return `<p>Привет! Да, давай в <b>четверг</b> в 15:00.</p>
<blockquote><p>Можем созвониться на этой неделе?</p><blockquote>Отправь договор до пятницы. Там правки в пункте 4.2.</blockquote></blockquote>
<h3>Что в программе</h3><ol><li>Прогулка по старому городу и ` + strings.Repeat("очень ", 12) + `длинный пункт</li><li>Выставка<ul><li>вложенный</li></ul></li></ol>
<table><tr><th>Тариф</th><th>Скидка</th><th>Цена</th></tr><tr><td>100 ГБ</td><td>20%</td><td>1 200 ₽</td></tr><tr><td>1 ТБ</td><td>50%</td><td>2 400 ₽</td></tr></table>
<pre>$ pstr sync --all
	done in 2s</pre>
<table><tr><td bgcolor="#fc0"><a href="https://forum.example/register">Зарегистрироваться</a></td></tr></table>
<img src="cid:logo@example" alt="Логотип"><hr><p><small>ООО «Пример», ОГРН 0000000000000. ` + strings.Repeat("Мелкий шрифт. ", 10) + `</small></p>`
}

// TestTUISelfCheckPromoMailReadsCleanly guards the reader on a marketing mail:
// no hidden text, no bare tracking URLs, links numbered and listed by host, and
// the link whose text names another site flagged.
func TestTUISelfCheckPromoMailReadsCleanly(t *testing.T) {
	msgs := adversarialMessages()
	for _, size := range []struct{ w, h int }{{120, 60}, {72, 60}} {
		m := testModel()
		m.width, m.height = size.w, size.h
		m.messages = msgs
		m.allMessages = msgs
		m.listCursor = slices.IndexFunc(msgs, func(msg *models.Message) bool { return msg.ID == "promo-1" })
		m.state = stateContent
		m.syncContentViewport(true)

		view := ansi.Strip(m.View())
		body := strings.Join(strings.Fields(ansi.Strip(m.wrappedBody)), " ")
		assert.NotContains(t, view, "Скрытый прехедер", "hidden preheader must not be revealed")
		assert.Contains(t, body, "Открыть сайт [1]")
		assert.Contains(t, body, "promo.example [2 !]")
		// LINKS says where each link really goes: beside the text at 120
		// columns, under it (in the scrolling body) below that.
		var links string
		if size.w < 120 {
			links = ansi.Strip(m.wrappedBody)
			assert.NotContains(t, view, "│  LINKS", "no side column below 120")
		} else {
			assert.Contains(t, view, "│  LINKS")
			var side []string
			for row := range strings.SplitSeq(view, "\n") {
				if _, column, ok := strings.Cut(row, "│  "); ok {
					side = append(side, column)
				}
			}
			links = strings.Join(side, "\n")
		}
		text, _, _ := strings.Cut(ansi.Strip(m.wrappedBody), "LINKS")
		assert.NotContains(t, text, "clicks.tracker.example", "no bare tracking URLs in the text")
		assert.Contains(t, links, "[2] promo.example (!)", "the misleading link names the site its text claims")
		warning := strings.Join(strings.Fields(links), " ")
		assert.Contains(t, warning, "→ clicks.tracker.example: text names another site", "and, in danger, where it really goes")
		assert.Contains(t, links, "[3] clicks.tracker.example/click/")
		assertNoHorizontalOverflow(t, "promo", m.View(), size.w)
	}
}

// rawHTMLMarkers are substrings that must never reach the screen — their presence
// means an HTML part was shown verbatim instead of being converted/stripped.
var rawHTMLMarkers = []string{
	"<!doctype", "<html", "<head", "<style", "<script",
	"<div", "<table", "<td", "<p>", "<br", "</", "color:red", "text/css",
}

func assertNoRawHTML(t *testing.T, where, rendered string) {
	t.Helper()
	clean := strings.ToLower(ansi.Strip(rendered))
	for _, marker := range rawHTMLMarkers {
		assert.NotContainsf(t, clean, marker, "%s leaked raw HTML/CSS marker %q", where, marker)
	}
}

// assertNoHorizontalOverflow guards the "поехала вёрстка" class of bug: no
// visible line may be wider than the terminal.
func assertNoHorizontalOverflow(t *testing.T, where string, rendered string, width int) {
	t.Helper()
	for i, line := range strings.Split(rendered, "\n") {
		if w := lipgloss.Width(line); w > width {
			t.Errorf("%s line %d overflows width: %d > %d\n  line=%q", where, i, w, width, ansi.Strip(line))
		}
	}
}

// TestTUISelfCheckRendersAllStatesWithoutLeaksOrOverflow drives every adversarial
// message through the list and reading views at several terminal sizes and
// asserts the invariants. This is the automated replacement for eyeballing.
func TestTUISelfCheckRendersAllStatesWithoutLeaksOrOverflow(t *testing.T) {
	msgs := adversarialMessages()
	sizes := []struct{ w, h int }{{120, 40}, {96, 30}, {72, 24}}

	for _, size := range sizes {
		for i := range msgs {
			m := testModel()
			m.width, m.height = size.w, size.h
			m.messages = append([]*models.Message{}, msgs...)
			m.allMessages = append([]*models.Message{}, msgs...)
			m.listCursor = i

			// List view (browsing).
			m.state = stateList
			m.syncContentViewport(true)
			listView := m.View()
			where := fmt.Sprintf("list[%dx%d,cursor=%s]", size.w, size.h, msgs[i].ID)
			assertNoRawHTML(t, where, listView)
			assertNoHorizontalOverflow(t, where, listView, size.w)
			assert.LessOrEqualf(t, lipgloss.Height(listView), size.h, "%s exceeds terminal height", where)

			// Reading view (content pane focused, body scrolled a bit).
			m.state = stateContent
			m.syncContentViewport(true)
			m.contentViewport.SetYOffset(3)
			readView := m.View()
			where = fmt.Sprintf("read[%dx%d,msg=%s]", size.w, size.h, msgs[i].ID)
			assertNoRawHTML(t, where, readView)
			assertNoHorizontalOverflow(t, where, readView, size.w)
			assert.LessOrEqualf(t, lipgloss.Height(readView), size.h, "%s exceeds terminal height", where)
		}
	}
}

// TestTUISelfCheckComposeViewFitsTerminal renders the composer (new message and
// reply, in normal and insert mode) at several sizes and asserts it never
// overflows the terminal width or height.
func TestTUISelfCheckComposeViewFitsTerminal(t *testing.T) {
	sizes := []struct{ w, h int }{{120, 40}, {100, 30}, {110, 24}}
	longBody := strings.Repeat("This is a long line without hard breaks that must wrap cleanly. ", 20)

	for _, size := range sizes {
		for _, editing := range []bool{false, true} {
			m := testModel()
			m.width, m.height = size.w, size.h
			m.enterComposeState(&models.Message{
				AccountID: "personal", From: "me@example.com",
				Subject: "Re: " + strings.Repeat("VeryLongSubjectToken", 6),
				Body:    longBody,
			}, 3)
			m.composeEditing = editing
			m.applyComposeFocus()

			view := m.View()
			where := fmt.Sprintf("compose[%dx%d,editing=%v]", size.w, size.h, editing)
			assertNoHorizontalOverflow(t, where, view, size.w)
			assert.LessOrEqualf(t, lipgloss.Height(view), size.h, "%s exceeds terminal height", where)
		}
	}
}

// TestTUISelfCheckKeyDrivingDoesNotPanic replays real keystrokes over the
// adversarial mailbox to exercise the Update paths (navigation, open, back,
// tabs, the picker and help, jumps) and ensure none of these inputs panic or
// corrupt layout. A tab switch reloads the list; its fetch is fed back.
func TestTUISelfCheckKeyDrivingDoesNotPanic(t *testing.T) {
	service := &messageServiceStub{inbox: adversarialMessages()}
	m := testModelWithService(service)
	m.width, m.height = 100, 30
	m.state = stateList
	m.listCursor = 0

	keys := []tea.KeyMsg{
		keyRune('j'), keyRune('j'), keyRune('k'),
		keyRune('G'), keyRune('g'), keyRune('g'),
		{Type: tea.KeyEnter},       // open the reader
		keyRune('j'), keyRune('k'), // scroll the body
		keyRune('h'),               // back to the list
		keyRune('l'), keyRune('h'), // next tab, previous tab
		keyRune('@'), {Type: tea.KeyEsc}, // the scope picker
		keyRune('?'), {Type: tea.KeyEsc}, // help
		keyRune('3'), keyRune('j'), // counted motion
		spaceKey, keyRune('j'), keyRune('k'), // D: open, step, step back
		{Type: tea.KeyEsc}, spaceKey, // close D, open it again
		{Type: tea.KeyEnter}, keyRune('h'), // D → R → the list
		{Type: tea.KeyEnter}, keyRune('j'), keyRune('k'), // R: scroll
		keyRune('t'), keyRune('t'), // the conversation view, on and off
		keyRune('L'), {Type: tea.KeyEsc}, // the links, closed
		keyRune('v'), {Type: tea.KeyEsc}, // the files, closed
		{Type: tea.KeyEsc},                                   // R → the list
		keyRune('r'), {Type: tea.KeyEsc}, {Type: tea.KeyEsc}, // W: reply, normal mode, close
		keyRune('A'), {Type: tea.KeyEsc}, {Type: tea.KeyEsc}, // W with the AI block: cancel, close
	}
	m.assistant = &draftAssistantStub{response: &models.GeneratedDraft{Body: "ok"}}
	for idx, key := range keys {
		var cmd tea.Cmd
		before := m.currentFolder()
		m, cmd = updateModelWithCmd(t, m, key)
		if m.currentFolder() != before {
			m = runCmd(t, m, cmd)
		}
		view := m.View()
		where := fmt.Sprintf("keydrive step %d (%s)", idx, key.String())
		assertNoRawHTML(t, where, view)
		assertNoHorizontalOverflow(t, where, view, m.width)
		require.Equal(t, m.height, lipgloss.Height(view), where)
	}
	assert.Equal(t, stateList, m.state)
	assert.Equal(t, "Inbox", m.currentFolder())
	assert.False(t, m.pickerOpen)
	assert.False(t, m.helpOpen)
}

// selfCheckSizes are the terminal sizes of the B self-check: every width
// tier boundary (120/119, 100/99, 60/59), the height thresholds (30/29,
// 24/23, 16) of the frame, and screens narrower than the picker's 28-cell
// minimum and too short for its box.
var selfCheckSizes = []struct{ w, h int }{
	{160, 36}, {120, 40}, {119, 30}, {100, 30}, {99, 30}, {60, 30},
	{59, 24}, {100, 24}, {100, 23}, {80, 16}, {72, 24}, {100, 29},
	{26, 10}, {24, 8}, {30, 6}, {20, 5},
}

// selfCheckScreens are the B screens of S1b: the list, the @ picker, the ?
// help and `/` while typing.
var selfCheckScreens = []struct {
	name string
	keys []tea.KeyMsg
}{
	{"list", nil},
	{"picker", []tea.KeyMsg{keyRune('@')}},
	{"help", []tea.KeyMsg{keyRune('?')}},
	{"search", []tea.KeyMsg{keyRune('/'), keyRune('i'), keyRune('n'), keyRune('v')}},
}

// assertNoControlRunes: control characters other than SGR escapes corrupt
// the terminal regardless of width (\t expands to a tab stop, \r rewinds the
// cursor to column 0).
func assertNoControlRunes(t *testing.T, where, rendered string) {
	t.Helper()
	for i, line := range strings.Split(ansi.Strip(rendered), "\n") {
		for _, r := range line {
			if r == '\t' || r == '\r' || r < 0x20 || r == 0x7F {
				t.Errorf("%s line %d: control rune U+%04X in output\n  %q", where, i, r, line)
				break
			}
		}
	}
}

// TestTUISelfCheckScreens renders every B screen at every self-check size and
// asserts the frame invariants: exactly H rows, none wider than W, no raw
// HTML or control runes, the brand (or the tab menu) on row 0, the key line
// on the last row, and a frame that j, k and G do not move.
func TestTUISelfCheckScreens(t *testing.T) {
	for _, size := range selfCheckSizes {
		for _, screen := range selfCheckScreens {
			m := testModel()
			m.width, m.height = size.w, size.h
			m.state = stateList
			for _, key := range screen.keys {
				m = updateModel(t, m, key)
			}
			where := fmt.Sprintf("%s[%dx%d]", screen.name, size.w, size.h)
			view := m.View()
			rows := strings.Split(view, "\n")

			require.Lenf(t, rows, size.h, "%s: rows == H", where)
			assertNoHorizontalOverflow(t, where, view, size.w)
			assertNoRawHTML(t, where, view)
			assertNoControlRunes(t, where, view)

			row0 := ansi.Strip(rows[0])
			if size.w >= 60 {
				assert.Containsf(t, row0, "postero", "%s: row 0 has the brand", where)
			} else {
				assert.Containsf(t, row0, "▾", "%s: row 0 has the tab menu", where)
			}
			keyLine := ansi.Strip(fitBlock(renderKeyLine(m, size.w), size.w, 1))
			assert.Equalf(t, keyLine, ansi.Strip(rows[size.h-1]), "%s: the last row is the key line", where)

			if screen.name == "picker" || screen.name == "help" {
				// Overlays never cover the header or the ruler.
				plain := m
				plain.pickerOpen, plain.helpOpen = false, false
				base := strings.Split(plain.View(), "\n")
				for _, row := range []int{0, 1} {
					assert.Equalf(t, ansi.Strip(base[row]), ansi.Strip(rows[row]), "%s: the overlay covers row %d", where, row)
				}
			}
			if screen.name != "list" {
				continue
			}
			// Moving no longer marks a message read (D18), so the ruler's
			// unread count, and with it the whole frame, stays put.
			for _, key := range []tea.KeyMsg{keyRune('j'), keyRune('k'), keyRune('G')} {
				moved := updateModel(t, m, key)
				after := strings.Split(moved.View(), "\n")
				require.Lenf(t, after, size.h, "%s after %s", where, key.String())
				for _, row := range []int{0, 1, size.h - 1} {
					assert.Equalf(t, ansi.Strip(rows[row]), ansi.Strip(after[row]),
						"%s: row %d moved after %s", where, row, key.String())
				}
			}
			assertListBodyInvariants(t, where, m)
			adversarial := testModel()
			adversarial.width, adversarial.height = size.w, size.h
			adversarial.messages = adversarialMessages()
			adversarial.allMessages = append([]*models.Message{}, adversarial.messages...)
			for _, cursor := range []int{0, 4, len(adversarial.messages) - 1} {
				adversarial.listCursor = cursor
				adversarial.syncContentViewport(true)
				assertListBodyInvariants(t, fmt.Sprintf("%s adversarial cursor=%d", where, cursor), adversarial)
			}
		}
	}
}

// assertListBodyInvariants checks B's list body (S1c): exactly one ▌ row,
// holding the selected sender; the focus box iff W ≥ 60, H ≥ 24 and a
// selection; at ≥ 100 the files (≥ 120), account and date columns at the
// same cells in every message row, each opening blank; and list rows that j
// does not move.
func assertListBodyInvariants(t *testing.T, where string, m Model) {
	t.Helper()
	g := browseLayout(m)
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	require.Lenf(t, rows, m.height, "%s: rows == H", where)
	listRows := rows[g.listTop : g.listTop+g.listRows]

	var bars []string
	for _, row := range listRows {
		if strings.Contains(row, glyphBar) {
			bars = append(bars, row)
		}
	}
	selected, hasSelection := m.selectedMessagePtr()
	if hasSelection && g.listRows > 0 {
		require.Lenf(t, bars, 1, "%s: exactly one ▌ row", where)
		sender := senderDisplay(selected)
		c := listRowColumns(m, m.width)
		prefix := []rune(sender)[:min(len([]rune(sender)), max(c.from-2, 1))]
		assert.Containsf(t, bars[0], string(prefix), "%s: the ▌ row holds the selected sender %q", where, sender)
	}

	wantBox := m.width >= 60 && m.height >= 24 && hasSelection
	hasBox := strings.Contains(strings.Join(rows, "\n"), glyphCornerTL+glyphRuleThin+" focus")
	assert.Equalf(t, wantBox, hasBox, "%s: the focus box shows iff W ≥ 60, H ≥ 24 and a selection", where)
	if wantBox {
		require.Truef(t, g.blankAboveFocus, "%s: a blank row separates the list from the box", where)
		assert.Emptyf(t, strings.TrimSpace(rows[g.listTop+g.listRows]), "%s: the row between the list and the box is blank", where)
		box := rows[g.focusTop() : g.focusTop()+g.focusRows]
		assert.Truef(t, strings.HasPrefix(box[0], " "+glyphCornerTL), "%s: the box's top border: %q", where, box[0])
		assert.Truef(t, strings.HasPrefix(box[len(box)-1], " "+glyphCornerBL), "%s: the box's bottom border: %q", where, box[len(box)-1])
	}

	if t2 := widthTier(m.width); t2 == tierWide || t2 == tierMedium {
		c := listRowColumns(m, m.width)
		filesAt := rowLead + c.from + c.subject
		accountAt := filesAt + c.files
		dateAt := accountAt + c.account
		for i, row := range listRows {
			if !strings.ContainsAny(ansi.Cut(row, 0, 1), " "+glyphBar) || !isMessageRow(row) {
				continue
			}
			// Files and account open with a two-cell gap and then their text;
			// the date sits right-aligned, ending one cell before the edge.
			if c.files > 0 {
				assert.Equalf(t, "  ", ansi.Cut(row, filesAt, filesAt+2), "%s row %d: the files column opens with a gap at %d: %q", where, i, filesAt, row)
			}
			if c.account > 0 {
				assert.Equalf(t, "  ", ansi.Cut(row, accountAt, accountAt+2), "%s row %d: the account column opens with a gap at %d: %q", where, i, accountAt, row)
				assert.NotEqualf(t, " ", ansi.Cut(row, accountAt+2, accountAt+3), "%s row %d: the account label starts at %d: %q", where, i, accountAt+2, row)
			}
			assert.Equalf(t, " ", ansi.Cut(row, dateAt, dateAt+1), "%s row %d: the date column opens with a gap at %d: %q", where, i, dateAt, row)
			assert.NotEqualf(t, " ", ansi.Cut(row, m.width-2, m.width-1), "%s row %d: the date ends one cell before the edge: %q", where, i, row)
			assert.Equalf(t, " ", ansi.Cut(row, m.width-1, m.width), "%s row %d: the last cell is blank", where, i)
		}
	}

	if hasSelection && len(m.messages) > 1 {
		moved := updateModel(t, m, keyRune('j'))
		if moved.listOffset == m.listOffset {
			after := strings.Split(ansi.Strip(moved.View()), "\n")
			for r := g.listTop; r < g.listTop+g.listRows; r++ {
				assert.Equalf(t, ansi.Cut(rows[r], 1, m.width), ansi.Cut(after[r], 1, m.width), "%s: list row %d moved after j", where, r)
			}
		}
	}
}

// isMessageRow tells a message row from a section header, a blank row and
// the loading row: it has a date or sender text past the glyph cell.
func isMessageRow(row string) bool {
	trimmed := strings.TrimSpace(row)
	if trimmed == "" {
		return false
	}
	for _, name := range sectionNames {
		if strings.HasPrefix(trimmed, name+" "+glyphDot) {
			return false
		}
	}
	return !strings.Contains(row, "Loading") && !strings.Contains(row, "Searching")
}

// TestTUISelfCheckCursorMovesStayFast guards the per-key cost of the focus
// box: 60 j presses over the adversarial mailbox (the big HTML message
// included) with the box on must stay well under a second and a half.
func TestTUISelfCheckCursorMovesStayFast(t *testing.T) {
	service := &messageServiceStub{inbox: adversarialMessages()}
	m := testModelWithService(service)
	m.width, m.height = 160, 36
	m.state = stateList
	m.syncContentViewport(true)
	require.Positive(t, browseLayout(m).focusRows, "the focus box is on")

	start := time.Now()
	for i := range 60 {
		key := keyRune('j')
		if (i/len(m.messages))%2 == 1 {
			key = keyRune('k')
		}
		m = updateModel(t, m, key)
		_ = m.View()
	}
	elapsed := time.Since(start)
	assert.Lessf(t, elapsed, perfBudget(1500*time.Millisecond), "60 j presses took %s — the focus excerpt is too slow", elapsed)
}

// TestTUISelfCheckRenderStaysFast guards against per-frame O(n²)/re-parse
// regressions: rendering the full View() many times over a mailbox that
// contains a ~120 KB HTML message must stay well under a second in aggregate.
func TestTUISelfCheckRenderStaysFast(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 40
	m.messages = adversarialMessages()
	m.allMessages = append([]*models.Message{}, m.messages...)
	m.state = stateList
	m.listCursor = 1 // the big HTML message
	m.syncContentViewport(true)

	start := time.Now()
	const frames = 60 // ~ a second of interaction at 60fps
	for range frames {
		_ = m.View()
	}
	elapsed := time.Since(start)

	assert.Lessf(t, elapsed, perfBudget(750*time.Millisecond),
		"%d frames took %s — rendering is too slow (per-frame heavy work?)", frames, elapsed)
}

// styledCellViolations walks one rendered row cell by cell, tracking the SGR
// state, and lists the cells outside [skipFrom, skipTo) that are bold or
// carry a background (48;…, 40–47, 100–107). The colour arguments of
// 38/48/58 are skipped, so a 38;2;1;… foreground never reads as bold.
func styledCellViolations(row string, skipFrom, skipTo int) []string {
	var found []string
	bold, background := false, false
	col := 0
	for _, token := range sgrToken.FindAllStringSubmatch(row, -1) {
		if token[1] == "" && strings.HasPrefix(token[0], "\x1b[") {
			bold, background = false, false
			continue
		}
		if strings.HasPrefix(token[0], "\x1b[") {
			params := strings.FieldsFunc(token[1], func(r rune) bool { return r == ';' || r == ':' })
			for i := 0; i < len(params); i++ {
				switch p := params[i]; {
				case p == "0":
					bold, background = false, false
				case p == "1":
					bold = true
				case p == "22":
					bold = false
				case p == "49":
					background = false
				case p == "38" || p == "48" || p == "58":
					if p == "48" {
						background = true
					}
					if i+1 < len(params) && params[i+1] == "5" {
						i += 2
					} else if i+1 < len(params) && params[i+1] == "2" {
						i += 4
					}
				case len(p) == 2 && p[0] == '4' && p[1] >= '0' && p[1] <= '7',
					len(p) == 3 && strings.HasPrefix(p, "10") && p[2] >= '0' && p[2] <= '7':
					background = true
				}
			}
			continue
		}
		for _, r := range token[0] {
			width := lipgloss.Width(string(r))
			if (col < skipFrom || col >= skipTo) && r != ' ' && bold {
				found = append(found, fmt.Sprintf("bold %q at %d", r, col))
			}
			if (col < skipFrom || col >= skipTo) && background {
				found = append(found, fmt.Sprintf("background at %d", col))
			}
			col += width
		}
	}
	return found
}

// sgrToken splits a row into SGR escapes (group 1 holds the parameters) and
// runs of text.
var sgrToken = regexp.MustCompile("\x1b\\[([0-9;:]*)m|[^\x1b]+")

// TestTUISelfCheckPreviewScreens renders D over B at every self-check size:
// exactly H rows, none wider than W, no raw HTML or control runes; the box
// inside the screen at its geometry, with the subject on its title row; a
// backdrop that is only dimmed (no bold, no background); space closes D and
// enter opens R.
func TestTUISelfCheckPreviewScreens(t *testing.T) {
	forceColorProfile(t)
	for _, size := range selfCheckSizes {
		for _, cursor := range []int{0, 1, 4} {
			service := &messageServiceStub{inbox: adversarialMessages()}
			m := testModelWithService(service)
			m.width, m.height = size.w, size.h
			m.state = stateList
			m.listCursor = cursor
			m.syncContentViewport(true)
			m = updateModel(t, m, spaceKey)
			where := fmt.Sprintf("D[%dx%d cursor=%d]", size.w, size.h, cursor)
			require.Truef(t, m.previewOpen, "%s: space opens D", where)

			view := m.View()
			rows := strings.Split(view, "\n")
			require.Lenf(t, rows, size.h, "%s: rows == H", where)
			assertNoHorizontalOverflow(t, where, view, size.w)
			assertNoRawHTML(t, where, view)
			assertNoControlRunes(t, where, view)

			g := previewGeom(m)
			assert.LessOrEqualf(t, g.left+g.width, size.w, "%s: the box fits the width", where)
			assert.LessOrEqualf(t, g.top+g.height, size.h, "%s: the box fits the height", where)
			if g.height >= 2 && g.width > 0 {
				box := strings.Split(ansi.Strip(m.renderPreviewOverlay()), "\n")
				assert.Lenf(t, box, g.height, "%s: the box is %d rows", where, g.height)
				for i, line := range box {
					assert.Equalf(t, g.width, lipgloss.Width(line), "%s: box row %d is %d wide", where, i, g.width)
				}
				plain := strings.Split(ansi.Strip(view), "\n")
				assert.Equalf(t, glyphCornerTL, ansi.Cut(plain[g.top], g.left, g.left+1), "%s: ╭ at (%d,%d)", where, g.top, g.left)
				if g.showTitle && g.inner >= 20 {
					msg, _ := m.selectedMessagePtr()
					subject := []rune(strings.TrimSpace(msg.Subject))
					want := string(subject[:min(len(subject), 10)])
					assert.Containsf(t, box[1], want, "%s: the title row holds the subject", where)
				}
				for r, row := range rows {
					from, to := 0, 0
					if r >= g.top && r < g.top+g.height {
						from, to = g.left, g.left+g.width
					}
					assert.Emptyf(t, styledCellViolations(row, from, to), "%s: backdrop row %d is only dimmed", where, r)
				}
			}

			// The `:` prompt stays readable on the last row at every height,
			// and D still fits above it.
			prompt := updateModel(t, m, keyRune(':'))
			for _, r := range "inbx" {
				prompt = updateModel(t, prompt, keyRune(r))
			}
			require.Truef(t, prompt.previewOpen && prompt.commandActive, "%s: : opens over D", where)
			promptRows := strings.Split(ansi.Strip(prompt.View()), "\n")
			require.Lenf(t, promptRows, size.h, "%s: rows == H with the prompt", where)
			if size.w >= 8 {
				assert.Containsf(t, promptRows[size.h-1], "inbx", "%s: the prompt row is not under D", where)
			}
			pg := previewGeom(prompt)
			assert.LessOrEqualf(t, pg.top+pg.height, size.h-1, "%s: D leaves the prompt row free", where)

			// A status under D (H < 20) moves into D's key row; the margins of
			// the covered last row stay dimmed backdrop.
			status := m
			status.setOK("Message moved to trash")
			statusRows := strings.Split(status.View(), "\n")
			if sg := previewGeom(status); sg.height >= 2 && sg.top+sg.height > size.h-1 {
				last := statusRows[size.h-1]
				assert.Emptyf(t, styledCellViolations(last, sg.left, sg.left+sg.width), "%s: the covered last row is backdrop", where)
				faint := sgrOpen(lipgloss.NewStyle().Foreground(status.styles.Palette.Faint))
				for _, margin := range []string{ansi.Cut(last, 0, sg.left), ansi.Cut(last, sg.left+sg.width, size.w)} {
					for _, run := range regexp.MustCompile(`(\x1b\[[0-9;]*m)([^\x1b]+)`).FindAllStringSubmatch(margin, -1) {
						if strings.TrimSpace(run[2]) != "" {
							assert.Equalf(t, faint, run[1], "%s: %q beside the box is dimmed", where, run[2])
						}
					}
				}
			}

			closed := updateModel(t, m, spaceKey)
			assert.Falsef(t, closed.previewOpen, "%s: space closes D", where)
			assert.Equalf(t, stateList, closed.state, "%s", where)
			full := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
			assert.Falsef(t, full.previewOpen, "%s: enter leaves D", where)
			assert.Equalf(t, stateContent, full.state, "%s: enter opens R", where)
		}
	}
}

// TestTUISelfCheckPreviewRenderStaysFast: D over the ~120 KB HTML message
// renders from caches, so 60 frames stay as fast as B's.
func TestTUISelfCheckPreviewRenderStaysFast(t *testing.T) {
	service := &messageServiceStub{inbox: adversarialMessages()}
	m := testModelWithService(service)
	m.width, m.height = 160, 36
	m.state = stateList
	m.listCursor = 1 // the big HTML message
	m.syncContentViewport(true)
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)

	start := time.Now()
	const frames = 60
	for range frames {
		_ = m.View()
	}
	elapsed := time.Since(start)
	assert.Lessf(t, elapsed, perfBudget(750*time.Millisecond),
		"%d D frames took %s — D does heavy work per frame", frames, elapsed)
}

// TestTUISelfCheckReaderScreens renders R over the adversarial mailbox at
// every self-check size: exactly H rows, none wider than W, no raw HTML or
// control runes, the key line ending `esc back `, and body text lines of at
// most 100 cells.
func TestTUISelfCheckReaderScreens(t *testing.T) {
	forceColorProfile(t)
	for _, size := range selfCheckSizes {
		for _, cursor := range []int{0, 1, 2, 4} {
			service := &messageServiceStub{inbox: adversarialMessages()}
			m := testModelWithService(service)
			m.width, m.height = size.w, size.h
			m.state = stateList
			m.listCursor = cursor
			m.syncContentViewport(true)
			m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
			where := fmt.Sprintf("R[%dx%d cursor=%d]", size.w, size.h, cursor)
			require.Equalf(t, stateContent, m.state, "%s: enter opens R", where)

			for _, key := range []tea.KeyMsg{{}, keyRune('j'), keyRune('G'), keyRune('t')} {
				step := where
				if key.Type != 0 || len(key.Runes) > 0 {
					m = updateModel(t, m, key)
					step = fmt.Sprintf("%s after %s", where, key.String())
				}
				view := m.View()
				rows := strings.Split(view, "\n")
				require.Lenf(t, rows, size.h, "%s: rows == H", step)
				assertNoHorizontalOverflow(t, step, view, size.w)
				assertNoRawHTML(t, step, view)
				assertNoControlRunes(t, step, view)
				assert.Truef(t, strings.HasSuffix(ansi.Strip(rows[size.h-1]), "esc back "),
					"%s: the key line ends `esc back `: %q", step, ansi.Strip(rows[size.h-1]))
				for i, line := range strings.Split(m.wrappedBody, "\n") {
					assert.LessOrEqualf(t, lipgloss.Width(line), readerTextMax, "%s: body line %d", step, i)
				}
			}
		}
	}
}

// TestTUISelfCheckReaderRails: the conversation of the D fixture draws its
// three rails with ┌ ├ └, and a ten-message thread collapses to five rows
// with a ⋯ row.
func TestTUISelfCheckReaderRails(t *testing.T) {
	m := readerModel(t, 160)
	plain := ansi.Strip(m.View())
	for _, glyph := range []string{glyphRailFirst, glyphRailMiddle, glyphRailLast} {
		assert.Contains(t, plain, " "+glyph+" ", "the rails use %s", glyph)
	}

	long := testModelWithService(&messageServiceStub{inbox: newestFirst(longThread(10))})
	long.width, long.height = 160, 40
	long.state = stateContent
	long.listCursor = 0
	long.syncContentViewport(true)
	g := readerGeom(long)
	assert.Equal(t, 5, g.rails)
	rows := strings.Split(ansi.Strip(long.View()), "\n")
	var rails []string
	for _, row := range rows {
		if strings.HasPrefix(row, "  "+glyphRailFirst) || strings.HasPrefix(row, "  "+glyphRailMiddle) ||
			strings.HasPrefix(row, "▌ "+glyphRailLast) || strings.HasPrefix(row, "  "+glyphRailLast) ||
			strings.HasPrefix(row, "  │ ⋯") {
			rails = append(rails, row)
		}
	}
	require.Len(t, rails, 5, "%q", rails)
	assert.True(t, strings.HasPrefix(rails[1], "  │ ⋯ 6 more"), rails[1])
}

// TestTUISelfCheckReaderRenderStaysFast: 60 R frames on the big HTML message
// stay well under a second.
func TestTUISelfCheckReaderRenderStaysFast(t *testing.T) {
	service := &messageServiceStub{inbox: adversarialMessages()}
	m := testModelWithService(service)
	m.width, m.height = 160, 36
	m.state = stateList
	m.listCursor = 1 // bightml-1
	m.syncContentViewport(true)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateContent, m.state)
	require.Equal(t, "bightml-1", m.currentMessageID())

	start := time.Now()
	const frames = 60
	for range frames {
		_ = m.View()
	}
	elapsed := time.Since(start)
	assert.Lessf(t, elapsed, perfBudget(750*time.Millisecond),
		"%d R frames took %s — R does heavy work per frame", frames, elapsed)
}

// composeSelfCheckScenes are the W screens of S4: a new message, a reply in
// normal and in writing mode, a forward, and the AI block requesting,
// generating and done (collapsed on low terminals).
var composeSelfCheckScenes = []struct {
	name    string
	keys    []tea.KeyMsg
	ask     bool // type a request into the block and send it
	land    bool // feed the answer back
	focused bool // a field row is focused (account or body otherwise)
}{
	{name: "new", keys: []tea.KeyMsg{keyRune('c'), {Type: tea.KeyTab}}, focused: true},
	{name: "reply-normal", keys: []tea.KeyMsg{keyRune('r'), {Type: tea.KeyEsc}}},
	{name: "reply-insert", keys: []tea.KeyMsg{keyRune('r')}},
	{name: "forward", keys: []tea.KeyMsg{keyRune('f')}, focused: true},
	{name: "ai-request", keys: []tea.KeyMsg{keyRune('A')}},
	{name: "ai-generating", keys: []tea.KeyMsg{keyRune('A')}, ask: true},
	{name: "ai-done", keys: []tea.KeyMsg{keyRune('A')}, ask: true, land: true},
}

// TestTUISelfCheckComposeScreens renders W at every self-check size and at
// 110×24: exactly H rows, none wider than W, no control runes, an AI block of
// at most 5 rows, an editor that never runs into the key line, exactly one
// focused `▌` field row when a field has focus, and the sender account in
// the header.
func TestTUISelfCheckComposeScreens(t *testing.T) {
	sizes := append(append([]struct{ w, h int }{}, selfCheckSizes...), struct{ w, h int }{110, 24})
	labels := regexp.MustCompile(`^(▌| )  (to|cc|subject) `)
	for _, size := range sizes {
		for _, scene := range composeSelfCheckScenes {
			service := &messageServiceStub{inbox: adversarialMessages()}
			m := testModelWithService(service)
			m.assistant = &draftAssistantStub{response: &models.GeneratedDraft{Body: "Согласен, спасибо.\nДо встречи."}}
			m.width, m.height = size.w, size.h
			m.state = stateList
			m.listCursor = 2 // cyr-1
			for _, key := range scene.keys {
				m = updateModel(t, m, key)
			}
			where := fmt.Sprintf("W %s[%dx%d]", scene.name, size.w, size.h)
			require.Equalf(t, stateCompose, m.state, "%s: compose is open", where)
			if scene.ask {
				m.aiPromptInput.SetValue("согласиться и уточнить повестку")
				var cmd tea.Cmd
				m, cmd = updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
				require.NotNilf(t, cmd, "%s: enter sends the request", where)
				if scene.land {
					m = updateModel(t, m, cmd())
					require.Equalf(t, aiDone, m.aiBlock, "%s: the draft lands", where)
				}
			}

			view := m.View()
			rows := strings.Split(view, "\n")
			require.Lenf(t, rows, size.h, "%s: rows == H", where)
			assertNoHorizontalOverflow(t, where, view, size.w)
			assertNoControlRunes(t, where, view)

			g := composeGeom(m)
			assert.LessOrEqualf(t, g.aiRows, aiBlockRowsFull, "%s: the AI block is at most 5 rows", where)
			if size.h >= 16 {
				assert.LessOrEqualf(t, headerRows+g.fixedRows()+g.editor, size.h-1,
					"%s: the editor never runs into the key line", where)
				assert.GreaterOrEqualf(t, g.editor, composeMinEditor, "%s: the editor keeps rows", where)
			}
			plain := strings.Split(ansi.Strip(view), "\n")
			if size.w >= 40 && size.h >= 16 {
				focusedRows := 0
				for _, row := range plain[headerRows:min(len(plain), headerRows+1+len(g.fields))] {
					if labels.MatchString(row) && strings.HasPrefix(row, glyphBar) {
						focusedRows++
					}
				}
				want := 0
				if scene.focused {
					want = 1
				}
				assert.Equalf(t, want, focusedRows, "%s: focused field rows", where)
			}
			if size.w >= 60 {
				assert.Containsf(t, plain[0], "from personal", "%s: the header names the sender account", where)
			}
		}
	}
}

// TestTUISelfCheckComposeRenderStaysFast: W draws the body from the value,
// so a keystroke and a frame in a long body must not wrap every line again.
func TestTUISelfCheckComposeRenderStaysFast(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 40
	line := strings.Repeat("Строка длинного письма, которая переносится по словам. ", 4) + "\n"
	m.enterComposeState(&models.Message{AccountID: "personal", Subject: "x", Body: strings.Repeat(line, 1000)}, focusBody)
	m.composeEditing = true
	m.applyComposeFocus()

	start := time.Now()
	const frames = 30
	for index := range frames {
		key := tea.KeyMsg{Type: tea.KeyDown}
		if index%2 == 1 {
			key = keyRune('x')
		}
		m = updateModel(t, m, key)
		_ = m.View()
	}
	elapsed := time.Since(start)
	// Without the wrap cache this took well over 30 s.
	assert.Lessf(t, elapsed, perfBudget(1500*time.Millisecond),
		"%d W keys+frames on a 1000-line body took %s — W wraps the body per frame", frames, elapsed)
}
