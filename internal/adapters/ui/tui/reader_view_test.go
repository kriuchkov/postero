package tui

import (
	"fmt"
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

// readerModel is R at w×36 on the first Inbox message of the D fixture (a
// conversation of three, one link, one file), opened with enter.
func readerModel(t *testing.T, w int) Model {
	t.Helper()
	m, _ := previewModel(t)
	m.width, m.height = w, 36
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateContent, m.state)
	return m
}

// screenRows is the frame as plain rows.
func screenRows(m Model) []string {
	return strings.Split(ansi.Strip(m.View()), "\n")
}

// longThread is a conversation of n messages a day apart, oldest first, as
// threadMessages hands it to the rails.
func longThread(n int) []*models.Message {
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.Local)
	out := make([]*models.Message, 0, n)
	for i := range n {
		out = append(out, &models.Message{
			ID: fmt.Sprintf("long-%02d", i), AccountID: "work", ThreadID: "t-long",
			From: "Ivan <ivan@example.com>", Subject: fmt.Sprintf("Plan %d", i), Body: "text",
			Labels: []string{"inbox"}, Date: base.AddDate(0, 0, i), IsRead: true,
		})
	}
	return out
}

// newestFirst is the inbox order of a thread.
func newestFirst(thread []*models.Message) []*models.Message {
	out := make([]*models.Message, len(thread))
	for i, msg := range thread {
		out[len(thread)-1-i] = msg
	}
	return out
}

func TestThreadRailGlyphs(t *testing.T) {
	thread := conversation()
	rows := threadRailRows([]*models.Message{thread[1], thread[2], thread[0]}, thread[0].ID, 3, previewNow(), nil, false)
	require.Len(t, rows, 3)
	assert.Equal(t, []string{glyphRailFirst, glyphRailMiddle, glyphRailLast}, []string{rows[0].glyph, rows[1].glyph, rows[2].glyph})
	assert.True(t, rows[2].current)
	assert.False(t, rows[0].current || rows[1].current)
	assert.Nil(t, threadRailRows(thread[:1], thread[0].ID, 1, previewNow(), nil, false), "a single message has no rails")

	m := readerModel(t, 160)
	screen := screenRows(m)
	assert.True(t, strings.HasPrefix(screen[4], "  ┌ ○ Анна Петрова"), screen[4])
	assert.True(t, strings.HasPrefix(screen[5], "  ├ ○ me"), screen[5])
	assert.True(t, strings.HasPrefix(screen[6], "▌ └ ● Анна Петрова"), screen[6])
	assert.True(t, strings.HasSuffix(screen[6], "today 14:23 "), screen[6])
	assert.Contains(t, screen[6], "договор_v3.pdf")
}

func TestThreadRailCollapse(t *testing.T) {
	slots := func(n, c int) string {
		var parts []string
		for _, slot := range collapseRail(n, c) {
			if slot.more > 0 {
				parts = append(parts, fmt.Sprintf("+%d", slot.more))
			} else {
				parts = append(parts, strconv.Itoa(slot.index))
			}
		}
		return strings.Join(parts, " ")
	}
	assert.Equal(t, "0 +6 7 8 9", slots(10, 9), "the current one among the last three")
	assert.Equal(t, "0 +6 7 8 9", slots(10, 7))
	assert.Equal(t, "0 1 2 +6 9", slots(10, 1), "the current one among the first three")
	assert.Equal(t, "0 +4 5 +3 9", slots(10, 5), "the current one in the middle")
	assert.Equal(t, "0 1 2 3 4", slots(5, 4), "five or fewer: every row")

	now := previewNow()
	thread := longThread(10)
	rows := threadRailRows(thread, "long-09", 10, now, nil, false)
	require.Len(t, rows, 5)
	assert.Equal(t, 6, rows[1].more)
	assert.Equal(t, glyphRailFirst, rows[0].glyph)
	assert.Equal(t, glyphRailLast, rows[4].glyph)
	assert.True(t, rows[4].current)
	assert.Len(t, threadRailRows(thread[:9], "long-09", 9, now, nil, false), 9, "nine messages show every row")
	assert.Len(t, threadRailRows(thread[:7], "long-09", 7, now, nil, true), 5, "a low terminal collapses longer than five")
	beyond := threadRailRows(thread, "long-09", 60, now, nil, false)
	assert.Equal(t, 56, beyond[1].more, "messages past the load cap count in the more row")

	m := renderRailRow(testModel(), rows[1], 120)
	assert.True(t, strings.HasPrefix(ansi.Strip(m), "  │ ⋯ 6 more"), ansi.Strip(m))

	// In R the long conversation shows its five rows.
	service := &messageServiceStub{inbox: newestFirst(thread)}
	model := testModelWithService(service)
	model.width, model.height = 160, 40
	model.state = stateContent
	model.listCursor = 0
	model.syncContentViewport(true)
	screen := strings.Join(screenRows(model), "\n")
	assert.Contains(t, screen, "⋯ 6 more")
	assert.Contains(t, screen, "THREAD · 10")
}

func TestThreadRailOwnMessageIsMe(t *testing.T) {
	thread := []*models.Message{
		{ID: "a", From: "Ivan <ivan@example.com>", Subject: "Plan", Date: previewNow().Add(-time.Hour)},
		{ID: "b", From: "Me Myself <ME@Example.com>", Subject: "Re: Plan", Date: previewNow()},
	}
	rows := threadRailRows(thread, "a", 2, previewNow(), map[string]bool{"me@example.com": true}, false)
	require.Len(t, rows, 2)
	assert.Equal(t, "Ivan", rows[0].sender)
	assert.Equal(t, "me", rows[1].sender, "own mail reads `me`, whatever the case of the address")
	assert.Equal(t, "today 14:25", rows[1].date)
	assert.Equal(t, "14:25", rows[1].shortDate)
}

func TestReaderTextColumnMax100(t *testing.T) {
	m := testModel()
	m.width, m.height = 220, 40
	m.state = stateContent
	m.messages = []*models.Message{{
		ID: "prose", From: "S <s@example.com>", Subject: "Prose", Date: time.Now(), Labels: []string{"inbox"},
		Body: strings.Repeat("some readable words here ", 60),
	}}
	m.listCursor = 0
	m.syncContentViewport(true)

	width, _ := readerBodyWidth(m)
	assert.Equal(t, readerTextMax, width)
	g := readerGeom(m)
	rows := screenRows(m)
	for r := g.bodyTop; r < g.bodyTop+g.bodyRows; r++ {
		assert.Equal(t, "  ", ansi.Cut(rows[r], 0, 2), "row %d: the text starts at col 2", r)
		assert.LessOrEqual(t, lipgloss.Width(strings.TrimRight(rows[r], " ")), 2+readerTextMax, "row %d: no wider than 100 cells", r)
	}
	for i, line := range strings.Split(m.wrappedBody, "\n") {
		assert.LessOrEqual(t, lipgloss.Width(line), readerTextMax, "line %d", i)
	}
}

func TestReaderSideColumnAt120AndUnderTextBelow(t *testing.T) {
	m := readerModel(t, 120)
	g := readerGeom(m)
	require.True(t, g.sideShown)
	assert.Equal(t, 79, g.textW, "textW = W − 41 at 120")
	assert.Equal(t, readerSideMin, g.sideW)
	rows := screenRows(m)
	for r := g.bodyTop; r < g.bodyTop+g.bodyRows; r++ {
		assert.Equal(t, glyphFrameV, ansi.Cut(rows[r], 81, 82), "row %d: the divider at col 81", r)
	}
	assert.Equal(t, "LINKS", ansi.Cut(rows[g.bodyTop], 84, 89))
	assert.NotContains(t, ansi.Strip(m.wrappedBody), "LINKS", "beside the text, not in it")

	narrow := readerModel(t, 119)
	ng := readerGeom(narrow)
	assert.False(t, ng.sideShown)
	assert.Equal(t, 100, ng.textW)
	body := ansi.Strip(narrow.wrappedBody)
	links, files := strings.Index(body, "\nLINKS"), strings.Index(body, "\nFILES")
	assert.True(t, links > 0 && files > links, "below 120 LINKS, then FILES, follow the text:\n%s", body)
	assert.Contains(t, body, "[1] docs.example.com/v3")
	assert.Contains(t, body, "s save all   v pick one")
	for r, row := range screenRows(narrow) {
		if r >= ng.bodyTop && r < ng.bodyTop+ng.bodyRows {
			assert.NotContains(t, ansi.Cut(row, 2+ng.textW, 119), glyphFrameV, "row %d: no divider", r)
		}
	}

	// No links and no files: no side column, the text stays at 100.
	plain := testModel()
	plain.width, plain.height = 160, 36
	plain.state = stateContent
	plain.messages = []*models.Message{{ID: "p", From: "a@example.com", Subject: "S", Body: "hello", Date: time.Now(), Labels: []string{"inbox"}}}
	plain.listCursor = 0
	plain.syncContentViewport(true)
	assert.False(t, readerGeom(plain).sideShown)
	assert.Equal(t, 100, readerGeom(plain).textW)
}

// readerSideRows are the side column's rows of a frame (after `│  `).
func readerSideRows(m Model) []string {
	g := readerGeom(m)
	rows := screenRows(m)
	var side []string
	for r := g.bodyTop; r < g.bodyTop+g.bodyRows; r++ {
		side = append(side, strings.TrimRight(ansi.Cut(rows[r], 2+g.textW+3, m.width), " "))
	}
	return side
}

func TestReaderMisleadingLinkTwoRows(t *testing.T) {
	forceColorProfile(t)
	m := testModel()
	m.width, m.height = 160, 36
	m.state = stateContent
	m.messages = []*models.Message{{
		ID: "phish", From: "Bank <bank@example.com>", Subject: "Sign", Date: time.Now(), Labels: []string{"inbox"},
		HTML: `<p>See <a href="https://docs.example.com/a">the terms</a> and <a href="https://track.example.net/c?to=cal">calendar.example.com</a>.` +
			` Log in at <a href="https://раураl.com/login">Войти</a>.</p>`,
	}}
	m.listCursor = 0
	m.syncContentViewport(true)

	side := readerSideRows(m)
	assert.True(t, strings.HasPrefix(side[0], "LINKS ") && strings.HasSuffix(side[0], " 3"), side[0])
	assert.Equal(t, "[1] docs.example.com/a", side[1])
	assert.Equal(t, "[2] calendar.example.com (!)", side[2], "the link text names the site it claims")
	assert.Equal(t, "    → track.example.net: text names another site", side[3])
	assert.Equal(t, "[3] раураl.com/login (!)", side[4])
	assert.Equal(t, "    → раураl.com: non-Latin letters in address", side[5])

	danger := sgrOpen(lipgloss.NewStyle().Foreground(m.styles.Palette.Danger))
	raw := strings.Split(m.View(), "\n")
	g := readerGeom(m)
	assert.Contains(t, raw[g.bodyTop+3], danger+"    → track.example.net", "the warning row is in danger")
	assert.Contains(t, raw[g.bodyTop+2], danger+"[2]", "the misleading number is in danger")
	assert.Contains(t, ansi.Strip(m.wrappedBody), "calendar.example.com [2 !]", "the text keeps its inline marker")
}

func TestReaderFilesSizesAlign(t *testing.T) {
	m, service := previewModel(t)
	service.inbox[0].Attachments = append(service.inbox[0].Attachments,
		&models.Attachment{Filename: "сравнение_v2_v3.pdf", MimeType: "application/pdf", Size: 88 * 1024},
		&models.Attachment{Filename: "logo.png", MimeType: "image/png", Size: 1024, Inline: true})
	m.width, m.height = 160, 36
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	side := readerSideRows(m)
	var files []string
	for i, row := range side {
		if strings.HasPrefix(row, "FILES") {
			files = side[i : i+4]
			break
		}
	}
	require.Len(t, files, 4, "%q", side)
	assert.True(t, strings.HasSuffix(files[0], " 2"), "inline parts do not count: %q", files[0])
	assert.True(t, strings.HasPrefix(files[1], "договор_v3.pdf") && strings.HasSuffix(files[1], " 212 KB"), files[1])
	assert.True(t, strings.HasPrefix(files[2], "сравнение_v2_v3.pdf") && strings.HasSuffix(files[2], "  88 KB"), "the smaller size is padded: %q", files[2])
	assert.Equal(t, lipgloss.Width(files[1]), lipgloss.Width(files[2]), "the sizes end in the same column")
	assert.Equal(t, "s save all   v pick one", files[3])
	assert.Equal(t, lipgloss.Width(files[0]), lipgloss.Width(files[1]), "the count ends where the sizes do")
}

func TestReaderEscReturnsToListKeepingSearch(t *testing.T) {
	m := readerModel(t, 160)
	m.searchQuery = "договор"

	// l, →, @ and space do nothing in R.
	for _, key := range []tea.KeyMsg{keyRune('l'), {Type: tea.KeyRight}, keyRune('@'), spaceKey} {
		m = updateModel(t, m, key)
		require.Equal(t, stateContent, m.state, "%q", key.String())
		assert.False(t, m.pickerOpen || m.previewOpen, "%q", key.String())
	}

	// An attachment preview closes first.
	m.preview = &attachmentPreview{messageID: m.currentMessageID(), doc: maildoc.FromText("notes")}
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, m.preview)
	assert.Equal(t, stateContent, m.state, "esc closed the preview, not R")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, m.state, "esc goes back to the list")
	assert.Equal(t, "договор", m.searchQuery, "and keeps the search")

	m, _ = updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Empty(t, m.searchQuery, "the next esc, in the list, clears it")

	// h and ← go back as well.
	for _, key := range []tea.KeyMsg{keyRune('h'), {Type: tea.KeyLeft}} {
		r := readerModel(t, 160)
		r = updateModel(t, r, key)
		assert.Equal(t, stateList, r.state, "%q", key.String())
		assert.Equal(t, "Inbox", r.currentFolder(), "%q does not switch tabs in R", key.String())
	}
}

func TestReaderThreadViewResetOnLeave(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyEsc}, keyRune('h'), {Type: tea.KeyLeft}} {
		m := readerModel(t, 160)
		m = updateModel(t, m, keyRune('t'))
		require.True(t, m.threadView)
		assert.True(t, strings.HasSuffix(screenRows(m)[3], "t thread   j/k in thread "))
		m = updateModel(t, m, key)
		assert.Equal(t, stateList, m.state)
		assert.False(t, m.threadView, "%q resets the conversation view", key.String())
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		assert.True(t, strings.HasSuffix(screenRows(m)[3], "t thread "), "R opens on the message alone")
	}
}

func TestReaderRulerThreadSummary(t *testing.T) {
	m := readerModel(t, 160)
	assert.True(t, strings.HasSuffix(screenRows(m)[1], " thread · 3 messages · 2 people ──"), screenRows(m)[1])

	own := map[string]bool{"me@work.example.com": true, "me@example.com": true}
	people := []*models.Message{
		{From: "Anna <ANNA@example.com>"}, {From: "anna@example.com"}, {From: "me@work.example.com"},
		{From: "Me <me@example.com>"}, {From: "Ivan <ivan@example.com>"},
	}
	assert.Equal(t, 3, readerPeople(people, own), "addresses compare case-insensitively; own ones are one person")

	// A single message keeps B's counts.
	single := testModel()
	single.width, single.height = 160, 36
	single.state = stateContent
	single.listCursor = 0
	single.syncContentViewport(true)
	assert.NotContains(t, screenRows(single)[1], "thread ·")
	assert.Contains(t, screenRows(single)[1], "messages")

	// One sender: `1 person`.
	mates := []*models.Message{
		{ID: "x1", AccountID: "work", ThreadID: "t-x", From: "a@example.com", Subject: "A", Labels: []string{"inbox"}, Date: previewNow()},
		{ID: "x2", AccountID: "work", ThreadID: "t-x", From: "A@example.com", Subject: "B", Labels: []string{"inbox"}, Date: previewNow().Add(-time.Hour)},
	}
	solo := testModelWithService(&messageServiceStub{inbox: mates})
	solo.width, solo.height = 160, 36
	solo.state = stateContent
	solo.listCursor = 0
	solo.syncContentViewport(true)
	assert.True(t, strings.HasSuffix(screenRows(solo)[1], " thread · 2 messages · 1 person ──"), screenRows(solo)[1])
}

func TestReaderMetaRowsKeptLowercase(t *testing.T) {
	now := time.Now()
	msg := &models.Message{
		ID: "meta", AccountID: "personal", From: "List <news@list.example>", To: []string{"me@example.com"},
		Subject: "News", Body: "hi", Date: now,
		Labels: []string{"inbox", models.SnoozedLabel},
		Meta: models.MessageMeta{
			Unsubscribe:  &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true},
			Auth:         &models.AuthResults{DKIM: "pass", DKIMDomain: "list.example"},
			SnoozedUntil: now.Add(48 * time.Hour),
		},
	}
	m := readerWith(&messageServiceStub{inbox: []*models.Message{msg}})
	rows := screenRows(m)
	join := strings.Join(rows, "\n")
	assert.Contains(t, join, "  from     List <news@list.example>")
	assert.Contains(t, join, "  to       me")
	assert.Contains(t, join, "  sender   ✓ verified: DKIM list.example")
	assert.Contains(t, join, "  list     X unsubscribes (one-click)")
	assert.Contains(t, join, "  snoozed  until ")
	for _, gone := range []string{"From:", "Sender:", "List:", "Snoozed:", "Date:", "Mailbox:"} {
		assert.NotContains(t, join, gone)
	}
	// Every value starts in the same column.
	var cols []int
	for _, row := range rows {
		for _, label := range []string{"  from ", "  to ", "  sender ", "  list ", "  snoozed "} {
			if strings.HasPrefix(row, label) {
				cols = append(cols, len([]rune(row))-len([]rune(strings.TrimLeft(row[len(label):], " "))))
			}
		}
	}
	require.Len(t, cols, 5)
	for _, col := range cols {
		assert.Equal(t, cols[0], col)
	}
}

func TestReaderLowTerminalSteps(t *testing.T) {
	thread := newestFirst(longThread(7))
	thread[0].Meta = models.MessageMeta{
		Unsubscribe: &models.Unsubscribe{HTTPS: "https://list.example/u", OneClick: true},
		Auth:        &models.AuthResults{DKIM: "pass", DKIMDomain: "example.com"},
	}
	m := testModelWithService(&messageServiceStub{inbox: thread})
	m.state = stateContent
	m.listCursor = 0
	at := func(h int) readerGeometry {
		m.width, m.height = 160, h
		m.syncContentViewport(true)
		return readerGeom(m)
	}

	full := at(40)
	assert.Equal(t, 7, full.rails)
	assert.True(t, full.rule && full.blankAboveKeys && !full.collapse)
	assert.Equal(t, 2, full.meta)
	assert.GreaterOrEqual(t, full.bodyRows, readerMinBody)

	// Body = H − 3 − 1(blank) − (1+7+3) − 3 − 2 − 1 − 1 = H − 22.
	step1 := at(27)
	assert.True(t, step1.collapse, "first the rails collapse to five rows")
	assert.Equal(t, 5, step1.rails)
	assert.True(t, step1.rule)

	step2 := at(25)
	assert.False(t, step2.rule, "then the rule block shrinks to one blank row")
	assert.False(t, step2.blankAboveKeys, "and the blank row above the keys goes")
	assert.Equal(t, 5, step2.rails)

	step3 := at(20)
	assert.Equal(t, 0, step3.rails, "then the rails hide")
	assert.True(t, step3.thread, "the THREAD row stays")
	assert.Equal(t, 2, step3.meta)

	step4 := at(17)
	assert.Equal(t, 1, step4.meta, "then the meta rows shrink to the first one")
	assert.GreaterOrEqual(t, step4.bodyRows, 5)

	for h := 4; h <= 40; h++ {
		g := at(h)
		rows := screenRows(m)
		require.Len(t, rows, h, "H=%d", h)
		if g.bodyRows > 0 {
			below := 1 // the key line
			if g.blankAboveKeys {
				below++
			}
			assert.Equal(t, h, g.bodyTop+g.bodyRows+below, "H=%d: the body ends where the key line starts", h)
		}
		if h >= 6 {
			assert.Positive(t, g.bodyRows, "H=%d: the body keeps a row", h)
		}
		assert.True(t, strings.HasSuffix(rows[h-1], "esc back "), "H=%d: the key line", h)
	}
}

func TestReaderKeyLineDropOrder(t *testing.T) {
	m := readerModel(t, 160)
	board := " j/k scroll   J/K next   t thread   r reply   R all   f forward   A ai reply   L links   v files   B safe view   D decrypt   a archive   z snooze"
	line := ansi.Strip(renderReaderKeyLine(m, 160))
	assert.True(t, strings.HasPrefix(line, board), line)
	assert.True(t, strings.HasSuffix(line, "esc back "), line)
	assert.Equal(t, 160, lipgloss.Width(line))

	keys := func(width int) []string {
		left, _, _ := strings.Cut(ansi.Strip(renderReaderKeyLine(m, width)), "esc back")
		var out []string
		for part := range strings.SplitSeq(strings.TrimSpace(left), "   ") {
			if key, _, ok := strings.Cut(part, " "); ok {
				out = append(out, key)
			}
		}
		return out
	}
	assert.Equal(t, []string{"j/k", "J/K", "t", "r", "f", "A", "L", "v"}, keys(100), "100 columns drop z, a, D, B and R")
	assert.Equal(t, []string{"j/k", "J/K", "t", "r", "A", "L"}, keys(80))
	assert.Equal(t, []string{"j/k", "J/K", "r"}, keys(50), "the next message outlasts the AI reply")
	assert.Empty(t, keys(12))
	assert.True(t, strings.HasSuffix(ansi.Strip(renderReaderKeyLine(m, 12)), "esc back "), "esc back never goes")

	// A status sits left of `esc back`, 3 cells apart, and pushes keys out.
	m.setOK("Message archived")
	line = ansi.Strip(renderReaderKeyLine(m, 160))
	assert.True(t, strings.HasSuffix(line, "✓ Message archived   esc back "), line)
	assert.NotContains(t, line, "z snooze")
	assert.Contains(t, line, "D decrypt")
	short := ansi.Strip(renderReaderKeyLine(m, 30))
	assert.True(t, strings.HasSuffix(short, "esc back "), short)
	assert.Equal(t, 30, lipgloss.Width(short))

	// The idle sync stamp shows only when it fits beside every key.
	idle := readerModel(t, 160)
	idle.lastSyncAt = previewNow()
	assert.NotContains(t, ansi.Strip(renderReaderKeyLine(idle, 160)), "synced")
	assert.Contains(t, ansi.Strip(renderReaderKeyLine(idle, 190)), "✓ synced")
	assert.Equal(t, ansi.Strip(renderReaderKeyLine(idle, 160)), lastRow(idle.View()))
}

func TestFootnoteColourSurvivesWrap(t *testing.T) {
	colours := readerColours{text: "\x1b[38;5;189m", marker: "\x1b[38;5;111m", warning: "\x1b[38;5;211m", muted: "\x1b[38;5;103m"}
	doc := maildoc.FromHTML(`<p>` + strings.Repeat("слово ", 4) + `<a href="https://track.example.net/c">calendar.example.com</a> end</p>`)
	for width := 20; width <= 40; width++ {
		view := renderReaderDocument(doc, width, false, readerOpts{notes: notesSeparate, colours: colours})
		lines := strings.Split(view.body, "\n")
		for i, line := range lines {
			plain := ansi.Strip(line)
			if !strings.Contains(plain, "[1") && !strings.Contains(plain, "!]") {
				continue
			}
			// The colour in force at the marker is the warning colour.
			raw := line[:strings.Index(line, map[bool]string{true: "[1", false: "!]"}[strings.Contains(plain, "[1")])]
			opened := strings.LastIndex(raw, colours.warning)
			assert.Greaterf(t, opened, strings.LastIndex(raw, colours.text), "w=%d line %d keeps the warning colour: %q", width, i, line)
			assert.Truef(t, strings.HasSuffix(line, "\x1b[39m") || !strings.Contains(line, "\x1b[38"), "w=%d line %d closes its colour: %q", width, i, line)
		}
	}
	// A wrapped `[1 !]` really splits at some width, so the check above ran
	// on both halves.
	split := false
	for width := 20; width <= 40 && !split; width++ {
		body := ansi.Strip(renderReaderDocument(doc, width, false, readerOpts{notes: notesSeparate, colours: colours}).body)
		split = strings.Contains(body, "[1\n") || strings.Contains(body, "\n!]")
	}
	assert.True(t, split, "the marker wraps at one of the widths")
	plainView := renderReaderDocument(doc, 200, false, readerOpts{})
	assert.Contains(t, plainView.text, "\x1b[1m[1 !]\x1b[22m", "without colours `[1 !]` stays bold")
}

// TestReaderFromRowKeepsTheDate guards D31: the from row carries R's only
// date, so a narrow row shortens the date and the address before it drops
// the date. The address keeps its domain whole.
func TestReaderFromRowKeepsTheDate(t *testing.T) {
	msg := &models.Message{
		ID: "gh", AccountID: "work", From: "GitHub <notifications@github.example.com>", To: []string{"me@example.com"},
		Subject: "PR merged", Body: "merged", Labels: []string{"inbox"},
		Date: time.Date(2026, 11, 10, 14, 23, 0, 0, time.Local),
	}
	m := testModelWithService(&messageServiceStub{inbox: []*models.Message{msg}})
	m.now = previewNow
	m.state = stateContent
	m.listCursor = 0
	fromRow := func() string {
		for _, row := range screenRows(m) {
			if strings.HasPrefix(row, "  from") {
				return strings.TrimRight(row, " ")
			}
		}
		return ""
	}
	for w := 60; w <= 160; w++ {
		m.width, m.height = w, 30
		m.syncContentViewport(true)
		row := fromRow()
		require.NotEmpty(t, row, "w=%d", w)
		assert.Truef(t, strings.HasSuffix(row, "Tue 10 Nov 2026 14:23") || strings.HasSuffix(row, "10 Nov 14:23"), "w=%d keeps the date: %q", w, row)
		assert.Containsf(t, row, "@github.example.com", "w=%d keeps the domain: %q", w, row)
	}
	m.width = 60
	m.syncContentViewport(true)
	assert.Equal(t, "  from  GitHub <notific…@github.example.com>  10 Nov 14:23", fromRow())
	m.width = 160
	m.syncContentViewport(true)
	assert.True(t, strings.HasPrefix(fromRow(), "  from  GitHub <notifications@github.example.com> "), fromRow())
	assert.True(t, strings.HasSuffix(fromRow(), "Tue 10 Nov 2026 14:23"), fromRow())

	// The 60×30 reader of the D fixture shows its date as well.
	anna := readerModel(t, 60)
	anna.height = 30
	anna.syncContentViewport(true)
	var row string
	for _, line := range screenRows(anna) {
		if strings.HasPrefix(line, "  from") {
			row = strings.TrimRight(line, " ")
		}
	}
	assert.Equal(t, "  from  Анна Петрова <anna@example.com>       10 Nov 14:23", row)

	// D's from row follows the same order.
	d := ansi.Strip(previewFromRow(m, msg, 44))
	assert.True(t, strings.HasSuffix(d, "10 Nov 14:23"), d)
	assert.Equal(t, "from  noti…@github.example.com  10 Nov 14:23", d, "too narrow for the name: the address stays")
}

// TestFromRowCutsALongNameBeforeDroppingIt is S3-R1-1: a narrow from row of R
// and D cuts a long display name with `…` and keeps ` <…@domain>` and the
// date, rather than dropping the name for the bare address. Only a sender
// with no display name shows the bare address.
func TestFromRowCutsALongNameBeforeDroppingIt(t *testing.T) {
	senders := []struct{ from, name, address string }{
		{"Компания Рога и Копыта <anna@example.com>", "Компания Рога и Копыта", "@example.com>"},
		{"Служба поддержки клиентов <support@shop.example.com>", "Служба поддержки клиентов", "@shop.example.com>"},
		{"Международная ассоциация производителей программного обеспечения <info@example.org>", "Международная ассоциация производителей программного обеспечения", "@example.org>"},
		{"support@shop.example.com", "", "support@shop.example.com"},
	}
	for _, sender := range senders {
		msg := &models.Message{
			ID: "long-name", AccountID: "work", From: sender.from, To: []string{"me@example.com"},
			Subject: "Order", Body: "text", Labels: []string{"inbox"},
			Date: time.Date(2026, 11, 10, 14, 23, 0, 0, time.Local),
		}
		m := testModelWithService(&messageServiceStub{inbox: []*models.Message{msg}})
		m.now = previewNow
		m.state = stateContent
		m.listCursor = 0
		for _, w := range []int{50, 60, 70, 80, 100} {
			m.width, m.height = w, 30
			m.syncContentViewport(true)
			var r string
			for _, row := range screenRows(m) {
				if strings.HasPrefix(row, "  from") {
					r = strings.TrimRight(row, " ")
				}
			}
			inner := previewGeom(m).inner
			d := ansi.Strip(previewFromRow(m, msg, inner))
			for view, row := range map[string]string{"R": r, "D": d} {
				assert.LessOrEqualf(t, lipgloss.Width(row), w, "%s w=%d: %q", view, w, row)
				assert.Truef(t, strings.HasSuffix(row, "Tue 10 Nov 2026 14:23") || strings.HasSuffix(row, "10 Nov 14:23"), "%s w=%d keeps the date: %q", view, w, row)
				assert.Containsf(t, row, sender.address, "%s w=%d keeps the address: %q", view, w, row)
				if sender.name == "" {
					assert.Regexpf(t, `from +support@shop\.example\.com  `, row, "%s w=%d: no name, the bare address", view, w)
					continue
				}
				// A name prefix (at least 4 cells: 3 letters and `…`) comes
				// right after the label, never the bare address.
				prefix := string([]rune(sender.name)[:3])
				assert.Regexpf(t, `from +`+prefix, row, "%s w=%d keeps the name: %q", view, w, row)
				assert.Containsf(t, row, " <", "%s w=%d: the address stays in brackets: %q", view, w, row)
			}
		}
		if sender.name != "" {
			// From 60 columns the name keeps at least 8 cells (a space
			// before the `…` is dropped).
			m.width = 60
			m.syncContentViewport(true)
			d := ansi.Strip(previewFromRow(m, msg, previewGeom(m).inner))
			shown, _, _ := strings.Cut(strings.TrimPrefix(d, "from  "), " <")
			assert.True(t, strings.HasPrefix(sender.name, strings.TrimSuffix(shown, "…")), d)
			assert.GreaterOrEqual(t, lipgloss.Width(shown), 7, d)
		}
	}

	// The reviewer's rows: the name is cut, not dropped, and fills the row.
	msg := &models.Message{
		ID: "anna", AccountID: "work", From: "Компания Рога и Копыта <anna@example.com>", To: []string{"me@example.com"},
		Subject: "Order", Body: "text", Labels: []string{"inbox"},
		Date: time.Date(2026, 11, 10, 14, 23, 0, 0, time.Local),
	}
	m := testModelWithService(&messageServiceStub{inbox: []*models.Message{msg}})
	m.now = previewNow
	m.state = stateContent
	m.listCursor = 0
	m.width, m.height = 60, 30
	m.syncContentViewport(true)
	var row string
	for _, line := range screenRows(m) {
		if strings.HasPrefix(line, "  from") {
			row = strings.TrimRight(line, " ")
		}
	}
	assert.Equal(t, "  from  Компания Рога и… <anna@example.com>   10 Nov 14:23", row)
}

// TestReaderRulerShortForms: the ruler keeps the widest thread form that
// fits, `thread · N messages` before the bare `thread · N`, at every tier.
func TestReaderRulerShortForms(t *testing.T) {
	m := readerModel(t, 160)
	summary := func(room int, wt tier) string { return ansi.Strip(rulerSummary(m, room, wt)) }
	assert.Equal(t, " thread · 3 messages · 2 people ──", summary(40, tierNarrow))
	assert.Equal(t, " thread · 3 messages ──", summary(30, tierNarrow))
	assert.Equal(t, " thread · 3 ──", summary(16, tierNarrow))
	assert.Equal(t, " thread · 3 messages ──", summary(30, tierTiny), "the tiny ruler has the thread too")
	assert.Equal(t, " thread · 3 ──", summary(16, tierTiny))

	m.agent = &agentServiceStub{}
	m.agentPanel.pending = 2
	assert.Equal(t, " ◆ 2 ─ thread · 3 messages ──", summary(35, tierMedium), "the agent form stays, the people go first")
	assert.Equal(t, " ◆ 2 ─ thread · 3 ──", summary(22, tierMedium))
}

// TestReaderLeavingDropsTheThreadStatus: D32 resets the conversation view
// when R is left, so the status no longer says it is shown.
func TestReaderLeavingDropsTheThreadStatus(t *testing.T) {
	m := readerModel(t, 160)
	m = updateModel(t, m, keyRune('t'))
	assert.Equal(t, statusThreadOn, m.statusMessage)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateList, m.state)
	assert.Empty(t, m.statusMessage)
	assert.NotContains(t, lastRow(m.View()), "whole conversation")

	// Another status survives leaving.
	m = readerModel(t, 160)
	m.setOK("Saved")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, "Saved", m.statusMessage)
}

// TestReaderReturnsToTheListWhenItEmpties: spec-rw §1.9, archiving the last
// message from R goes back to the list.
func TestReaderReturnsToTheListWhenItEmpties(t *testing.T) {
	only := &models.Message{
		ID: "only", AccountID: "work", From: "Ivan <ivan@example.com>", Subject: "Plan", Body: "text",
		Labels: []string{"inbox"}, Date: previewNow(),
	}
	m := testModelWithService(&messageServiceStub{inbox: []*models.Message{only}})
	m.width, m.height = 120, 30
	m.state = stateContent
	m.listCursor = 0
	m.syncContentViewport(true)
	m = updateModel(t, m, keyRune('a'))
	assert.Empty(t, m.messages)
	assert.Equal(t, stateList, m.state, "an empty list takes R back to the list")
	assert.NotContains(t, m.View(), "No message selected")
}

// TestReaderActAndAdvanceMarksTheNextRead: archiving or snoozing in R shows
// the next message, and R marks the message it shows read (D18), as D does.
func TestReaderActAndAdvanceMarksTheNextRead(t *testing.T) {
	for _, keys := range [][]tea.KeyMsg{{keyRune('a')}, {keyRune('z'), keyRune('1')}} {
		m := readerWith(&messageServiceStub{inbox: sampleMessages()})
		require.Equal(t, "msg-1", m.currentMessageID())
		for _, key := range keys {
			m = updateModel(t, m, key)
		}
		require.Equal(t, stateContent, m.state, "%v: R shows the next message", keys)
		require.Equal(t, "msg-2", m.currentMessageID(), "%v", keys)
		assert.True(t, m.messages[m.listCursor].IsRead, "%v: the message R now shows is read", keys)
	}
}

// TestReaderEmptiedBySnoozeOrSearchReturnsToTheList: spec-rw §1.9 for every
// way R loses its last message, not only a, d and !.
func TestReaderEmptiedBySnoozeOrSearchReturnsToTheList(t *testing.T) {
	only := &models.Message{
		ID: "only", AccountID: "work", From: "Ivan <ivan@example.com>", Subject: "Plan", Body: "text",
		Labels: []string{"inbox"}, Date: previewNow(),
	}
	m := readerWith(&messageServiceStub{inbox: []*models.Message{only}})
	m = updateModel(t, m, keyRune('z'))
	require.NotNil(t, m.choice)
	m = updateModel(t, m, keyRune('1'))
	assert.Empty(t, m.messages)
	assert.Equal(t, stateList, m.state, "z on the last message takes R back to the list")

	// A search typed in R that finds nothing lands in B's empty state.
	m = readerWith(&messageServiceStub{inbox: sampleMessages()})
	m.allMessages = nil
	m.applyFreshPage(messagesLoadedMsg{targetCursor: -1})
	assert.Equal(t, stateList, m.state, "a reload with no hits takes R back to the list")
	assert.NotContains(t, ansi.Strip(m.View()), "No message selected")
}

// TestReaderFilesAndPanelAgreeOnSizes: FILES and the v panel size a part
// the same way (the store's size, else the loaded data).
func TestReaderFilesAndPanelAgreeOnSizes(t *testing.T) {
	m := readerModel(t, 160)
	assert.Contains(t, strings.Join(screenRows(m), "\n"), "212 KB")
	m = updateModel(t, m, keyRune('v'))
	require.True(t, m.attachmentPanelActive)
	panel := ansi.Strip(m.renderAttachmentPanel())
	assert.Contains(t, panel, "212 KB")
	assert.NotContains(t, panel, " 0 B")

	unsized := []*models.Attachment{{Filename: "a.txt", Data: []byte(strings.Repeat("x", 2048))}}
	infos := attachmentInfos(&models.Message{Attachments: unsized})
	require.Len(t, infos, 1)
	assert.Equal(t, int64(2048), infos[0].Size, "falls back to len(Data)")
}

// TestReaderKeyLineSaysCloseOverAPanel: esc closes a panel over R first, so
// the key line describes the panel (its keys and `esc close`), not R.
func TestReaderKeyLineSaysCloseOverAPanel(t *testing.T) {
	m := readerModel(t, 160)
	for _, key := range []tea.KeyMsg{keyRune('L'), keyRune('v')} {
		opened := updateModel(t, m, key)
		row := lastRow(opened.View())
		assert.True(t, strings.HasPrefix(row, " j/k move   enter open   "), "%s: %q", key, row)
		assert.Contains(t, row, "esc close", "%s", key)
		assert.NotContains(t, row, "t thread", "%s: R's keys are not offered under the panel", key)
		closed := updateModel(t, opened, tea.KeyMsg{Type: tea.KeyEsc})
		assert.Equal(t, stateContent, closed.state)
		assert.True(t, strings.HasSuffix(lastRow(closed.View()), "esc back "), lastRow(closed.View()))
	}
}
