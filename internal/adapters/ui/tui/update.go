package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"os"
	"path/filepath"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/compose"
	"github.com/kriuchkov/postero/pkg/format"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// Update clears a stale status on a key press (statusStale), routes msg and
// then, while compose is open, keeps the body's scroll offset in step with
// its cursor (the W body is drawn from the textarea's value, not its View;
// see compose_view.go).
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, isKey := msg.(tea.KeyMsg); isKey && m.statusStale(m.clock()) {
		// The user is at the keyboard and has had the status in view: give
		// its room back to the keys. A key that sets a status sets it anew.
		m.clearStatus()
	}
	next, cmd := m.route(msg)
	if updated, ok := next.(Model); ok && updated.state == stateCompose {
		updated.sizeComposeFieldInputs()
		updated.syncComposeBody()
		return updated, cmd
	}
	return next, cmd
}

func (m Model) route(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	if next, agentCmd, handled := m.updateAgent(msg); handled {
		return next, agentCmd
	}

	// The command line and compose (with its AI block) own the keyboard, but not
	// the rest: outbox flushes, snooze wakes, the IDLE watch, sync and AI
	// results must still land while they are open. A background message
	// feeds the focused input (its cursor blink) and then the main dispatcher.
	if _, isKey := msg.(tea.KeyMsg); !isKey && m.textInputOpen() {
		inputCmd := m.feedFocusedInput(msg)
		warning := m.statusMessage
		next, mainCmd := m.updateBrowse(msg)
		if updated, ok := next.(Model); ok && updated.composeDiscardArmed && updated.statusMessage != warning {
			// A background status replaced the "Unsaved draft … esc discard"
			// warning; disarm, so the next esc shows the warning again
			// instead of discarding a draft the user was not warned about.
			updated.composeDiscardArmed = false
			next = updated
		}
		return next, tea.Batch(inputCmd, mainCmd)
	}

	if m.state == stateCompose && m.aiBlock == aiRequest && !m.commandActive {
		// The AI block's ❯ input has the keyboard: enter sends, esc cancels.
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			switch {
			case keyMatches(keyMsg, m.keys.Esc):
				m.cancelAIRequest()
				return m, nil
			case keyMatches(keyMsg, m.keys.Enter):
				return m.submitAIBlock()
			}
			m.aiPromptInput, cmd = m.aiPromptInput.Update(keyMsg)
			return m, cmd
		}
	}

	if m.pickerOpen {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.updatePicker(keyMsg)
		}
	}
	if m.helpOpen {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.updateHelp(keyMsg)
		}
	}
	if m.linkPanelActive {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.updateLinkPanel(keyMsg)
		}
	}
	if m.choice != nil {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.updateChoice(keyMsg)
		}
	}
	if m.attachmentPanelActive {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.updateAttachmentPanel(keyMsg)
		}
	}

	if m.commandActive {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			switch {
			case keyMatches(msg, m.keys.Esc):
				m.closeCommandPrompt()
				m.setStatus("Command cancelled")
				return m, nil
			case keyMatches(msg, m.keys.Enter):
				return m.executeCommandPrompt()
			case msg.Type == tea.KeyUp:
				m.commandHistoryPrev()
				return m, nil
			case msg.Type == tea.KeyDown:
				m.commandHistoryNext()
				return m, nil
			case msg.Type == tea.KeyTab:
				m.completeCommandPrompt()
				return m, nil
			}
		}

		m.searchInput, cmd = m.searchInput.Update(msg)
		m.commandDraft = m.searchInput.Value()
		m.commandHistoryIx = -1
		return m, cmd
	}

	if m.state == stateSetup {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			return m.handleSetupKey(keyMsg)
		}
	}

	if m.state == stateCompose {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			// composeKey's model comes back even for a key it leaves to the
			// field: it has disarmed the pending discard and reset a pending
			// motion, and those must not be lost.
			next, keyCmd, handled := m.composeKey(keyMsg)
			if handled {
				return next, keyCmd
			}
			m = next
		}
		if !m.composeEditing {
			return m, nil
		}
		return m, m.feedComposeField(msg)
	}

	return m.updateBrowse(msg)
}

// textInputOpen reports whether a modal text input (the command line, or
// compose with its AI block) owns the keyboard.
func (m Model) textInputOpen() bool {
	return m.commandActive || m.state == stateCompose
}

// feedFocusedInput hands a non-key message (a cursor blink) to the text input
// that has focus, and returns that input's command.
func (m *Model) feedFocusedInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case m.commandActive:
		m.searchInput, cmd = m.searchInput.Update(msg)
	case m.state == stateCompose && m.aiBlock == aiRequest:
		m.aiPromptInput, cmd = m.aiPromptInput.Update(msg)
	case m.state == stateCompose && m.composeEditing:
		switch m.focusIndex {
		case focusTo:
			m.toInput, cmd = m.toInput.Update(msg)
		case focusCc:
			m.ccInput, cmd = m.ccInput.Update(msg)
		case focusSubject:
			m.subjectInput, cmd = m.subjectInput.Update(msg)
		case focusBody:
			m.bodyInput, cmd = m.bodyInput.Update(msg)
		}
	}
	return cmd
}

// updateBrowse is the main dispatcher: the search prompt, the browse keys
// and every background message.
func (m Model) updateBrowse(msg tea.Msg) (tea.Model, tea.Cmd) {
	if !m.searchActive {
		return m.dispatch(msg)
	}
	keyMsg, isKey := msg.(tea.KeyMsg)
	if !isKey {
		// The search prompt owns the keyboard only (D45): every other message
		// feeds the input (its cursor blink) and then the main dispatcher, so
		// AI results, trash pushes and the rest are never dropped.
		var inputCmd tea.Cmd
		m.searchInput, inputCmd = m.searchInput.Update(msg)
		next, mainCmd := m.dispatch(msg)
		return next, tea.Batch(inputCmd, mainCmd)
	}
	return m.updateSearchKey(keyMsg)
}

// updateSearchKey handles a key while `/` is being typed.
func (m Model) updateSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch {
	case keyMatches(msg, m.keys.Esc):
		clearCmd := m.clearSearch()
		m.setStatus("Search cleared")
		return m, clearCmd
	case keyMatches(msg, m.keys.Enter):
		m.searchActive = false
		m.searchInput.Blur()
		if strings.TrimSpace(m.searchQuery) == "" {
			m.setStatus("Search cleared")
			return m, nil
		}
		if m.searchDebouncing {
			m.searchDebouncing = false
			m.beginNewView()
			m.messages = nil
			m.allMessages = nil
			m.listCursor = 0
			return m, m.fetchMessages()
		}
		m.setStatus(m.searchStatusMessage())
		return m, nil
	}

	previousQuery := m.searchQuery
	m.searchInput, cmd = m.searchInput.Update(msg)
	m.searchQuery = strings.TrimSpace(m.searchInput.Value())
	if m.searchQuery == previousQuery {
		return m, cmd
	}
	m.searchToken++
	m.searchDebouncing = strings.TrimSpace(m.searchQuery) != ""
	if m.searchQuery == "" {
		m.searchDebouncing = false
		m.clearStatus()
		m.beginNewView()
		m.messages = nil
		m.allMessages = nil
		m.listCursor = 0
		return m, m.fetchMessages()
	}
	return m, m.searchDebounceCmd()
}

// dispatch is the main switch: the browse keys and every background message.
func (m Model) dispatch(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// D owns the keys it lists and swallows the rest, before counts and
		// list motions can act on the list behind it (D26).
		if m.state == stateList && m.previewOpen {
			if handled, previewCmd := m.handlePreviewKey(msg); handled {
				return m, previewCmd
			}
		}
		if m.captureCountPrefix(msg) {
			return m, nil
		}
		if handled, motionCmd := m.handleBrowseMotion(msg); handled {
			return m, motionCmd
		}
		if handled, visualCmd := m.handleVisualKey(msg); handled {
			return m, visualCmd
		}

		switch {
		case keyMatches(msg, m.keys.Quit):
			return m, m.quitCmd()
		case isSingleRune(msg, ':'):
			m.openCommandPrompt()
			return m, nil
		case keyMatches(msg, m.keys.Refresh):
			m.clearPendingCount()
			return m, m.refreshMailboxCmd()
		case keyMatches(msg, m.keys.Scope) && !m.userBound(msg):
			m.clearPendingCount()
			if m.state == stateList {
				m.openPicker()
			}
			return m, nil
		case keyMatches(msg, m.keys.Help) && !m.userBound(msg):
			m.openHelp()
			return m, nil
		case keyMatches(msg, m.keys.Preview) && !m.userBound(msg):
			m.clearPendingCount()
			switch m.state {
			case stateList:
				m.openPreview()
			case stateContent:
				return m, m.readerPageDown()
			case stateCompose, stateSetup:
			}
			return m, nil
		case m.state == stateContent && keyMatches(msg, m.keys.NextMessage):
			return m, m.readerStep(m.consumeCount())
		case m.state == stateContent && keyMatches(msg, m.keys.PrevMessage):
			return m, m.readerStep(-m.consumeCount())
		case keyMatches(msg, m.keys.Agent):
			m.clearPendingCount()
			return m.openAgentPanel()
		case keyMatches(msg, m.keys.Undo) && m.pendingSend != nil && m.state != stateCompose:
			m.clearPendingCount()
			return m.undoSend()
		case keyMatches(msg, m.keys.Undo) && m.pendingUndo != nil:
			m.clearPendingCount()
			snapshots := m.pendingUndo.snapshots()
			m.pendingUndo = nil
			for _, snapshot := range snapshots {
				if _, err := m.service.RestoreMessage(context.Background(), cloneMessage(snapshot)); err != nil {
					m.setError("Undo failed")
					return m, nil
				}
			}
			m.setStatus("Undo applied")
			if len(snapshots) > 0 {
				return m, m.fetchMessagesRestoring(snapshots[0].ID, len(snapshots))
			}
			return m, m.fetchMessages()
		case matchesRepeat(msg, m.keys.Repeat) && m.lastAction != repeatableActionNone:
			return m, m.applyRepeatableAction(m.lastAction, m.consumeCount())
		case matchesSearch(msg, m.keys.Search):
			m.openSearchPrompt()
			m.setStatus("Search the current mailbox")
			return m, nil
		case keyMatches(msg, m.keys.MarkRead):
			m.clearPendingCount()
			return m, m.toggleRead()
		case keyMatches(msg, m.keys.Star):
			m.clearPendingCount()
			return m, m.toggleStar()
		case keyMatches(msg, m.keys.Pin):
			m.clearPendingCount()
			return m, m.togglePin()
		case keyMatches(msg, m.keys.Esc) && m.state != stateContent && strings.TrimSpace(m.searchQuery) != "":
			// esc in B clears the search, then the tag, then the account scope.
			// In R esc goes back to the list first and keeps the search (D32).
			clearCmd := m.clearSearch()
			m.setStatus("Search cleared")
			return m, clearCmd
		case keyMatches(msg, m.keys.Esc) && m.state == stateList && strings.TrimSpace(m.activeTagID) != "":
			m.activeTagID = ""
			m.setStatus("Tag filter cleared")
			m.beginNewView()
			return m, m.fetchMessages()
		case keyMatches(msg, m.keys.Esc) && m.state == stateList && strings.TrimSpace(m.activeAccountID) != "":
			m.activeAccountID = ""
			m.setStatus("Account scope cleared")
			m.beginNewView()
			return m, m.fetchMessages()
		case keyMatches(msg, m.keys.Enter):
			m.clearPendingCount()
			if draft, ok := m.selectedDraft(); ok {
				m.markSelectedMessageRead(context.Background())
				m.enterComposeState(draft, focusTo)
				m.setComposeTitle("Draft")
				m.composeEditing = false
				m.setStatus("Editing draft")
				return m, nil
			}
			if m.state == stateList {
				if _, ok := m.selectedMessage(); ok {
					m.state = stateContent
					m.markSelectedMessageRead(context.Background())
					m.syncContentViewport(true)
					return m, nil
				}
			}
		case matchesUp(msg, m.keys.Up):
			count := m.consumeCount()
			if m.state == stateList {
				if m.listCursor > 0 {
					m.listCursor = max(0, m.listCursor-count)
					m.onListCursorMoved()
				}
				return m, m.maybeFetchMoreMessages()
			}
			m.contentViewport.SetYOffset(max(m.contentViewport.YOffset-count, 0))
		case matchesDown(msg, m.keys.Down):
			count := m.consumeCount()
			if m.state == stateList {
				if m.listCursor < len(m.messages)-1 {
					m.listCursor = min(len(m.messages)-1, m.listCursor+count)
					m.onListCursorMoved()
				}
				return m, m.maybeFetchMoreMessages()
			}
			m.contentViewport.SetYOffset(m.contentViewport.YOffset + count)
		case m.state == stateList && keyMatches(msg, m.keys.NextTab):
			return m, m.switchTab(m.consumeCount())
		case m.state == stateList && keyMatches(msg, m.keys.PrevTab):
			return m, m.switchTab(-m.consumeCount())
		case matchesRight(msg, m.keys.Right):
			count := m.consumeCount()
			if m.state == stateList {
				return m, m.switchTab(count)
			}
		case matchesLeft(msg, m.keys.Left):
			count := m.consumeCount()
			switch m.state {
			case stateList:
				return m, m.switchTab(-count)
			case stateContent:
				m.leaveReader()
			case stateCompose, stateSetup:
			}
		case keyMatches(msg, m.keys.PageUp):
			count := m.consumeCount()
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = max(0, m.listCursor-(10*count))
				m.onListCursorMoved()
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.PageUp()
			}
		case keyMatches(msg, m.keys.PageDown):
			count := m.consumeCount()
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = min(len(m.messages)-1, m.listCursor+(10*count))
				m.onListCursorMoved()
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.PageDown()
			}
		case keyMatches(msg, m.keys.HalfUp):
			count := m.consumeCount()
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = max(0, m.listCursor-(5*count))
				m.onListCursorMoved()
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.HalfPageUp()
			}
		case keyMatches(msg, m.keys.HalfDown):
			count := m.consumeCount()
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = min(len(m.messages)-1, m.listCursor+(5*count))
				m.onListCursorMoved()
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.HalfPageDown()
			}
		case keyMatches(msg, m.keys.Delete):
			action := repeatableActionTrash
			if m.isTrashSelection() {
				action = repeatableActionDelete
			}
			return m, m.applyRepeatableAction(action, m.consumeCount())
		case keyMatches(msg, m.keys.Archive):
			return m, m.applyRepeatableAction(repeatableActionArchive, m.consumeCount())
		case keyMatches(msg, m.keys.Spam):
			return m, m.applyRepeatableAction(repeatableActionSpam, m.consumeCount())
		case keyMatches(msg, m.keys.Download):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				// List rows are summaries without attachment blobs; load the
				// full message before saving.
				if len(selected.Attachments) == 0 && m.service != nil {
					if full, err := m.service.GetMessage(context.Background(), selected.ID); err == nil && full != nil {
						selected = *full
					}
				}
				if len(selected.Attachments) > 0 {
					m.setStatus("Saving attachments…")
					return m, saveAttachmentsCmd(selected)
				}
				m.setStatus("No attachments to save")
				return m, nil
			}
		case keyMatches(msg, m.keys.ToggleURLs):
			m.clearPendingCount()
			if m.state != stateContent {
				return m, nil
			}
			m.expandURLs = !m.expandURLs
			m.syncContentViewport(false)
			if m.expandURLs {
				m.setStatus("Showing full URLs")
			} else {
				m.setStatus("Collapsed URLs")
			}
			return m, nil
		case keyMatches(msg, m.keys.Decrypt):
			m.clearPendingCount()
			if m.state == stateList || m.state == stateContent {
				return m.decryptSelected()
			}
			return m, nil
		case keyMatches(msg, m.keys.Files):
			m.clearPendingCount()
			if m.state == stateList || m.state == stateContent {
				m.openAttachmentPanel()
			}
			return m, nil
		case keyMatches(msg, m.keys.Esc) && m.preview != nil && m.state == stateContent:
			m.preview = nil
			m.syncContentViewport(true)
			m.setStatus("Back to the message")
			return m, nil
		case keyMatches(msg, m.keys.Esc) && m.state == stateContent:
			// esc in R goes back to the list, never back to D (spec-main §3.5).
			m.clearPendingCount()
			m.leaveReader()
			return m, nil
		case keyMatches(msg, m.keys.Unsub):
			m.clearPendingCount()
			if m.state == stateList || m.state == stateContent {
				m.openUnsubscribePrompt()
			}
			return m, nil
		case keyMatches(msg, m.keys.Snooze):
			m.clearPendingCount()
			if m.state == stateList || m.state == stateContent {
				m.openSnoozePrompt()
			}
			return m, nil
		case keyMatches(msg, m.keys.Invite):
			m.clearPendingCount()
			if m.state == stateList || m.state == stateContent {
				m.openInvitationPrompt()
			}
			return m, nil
		case keyMatches(msg, m.keys.Thread):
			m.clearPendingCount()
			if m.state != stateContent {
				return m, nil
			}
			m.threadView = !m.threadView
			m.syncContentViewport(true)
			if m.threadView {
				m.setStatus(statusThreadOn)
			} else {
				m.setStatus(statusThreadOff)
			}
			return m, nil
		case keyMatches(msg, m.keys.Quote):
			m.clearPendingCount()
			if m.state == stateContent {
				m.toggleQuote()
			}
			return m, nil
		case keyMatches(msg, m.keys.Links):
			m.clearPendingCount()
			if m.state == stateContent || m.previewOpen {
				m.openLinkPanel()
			}
			return m, nil
		case keyMatches(msg, m.keys.SafeView):
			m.clearPendingCount()
			if m.state != stateList && m.state != stateContent {
				return m, nil
			}
			return m.openSafeView()
		case keyMatches(msg, m.keys.ReplyAI):
			m.clearPendingCount()
			if m.state != stateList && m.state != stateContent {
				return m, nil
			}
			return m.openReplyWithAIBlock(), nil
		case matchesReply(msg, m.keys.Reply):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				m.openReply(selected, false, "Reply")
			}
		case matchesReplyAll(msg, m.keys.ReplyAll):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				m.openReply(selected, true, "Reply all")
			}
		case matchesForward(msg, m.keys.Forward):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				// A forward carries the message's files, so their data loads.
				source, loaded := m.withAttachmentData(selected)
				if !loaded {
					return m, nil
				}
				draft := compose.BuildForward(&source, nil, "")
				files := compose.ForwardFiles(&source)
				m.enterComposeState(&models.Message{
					AccountID: selected.AccountID, From: m.senderForAccount(selected.AccountID), ThreadID: draft.ThreadID,
					Subject: draft.Subject, To: draft.To, Body: draft.Body, Attachments: files,
				}, focusTo)
				m.setComposeTitle("Forward")
				m.composeEditing = true
				m.applyComposeFocus()
				m.clearStatus()
				if len(files) > 0 {
					noun := "files"
					if len(files) == 1 {
						noun = "file"
					}
					m.setStatus(fmt.Sprintf("Forwarding with %d %s", len(files), noun))
				}
			}
		case matchesCompose(msg, m.keys.Compose):
			m.clearPendingCount()
			m.enterComposeState(&models.Message{AccountID: m.defaultAcctID, From: m.defaultFrom, Subject: "", To: []string{}, Body: ""}, focusAccount)
			m.setComposeTitle("Composer")
			m.composeEditing = false
			m.clearStatus()
		}
	case aiDraftGeneratedMsg:
		if msg.token != m.aiRequestToken {
			return m, nil // a newer request superseded this one
		}
		m.finishAIGeneration()
		if msg.draft == nil {
			return m, nil
		}
		if !m.aiResultMayOpenCompose() {
			// Compose holds a different draft (the user opened one while the
			// AI was working): never replace it.
			m.setStatus("AI draft not opened: another draft is open")
			return m, nil
		}
		// Compose takes the keyboard, so no prompt may keep it: `/` is
		// committed the way enter commits it (the query stays applied) and
		// `:` is closed, so its half-typed command never runs in compose.
		if m.searchActive {
			m.searchActive = false
			m.searchInput.Blur()
		}
		if m.commandActive {
			m.closeCommandPrompt()
		}
		m.enterComposeState(msg.draft, msg.focusIndex)
		m.setComposeTitle(msg.title)
		m.composeEditing = msg.composeEditing
		m.applyComposeFocus()
		m.setStatus(msg.status)
		return m, nil
	case aiReplyTextMsg:
		if msg.token != m.aiRequestToken {
			return m, nil // cancelled, superseded, or compose closed (D40)
		}
		m.finishAIGeneration()
		if m.state != stateCompose || msg.draftKey != m.composeSession || m.aiBlock != aiGenerating {
			return m, nil
		}
		m.applyAIReply(msg.subject, msg.body)
		return m, nil
	case aiDraftFailedMsg:
		if msg.token != m.aiRequestToken {
			return m, nil
		}
		m.finishAIGeneration()
		if msg.err != nil {
			if m.state == stateCompose && m.aiBlock == aiGenerating {
				m.aiBlock = aiFailed
				m.aiError = msg.err.Error()
				m.layoutCompose()
			}
			m.setError(msg.err.Error())
		}
		return m, nil
	case syncCompletedMsg:
		if m.syncsInFlight > 0 {
			m.syncsInFlight--
		}
		m.syncing = m.syncsInFlight > 0
		switch {
		case msg.err != nil:
			m.setRetryError("Sync failed: " + msg.err.Error())
		case msg.manual:
			m.lastSyncAt = m.clock()
			m.setOK(fmt.Sprintf("Synced %d messages", msg.count))
		default:
			m.lastSyncAt = m.clock()
		}
		m.prepareFreshMessageFetch()
		// The sync ran in the background, so the user may already be reading the
		// (locally loaded) list — keep their place through the refresh.
		if selectedID := m.currentMessageID(); selectedID != "" {
			return m, m.fetchMessagesForID(selectedID)
		}
		return m, m.fetchMessages()
	case trashPushedMsg:
		if msg.err != nil {
			// The service marked the message; the next sync moves the server
			// copy (syncer.pushPendingTrash).
			m.setError("In trash here; the server copy moves on the next sync (" + msg.err.Error() + ")")
		}
		return m, nil
	case demoSeededMsg:
		if msg.err != nil {
			m.setError("Demo setup failed: " + msg.err.Error())
		} else {
			m.setStatus(fmt.Sprintf("Demo mode — %d sample messages loaded", msg.count))
		}
		m.prepareFreshMessageFetch()
		return m, m.fetchMessages()
	case decryptedMsg:
		return m.handleDecrypted(msg), nil
	case mailArrivedMsg:
		return m.handleMailArrived(msg)
	case watchRetryMsg:
		return m, m.watchMailCmd()
	case unsubscribedMsg:
		return m.handleUnsubscribed(msg)
	case invitationAnsweredMsg:
		return m.handleInvitationAnswered(msg)
	case outboxDueMsg:
		return m.handleOutboxDue(msg)
	case outboxFlushedMsg:
		return m.handleOutboxFlushed(msg)
	case maintenanceTickMsg:
		// The agent proposal count rides the same tick: one cheap query, run
		// in the background like the rest of the maintenance.
		agentCount := m.agentCountCmd()
		if maintenance := m.maintenanceCmd(); maintenance != nil {
			return m, tea.Batch(agentCount, maintenance)
		}
		return m, tea.Batch(agentCount, maintenanceTickCmd())
	case maintenanceDoneMsg:
		return m.handleMaintenanceDone(msg)
	case editorFinishedMsg:
		m.handleEditorFinished(msg)
		return m, nil
	case externalOpenedMsg:
		if msg.err != nil {
			m.setError("Could not open " + msg.what + ": " + msg.err.Error())
		} else {
			m.setStatus("Opened " + msg.what)
		}
		return m, nil
	case attachmentsSavedMsg:
		switch {
		case msg.err != nil:
			m.setError("Attachment save failed: " + msg.err.Error())
		case msg.count == 0:
			m.setStatus("No attachments saved")
		default:
			m.setOK(fmt.Sprintf("Saved %d attachment(s) to %s", msg.count, msg.dir))
		}
		return m, nil
	case messagesLoadedMsg:
		if msg.scopeKey != "" && msg.scopeKey != m.currentMessageScopeKey() {
			return m, nil
		}
		m.activeAccountID = strings.TrimSpace(msg.activeAccountID)
		m.activeTagID = strings.TrimSpace(msg.activeTagID)
		m.searchDebouncing = false
		m.messagesLoading = false
		m.loadingFrame = 0
		m.fetchOffset = msg.nextOffset
		m.hasMoreMessages = msg.hasMore
		m.threadCountsPage = msg.messages
		if msg.appendPage {
			m.allMessages = mergeMessages(m.allMessages, msg.messages)
			if strings.TrimSpace(msg.activeTagID) == "" || len(m.sidebarTagSource) == 0 {
				m.sidebarTagSource = mergeMessages(m.sidebarTagSource, msg.messages)
			}
		} else {
			m.allMessages = append([]*models.Message{}, msg.messages...)
			if strings.TrimSpace(msg.activeTagID) == "" || len(m.sidebarTagSource) == 0 {
				m.sidebarTagSource = append([]*models.Message{}, msg.messages...)
			}
		}
		if msg.appendPage {
			selectedID := m.currentMessageID()
			m.messages = append([]*models.Message{}, m.allMessages...)
			m.restoreListCursor(selectedID)
		} else {
			m.applyFreshPage(msg)
		}
		if m.visualActive {
			if len(m.messages) == 0 {
				m.exitVisualMode()
			} else if m.visualAnchor >= len(m.messages) {
				m.visualAnchor = len(m.messages) - 1
			}
		}
		if m.announceSearchKind != searchByNone && !msg.appendPage {
			verb := "from"
			if m.announceSearchKind == searchBySubject {
				verb = "matching"
			}
			m.setStatus(fmt.Sprintf("%d messages %s %s", len(m.messages), verb, m.announceSearchTerm))
			m.announceSearchKind = searchByNone
		}
		// An empty view says so in the list body (renderEmptyList); the
		// status does not repeat it.
		m.syncContentViewport(true)
		// Refresh the store-side totals for the view this page belongs to.
		return m, tea.Batch(m.undoCountdownCmd(), m.fetchMailboxCountsCmd())
	case mailboxCountsMsg:
		// A late reply for a mailbox the user already left must not overwrite
		// the counters of the one they are looking at now.
		if msg.scopeKey != "" && msg.scopeKey != m.currentMessageScopeKey() {
			return m, nil
		}
		m.mailboxCounts = msg
		// Conversation sizes ride after the counts, not in the fetch batch,
		// so the batch a page load returns keeps its shape. Each loaded page
		// is counted once.
		threadsCmd := m.threadCountsCmd()
		m.threadCountsPage = nil
		return m, threadsCmd
	case threadCountsMsg:
		if m.threadCounts == nil {
			m.threadCounts = map[string]int{}
		}
		maps.Copy(m.threadCounts, msg.counts)
		return m, nil
	case searchDebounceMsg:
		if msg.token != m.searchToken || !m.searchDebouncing || strings.TrimSpace(msg.query) != strings.TrimSpace(m.searchQuery) {
			return m, nil
		}
		m.searchDebouncing = false
		m.beginNewView()
		m.messages = nil
		m.allMessages = nil
		m.listCursor = 0
		return m, m.fetchMessages()
	case loadingTickMsg:
		if !m.messagesLoading || msg.token != m.loadingToken {
			return m, nil
		}
		m.loadingFrame = msg.frame
		return m, m.loadingTickCmd()
	case aiLoadingTickMsg:
		if !m.aiGenerating || msg.token != m.aiLoadingToken {
			return m, nil
		}
		m.aiLoadingFrame = msg.frame
		return m, m.aiLoadingTickCmd()
	case undoExpiredMsg:
		if m.pendingUndo != nil && m.pendingUndo.token == msg.token {
			m.pendingUndo = nil
			// Clear only the status this undo window armed; anything shown
			// since then is newer and stays.
			if m.statusUndoToken == msg.token {
				m.clearStatus()
			}
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.syncContentViewport(false)
		if m.state == stateCompose {
			m.layoutCompose()
		}
	}

	return m, nil
}

func (m *Model) enterComposeState(draft *models.Message, focusIndex int) {
	if m.state != stateCompose {
		// Where compose returns to when it closes (D42).
		m.composeReturn = m.state
		m.composeReturnID = m.currentMessageID()
	}
	m.closePreview()
	if draft != nil && draft.ID == "" {
		// A new draft (not one reopened from the store) starts with the
		// account's signature under where the user types.
		draft.Body = compose.WithSignature(draft.Body, m.signatureFor(draft.AccountID))
	}
	m.resetAIBlock()
	m.state = stateCompose
	m.activeDraft = draft
	m.composeBaseline = draftBaseline(draft)
	m.composeOriginal = nil
	m.composeSavedAt = time.Time{}
	m.composeSession++
	m.composeBodyOffset = 0
	if m.composeWrap == nil {
		m.composeWrap = newComposeWrapCache()
	}
	m.loadKnownAddresses()
	m.pendingMotion = ""
	m.pendingCount = ""
	m.ccInput = textinput.New()
	m.configureComposeInputs()
	m.toInput.SetValue(strings.Join(draft.To, ", "))
	m.ccInput.SetValue(strings.Join(draft.Cc, ", "))
	m.subjectInput.SetValue(draft.Subject)
	m.bodyInput.SetValue(draft.Body)
	m.setComposeTitle(defaultComposeTitle(draft))
	m.composeEditing = false
	m.focusIndex = focusIndex
	m.layoutCompose()
	m.applyComposeFocus()
}

// openReply opens W on a reply to selected, as r, R and A do: the body is
// focused in writing mode with the cursor above the quote.
func (m *Model) openReply(selected models.Message, replyAll bool, title string) {
	sender := m.senderForAccount(selected.AccountID)
	draft := compose.BuildReply(&selected, compose.ReplyOptions{ReplyAll: replyAll, Self: []string{sender}})
	m.enterComposeState(&models.Message{
		AccountID: selected.AccountID, From: sender, ThreadID: draft.ThreadID, Meta: draft.Meta(),
		Subject: draft.Subject, To: draft.To, Cc: draft.Cc, Body: draft.Body,
	}, focusBody)
	m.composeOriginal = cloneMessage(&selected)
	m.aiPromptReplyAll = replyAll
	m.setComposeTitle(title)
	m.composeEditing = true
	m.applyComposeFocus()
	m.moveReplyCursorToStart()
	m.syncComposeBody()
	m.clearStatus()
}

// setComposeTitle names what compose is for; the header maps it to its
// label (D39).
func (m *Model) setComposeTitle(title string) {
	m.composeTitle = title
}

func defaultComposeTitle(draft *models.Message) string {
	if draft != nil && strings.TrimSpace(draft.ID) != "" {
		return "Draft"
	}
	return "Composer"
}

func (m *Model) applyComposeFocus() {
	m.toInput.Blur()
	m.ccInput.Blur()
	m.subjectInput.Blur()
	m.bodyInput.Blur()
	switch m.focusIndex {
	case focusAccount:
	case focusTo:
		m.toInput.Focus()
	case focusCc:
		m.ccInput.Focus()
	case focusSubject:
		m.subjectInput.Focus()
	default:
		m.bodyInput.Focus()
	}
}

func (m *Model) openComposeBody(atTop bool) {
	m.focusIndex = focusBody
	m.composeEditing = true
	m.applyComposeFocus()
	if atTop {
		m.bodyInput.CursorStart()
		m.clearStatus()
		return
	}
	body := m.bodyInput.Value()
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
		m.bodyInput.SetValue(body)
		if m.activeDraft != nil {
			m.activeDraft.Body = body
		}
	}
	m.bodyInput.CursorEnd()
	m.clearStatus()
}

func (m *Model) moveReplyCursorToStart() {
	// CursorUp moves by visual row, and long quoted lines soft-wrap into several
	// rows, so counting "\n" undershoots. Move up until the cursor sits on the
	// very first visual row, stopping if a step makes no progress (safety).
	prevRow, prevOffset := -1, -1
	for {
		row, offset := m.bodyInput.Line(), m.bodyInput.LineInfo().RowOffset
		if row == 0 && offset == 0 {
			break
		}
		if row == prevRow && offset == prevOffset {
			break
		}
		prevRow, prevOffset = row, offset
		m.bodyInput.CursorUp()
	}
	m.bodyInput.CursorStart()
}

// composeFocusPos is focusIndex's place in composeFocusOrder (D34).
func composeFocusPos(focusIndex int) int {
	for pos, focus := range composeFocusOrder {
		if focus == focusIndex {
			return pos
		}
	}
	return len(composeFocusOrder) - 1
}

// moveComposeFocus moves focus step fields along composeFocusOrder,
// stopping at the first and the last field (j/k and counts).
func (m *Model) moveComposeFocus(step int) {
	if step == 0 {
		return
	}
	m.jumpToComposeField(composeFocusPos(m.focusIndex) + step)
}

// cycleComposeFocus is tab (+1) and shift+tab (-1): they wrap around.
func (m *Model) cycleComposeFocus(step int) {
	n := len(composeFocusOrder)
	m.focusIndex = composeFocusOrder[((composeFocusPos(m.focusIndex)+step)%n+n)%n]
	m.applyComposeFocus()
}

func isSingleRune(msg tea.KeyMsg, value rune) bool {
	return msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == value
}

// userBound reports whether msg is a key the user can rebind in config
// (quit, refresh, compose, reply, forward, search, delete, mark read). The
// fixed @, ? and space keys yield to such a key, so a configured key keeps
// its action.
func (m Model) userBound(msg tea.KeyMsg) bool {
	for _, binding := range []key.Binding{
		m.keys.Quit, m.keys.Refresh, m.keys.Compose, m.keys.Reply,
		m.keys.Forward, m.keys.Search, m.keys.Delete, m.keys.MarkRead,
	} {
		if keyMatches(msg, binding) {
			return true
		}
	}
	return false
}

func matchesUp(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'k')
}

func matchesDown(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'j')
}

func matchesLeft(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'h')
}

func matchesRight(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'l')
}

func matchesSearch(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, '/')
}

func matchesCompose(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'c')
}

func matchesReply(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'r')
}

func matchesReplyAll(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'R')
}

func matchesForward(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, 'f')
}

func matchesRepeat(msg tea.KeyMsg, binding key.Binding) bool {
	return keyMatches(msg, binding) || isSingleRune(msg, '.')
}

func (m *Model) captureCountPrefix(msg tea.KeyMsg) bool {
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return false
	}
	r := msg.Runes[0]
	if r < '0' || r > '9' {
		return false
	}
	if r == '0' && m.pendingCount == "" {
		return false
	}
	m.pendingCount += string(r)
	return true
}

func (m *Model) clearPendingCount() {
	m.pendingCount = ""
}

func (m *Model) consumeCount() int {
	value := m.consumeExplicitCount()
	if value > 0 {
		return value
	}
	return 1
}

func (m *Model) consumeExplicitCount() int {
	if strings.TrimSpace(m.pendingCount) == "" {
		return 0
	}
	value, err := strconv.Atoi(m.pendingCount)
	m.pendingCount = ""
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func composeDraftHasContent(draft *models.Message) bool {
	if draft == nil {
		return false
	}
	if strings.TrimSpace(draft.Subject) != "" || strings.TrimSpace(draft.Body) != "" {
		return true
	}
	return len(trimRecipients(draft.To)) > 0 || len(trimRecipients(draft.Cc)) > 0 || len(trimRecipients(draft.Bcc)) > 0 ||
		len(attachmentInfos(draft)) > 0
}

func composeDraftEqual(left, right *models.Message) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return strings.EqualFold(strings.TrimSpace(left.AccountID), strings.TrimSpace(right.AccountID)) &&
		strings.TrimSpace(left.From) == strings.TrimSpace(right.From) &&
		strings.TrimSpace(left.Subject) == strings.TrimSpace(right.Subject) &&
		left.Body == right.Body &&
		slices.Equal(trimRecipients(left.To), trimRecipients(right.To)) &&
		slices.Equal(trimRecipients(left.Cc), trimRecipients(right.Cc)) &&
		slices.Equal(trimRecipients(left.Bcc), trimRecipients(right.Bcc)) &&
		sameFiles(left, right)
}

func (m Model) hasUnsavedComposeChanges() bool {
	if m.state != stateCompose || m.activeDraft == nil {
		return false
	}
	if m.composeBaseline == nil {
		return composeDraftHasContent(m.activeDraft)
	}
	return !composeDraftEqual(m.composeBaseline, m.activeDraft)
}

func (m *Model) resetComposeState() {
	m.resetAIBlock()
	m.composeOriginal = nil
	m.composeSavedAt = time.Time{}
	m.activeDraft = nil
	m.composeBaseline = nil
	m.composeEditing = false
	m.composeDiscardArmed = false
	m.pendingMotion = ""
	m.pendingCount = ""
}

// jumpToComposeField focuses the field at pos in composeFocusOrder (gg is
// the first, G the last, Ngg the Nth), clamped to the order.
func (m *Model) jumpToComposeField(pos int) {
	pos = max(0, min(pos, len(composeFocusOrder)-1))
	m.focusIndex = composeFocusOrder[pos]
	m.applyComposeFocus()
}

func (m *Model) handleComposeMotion(msg tea.KeyMsg) bool {
	if m.pendingMotion == "g" && !isSingleRune(msg, 'g') {
		m.pendingMotion = ""
	}

	switch {
	case isSingleRune(msg, 'g'):
		if m.pendingMotion == "g" {
			m.pendingMotion = ""
			if count := m.consumeExplicitCount(); count > 0 {
				m.jumpToComposeField(count - 1)
			} else {
				m.jumpToComposeField(0)
			}
			return true
		}
		m.pendingMotion = "g"
		return true
	case keyMatches(msg, m.keys.Top):
		m.pendingMotion = ""
		if count := m.consumeExplicitCount(); count > 0 {
			m.jumpToComposeField(count - 1)
		} else {
			m.jumpToComposeField(0)
		}
		return true
	case keyMatches(msg, m.keys.Bottom) || isSingleRune(msg, 'G'):
		m.pendingMotion = ""
		if count := m.consumeExplicitCount(); count > 0 {
			m.jumpToComposeField(count - 1)
		} else {
			m.jumpToComposeField(len(composeFocusOrder) - 1)
		}
		return true
	case isSingleRune(msg, '0'):
		m.pendingMotion = ""
		m.jumpToComposeField(0)
		return true
	case isSingleRune(msg, '$'):
		m.pendingMotion = ""
		m.jumpToComposeField(len(composeFocusOrder) - 1)
		return true
	default:
		return false
	}
}

// gotoMailboxTargets maps the second key of a g-prefixed goto chord to a
// mailbox command (vim-style: gi=inbox, gs=sent, gd=drafts, ga=archive,
// gt=trash, g!=spam, go=outbox, gz=snoozed).
var gotoMailboxTargets = map[rune]string{
	'i': "inbox",
	's': "sent",
	'd': "drafts",
	'a': "archive",
	't': "trash",
	'!': "spam",
	'o': "outbox",
	'z': "snoozed",
}

func (m *Model) handleBrowseMotion(msg tea.KeyMsg) (bool, tea.Cmd) {
	pending := m.pendingMotion
	m.pendingMotion = ""

	if pending == "g" && msg.Type == tea.KeyRunes && len(msg.Runes) == 1 {
		if target, ok := gotoMailboxTargets[msg.Runes[0]]; ok {
			m.clearPendingCount()
			if handled, cmd := m.switchMailbox(target); handled {
				return true, cmd
			}
			return true, nil
		}
	}
	if pending == "y" && m.handleYankChord(msg) {
		return true, nil
	}

	switch {
	case isSingleRune(msg, 'y') && (m.state == stateList || m.state == stateContent):
		m.pendingMotion = "y"
		return true, nil
	case isSingleRune(msg, '*') && (m.state == stateList || m.state == stateContent):
		return true, m.searchBySelected(searchBySender)
	case isSingleRune(msg, '#') && (m.state == stateList || m.state == stateContent):
		return true, m.searchBySelected(searchBySubject)
	case isSingleRune(msg, 'n'):
		return true, m.repeatSearch(m.consumeCount())
	case isSingleRune(msg, 'N'):
		return true, m.repeatSearch(-m.consumeCount())
	case isSingleRune(msg, 'H'):
		m.clearPendingCount()
		return m.jumpToListViewport(listViewportTop)
	case isSingleRune(msg, 'M'):
		m.clearPendingCount()
		return m.jumpToListViewport(listViewportMiddle)
	case isSingleRune(msg, 'L'):
		m.clearPendingCount()
		return m.jumpToListViewport(listViewportBottom)
	case isSingleRune(msg, 'g'):
		if pending == "g" {
			if m.state == stateList || m.state == stateContent {
				if count := m.consumeExplicitCount(); count > 0 {
					return true, m.jumpToIndexedPosition(count - 1)
				}
			}
			m.jumpToTop()
			return true, nil
		}
		m.pendingMotion = "g"
		return true, nil
	case keyMatches(msg, m.keys.Top):
		if m.state == stateList || m.state == stateContent {
			if count := m.consumeExplicitCount(); count > 0 {
				return true, m.jumpToIndexedPosition(count - 1)
			}
		}
		m.jumpToTop()
		return true, nil
	case keyMatches(msg, m.keys.Bottom) || isSingleRune(msg, 'G'):
		if m.state == stateList || m.state == stateContent {
			if count := m.consumeExplicitCount(); count > 0 {
				return true, m.jumpToIndexedPosition(count - 1)
			}
		}
		m.jumpToBottom()
		return true, nil
	case isSingleRune(msg, '0'):
		m.jumpToTop()
		return true, nil
	case isSingleRune(msg, '$'):
		m.jumpToBottom()
		return true, nil
	default:
		return false, nil
	}
}

type listViewportJump int

const (
	listViewportTop listViewportJump = iota
	listViewportMiddle
	listViewportBottom
)

func (m *Model) repeatSearch(step int) tea.Cmd {
	if strings.TrimSpace(m.searchQuery) == "" || len(m.messages) == 0 || step == 0 {
		return nil
	}
	if m.listCursor < 0 || m.listCursor >= len(m.messages) {
		m.listCursor = 0
	}
	if len(m.messages) > 1 {
		m.listCursor = (m.listCursor + step + len(m.messages)) % len(m.messages)
	}
	m.onListCursorMoved()
	m.setStatus(m.searchStatusMessage())
	return m.maybeFetchMoreMessages()
}

// jumpToListViewport moves the cursor to the top, middle or bottom message
// of the list window as drawn (H/M/L). Rows inside the scroll-off margin are
// skipped while the window can still scroll that way, so the jump never
// scrolls the list.
func (m *Model) jumpToListViewport(target listViewportJump) (bool, tea.Cmd) {
	if m.state != stateList || len(m.messages) == 0 {
		return false, nil
	}
	n := 20
	if m.height > 0 {
		n = listMessageRows(*m, browseLayout(*m).listRows)
	}
	visible := visibleListMessages(*m, n)
	if len(visible) == 0 {
		return true, nil
	}
	jumpIndex := visible[0]
	switch target {
	case listViewportTop:
	case listViewportMiddle:
		jumpIndex = visible[(len(visible)-1)/2]
	case listViewportBottom:
		jumpIndex = visible[len(visible)-1]
	}
	m.listCursor = jumpIndex
	m.onListCursorMoved()
	return true, nil
}

// visibleListMessages are the message indices of an n-row list window, past
// the scroll-off margin on a side where the window can still scroll.
func visibleListMessages(m Model, n int) []int {
	rows := buildListRows(m)
	start := listWindowStart(m.listOffset, listCursorRow(rows, m.listCursor), len(rows), n)
	end := min(start+n, len(rows))
	collect := func(lo, hi int) []int {
		var out []int
		for index := max(lo, 0); index < hi && index < len(rows); index++ {
			if rows[index].kind == listRowMessage {
				out = append(out, rows[index].msgIndex)
			}
		}
		return out
	}
	lo, hi := start, end
	off := min(listScrollOff, max(n-1, 0)/2)
	if start > 0 {
		lo += off
	}
	if end < len(rows) {
		hi -= off
	}
	if visible := collect(lo, hi); len(visible) > 0 {
		return visible
	}
	return collect(start, end)
}

// onListCursorMoved runs after every cursor move over the list. Moving in B
// no longer marks a message read (D18): opening it (enter, D, R) or m does.
// While the reader shows the selection (n/N in R), the move opens it, so it
// is marked; while D is open, syncContentViewport's landPreview marks the
// message D now shows. Dropping the state check restores marking on every
// move.
func (m *Model) onListCursorMoved() {
	if m.state == stateContent {
		m.markSelectedMessageRead(context.Background())
	}
	m.syncContentViewport(true)
}

func (m *Model) jumpToTop() {
	switch m.state {
	case stateList:
		if len(m.messages) == 0 {
			return
		}
		m.listCursor = 0
		m.onListCursorMoved()
	case stateContent:
		m.contentViewport.GotoTop()
	case stateCompose:
		m.jumpToComposeField(0)
	case stateSetup:
	}
}

func (m *Model) jumpToBottom() {
	switch m.state {
	case stateList:
		if len(m.messages) == 0 {
			return
		}
		m.listCursor = len(m.messages) - 1
		m.onListCursorMoved()
	case stateContent:
		m.contentViewport.GotoBottom()
	case stateCompose:
		m.jumpToComposeField(3)
	case stateSetup:
	}
}

func (m *Model) jumpToIndexedPosition(index int) tea.Cmd {
	if index < 0 {
		index = 0
	}
	switch m.state {
	case stateList:
		if len(m.messages) == 0 {
			return nil
		}
		m.listCursor = min(len(m.messages)-1, index)
		m.onListCursorMoved()
		return m.maybeFetchMoreMessages()
	case stateContent:
		lineCount := max(contentLineCount(m.wrappedBody), 1)
		m.contentViewport.SetYOffset(min(lineCount-1, index))
		return nil
	case stateCompose:
		m.jumpToComposeField(index)
		return nil
	case stateSetup:
		return nil
	}
	return nil
}

func (m Model) selectedMessage() (models.Message, bool) {
	if !m.browsingMessages() || len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return models.Message{}, false
	}
	msg := m.messages[m.listCursor]
	attachments := make([]*models.Attachment, 0, len(msg.Attachments))
	for _, attachment := range msg.Attachments {
		attachments = append(attachments, &models.Attachment{
			Filename:  attachment.Filename,
			Size:      attachment.Size,
			MimeType:  attachment.MimeType,
			Data:      append([]byte{}, attachment.Data...),
			ContentID: attachment.ContentID,
			Inline:    attachment.Inline,
		})
	}
	return models.Message{
		ID:          msg.ID,
		AccountID:   msg.AccountID,
		Subject:     msg.Subject,
		From:        msg.From,
		To:          append([]string{}, msg.To...),
		Cc:          append([]string{}, msg.Cc...),
		Bcc:         append([]string{}, msg.Bcc...),
		Body:        msg.Body,
		HTML:        msg.HTML,
		Date:        msg.Date,
		ThreadID:    msg.ThreadID,
		IsRead:      msg.IsRead,
		IsSpam:      msg.IsSpam,
		IsDraft:     msg.IsDraft,
		IsStarred:   msg.IsStarred,
		IsPinned:    msg.IsPinned,
		IsDeleted:   msg.IsDeleted,
		Labels:      append([]string{}, msg.Labels...),
		Size:        msg.Size,
		Attachments: attachments,
		// A list row knows its files by name only; withAttachmentData
		// loads them when an action needs their data.
		AttachmentSummary: slices.Clone(msg.AttachmentSummary),
		UID:               msg.UID,
		Mailbox:           msg.Mailbox,
		Flags:             msg.Flags,
		Meta:              msg.Meta.Clone(),
	}, true
}

func (m Model) isTrashSelection() bool {
	if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return false
	}
	if strings.TrimSpace(m.activeTagID) == "" && m.currentFolder() == "Trash" {
		return true
	}
	selected := m.messages[m.listCursor]
	return selected != nil && selected.IsDeleted
}

func (m Model) selectedDraft() (*models.Message, bool) {
	if !m.browsingMessages() || len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return nil, false
	}
	selected := m.messages[m.listCursor]
	if selected == nil || !selected.IsDraft {
		return nil, false
	}

	clone := &models.Message{
		ID:        selected.ID,
		AccountID: selected.AccountID,
		From:      selected.From,
		Subject:   selected.Subject,
		To:        append([]string{}, selected.To...),
		Cc:        append([]string{}, selected.Cc...),
		Bcc:       append([]string{}, selected.Bcc...),
		Body:      selected.Body,
		ThreadID:  selected.ThreadID,
		IsRead:    selected.IsRead,
		IsDraft:   selected.IsDraft,
		// W's ruler says when a stored draft was saved (D36).
		Date: selected.Date,
		// The files row names the draft's files; their data loads when one
		// is added or taken off (draftFiles).
		AttachmentSummary: attachmentInfos(selected),
	}
	if strings.TrimSpace(clone.From) == "" {
		clone.From = m.senderForAccount(clone.AccountID)
	}
	return clone, true
}

type searchByKind string

const (
	searchByNone    searchByKind = ""
	searchBySender  searchByKind = "sender"
	searchBySubject searchByKind = "subject"
)

// searchBySelected launches a backend search seeded from the selected message
// (vim-style: * by sender address, # by subject).
func (m *Model) searchBySelected(kind searchByKind) tea.Cmd {
	m.clearPendingCount()
	selected, ok := m.selectedMessage()
	if !ok {
		m.setStatus("No message selected")
		return nil
	}

	var term string
	switch kind {
	case searchBySender:
		term = format.ExtractEmail(selected.From)
	case searchBySubject:
		term = trimSubjectPrefixes(selected.Subject)
	case searchByNone:
		return nil
	}
	if strings.TrimSpace(term) == "" {
		m.setStatus("Nothing to search for")
		return nil
	}

	m.exitVisualMode()
	m.closePreview()
	m.leaveReader()
	m.searchActive = false
	m.searchDebouncing = false
	m.searchQuery = term
	m.searchInput.SetValue(term)
	m.searchToken++
	m.announceSearchKind = kind
	m.announceSearchTerm = term
	m.beginNewView()
	m.messages = nil
	m.allMessages = nil
	m.listCursor = 0
	m.setStatus("Searching " + term)
	return m.fetchMessages()
}

func trimSubjectPrefixes(subject string) string {
	trimmed := strings.TrimSpace(subject)
	for {
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "re:"):
			trimmed = strings.TrimSpace(trimmed[len("re:"):])
		case strings.HasPrefix(lower, "fwd:"):
			trimmed = strings.TrimSpace(trimmed[len("fwd:"):])
		case strings.HasPrefix(lower, "fw:"):
			trimmed = strings.TrimSpace(trimmed[len("fw:"):])
		default:
			return trimmed
		}
	}
}

// handleYankChord copies part of the selected message after a y-prefix
// (yy=body, ys=subject, yf=sender address). It reports whether the key was
// consumed as a yank chord.
func (m *Model) handleYankChord(msg tea.KeyMsg) bool {
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return false
	}

	var text, status string
	selected, ok := m.selectedMessage()
	switch msg.Runes[0] {
	case 'y':
		text, status = selected.Body, "Yanked message body"
	case 's':
		text, status = selected.Subject, "Yanked subject"
	case 'f':
		email := format.ExtractEmail(selected.From)
		text, status = email, "Yanked "+email
	default:
		// Not a yank chord — let the key fall through to normal handling.
		return false
	}

	m.clearPendingCount()
	if !ok || strings.TrimSpace(text) == "" {
		m.setStatus("Nothing to yank")
		return true
	}
	if err := clipboardWriteAll(text); err != nil {
		m.setError("Clipboard unavailable")
		return true
	}
	m.setStatus(status)
	return true
}

// switchMailbox moves the UI to the named mailbox and reloads the list. It is
// shared by the ":inbox"-style commands and the g-prefixed goto motions.
func (m *Model) switchMailbox(command string) (bool, tea.Cmd) {
	if !m.selectMailboxCommand(command) {
		return false, nil
	}
	m.exitVisualMode()
	m.closePreview()
	m.resetComposeState()
	m.leaveReader()
	m.setStatus("Switched to " + titleCaseASCII(command))
	m.beginNewView()
	return true, m.fetchMessages()
}

// saveActiveDraftNow persists the active draft; on failure it reports the
// error in the status line.
func (m *Model) saveActiveDraftNow() bool {
	if _, err := m.persistActiveDraft(context.Background()); err != nil {
		m.setError(err.Error())
		return false
	}
	return true
}

// sendActiveDraftNow persists and sends the active draft; on failure it
// reports the error in the status line.
func (m *Model) sendActiveDraftNow() bool {
	draft, err := m.persistActiveDraft(context.Background())
	if err != nil {
		m.setError(err.Error())
		return false
	}
	if draft == nil || draft.ID == "" {
		m.setError("draft was not saved")
		return false
	}
	if err := m.service.SendMessage(context.Background(), draft.ID); err != nil {
		m.setError(err.Error())
		return false
	}
	return true
}

// closeComposeToOrigin leaves the composer for where it was opened (D42):
// R when it was opened from R on the message still selected, the list
// otherwise. The list is reloaded keeping the cursor on that message.
func (m *Model) closeComposeToOrigin(kind statusKind, status string) tea.Cmd {
	origin, originID := m.composeReturn, m.composeReturnID
	m.resetComposeState()
	m.composeReturn, m.composeReturnID = stateList, ""
	if origin == stateContent && originID != "" && m.currentMessageID() == originID {
		m.state = stateContent
		m.syncContentViewport(false)
	} else {
		m.leaveReader()
	}
	m.setStatusKind(kind, status)
	if originID != "" {
		return m.fetchMessagesForID(originID)
	}
	return m.fetchMessages()
}

// leaveReader is every way back to the list from R or the composer (esc,
// h/←, a mailbox or folder switch, a search, compose closing). The
// conversation view is R's own: it is reset here (D32), so D and the list
// never lay out a whole thread, and a cursor move in B runs no thread query.
func (m *Model) leaveReader() {
	m.state = stateList
	// A quote Q showed folds again the next time the message is read.
	m.quoteShownFor = ""
	if m.threadView {
		m.threadView = false
		m.syncContentViewport(true)
	}
	// The thread toggle's word no longer holds once R is left (D32 resets it).
	if !m.statusError && (m.statusMessage == statusThreadOn || m.statusMessage == statusThreadOff) {
		m.clearStatus()
	}
}

// readerStep is J (+1) and K (−1) in R: the next or previous message in list
// order, opened in place and marked read; at the end of a page the next one
// loads.
func (m *Model) readerStep(delta int) tea.Cmd {
	next := m.listCursor + delta
	switch {
	case len(m.messages) == 0:
		return nil
	case next >= len(m.messages):
		next = len(m.messages) - 1
	case next < 0:
		next = 0
	}
	if next == m.listCursor {
		if delta > 0 && m.hasMoreMessages {
			m.setStatus("Loading more…")
		} else if delta > 0 {
			m.setStatus("That was the last message")
		} else {
			m.setStatus("That was the first message")
		}
		return m.maybeFetchMoreMessages()
	}
	m.listCursor = next
	m.onListCursorMoved()
	return m.maybeFetchMoreMessages()
}

// readerPageDown is space in R, as in a pager: a page down, and at the end
// of the message the next one.
func (m *Model) readerPageDown() tea.Cmd {
	if !m.contentViewport.AtBottom() {
		m.contentViewport.PageDown()
		return nil
	}
	return m.readerStep(1)
}

// The status the thread toggle (t) leaves.
const (
	statusThreadOn  = "Showing the whole conversation"
	statusThreadOff = "Showing this message"
)

// landReader keeps R on the selection after something took the message away
// or replaced the list under it: an action that advances (a, d, !, z) or a
// reload that comes back empty (a search typed in R with no hits). R marks the message it now shows read (D18),
// and returns to the list once nothing is left to show (spec-rw §1.9).
func (m *Model) landReader() {
	if m.state != stateContent {
		return
	}
	if len(m.messages) == 0 {
		m.leaveReader()
		return
	}
	m.markSelectedMessageRead(context.Background())
}

func (m *Model) markSelectedMessageRead(ctx context.Context) {
	m.markMessageReadAt(ctx, m.listCursor)
}

func (m *Model) markMessageReadAt(ctx context.Context, index int) {
	if m.service == nil || len(m.messages) == 0 || index < 0 || index >= len(m.messages) {
		return
	}
	selected := m.messages[index]
	if selected == nil || selected.IsRead {
		return
	}
	updated, err := m.service.MarkAsRead(ctx, selected.ID)
	if err != nil {
		return
	}
	// The ruler's unread count follows at once; the next store count
	// replaces it with the true total.
	if m.mailboxCounts.valid && m.mailboxCounts.unread > 0 {
		m.mailboxCounts.unread--
	}
	if updated != nil {
		m.messages[index] = updated
		return
	}
	selected.IsRead = true
	m.messages[index] = selected
}

// toggleRead is m: the message under the cursor is marked read, or unread
// again when it was read, to come back to. An unread mark stays until the
// message is opened again (enter, D, or moving onto it in R).
func (m *Model) toggleRead() tea.Cmd {
	selected, ok := m.selectedMessagePtr()
	if !ok {
		return nil
	}
	id := selected.ID
	if !selected.IsRead || selected.IsDraft {
		m.markSelectedMessageRead(context.Background())
		m.setOK("Message marked as read")
	} else {
		if !m.markMessageUnreadAt(m.listCursor) {
			return nil
		}
		m.setOK("Message marked as unread")
	}
	m.prepareFreshMessageFetch()
	return m.fetchMessagesForID(id)
}

// markMessageUnreadAt marks the message at index unread; it reports false
// (with the error on the status line) when the service refused.
func (m *Model) markMessageUnreadAt(index int) bool {
	if m.service == nil || index < 0 || index >= len(m.messages) || m.messages[index] == nil {
		return false
	}
	selected := m.messages[index]
	if !selected.IsRead {
		return true
	}
	updated, err := m.service.MarkAsUnread(context.Background(), selected.ID)
	if err != nil {
		m.setError("Mark unread failed: " + err.Error())
		return false
	}
	if updated == nil {
		updated = selected
		updated.IsRead = false
	}
	m.messages[index] = updated
	if m.mailboxCounts.valid {
		m.mailboxCounts.unread++
	}
	m.keepPreviewGlyph(updated)
	return true
}

// toggleStar is F: the message under the cursor is starred here (a sync keeps
// it until the server's own flag changes), or the star comes off.
func (m *Model) toggleStar() tea.Cmd {
	selected, ok := m.selectedMessagePtr()
	if !ok || m.service == nil {
		return nil
	}
	updated, err := m.service.ToggleStar(context.Background(), selected.ID)
	if err != nil {
		m.setError("Star failed: " + err.Error())
		return nil
	}
	if updated == nil {
		updated = selected
		updated.IsStarred = !updated.IsStarred
	}
	m.messages[m.listCursor] = updated
	m.keepPreviewGlyph(updated)
	if updated.IsStarred {
		m.setOK("Starred")
	} else {
		m.setOK("Star removed")
	}
	m.prepareFreshMessageFetch()
	return m.fetchMessagesForID(selected.ID)
}

// keepPreviewGlyph redraws D's title glyph after m or F changed the message
// D shows; D keeps the glyph a message had when it opened, so the read mark
// D itself sets does not show.
func (m *Model) keepPreviewGlyph(msg *models.Message) {
	if !m.previewOpen || msg == nil || msg.ID != m.previewGlyph.id {
		return
	}
	glyph, color := rowGlyph(*m, msg)
	m.previewGlyph.glyph, m.previewGlyph.color = glyph, color
}

// togglePin pins the message under the cursor to the top of its lists, or
// unpins it. The reload moves it into PINNED or back among the days, and the
// cursor goes with it, so D and R keep showing the same message.
func (m *Model) togglePin() tea.Cmd {
	selected, ok := m.selectedMessagePtr()
	if !ok || m.service == nil {
		return nil
	}
	updated, err := m.service.TogglePin(context.Background(), selected.ID)
	if err != nil {
		m.setError("Pin failed: " + err.Error())
		return nil
	}
	if updated == nil {
		updated = selected
		updated.IsPinned = !updated.IsPinned
	}
	m.messages[m.listCursor] = updated
	if updated.IsPinned {
		m.setOK("Pinned to the top")
	} else {
		m.setOK("Unpinned")
	}
	m.prepareFreshMessageFetch()
	return m.fetchMessagesForID(selected.ID)
}

func trimRecipients(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

// browsingMessages reports whether a message can be selected: the list, the
// reader and compose (which acts on the message it was opened from).
func (m Model) browsingMessages() bool {
	return m.state == stateList || m.state == stateContent || m.state == stateCompose
}

//nolint:nestif // draft persistence has two explicit branches: create and update.
func (m *Model) persistActiveDraft(ctx context.Context) (*models.Message, error) {
	if m.activeDraft == nil {
		return nil, errors.New("active draft is nil")
	}

	accountID := strings.TrimSpace(m.activeDraft.AccountID)
	if accountID == "" {
		accountID = m.defaultAcctID
	}
	from := strings.TrimSpace(m.activeDraft.From)
	if from == "" {
		from = m.senderForAccount(accountID)
	}

	to := trimRecipients(m.activeDraft.To)
	cc := trimRecipients(m.activeDraft.Cc)
	bcc := trimRecipients(m.activeDraft.Bcc)
	subject := strings.TrimSpace(m.activeDraft.Subject)
	body := m.activeDraft.Body

	if strings.TrimSpace(m.activeDraft.ID) == "" {
		created, err := m.service.ComposeMessage(ctx, &models.CreateMessageRequest{
			AccountID:   accountID,
			From:        from,
			To:          to,
			Cc:          cc,
			Bcc:         bcc,
			Subject:     subject,
			Body:        body,
			Labels:      []string{"draft"},
			Attachments: m.activeDraft.Attachments,
			ThreadID:    m.activeDraft.ThreadID,
			Meta:        m.activeDraft.Meta.Clone(),
		})
		if err != nil {
			return nil, err
		}
		if created != nil {
			if created.AccountID == "" {
				created.AccountID = accountID
			}
			if created.From == "" {
				created.From = from
			}
		}
		m.activeDraft = created
		m.composeBaseline = draftBaseline(created)
		m.composeSavedAt = m.clock()
		return created, nil
	}

	request := &models.UpdateMessageRequest{
		AccountID: &accountID,
		From:      &from,
		Subject:   &subject,
		To:        &to,
		Cc:        &cc,
		Bcc:       &bcc,
		Body:      &body,
	}
	if files := m.activeDraft.Attachments; files != nil {
		// Loaded or changed here: they are the draft's files now. Nil (a
		// draft reopened without its data) keeps the stored ones.
		request.Attachments = &files
	}
	updated, err := m.service.UpdateDraft(ctx, m.activeDraft.ID, request)
	if err != nil {
		return nil, err
	}
	if updated != nil {
		if updated.AccountID == "" {
			updated.AccountID = accountID
		}
		if updated.From == "" {
			updated.From = from
		}
		if updated.Subject == "" {
			updated.Subject = subject
		}
		if len(updated.To) == 0 {
			updated.To = to
		}
		if len(updated.Cc) == 0 {
			updated.Cc = cc
		}
		if len(updated.Bcc) == 0 {
			updated.Bcc = bcc
		}
		if updated.Body == "" {
			updated.Body = body
		}
	}
	m.activeDraft = updated
	m.composeBaseline = draftBaseline(updated)
	m.composeSavedAt = m.clock()
	return updated, nil
}

func (m *Model) removeMessageAtCursor() {
	if m.listCursor < 0 || m.listCursor >= len(m.messages) {
		m.listCursor = 0
		return
	}

	m.messages = append(m.messages[:m.listCursor], m.messages[m.listCursor+1:]...)
	if len(m.messages) == 0 {
		m.listCursor = 0
		return
	}
	if m.listCursor >= len(m.messages) {
		m.listCursor = len(m.messages) - 1
	}
}

func (m *Model) syncContentViewport(reset bool) {
	// A decrypted message or attachment preview belongs to the message it was
	// opened on; leaving that message drops it from memory.
	if m.preview != nil && m.preview.messageID != m.currentMessageID() {
		m.preview = nil
	}
	// D follows the selection: it closes with an empty list and marks a
	// message it shows for the first time read.
	m.landPreview()
	// R draws the thread and the files of its message: load them once per
	// message (and again when R opens or re-lays out, so they are fresh).
	if msg, ok := m.selectedMessagePtr(); ok && m.state == stateContent {
		if reset {
			m.extrasFor = ""
		}
		m.loadMessageExtras(msg)
	}
	// Parse the body once here, on the selection/content change, and cache it.
	// View() runs on every keystroke and spinner tick, so it must never re-parse
	// the message body itself.
	var body *maildoc.Document
	m.renderedDoc, body = m.computeMessageDocuments()
	m.renderedBodyID = m.currentMessageID()
	// B's focus box and list window follow the same selection and size.
	m.syncFocusBox(body, reset)
	m.syncListWindow()
	m.syncPreview(body, reset)
	if m.renderedDoc == nil || (m.state == stateList && !m.previewOpen) {
		// B on its own shows the excerpt only: laying the whole message out
		// waits until R or D (whose link panel needs it) opens.
		m.contentMessageID = ""
		m.wrappedBody = ""
		m.wrappedBodyWidth = 0
		m.wrappedBodyExpand = m.expandURLs
		m.readerLinks = nil
		m.readerNotes, m.readerNotesID = nil, ""
		m.contentViewport.SetContent("")
		m.contentViewport.YOffset = 0
		return
	}

	// Lay the body out once here, then cache it, so the reader never runs a line
	// off-screen, wrapped links still open in full, and View() never re-renders
	// a large body per frame.
	bodyWidth, bodyHeight := m.layOutReaderBody()

	m.contentViewport.Width = bodyWidth
	m.contentViewport.Height = bodyHeight
	currentID := m.currentMessageID()
	messageChanged := currentID != m.contentMessageID
	m.contentViewport.SetContent(m.wrappedBody)
	if reset || messageChanged {
		m.contentViewport.GotoTop()
	}
	m.contentMessageID = currentID
}

// layOutReaderBody lays renderedDoc out into wrappedBody and readerLinks and
// returns the size it was laid out for. In R the text is laid out first at
// the full column, which says whether there are numbered links; when they
// (or files) bring the side column, it is laid out again at the narrower
// wrap width readerBodyWidth gives. Without the side column LINKS and FILES
// follow the text.
func (m *Model) layOutReaderBody() (int, int) {
	id := m.currentMessageID()
	if m.state != stateContent {
		m.readerNotes, m.readerNotesID = nil, ""
		m.readerQuoteLines = 0
		width, height := readerBodyWidth(*m)
		view := renderReaderDocument(m.renderedDoc, width, m.expandURLs, readerOpts{})
		m.wrappedBody, m.readerLinks = view.text, view.links
		m.wrappedBodyWidth, m.wrappedBodyExpand = width, m.expandURLs
		return width, height
	}
	opts := m.readerRenderOpts()
	full := max(min(readerTextMax, m.width-4), 1)
	doc := m.renderedDoc
	folded, quoteLines := m.quotedTail(doc, full)
	if quoteLines > 0 && m.quoteShownFor != id {
		doc, opts.foldedQuote = folded, quoteLines
	}
	view := renderReaderDocument(doc, full, m.expandURLs, opts)
	m.readerNotes, m.readerNotesID = view.notes, id
	g := readerGeom(*m)
	width, height := readerBodyWidth(*m)
	if width != full {
		_, quoteLines = m.quotedTail(m.renderedDoc, width)
		if opts.foldedQuote > 0 {
			opts.foldedQuote = quoteLines
		}
		view = renderReaderDocument(doc, width, m.expandURLs, opts)
		m.readerNotes = view.notes
	}
	m.readerQuoteLines = quoteLines
	content := view.body
	if msg, ok := m.selectedMessagePtr(); ok && !g.sideShown {
		if under := readerSectionsUnder(*m, msg, g.textW); len(under) > 0 {
			content += "\n" + strings.Join(under, "\n")
		}
	}
	m.wrappedBody, m.readerLinks = content, view.links
	m.wrappedBodyWidth, m.wrappedBodyExpand = width, m.expandURLs
	return width, height
}

// currentMessageDocument returns the parsed body of the selected message. It
// serves the cached result populated by syncContentViewport whenever that cache
// still belongs to the current message, so View() (called on every keystroke and
// spinner tick) never re-parses HTML or shells out to an external filter.
func (m Model) currentMessageDocument() *maildoc.Document {
	id := m.currentMessageID()
	if id != "" && id == m.renderedBodyID && m.renderedDoc != nil {
		return m.renderedDoc
	}
	if doc := m.computeMessageDocument(); doc != nil {
		return doc
	}
	return &maildoc.Document{}
}

// computeMessageDocument parses the selected message's body (the whole
// conversation while t is on); it returns nil when nothing is selected.
func (m Model) computeMessageDocument() *maildoc.Document {
	doc, _ := m.computeMessageDocuments()
	return doc
}

// computeMessageDocuments is the reader's document for the selected message
// (the conversation with t on, a decrypted body or an open text attachment)
// and the message's own text, which the focus box excerpts. Both are nil when
// nothing is selected.
func (m Model) computeMessageDocuments() (*maildoc.Document, *maildoc.Document) {
	if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return nil, nil
	}
	msg := m.messages[m.listCursor]
	if msg == nil {
		return nil, nil
	}

	if m.preview != nil && m.preview.messageID == msg.ID {
		// The focus box shows the message's own text: the decrypted body
		// without its notice, and never an attachment the reader has open.
		if m.preview.body != nil {
			return m.preview.doc, m.preview.body
		}
		return m.preview.doc, m.getFilteredDocument(msg)
	}
	if m.threadView {
		thread := m.extrasThread
		if msg.ID != m.extrasFor {
			thread = m.threadMessages(msg)
		}
		if len(thread) > 1 {
			return m.threadDocument(thread, msg.ID), m.getFilteredDocument(msg)
		}
	}
	// R shows the thread (THREAD) and the files (FILES) apart from the text,
	// so the document is the message's own text.
	body := m.getFilteredDocument(msg)
	return body, body
}

func (m Model) currentMessageID() string {
	if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return ""
	}
	msg := m.messages[m.listCursor]
	if msg == nil {
		return ""
	}
	return msg.ID
}

func (m Model) senderForAccount(accountID string) string {
	accountID = strings.TrimSpace(accountID)
	if accountID != "" {
		if email := strings.TrimSpace(m.accountEmails[accountID]); email != "" {
			return email
		}
	}
	return m.defaultFrom
}

func (m *Model) cycleComposeAccount(step int) {
	if m.activeDraft == nil || len(m.accountNames) == 0 || step == 0 {
		return
	}

	current := strings.TrimSpace(m.activeDraft.AccountID)
	index := 0
	for i, accountName := range m.accountNames {
		if strings.EqualFold(accountName, current) {
			index = i
			break
		}
	}

	index = (index + step) % len(m.accountNames)
	if index < 0 {
		index += len(m.accountNames)
	}

	previous := m.signatureFor(m.activeDraft.AccountID)
	m.activeDraft.AccountID = m.accountNames[index]
	m.activeDraft.From = m.senderForAccount(m.activeDraft.AccountID)
	body := compose.ReplaceSignature(m.bodyInput.Value(), previous, m.signatureFor(m.activeDraft.AccountID))
	m.activeDraft.Body = body
	m.bodyInput.SetValue(body)
	m.clearStatus()
}

// signatureFor is the configured signature of an account.
func (m Model) signatureFor(accountID string) string {
	if m.config == nil {
		return ""
	}
	for _, account := range m.config.Accounts {
		if strings.EqualFold(account.Name, accountID) {
			return account.Signature
		}
	}
	return ""
}

func (m *Model) applySearchFilter() {
	selectedID := m.currentMessageID()
	query := strings.ToLower(strings.TrimSpace(m.searchQuery))
	if query == "" {
		m.messages = append([]*models.Message{}, m.allMessages...)
		m.restoreListCursor(selectedID)
		m.syncContentViewport(true)
		return
	}

	filtered := make([]*models.Message, 0, len(m.allMessages))
	for _, msg := range m.allMessages {
		if msg == nil {
			continue
		}
		if messageMatchesSearch(msg, query) {
			filtered = append(filtered, msg)
		}
	}
	m.messages = filtered
	m.restoreListCursor(selectedID)
	m.syncContentViewport(true)
}

func (m *Model) openSearchPrompt() {
	m.commandActive = false
	m.searchActive = true
	m.searchDebouncing = false
	m.pendingMotion = ""
	m.pendingCount = ""
	m.searchInput.Prompt = "/ "
	m.searchInput.Placeholder = "subject, sender, body"
	m.applySearchInputStyles()
	m.searchInput.SetValue(m.searchQuery)
	m.searchInput.CursorEnd()
	m.searchInput.Focus()
}

func (m *Model) openCommandPrompt() {
	m.searchActive = false
	m.commandActive = true
	m.pendingMotion = ""
	m.pendingCount = ""
	m.searchInput.Prompt = ": "
	m.searchInput.Placeholder = m.commandPromptPlaceholder()
	m.applySearchInputStyles()
	m.commandDraft = ""
	m.commandHistoryIx = -1
	m.searchInput.SetValue("")
	m.searchInput.CursorEnd()
	m.searchInput.Focus()
}

func (m *Model) closeCommandPrompt() {
	m.commandActive = false
	m.commandDraft = ""
	m.commandHistoryIx = -1
	m.searchInput.Blur()
	m.searchInput.Prompt = "/ "
	m.searchInput.Placeholder = "subject, sender, body"
	m.applySearchInputStyles()
	m.searchInput.SetValue("")
}

func (m *Model) restoreListCursor(selectedID string) {
	if len(m.messages) == 0 {
		m.listCursor = 0
		return
	}
	if selectedID != "" {
		for index, msg := range m.messages {
			if msg != nil && msg.ID == selectedID {
				m.listCursor = index
				return
			}
		}
	}
	if m.listCursor >= len(m.messages) {
		m.listCursor = len(m.messages) - 1
	}
	if m.listCursor < 0 {
		m.listCursor = 0
	}
}

func (m *Model) clearSearch() tea.Cmd {
	m.searchActive = false
	m.commandActive = false
	m.searchQuery = ""
	m.searchDebouncing = false
	m.searchToken++
	m.announceSearchKind = searchByNone
	m.announceSearchTerm = ""
	m.exitVisualMode()
	m.closePreview()
	m.searchInput.Prompt = "/ "
	m.searchInput.Placeholder = "subject, sender, body"
	m.applySearchInputStyles()
	m.searchInput.SetValue("")
	m.searchInput.Blur()
	m.beginNewView()
	m.messages = nil
	m.allMessages = nil
	m.listCursor = 0
	m.syncContentViewport(true)
	return m.fetchMessages()
}

func (m Model) executeCommandPrompt() (tea.Model, tea.Cmd) {
	rawCommand := strings.TrimSpace(m.searchInput.Value())
	command, argument := parseCommandPrompt(rawCommand)
	m.recordCommandHistory(rawCommand)
	m.closeCommandPrompt()
	if m.state == stateCompose && m.hasUnsavedComposeChanges() && commandLeavesCompose(command) {
		m.setError("Unsaved draft. Save, send, or cancel before leaving compose")
		return m, nil
	}

	switch command {
	case "", "cancel":
		m.setStatus("Command cancelled")
		return m, nil
	case "q", "quit":
		if m.state == stateCompose {
			// Unsaved changes are already rejected by the guard above.
			return m, m.closeComposeToOrigin(statusKindInfo, "Compose cancelled")
		}
		return m, m.quitCmd()
	case "q!":
		if m.state == stateCompose {
			return m, m.closeComposeToOrigin(statusKindInfo, "Draft discarded")
		}
		return m, m.quitCmd()
	case "w":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to save")
			return m, nil
		}
		if m.saveActiveDraftNow() {
			m.setOK("Draft saved")
		}
		return m, nil
	case "wq", "x":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("Unknown command: " + command)
			return m, nil
		}
		if m.saveActiveDraftNow() {
			return m, m.closeComposeToOrigin(statusKindOK, "Draft saved")
		}
		return m, nil
	case "send":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to send")
			return m, nil
		}
		return m.sendWhenReady(sendActiveDraftCmd)
	case "edit", "e":
		return m, m.editBodyInEditor()
	case "attach", "detach":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("Files are attached in compose")
			return m, nil
		}
		if command == "attach" {
			m.attachFile(argument)
		} else {
			m.detachFile(argument)
		}
		return m, nil
	case "send-at", "send-later":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to schedule")
			return m, nil
		}
		return m.sendWhenReady(func(m *Model) tea.Cmd { return m.scheduleActiveDraft(argument) })
	case "unsend":
		return m.unsendSelected()
	case "snooze":
		if strings.TrimSpace(argument) == "" {
			m.openSnoozePrompt()
			return m, nil
		}
		return m.snoozeCommand(argument)
	case "unsubscribe":
		m.openUnsubscribePrompt()
		return m, nil
	case "accept", "decline", "tentative":
		return m.answerInvitationCommand(command), nil
	case "c", "compose":
		m.resetComposeState()
		m.enterComposeState(&models.Message{AccountID: m.defaultAcctID, From: m.defaultFrom, Subject: "", To: []string{}, Body: ""}, focusAccount)
		m.setComposeTitle("Composer")
		m.composeEditing = false
		m.clearStatus()
		return m, nil
	case "compose-ai":
		options, err := parseAICommandOptions(argument)
		if err != nil {
			m.setError(err.Error())
			return m, nil
		}
		m.prepareAIGeneration("AI draft")
		m.setStatus("Generating AI draft…")
		return m, m.withAILoadingIndicator(m.generateComposeAIDraft(options))
	case "reply-ai":
		options, err := parseAICommandOptions(argument)
		if err != nil {
			m.setError(err.Error())
			return m, nil
		}
		return m.replyAICommand(options, false)
	case "reply-all-ai":
		options, err := parseAICommandOptions(argument)
		if err != nil {
			m.setError(err.Error())
			return m, nil
		}
		return m.replyAICommand(options, true)
	case "sync", "refresh":
		return m, m.refreshMailboxCmd()
	case "setup", "add-account":
		m.enterSetupState()
		return m, nil
	case "demo":
		return m.enterDemoMode()
	case "inbox", "sent", "drafts", "archive", "trash", "spam", "outbox", "snoozed":
		if handled, cmd := m.switchMailbox(command); handled {
			return m, cmd
		}
	case "help":
		m.setStatus("Commands: " + strings.Join(m.commandPromptCandidates(), " "))
		return m, nil
	}

	m.setError("Unknown command: " + command)
	return m, nil
}

func (m *Model) recordCommandHistory(command string) {
	if command == "" {
		return
	}
	if len(m.commandHistory) > 0 && m.commandHistory[len(m.commandHistory)-1] == command {
		return
	}
	m.commandHistory = append(m.commandHistory, command)
}

func (m *Model) commandHistoryPrev() {
	if len(m.commandHistory) == 0 {
		return
	}
	if m.commandHistoryIx == -1 {
		m.commandDraft = m.searchInput.Value()
		m.commandHistoryIx = len(m.commandHistory) - 1
	} else if m.commandHistoryIx > 0 {
		m.commandHistoryIx--
	}
	m.searchInput.SetValue(m.commandHistory[m.commandHistoryIx])
	m.searchInput.CursorEnd()
}

func (m *Model) commandHistoryNext() {
	if len(m.commandHistory) == 0 || m.commandHistoryIx == -1 {
		return
	}
	if m.commandHistoryIx < len(m.commandHistory)-1 {
		m.commandHistoryIx++
		m.searchInput.SetValue(m.commandHistory[m.commandHistoryIx])
		m.searchInput.CursorEnd()
		return
	}
	m.commandHistoryIx = -1
	m.searchInput.SetValue(m.commandDraft)
	m.searchInput.CursorEnd()
}

func (m *Model) completeCommandPrompt() {
	if path, ok := strings.CutPrefix(strings.TrimLeft(m.searchInput.Value(), " "), "attach "); ok && m.state == stateCompose {
		m.completeAttachArgument(strings.TrimLeft(path, " "))
		return
	}
	current := strings.ToLower(strings.TrimSpace(m.searchInput.Value()))
	candidates := m.commandPromptCandidates()
	if current == "" {
		m.searchInput.SetValue(candidates[0])
		m.commandDraft = m.searchInput.Value()
		m.searchInput.CursorEnd()
		return
	}
	matches := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if strings.HasPrefix(candidate, current) {
			matches = append(matches, candidate)
		}
	}
	if len(matches) == 0 {
		return
	}
	completion := matches[0]
	for index, match := range matches {
		if match == current {
			completion = matches[(index+1)%len(matches)]
			break
		}
	}
	m.searchInput.SetValue(completion)
	m.commandDraft = completion
	m.commandHistoryIx = -1
	m.searchInput.CursorEnd()
}

func (m *Model) selectMailboxCommand(command string) bool {
	for index, item := range m.sidebarItems {
		if strings.EqualFold(strings.TrimSpace(item), command) {
			m.sidebarCursor = index
			return true
		}
	}
	return false
}

func titleCaseASCII(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToUpper(value[:1]) + value[1:]
}

func commandLeavesCompose(command string) bool {
	switch command {
	case "q",
		"quit",
		"c",
		"compose",
		"reply-ai",
		"reply-all-ai",
		"inbox",
		"sent",
		"drafts",
		"archive",
		"trash",
		"spam",
		"setup",
		"add-account",
		"demo":
		return true
	default:
		return false
	}
}

func (m Model) currentMailboxAllowsMessage(msg *models.Message) bool {
	if msg == nil {
		return false
	}
	if accountID := strings.TrimSpace(m.activeAccountID); accountID != "" && !strings.EqualFold(accountID, msg.AccountID) {
		return false
	}
	if tagID := strings.TrimSpace(m.activeTagID); tagID != "" && !messageHasLabel(msg, tagID) {
		return false
	}
	if query := strings.TrimSpace(m.searchQuery); query != "" && !messageMatchesSearch(msg, strings.ToLower(query)) {
		return false
	}

	// Mailbox membership comes from the domain, so a message the list drops
	// after an action is exactly the one the mailbox query would not return.
	// A tag scope spans every folder, so it keeps every message it was given.
	if strings.TrimSpace(m.activeTagID) != "" {
		return true
	}
	box, ok := models.ParseMailbox(m.currentFolder())
	if !ok {
		return true
	}
	return box.Contains(msg)
}

func messageHasLabel(msg *models.Message, label string) bool {
	if msg == nil {
		return false
	}
	for _, candidate := range msg.Labels {
		if strings.EqualFold(strings.TrimSpace(candidate), strings.TrimSpace(label)) {
			return true
		}
	}
	return false
}

func (m *Model) applyRepeatableAction(action repeatableAction, count int) tea.Cmd {
	if count < 1 {
		count = 1
	}
	snapshots := make([]*models.Message, 0, count)
	for range count {
		snapshot, applied, removed, failure := m.applyRepeatableActionOnce(action)
		if failure != "" {
			if len(snapshots) == 0 {
				m.setError(failure)
			}
			break
		}
		if !applied {
			break
		}
		snapshots = append(snapshots, snapshot)
		// When the message stays visible (in-place update), advance so the
		// next iteration acts on the next row instead of the same one.
		if !removed {
			if m.listCursor >= len(m.messages)-1 {
				break
			}
			m.listCursor++
		}
	}
	if len(snapshots) == 0 {
		return nil
	}

	// R shows the next message (read, D18), or returns to the list when the
	// list is now empty (spec-rw §1.9).
	m.landReader()
	// The cursor now sits on another message: B's focus box and the list
	// window follow it at once, not only when the reload lands.
	m.syncContentViewport(true)
	m.lastAction = action
	m.setOK(repeatableActionStatus(action, len(snapshots)))
	m.armUndoBatch(snapshots, string(action))
	m.prepareFreshMessageFetch()
	var fetch tea.Cmd
	if selectedID := m.currentMessageID(); selectedID != "" {
		fetch = m.fetchMessagesForID(selectedID)
	} else {
		fetch = m.fetchMessagesAtCursor(m.listCursor)
	}
	if action != repeatableActionTrash {
		return fetch
	}
	// Trash moves also happen on the IMAP server, but that round-trip runs in
	// the background so the key press stays instant.
	cmds := make([]tea.Cmd, 0, len(snapshots)+1)
	for _, snapshot := range snapshots {
		if cmd := m.pushTrashMoveCmd(snapshot.ID); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(append(cmds, fetch)...)
}

func (m *Model) applyRepeatableActionOnce(action repeatableAction) (*models.Message, bool, bool, string) {
	selected, ok := m.selectedMessage()
	if !ok {
		return nil, false, false, ""
	}
	snapshot := cloneMessage(m.messages[m.listCursor])
	var (
		updated *models.Message
		err     error
	)

	switch action {
	case repeatableActionNone:
		return nil, false, false, ""
	case repeatableActionTrash:
		if m.isTrashSelection() {
			return nil, false, false, "Trash action is unavailable in Trash"
		}
		updated, err = m.service.ToggleDelete(context.Background(), selected.ID)
		if err != nil {
			return nil, false, false, "Delete failed"
		}
	case repeatableActionDelete:
		if err = m.service.DeleteMessage(context.Background(), selected.ID); err != nil {
			return nil, false, false, "Permanent delete failed"
		}
	case repeatableActionArchive:
		updated, err = m.service.ArchiveMessage(context.Background(), selected.ID)
		if err != nil {
			return nil, false, false, "Archive failed"
		}
	case repeatableActionSpam:
		updated, err = m.service.MarkAsSpam(context.Background(), selected.ID)
		if err != nil {
			return nil, false, false, "Spam update failed"
		}
	default:
		return nil, false, false, ""
	}

	removed := false
	if action == repeatableActionDelete || !m.currentMailboxAllowsMessage(updated) {
		m.removeMessageAtCursor()
		removed = true
	} else if updated != nil {
		m.messages[m.listCursor] = updated
		m.syncContentViewport(true)
	}

	return snapshot, true, removed, ""
}

func repeatableActionStatus(action repeatableAction, count int) string {
	if count <= 1 {
		switch action {
		case repeatableActionNone:
			return ""
		case repeatableActionTrash:
			return "Message moved to trash. Press u to undo"
		case repeatableActionDelete:
			return "Message permanently deleted. Press u to undo"
		case repeatableActionArchive:
			return "Message archived. Press u to undo"
		case repeatableActionSpam:
			return "Message marked as spam. Press u to undo"
		}
	}
	switch action {
	case repeatableActionNone:
		return ""
	case repeatableActionTrash:
		return fmt.Sprintf("%d messages moved to trash. Press u to undo", count)
	case repeatableActionDelete:
		return fmt.Sprintf("%d messages permanently deleted. Press u to undo", count)
	case repeatableActionArchive:
		return fmt.Sprintf("%d messages archived. Press u to undo", count)
	case repeatableActionSpam:
		return fmt.Sprintf("%d messages marked as spam. Press u to undo", count)
	default:
		return ""
	}
}

func (m *Model) armUndoBatch(snapshots []*models.Message, action string) {
	if len(snapshots) == 0 {
		return
	}
	clones := make([]*models.Message, 0, len(snapshots))
	for _, snapshot := range snapshots {
		if snapshot != nil {
			clones = append(clones, cloneMessage(snapshot))
		}
	}
	if len(clones) == 0 {
		return
	}
	m.undoToken++
	token := m.undoToken
	// The status set just before arming is the one this window may clear
	// when it expires.
	m.statusUndoToken = token
	m.pendingUndo = &undoState{
		message:   clones[0],
		messages:  clones,
		action:    action,
		token:     token,
		expiresAt: time.Now().Add(8 * time.Second),
	}
}

func (m Model) undoCountdownCmd() tea.Cmd {
	if m.pendingUndo == nil {
		return nil
	}
	remaining := time.Until(m.pendingUndo.expiresAt)
	if remaining <= 0 {
		return nil
	}
	token := m.pendingUndo.token
	return tea.Tick(remaining, func(time.Time) tea.Msg {
		return undoExpiredMsg{token: token}
	})
}

// applyFreshPage shows a first page that replaces the list. A reload that
// names no target (a background refresh, the outbox flushing, a snooze
// waking), or names the message D shows (a sync or an approved agent action
// reloading around it), keeps D on that message, and D closes when that
// message is gone: D never lands on another message, or marks it read, on
// its own (D18).
func (m *Model) applyFreshPage(msg messagesLoadedMsg) {
	shownID := m.currentMessageID()
	untargeted := msg.targetID == "" && msg.targetCursor < 0
	keepShown := m.previewOpen && shownID != "" && (untargeted || msg.targetID == shownID)
	m.messages = append([]*models.Message{}, m.allMessages...)
	if m.state == stateContent && len(m.messages) == 0 {
		// Nothing left for R to show: B's empty state says why (spec-rw §1.9).
		m.leaveReader()
	}
	if !keepShown {
		m.applyLoadedCursor(msg.targetCursor, msg.targetID)
		return
	}
	m.applyLoadedCursor(-1, shownID)
	if m.currentMessageID() != shownID {
		m.closePreview()
	}
}

func (m *Model) applyLoadedCursor(targetCursor int, targetID string) {
	if len(m.messages) == 0 {
		m.listCursor = 0
		return
	}
	if targetID != "" {
		for index, candidate := range m.messages {
			if candidate != nil && candidate.ID == targetID {
				m.listCursor = index
				return
			}
		}
	}
	if targetCursor >= 0 {
		if targetCursor >= len(m.messages) {
			m.listCursor = len(m.messages) - 1
			return
		}
		m.listCursor = targetCursor
		return
	}
	m.listCursor = 0
}

func cloneMessage(message *models.Message) *models.Message {
	if message == nil {
		return nil
	}
	return &models.Message{
		ID:        message.ID,
		AccountID: message.AccountID,
		Subject:   message.Subject,
		From:      message.From,
		To:        append([]string{}, message.To...),
		Cc:        append([]string{}, message.Cc...),
		Bcc:       append([]string{}, message.Bcc...),
		Body:      message.Body,
		HTML:      message.HTML,
		Date:      message.Date,
		IsRead:    message.IsRead,
		IsSpam:    message.IsSpam,
		IsDraft:   message.IsDraft,
		IsStarred: message.IsStarred,
		IsPinned:  message.IsPinned,
		IsDeleted: message.IsDeleted,
		Labels:    append([]string{}, message.Labels...),
		ThreadID:  message.ThreadID,
		Size:      message.Size,
		Meta:      message.Meta.Clone(),
		// Read-only metadata for the row; it never goes into Attachments
		// (D6). Attachments stays nil, which the sqlite Save reads as "keep
		// the stored blobs"; the file backend's Save writes the message as
		// given, so saving a clone there drops them (a known gap, older than
		// this field).
		AttachmentSummary: slices.Clone(message.AttachmentSummary),
	}
}

// searchStatusMessage is the status after a search is applied. The ruler
// already says `N of M messages`, so the status counts the matches only.
func (m Model) searchStatusMessage() string {
	noun := "matches"
	if len(m.messages) == 1 {
		noun = "match"
	}
	return fmt.Sprintf("%d %s %s n/N next/prev", len(m.messages), noun, glyphDot)
}

func messageMatchesSearch(msg *models.Message, query string) bool {
	fields := []string{
		msg.Subject,
		msg.From,
		msg.Body,
		strings.Join(msg.To, " "),
		strings.Join(msg.Cc, " "),
		strings.Join(msg.Labels, " "),
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

// attachmentsSavedMsg reports the result of writing a message's attachments.
type attachmentsSavedMsg struct {
	count int
	dir   string
	err   error
}

// saveAttachmentsCmd writes every attachment blob to ~/Downloads with owner-only
// (0600) permissions, never overwriting an existing file, and reports the real
// number written.
// downloadsDir resolves the attachment download directory. It is a package var
// so tests can redirect writes away from the real ~/Downloads.
var downloadsDir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Downloads"), nil
}

func saveAttachmentsCmd(message models.Message) tea.Cmd {
	attachments := make([]*models.Attachment, len(message.Attachments))
	copy(attachments, message.Attachments)
	return func() tea.Msg {
		dir, err := downloadsDir()
		if err != nil {
			return attachmentsSavedMsg{err: err}
		}
		saved := 0
		for _, att := range attachments {
			if att == nil || att.Inline || len(att.Data) == 0 {
				continue // body images are part of the text, not files to save
			}
			if err := writeAttachmentNoClobber(dir, sanitizeAttachmentName(att.Filename), att.Data); err != nil {
				return attachmentsSavedMsg{count: saved, dir: dir, err: err}
			}
			saved++
		}
		return attachmentsSavedMsg{count: saved, dir: dir}
	}
}

// sanitizeAttachmentName strips any directory components from a sender-controlled
// filename so a malicious attachment cannot escape the download directory.
func sanitizeAttachmentName(raw string) string {
	name := filepath.Base(strings.TrimSpace(raw))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return "unnamed_attachment"
	}
	return name
}

// writeAttachmentNoClobber writes data to dir/name, adding a " (n)" suffix on
// collision, using O_EXCL so an existing file is never overwritten.
func writeAttachmentNoClobber(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for index := range 1000 {
		candidate := name
		if index > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", base, index, ext)
		}
		file, err := os.OpenFile(filepath.Join(dir, candidate), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return err
		}
		_, writeErr := file.Write(data)
		closeErr := file.Close()
		if writeErr != nil {
			return writeErr
		}
		return closeErr
	}
	return fmt.Errorf("too many filename collisions for attachment %q", name)
}

// composeKey handles a key in W (spec-rw §3, the table in plan §6.2).
// handled is false for a key that goes on to the focused field; the model
// is returned either way, so state it reset is kept.
func (m Model) composeKey(msg tea.KeyMsg) (Model, tea.Cmd, bool) {
	if !key.Matches(msg, m.keys.Esc) {
		m.composeDiscardArmed = false
	}
	switch {
	case !m.composeEditing && isSingleRune(msg, ':'):
		m.openCommandPrompt()
		return m, nil, true
	case m.composeEditing && (m.focusIndex == focusTo || m.focusIndex == focusCc) && msg.Type == tea.KeyTab && m.completeRecipient():
		return m, nil, true
	case key.Matches(msg, m.keys.Esc) && m.composeEditing:
		// D41: leave writing mode first.
		m.clearPendingCount()
		m.composeEditing = false
		m.applyComposeFocus()
		m.setStatus("Exited writing mode")
		return m, nil, true
	case key.Matches(msg, m.keys.Esc) && m.aiBlock == aiGenerating:
		// D41: then cancel the AI request ...
		m.clearPendingCount()
		m.cancelAIRequest()
		return m, nil, true
	case key.Matches(msg, m.keys.Esc) && (m.aiBlock == aiDone || m.aiBlock == aiFailed):
		// ... then hide the AI block ...
		m.clearPendingCount()
		m.hideAIBlock()
		m.clearStatus()
		return m, nil, true
	case key.Matches(msg, m.keys.Esc):
		// ... and only then close, arming the discard first.
		if m.hasUnsavedComposeChanges() && !m.composeDiscardArmed {
			m.composeDiscardArmed = true
			m.setStatus("Unsaved draft: ctrl+o save, ctrl+x send, esc discard")
			return m, nil, true
		}
		return m, m.closeComposeToOrigin(statusKindInfo, "Compose cancelled"), true
	case !m.composeEditing && keyMatches(msg, m.keys.ReplyAI):
		// A: the AI block for a reply (D43); a new message or a forward
		// ignores it, as does a request still running.
		m.clearPendingCount()
		m.openAIBlock(false)
		return m, nil, true
	case !m.composeEditing && m.captureCountPrefix(msg):
		return m, nil, true
	case !m.composeEditing && m.handleComposeMotion(msg):
		return m, nil, true
	case !m.composeEditing && isSingleRune(msg, 'o'):
		m.clearPendingCount()
		m.openComposeBody(false)
		return m, nil, true
	case !m.composeEditing && isSingleRune(msg, 'O'):
		m.clearPendingCount()
		m.openComposeBody(true)
		return m, nil, true
	case !m.composeEditing && isSingleRune(msg, 'E'):
		m.clearPendingCount()
		return m, m.editBodyInEditor(), true
	case matchesUp(msg, m.keys.Up) && !m.composeEditing:
		count := m.consumeCount()
		if m.focusIndex == focusAccount && msg.Type == tea.KeyUp {
			m.cycleComposeAccount(-count)
			return m, nil, true
		}
		m.moveComposeFocus(-count)
		return m, nil, true
	case matchesDown(msg, m.keys.Down) && !m.composeEditing:
		count := m.consumeCount()
		if m.focusIndex == focusAccount && msg.Type == tea.KeyDown {
			m.cycleComposeAccount(count)
			return m, nil, true
		}
		m.moveComposeFocus(count)
		return m, nil, true
	case matchesLeft(msg, m.keys.Left) && !m.composeEditing && m.focusIndex == focusAccount:
		m.cycleComposeAccount(-m.consumeCount())
		return m, nil, true
	case matchesRight(msg, m.keys.Right) && !m.composeEditing && m.focusIndex == focusAccount:
		m.cycleComposeAccount(m.consumeCount())
		return m, nil, true
	case key.Matches(msg, m.keys.Enter) && !m.composeEditing && m.focusIndex == focusAccount:
		m.clearPendingCount()
		m.moveComposeFocus(1)
		m.composeEditing = true
		m.applyComposeFocus()
		return m, nil, true
	case (key.Matches(msg, m.keys.Edit) || key.Matches(msg, m.keys.Enter)) && !m.composeEditing && m.focusIndex != focusAccount:
		m.clearPendingCount()
		m.composeEditing = true
		m.applyComposeFocus()
		m.clearStatus()
		return m, nil, true
	case key.Matches(msg, m.keys.Enter) && m.composeEditing && m.focusIndex != focusBody:
		// Stay in writing mode so the user keeps typing into the next field.
		m.moveComposeFocus(1)
		return m, nil, true
	case key.Matches(msg, m.keys.SaveDraft) && m.activeDraft != nil:
		m.clearPendingCount()
		if m.saveActiveDraftNow() {
			return m, m.closeComposeToOrigin(statusKindOK, "Draft saved"), true
		}
		return m, nil, true
	case key.Matches(msg, m.keys.Send) && m.activeDraft != nil:
		m.clearPendingCount()
		next, sendCmd := m.sendWhenReady(sendActiveDraftCmd)
		return next, sendCmd, true
	case msg.String() == "tab" && !m.composeEditing:
		m.clearPendingCount()
		m.cycleComposeFocus(1)
		return m, nil, true
	case msg.String() == "shift+tab" && !m.composeEditing:
		m.clearPendingCount()
		m.cycleComposeFocus(-1)
		return m, nil, true
	}
	return m, nil, false
}

// feedComposeField hands msg to the field being written in and copies the
// field into the active draft.
func (m *Model) feedComposeField(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.focusIndex {
	case focusTo:
		m.toInput, cmd = m.toInput.Update(msg)
		m.syncRecipientFields()
	case focusCc:
		m.ccInput, cmd = m.ccInput.Update(msg)
		m.syncRecipientFields()
	case focusSubject:
		m.subjectInput, cmd = m.subjectInput.Update(msg)
		if m.activeDraft != nil {
			m.activeDraft.Subject = m.subjectInput.Value()
		}
	case focusBody:
		m.bodyInput, cmd = m.bodyInput.Update(msg)
		if m.activeDraft != nil {
			m.activeDraft.Body = m.bodyInput.Value()
		}
	}
	return cmd
}

// replyAICommand is :reply-ai and :reply-all-ai: the reply opens as A opens
// it, and the request is sent straight away with the command's instruction.
func (m Model) replyAICommand(options aiCommandOptions, replyAll bool) (tea.Model, tea.Cmd) {
	label, status, title := "AI reply", "Generating AI reply…", "AI Reply"
	if replyAll {
		label, status, title = "AI reply-all", "Generating AI reply-all…", "AI Reply all"
	}
	selected, ok := m.selectedMessage()
	if !ok || m.assistant == nil {
		// Report the failure the way a failed request does, without asking
		// the assistant: inside a reply, generateReplyAIText would send a
		// real request for the open reply, whose answer the hidden block
		// then drops.
		reason := "Select a message before generating an AI reply"
		if m.assistant == nil {
			reason = "AI drafting is not configured"
		}
		m.prepareAIGeneration(label)
		m.setStatus(status)
		token := m.aiRequestToken
		return m, m.withAILoadingIndicator(func() tea.Msg {
			return aiDraftFailedMsg{token: token, err: errors.New(reason)}
		})
	}
	m.openReply(selected, replyAll, title)
	m.composeEditing = false
	m.applyComposeFocus()
	m.aiTemplate = strings.TrimSpace(options.template)
	return m, m.startAIBlockGeneration(options.instruction, label, status)
}
