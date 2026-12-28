package tui

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestViewRendersMessageContent(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateList
	m.syncContentViewport(true)

	view := ansi.Strip(m.View())

	assert.Contains(t, view, "Subject 1")
	assert.Contains(t, view, "sender1@example.com")
	// Body 1 is the row's preview and the focus box's text.
	assert.Contains(t, view, "Subject 1 "+glyphDash+" Body 1")
	assert.Regexp(t, `│ Body 1 +│`, view)
}

func TestViewRendersStatusMessage(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.statusMessage = "Message sent"

	view := m.View()

	assert.Contains(t, view, "Message sent")
}

func TestViewShowsDraftEditActionForDraftSelection(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.messages = sampleDraftMessages()
	m.state = stateList

	keyLine := lastRow(m.View())

	assert.Contains(t, keyLine, "enter edit")
	assert.NotContains(t, keyLine, "enter read")
}

func TestComposeViewRendersAccountSelector(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, focusAccount)

	rows := strings.Split(ansi.Strip(m.View()), "\n")

	assert.True(t, strings.HasSuffix(rows[0], "from personal <me@example.com> ▾ "), "the header's account selector: %q", rows[0])
	assert.True(t, strings.HasPrefix(lastRow(strings.Join(rows, "\n")), " h/l account   tab next field"), "account focus keys")
}

func TestReplyViewRendersComposeContext(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateList
	m = updateModel(t, m, keyRune('r'))

	view := m.View()

	assert.Contains(t, view, "Reply")
	assert.NotContains(t, view, "Type above the quoted message")
}

func TestComposeViewKeepsTopHeaderVisible(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.enterComposeState(&models.Message{ID: "draft-1", AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, focusTo)
	m.setComposeTitle("Draft")

	rows := strings.Split(ansi.Strip(m.View()), "\n")

	assert.True(t, strings.HasPrefix(rows[0], " postero    Draft "), "row 0: %q", rows[0])
	assert.NotContains(t, rows[0], "Postero")
	assert.True(t, strings.HasPrefix(rows[1], strings.Repeat("─", 11)+strings.Repeat("━", len(" Draft "))), "row 1: %q", rows[1])
	assert.NotContains(t, rows[0], "CTRL+O", "the old header pills are gone")
}

func TestCurrentListCursorModeTracksCursorAndVisualRange(t *testing.T) {
	m := testModel()
	m.messages = manyDraftMessages(5)
	m.listCursor = 1
	m.state = stateList

	assert.Equal(t, listCursorActive, currentListCursorMode(m, 1))
	assert.Equal(t, listCursorNone, currentListCursorMode(m, 0))

	m.visualActive, m.visualAnchor, m.listCursor = true, 1, 3
	assert.Equal(t, listCursorVisual, currentListCursorMode(m, 1))
	assert.Equal(t, listCursorVisual, currentListCursorMode(m, 2))
	assert.Equal(t, listCursorActive, currentListCursorMode(m, 3))
	assert.Equal(t, listCursorNone, currentListCursorMode(m, 4))
}

func TestReplyViewUsesCompactNormalModeHint(t *testing.T) {
	m := testModel()
	m.assistant = &draftAssistantStub{}
	m.width = 160
	m.height = 24
	m.state = stateList
	m = updateModel(t, m, keyRune('r'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	keys := lastRow(ansi.Strip(m.View()))
	assert.True(t, strings.HasPrefix(keys, " ctrl+x send   ctrl+o save draft   tab next field   i edit field   A ai reply   esc close"), keys)
	noAI := m
	noAI.assistant = nil
	assert.True(t, strings.HasPrefix(lastRow(ansi.Strip(noAI.View())), " ctrl+x send   ctrl+o save draft   tab next field   i edit field   esc close"),
		"without an assistant A is not offered")
	assert.NotContains(t, ansi.Strip(m.View()), "Normal. Enter/i/o/O edit.", "the old mode hint is gone")

	// At 110 columns `i edit field` goes first to leave room for the status.
	m.width = 110
	keys = lastRow(ansi.Strip(m.View()))
	assert.True(t, strings.HasPrefix(keys, " ctrl+x send   ctrl+o save draft   tab next field   A ai reply   esc close"), keys)
	assert.True(t, strings.HasSuffix(keys, "Exited writing mode "), keys)
}

func TestViewFitsViewportWithManyDrafts(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 24
	m.state = stateList
	m.sidebarCursor = 2
	m.messages = manyDraftMessages(30)

	view := m.View()

	assert.Equal(t, m.height, lipgloss.Height(view))
	assert.Contains(t, view, "postero")
	assert.NotContains(t, view, "Postero")
	assert.Contains(t, view, "Drafts")
}

func TestViewRendersFixedFooterHelpBar(t *testing.T) {
	m := testModel()
	m.width = 160
	m.height = 30
	m.state = stateList

	view := ansi.Strip(m.View())
	keyLine := lastRow(view)

	assert.True(t, strings.HasPrefix(keyLine, " enter read   space preview   r reply   a archive   d trash   z snooze   p pin   tab mailbox   @ account   / search   ? help   q quit"), keyLine)
	assert.NotContains(t, view, "Ready")
	assert.Len(t, strings.Split(view, "\n"), m.height)
}

func TestRenderFooterShowsErrorStatus(t *testing.T) {
	m := testModel()
	m.setError("sync failed")

	keyLine := ansi.Strip(renderKeyLine(m, 100))

	assert.Contains(t, keyLine, "✗ sync failed")
	assert.Contains(t, keyLine, "/ search")
}

func TestRenderFooterShowsLoadingMoreIndicator(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.messagesLoading = true
	m.fetchOffset = 30
	m.loadingFrame = 2

	keyLine := ansi.Strip(renderKeyLine(m, 100))

	assert.Contains(t, keyLine, loadingFrames[2]+" loading more")
	assert.NotContains(t, keyLine, "Ready")
}

func TestRenderFooterShowsBackendSearchBadge(t *testing.T) {
	m := testModel()
	m.openSearchPrompt()
	m.searchInput.SetValue("sender")
	m.searchQuery = "sender"
	m.searchDebouncing = true

	keyLine := ansi.Strip(renderKeyLine(m, 120))

	assert.True(t, strings.HasPrefix(keyLine, " / sender"), keyLine)
	assert.Contains(t, keyLine, "enter apply · esc clear · n/N move")
	assert.Contains(t, keyLine, "backend search · waiting")
}

// TestListLoadingRowsSitAtFirstAndLastListRow: the initial load shows its
// row at the first list row, loading more at the last one; both are an accent
// spinner and a muted label at col 3 (spec-main §2.8).
func TestListLoadingRowsSitAtFirstAndLastListRow(t *testing.T) {
	m := testModel()
	m.messages = nil
	m.messagesLoading = true
	lines := strings.Split(ansi.Strip(renderList(m, 60, 8)), "\n")
	assert.Equal(t, "   "+loadingFrames[0]+" Loading mailbox...", strings.TrimRight(lines[0], " "))

	m = testModel()
	m.messagesLoading = true
	m.fetchOffset = 30
	lines = strings.Split(ansi.Strip(renderList(m, 60, 8)), "\n")
	assert.Equal(t, "   "+loadingFrames[0]+" Loading more messages...", strings.TrimRight(lines[7], " "))

	row := renderListLoadingRow(m, 60)
	frame := lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight).Render(loadingFrames[0])
	label := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render(" Loading more messages...")
	assert.Contains(t, row, frame+label)

	// However narrow, the row is whole runes at its width: a cut text is
	// never split into styled runs inside the `…`.
	forceColorProfile(t)
	for w := 1; w <= 12; w++ {
		narrow := renderListLoadingRow(m, w)
		assert.True(t, utf8.ValidString(narrow), "w=%d: %q", w, narrow)
		assert.Equal(t, w, lipgloss.Width(narrow), "w=%d", w)
	}
}

func TestPickerListsTagsWithHotkeys(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m.state = stateList
	m.allMessages = []*models.Message{
		{Labels: []string{"inbox", "github"}},
		{Labels: []string{"inbox", "work"}},
		{Labels: []string{"work"}},
	}
	m.sidebarTagSource = append([]*models.Message{}, m.allMessages...)
	m = updateModel(t, m, keyRune('@'))
	require.True(t, m.pickerOpen)

	box, width := m.renderPicker()
	picker := ansi.Strip(box)
	assert.Equal(t, 28, width, "the shortest labels keep the 28-cell minimum")

	assert.Contains(t, picker, "ACCOUNTS")
	assert.Contains(t, picker, "All accounts")
	assert.Contains(t, picker, "TAGS")
	assert.Regexp(t, `g  #github +1 `, picker)
	assert.Regexp(t, `w  #work +2 `, picker)
	assert.Contains(t, picker, "enter select   esc close")
}

func TestListFooterHelpShowsOnlyListRelevantHotkeys(t *testing.T) {
	m := testModel()
	m.state = stateList

	wide := keyItemNames(browseKeyItems(m, tierWide))
	assert.Equal(t, []string{"enter read", "space preview", "r reply", "a archive", "d trash", "z snooze", "p pin", "tab mailbox", "@ account", "/ search", "? help", "q quit"}, wide)
	assert.Equal(t, []string{"enter read", "space preview", "r reply", "a archive", "d trash", "/ search", "? help"}, keyItemNames(browseKeyItems(m, tierMedium)))
	assert.Equal(t, []string{"enter read", "r reply", "a archive", "? help"}, keyItemNames(browseKeyItems(m, tierNarrow)))
	assert.NotContains(t, wide, "h/l panes")
}

// TestDeleteKeySaysWhatItDoesHere: d trashes, and in Trash it deletes for
// good, so the key line says so; a draft is trashed like any message.
func TestDeleteKeySaysWhatItDoesHere(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.messages = []*models.Message{{ID: "d1", Subject: "Re: invoice", IsDraft: true, Labels: []string{"draft"}}}
	m.listCursor = 0
	assert.Contains(t, keyItemNames(browseKeyItems(m, tierWide)), "d trash")
	assert.Contains(t, keyItemNames(browseKeyItems(m, tierMedium)), "d trash", "a draft can be deleted from the list")

	m.messages[0].IsDeleted = true
	assert.Contains(t, keyItemNames(browseKeyItems(m, tierWide)), "d delete")
	assert.NotContains(t, keyItemNames(browseKeyItems(m, tierWide)), "d trash")
}

// TestStaleStatusGivesTheKeysBackOnTheNextKey: a status fills the key line
// up to enter and ?; once it has stood its lifetime the next key press
// clears it, while a status that offers something (u undo) stays.
func TestStaleStatusGivesTheKeysBackOnTheNextKey(t *testing.T) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.now = func() time.Time { return now }
	m.width, m.height = 120, 30
	m.state = stateList
	m.listCursor = 0
	m.lastAction = repeatableActionArchive

	m.setError("Unsubscribe failed: list.example answered 404 Not Found")
	line := ansi.Strip(renderKeyLine(m, m.width))
	assert.NotContains(t, line, "d trash", "a long error takes the room of the keys")
	assert.NotContains(t, line, ". repeat", "no repeat hint beside an error")

	now = now.Add(statusErrorLifetime - time.Second)
	m = updateModel(t, m, keyRune('j'))
	assert.NotEmpty(t, m.statusMessage, "a fresh error stays through a key press")

	now = now.Add(2 * time.Second)
	m = updateModel(t, m, keyRune('k'))
	assert.Empty(t, m.statusMessage, "a stale error goes on the next key")
	line = ansi.Strip(renderKeyLine(m, m.width))
	assert.Contains(t, line, "d trash")
	assert.Contains(t, line, ". repeat")

	m.setOK("Message archived")
	m.statusUndoToken = 7
	now = now.Add(time.Minute)
	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, "Message archived", m.statusMessage, "a status tied to undo stays while undo is offered")

	m.setRetryError("Sync failed: timeout")
	now = now.Add(time.Minute)
	m = updateModel(t, m, keyRune('k'))
	assert.Equal(t, "Sync failed: timeout", m.statusMessage, "ctrl+r retry keeps its error")
}

func TestContentFooterHelpOmitsListOnlyHotkeys(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m.state = stateContent
	m.syncContentViewport(true)

	line := lastRow(m.View())
	assert.True(t, strings.HasPrefix(line, " j/k scroll   J/K next   t thread   r reply"), line)
	assert.True(t, strings.HasSuffix(line, "esc back "), line)
	for _, gone := range []string{"h/l panes", "H/M/L", "enter/l read", "0/$", "? help", "space"} {
		assert.NotContains(t, line, gone)
	}
}

func TestFooterHelpKeepsMessageActionKeysCompact(t *testing.T) {
	m := testModel()
	m.state = stateList

	items := keyItemNames(browseKeyItems(m, tierWide))
	assert.Contains(t, items, "r reply")
	assert.Contains(t, items, "a archive")
	assert.Contains(t, items, "d trash")
}

func TestHeaderChipShowsActiveTag(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 30
	m.state = stateList
	m.activeTagID = "project_alpha"

	row0, _, _ := strings.Cut(ansi.Strip(renderHeader(m, 160)), "\n")

	assert.True(t, strings.HasSuffix(row0, "#project_alpha ▾ "), row0)
	assert.NotContains(t, ansi.Strip(renderKeyLine(m, 160)), "tag:")
}

func TestRenderFooterShowsComposeModeSpecificHelp(t *testing.T) {
	m := testModel()
	m.width = 140
	m.height = 30
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, focusAccount)

	footer := ansi.Strip(renderKeyLine(m, 140))
	assert.Contains(t, footer, "h/l account")
	assert.Contains(t, footer, "tab next field")
	assert.Contains(t, footer, "ctrl+o save draft")
	assert.Contains(t, footer, "esc close")

	m.focusIndex = focusTo
	m.composeEditing = true
	m.applyComposeFocus()
	footer = ansi.Strip(renderKeyLine(m, 140))
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   enter next field   esc normal", strings.TrimRight(footer, " "))
}

func TestRenderFooterShowsComposeFieldSpecificHelp(t *testing.T) {
	m := testModel()
	m.width = 140
	m.height = 30
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, focusSubject)

	footer := ansi.Strip(renderKeyLine(m, 140))
	assert.Contains(t, footer, "i edit field")
	assert.Contains(t, footer, "tab next field")
	assert.NotContains(t, footer, "h/l account")
	assert.NotContains(t, footer, "A ai reply", "a new message has no AI reply (D43)")

	m.focusIndex = focusBody
	m.composeEditing = true
	m.applyComposeFocus()
	footer = ansi.Strip(renderKeyLine(m, 140))
	assert.Equal(t, " ctrl+x send   ctrl+o save draft   esc normal", strings.TrimRight(footer, " "))
	assert.NotContains(t, footer, "enter next field")
}

func TestRenderContentShowsComposeLoadingState(t *testing.T) {
	m := testModel()
	m.state = stateCompose
	m.activeDraft = nil
	m.width, m.height = 60, 20

	view := ansi.Strip(renderCompose(m))

	assert.Contains(t, view, "Loading draft")
	assert.Len(t, strings.Split(view, "\n"), 20)
}

// TestEmptyFoldersSayHowTheyFill: a sync fills the server's folders, but not
// the ones only this client writes to.
func TestEmptyFoldersSayHowTheyFill(t *testing.T) {
	for folder, want := range map[string]string{
		"Inbox": "ctrl+r", "Sent": "ctrl+r", "Drafts": "c writes a message", "Outbox": ":send-at", "Snoozed": "z hides",
	} {
		m := testModel()
		m.width, m.height = 120, 40
		m.state = stateList
		m.sidebarItems = append([]string{}, folderMailboxes...)
		m.sidebarCursor = slices.Index(m.sidebarItems, folder)
		require.Equal(t, folder, m.currentFolder())
		m.messages = nil

		view := ansi.Strip(m.View())
		assert.Contains(t, view, want, folder)
		if folder != "Inbox" && folder != "Sent" {
			assert.NotContains(t, view, "to sync", folder)
		}
	}
}

func TestViewShowsInitialisingWithoutSize(t *testing.T) {
	m := testModel()

	assert.Equal(t, "Initialising...", m.View())
}

func TestRenderContentShowsEmptySelection(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateList
	m.messages = nil

	view := ansi.Strip(m.View())

	assert.Contains(t, view, "No messages", "the empty state lives in the list body")
	assert.NotContains(t, view, "Welcome to Postero")
	assert.Contains(t, lastRow(view), "? help")

	// The reader with nothing selected says so instead of naming the sidebar.
	reader := ansi.Strip(renderContent(m, m.width, 20))
	assert.Contains(t, reader, "No message selected")
	assert.NotContains(t, strings.ToLower(reader), "sidebar")
}

func TestViewShowsSearchModeAndFilterSummary(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.openSearchPrompt()
	m.searchInput.SetValue("sender")
	m.searchQuery = "sender"

	view := ansi.Strip(m.View())
	rows := strings.Split(view, "\n")

	assert.Contains(t, rows[1], "/ sender", "the ruler names the query")
	assert.Contains(t, lastRow(view), "backend search", "the slot says how the search runs")
	assert.NotContains(t, view, "/ Search")
	assert.NotContains(t, view, ": Cmd")
}

func TestViewShowsCommandModePrompt(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.openCommandPrompt()
	m.searchInput.SetValue("drafts")

	view := m.View()

	assert.Contains(t, view, "drafts")
	assert.Contains(t, view, ":")
	assert.NotContains(t, view, "enter run")
	assert.NotContains(t, view, "command mode")
}

func TestRenderFooterShowsCommandLineAtBottom(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.openCommandPrompt()
	m.searchInput.SetValue("compose")

	keyLine := renderKeyLine(m, 120)
	assert.Contains(t, keyLine, "compose")
	assert.Contains(t, keyLine, ":")
	assert.NotContains(t, keyLine, "enter run")
	assert.NotContains(t, keyLine, "esc cancel")
	// The `:` prompt keeps its pill (padded) until W redraws the command line.
	assert.Regexp(t, `^\s*:\s+compose`, ansi.Strip(lastRow(m.View())), "the prompt is the last row")
}

func TestComposeFooterHelpMentionsCommandPalette(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 30
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, focusSubject)

	// The board's key line has no `: cmd` item; `:` still opens the command
	// line (plan §6.4).
	footer := ansi.Strip(renderKeyLine(m, m.width))
	assert.NotContains(t, footer, ": cmd")
	assert.Contains(t, footer, "ctrl+x send")
	m = updateModel(t, m, keyRune(':'))
	assert.True(t, m.commandActive)
}

func TestStatusSlotShowsAILoading(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateList
	m.aiGenerating = true
	m.aiLoadingFrame = 2
	m.aiLoadingLabel = "AI reply"

	header := ansi.Strip(renderHeader(m, m.width))
	keyLine := ansi.Strip(renderKeyLine(m, m.width))

	assert.NotContains(t, header, "AI reply", "the header carries no badge")
	frame := loadingFrames[2]
	assert.True(t, strings.HasSuffix(keyLine, frame+" AI reply "), keyLine)

	// The real flow announces itself with a status first; the spinner stays
	// in front of it while the AI runs, and the label is muted.
	m.setStatus("Generating AI reply…")
	keyLine = ansi.Strip(renderKeyLine(m, m.width))
	assert.True(t, strings.HasSuffix(keyLine, frame+" Generating AI reply… "), keyLine)
	muted := lipgloss.NewStyle().Foreground(m.styles.Palette.SubText).Render(" Generating AI reply…")
	assert.Contains(t, renderKeyLine(m, m.width), muted, "the busy label is M")

	// Once it is done the message stays, without the spinner.
	m.aiGenerating = false
	keyLine = ansi.Strip(renderKeyLine(m, m.width))
	assert.True(t, strings.HasSuffix(keyLine, " Generating AI reply… "), keyLine)
	assert.NotContains(t, keyLine, frame)
}

func TestViewShowsUndoActionWhenPending(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.pendingUndo = &undoState{message: cloneMessage(m.messages[0]), action: "trash", token: 1}

	keyLine := lastRow(m.View())

	assert.True(t, strings.HasSuffix(keyLine, "u undo "), keyLine)
	assert.NotContains(t, m.View(), "u Undo")
}

func TestViewShowsRepeatActionWhenAvailable(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateList
	m.lastAction = repeatableActionArchive

	keyLine := lastRow(m.View())

	assert.True(t, strings.HasSuffix(keyLine, ". repeat "), keyLine)
	assert.NotContains(t, m.View(), ". Repeat")
}

func TestViewShowsActiveAccountScopeInHeader(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.sidebarItems = []string{"Inbox", "Sent"}
	m.sidebarCursor = 1
	m.activeAccountID = "Gmail"

	rows := strings.Split(ansi.Strip(m.View()), "\n")

	assert.Equal(t, " postero    Inbox    Sent ", rows[0][:len(" postero    Inbox    Sent ")])
	assert.True(t, strings.HasSuffix(rows[0], "Gmail ▾ "), rows[0])
	ruler := []rune(rows[1])
	assert.Equal(t, strings.Repeat("━", 6), string(ruler[20:26]), "Sent is underlined")
	assert.NotContains(t, rows[0], "Account: Gmail")
	assert.NotContains(t, strings.Join(rows, "\n"), "Esc clears scope")
}

func TestListShowsSearchSpecificEmptyState(t *testing.T) {
	m := testModel()
	m.searchQuery = "missing"
	m.messages = nil
	m.allMessages = sampleMessages()

	list := renderList(m, 44, 18)

	assert.Contains(t, list, "No matches")
	assert.Contains(t, list, "Refine the filter")
	assert.Contains(t, list, "clear")
}

func TestListShowsInlineLoadingRow(t *testing.T) {
	m := testModel()
	m.messages = sampleMessages()
	m.messagesLoading = true
	m.fetchOffset = 30
	m.loadingFrame = 1

	list := renderList(m, 44, 18)
	clean := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(list, "")

	assert.Contains(t, clean, loadingFrames[1]+" Loading more messages...")
}

func TestListShowsInitialLoadingRowWhenMailboxIsEmpty(t *testing.T) {
	m := testModel()
	m.messages = nil
	m.messagesLoading = true
	m.loadingFrame = 0

	list := renderList(m, 44, 18)
	clean := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(list, "")

	assert.Contains(t, clean, loadingFrames[0]+" Loading mailbox...")
	assert.NotContains(t, clean, "No messages")
}

func TestListShowsSearchSpecificLoadingRow(t *testing.T) {
	m := testModel()
	m.messages = sampleMessages()
	m.messagesLoading = true
	m.fetchOffset = 30
	m.loadingFrame = 3
	m.searchQuery = "security"

	list := renderList(m, 44, 18)
	clean := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(list, "")

	assert.Contains(t, clean, loadingFrames[3]+" Searching more messages...")
}

// TestRowColumnsAlignAcrossStates: a selected draft row and the rows around
// it are each exactly the list width, with their columns at the same cells.
func TestRowColumnsAlignAcrossStates(t *testing.T) {
	m := testModel()
	m.now = func() time.Time { return time.Date(2026, 11, 10, 14, 25, 0, 0, time.UTC) }
	m.width = 120
	m.height = 24
	m.state = stateList
	m.messages = append(sampleDraftMessages(), sampleMessages()...)
	m.listCursor = 0

	lines := strings.Split(ansi.Strip(renderList(m, 120, 18)), "\n")
	var matched []string
	for _, line := range lines {
		if strings.Contains(line, "user@example.com") || strings.Contains(line, "sender1@example.com") || strings.Contains(line, "sender2@example.com") {
			matched = append(matched, line)
		}
	}
	require.Len(t, matched, 3)
	for index, token := range []string{"Draft subject", "Subject 1", "Subject 2"} {
		line := matched[index]
		date := []string{"20 Mar", "20 Mar", "19 Mar"}[index]
		assert.Equal(t, 120, lipgloss.Width(line))
		assert.Equal(t, rowLead+22, cellsBefore(line, token), "the subject column starts at col 25: %q", line)
		assert.Equal(t, 120-1-len(date), cellsBefore(line, date), "the date ends at col 118: %q", line)
	}
	assert.True(t, strings.HasPrefix(matched[0], "▌"), "the selected row has the bar: %q", matched[0])
}

func TestListShowsFirstCustomTagInline(t *testing.T) {
	forceColorProfile(t)
	m := testModel()
	m.width = 120
	m.height = 24
	m.state = stateList
	m.messages = []*models.Message{{
		ID:        "msg-tagged",
		AccountID: "personal",
		ThreadID:  "thread-tagged",
		Subject:   "Project Sync Meeting Notes",
		From:      "alex@postero.dev",
		Body:      "Here are the notes from today's sync.",
		Labels:    []string{"inbox", "work"},
		Date:      sampleMessages()[0].Date,
	}}
	m.listCursor = 0

	list := renderList(m, 120, 18)
	clean := ansi.Strip(list)

	// The first user tag follows the subject as ` #tag`, in the tag colour.
	assert.Contains(t, clean, "Project Sync Meeting Notes #work "+glyphDash+" Here are the notes")
	tag := lipgloss.NewStyle().Background(m.styles.Palette.Surface).Foreground(m.styles.Palette.Tag).Render(" #work")
	assert.Contains(t, list, tag)
	assert.Contains(t, clean, "  personal 20 Mar ", "the account column names the owner")
	assert.NotContains(t, clean, "[work]")
}

// TestMessageRowParts: a row is bar, glyph, sender, the subject cell with
// tag and preview, the files word, the account and the date — one line.
func TestMessageRowParts(t *testing.T) {
	m := testModel()
	m.now = func() time.Time { return time.Date(2026, 11, 10, 14, 25, 0, 0, time.UTC) }
	msg := &models.Message{
		ID:          "msg-card",
		AccountID:   "personal",
		ThreadID:    "thread-card",
		Subject:     "Project Sync Meeting Notes",
		From:        "Alex <alex@postero.dev>",
		To:          []string{"Ivan Petrov <ivan@postero.dev>"},
		Body:        "Here are the notes from today's sync.",
		Labels:      []string{"inbox", "work", "archive"},
		Attachments: []*models.Attachment{{Filename: "notes.pdf"}, {Filename: "a.png"}},
		Date:        sampleMessages()[0].Date,
		IsDraft:     true,
	}

	row := renderMessageRow(m, msg, listRowColumns(m, 160), listCursorActive)
	clean := ansi.Strip(row)

	assert.Equal(t, 1, lipgloss.Height(row))
	assert.Equal(t, 160, lipgloss.Width(clean))
	assert.True(t, strings.HasPrefix(clean, "▌✎ → Ivan Petrov "), "bar, the draft glyph and who the draft goes to: %q", clean)
	assert.NotContains(t, clean, "ivan@postero.dev", "the person column shows the name only")
	assert.Contains(t, clean, "Project Sync Meeting Notes #work "+glyphDash+" Here are the notes from today's sync.")
	assert.Contains(t, clean, "  2 files   ")
	assert.Contains(t, clean, "  personal")
	assert.True(t, strings.HasSuffix(clean, " 20 Mar "), clean)
	assert.NotContains(t, clean, "Draft  ", "no Draft chip: ✎ says it")
	assert.NotContains(t, clean, "Archive")

	// A reply previews its own text, not the quote under it (as the focus
	// excerpt does).
	reply := *msg
	reply.Body = "Тогда бронирую с 20-го, ок?\n\n> Да, с 20-го нормально, я на связи до 19-го.\n>> older"
	clean = ansi.Strip(renderMessageRow(m, &reply, listRowColumns(m, 160), listCursorNone))
	assert.Contains(t, clean, glyphDash+" Тогда бронирую с 20-го, ок?  ")
	assert.NotContains(t, clean, "Да, с 20-го")
	reply.Body = "<p>Да, бронируй.</p><blockquote><p>Тогда бронирую</p><blockquote>старое</blockquote>хвост</blockquote><p>Подпись</p>"
	clean = ansi.Strip(renderMessageRow(m, &reply, listRowColumns(m, 160), listCursorNone))
	assert.Contains(t, clean, glyphDash+" Да, бронируй. Подпись  ")
	assert.NotContains(t, clean, "хвост")
}

// TestListWindowKeepsCursorVisibleWithScrolloff: the stored window follows
// the cursor and keeps two rows above and below it (D23).
func TestListWindowKeepsCursorVisibleWithScrolloff(t *testing.T) {
	// 10 rows: header, 9 message rows… a window of 5.
	assert.Equal(t, 0, listWindowStart(0, 1, 10, 5))
	assert.Equal(t, 0, listWindowStart(0, 2, 10, 5))
	assert.Equal(t, 1, listWindowStart(0, 3, 10, 5), "row 3 with two below needs rows 1–5")
	assert.Equal(t, 5, listWindowStart(0, 9, 10, 5), "the end of the list clamps the window")
	assert.Equal(t, 3, listWindowStart(5, 5, 10, 5), "moving up keeps two rows above")
	assert.Equal(t, 4, listWindowStart(4, 6, 10, 5), "inside the margin the window stays")
	assert.Equal(t, 0, listWindowStart(3, 4, 4, 5), "a short list never scrolls")

	service := &messageServiceStub{inbox: manyDraftMessages(30)}
	m := testModelWithService(service)
	m.width, m.height = 120, 24
	m.state = stateList
	n := browseLayout(m).listRows
	for range 25 {
		m = updateModel(t, m, keyRune('j'))
		rows := buildListRows(m)
		cursor := listCursorRow(rows, m.listCursor)
		assert.GreaterOrEqual(t, cursor-m.listOffset, min(listScrollOff, cursor), "cursor %d keeps two rows above", m.listCursor)
		assert.Less(t, cursor-m.listOffset, n, "cursor %d is inside the window", m.listCursor)
		assert.Contains(t, ansi.Strip(m.View()), "▌", "the cursor row is drawn")
	}
}

func TestListRendersDenseRowsWithCursorMarker(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 24
	m.state = stateList
	m.listCursor = 0

	clean := ansi.Strip(renderList(m, 120, 18))
	lines := strings.Split(clean, "\n")

	row := lines[slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "sender1@example.com") })]
	assert.True(t, strings.HasPrefix(row, "▌● sender1@example.com"), row)
	assert.Contains(t, row, "Subject 1 "+glyphDash+" Body 1")
	assert.NotContains(t, clean, "│ sender1@example.com")
	assert.NotContains(t, clean, "─", "no separator rules between rows")
}

func TestHeaderOmitsLayerSwitcher(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 40
	m.state = stateContent

	header := renderHeader(m, m.width)
	clean := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(header, "")

	assert.NotContains(t, clean, "Sidebar")
	assert.NotContains(t, clean, "List")
	assert.NotContains(t, clean, "Read")
	assert.NotContains(t, clean, "h / l")
}

// TestSelectedMessageIsExactlyOneBarRow: the selection is one row with the
// ▌ bar; no other row of the list carries it.
func TestSelectedMessageIsExactlyOneBarRow(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 24
	m.state = stateList
	m.messages = append(sampleMessages(), manyDraftMessages(5)...)
	m.listCursor = 1

	var barRows []string
	for line := range strings.SplitSeq(ansi.Strip(renderList(m, 120, 18)), "\n") {
		if strings.Contains(line, "▌") {
			barRows = append(barRows, line)
		}
	}
	require.Len(t, barRows, 1)
	assert.Contains(t, barRows[0], "sender2@example.com")
	assert.Contains(t, barRows[0], "Subject 2")
}

// TestRenderContentKeepsMessageHeaderVisibleWhileBodyIsScrolled: R's
// subject, from and to rows stay put while the body scrolls under them, and
// the title row says how far the body has been read (`NN%`, after the thread
// position when there is one).
func TestRenderContentKeepsMessageHeaderVisibleWhileBodyIsScrolled(t *testing.T) {
	m := testModel()
	m.width = 120
	m.height = 24
	m.state = stateContent
	m.messages = sampleLongMessage()
	m.syncContentViewport(true)
	top := strings.Split(ansi.Strip(m.View()), "\n")
	m.contentViewport.SetYOffset(8)
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	g := readerGeom(m)

	require.Len(t, rows, m.height)
	assert.True(t, strings.HasPrefix(rows[3], "  Long body message"), rows[3])
	assert.True(t, strings.HasPrefix(rows[4], "  from  sender@example.com"), rows[4])
	assert.True(t, strings.HasPrefix(rows[5], "  to    "), rows[5])
	for _, row := range []int{4, 5} {
		assert.Equal(t, top[row], rows[row], "row %d is pinned", row)
	}
	// A single message has no position, so the percentage stands alone.
	assert.Regexp(t, ` \d+%  $`, rows[3], "the title row carries the read percentage")
	assert.NotEqual(t, top[3], rows[3], "the percentage follows the scroll")
	assert.Equal(t, "  Line 13:09 of a long message body", strings.TrimRight(rows[g.bodyTop], " "))
	assert.NotContains(t, strings.Join(rows, "\n"), "Line 13:01 of a long message body")
	assert.NotContains(t, strings.Join(rows, "\n"), "Mailbox:")
	assert.NotContains(t, strings.Join(rows, "\n"), "Top •")
}

func TestSelectedDraftReturnsCopyOfDraft(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.messages = sampleDraftMessages()

	draft, ok := m.selectedDraft()
	require.True(t, ok)
	require.NotNil(t, draft)
	assert.Equal(t, "draft-1", draft.ID)

	draft.Subject = "Changed"
	assert.Equal(t, "Draft subject", m.messages[0].Subject)
}

// lastRow is the last row of a frame, without colour: the key line.
func lastRow(view string) string {
	rows := strings.Split(ansi.Strip(view), "\n")
	return rows[len(rows)-1]
}

// keyItemNames are key line items as `key action` strings.
func keyItemNames(items []keyItem) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, strings.TrimSpace(item.key+" "+item.action))
	}
	return names
}

// cellsBefore is the cell column at which token starts in line, or -1.
func cellsBefore(line, token string) int {
	before, _, found := strings.Cut(line, token)
	if !found {
		return -1
	}
	return lipgloss.Width(before)
}
