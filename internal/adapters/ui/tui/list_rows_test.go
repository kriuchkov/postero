package tui

import (
	"context"
	"strconv"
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

// boardNow is the boards' moment: Tue 10 Nov 2026 14:25.
func boardNow() time.Time { return time.Date(2026, time.November, 10, 14, 25, 0, 0, time.UTC) }

// boardModel is a model pinned to boardNow, w×h, over messages.
func boardModel(w, h int, messages ...*models.Message) Model {
	m := testModel()
	m.now = boardNow
	m.width, m.height = w, h
	m.messages = messages
	m.allMessages = append([]*models.Message{}, messages...)
	m.listCursor = 0
	return m
}

func dayMessage(id string, daysAgo, hh, mm int) *models.Message {
	now := boardNow()
	return &models.Message{
		ID: id, AccountID: "personal", ThreadID: "t-" + id,
		From: "Sender " + id + " <" + id + "@example.com>", Subject: "Subject " + id, Body: "Body " + id,
		Labels: []string{"inbox"}, IsRead: true,
		Date: time.Date(now.Year(), now.Month(), now.Day()-daysAgo, hh, mm, 0, 0, time.UTC),
	}
}

// listLines renders the list of m at w×h as plain rows.
func listLines(m Model, w, h int) []string {
	return strings.Split(ansi.Strip(renderList(m, w, h)), "\n")
}

func TestSectionsTodayYesterdayEarlier(t *testing.T) {
	m := boardModel(160, 36,
		dayMessage("a", 0, 14, 23), dayMessage("b", 0, 0, 0),
		dayMessage("c", 1, 23, 59), dayMessage("d", 1, 0, 0),
		dayMessage("e", 2, 23, 59), dayMessage("f", 40, 9, 0),
	)
	rows := buildListRows(m)
	var labels []string
	for _, row := range rows {
		switch row.kind {
		case listRowSection:
			labels = append(labels, row.label)
		case listRowBlank:
			labels = append(labels, "")
		case listRowMessage:
			labels = append(labels, m.messages[row.msgIndex].ID)
		}
	}
	assert.Equal(t, []string{
		"TODAY · 2", "a", "b", "",
		"YESTERDAY · 2", "c", "d", "",
		"EARLIER · 2", "e", "f",
	}, labels)

	lines := listLines(m, 160, 20)
	assert.Equal(t, " TODAY · 2", strings.TrimRight(lines[1], " "), "the first section follows the column header")
	assert.Empty(t, strings.TrimSpace(lines[4]), "one blank row before the next section")
	assert.Equal(t, " YESTERDAY · 2", strings.TrimRight(lines[5], " "))
}

func TestSectionCountPlusWhenMorePages(t *testing.T) {
	m := boardModel(160, 36, dayMessage("a", 0, 10, 0), dayMessage("b", 3, 10, 0), dayMessage("c", 4, 10, 0))
	m.hasMoreMessages = true
	var labels []string
	for _, row := range buildListRows(m) {
		if row.kind == listRowSection {
			labels = append(labels, row.label)
		}
	}
	assert.Equal(t, []string{"TODAY · 1", "EARLIER · 2+"}, labels, "only the last section gets the +")

	m.hasMoreMessages = false
	assert.Equal(t, "EARLIER · 2", buildListRows(m)[3].label)
}

func TestRowGlyphPriorityAndTabSuppression(t *testing.T) {
	m := boardModel(160, 36)
	p := m.styles.Palette
	snoozed := &models.Message{ID: "z", IsRead: true, Labels: []string{models.SnoozedLabel}, Meta: models.MessageMeta{SnoozedUntil: boardNow().Add(time.Hour)}}
	outbox := &models.Message{ID: "o", IsRead: true, Labels: []string{models.OutboxLabel}, Meta: models.MessageMeta{SendAt: boardNow()}}
	invite := &models.Message{ID: "i", Meta: models.MessageMeta{Calendar: &models.CalendarEvent{Method: "REQUEST", UID: "u", Organizer: "o@example.com"}}}
	spamUnread := &models.Message{ID: "s", IsSpam: true}

	folder := func(name string) int { return indexFold(m.sidebarItems, name) }
	m.sidebarItems = append([]string{}, folderMailboxes...)
	cases := []struct {
		folder string
		msg    *models.Message
		glyph  string
		color  lipgloss.TerminalColor
	}{
		{"Inbox", snoozed, glyphSnoozed, p.Snooze},
		{"Snoozed", snoozed, "", p.Text},
		{"Inbox", outbox, glyphOutbox, p.Snooze},
		{"Outbox", outbox, "", p.Text},
		{"Inbox", invite, glyphWaiting, p.Highlight},
		{"Inbox", spamUnread, glyphWarn, p.Danger},
		{"Spam", spamUnread, glyphUnread, p.Primary},
	}
	for _, tc := range cases {
		m.sidebarCursor = folder(tc.folder)
		glyph, color := rowGlyph(m, tc.msg)
		assert.Equal(t, tc.glyph, glyph, "%s in %s", tc.msg.ID, tc.folder)
		assert.Equal(t, tc.color, color, "%s in %s", tc.msg.ID, tc.folder)

		row := ansi.Strip(renderMessageRow(m, tc.msg, listRowColumns(m, 160), listCursorNone))
		want := tc.glyph
		if want == "" {
			want = " "
		}
		assert.Equal(t, want, string([]rune(row)[1]), "the row's glyph column (%s in %s)", tc.msg.ID, tc.folder)
	}

	// Unread rows are bold whichever glyph wins.
	forceColorProfile(t)
	m.sidebarCursor = folder("Inbox")
	row := renderMessageRow(m, &models.Message{ID: "x", From: "Bold Sender", Subject: "Bold", Meta: invite.Meta}, listRowColumns(m, 160), listCursorNone)
	assert.Contains(t, row, lipgloss.NewStyle().Foreground(p.Text).Bold(true).Render("Bold Sender"))
}

func TestSubjectCellCutsPreviewBeforeHints(t *testing.T) {
	m := boardModel(100, 30)
	invite := &models.Message{
		ID: "inv", From: "Игорь Смирнов <igor@example.com>", Subject: "Встреча в четверг в 15:00",
		Body: "Привет!", IsRead: true, Date: boardNow(),
		Meta: models.MessageMeta{Calendar: &models.CalendarEvent{
			Method: "REQUEST", UID: "u", Organizer: "igor@example.com",
			Start: time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC), End: time.Date(2026, 11, 12, 16, 0, 0, 0, time.UTC),
		}},
	}
	list := &models.Message{
		ID: "list", From: "Go Weekly <go@example.com>", Subject: "Issue #612: generics in practice",
		Body: "This week: iterators, range-over-func, and generics in the standard library.", IsRead: true, Date: boardNow(),
		Meta: models.MessageMeta{Unsubscribe: &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true}},
	}

	wide := ansi.Strip(renderMessageRow(m, invite, listRowColumns(m, 160), listCursorNone))
	assert.Contains(t, wide, "Встреча в четверг в 15:00 — invitation: Thu 12 Nov 15:00–16:00 · I answer")

	for _, w := range []int{100, 120} {
		row := ansi.Strip(renderMessageRow(m, invite, listRowColumns(m, w), listCursorNone))
		assert.Contains(t, row, "… · I answer", "w=%d: the preview is cut, the hint survives: %q", w, row)
		row = ansi.Strip(renderMessageRow(m, list, listRowColumns(m, w), listCursorNone))
		assert.Contains(t, row, "… · X unsubscribe", "w=%d: %q", w, row)
	}

	// Too narrow for any preview: the hint follows the subject when it fits.
	c := listRowColumns(m, 160)
	parts := subjectCellParts(m, invite, c, lipgloss.Width("Встреча в четверг в 15:00 · I answer")+1)
	assert.Equal(t, "Встреча в четверг в 15:00 · I answer", partsText(parts))

	// A subject that alone overflows is cut and nothing follows it.
	parts = subjectCellParts(m, invite, c, 12)
	assert.Equal(t, "Встреча в …", partsText(parts))

	// An answered invitation says so, without the hint.
	answered := *invite
	answered.Meta.Calendar = &models.CalendarEvent{Method: "REQUEST", UID: "u", Organizer: "igor@example.com", Response: models.CalendarAccept,
		Start: invite.Meta.Calendar.Start, End: invite.Meta.Calendar.End}
	assert.Contains(t, ansi.Strip(renderMessageRow(m, &answered, c, listCursorNone)), "invitation: Thu 12 Nov 15:00–16:00 · you accepted")

	// Below 100 columns there is no preview and no hint.
	narrow := ansi.Strip(renderMessageRow(m, list, listRowColumns(m, 80), listCursorNone))
	assert.NotContains(t, narrow, "unsubscribe")
	assert.NotContains(t, narrow, "This week")
}

func partsText(parts []rowPart) string {
	var sb strings.Builder
	for _, part := range parts {
		sb.WriteString(part.text)
	}
	return sb.String()
}

func TestDateFormats(t *testing.T) {
	now := boardNow()
	at := func(y int, mo time.Month, d, hh, mm int) time.Time {
		return time.Date(y, mo, d, hh, mm, 0, 0, time.UTC)
	}
	cases := []struct {
		date time.Time
		t    tier
		want string
	}{
		{at(2026, 11, 10, 14, 23), tierWide, "14:23"},
		{at(2026, 11, 9, 18, 20), tierWide, "18:20"},
		{at(2026, 11, 9, 0, 0), tierNarrow, "00:00"},
		{at(2026, 11, 8, 23, 59), tierWide, "08 Nov"},
		{at(2026, 1, 2, 9, 0), tierNarrow, "02 Jan"},
		{at(2025, 12, 31, 9, 0), tierWide, "Dec'25"},
		{at(2025, 12, 31, 9, 0), tierMedium, "Dec'25"},
		{at(2025, 12, 31, 9, 0), tierNarrow, "2025"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, listDate(now, tc.date, tc.t), "%s at tier %d", tc.date, tc.t)
	}

	// The date cell ends one cell before the edge, at every width that has it.
	m := boardModel(160, 36)
	old := dayMessage("old", 400, 9, 0)
	for _, w := range []int{160, 110, 80} {
		row := ansi.Strip(renderMessageRow(m, old, listRowColumns(m, w), listCursorNone))
		want := "Oct'25 "
		if w < 100 {
			want = "2025 "
		}
		assert.True(t, strings.HasSuffix(row, want), "w=%d: %q", w, row)
	}

	// In the mixed-account list an account label fills its column
	// (`  personal`, `  pers`); the date column still opens blank, so an
	// other-year date never runs into it.
	require.True(t, showAccountColumn(m))
	for _, w := range []int{160, 120, 119, 110, 100} {
		c := listRowColumns(m, w)
		require.Positive(t, c.account, "w=%d shows the account column", w)
		row := ansi.Strip(renderMessageRow(m, old, c, listCursorNone))
		dateAt := rowLead + c.from + c.subject + c.files + c.account
		assert.Equal(t, " ", ansi.Cut(row, dateAt, dateAt+1), "w=%d: the date column opens blank: %q", w, row)
		label := "personal"
		if w < 120 {
			label = "pers"
		}
		assert.True(t, strings.HasSuffix(row, label+" Oct'25 "), "w=%d: %q", w, row)
	}
}

func TestFilesColumnWords(t *testing.T) {
	m := boardModel(160, 36)
	c := listRowColumns(m, 160)
	filesAt := rowLead + c.from + c.subject
	cell := func(msg *models.Message) string {
		row := []rune(ansi.Strip(renderMessageRow(m, msg, c, listCursorNone)))
		return strings.TrimSpace(string(row[filesAt : filesAt+c.files]))
	}
	msg := dayMessage("f", 0, 9, 0)
	assert.Empty(t, cell(msg))
	msg.Attachments = []*models.Attachment{{Filename: "договор_v3.pdf"}}
	assert.Equal(t, "pdf", cell(msg))
	msg.Attachments = []*models.Attachment{{Filename: "stand-key.asc"}}
	assert.Equal(t, "1 file", cell(msg))

	// A word wider than the column is cut, so the account and date columns
	// stay where they are.
	many := dayMessage("many", 0, 9, 0)
	for i := range 120 {
		many.Attachments = append(many.Attachments, &models.Attachment{Filename: "f" + strconv.Itoa(i) + ".bin"})
	}
	assert.Equal(t, "120 fil…", cell(many))
	row := ansi.Strip(renderMessageRow(m, many, c, listCursorNone))
	accountAt := filesAt + c.files
	assert.Equal(t, "  personal", ansi.Cut(row, accountAt, accountAt+c.account), row)
	assert.Equal(t, 160, lipgloss.Width(row))
	msg.Attachments = []*models.Attachment{{Filename: "a.pdf"}, {Filename: "b.pdf"}, {Filename: "logo.png", Inline: true}}
	assert.Equal(t, "2 files", cell(msg), "inline parts do not count")
	msg.Attachments = nil
	msg.AttachmentSummary = []models.AttachmentInfo{{Filename: "invite.ics"}}
	assert.Equal(t, "ics", cell(msg), "a search row's summary names the file")
	assert.Nil(t, msg.Attachments, "the summary never becomes loaded attachments")

	// Below 120 columns there is no files column.
	assert.Zero(t, listRowColumns(m, 119).files)
	assert.NotContains(t, ansi.Strip(renderMessageRow(m, msg, listRowColumns(m, 119), listCursorNone)), "ics")
}

func TestAccountAbbreviationCollision(t *testing.T) {
	m := boardModel(110, 30)
	m.accountNames = []string{"work", "personal"}
	assert.Equal(t, "work", accountLabel(m, &models.Message{AccountID: "work"}, tierMedium))
	assert.Equal(t, "pers", accountLabel(m, &models.Message{AccountID: "personal"}, tierMedium))
	assert.Equal(t, "personal", accountLabel(m, &models.Message{AccountID: "personal"}, tierWide))
	assert.Empty(t, accountLabel(m, &models.Message{AccountID: "personal"}, tierNarrow))

	m.accountNames = []string{"personal", "person-2", "work"}
	assert.Equal(t, "per1", accountLabel(m, &models.Message{AccountID: "personal"}, tierMedium))
	assert.Equal(t, "per2", accountLabel(m, &models.Message{AccountID: "person-2"}, tierMedium))
	assert.Equal(t, "work", accountLabel(m, &models.Message{AccountID: "work"}, tierMedium))
	assert.Equal(t, "personal", accountLabel(m, &models.Message{AccountID: "personal"}, tierWide))
	assert.Equal(t, "verylon…", accountLabel(m, &models.Message{AccountID: "verylongname"}, tierWide), "≤ 8 cells")
}

// annaMessage is board B's selected message.
func annaMessage() *models.Message {
	return &models.Message{
		ID: "msg-anna", AccountID: "work", ThreadID: "thread-contract",
		From: "Анна Петрова <anna@example.com>", To: []string{"me@work.example.com"}, Cc: []string{"legal@example.com"},
		Subject: "Ревью договора: правки в п. 4.2",
		HTML: `<p>Привет!</p><p>Посмотри, пожалуйста, правки в пункте 4.2 до пятницы. Мы убрали автопролонгацию ` +
			`и добавили 30 дней на расторжение — см. <a href="https://docs.example.com/contract-v3#4.2">пункт 4.2</a>. ` +
			`Остальные пункты не трогали, сравнение версий — <a href="https://docs.example.com/compare">по ссылке</a>.</p>` +
			`<blockquote><p>Пришли <a href="https://quoted.example.com/x">финальную версию</a>.</p></blockquote>` +
			`<p>Если ок — подпишем в понедельник. Встреча: <a href="https://track.example.net/c">calendar.example.com</a>.</p><p>Анна</p>`,
		Attachments: []*models.Attachment{{Filename: "договор_v3.pdf", Size: 212 * 1024}},
		Labels:      []string{"inbox"}, Date: time.Date(2026, 11, 10, 14, 23, 0, 0, time.UTC),
	}
}

func focusModel(w, h int) Model {
	m := boardModel(w, h, annaMessage(), dayMessage("b", 0, 9, 0))
	m.accountNames = []string{"work", "personal"}
	m.accountEmails = map[string]string{"work": "me@work.example.com", "personal": "me@example.com"}
	m.threadCounts = map[string]int{threadCountKey("work", "thread-contract"): 3}
	m.syncContentViewport(true)
	return m
}

// inReader is m with R open on the selected message.
func inReader(m Model) Model {
	m.state = stateContent
	m.syncContentViewport(true)
	return m
}

// focusRows are the plain rows of the focus box in the full view.
func focusRows(m Model) []string {
	g := browseLayout(m)
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	top := g.keyRow - 1 - g.focusRows
	if !g.blankAboveKeys {
		top++
	}
	return rows[top : top+g.focusRows]
}

func TestFocusBoxTitleCascade(t *testing.T) {
	m := focusModel(160, 36)
	box := focusRows(m)
	assert.Equal(t, " ╭─ focus  Анна Петрова <anna@example.com> → me · cc legal@example.com · work · Tue 10 Nov 14:23 · thread 3 · договор_v3.pdf ", box[0][:len(" ╭─ focus  Анна Петрова <anna@example.com> → me · cc legal@example.com · work · Tue 10 Nov 14:23 · thread 3 · договор_v3.pdf ")])
	assert.True(t, strings.HasSuffix(box[0], "─╮ "), box[0])

	m = focusModel(100, 30)
	box = focusRows(m)
	assert.True(t, strings.HasPrefix(box[0], " ╭─ focus  Анна Петрова → me · work · 14:23 · договор_v3.pdf ─"), "the short form: %q", box[0])

	m = focusModel(60, 30)
	box = focusRows(m)
	assert.True(t, strings.HasPrefix(box[0], " ╭─ focus  Анна Петрова → me · work · 14:23 · договор_v… ─╮ "), "the cut short form: %q", box[0])

	// One account: no account in the title.
	m = focusModel(160, 36)
	m.accountNames = []string{"work"}
	assert.NotContains(t, focusRows(m)[0], "· work ·")

	for _, w := range []int{60, 61, 99, 100, 119, 120, 160, 200} {
		m = focusModel(w, 30)
		for i, row := range focusRows(m) {
			assert.Equal(t, w, lipgloss.Width(row), "w=%d row %d", w, i)
		}
	}
}

func TestFocusBoxFixedHeight(t *testing.T) {
	m := focusModel(160, 36)
	short := dayMessage("short", 0, 8, 0)
	short.Body = "ok"
	m.messages = append(m.messages, short)
	m.allMessages = append(m.allMessages, short)
	m.syncContentViewport(true)

	before := strings.Split(ansi.Strip(m.View()), "\n")
	g := browseLayout(m)
	require.Equal(t, 5, g.focusRows)
	for range 2 {
		m = updateModel(t, m, keyRune('j'))
	}
	require.Equal(t, "short", m.messages[m.listCursor].ID)
	after := strings.Split(ansi.Strip(m.View()), "\n")
	require.Len(t, after, 36)
	box := focusRows(m)
	assert.Contains(t, box[1], "│ ok ")
	assert.Equal(t, " │ "+strings.Repeat(" ", 154)+" │ ", box[2], "a short message pads with blank body rows")
	assert.True(t, strings.HasPrefix(box[4], " ╰"), "the box keeps its 5 rows")
	for row := g.listTop; row < g.listTop+g.listRows; row++ {
		assert.Equal(t, string([]rune(before[row])[1:]), string([]rune(after[row])[1:]), "list row %d does not move", row)
	}
}

func TestFocusBoxHiddenBelow24Rows(t *testing.T) {
	for _, size := range []struct{ w, h int }{{160, 23}, {160, 22}, {100, 16}, {59, 30}} {
		m := focusModel(size.w, size.h)
		view := ansi.Strip(m.View())
		assert.NotContains(t, view, "╭─ focus", "%dx%d", size.w, size.h)
		assert.Zero(t, browseLayout(m).focusRows)
		assert.Nil(t, m.focusLines, "%dx%d: no excerpt is rendered for a hidden box", size.w, size.h)
	}
	for _, size := range []struct{ w, h int }{{160, 24}, {60, 24}, {100, 31}, {100, 32}} {
		m := focusModel(size.w, size.h)
		assert.Contains(t, ansi.Strip(m.View()), "╭─ focus", "%dx%d", size.w, size.h)
		want := 2
		if size.h >= 32 {
			want = 3
		}
		assert.Equal(t, want+2, browseLayout(m).focusRows, "%dx%d", size.w, size.h)
	}
	m := focusModel(160, 36)
	m.messages = nil
	assert.Zero(t, browseLayout(m).focusRows, "no selection, no box")
}

func TestFocusBoxFootnotesMatchReader(t *testing.T) {
	forceColorProfile(t)
	m := focusModel(160, 36)
	reader := inReader(m)
	readerNumbers := footnotePattern.FindAllString(ansi.Strip(reader.wrappedBody), -1)
	require.NotEmpty(t, readerNumbers)

	excerpt := strings.Join(m.focusLines, " ")
	assert.Contains(t, excerpt, "пункт 4.2 [1]")
	assert.Contains(t, excerpt, "по ссылке [2]")
	assert.NotContains(t, excerpt, "финальную версию", "quoted blocks are left out")
	assert.Contains(t, excerpt, "calendar.example.com [4 !]", "the quote's link keeps its number, so the next one is [4] as in the reader")
	assert.Contains(t, ansi.Strip(reader.wrappedBody), "calendar.example.com [4 !]")
	assert.NotContains(t, excerpt, "Part of a conversation", "the thread notice is not message text")
	assert.NotContains(t, excerpt, "Attachments:", "nor is the attachment list")

	box := strings.Join(strings.Split(m.View(), "\n"), "\n")
	marker := lipgloss.NewStyle().Foreground(m.styles.Palette.Primary).Render("[1]")
	assert.Contains(t, box, marker, "markers are the unread colour")
	warning := lipgloss.NewStyle().Foreground(m.styles.Palette.Danger).Render("[4 !]")
	assert.Contains(t, box, warning, "a misleading link's marker is danger, as in R")
	assert.NotContains(t, box, lipgloss.NewStyle().Foreground(m.styles.Palette.Primary).Render("[4 !]"))

	// The last line ends with ` …` when the text goes on.
	m = focusModel(60, 30)
	require.Len(t, m.focusLines, 2)
	assert.True(t, strings.HasSuffix(m.focusLines[1], " …"), m.focusLines[1])
	for _, line := range m.focusLines {
		assert.LessOrEqual(t, lipgloss.Width(line), focusInnerWidth(60))
	}
}

func TestFocusBoxEncryptedMessage(t *testing.T) {
	m := focusModel(160, 36)
	m.messages[0].Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}
	m.messages[0].HTML = ""
	m.messages[0].Body = "-----BEGIN PGP MESSAGE-----\nhQEMA…"
	m.syncContentViewport(true)

	box := focusRows(m)
	assert.Contains(t, box[1], "encrypted — D decrypts it for reading")
	assert.NotContains(t, strings.Join(box, "\n"), "BEGIN PGP")
	assert.Nil(t, m.focusLines)

	// The row above the box shows no armour either.
	row := ansi.Strip(renderMessageRow(m, m.messages[0], listRowColumns(m, 160), listCursorNone))
	assert.Contains(t, row, "— encrypted")
	assert.NotContains(t, row, "BEGIN PGP")
	assert.NotContains(t, ansi.Strip(m.View()), "BEGIN PGP")

	// D decrypts: the box shows the plaintext, not the reader's notice.
	plain := *m.messages[0]
	plain.Body = "the plaintext body"
	m = m.handleDecrypted(decryptedMsg{id: plain.ID, message: &plain})
	excerpt := strings.Join(m.focusLines, " ")
	assert.Contains(t, excerpt, "the plaintext body")
	assert.NotContains(t, excerpt, "Decrypted for reading", "the notice belongs to the reader")
	reader := inReader(m)
	assert.Contains(t, ansi.Strip(reader.wrappedBody), "Decrypted for reading", "R still shows it")
}

// TestFocusBoxIgnoresAttachmentPreview: a text attachment opened in R is the
// reader's alone; back in B the box shows the message's own text.
func TestFocusBoxIgnoresAttachmentPreview(t *testing.T) {
	m := focusModel(160, 36)
	m.state = stateContent
	m.preview = &attachmentPreview{
		messageID: m.messages[0].ID, name: "notes.txt",
		doc: maildoc.FromText("ATTACHMENT CONTENT HERE"),
	}
	m.syncContentViewport(true)
	require.Contains(t, ansi.Strip(m.wrappedBody), "ATTACHMENT CONTENT HERE", "R shows the attachment")
	assert.NotContains(t, strings.Join(m.focusLines, " "), "ATTACHMENT")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyLeft})
	require.Equal(t, stateList, m.state)
	view := ansi.Strip(m.View())
	assert.NotContains(t, view, "ATTACHMENT CONTENT HERE")
	assert.Contains(t, strings.Join(m.focusLines, " "), "Привет!")
}

// TestFocusBoxFollowsCursorAfterRemovingActions: d, a and ! move the cursor
// to the next message; the box follows at once, not when the reload lands.
func TestFocusBoxFollowsCursorAfterRemovingActions(t *testing.T) {
	for _, action := range []repeatableAction{repeatableActionTrash, repeatableActionArchive, repeatableActionSpam} {
		inbox := []*models.Message{annaMessage(), dayMessage("b", 0, 9, 0), dayMessage("c", 0, 8, 0)}
		m := testModelWithService(&messageServiceStub{inbox: inbox})
		m.now = boardNow
		m.width, m.height = 160, 36
		m.state = stateList
		m.messages = append([]*models.Message{}, inbox...)
		m.allMessages = append([]*models.Message{}, inbox...)
		m.syncContentViewport(true)
		require.Equal(t, inbox[0].ID, m.focusFor)

		_ = m.applyRepeatableAction(action, 1)
		require.Equal(t, "b", m.currentMessageID(), "%s: the cursor sits on the next message", action)
		assert.Equal(t, "b", m.focusFor, "%s: the box follows the cursor", action)
		assert.Contains(t, strings.Join(m.focusLines, " "), "Body b", "%s", action)
	}
}

func TestVisualRangeRowsHaveSurface(t *testing.T) {
	forceColorProfile(t)
	m := boardModel(160, 36, dayMessage("a", 0, 12, 0), dayMessage("b", 0, 11, 0), dayMessage("c", 0, 10, 0), dayMessage("d", 0, 9, 0))
	m.state = stateList
	m = updateModel(t, m, keyRune('V'))
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('j'))
	require.True(t, m.visualActive)

	surface := bgParam(t, m.styles.Palette.Surface)
	lines := strings.Split(renderList(m, 160, 10), "\n")
	var filled []int
	for i, line := range lines {
		if strings.Contains(line, surface) {
			filled = append(filled, i)
			assertEveryCellHasBackground(t, line, surface, 160)
		}
	}
	assert.Equal(t, []int{2, 3, 4}, filled, "the range's three rows")
	mutedBar := lipgloss.NewStyle().Background(m.styles.Palette.Surface).Foreground(m.styles.Palette.SubText).Render(glyphBar)
	accentBar := lipgloss.NewStyle().Background(m.styles.Palette.Surface).Foreground(m.styles.Palette.Highlight).Render(glyphBar)
	assert.True(t, strings.HasPrefix(lines[2], mutedBar))
	assert.True(t, strings.HasPrefix(lines[3], mutedBar))
	assert.True(t, strings.HasPrefix(lines[4], accentBar), "the cursor row's bar is accent")
	assert.NotContains(t, lines[5], surface)
}

func TestThreadCountShownFromCache(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "1", AccountID: "work", ThreadID: "th", Subject: "Re: plan", Body: "see you", From: "a@example.com", Labels: []string{"inbox"}, Date: boardNow()},
		{ID: "2", AccountID: "work", ThreadID: "th", Subject: "plan", From: "b@example.com", Labels: []string{"sent"}, Date: boardNow().Add(-time.Hour)},
		{ID: "3", AccountID: "work", ThreadID: "solo", Subject: "alone", From: "c@example.com", Labels: []string{"inbox"}, Date: boardNow().Add(-2 * time.Hour)},
	}}
	m := testModelWithService(service)
	m.now = boardNow
	m.width, m.height = 160, 36
	m.messages = []*models.Message{service.inbox[0], service.inbox[2]}

	row := func() string {
		return ansi.Strip(renderMessageRow(m, m.messages[0], listRowColumns(m, 160), listCursorNone))
	}
	assert.NotContains(t, row(), "(2)", "nothing before the counts land")

	// The counts load in the background after the mailbox counts; View reads
	// the cache and never queries.
	m.threadCountsPage = m.messages
	msg := m.threadCountsCmd()()
	m = updateModel(t, m, msg)
	assert.Contains(t, row(), "Re: plan (2) — see you")
	assert.NotContains(t, ansi.Strip(renderMessageRow(m, m.messages[1], listRowColumns(m, 160), listCursorNone)), "(1)", "a single message shows no count")

	counting := &countingService{messageServiceStub: service}
	m.service = counting
	for range 5 {
		_ = m.View()
	}
	assert.Zero(t, counting.counts, "View never queries")
}

// countingService counts CountMessages calls.
type countingService struct {
	*messageServiceStub

	counts int
}

func (s *countingService) CountMessages(ctx context.Context, criteria models.SearchCriteria) (int, error) {
	s.counts++
	return s.messageServiceStub.CountMessages(ctx, criteria)
}

// TestOwnMailListsWhoItGoesTo: Sent, Drafts and Outbox name the recipient
// (with how many more) under a `to` column, not the user's own address on
// every row; mail the user wrote shown elsewhere has an arrow before it.
func TestOwnMailListsWhoItGoesTo(t *testing.T) {
	m := testModel()
	m.now = func() time.Time { return time.Date(2026, 3, 20, 14, 0, 0, 0, time.UTC) }
	m.width, m.height = 120, 20
	m.state = stateList
	sent := &models.Message{
		ID: "s1", AccountID: "personal", Subject: "Offer", From: "me@example.com",
		To: []string{"Ivan Petrov <ivan@example.com>"}, Cc: []string{"anna@example.com", "me@example.com"},
		Labels: []string{"sent"}, IsRead: true, Date: time.Date(2026, 3, 20, 10, 0, 0, 0, time.UTC),
	}
	empty := &models.Message{
		ID: "d1", AccountID: "personal", Subject: "Idea", From: "me@example.com",
		IsDraft: true, IsRead: true, Date: time.Date(2026, 3, 20, 9, 0, 0, 0, time.UTC),
	}
	m.messages = []*models.Message{sent, empty}
	for index, item := range m.sidebarItems {
		if item == "Sent" {
			m.sidebarCursor = index
		}
	}
	require.Equal(t, "Sent", m.currentFolder())

	lines := ansi.Strip(renderList(m, 120, 10))
	assert.Contains(t, lines, "   to                    subject")
	assert.Contains(t, lines, "Ivan Petrov +1", "the first recipient and how many more; the user is not one of them")
	assert.Contains(t, lines, "(no recipient)")
	assert.NotContains(t, lines, "me@example.com")
	assert.NotContains(t, lines, glyphArrow, "inside Sent every row is a recipient: no arrow")

	m.sidebarCursor = 0
	require.Equal(t, "Inbox", m.currentFolder())
	lines = ansi.Strip(renderList(m, 120, 10))
	assert.Contains(t, lines, "   from                  subject")
	assert.Contains(t, lines, glyphArrow+" Ivan Petrov +1", "sent mail in another view says it went out")
}
