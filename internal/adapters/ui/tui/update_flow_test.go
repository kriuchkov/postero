package tui

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

type syncerStub struct {
	calls int
}

func (s *syncerStub) SyncAll(context.Context) ([]*models.Message, error) {
	s.calls++
	return nil, nil
}

// TestInitLoadsLocalMessagesWithoutWaitingForSync guards the slow-launch
// regression: with real accounts configured, Init must batch an immediate
// local-store load alongside the background server sync — never gate the list
// on the network round-trip.
func TestInitLoadsLocalMessagesWithoutWaitingForSync(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	syncer := &syncerStub{}
	m.syncer = syncer
	m.config = &config.Config{Accounts: []config.AccountConfig{{Name: "work"}}}
	require.True(t, m.canSyncAccounts())

	cmd := m.Init()
	require.NotNil(t, cmd)
	batch, isBatch := cmd().(tea.BatchMsg)
	require.True(t, isBatch, "Init must batch the local load with the background sync")

	foundLocal := false
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		if loaded, isLoad := sub().(messagesLoadedMsg); isLoad {
			foundLocal = true
			assert.NotEmpty(t, loaded.messages, "the local store must render immediately")
		}
	}
	assert.True(t, foundLocal, "Init must load the local store directly, not only after the sync")
	assert.Equal(t, 1, syncer.calls, "the background sync must still be kicked off")
}

func TestComposeKeyEntersComposeState(t *testing.T) {
	m := testModel()

	updated := updateModel(t, m, keyRune('c'))

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, 0, updated.focusIndex)
	assert.Empty(t, updated.activeDraft.Subject)
	assert.False(t, updated.composeEditing)
}

func TestReplyKeyBuildsReplyDraft(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('r'))

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, 3, updated.focusIndex)
	assert.Contains(t, updated.activeDraft.Subject, "Re:")
	assert.NotEmpty(t, updated.activeDraft.To)
	assert.Contains(t, updated.activeDraft.Body, "wrote:")
	assert.False(t, updated.bodyInput.ShowLineNumbers)
	assert.Equal(t, "Reply", updated.composeTitle)
	assert.True(t, updated.composeEditing)
}

func TestReplyAllSetsComposeContext(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('R'))

	assert.Equal(t, "Reply all", updated.composeTitle)
}

func TestReplyStartsTypingAboveQuotedMessage(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('r'))
	updated = updateModel(t, updated, keyRune('O'))

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Contains(t, updated.activeDraft.Body, "On ")
	assert.True(t, strings.HasPrefix(updated.activeDraft.Body, "O"))
}

func TestEnterAdvancesComposeFocusBeforeBody(t *testing.T) {
	m := testModel()
	m.enterComposeState(
		&models.Message{AccountID: "personal", From: "me@example.com", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"},
		0,
	)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, 1, updated.focusIndex)
	assert.True(t, updated.composeEditing)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, 1, updated.focusIndex)
	assert.False(t, updated.composeEditing)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, 1, updated.focusIndex)
	assert.True(t, updated.composeEditing)

	// Enter keeps writing mode active while advancing to the next field,
	// in composeFocusOrder: to, cc, subject, body (D34).
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, focusCc, updated.focusIndex)
	assert.True(t, updated.composeEditing)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, focusSubject, updated.focusIndex)
	assert.True(t, updated.composeEditing)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, focusBody, updated.focusIndex)
	assert.True(t, updated.composeEditing)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, 3, updated.focusIndex)
	assert.True(t, updated.composeEditing)
}

func TestEnterInBodyAddsNewLineInsteadOfSending(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)
	m.composeEditing = true
	m.applyComposeFocus()

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Equal(t, stateCompose, updated.state)
	assert.Empty(t, service.sendCalls)
	assert.NotNil(t, updated.activeDraft)
	assert.Contains(t, updated.activeDraft.Body, "Body\n")
}

func TestEditKeyEntersWritingMode(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 1)

	updated := updateModel(t, m, keyRune('i'))

	assert.True(t, updated.composeEditing)
	assert.Equal(t, 1, updated.focusIndex)
}

func TestEscExitsWritingModeBeforeCancellingCompose(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)
	m.composeEditing = true
	m.applyComposeFocus()

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateCompose, updated.state)
	assert.False(t, updated.composeEditing)
	assert.Equal(t, "Exited writing mode", updated.statusMessage)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, updated.state)
	assert.Equal(t, "Compose cancelled", updated.statusMessage)
}

func TestForwardSetsComposeContext(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('f'))

	assert.Equal(t, stateCompose, updated.state)
	assert.Equal(t, 1, updated.focusIndex)
	assert.Equal(t, "Forward", updated.composeTitle)
	assert.True(t, updated.composeEditing)
}

func TestForwardKeyBuildsForwardDraft(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('f'))

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, 1, updated.focusIndex)
	assert.Contains(t, updated.activeDraft.Subject, "Fwd:")
	assert.Contains(t, updated.activeDraft.Body, "Forwarded message")
}

func TestReplyAllKeyBuildsReplyAllDraft(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('R'))

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, 3, updated.focusIndex)
	assert.Contains(t, updated.activeDraft.Subject, "Re:")
	assert.Contains(t, updated.activeDraft.To[0], "sender1@example.com")
	assert.Contains(t, updated.activeDraft.Cc[0], "copy@example.com")
}

func TestComposeAccountCyclesWithArrowKeys(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello"}, 0)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyDown})
	assert.Equal(t, "work", updated.activeDraft.AccountID)
	assert.Equal(t, "work@example.com", updated.activeDraft.From)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyUp})
	assert.Equal(t, "personal", updated.activeDraft.AccountID)
	assert.Equal(t, "me@example.com", updated.activeDraft.From)
}

func TestComposeJKMovesFocusInNormalMode(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 0)

	updated := updateModel(t, m, keyRune('j'))
	assert.Equal(t, focusTo, updated.focusIndex)
	assert.False(t, updated.composeEditing)

	updated = updateModel(t, updated, keyRune('j'))
	assert.Equal(t, focusCc, updated.focusIndex, "j follows composeFocusOrder (D34)")

	updated = updateModel(t, updated, keyRune('k'))
	assert.Equal(t, focusTo, updated.focusIndex)
}

func TestComposeHLCyclesAccountInNormalMode(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello"}, 0)

	updated := updateModel(t, m, keyRune('l'))
	assert.Equal(t, "work", updated.activeDraft.AccountID)
	assert.Equal(t, "work@example.com", updated.activeDraft.From)

	updated = updateModel(t, updated, keyRune('h'))
	assert.Equal(t, "personal", updated.activeDraft.AccountID)
	assert.Equal(t, "me@example.com", updated.activeDraft.From)
}

func TestGGAndGMoveListLikeVim(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.listCursor = len(m.messages) - 1

	updated := updateModel(t, m, keyRune('g'))
	assert.Equal(t, len(updated.messages)-1, updated.listCursor)

	updated = updateModel(t, updated, keyRune('g'))
	assert.Equal(t, 0, updated.listCursor)

	updated = updateModel(t, updated, keyRune('G'))
	assert.Equal(t, len(updated.messages)-1, updated.listCursor)
}

func TestZeroAndDollarJumpByPane(t *testing.T) {
	service := &messageServiceStub{inbox: sampleLongMessage()}
	m := testModelWithService(service)
	m.width = 120
	m.height = 24
	m.state = stateList
	m.listCursor = len(m.messages) - 1

	updated := updateModel(t, m, keyRune('0'))
	assert.Equal(t, 0, updated.listCursor)

	updated = updateModel(t, updated, keyRune('$'))
	assert.Equal(t, len(updated.messages)-1, updated.listCursor)

	updated.state = stateContent
	updated.syncContentViewport(true)
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyPgDown})
	assert.Positive(t, updated.contentViewport.YOffset)

	updated = updateModel(t, updated, keyRune('0'))
	assert.True(t, updated.contentViewport.AtTop())

	updated = updateModel(t, updated, keyRune('$'))
	assert.True(t, updated.contentViewport.AtBottom())

	updated.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 2)
	updated = updateModel(t, updated, keyRune('0'))
	assert.Equal(t, 0, updated.focusIndex)

	updated = updateModel(t, updated, keyRune('$'))
	assert.Equal(t, 3, updated.focusIndex)
}

func TestListLoadsNextPageNearBottom(t *testing.T) {
	service := &messageServiceStub{inbox: pagedInboxMessages(65)}
	m := testModelWithService(service)
	m.state = stateList
	m.prepareFreshMessageFetch()

	initialLoad := m.fetchMessages()
	require.NotNil(t, initialLoad)
	loadedMsg, ok := resolveCmdForTests(initialLoad)().(messagesLoadedMsg)
	require.True(t, ok)
	m = updateModel(t, m, loadedMsg)

	require.Len(t, m.messages, m.listFetchPageSize())
	assert.True(t, m.hasMoreMessages)

	m.listCursor = len(m.messages) - m.listFetchNextThreshold()
	updated, cmd := updateModelWithCmd(t, m, keyRune('j'))
	require.NotNil(t, cmd)
	assert.True(t, updated.messagesLoading)

	appendedMsg, ok := cmd().(messagesLoadedMsg)
	require.True(t, ok)
	updated = updateModel(t, updated, appendedMsg)

	assert.Len(t, updated.messages, m.listFetchPageSize()*2)
	assert.Equal(t, m.listFetchPageSize()*2, updated.fetchOffset)
	assert.True(t, updated.hasMoreMessages)
	assert.False(t, updated.messagesLoading)
	assert.Equal(t, len(m.messages)-m.listFetchNextThreshold()+1, updated.listCursor)
	assert.Equal(t, "msg-031", updated.messages[m.listFetchPageSize()].ID)
	assert.Equal(t, m.listFetchPageSize(), appendedMsg.nextOffset-len(appendedMsg.messages))
}

func TestLoadingTickAdvancesWhileMessagesLoading(t *testing.T) {
	m := testModel()
	m.messagesLoading = true
	m.loadingToken = 3
	m.loadingFrame = 0

	updatedAny, cmd := m.Update(loadingTickMsg{token: 3, frame: 1})
	updated := updatedAny.(Model)

	require.NotNil(t, cmd)
	assert.True(t, updated.messagesLoading)
	assert.Equal(t, 1, updated.loadingFrame)

	ignoredAny, ignoredCmd := updated.Update(loadingTickMsg{token: 2, frame: 2})
	ignored := ignoredAny.(Model)

	assert.Nil(t, ignoredCmd)
	assert.Equal(t, 1, ignored.loadingFrame)
}

func TestCtrlDUScrollsListLikeVim(t *testing.T) {
	service := &messageServiceStub{inbox: manyDraftMessages(20)}
	m := testModelWithService(service)
	m.messages = manyDraftMessages(20)
	m.state = stateList
	m.listCursor = 10

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlD})
	assert.Equal(t, 15, updated.listCursor)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyCtrlU})
	assert.Equal(t, 10, updated.listCursor)
}

func TestJKFallbackWorksEvenIfArrowBindingsAreStripped(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.keys.Up = key.NewBinding(key.WithKeys("up"), key.WithHelp("up", "up"))
	m.keys.Down = key.NewBinding(key.WithKeys("down"), key.WithHelp("down", "down"))

	updated := updateModel(t, m, keyRune('j'))
	assert.Equal(t, 1, updated.listCursor)

	updated = updateModel(t, updated, keyRune('k'))
	assert.Equal(t, 0, updated.listCursor)
}

func TestComposeEnterSavesAndSendsDraft(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})

	require.Len(t, service.composeCalls, 1)
	assert.Equal(t, "Hello", service.composeCalls[0].Subject)
	assert.Equal(t, []string{"user@example.com"}, service.composeCalls[0].To)
	assert.Equal(t, []string{"draft-42"}, service.sendCalls)
	assert.Equal(t, stateList, updated.state)
	assert.Nil(t, updated.activeDraft)
	assert.Equal(t, "Message sent", updated.statusMessage)
	assert.False(t, updated.statusError)
}

func TestSaveDraftCreatesDraftAndReturnsToList(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(
		&models.Message{AccountID: "personal", From: "me@example.com", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"},
		1,
	)

	updatedAny, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	updated := updatedAny.(Model)

	require.Len(t, service.composeCalls, 1)
	assert.Equal(t, stateList, updated.state)
	assert.Nil(t, updated.activeDraft)
	assert.Equal(t, "Draft saved", updated.statusMessage)
	assert.False(t, updated.statusError)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.Equal(t, "msg-1", reloaded.currentMessageID(), "the list keeps the cursor where compose was opened (D42)")
}

func TestSaveDraftUpdatesExistingDraft(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.enterComposeState(
		&models.Message{
			ID:        "draft-1",
			AccountID: "personal",
			From:      "me@example.com",
			To:        []string{"user@example.com"},
			Subject:   "Hello",
			Body:      "Body",
		},
		1,
	)

	updatedAny, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	updated := updatedAny.(Model)

	assert.Empty(t, service.composeCalls)
	require.Len(t, service.updateDraftCalls, 1)
	assert.Equal(t, "draft-1", service.updateDraftCalls[0].id)
	assert.Equal(t, "Draft saved", updated.statusMessage)
	assert.False(t, updated.statusError)
	require.NotNil(t, cmd)
}

func TestEnterOnDraftOpensComposeForEditing(t *testing.T) {
	service := &messageServiceStub{inbox: sampleDraftMessages()}
	m := testModelWithService(service)
	m.messages = sampleDraftMessages()
	m.state = stateList

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Equal(t, stateCompose, updated.state)
	assert.Equal(t, []string{"draft-1"}, service.markReadCalls)
	require.NotNil(t, updated.activeDraft)
	assert.Equal(t, "draft-1", updated.activeDraft.ID)
	assert.Equal(t, "Draft subject", updated.activeDraft.Subject)
	assert.Equal(t, 1, updated.focusIndex)
	assert.Equal(t, "Editing draft", updated.statusMessage)
	assert.False(t, updated.statusError)
	assert.True(t, updated.messages[0].IsRead)
}

// TestMovingSelectionLeavesMessagesUnread: moving in B no longer marks a
// message read (D18); every list motion leaves it unread.
func TestMovingSelectionLeavesMessagesUnread(t *testing.T) {
	keys := []tea.KeyMsg{
		{Type: tea.KeyDown}, {Type: tea.KeyUp}, keyRune('j'), keyRune('k'),
		{Type: tea.KeyPgDown}, {Type: tea.KeyPgUp}, {Type: tea.KeyCtrlD}, {Type: tea.KeyCtrlU},
		keyRune('G'), keyRune('g'), keyRune('g'), keyRune('L'), keyRune('H'), keyRune('M'),
	}
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.state = stateList
	moved := false
	for _, key := range keys {
		before := m.listCursor
		m = updateModel(t, m, key)
		moved = moved || m.listCursor != before
	}
	require.True(t, moved, "the keys moved the cursor")
	assert.Empty(t, service.markReadCalls)
	for _, msg := range m.messages {
		assert.False(t, msg.IsRead, "%s stays unread", msg.ID)
	}

	// n/N in B move to the next match without marking it read either.
	m.searchQuery = "Subject"
	m = updateModel(t, m, keyRune('n'))
	assert.Empty(t, service.markReadCalls)
	assert.False(t, m.messages[m.listCursor].IsRead, "n leaves the match unread")
}

// TestEnterMarksRead: opening the message with enter marks it read; n in
// the reader, which opens the next match there, marks that one read too.
func TestEnterMarksRead(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m = updateModel(t, m, keyRune('j'))
	require.Empty(t, service.markReadCalls)

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Equal(t, stateContent, m.state)
	assert.Equal(t, []string{"msg-2"}, service.markReadCalls)
	assert.True(t, m.messages[1].IsRead)

	m.searchQuery = "Subject"
	m = updateModel(t, m, keyRune('n'))
	assert.Equal(t, 0, m.listCursor)
	assert.Equal(t, []string{"msg-2", "msg-1"}, service.markReadCalls)
}

func TestOpeningContentMarksUnreadMessageAsRead(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	// → switches tabs now; it never opens the reader.
	right := updateModel(t, m, tea.KeyMsg{Type: tea.KeyRight})
	assert.Equal(t, stateList, right.state)
	assert.Empty(t, service.markReadCalls)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Equal(t, stateContent, updated.state)
	assert.Equal(t, []string{"msg-1"}, service.markReadCalls)
	assert.True(t, updated.messages[0].IsRead)
}

func TestEnterOpensContentForRegularMessage(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Equal(t, stateContent, updated.state)
	assert.Equal(t, []string{"msg-1"}, service.markReadCalls)
	assert.True(t, updated.messages[0].IsRead)
}

func TestPickerEnterAppliesAccount(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.accountNames = []string{"Outlook", "Gmail"}
	m.sidebarCursor = 1 // Sent: choosing an account keeps the tab
	m.state = stateList

	m = updateModel(t, m, keyRune('@'))
	require.True(t, m.pickerOpen)
	assert.Equal(t, 0, m.pickerCursor, "the cursor starts on All accounts")
	m = updateModel(t, m, keyRune('j'))
	m = updateModel(t, m, keyRune('j'))

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	assert.False(t, updated.pickerOpen)
	assert.Equal(t, "Gmail", updated.activeAccountID)
	assert.Equal(t, stateList, updated.state)
	require.NotNil(t, cmd)

	loaded := updateModel(t, updated, cmd())
	assert.Equal(t, "Gmail", service.lastSearch.AccountID)
	assert.Equal(t, "Gmail", loaded.activeAccountID)
	assert.Equal(t, "Sent", loaded.currentFolder(), "the tab stays")

	// All accounts clears the scope.
	loaded = updateModel(t, loaded, keyRune('@'))
	assert.Equal(t, 2, loaded.pickerCursor, "the cursor starts on the active account")
	loaded = updateModel(t, loaded, keyRune('k'))
	loaded = updateModel(t, loaded, keyRune('k'))
	cleared, cmd := updateModelWithCmd(t, loaded, tea.KeyMsg{Type: tea.KeyEnter})
	assert.Empty(t, cleared.activeAccountID)
	assert.Equal(t, "Account scope cleared", cleared.statusMessage)
	require.NotNil(t, cmd)

	// A digit picks an account directly; esc, @ and q close without change.
	for _, closeKey := range []tea.KeyMsg{{Type: tea.KeyEsc}, keyRune('@'), keyRune('q')} {
		opened := updateModel(t, cleared, keyRune('@'))
		closed, closeCmd := updateModelWithCmd(t, opened, closeKey)
		assert.False(t, closed.pickerOpen, "%q closes the picker", closeKey.String())
		assert.Nil(t, closeCmd)
		assert.Empty(t, closed.activeAccountID)
	}
	digit := updateModel(t, updateModel(t, cleared, keyRune('@')), keyRune('1'))
	assert.Equal(t, "Outlook", digit.activeAccountID)
}

func TestContentViewportScrollsWithoutChangingSelection(t *testing.T) {
	service := &messageServiceStub{inbox: sampleLongMessage()}
	m := testModelWithService(service)
	m.width = 120
	m.height = 24
	m.state = stateContent
	m.syncContentViewport(true)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyDown})

	assert.Equal(t, stateContent, updated.state)
	assert.Equal(t, 0, updated.listCursor)
	assert.Positive(t, updated.contentViewport.YOffset)
}

func TestSearchModeFiltersCurrentMailboxLive(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updated := updateModel(t, m, keyRune('/'))
	assert.True(t, updated.searchActive)

	updated, cmd := updateModelWithCmd(t, updated, keyRune('2'))
	require.NotNil(t, cmd)
	assert.True(t, updated.searchDebouncing)
	assert.Empty(t, service.lastSearch.Query)

	updated, cmd = updateModelWithCmd(t, updated, searchDebounceMsg{token: updated.searchToken, query: updated.searchQuery})
	require.NotNil(t, cmd)
	updated = updateModel(t, updated, cmd())
	assert.True(t, updated.searchActive)
	assert.Equal(t, "2", updated.searchQuery)
	assert.False(t, updated.searchDebouncing)
	require.Len(t, updated.messages, 1)
	assert.Equal(t, "msg-2", updated.messages[0].ID)
	assert.Equal(t, "2", service.lastSearch.Query)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.False(t, updated.searchActive)
	assert.Equal(t, "2", updated.searchQuery)
	require.Len(t, updated.messages, 1)
	assert.Equal(t, "1 match · n/N next/prev", updated.statusMessage, "one count wording with the ruler, and · as the separator")
}

func TestSlashFallbackOpensSearchEvenIfConfiguredBindingDiffers(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.keys.Search = key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "search"))

	updated := updateModel(t, m, keyRune('/'))
	assert.True(t, updated.searchActive)
}

func TestSearchRepeatMovesAcrossFilteredResults(t *testing.T) {
	m := testModel()
	m.state = stateList
	m.searchQuery = "subject"
	m.searchInput.SetValue("subject")
	m.applySearchFilter()
	require.Len(t, m.messages, 2)

	updated := updateModel(t, m, keyRune('n'))
	assert.Equal(t, 1, updated.listCursor)
	assert.Equal(t, "msg-2", updated.messages[updated.listCursor].ID)

	updated = updateModel(t, updated, keyRune('N'))
	assert.Equal(t, 0, updated.listCursor)
	assert.Equal(t, "msg-1", updated.messages[updated.listCursor].ID)
}

func TestSearchResultsLoadNextPageNearBottom(t *testing.T) {
	service := &messageServiceStub{inbox: pagedInboxMessages(65)}
	for index := range service.inbox {
		service.inbox[index].Subject = "Critical match"
	}
	m := testModelWithService(service)
	m.state = stateList
	updated := updateModel(t, m, keyRune('/'))
	updated, cmd := updateModelWithCmd(t, updated, keyRune('c'))
	require.NotNil(t, cmd)
	for _, letter := range []rune{'r', 'i', 't', 'i', 'c', 'a', 'l'} {
		updated, cmd = updateModelWithCmd(t, updated, keyRune(letter))
		require.NotNil(t, cmd)
	}

	assert.True(t, updated.searchDebouncing)
	assert.Empty(t, service.lastSearch.Query)

	updated, cmd = updateModelWithCmd(t, updated, searchDebounceMsg{token: updated.searchToken, query: updated.searchQuery})
	require.NotNil(t, cmd)
	updated = updateModel(t, updated, cmd())

	require.Len(t, updated.messages, m.listFetchPageSize())
	assert.False(t, updated.messagesLoading)
	assert.False(t, updated.searchDebouncing)
	assert.True(t, updated.hasMoreMessages)
	assert.Equal(t, "critical", updated.searchQuery)
	assert.Equal(t, "critical", service.lastSearch.Query)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEnter})
	assert.False(t, updated.searchActive)

	updated.listCursor = len(updated.messages) - updated.listFetchNextThreshold()
	updated, cmd = updateModelWithCmd(t, updated, keyRune('j'))
	require.NotNil(t, cmd)
	assert.True(t, updated.messagesLoading)

	appendedMsg, ok := cmd().(messagesLoadedMsg)
	require.True(t, ok)
	updated = updateModel(t, updated, appendedMsg)

	require.Len(t, updated.messages, m.listFetchPageSize()*2)
	assert.Equal(t, "msg-031", updated.messages[m.listFetchPageSize()].ID)
	assert.False(t, updated.messagesLoading)
}

func TestSearchEscClearsFilterAndRestoresMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.searchQuery = "sender2"
	m.searchInput.SetValue("sender2")
	m.searchToken = 1
	m.prepareFreshMessageFetch()
	loadedMsg, ok := resolveCmdForTests(m.fetchMessages())().(messagesLoadedMsg)
	require.True(t, ok)
	m = updateModel(t, m, loadedMsg)
	require.Len(t, m.messages, 1)

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.NotNil(t, cmd)
	updated = updateModel(t, updated, cmd())

	assert.False(t, updated.searchActive)
	assert.Empty(t, updated.searchQuery)
	require.Len(t, updated.messages, 2)
	assert.Equal(t, "Search cleared", updated.statusMessage)
}

func TestContentViewportHalfPageDownWithoutChangingSelection(t *testing.T) {
	service := &messageServiceStub{inbox: sampleLongMessage()}
	m := testModelWithService(service)
	m.width = 120
	m.height = 24
	m.state = stateContent
	m.syncContentViewport(true)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlD})

	assert.Equal(t, stateContent, updated.state)
	assert.Equal(t, 0, updated.listCursor)
	assert.GreaterOrEqual(t, updated.contentViewport.YOffset, 3)
	assert.Less(t, updated.contentViewport.YOffset, updated.contentViewport.TotalLineCount())
}

func TestContentViewportPageDownAndTopBottomShortcuts(t *testing.T) {
	service := &messageServiceStub{inbox: sampleLongMessage()}
	m := testModelWithService(service)
	m.width = 120
	m.height = 24
	m.state = stateContent
	m.syncContentViewport(true)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
	assert.Equal(t, stateContent, updated.state)
	assert.Equal(t, 0, updated.listCursor)
	assert.Positive(t, updated.contentViewport.YOffset)

	updated = updateModel(t, updated, keyRune('G'))
	assert.True(t, updated.contentViewport.AtBottom())
	assert.Equal(t, 0, updated.listCursor)

	updated = updateModel(t, updated, keyRune('g'))
	assert.False(t, updated.contentViewport.AtTop())

	updated = updateModel(t, updated, keyRune('g'))
	assert.True(t, updated.contentViewport.AtTop())
	assert.Equal(t, 0, updated.listCursor)
}

func TestHMLJumpWithinVisibleListWindow(t *testing.T) {
	service := &messageServiceStub{inbox: manyDraftMessages(20)}
	m := testModelWithService(service)
	m.messages = manyDraftMessages(20)
	m.width = 120
	m.height = 24
	m.state = stateList
	m.listCursor = 5

	// At 120×24 the list has 13 rows (4–16; row 17 separates it from the
	// focus box): the section header and messages 0–11. H/M/L stay out of the
	// bottom scroll-off margin (the window can still scroll down), so they
	// pick messages 0, 4 and 9 and never scroll.
	require.Equal(t, 13, browseLayout(m).listRows)
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, visibleListMessages(m, browseLayout(m).listRows))

	topJump := updateModel(t, m, keyRune('H'))
	assert.Equal(t, 0, topJump.listCursor)
	assert.Equal(t, 0, topJump.listOffset)

	middleJump := updateModel(t, m, keyRune('M'))
	assert.Equal(t, 4, middleJump.listCursor)

	bottomJump := updateModel(t, m, keyRune('L'))
	assert.Equal(t, 9, bottomJump.listCursor)
	assert.Equal(t, 0, bottomJump.listOffset, "L does not scroll the list")
}

func TestColonOpensCommandPromptAndRunsMailboxCommand(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune(':'))
	assert.True(t, updated.commandActive)
	assert.False(t, updated.searchActive)
	assert.Equal(t, ": ", updated.searchInput.Prompt)

	updated.searchInput.SetValue("drafts")
	updatedAny, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run := updatedAny.(Model)

	assert.False(t, run.commandActive)
	assert.Equal(t, stateList, run.state)
	assert.Equal(t, 2, run.sidebarCursor)
	require.NotNil(t, cmd)
}

func TestColonOpensCommandPromptFromReplyMode(t *testing.T) {
	m := testModel()
	m.state = stateList
	m = updateModel(t, m, keyRune('r'))
	require.Equal(t, stateCompose, m.state)
	require.False(t, m.commandActive)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	updated = updateModel(t, updated, keyRune(':'))

	assert.True(t, updated.commandActive)
	assert.Equal(t, stateCompose, updated.state)
	assert.Equal(t, ": ", updated.searchInput.Prompt)

	updated.searchInput.SetValue("drafts")
	updatedAny, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run := updatedAny.(Model)

	assert.False(t, run.commandActive)
	assert.Equal(t, stateList, run.state)
	assert.Equal(t, 2, run.sidebarCursor)
	require.NotNil(t, cmd)
}

func TestUnknownCommandShowsError(t *testing.T) {
	m := testModel()
	m.commandActive = true
	m.searchInput.Prompt = ": "
	m.searchInput.SetValue("wat")

	updatedAny, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	updated := updatedAny.(Model)

	assert.False(t, updated.commandActive)
	assert.Equal(t, "Unknown command: wat", updated.statusMessage)
	assert.True(t, updated.statusError)
	assert.Nil(t, cmd)
}

func TestCommandPromptUsesHistoryWithArrowKeys(t *testing.T) {
	m := testModel()
	m.commandHistory = []string{"compose", "drafts", "quit"}
	m.openCommandPrompt()
	m.searchInput.SetValue("ref")
	m.commandDraft = "ref"

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyUp})
	assert.Equal(t, "quit", updated.searchInput.Value())

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyUp})
	assert.Equal(t, "drafts", updated.searchInput.Value())

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyDown})
	assert.Equal(t, "quit", updated.searchInput.Value())

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyDown})
	assert.Equal(t, "ref", updated.searchInput.Value())
}

func TestCommandPromptTabCompletesKnownCommands(t *testing.T) {
	m := testModel()
	m.openCommandPrompt()
	m.searchInput.SetValue("dr")

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "drafts", updated.searchInput.Value())

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "drafts", updated.searchInput.Value())
}

func TestCommandPromptTabCompletesExtendedCommands(t *testing.T) {
	m := testModel()
	m.openCommandPrompt()
	m.searchInput.SetValue("ar")

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "archive", updated.searchInput.Value())

	updated.searchInput.SetValue("he")
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "help", updated.searchInput.Value())
}

func TestCommandPromptTabCompletesAICommands(t *testing.T) {
	m := testModel()
	m.openCommandPrompt()
	m.searchInput.SetValue("compose-a")

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "compose-ai", updated.searchInput.Value())

	updated.searchInput.SetValue("reply-all-a")
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "reply-all-ai", updated.searchInput.Value())
}

func TestCommandPromptTabCompletesEmptyToFirstCommand(t *testing.T) {
	m := testModel()
	m.openCommandPrompt()

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "compose", updated.searchInput.Value())
}

func TestComposeOAndOOpenBodyInNormalMode(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 1)

	updated := updateModel(t, m, keyRune('o'))
	assert.True(t, updated.composeEditing)
	assert.Equal(t, 3, updated.focusIndex)
	assert.Contains(t, updated.activeDraft.Body, "Body\n")

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.False(t, updated.composeEditing)

	updated = updateModel(t, updated, keyRune('O'))
	assert.True(t, updated.composeEditing)
	assert.Equal(t, 3, updated.focusIndex)
}

func TestComposeGJumpsToLastField(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 0)

	updated := updateModel(t, m, keyRune('G'))

	assert.Equal(t, 3, updated.focusIndex)
	assert.False(t, updated.composeEditing)
}

func TestComposeCommandRefusesToReplaceDirtyDraft(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 1)
	m.activeDraft.Body = "Body\nchanged"

	updated := updateModel(t, m, keyRune(':'))
	require.True(t, updated.commandActive)
	updated.searchInput.SetValue("compose")

	updatedAny, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run := updatedAny.(Model)

	assert.Nil(t, cmd)
	assert.Equal(t, stateCompose, run.state)
	require.NotNil(t, run.activeDraft)
	assert.Equal(t, "Body\nchanged", run.activeDraft.Body)
	assert.Equal(t, "Unsaved draft. Save, send, or cancel before leaving compose", run.statusMessage)
	assert.True(t, run.statusError)
}

func TestComposeAICommandUsesAssistantAndOpensCompose(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Subject: "Kickoff", Body: "Here is a concise kickoff draft."}}
	m := testModelWithService(service)
	m.assistant = assistant

	m.openCommandPrompt()
	m.searchInput.SetValue("compose-ai --template compose-default Draft a kickoff note")

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	assert.Equal(t, "Generating AI draft…", updated.statusMessage)
	assert.True(t, updated.aiGenerating)
	assert.Equal(t, "AI draft", updated.aiLoadingLabel)

	updated = updateModel(t, updated, cmd())
	require.Len(t, assistant.requests, 1)
	assert.Equal(t, "compose", assistant.requests[0].Mode)
	assert.Equal(t, "compose-default", assistant.requests[0].Template)
	assert.Equal(t, "Draft a kickoff note", assistant.requests[0].Instruction)
	assert.Equal(t, stateCompose, updated.state)
	require.NotNil(t, updated.activeDraft)
	assert.Equal(t, "Kickoff", updated.activeDraft.Subject)
	assert.Equal(t, "Here is a concise kickoff draft.", updated.activeDraft.Body)
	assert.Equal(t, "AI Compose", updated.composeTitle)
	assert.True(t, updated.composeEditing)
	assert.False(t, updated.aiGenerating)
	assert.Equal(t, "AI draft ready", updated.statusMessage)
}

func TestReplyAICommandUsesSelectedMessageAndOpensReplyDraft(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Subject: "Re: Subject 1", Body: "Thanks, this works for us."}}
	m := testModelWithService(service)
	m.assistant = assistant
	m.state = stateList

	m.openCommandPrompt()
	m.searchInput.SetValue("reply-ai Accept and confirm")

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	assert.Equal(t, "Generating AI reply…", updated.statusMessage)

	updated = updateModel(t, updated, cmd())
	require.Len(t, assistant.requests, 1)
	assert.Equal(t, "reply", assistant.requests[0].Mode)
	assert.Equal(t, "Accept and confirm", assistant.requests[0].Instruction)
	require.NotNil(t, assistant.requests[0].Original)
	assert.Equal(t, "msg-1", assistant.requests[0].Original.ID)
	assert.Equal(t, stateCompose, updated.state)
	require.NotNil(t, updated.activeDraft)
	assert.Equal(t, "AI Reply", updated.composeTitle)
	assert.Equal(t, "Reply", composeHeaderLabel(updated.composeTitle), "the header maps it to Reply (D39)")
	assert.Contains(t, updated.activeDraft.Body, "Thanks, this works for us.")
	assert.Contains(t, updated.activeDraft.Body, "wrote:")
	assert.Less(t, strings.Index(updated.activeDraft.Body, "Thanks"), strings.Index(updated.activeDraft.Body, "wrote:"))
	assert.False(t, updated.composeEditing, "normal mode on the body after the insertion")
	assert.Equal(t, focusBody, updated.focusIndex)
	assert.Equal(t, aiDone, updated.aiBlock)
	assert.Equal(t, statusAIInserted, updated.statusMessage)
}

func TestReplyAICommandAcceptsTemplateFlag(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Subject: "Re: Subject 1", Body: "Confirmed."}}
	m := testModelWithService(service)
	m.assistant = assistant
	m.state = stateList

	m.openCommandPrompt()
	m.searchInput.SetValue("reply-ai --template reply-default Accept and confirm")

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	assert.True(t, updated.aiGenerating)

	updated = updateModel(t, updated, cmd())
	require.Len(t, assistant.requests, 1)
	assert.Equal(t, "reply-default", assistant.requests[0].Template)
	assert.Equal(t, "Accept and confirm", assistant.requests[0].Instruction)
	assert.False(t, updated.aiGenerating)
}

func TestComposeAICommandRejectsMissingTemplateValue(t *testing.T) {
	m := testModel()
	m.assistant = &draftAssistantStub{response: &models.GeneratedDraft{Body: "draft"}}
	m.openCommandPrompt()
	m.searchInput.SetValue("compose-ai --template")

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})

	assert.Nil(t, cmd)
	assert.True(t, updated.statusError)
	assert.Equal(t, "template name is required after --template", updated.statusMessage)
	assert.False(t, updated.aiGenerating)
}

func TestReplyAICommandRequiresSelection(t *testing.T) {
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Body: "Thanks"}}
	m := testModel()
	m.assistant = assistant
	m.messages = nil
	m.state = stateList
	m.openCommandPrompt()
	m.searchInput.SetValue("reply-ai")

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)

	updated = updateModel(t, updated, cmd())
	assert.True(t, updated.statusError)
	assert.Equal(t, "Select a message before generating an AI reply", updated.statusMessage)
}

func TestCountPrefixMovesListSelectionAndTargetsWithGGMotions(t *testing.T) {
	service := &messageServiceStub{inbox: pagedInboxMessages(8)}
	m := testModelWithService(service)
	m.messages = pagedInboxMessages(8)
	m.state = stateList

	updated := updateModel(t, m, keyRune('5'))
	updated = updateModel(t, updated, keyRune('j'))
	assert.Equal(t, 5, updated.listCursor)

	updated = updateModel(t, updated, keyRune('3'))
	updated = updateModel(t, updated, keyRune('g'))
	updated = updateModel(t, updated, keyRune('g'))
	assert.Equal(t, 2, updated.listCursor)

	updated = updateModel(t, updated, keyRune('6'))
	updated = updateModel(t, updated, keyRune('G'))
	assert.Equal(t, 5, updated.listCursor)
}

func TestCountPrefixMovesComposeFields(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 0)

	updated := updateModel(t, m, keyRune('2'))
	updated = updateModel(t, updated, keyRune('j'))
	assert.Equal(t, focusCc, updated.focusIndex, "2j: two fields on in composeFocusOrder")

	updated = updateModel(t, updated, keyRune('3'))
	updated = updateModel(t, updated, keyRune('g'))
	updated = updateModel(t, updated, keyRune('g'))
	assert.Equal(t, focusCc, updated.focusIndex, "3gg: the third field (cc)")

	updated = updateModel(t, updated, keyRune('4'))
	updated = updateModel(t, updated, keyRune('g'))
	updated = updateModel(t, updated, keyRune('g'))
	assert.Equal(t, focusSubject, updated.focusIndex)
}

func TestDeleteKeyTogglesDeleteAndRefreshesMessages(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.listCursor = 1

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"msg-2"}, service.toggleDeleteCalls)
	require.NotNil(t, cmd)

	reloaded := updateModel(t, updated, cmd())
	assert.NotEmpty(t, reloaded.messages)
	assert.Equal(t, 0, reloaded.listCursor)
	assert.Equal(t, "Message moved to trash. Press u to undo", updated.statusMessage)
	assert.False(t, updated.statusError)
}

// TestDeleteKeyPushesServerTrashMoveInBackground: the delete key must batch a
// background command that propagates the trash move to the IMAP server, and a
// failed push must surface in the status bar.
func TestDeleteKeyPushesServerTrashMoveInBackground(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.listCursor = 1

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)
	require.NotNil(t, cmd)

	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok, "delete must batch the list refresh with the background server push")
	pushed := false
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		if result, isPush := sub().(trashPushedMsg); isPush {
			pushed = true
			require.NoError(t, result.err)
			assert.Equal(t, "msg-2", result.id)
		}
	}
	require.True(t, pushed, "one batched command must run the server push")
	assert.Equal(t, []string{"msg-2"}, service.pushTrashCalls)

	failed := updateModel(t, updated, trashPushedMsg{id: "msg-2", err: errors.New("can't reach imap.example:993: connection refused")})
	assert.True(t, failed.statusError)
	assert.Equal(t, "In trash here; the server copy moves on the next sync (can't reach imap.example:993: connection refused)", failed.statusMessage)
}

func TestDeleteUndoRestoresMessageToMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.listCursor = 1

	deletedAny, fetchCmd := m.Update(keyRune('d'))
	deleted := deletedAny.(Model)
	require.NotNil(t, fetchCmd)
	reloaded := updateModel(t, deleted, fetchCmd())
	require.NotNil(t, reloaded.pendingUndo)

	undoneAny, undoFetchCmd := reloaded.Update(keyRune('u'))
	undone := undoneAny.(Model)
	assert.Nil(t, undone.pendingUndo)
	assert.Equal(t, "Undo applied", undone.statusMessage)
	require.NotNil(t, undoFetchCmd)

	restored := updateModel(t, undone, undoFetchCmd())
	assert.Len(t, restored.messages, 2)
	assert.Equal(t, "msg-2", restored.messages[restored.listCursor].ID)
	assert.False(t, service.inbox[1].IsDeleted)
}

func TestArchiveUndoRestoresInboxLabel(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.listCursor = 0

	archivedAny, fetchCmd := m.Update(keyRune('a'))
	archived := archivedAny.(Model)
	require.NotNil(t, fetchCmd)
	reloaded := updateModel(t, archived, fetchCmd())
	require.NotNil(t, reloaded.pendingUndo)

	undoneAny, undoFetchCmd := reloaded.Update(keyRune('u'))
	undone := undoneAny.(Model)
	require.NotNil(t, undoFetchCmd)
	restored := updateModel(t, undone, undoFetchCmd())

	assert.Contains(t, restored.messages[restored.listCursor].Labels, "inbox")
	assert.NotContains(t, restored.messages[restored.listCursor].Labels, "archive")
	assert.False(t, service.inbox[0].IsDeleted)
	assert.False(t, service.inbox[0].IsSpam)
}

func TestUndoExpiresAndClearsPendingState(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	deletedAny, fetchCmd := m.Update(keyRune('d'))
	deleted := deletedAny.(Model)
	require.NotNil(t, fetchCmd)
	reloaded := updateModel(t, deleted, fetchCmd())
	require.NotNil(t, reloaded.pendingUndo)
	token := reloaded.pendingUndo.token

	expired := updateModel(t, reloaded, undoExpiredMsg{token: token})

	assert.Nil(t, expired.pendingUndo)
	assert.NotContains(t, expired.statusMessage, "Press u to undo")
}

func TestDeleteBottomItemKeepsCursorNearBottomAfterReload(t *testing.T) {
	service := &messageServiceStub{inbox: manyDraftMessages(5)}
	m := testModelWithService(service)
	m.sidebarCursor = 2
	m.state = stateList
	m.listCursor = 4

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	require.NotNil(t, cmd)
	assert.Equal(t, 3, updated.listCursor)

	reloaded := updateModel(t, updated, cmd())
	require.Len(t, reloaded.messages, 4)
	assert.Equal(t, 3, reloaded.listCursor)
	assert.Equal(t, service.inbox[3].ID, reloaded.messages[reloaded.listCursor].ID)
}

func TestDeleteCanRemoveAutoSelectedNextMessage(t *testing.T) {
	service := &messageServiceStub{inbox: manyDraftMessages(5)}
	m := testModelWithService(service)
	m.sidebarCursor = 2
	m.state = stateList
	m.listCursor = 4

	firstAny, firstCmd := m.Update(keyRune('d'))
	first := firstAny.(Model)
	require.NotNil(t, firstCmd)
	require.Len(t, first.messages, 4)
	firstSelected, ok := first.selectedMessage()
	require.True(t, ok)

	secondAny, secondCmd := first.Update(keyRune('d'))
	second := secondAny.(Model)
	require.NotNil(t, secondCmd)
	require.Len(t, second.messages, 3)
	assert.Len(t, service.toggleDeleteCalls, 2)
	assert.NotEqual(t, service.toggleDeleteCalls[0], service.toggleDeleteCalls[1])
	assert.Equal(t, firstSelected.ID, service.toggleDeleteCalls[1])

	reloaded := updateModel(t, second, secondCmd())
	assert.Len(t, reloaded.messages, 3)
	assert.Equal(t, 2, reloaded.listCursor)
	assert.Equal(t, service.inbox[2].ID, reloaded.messages[reloaded.listCursor].ID)
}

func TestDeleteRemovesDraftFromDraftsMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleDraftMessages()}
	m := testModelWithService(service)
	m.sidebarCursor = 2
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"draft-1"}, service.toggleDeleteCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.Empty(t, reloaded.messages)
	assert.Equal(t, "Message moved to trash. Press u to undo", updated.statusMessage)
	assert.True(t, service.inbox[0].IsDeleted)
}

func TestDeleteRemovesSentMessageFromSentMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleSentMessages()}
	m := testModelWithService(service)
	m.sidebarCursor = 1
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"sent-1"}, service.toggleDeleteCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.Empty(t, reloaded.messages)
	assert.True(t, service.inbox[0].IsDeleted)
}

func TestDeleteRemovesSpamMessageFromSpamMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleSpamMessages()}
	m := testModelWithService(service)
	m.sidebarCursor = 5
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"spam-1"}, service.toggleDeleteCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.Empty(t, reloaded.messages)
	assert.True(t, service.inbox[0].IsDeleted)
}

func TestDeleteInTrashPermanentlyRemovesMessage(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{{
		ID:        "trash-1",
		AccountID: "personal",
		Subject:   "Deleted message",
		From:      "sender@example.com",
		To:        []string{"me@example.com"},
		Body:      "Already in trash",
		Labels:    []string{"inbox"},
		IsDeleted: true,
	}}}
	m := testModelWithService(service)
	m.sidebarCursor = 4
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"trash-1"}, service.deleteCalls)
	assert.Empty(t, service.toggleDeleteCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.Empty(t, reloaded.messages)
	assert.Equal(t, "Message permanently deleted. Press u to undo", updated.statusMessage)
	assert.Empty(t, service.inbox)
	assert.NotNil(t, reloaded.pendingUndo)

	undoneAny, undoFetchCmd := reloaded.Update(keyRune('u'))
	undone := undoneAny.(Model)
	require.NotNil(t, undoFetchCmd)
	restored := updateModel(t, undone, undoFetchCmd())
	assert.Len(t, restored.messages, 1)
	assert.Equal(t, "trash-1", restored.messages[0].ID)
	assert.True(t, restored.messages[0].IsDeleted)
}

func TestDeleteInTrashShowsErrorWhenPermanentDeleteFails(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{{
		ID:        "trash-1",
		AccountID: "personal",
		Subject:   "Deleted message",
		From:      "sender@example.com",
		To:        []string{"me@example.com"},
		Body:      "Already in trash",
		IsDeleted: true,
	}}, deleteErr: errors.New("delete failed")}
	m := testModelWithService(service)
	m.sidebarCursor = 4
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Nil(t, cmd)
	assert.Empty(t, service.deleteCalls)
	assert.Equal(t, "Permanent delete failed", updated.statusMessage)
	assert.True(t, updated.statusError)
	assert.Len(t, service.inbox, 1)
}

func TestArchiveKeyArchivesMessageAndRefreshesMessages(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('a'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"msg-1"}, service.archiveCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.NotEmpty(t, reloaded.messages)
	assert.Equal(t, "Message archived. Press u to undo", updated.statusMessage)
	assert.False(t, updated.statusError)
}

func TestCountPrefixArchivesMultipleMessagesAndUndoRestoresBatch(t *testing.T) {
	service := &messageServiceStub{inbox: pagedInboxMessages(5)}
	m := testModelWithService(service)
	m.messages = append([]*models.Message{}, service.inbox...)
	m.state = stateList

	updated := updateModel(t, m, keyRune('2'))
	updatedAny, fetchCmd := updated.Update(keyRune('a'))
	updated = updatedAny.(Model)

	require.NotNil(t, fetchCmd)
	assert.Equal(t, []string{"msg-001", "msg-002"}, service.archiveCalls)
	assert.Equal(t, "2 messages archived. Press u to undo", updated.statusMessage)

	reloaded := updateModel(t, updated, fetchCmd())
	require.NotNil(t, reloaded.pendingUndo)
	require.Len(t, reloaded.pendingUndo.snapshots(), 2)
	require.Len(t, reloaded.messages, 3)

	undoneAny, undoFetchCmd := reloaded.Update(keyRune('u'))
	undone := undoneAny.(Model)
	require.NotNil(t, undoFetchCmd)
	restored := updateModel(t, undone, undoFetchCmd())

	assert.Equal(t, "Undo applied", undone.statusMessage)
	assert.Len(t, restored.messages, 5)
	assert.Contains(t, restored.messages[0].Labels, "inbox")
	assert.Contains(t, restored.messages[1].Labels, "inbox")
}

func TestDotRepeatsLastArchiveAction(t *testing.T) {
	service := &messageServiceStub{inbox: pagedInboxMessages(4)}
	m := testModelWithService(service)
	m.messages = append([]*models.Message{}, service.inbox...)
	m.state = stateList

	firstAny, firstFetchCmd := m.Update(keyRune('a'))
	first := firstAny.(Model)
	require.NotNil(t, firstFetchCmd)
	first = updateModel(t, first, firstFetchCmd())

	repeatedAny, repeatFetchCmd := first.Update(keyRune('.'))
	repeated := repeatedAny.(Model)
	require.NotNil(t, repeatFetchCmd)
	_ = updateModel(t, repeated, repeatFetchCmd())

	assert.Equal(t, []string{"msg-001", "msg-002"}, service.archiveCalls)
	assert.Equal(t, repeatableActionArchive, repeated.lastAction)
	assert.Equal(t, "Message archived. Press u to undo", repeated.statusMessage)
}

func TestSpamKeyMarksMessageAsSpamAndRefreshesMessages(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('!'))
	updated := updatedAny.(Model)

	assert.Equal(t, []string{"msg-1"}, service.spamCalls)
	require.NotNil(t, cmd)
	reloaded := updateModel(t, updated, cmd())
	assert.NotEmpty(t, reloaded.messages)
	assert.Equal(t, "Message marked as spam. Press u to undo", updated.statusMessage)
	assert.False(t, updated.statusError)
}

func TestArchiveKeyShowsErrorWhenArchivingFails(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), archiveErr: errors.New("archive failed")}
	m := testModelWithService(service)
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('a'))
	updated := updatedAny.(Model)

	assert.Nil(t, cmd)
	assert.Equal(t, "Archive failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestSpamKeyShowsErrorWhenSpamUpdateFails(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), spamErr: errors.New("spam failed")}
	m := testModelWithService(service)
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('!'))
	updated := updatedAny.(Model)

	assert.Nil(t, cmd)
	assert.Equal(t, "Spam update failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestDeleteKeyDoesNothingWhenDeleteFails(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), toggleDeleteErr: errors.New("delete failed")}
	m := testModelWithService(service)
	m.state = stateList

	updatedAny, cmd := m.Update(keyRune('d'))
	updated := updatedAny.(Model)

	assert.Empty(t, service.toggleDeleteCalls)
	assert.Nil(t, cmd)
	assert.Equal(t, stateList, updated.state)
	assert.Equal(t, 0, updated.listCursor)
	assert.Equal(t, "Delete failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestTabAndShiftTabMoveComposeFocus(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 0)

	// tab follows composeFocusOrder: account, to, cc, subject, body (D34).
	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, focusTo, updated.focusIndex)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, focusCc, updated.focusIndex)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, focusSubject, updated.focusIndex)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyShiftTab})
	assert.Equal(t, focusCc, updated.focusIndex)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, focusBody, updated.focusIndex)
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, focusAccount, updated.focusIndex, "tab wraps around")
}

func TestEscCancelsComposeAndReturnsToList(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.listCursor = 1
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 1)

	updatedAny, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	updated := updatedAny.(Model)

	assert.Equal(t, stateList, updated.state)
	assert.Nil(t, updated.activeDraft)
	assert.Equal(t, "Compose cancelled", updated.statusMessage)
	assert.False(t, updated.statusError)
	require.NotNil(t, cmd)
	msg := cmd()
	reloaded := updateModel(t, updated, msg)
	assert.NotEmpty(t, reloaded.messages)
	assert.Equal(t, "msg-2", reloaded.currentMessageID(), "the cursor stays on the message compose was opened from (D42)")
}

func TestComposeSendErrorKeepsComposeState(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), sendErr: errors.New("send failed"), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})

	require.Len(t, service.composeCalls, 1)
	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Empty(t, service.sendCalls)
	assert.Equal(t, "send failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestSaveDraftErrorKeepsComposeState(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composeErr: errors.New("save failed")}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, "save failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestComposeCreateErrorKeepsComposeStateAndShowsError(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composeErr: errors.New("compose failed")}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 3)

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})

	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Equal(t, "compose failed", updated.statusMessage)
	assert.True(t, updated.statusError)
}

func TestArrowsAndHLSwitchTabs(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.activeAccountID = "Gmail"
	m.activeTagID = "work"
	// The 6-folder fixture draws its tabs in board order:
	// Inbox, Drafts, Sent, Archive, Spam, Trash.
	require.Equal(t, []string{"Inbox", "Drafts", "Sent", "Archive", "Spam", "Trash"}, visibleTabs(m))

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyRight})
	assert.Equal(t, "Drafts", updated.currentFolder())
	assert.Equal(t, stateList, updated.state)
	require.NotNil(t, cmd, "a tab switch reloads the list")
	assert.Empty(t, updated.statusMessage, "the tab change is visible; no status")
	assert.Equal(t, "Gmail", updated.activeAccountID, "the account scope carries over")
	assert.Equal(t, "work", updated.activeTagID, "the tag carries over")

	updated = updateModel(t, updated, keyRune('l'))
	assert.Equal(t, "Sent", updated.currentFolder())
	updated = updateModel(t, updated, keyRune('h'))
	assert.Equal(t, "Drafts", updated.currentFolder())
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyLeft})
	assert.Equal(t, "Inbox", updated.currentFolder())

	// Clamped at both ends, no wrap and no reload.
	clamped, cmd := updateModelWithCmd(t, updated, tea.KeyMsg{Type: tea.KeyLeft})
	assert.Equal(t, "Inbox", clamped.currentFolder())
	assert.Nil(t, cmd)

	last := updateModel(t, updated, keyRune('9'))
	last = updateModel(t, last, keyRune('l'))
	assert.Equal(t, "Trash", last.currentFolder(), "a count moves several tabs and clamps")
	again, cmd := updateModelWithCmd(t, last, keyRune('l'))
	assert.Equal(t, "Trash", again.currentFolder())
	assert.Nil(t, cmd)

	// In the reader, h/← go back to the list and l/→ do nothing.
	reader := updated
	reader.state = stateContent
	stay := updateModel(t, reader, keyRune('l'))
	assert.Equal(t, stateContent, stay.state)
	assert.Equal(t, "Inbox", stay.currentFolder())
	back := updateModel(t, reader, keyRune('h'))
	assert.Equal(t, stateList, back.state)
}

func TestQuitReturnsQuitCommand(t *testing.T) {
	m := testModel()

	updatedAny, cmd := m.Update(keyRune('q'))
	updated := updatedAny.(Model)

	assert.Equal(t, m.state, updated.state)
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd())
}

func TestTabSwitchFetches(t *testing.T) {
	service := &messageServiceStub{inbox: sampleSentMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = nil
	m.allMessages = nil

	m = updateModel(t, m, keyRune('2'))
	updated, cmd := updateModelWithCmd(t, m, keyRune('l'))
	assert.Equal(t, "Sent", updated.currentFolder())
	assert.Equal(t, 1, updated.sidebarCursor, "the folder store keeps production order")
	assert.True(t, updated.messagesLoading)
	require.NotNil(t, cmd)

	reloaded := updateModel(t, updated, cmd())
	assert.NotEmpty(t, reloaded.messages)
	assert.Equal(t, "sent-1", reloaded.messages[0].ID)
}

func TestFetchMessagesUsesLabelSelectionForAccountSection(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.sidebarItems = []string{"Inbox"}
	m.accountNames = []string{"Outlook", "Gmail"}
	m.sidebarCursor = 0
	m.activeAccountID = "Outlook" // what the @ picker sets

	cmd := m.fetchMessages()
	require.NotNil(t, cmd)
	loaded := updateModel(t, m, cmd())

	assert.Equal(t, []string{"inbox"}, service.lastSearch.Labels)
	assert.Equal(t, "Outlook", service.lastSearch.AccountID)
	require.Len(t, loaded.messages, 1)
	assert.Equal(t, "outlook-1", loaded.messages[0].ID)
	assert.Equal(t, "Inbox • Outlook", currentMailboxTitle(loaded))
}

func TestAccountSelectionShowsOnlyInboxMessagesForThatAccount(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.sidebarItems = []string{"Inbox"}
	m.accountNames = []string{"Outlook", "Gmail"}
	m.state = stateList

	m = updateModel(t, m, keyRune('@'))
	updated, cmd := updateModelWithCmd(t, m, keyRune('2'))
	require.NotNil(t, cmd)
	loaded := updateModel(t, updated, cmd())

	assert.Equal(t, "Gmail", service.lastSearch.AccountID)
	require.Len(t, loaded.messages, 1)
	assert.Equal(t, "gmail-1", loaded.messages[0].ID)
	assert.Equal(t, "Gmail", loaded.messages[0].AccountID)
}

func TestAccountScopeCarriesAcrossMailboxSelection(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.sidebarItems = []string{"Inbox", "Sent", "Drafts", "Archive", "Trash", "Spam"}
	m.accountNames = []string{"Outlook", "Gmail"}
	m.state = stateList

	m = updateModel(t, m, keyRune('@'))
	picked, cmd := updateModelWithCmd(t, m, keyRune('2'))
	loaded := updateModel(t, picked, cmd())
	assert.Equal(t, "Gmail", loaded.activeAccountID)

	// Inbox → Drafts → Sent in board order.
	loaded = updateModel(t, loaded, keyRune('2'))
	switched, cmd := updateModelWithCmd(t, loaded, keyRune('l'))
	require.NotNil(t, cmd)
	scoped := updateModel(t, switched, cmd())

	assert.Equal(t, "Gmail", service.lastSearch.AccountID)
	require.Len(t, scoped.messages, 1)
	assert.Equal(t, "gmail-2", scoped.messages[0].ID)
	assert.Equal(t, "Sent • Gmail", currentMailboxTitle(scoped))
}

func TestEscClearsActiveAccountScope(t *testing.T) {
	service := &messageServiceStub{inbox: sampleAccountMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.sidebarItems = []string{"Inbox", "Sent", "Drafts", "Archive", "Trash", "Spam"}
	m.accountNames = []string{"Outlook", "Gmail"}
	m.sidebarCursor = 1
	m.activeAccountID = "Gmail"
	m.activeTagID = "work"
	m.searchQuery = "report"

	// esc clears the search, then the tag, then the account scope.
	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Empty(t, updated.searchQuery)
	assert.Equal(t, "work", updated.activeTagID)
	assert.Equal(t, "Search cleared", updated.statusMessage)
	require.NotNil(t, cmd)

	updated, cmd = updateModelWithCmd(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Empty(t, updated.activeTagID)
	assert.Equal(t, "Gmail", updated.activeAccountID)
	assert.Equal(t, "Tag filter cleared", updated.statusMessage)
	require.NotNil(t, cmd)

	updated, cmd = updateModelWithCmd(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Empty(t, updated.activeAccountID)
	assert.Equal(t, "Account scope cleared", updated.statusMessage)
	require.NotNil(t, cmd)

	reloaded := updateModel(t, updated, cmd())
	assert.Empty(t, service.lastSearch.AccountID)
	assert.Equal(t, "Sent", currentMailboxTitle(reloaded))
}

func TestPickerTagHotkeySelectsTagAndLoadsMessages(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "github-1", AccountID: "personal", Subject: "GitHub alert", Labels: []string{"inbox", "github"}},
		{ID: "work-1", AccountID: "personal", Subject: "Work update", Labels: []string{"inbox", "work"}},
	}}
	m := testModelWithService(service)
	m.state = stateList

	// Outside the picker g is a motion, never a tag.
	assert.Empty(t, updateModel(t, m, keyRune('g')).activeTagID)

	m = updateModel(t, m, keyRune('@'))
	updated, cmd := updateModelWithCmd(t, m, keyRune('g'))

	assert.Equal(t, "github", updated.activeTagID)
	assert.Equal(t, "Tag selected: github", updated.statusMessage)
	assert.False(t, updated.pickerOpen)
	require.NotNil(t, cmd)

	loaded := updateModel(t, updated, cmd())

	assert.Equal(t, []string{"github"}, service.lastSearch.Labels)
	assert.Equal(t, "github", loaded.activeTagID)
	require.Len(t, loaded.messages, 1)
	assert.Equal(t, "github-1", loaded.messages[0].ID)
	assert.Equal(t, "github", currentMailboxTitle(loaded))
	loaded.width, loaded.height = 160, 30
	assert.Contains(t, strings.Split(ansi.Strip(renderHeader(loaded, 160)), "\n")[0], "#github ▾")
}

func TestPickerArrowNavigationMovesIntoAndOutOfTags(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "github-1", AccountID: "personal", Subject: "GitHub alert", Labels: []string{"inbox", "github"}},
		{ID: "work-1", AccountID: "personal", Subject: "Work update", Labels: []string{"inbox", "work"}},
	}}
	m := testModelWithService(service)
	m.state = stateList

	// Picker rows: All accounts, personal, work, #github, #work.
	m = updateModel(t, m, keyRune('@'))
	for range 3 {
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyDown})
	}
	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	loaded := updateModel(t, updated, cmd())
	assert.Equal(t, "github", loaded.activeTagID)
	assert.Equal(t, []string{"github"}, service.lastSearch.Labels)

	loaded = updateModel(t, loaded, keyRune('@'))
	assert.Equal(t, 3, loaded.pickerCursor, "the cursor starts on the active tag")
	loaded = updateModel(t, loaded, tea.KeyMsg{Type: tea.KeyDown})
	updated, cmd = updateModelWithCmd(t, loaded, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	loaded = updateModel(t, updated, cmd())
	assert.Equal(t, "work", loaded.activeTagID)
	assert.Equal(t, []string{"work"}, service.lastSearch.Labels)

	// Choosing the active tag again clears it.
	loaded = updateModel(t, loaded, keyRune('@'))
	updated, cmd = updateModelWithCmd(t, loaded, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	assert.Empty(t, updated.activeTagID)
	assert.Equal(t, "Tag filter cleared", updated.statusMessage)
	assert.Equal(t, "Inbox", updated.currentFolder())
}

// TestMessagesLoadedEmptyMailboxSaysItOnce: the list body says the view is
// empty; the status does not repeat it, the column header is not drawn over
// nothing, and the key line offers only keys that work without a message.
func TestMessagesLoadedEmptyMailboxSaysItOnce(t *testing.T) {
	m := testModel()
	m.width, m.height = 160, 36
	m.statusError = false

	updated, _ := m.Update(messagesLoadedMsg{})
	model := updated.(Model)

	assert.Empty(t, model.statusMessage)
	assert.False(t, model.statusError)
	view := ansi.Strip(model.View())
	assert.Equal(t, 1, strings.Count(view, "No messages"), view)
	assert.NotContains(t, view, "subject", "no column header over an empty list")
	keys := lastRow(view)
	assert.True(t, strings.HasPrefix(keys, " tab mailbox   ctrl+r sync   "), keys)
	assert.Contains(t, keys, "? help")
	for _, gone := range []string{"enter read", "r reply", "a archive", "space preview"} {
		assert.NotContains(t, keys, gone)
	}

	// Narrow: the hint wraps whole while there is room for it.
	model.width, model.height = 40, 20
	assert.Contains(t, ansi.Strip(model.View()), "   mailbox.")
	lines := renderEmptyList(model, 40, 2)
	require.Len(t, lines, 2)
	assert.True(t, strings.HasSuffix(strings.TrimRight(ansi.Strip(lines[1]), " "), "…"), "a hint with no row left is cut with …: %q", ansi.Strip(lines[1]))
}

func TestMessagesLoadedKeepsErrorStatus(t *testing.T) {
	m := testModel()
	m.statusMessage = "sync failed"
	m.statusError = true

	updated, _ := m.Update(messagesLoadedMsg{})
	model := updated.(Model)

	assert.Equal(t, "sync failed", model.statusMessage)
	assert.True(t, model.statusError)
}

func TestMarkReadKeyMarksMessageAsReadAndRefreshes(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	require.False(t, m.messages[0].IsRead)

	updated, cmd := updateModelWithCmd(t, m, keyRune('m'))

	assert.Equal(t, []string{"msg-1"}, service.markReadCalls)
	assert.True(t, updated.messages[0].IsRead)
	assert.Equal(t, "Message marked as read", updated.statusMessage)
	assert.False(t, updated.statusError)
	require.NotNil(t, cmd)
}

func TestMarkReadKeyMarksAReadMessageUnread(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages[0].IsRead = true

	updated, cmd := updateModelWithCmd(t, m, keyRune('m'))

	assert.Empty(t, service.markReadCalls)
	assert.Equal(t, []string{"msg-1"}, service.markUnreadCalls)
	assert.False(t, updated.messages[0].IsRead)
	assert.Equal(t, "Message marked as unread", updated.statusMessage)
	require.NotNil(t, cmd)

	// m again marks it read: the key toggles.
	updated = updateModel(t, updated, keyRune('m'))
	assert.Equal(t, []string{"msg-1"}, service.markReadCalls)
	assert.True(t, updated.messages[0].IsRead)
}

func TestRefreshKeyReloadsCurrentMailbox(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.statusMessage = "old status"

	updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyCtrlR})

	assert.Equal(t, "Mailbox refreshed", updated.statusMessage)
	assert.False(t, updated.statusError)
	require.NotNil(t, cmd)

	loaded := updateModel(t, updated, cmd())
	assert.Len(t, loaded.messages, 2)
}

func TestWindowSizeMsgSetsWidthAndHeight(t *testing.T) {
	m := testModel()

	updated := updateModel(t, m, tea.WindowSizeMsg{Width: 180, Height: 50})

	assert.Equal(t, 180, updated.width)
	assert.Equal(t, 50, updated.height)
}

func TestDownloadKeyShowsNoAttachmentsStatus(t *testing.T) {
	m := testModel()
	m.state = stateList

	updated := updateModel(t, m, keyRune('s'))

	assert.Equal(t, "No attachments to save", updated.statusMessage)
	assert.False(t, updated.statusError)
}

func TestDownloadKeyShowsSavedStatusWithAttachments(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{
			ID: "att-1", AccountID: "personal", Subject: "Has attachment",
			From: "sender@example.com", To: []string{"me@example.com"},
			Labels: []string{"inbox"},
			Attachments: []*models.Attachment{
				{Filename: "report.pdf", Size: 2048, MimeType: "application/pdf", Data: []byte("pdf content")},
				{Filename: "photo.jpg", Size: 1024, MimeType: "image/jpeg", Data: []byte("jpg content")},
			},
		},
	}}
	tmp := t.TempDir()
	original := downloadsDir
	downloadsDir = func() (string, error) { return tmp, nil }
	t.Cleanup(func() { downloadsDir = original })

	m := testModelWithService(service)
	m.state = stateList

	updated, cmd := updateModelWithCmd(t, m, keyRune('s'))
	assert.Equal(t, "Saving attachments…", updated.statusMessage)
	require.NotNil(t, cmd, "download must run asynchronously")

	done := updateModel(t, updated, cmd())
	assert.Contains(t, done.statusMessage, "Saved 2 attachment(s)")
	assert.False(t, done.statusError)

	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "both attachments must be written owner-only")
	for _, entry := range entries {
		info, statErr := entry.Info()
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "attachments must be 0600")
	}
}

func TestQuitCommandFromCommandPromptReturnsQuitCmd(t *testing.T) {
	m := testModel()
	m.openCommandPrompt()
	m.searchInput.SetValue("q")

	updatedAny, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run := updatedAny.(Model)

	assert.False(t, run.commandActive)
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd())
}

func TestQuitCommandBlockedByDirtyComposeState(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{AccountID: "personal", From: "me@example.com", Subject: "Hello", Body: "Body"}, 1)
	m.activeDraft.Body = "Body\nchanged"

	updated := updateModel(t, m, keyRune(':'))
	require.True(t, updated.commandActive)
	updated.searchInput.SetValue("quit")

	updatedAny, cmd := updated.Update(tea.KeyMsg{Type: tea.KeyEnter})
	run := updatedAny.(Model)

	assert.Nil(t, cmd)
	assert.Equal(t, stateCompose, run.state)
	assert.Equal(t, "Unsaved draft. Save, send, or cancel before leaving compose", run.statusMessage)
	assert.True(t, run.statusError)
}

func TestEscOnUnsavedComposeWarnsBeforeDiscarding(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 1)

	// Simulate the user editing the draft after opening the composer.
	m.activeDraft.Body = "Body with new content"

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateCompose, updated.state)
	assert.NotNil(t, updated.activeDraft)
	assert.Contains(t, updated.statusMessage, "Unsaved draft")

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateList, updated.state)
	assert.Nil(t, updated.activeDraft)
	assert.Equal(t, "Compose cancelled", updated.statusMessage)
}

func TestNonEscKeyDisarmsComposeDiscard(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 1)
	m.activeDraft.Body = "Body with new content"

	updated := updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Contains(t, updated.statusMessage, "Unsaved draft")

	// Any other key keeps composing and disarms the pending discard.
	updated = updateModel(t, updated, keyRune('j'))
	assert.Equal(t, stateCompose, updated.state)
	assert.False(t, updated.composeDiscardArmed)

	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, stateCompose, updated.state, "first esc after disarm must warn again")
	assert.Contains(t, updated.statusMessage, "Unsaved draft")

	// A key compose does not act on in normal mode disarms it too.
	for _, r := range []rune{'x', 'z', 'n', 'w'} {
		require.True(t, updated.composeDiscardArmed)
		updated = updateModel(t, updated, keyRune(r))
		assert.False(t, updated.composeDiscardArmed, "%q must disarm the discard", r)
		updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyEsc})
		assert.Equal(t, stateCompose, updated.state, "esc after %q must warn again, not discard", r)
	}
}

func TestComposePendingMotionDroppedOnUnhandledKey(t *testing.T) {
	m := testModel()
	m.enterComposeState(&models.Message{To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, focusSubject)
	m.composeEditing = false

	m = updateModel(t, m, keyRune('g'))
	require.Equal(t, "g", m.pendingMotion)
	m = updateModel(t, m, keyRune('x'))
	assert.Empty(t, m.pendingMotion, "a key between the two g's drops the chord")
	m = updateModel(t, m, keyRune('g'))
	assert.Equal(t, focusSubject, m.focusIndex, "g x g must not jump to the first field")
}

func TestGotoChordsSwitchMailbox(t *testing.T) {
	cases := []struct {
		key  rune
		item string
	}{
		{'i', "Inbox"},
		{'s', "Sent"},
		{'d', "Drafts"},
		{'a', "Archive"},
		{'t', "Trash"},
		{'!', "Spam"},
	}
	for _, tc := range cases {
		t.Run(string(tc.key), func(t *testing.T) {
			service := &messageServiceStub{inbox: sampleMessages()}
			m := testModelWithService(service)
			m.state = stateList

			updated := updateModel(t, m, keyRune('g'))
			assert.Equal(t, "g", updated.pendingMotion)

			updated, cmd := updateModelWithCmd(t, updated, keyRune(tc.key))
			assert.Equal(t, stateList, updated.state)
			assert.Equal(t, tc.item, strings.TrimSpace(updated.sidebarItems[updated.sidebarCursor]))
			assert.Equal(t, "Switched to "+tc.item, updated.statusMessage)
			assert.Empty(t, updated.pendingMotion)
			require.NotNil(t, cmd, "goto must reload the list")
		})
	}
}

func TestGotoWorksFromContentState(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateContent

	updated := updateModel(t, m, keyRune('g'))
	updated, cmd := updateModelWithCmd(t, updated, keyRune('s'))

	assert.Equal(t, stateList, updated.state)
	assert.Equal(t, "Sent", strings.TrimSpace(updated.sidebarItems[updated.sidebarCursor]))
	require.NotNil(t, cmd)
}

func TestGDDoesNotDeleteMessage(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	before := len(m.messages)

	updated := updateModel(t, m, keyRune('g'))
	updated = updateModel(t, updated, keyRune('d'))

	assert.Empty(t, service.toggleDeleteCalls, "gd must switch to Drafts, not trash the message")
	assert.Len(t, m.messages, before)
	assert.Equal(t, "Drafts", strings.TrimSpace(updated.sidebarItems[updated.sidebarCursor]))
}

func TestGThenUnknownKeyFallsThrough(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	m.listCursor = 0

	updated := updateModel(t, m, keyRune('g'))
	updated = updateModel(t, updated, keyRune('j'))

	assert.Empty(t, updated.pendingMotion)
	assert.Equal(t, 1, updated.listCursor, "g followed by j must fall through to plain movement")
}

func TestCountThenGotoDropsCount(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updated := updateModel(t, m, keyRune('3'))
	updated = updateModel(t, updated, keyRune('g'))
	updated, cmd := updateModelWithCmd(t, updated, keyRune('i'))

	assert.Equal(t, "Inbox", strings.TrimSpace(updated.sidebarItems[updated.sidebarCursor]))
	assert.Empty(t, updated.pendingCount)
	require.NotNil(t, cmd)
}

func TestStarSearchesBySenderEmail(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "m1", From: "Alice Example <alice@example.com>", Subject: "Hello", Labels: []string{"inbox"}},
		{ID: "m2", From: "alice@example.com", Subject: "Second", Labels: []string{"inbox"}},
	}}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	m.listCursor = 0

	updated, cmd := updateModelWithCmd(t, m, keyRune('*'))

	assert.Equal(t, "alice@example.com", updated.searchQuery)
	require.NotNil(t, cmd)
	loaded := updateModel(t, updated, cmd())
	assert.Contains(t, loaded.statusMessage, "messages from alice@example.com")
}

func TestHashSearchesBySubjectWithoutRePrefix(t *testing.T) {
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "m1", From: "bob@example.com", Subject: "Re: Fwd: Quarterly report", Labels: []string{"inbox"}},
	}}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	m.listCursor = 0

	updated, cmd := updateModelWithCmd(t, m, keyRune('#'))

	assert.Equal(t, "Quarterly report", updated.searchQuery)
	require.NotNil(t, cmd)
	loaded := updateModel(t, updated, cmd())
	assert.Contains(t, loaded.statusMessage, "matching Quarterly report")
}

func TestYankChordsCopyToClipboard(t *testing.T) {
	var captured string
	original := clipboardWriteAll
	clipboardWriteAll = func(text string) error { captured = text; return nil }
	t.Cleanup(func() { clipboardWriteAll = original })

	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "m1", From: "Carol <carol@example.com>", Subject: "Agenda", Body: "Full body text", Labels: []string{"inbox"}},
	}}
	newModel := func() Model {
		m := testModelWithService(service)
		m.state = stateList
		m.messages = service.inbox
		m.listCursor = 0
		return m
	}

	m := updateModel(t, newModel(), keyRune('y'))
	assert.Equal(t, "y", m.pendingMotion)
	m = updateModel(t, m, keyRune('y'))
	assert.Equal(t, "Full body text", captured)
	assert.Equal(t, "Yanked message body", m.statusMessage)

	m = updateModel(t, updateModel(t, newModel(), keyRune('y')), keyRune('s'))
	assert.Equal(t, "Agenda", captured)
	assert.Equal(t, "Yanked subject", m.statusMessage)

	m = updateModel(t, updateModel(t, newModel(), keyRune('y')), keyRune('f'))
	assert.Equal(t, "carol@example.com", captured)
	assert.Equal(t, "Yanked carol@example.com", m.statusMessage)
}

func TestYankClipboardErrorShowsError(t *testing.T) {
	original := clipboardWriteAll
	clipboardWriteAll = func(string) error { return errors.New("no clipboard") }
	t.Cleanup(func() { clipboardWriteAll = original })

	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox

	updated := updateModel(t, m, keyRune('y'))
	updated = updateModel(t, updated, keyRune('y'))

	assert.True(t, updated.statusError)
	assert.Equal(t, "Clipboard unavailable", updated.statusMessage)
}

func TestYankUnknownSuffixFallsThroughToMovement(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	m.listCursor = 0

	updated := updateModel(t, m, keyRune('y'))
	updated = updateModel(t, updated, keyRune('j'))

	assert.Empty(t, updated.pendingMotion)
	assert.Equal(t, 1, updated.listCursor, "y followed by j must fall through to movement")
}

func TestYankOnEmptyListReportsNothing(t *testing.T) {
	original := clipboardWriteAll
	clipboardWriteAll = func(string) error { t.Fatal("clipboard must not be touched"); return nil }
	t.Cleanup(func() { clipboardWriteAll = original })

	service := &messageServiceStub{}
	m := testModelWithService(service)
	m.state = stateList

	updated := updateModel(t, m, keyRune('y'))
	updated = updateModel(t, updated, keyRune('y'))

	assert.Equal(t, "Nothing to yank", updated.statusMessage)
}

func visualTestMessages() []*models.Message {
	return []*models.Message{
		{ID: "v1", AccountID: "personal", Subject: "One", Labels: []string{"inbox"}, IsRead: true},
		{ID: "v2", AccountID: "personal", Subject: "Two", Labels: []string{"inbox"}, IsRead: true},
		{ID: "v3", AccountID: "personal", Subject: "Three", Labels: []string{"inbox"}},
		{ID: "v4", AccountID: "personal", Subject: "Four", Labels: []string{"inbox"}},
	}
}

func visualTestModel(service *messageServiceStub) Model {
	m := testModelWithService(service)
	m.state = stateList
	m.messages = service.inbox
	m.allMessages = service.inbox
	m.listCursor = 0
	return m
}

func TestVisualModeEntersAndHighlightsRange(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)

	updated := updateModel(t, m, keyRune('V'))
	assert.True(t, updated.visualActive)
	assert.Equal(t, 0, updated.visualAnchor)

	updated = updateModel(t, updated, keyRune('j'))
	updated = updateModel(t, updated, keyRune('j'))
	assert.Equal(t, 2, updated.listCursor)

	assert.Equal(t, listCursorVisual, currentListCursorMode(updated, 0))
	assert.Equal(t, listCursorVisual, currentListCursorMode(updated, 1))
	assert.Equal(t, listCursorActive, currentListCursorMode(updated, 2))
	assert.Equal(t, listCursorNone, currentListCursorMode(updated, 3))
}

func TestVisualModeEscVAndQExitWithoutAction(t *testing.T) {
	for _, exit := range []tea.KeyMsg{{Type: tea.KeyEsc}, keyRune('V'), keyRune('q')} {
		service := &messageServiceStub{inbox: visualTestMessages()}
		m := visualTestModel(service)

		updated := updateModel(t, m, keyRune('V'))
		updated, cmd := updateModelWithCmd(t, updated, exit)

		assert.False(t, updated.visualActive)
		assert.Nil(t, cmd, "exit must not quit the app or trigger actions")
		assert.Empty(t, service.toggleDeleteCalls)
	}
}

func TestVisualModeDeleteTrashesRangeAndUndoRestores(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)

	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('j'))
	updated = updateModel(t, updated, keyRune('j'))
	updated, cmd := updateModelWithCmd(t, updated, keyRune('d'))

	assert.Equal(t, []string{"v1", "v2", "v3"}, service.toggleDeleteCalls)
	assert.False(t, updated.visualActive)
	assert.Contains(t, updated.statusMessage, "3 messages moved to trash")
	require.NotNil(t, updated.pendingUndo)
	assert.Len(t, updated.pendingUndo.snapshots(), 3)
	require.NotNil(t, cmd)

	restored := updateModel(t, updated, keyRune('u'))
	assert.Equal(t, "Undo applied", restored.statusMessage)
	assert.Nil(t, restored.pendingUndo)
}

func TestVisualModeArchiveAndSpamRange(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)
	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('j'))
	updated, _ = updateModelWithCmd(t, updated, keyRune('a'))
	assert.Equal(t, []string{"v1", "v2"}, service.archiveCalls)
	assert.False(t, updated.visualActive)

	service = &messageServiceStub{inbox: visualTestMessages()}
	m = visualTestModel(service)
	updated = updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('j'))
	updated, _ = updateModelWithCmd(t, updated, keyRune('!'))
	assert.Equal(t, []string{"v1", "v2"}, service.spamCalls)
	assert.False(t, updated.visualActive)
}

func TestVisualModeReverseSelection(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)
	m.listCursor = 2

	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('k'))
	updated = updateModel(t, updated, keyRune('k'))
	_, _ = updateModelWithCmd(t, updated, keyRune('d'))

	assert.Equal(t, []string{"v1", "v2", "v3"}, service.toggleDeleteCalls, "reverse selection must act from the top of the range")
}

func TestVisualModeMarkReadRange(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)
	m.listCursor = 2

	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('j'))
	updated, cmd := updateModelWithCmd(t, updated, keyRune('m'))

	assert.ElementsMatch(t, []string{"v3", "v4"}, service.markReadCalls)
	assert.False(t, updated.visualActive)
	assert.Contains(t, updated.statusMessage, "2 messages marked as read")
	require.NotNil(t, cmd)
}

func TestVisualModeGExtendsToBottom(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)

	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, keyRune('G'))
	_, _ = updateModelWithCmd(t, updated, keyRune('d'))

	assert.Len(t, service.toggleDeleteCalls, 4, "V+G+d must trash the whole list")
}

func TestVisualModeBlocksEnterAndCompose(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)

	updated := updateModel(t, m, keyRune('V'))
	for _, blocked := range []tea.KeyMsg{{Type: tea.KeyEnter}, keyRune('c'), keyRune('r'), {Type: tea.KeySpace, Runes: []rune{' '}}} {
		updated = updateModel(t, updated, blocked)
		assert.Equal(t, stateList, updated.state)
		assert.True(t, updated.visualActive)
		assert.False(t, updated.previewOpen, "space does not open D in visual mode")
	}
	assert.Nil(t, updated.activeDraft)
}

func TestVisualModeUnavailableOutsideList(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	for _, state := range []SessionState{stateContent} {
		m := visualTestModel(service)
		m.state = state
		updated := updateModel(t, m, keyRune('V'))
		assert.False(t, updated.visualActive)
	}
}

func TestVisualModeEmptyList(t *testing.T) {
	service := &messageServiceStub{}
	m := testModelWithService(service)
	m.state = stateList

	updated := updateModel(t, m, keyRune('V'))
	assert.False(t, updated.visualActive)
	assert.Equal(t, "No messages to select", updated.statusMessage)
}

func TestVisualAnchorClampsOnReload(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)
	m.listCursor = 3
	m = updateModel(t, m, keyRune('V'))
	require.True(t, m.visualActive)

	smaller := visualTestMessages()[:2]
	m = updateModel(t, m, messagesLoadedMsg{messages: smaller})
	assert.True(t, m.visualActive)
	assert.LessOrEqual(t, m.visualAnchor, len(m.messages)-1)

	m = updateModel(t, m, messagesLoadedMsg{messages: nil})
	assert.False(t, m.visualActive, "empty reload must leave visual mode")
}

func TestApplyRepeatableActionAdvancesWhenMessageStays(t *testing.T) {
	// In a view where the acted-on message stays visible, a count must touch
	// successive rows instead of hammering the same one.
	service := &messageServiceStub{inbox: []*models.Message{
		{ID: "s1", AccountID: "personal", Subject: "One", Labels: []string{"inbox"}},
		{ID: "s2", AccountID: "personal", Subject: "Two", Labels: []string{"inbox"}},
		{ID: "s3", AccountID: "personal", Subject: "Three", Labels: []string{"inbox"}},
	}}
	m := visualTestModel(service)

	cmd := m.applyRepeatableAction(repeatableActionSpam, 3)
	_ = cmd

	assert.Equal(t, []string{"s1", "s2", "s3"}, service.spamCalls)
}

func composeCommandModel(service *messageServiceStub) Model {
	m := testModelWithService(service)
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Hello", Body: "Body"}, 1)
	return m
}

func runComposeCommand(t *testing.T, m Model, command string) (Model, tea.Cmd) {
	t.Helper()
	m = updateModel(t, m, keyRune(':'))
	for _, r := range command {
		m = updateModel(t, m, keyRune(r))
	}
	return updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
}

func TestComposeCommandWSavesAndStays(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-1"}
	m := composeCommandModel(service)
	m.activeDraft.Body = "Edited body"

	updated, _ := runComposeCommand(t, m, "w")

	assert.Equal(t, stateCompose, updated.state, ":w must keep the composer open")
	assert.Equal(t, "Draft saved", updated.statusMessage)
	require.Len(t, service.composeCalls, 1)
}

func TestComposeCommandWQSavesAndCloses(t *testing.T) {
	for _, command := range []string{"wq", "x"} {
		service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-1"}
		m := composeCommandModel(service)
		m.activeDraft.Body = "Edited body"

		updated, cmd := runComposeCommand(t, m, command)

		assert.Equal(t, stateList, updated.state, command)
		assert.Equal(t, "Draft saved", updated.statusMessage)
		require.Len(t, service.composeCalls, 1, command)
		require.NotNil(t, cmd)
	}
}

func TestComposeCommandQWithUnsavedBlocks(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := composeCommandModel(service)
	m.activeDraft.Body = "Edited body"

	updated, _ := runComposeCommand(t, m, "q")

	assert.Equal(t, stateCompose, updated.state)
	assert.True(t, updated.statusError)
	assert.Contains(t, updated.statusMessage, "Unsaved draft")
}

func TestComposeCommandQAfterWCloses(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-1"}
	m := composeCommandModel(service)
	m.activeDraft.Body = "Edited body"

	updated, _ := runComposeCommand(t, m, "w")
	require.Equal(t, stateCompose, updated.state)

	updated, cmd := runComposeCommand(t, updated, "q")
	assert.Equal(t, stateList, updated.state, ":q after :w must close the composer")
	require.NotNil(t, cmd)
}

func TestComposeCommandQBangDiscards(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := composeCommandModel(service)
	m.activeDraft.Body = "Edited body"

	updated, cmd := runComposeCommand(t, m, "q!")

	assert.Equal(t, stateList, updated.state)
	assert.Equal(t, "Draft discarded", updated.statusMessage)
	assert.Empty(t, service.composeCalls, ":q! must not save the draft")
	require.NotNil(t, cmd)
}

func TestComposeCommandSendSendsDraft(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-9"}
	m := composeCommandModel(service)
	m.activeDraft.Body = "Edited body"

	updated, cmd := runComposeCommand(t, m, "send")

	assert.Equal(t, stateList, updated.state)
	assert.Equal(t, "Message sent", updated.statusMessage)
	assert.Equal(t, []string{"draft-9"}, service.sendCalls)
	require.NotNil(t, cmd)
}

func TestCommandCandidatesDependOnState(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	assert.Contains(t, m.commandPromptCandidates(), "inbox")
	assert.NotContains(t, m.commandPromptCandidates(), "wq")

	m = composeCommandModel(service)
	assert.Contains(t, m.commandPromptCandidates(), "wq")
	assert.NotContains(t, m.commandPromptCandidates(), "inbox")
}

func TestCommandWOutsideComposeFails(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	updated, _ := runComposeCommand(t, m, "w")

	assert.True(t, updated.statusError)
	assert.Equal(t, "No draft to save", updated.statusMessage)
}

func TestCommandQOutsideComposeQuits(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages()}
	m := testModelWithService(service)
	m.state = stateList

	m = updateModel(t, m, keyRune(':'))
	m = updateModel(t, m, keyRune('q'))
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	require.NotNil(t, cmd)
	assert.Equal(t, tea.Quit(), cmd())
}

func TestCtrlHDoesNothing(t *testing.T) {
	service := &messageServiceStub{inbox: visualTestMessages()}
	m := visualTestModel(service)

	for _, state := range []SessionState{stateList, stateContent} {
		m.state = state
		updated, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyCtrlH})
		assert.Equal(t, state, updated.state, "ctrl+h is unbound (D14)")
		assert.Nil(t, cmd)
	}

	m.state = stateList
	updated := updateModel(t, m, keyRune('V'))
	updated = updateModel(t, updated, tea.KeyMsg{Type: tea.KeyCtrlH})
	assert.Equal(t, stateList, updated.state, "visual selection must not lose the list")
	assert.True(t, updated.visualActive)
}

// TestDeletingTheLastMessageLandsOnTheOneAbove: deep in a paged list (pages
// pulled in by scrolling), deleting the bottom message puts the cursor on
// the message above it, also after the reload; before, the reload fetched
// only the first page, missed that message and sent the cursor to the top.
func TestDeletingTheLastMessageLandsOnTheOneAbove(t *testing.T) {
	inbox := manyDraftMessages(25)
	for _, msg := range inbox {
		msg.IsDraft = false
		msg.Labels = []string{"inbox"}
	}
	service := &messageServiceStub{inbox: inbox}
	m := testModelWithService(service)
	m.config = &config.Config{TUI: config.TUIConfig{ListPageSize: 10}}
	m.width, m.height = 120, 30
	m.fetchOffset = len(inbox) // three pages scrolled in
	m.listCursor = len(inbox) - 1
	above := inbox[len(inbox)-2].ID

	m, cmd := updateModelWithCmd(t, m, keyRune('d'))
	require.Equal(t, above, m.currentMessageID(), "the cursor steps up at once")
	var loaded bool
	for _, msg := range drainCmd(t, cmd) {
		if page, ok := msg.(messagesLoadedMsg); ok {
			loaded = true
			m = updateModel(t, m, page)
		}
	}
	require.True(t, loaded, "the delete reloads the list")
	assert.Equal(t, above, m.currentMessageID(), "and stays there after the reload")
	assert.Len(t, m.messages, len(inbox)-1, "every scrolled-in message is reloaded")
	assert.GreaterOrEqual(t, service.lastSearch.Limit, len(inbox)-1)

	// Undo brings the last message back, below everything loaded: the reload
	// reaches it and the cursor returns to it.
	m, cmd = updateModelWithCmd(t, m, keyRune('u'))
	loaded = false
	for _, msg := range drainCmd(t, cmd) {
		if page, ok := msg.(messagesLoadedMsg); ok {
			loaded = true
			m = updateModel(t, m, page)
		}
	}
	require.True(t, loaded, "the undo reloads the list")
	assert.Len(t, m.messages, len(inbox), "the restored message is in the list")
	assert.Equal(t, inbox[len(inbox)-1].ID, m.currentMessageID(), "and the cursor is on it")
}

// TestReloadKeepsThePlaceWhenTheMessageIsGone: a reload around a message
// that has left the view keeps the cursor's place instead of the top.
func TestReloadKeepsThePlaceWhenTheMessageIsGone(t *testing.T) {
	inbox := manyDraftMessages(5)
	service := &messageServiceStub{inbox: inbox}
	m := testModelWithService(service)
	m.listCursor = 2
	page := messagesLoadedMsg{messages: inbox[:4], targetCursor: 2, targetID: "gone"}
	m = updateModel(t, m, page)
	assert.Equal(t, 2, m.listCursor)
}
