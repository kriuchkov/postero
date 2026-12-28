package tui

import (
	"fmt"
	"regexp"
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

// previewNow is the pinned clock of the D tests (the boards' moment).
func previewNow() time.Time { return time.Date(2026, time.November, 10, 14, 25, 0, 0, time.Local) }

var spaceKey = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}

// previewInbox is a small Inbox in list order (four today, one yesterday);
// previewThreadMates are the rest of the first message's conversation, kept
// outside the Inbox.
func previewInbox() []*models.Message {
	now := previewNow()
	at := func(daysAgo, hh, mm int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()-daysAgo, hh, mm, 0, 0, time.Local)
	}
	// Each message owns its labels: the stub edits them in place.
	inbox := func() []string { return []string{"inbox"} }
	return []*models.Message{
		{
			ID: "d-anna", AccountID: "work", ThreadID: "t-contract",
			From: "Анна Петрова <anna@example.com>", To: []string{"me@work.example.com"}, Cc: []string{"legal@example.com"},
			Subject:     "Ревью договора",
			HTML:        `<p>Привет!</p><p>Правки — см. <a href="https://docs.example.com/v3">пункт 4.2</a>.</p>`,
			Attachments: []*models.Attachment{{Filename: "договор_v3.pdf", MimeType: "application/pdf", Size: 212 * 1024}},
			Labels:      inbox(), Date: at(0, 14, 23),
		},
		{
			ID: "d-github", AccountID: "personal", ThreadID: "t-pr",
			From: "GitHub <notifications@github.example.com>", To: []string{"me@example.com"},
			Subject: "PR #142", Body: "All checks have passed.", Labels: inbox(), Date: at(0, 13, 5),
		},
		{
			ID: "d-ci", AccountID: "work", ThreadID: "t-ci", From: "ci@example.com", To: []string{"me@work.example.com"},
			Subject: "Release 0.9", Body: "Draft attached.", Labels: inbox(), Date: at(0, 11, 40), IsRead: true, IsStarred: true,
		},
		{
			ID: "d-billing", AccountID: "personal", ThreadID: "t-bill", From: "Billing <billing@example.com>",
			Subject: "Invoice", Body: "Invoice attached.", Labels: inbox(), Date: at(0, 9, 12), IsRead: true,
		},
		{
			ID: "d-igor", AccountID: "work", ThreadID: "t-meet", From: "Игорь Смирнов <igor@example.com>",
			Subject: "Встреча", Body: "В четверг.", Labels: inbox(), Date: at(1, 18, 20),
		},
	}
}

func previewThreadMates() []*models.Message {
	now := previewNow()
	return []*models.Message{
		{
			ID: "d-anna-v1", AccountID: "work", ThreadID: "t-contract", From: "Анна Петрова <anna@example.com>",
			Subject: "Договор, первая версия", Body: "v1", Labels: []string{"archive"}, IsRead: true,
			Date: now.AddDate(0, 0, -4),
		},
		{
			ID: "d-anna-reply", AccountID: "work", ThreadID: "t-contract", From: "me@work.example.com",
			Subject: "Re: Договор, первая версия", Body: "ok", Labels: []string{"sent"}, IsRead: true,
			Date: now.AddDate(0, 0, -3),
		},
	}
}

// previewModel is B at 160×36 on the first Inbox message, with the clock
// pinned and the thread mates in the store.
func previewModel(t *testing.T) (Model, *messageServiceStub) {
	t.Helper()
	inbox := previewInbox()
	service := &messageServiceStub{inbox: append(append([]*models.Message{}, inbox...), previewThreadMates()...)}
	m := testModelWithService(service)
	m.messages = inbox
	m.allMessages = append([]*models.Message{}, inbox...)
	m.accountEmails["work"] = "me@work.example.com"
	m.now = previewNow
	m.width, m.height = 160, 36
	m.state = stateList
	m.syncContentViewport(true)
	return m, service
}

// previewRows is D's box as plain rows (border included).
func previewRows(m Model) []string {
	return strings.Split(ansi.Strip(m.renderPreviewOverlay()), "\n")
}

func TestSpaceOpensAndClosesPreview(t *testing.T) {
	openers := []tea.KeyMsg{spaceKey, {Type: tea.KeySpace}, keyRune(' ')}
	closers := []tea.KeyMsg{spaceKey, keyRune(' '), {Type: tea.KeyEsc}, keyRune('q')}
	for _, opener := range openers {
		for _, closer := range closers {
			m, _ := previewModel(t)
			m = updateModel(t, m, opener)
			require.True(t, m.previewOpen, "%q opens D", opener.String())
			assert.Equal(t, stateList, m.state, "D is a flag over the list")
			assert.Contains(t, ansi.Strip(m.View()), "╭", "D draws its frame")

			m, cmd := updateModelWithCmd(t, m, closer)
			assert.False(t, m.previewOpen, "%q closes D", closer.String())
			assert.Equal(t, stateList, m.state)
			assert.Nil(t, cmd, "q closes D and does not quit")
			assert.Equal(t, "d-anna", m.currentMessageID(), "the cursor stays on the message shown")
		}
	}

	// An empty list has nothing to show.
	empty := testModelWithService(&messageServiceStub{})
	empty.messages, empty.allMessages = nil, nil
	empty.width, empty.height = 160, 36
	empty = updateModel(t, empty, spaceKey)
	assert.False(t, empty.previewOpen)
}

func TestPreviewNeighbourMovesCursorAndMarksRead(t *testing.T) {
	m, service := previewModel(t)
	m = updateModel(t, m, spaceKey)
	assert.Equal(t, []string{"d-anna"}, service.markReadCalls, "opening D marks the message read")
	assert.True(t, m.messages[0].IsRead)

	for _, step := range []struct {
		key  tea.KeyMsg
		want string
	}{
		{keyRune('j'), "d-github"},
		{keyRune('j'), "d-ci"},
		{keyRune('k'), "d-github"},
		{keyRune('k'), "d-anna"},
	} {
		m = updateModel(t, m, step.key)
		assert.True(t, m.previewOpen, "%s keeps D open", step.key.String())
		assert.Equal(t, step.want, m.currentMessageID(), "after %s", step.key.String())
		assert.Equal(t, step.want, m.previewFor, "D shows the new message")
	}
	assert.Equal(t, []string{"d-anna", "d-github"}, service.markReadCalls, "each unread neighbour D showed is marked once")
	assert.True(t, m.messages[1].IsRead)
	assert.False(t, m.messages[4].IsRead, "messages D never showed stay unread")

	// k on the first message stays there.
	m = updateModel(t, m, keyRune('k'))
	assert.Equal(t, "d-anna", m.currentMessageID())
	assert.True(t, m.previewOpen)
}

func TestPreviewTitleGlyphShowsStateBeforeMarking(t *testing.T) {
	m, _ := previewModel(t)
	forceColorProfile(t)
	m = updateModel(t, m, spaceKey)
	require.True(t, m.messages[0].IsRead, "D marked the message read")

	rows := previewRows(m)
	assert.True(t, strings.HasPrefix(rows[1], "│ ● Ревью договора"), "the title keeps the unread glyph D found: %q", rows[1])
	title := strings.Split(m.renderPreviewOverlay(), "\n")[1]
	assert.Contains(t, title, sgrOpen(lipgloss.NewStyle().Foreground(m.styles.Palette.Primary))+glyphUnread, "● in the unread colour")

	// The list behind D already shows the message read.
	for row := range strings.SplitSeq(ansi.Strip(m.View()), "\n") {
		if strings.HasPrefix(row, glyphBar) {
			assert.NotContains(t, ansi.Cut(row, 0, 3), glyphUnread, "the selected row lost its ●: %q", row)
		}
	}

	// Opened again, D finds the message read: the glyph column stays, blank,
	// so the subject does not move.
	m = updateModel(t, m, keyRune('q'))
	m = updateModel(t, m, spaceKey)
	assert.True(t, strings.HasPrefix(previewRows(m)[1], "│   Ревью договора"), previewRows(m)[1])
}

func TestPreviewEnterOpensReaderAndEscReturnsToList(t *testing.T) {
	m, service := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, stateContent, m.state, "enter opens R")
	assert.False(t, m.previewOpen, "D closes")
	assert.Equal(t, "d-github", m.currentMessageID(), "R shows the message D showed")
	assert.Contains(t, service.markReadCalls, "d-github")
	assert.NotContains(t, ansi.Strip(m.View()), "space/esc close", "no D frame over R")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, m.state, "esc in R returns to the list")
	assert.False(t, m.previewOpen, "not to D")

	// t in D opens R with the whole conversation.
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('k'))
	m = updateModel(t, m, keyRune('t'))
	assert.Equal(t, stateContent, m.state)
	assert.True(t, m.threadView)
	assert.False(t, m.previewOpen)

	// Every way out of R resets the conversation view (D32): D numbers the
	// links of the message alone, as the L panel opened from it does, so [N]
	// in D and [N] in L open the same URL. The older message of the thread
	// carries a link of its own, which only the thread view would number.
	for _, mate := range service.inbox {
		if mate.ID == "d-anna-v1" {
			mate.HTML = `<p>See <a href="https://other.example.org/first">the first draft</a>.</p>`
		}
	}
	typed := func(keys string) []tea.Msg {
		var out []tea.Msg
		for _, r := range keys {
			out = append(out, keyRune(r))
		}
		return out
	}
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	exits := []struct {
		name string
		keys []tea.Msg
	}{
		{"esc", []tea.Msg{esc}},
		{"h", []tea.Msg{keyRune('h')}},
		{"left", []tea.Msg{tea.KeyMsg{Type: tea.KeyLeft}}},
		// Compose returns to R (D42); esc there leaves R.
		{"c then esc", []tea.Msg{keyRune('c'), esc, esc}},
		{":inbox", append(typed(":inbox"), tea.KeyMsg{Type: tea.KeyEnter})},
		{"gi", typed("gi")},
	}
	for _, exit := range exits {
		for _, key := range exit.keys {
			m = updateModel(t, m, key)
		}
		require.Equal(t, stateList, m.state, exit.name)
		assert.False(t, m.threadView, "%s resets the thread view", exit.name)
		require.Equal(t, "d-anna", m.currentMessageID(), exit.name)

		m = updateModel(t, m, spaceKey)
		m = updateModel(t, m, keyRune('L'))
		require.True(t, m.linkPanelActive, exit.name)
		require.NotEmpty(t, m.previewLinks, exit.name)
		var inD, inL []string
		for _, link := range m.previewLinks {
			inD = append(inD, fmt.Sprintf("[%d] %s", link.number, link.url))
		}
		for _, link := range m.readerLinks {
			inL = append(inL, fmt.Sprintf("[%d] %s", link.number, link.url))
		}
		assert.Equal(t, inD, inL, "%s: the L panel lists D's links under D's numbers", exit.name)
		m = updateModel(t, m, esc)
		m = updateModel(t, m, keyRune('t'))
		require.True(t, m.threadView, exit.name)
		require.Equal(t, stateContent, m.state, exit.name)
	}
}

func TestPreviewBackgroundReloadKeepsShownMessage(t *testing.T) {
	open := func(t *testing.T) (Model, *messageServiceStub) {
		t.Helper()
		m, service := previewModel(t)
		m = updateModel(t, m, spaceKey)
		for range 4 {
			m = updateModel(t, m, keyRune('j'))
		}
		require.Equal(t, "d-igor", m.currentMessageID())
		return m, service
	}
	for name, reload := range map[string]func(Model) (Model, tea.Cmd){
		"plain reload": func(m Model) (Model, tea.Cmd) { return m, m.fetchMessages() },
		"outbox flushed": func(m Model) (Model, tea.Cmd) {
			return m.handleOutboxFlushed(outboxFlushedMsg{report: models.OutboxReport{Sent: 1}})
		},
	} {
		m, service := open(t)
		marked := append([]string{}, service.markReadCalls...)
		m, cmd := reload(m)
		m = runCmd(t, m, cmd)
		assert.True(t, m.previewOpen, name)
		assert.Equal(t, "d-igor", m.currentMessageID(), "%s: D keeps the message it shows", name)
		assert.Equal(t, "d-igor", m.previewFor, name)
		assert.Equal(t, marked, service.markReadCalls, "%s: a reload marks nothing read", name)
	}

	// A reload that loses the shown message closes D instead of landing on
	// another one: an untargeted one, and one aimed at D's own message (a
	// sync completing, an approved agent action), here with D opened straight
	// on d-igor so index 0 is still unread.
	m, service := open(t)
	marked := append([]string{}, service.markReadCalls...)
	service.inbox = service.inbox[:4]
	m = runCmd(t, m, m.fetchMessages())
	assert.False(t, m.previewOpen)
	assert.Equal(t, marked, service.markReadCalls)

	for name, reload := range map[string]func(Model) (Model, tea.Cmd){
		"sync completed":  func(m Model) (Model, tea.Cmd) { return updateModelWithCmd(t, m, syncCompletedMsg{}) },
		"targeted reload": func(m Model) (Model, tea.Cmd) { return m, m.fetchMessagesForID(m.currentMessageID()) },
	} {
		direct, store := previewModel(t)
		direct.listCursor = 4
		direct.syncContentViewport(true)
		direct = updateModel(t, direct, spaceKey)
		require.Equal(t, "d-igor", direct.currentMessageID(), name)
		before := append([]string{}, store.markReadCalls...)

		direct, cmd := reload(direct)
		direct = runCmd(t, direct, cmd)
		assert.True(t, direct.previewOpen, "%s: D stays open while its message is there", name)
		assert.Equal(t, "d-igor", direct.currentMessageID(), name)

		kept := store.inbox[:0:0]
		for _, msg := range store.inbox {
			if msg.ID != "d-igor" {
				kept = append(kept, msg)
			}
		}
		store.inbox = kept
		direct, cmd = reload(direct)
		direct = runCmd(t, direct, cmd)
		assert.False(t, direct.previewOpen, "%s: D closes when its message is gone", name)
		assert.Equal(t, before, store.markReadCalls, "%s: nothing else is marked read", name)
	}
}

func TestPreviewKeepsPromptRowBelowTwentyRows(t *testing.T) {
	for _, size := range [][2]int{{160, 18}, {100, 16}, {80, 18}, {50, 18}, {100, 19}} {
		m, _ := previewModel(t)
		m = updateModel(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = updateModel(t, m, spaceKey)
		m = updateModel(t, m, keyRune(':'))
		require.True(t, m.commandActive)
		for _, r := range "inbx" {
			m = updateModel(t, m, keyRune(r))
		}
		require.True(t, m.previewOpen)
		rows := strings.Split(ansi.Strip(m.View()), "\n")
		require.Len(t, rows, size[1])
		assert.Contains(t, rows[size[1]-1], "inbx", "%dx%d: the prompt stays readable over D", size[0], size[1])
		assert.Contains(t, ansi.Strip(m.View()), "╰", "%dx%d: D keeps its bottom border", size[0], size[1])
	}
}

func TestPreviewStatusBesideBoxStaysDimmed(t *testing.T) {
	m, _ := previewModel(t)
	forceColorProfile(t)
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 160, Height: 18})
	m = updateModel(t, m, spaceKey)
	m.setOK("Message moved to trash")
	rows := strings.Split(m.View(), "\n")
	assert.Contains(t, ansi.Strip(rows[len(rows)-2]), "Message moved to trash", "the status shows in D's key row")
	// Row H−1 lies under the box: its margins are dimmed backdrop, with no
	// undimmed fragment of the status beside the border.
	g := previewGeom(m)
	last := rows[len(rows)-1]
	faint := sgrOpen(lipgloss.NewStyle().Foreground(m.styles.Palette.Faint))
	for _, margin := range []string{ansi.Cut(last, 0, g.left), ansi.Cut(last, g.left+g.width, m.width)} {
		for _, run := range regexp.MustCompile(`(\x1b\[[0-9;]*m)([^\x1b]+)`).FindAllStringSubmatch(margin, -1) {
			if strings.TrimSpace(run[2]) != "" {
				assert.Equal(t, faint, run[1], "%q in margin %q is drawn faint", run[2], margin)
			}
		}
	}
}

func TestPreviewGThenCloseKeyCloses(t *testing.T) {
	for _, closer := range []tea.KeyMsg{{Type: tea.KeyEsc}, spaceKey, keyRune('q')} {
		m, _ := previewModel(t)
		m = updateModel(t, m, spaceKey)
		m = updateModel(t, m, keyRune('g'))
		m = updateModel(t, m, closer)
		assert.False(t, m.previewOpen, "g then %s closes D", closer.String())
	}
	// g followed by an action key is a g chord and is swallowed: ga never
	// archives.
	m, service := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('g'))
	m = updateModel(t, m, keyRune('a'))
	assert.True(t, m.previewOpen)
	assert.Empty(t, service.archiveCalls)
}

func TestPreviewAIWithoutAssistantKeepsPreview(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('A'))
	assert.True(t, m.previewOpen, "A without an assistant leaves D open")
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "AI drafting is not configured")
}

func TestPreviewSetupAndDemoClosePreview(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m.enterSetupState()
	assert.False(t, m.previewOpen, "the setup wizard closes D")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, m.state)
	assert.False(t, m.previewOpen, "skipping setup lands on plain B")
	assert.NotContains(t, ansi.Strip(m.View()), "space/esc close")

	m, _ = previewModel(t)
	m = updateModel(t, m, spaceKey)
	next, _ := m.enterDemoMode()
	assert.False(t, next.(Model).previewOpen, "demo mode closes D")
}

func TestPreviewTextAttachmentOpensReader(t *testing.T) {
	m, service := previewModel(t)
	m.messages[0].Attachments = append(m.messages[0].Attachments,
		&models.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("line one")})
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('v'))
	require.True(t, m.attachmentPanelActive)
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, stateContent, m.state, "the text shows in R")
	assert.False(t, m.previewOpen)
	assert.Equal(t, "d-anna", m.currentMessageID())
	assert.Contains(t, ansi.Strip(m.wrappedBody), "Attachment notes.txt")
	assert.Contains(t, ansi.Strip(m.wrappedBody), "line one")
	assert.Equal(t, []string{"d-anna"}, service.markReadCalls)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateContent, m.state, "esc goes back to the message first")
	assert.Nil(t, m.preview)
}

func TestPreviewMarkReadUpdatesRulerUnread(t *testing.T) {
	m, _ := previewModel(t)
	m.mailboxCounts = mailboxCountsMsg{scopeKey: m.currentMessageScopeKey(), total: 5, unread: 3, valid: true}
	m = updateModel(t, m, spaceKey)
	assert.Equal(t, 2, m.mailboxCounts.unread, "D marked Анна read")
	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, 1, m.mailboxCounts.unread)
	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, 1, m.mailboxCounts.unread, "a read message changes nothing")
}

func TestPreviewSideColumnEndsWithMoreRow(t *testing.T) {
	m, _ := previewModel(t)
	m.assistant = &draftAssistantStub{}
	for _, size := range [][2]int{{160, 18}, {160, 19}, {160, 20}, {120, 22}, {160, 24}} {
		m = updateModel(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if !m.previewOpen {
			m = updateModel(t, m, spaceKey)
		}
		g := previewGeom(m)
		require.True(t, g.two)
		side := previewSideColumn(m, g)
		require.LessOrEqual(t, len(side), g.bodyRows, "%dx%d", size[0], size[1])
		full := previewSections(m, g.rightW)
		if len(full) > g.bodyRows+1 {
			last := ansi.Strip(side[len(side)-1])
			assert.True(t, strings.HasPrefix(last, "⋯ "), "%dx%d: the column ends in ⋯ N more: %q", size[0], size[1], last)
			assert.Contains(t, last, " more")
		}
		for i, row := range side {
			plain := ansi.Strip(row)
			for _, header := range []string{"LINKS", "FILES", "THREAD", "AI"} {
				if strings.HasPrefix(plain, header) {
					assert.Less(t, i+1, len(side), "%dx%d: %s has a row under it", size[0], size[1], header)
					if i+1 < len(side) {
						assert.NotContains(t, ansi.Strip(side[i+1]), "⋯", "%dx%d: %s has a row under it", size[0], size[1], header)
					}
				}
			}
		}
	}
}

func TestPreviewActionsActOnShownMessage(t *testing.T) {
	m, service := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('j')) // D shows GitHub

	m = updateModel(t, m, keyRune('a'))
	assert.Equal(t, []string{"d-github"}, service.archiveCalls, "a archives the message D shows")
	assert.True(t, m.previewOpen, "D stays open")
	assert.Equal(t, "d-ci", m.currentMessageID(), "D shows the next message")
	assert.Equal(t, "d-ci", m.previewFor)
	assert.True(t, strings.HasPrefix(previewRows(m)[1], "│ ★ Release 0.9"), previewRows(m)[1])

	m, undo := updateModelWithCmd(t, m, keyRune('d'))
	require.NotNil(t, undo)
	assert.Equal(t, []string{"d-ci"}, service.toggleDeleteCalls, "d trashes the message D shows")
	assert.True(t, m.previewOpen)
	assert.Equal(t, "d-billing", m.currentMessageID())
	require.NotNil(t, m.pendingUndo)

	m, reload := updateModelWithCmd(t, m, keyRune('u'))
	assert.Equal(t, "Undo applied", m.statusMessage)
	m = runCmd(t, m, reload)
	assert.True(t, m.previewOpen, "undo keeps D open")
	assert.Equal(t, "d-ci", m.currentMessageID(), "D shows the restored message")

	m = updateModel(t, m, keyRune('z'))
	require.NotNil(t, m.choice, "z asks when to snooze")
	assert.True(t, m.previewOpen, "the prompt opens over D")
	view := ansi.Strip(m.View())
	assert.Contains(t, view, "space/esc close")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Nil(t, m.choice)
	assert.True(t, m.previewOpen, "esc closes the prompt, not D")
}

func TestPreviewClosesWhenListEmpties(t *testing.T) {
	m, _ := previewModel(t)
	only := m.messages[1]
	m.messages = []*models.Message{only}
	m.allMessages = []*models.Message{only}
	m.listCursor = 0
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)

	m = updateModel(t, m, keyRune('a'))
	assert.Empty(t, m.messages)
	assert.False(t, m.previewOpen, "D closes when nothing is left to show")

	// A reload that comes back empty closes it too.
	m, _ = previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, messagesLoadedMsg{messages: nil})
	assert.False(t, m.previewOpen)
	assert.Equal(t, stateList, m.state)
}

func TestPreviewLinksPanelStacksAbove(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m = updateModel(t, m, keyRune('L'))
	assert.True(t, m.linkPanelActive, "L opens the link panel")
	assert.True(t, m.previewOpen, "over D")
	assert.Equal(t, "d-anna", m.currentMessageID(), "L is not the list's viewport bottom inside D")
	view := ansi.Strip(m.View())
	assert.Regexp(t, `LINKS +1 `, view)
	assert.Contains(t, view, "space/esc close", "D stays under the panel")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.False(t, m.linkPanelActive)
	assert.True(t, m.previewOpen, "closing the panel returns to D")

	m = updateModel(t, m, keyRune('v'))
	assert.True(t, m.attachmentPanelActive, "v opens the files over D")
	assert.True(t, m.previewOpen)
	assert.Regexp(t, `FILES +1 `, ansi.Strip(m.View()))
}

func TestPreviewSwallowsUnlistedKeys(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	for _, key := range []tea.KeyMsg{
		keyRune('/'), keyRune('@'), keyRune('?'), {Type: tea.KeyLeft}, {Type: tea.KeyRight},
		keyRune('h'), keyRune('l'), keyRune('V'), keyRune('H'), keyRune('M'), keyRune('3'), keyRune('0'),
		keyRune('n'), keyRune('$'), keyRune('g'), keyRune('i'), keyRune('g'), keyRune('o'),
	} {
		m = updateModel(t, m, key)
		assert.Truef(t, m.previewOpen, "%q keeps D open", key.String())
		assert.Equalf(t, stateList, m.state, "%q", key.String())
		assert.Equalf(t, "d-anna", m.currentMessageID(), "%q does not move the list", key.String())
		assert.Equalf(t, "Inbox", m.currentFolder(), "%q does not switch the tab", key.String())
		assert.False(t, m.searchActive || m.pickerOpen || m.helpOpen || m.visualActive, key.String())
	}
	assert.Empty(t, m.pendingCount, "digits are no count inside D")

	// A count before j is ignored: j shows exactly the next message.
	m = updateModel(t, m, keyRune('3'))
	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, "d-github", m.currentMessageID())
}

func TestPreviewComposeClosesOverlay(t *testing.T) {
	for _, key := range []tea.KeyMsg{keyRune('r'), keyRune('R'), keyRune('f'), keyRune('c')} {
		m, _ := previewModel(t)
		m = updateModel(t, m, spaceKey)
		m = updateModel(t, m, key)
		assert.Equal(t, stateCompose, m.state, "%q opens compose", key.String())
		assert.False(t, m.previewOpen, "%q closes D", key.String())

		// Leaving compose shows the list, not D.
		_ = m.closeComposeToOrigin(statusKindInfo, "Compose cancelled")
		assert.Equal(t, stateList, m.state)
		assert.False(t, m.previewOpen)
		assert.NotContains(t, ansi.Strip(m.View()), "space/esc close")
	}

	// enterComposeState itself drops D, whatever opened compose.
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	m.enterComposeState(&models.Message{AccountID: "personal"}, 0)
	assert.False(t, m.previewOpen)
}

func TestPreviewPositionLabel(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	assert.Equal(t, "1 of 4 today", previewPosition(m))
	assert.Contains(t, previewRows(m)[1], "1 of 4 today · j/k neighbour     space/esc close")

	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, "2 of 4 today", previewPosition(m))
	for range 3 {
		m = updateModel(t, m, keyRune('j'))
	}
	assert.Equal(t, "d-igor", m.currentMessageID())
	assert.Equal(t, "1 of 1 yesterday", previewPosition(m))
	assert.Contains(t, previewRows(m)[1], "1 of 1 yesterday")
}

func TestPreviewKeyRowFitRules(t *testing.T) {
	m, _ := previewModel(t)
	m.assistant = &draftAssistantStub{}
	m = updateModel(t, m, spaceKey)
	row := func(m Model, inner int) string {
		g := previewGeom(m)
		g.inner = inner
		line := ansi.Strip(previewKeyRow(m, g))
		require.Equal(t, inner, lipgloss.Width(line), "the key row fills the inner width")
		return line
	}

	all := "j/k neighbour   r reply   R all   f forward   a archive   d trash   z snooze   p pin   A ai reply   L links   v files"
	wide := row(m, 180)
	assert.True(t, strings.HasPrefix(wide, all), wide)
	assert.True(t, strings.HasSuffix(wide, "enter full screen   space close"), wide)

	// At 140 the long form leaves no 3-cell gap, so the right group shortens,
	// and p, the first key to go, gives way.
	board := row(m, 140)
	assert.True(t, strings.HasPrefix(board, strings.Replace(all, "   p pin", "", 1)), board)
	assert.True(t, strings.HasSuffix(board, "enter full   space close"), board)

	// Narrower, the keys go in order: p, v, L, z, R, f, d, A, I, j/k; r and a
	// stay.
	labels := map[string]string{
		"p": "p pin", "v": "v files", "L": "L links", "z": "z snooze", "R": "R all", "f": "f forward",
		"d": "d trash", "A": "A ai reply", "j/k": "j/k neighbour",
	}
	previous := len(all)
	for _, inner := range []int{130, 120, 110, 100, 90, 80, 70, 60, 50} {
		line := row(m, inner)
		assert.True(t, strings.HasSuffix(line, "enter full   space close"), line)
		assert.Contains(t, line, "r reply", "r stays")
		assert.Contains(t, line, "a archive", "a stays")
		left := strings.TrimSpace(strings.TrimSuffix(line, "enter full   space close"))
		assert.LessOrEqual(t, len(left), previous, "a narrower row never shows more")
		previous = len(left)
		dropped := true
		for _, name := range previewKeyDropOrder {
			label, shown := labels[name]
			if !shown {
				continue // I shows only for an invitation awaiting an answer
			}
			present := strings.Contains(line, label)
			if present {
				dropped = false
			} else {
				assert.True(t, dropped, "%d: %q is gone while an earlier-dropped key stays: %q", inner, name, line)
			}
		}
	}
	assert.Equal(t, "j/k neighbour   r reply   a archive   A ai reply", strings.TrimSpace(strings.TrimSuffix(row(m, 80), "enter full   space close")))
	assert.Equal(t, "r reply   a archive", strings.TrimSpace(strings.TrimSuffix(row(m, 60), "enter full   space close")))

	// Past the drop order whole keys go; no key is ever cut mid-word.
	whole := map[string]bool{"r reply": true, "a archive": true, "space close": true}
	for _, inner := range []int{30, 20, 16, 12, 8, 5} {
		for item := range strings.SplitSeq(strings.TrimSpace(row(m, inner)), "   ") {
			if item = strings.TrimSpace(item); item != "" {
				assert.True(t, whole[item], "%d: %q is a whole key", inner, item)
			}
		}
	}

	// Keys show only when they do something.
	m.assistant = nil
	plain := m
	plain.readerLinks = nil
	plain.messages = []*models.Message{m.messages[1]}
	plain.listCursor = 0
	line := row(plain, 180)
	assert.NotContains(t, line, "A ai reply", "no assistant")
	assert.NotContains(t, line, "L links", "no links")
	assert.NotContains(t, line, "v files", "no attachments")

	// While D covers the key line (H < 20), a status takes the right group.
	low := m
	low.width, low.height = 100, 16
	low.setOK("Message archived")
	assert.Contains(t, row(low, 90), "✓ Message archived")
	assert.NotContains(t, row(low, 90), "space close")
}

func TestPreviewSectionsOmitEmpty(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	view := ansi.Strip(m.renderPreviewOverlay())
	assert.Contains(t, view, "LINKS")
	assert.Contains(t, view, "[1] docs.example.com/v3")
	assert.Contains(t, view, "FILES")
	assert.Contains(t, view, "договор_v3.pdf")
	assert.Contains(t, view, "212 KB  s save")
	assert.Contains(t, view, "THREAD")
	assert.Contains(t, view, "○ Анна Петрова · Договор, первая версия")
	assert.Contains(t, view, "○ me · Re: Договор, первая версия", "own messages say me")
	assert.Contains(t, view, "● Анна Петрова · Ревью договора")
	// The rails' short dates, no leading zero: the same as R (FIN-F9).
	assert.Regexp(t, `○ Анна Петрова · Договор, первая версия +6 Nov │`, view)
	assert.Regexp(t, `○ me · Re: Договор, первая версия +7 Nov │`, view)
	assert.Regexp(t, `● Анна Петрова · Ревью договора.* \d\d:\d\d │`, view)
	assert.Contains(t, view, "thread 3 · not signed")
	assert.NotContains(t, view, "AI", "no AI section without an assistant")

	m.assistant = &draftAssistantStub{}
	assert.Contains(t, ansi.Strip(m.renderPreviewOverlay()), "A — draft a reply from a short request")

	// GitHub: no links, no files, no conversation.
	m = updateModel(t, m, keyRune('j'))
	view = ansi.Strip(m.renderPreviewOverlay())
	for _, section := range []string{"LINKS", "FILES", "THREAD"} {
		assert.NotContains(t, view, section)
	}
	assert.Contains(t, view, "AI")
}

func TestPreviewTwoColumnsOnlyWhenWide(t *testing.T) {
	m, _ := previewModel(t)
	for _, tc := range []struct {
		w, h                                      int
		top, left, width, height, inner, bodyRows int
		two                                       bool
		leftW, rightW                             int
	}{
		{160, 36, 3, 8, 144, 30, 140, 22, true, 82, 54},
		{120, 36, 3, 8, 104, 30, 100, 22, true, 58, 38},
		{119, 30, 3, 2, 115, 24, 111, 16, true, 64, 43},
		{100, 30, 3, 2, 96, 24, 92, 16, false, 92, 0},
		{60, 30, 3, 2, 56, 24, 52, 16, false, 52, 0},
		{59, 24, 2, 0, 59, 21, 55, 13, false, 55, 0},
		{80, 16, 0, 2, 76, 16, 72, 8, false, 72, 0},
	} {
		m.width, m.height = tc.w, tc.h
		g := previewGeom(m)
		assert.Equal(t, [6]int{tc.top, tc.left, tc.width, tc.height, tc.inner, tc.bodyRows},
			[6]int{g.top, g.left, g.width, g.height, g.inner, g.bodyRows}, "%dx%d", tc.w, tc.h)
		assert.Equal(t, tc.two, g.two, "%dx%d", tc.w, tc.h)
		if tc.two {
			assert.Equal(t, [2]int{tc.leftW, tc.rightW}, [2]int{g.leftW, g.rightW}, "%dx%d", tc.w, tc.h)
		}
	}

	// Two columns: LINKS sits beside the text, on the second body row.
	m, _ = previewModel(t)
	m = updateModel(t, m, spaceKey)
	rows := previewRows(m)
	assert.Contains(t, rows[6], "Привет!")
	assert.Contains(t, rows[6], "LINKS")
	// One column: the sections follow the text.
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	rows = previewRows(m)
	linksAt, textAt := -1, -1
	for i, row := range rows {
		if strings.Contains(row, "LINKS") {
			linksAt = i
		}
		if strings.Contains(row, "Привет!") {
			textAt = i
			assert.NotContains(t, row, "LINKS")
		}
	}
	require.Positive(t, textAt)
	assert.Greater(t, linksAt, textAt, "the sections come under the text")
}

func TestPreviewBodyScrolls(t *testing.T) {
	m, service := previewModel(t)
	long := sampleLongMessage()[0]
	service.inbox = []*models.Message{long}
	m.messages = []*models.Message{long}
	m.allMessages = []*models.Message{long}
	m.listCursor = 0
	m.width, m.height = 100, 30
	m = updateModel(t, m, spaceKey)
	g := previewGeom(m)
	require.Equal(t, 16, g.bodyRows)
	body := func(m Model) []string {
		rows := previewRows(m)
		return rows[5 : 5+g.bodyRows]
	}
	assert.Contains(t, body(m)[g.bodyRows-1], "⋯", "the last row says more lines follow")
	assert.Contains(t, body(m)[g.bodyRows-1], "more lines   ↓ scroll", "and how to read on")

	// The arrows scroll a line; they never step to a neighbour or mark one read.
	reads := len(service.markReadCalls)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyDown})
	assert.Equal(t, 2, m.previewOffset, "↓ scrolls a line")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyUp})
	assert.Equal(t, 1, m.previewOffset, "↑ scrolls back a line")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyUp})
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyUp})
	assert.Equal(t, 0, m.previewOffset, "↑ stops at the top")
	assert.Equal(t, "long-1", m.currentMessageID())
	assert.Len(t, service.markReadCalls, reads)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlD})
	assert.Equal(t, 8, m.previewOffset, "ctrl+d scrolls half the body")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	assert.Equal(t, 0, m.previewOffset)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
	assert.Equal(t, 16, m.previewOffset, "pgdn scrolls a whole body")
	m = updateModel(t, m, keyRune('G'))
	assert.Equal(t, previewMaxOffset(m), m.previewOffset)
	assert.NotContains(t, strings.Join(body(m), "\n"), "more lines", "nothing is cut at the bottom")
	assert.Contains(t, strings.Join(body(m), "\n"), "Line 13:40 of a long message body")
	m = updateModel(t, m, keyRune('g'))
	m = updateModel(t, m, keyRune('g'))
	assert.Equal(t, 0, m.previewOffset, "gg scrolls back to the top")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyPgUp})
	assert.Equal(t, 0, m.previewOffset)
	assert.Equal(t, "long-1", m.currentMessageID(), "scrolling never moves the list")
	assert.True(t, m.previewOpen)
}

func TestAgentPanelSpaceStillScrollsPanel(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{leakyDraft()}}
	agent := &agentServiceStub{proposals: []models.Proposal{sendProposal("draft-ai")}}
	m := agentModel(service, agent)
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)
	m = openPanel(t, m)

	m = updateModel(t, m, spaceKey)
	assert.True(t, m.agentPanel.active, "space stays in the agent panel")
	assert.Positive(t, m.agentPanel.bodyOffset, "space scrolls the panel's body")
	assert.True(t, m.previewOpen, "D under the panel is untouched")

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.False(t, m.agentPanel.active)
	assert.True(t, m.previewOpen, "esc closes the panel first")
}

// TestPreviewShowsTheInvitation: D on an invitation shows the event (as R
// does on its event row) and offers I, so B, D and R agree.
func TestPreviewShowsTheInvitation(t *testing.T) {
	m, _ := previewModel(t)
	m.messages[0].Meta.Calendar = &models.CalendarEvent{
		Method: "REQUEST", UID: "u1", Summary: "Встреча", Organizer: "igor@example.com",
		Start: time.Date(2026, 11, 12, 15, 0, 0, 0, time.Local), End: time.Date(2026, 11, 12, 16, 0, 0, 0, time.Local),
	}
	m.listCursor = 0
	m.syncContentViewport(true)
	m = updateModel(t, m, spaceKey)
	require.True(t, m.previewOpen)
	box := strings.Join(previewRows(m), "\n")
	assert.Contains(t, box, "EVENT")
	assert.Contains(t, box, "Встреча · Thu 12 Nov 2026 15:00–16:00")
	assert.Contains(t, box, "I answer")
}

// TestPreviewKeyRowRightGroupIsStable: at one width the right group keeps
// its words from message to message, whether or not L and v show.
func TestPreviewKeyRowRightGroupIsStable(t *testing.T) {
	m, _ := previewModel(t)
	m = updateModel(t, m, spaceKey)
	right := func(m Model) string {
		row := ansi.Strip(previewKeyRow(m, previewGeom(m)))
		if strings.HasSuffix(row, "enter full screen   space close") {
			return "long"
		}
		return "short"
	}
	first := right(m)
	for range len(m.messages) - 1 {
		m = updateModel(t, m, keyRune('j'))
		assert.Equal(t, first, right(m), "message %s", m.currentMessageID())
	}
}
