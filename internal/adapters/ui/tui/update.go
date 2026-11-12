package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"os"
	"path/filepath"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/compose"
	"github.com/kriuchkov/postero/pkg/format"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

//nolint:nestif // central TUI state machine is intentionally structured as a single dispatcher.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	if next, agentCmd, handled := m.updateAgent(msg); handled {
		return next, agentCmd
	}

	if m.aiPromptActive {
		if keyMsg, ok := msg.(tea.KeyMsg); ok {
			switch {
			case keyMatches(keyMsg, m.keys.Esc):
				m.closeAIReplyPrompt()
				m.setStatus("AI reply cancelled")
				return m, nil
			case keyMatches(keyMsg, m.keys.Enter):
				return m.submitAIReplyPrompt()
			}
		}
		m.aiPromptInput, cmd = m.aiPromptInput.Update(msg)
		return m, cmd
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
		switch msg := msg.(type) {
		case tea.KeyMsg:
			if !key.Matches(msg, m.keys.Esc) {
				m.composeDiscardArmed = false
			}
			switch {
			case !m.composeEditing && isSingleRune(msg, ':'):
				m.openCommandPrompt()
				return m, nil
			case m.composeEditing && m.focusIndex == 1 && msg.Type == tea.KeyTab && m.completeRecipient():
				return m, nil
			case key.Matches(msg, m.keys.Esc) && m.composeEditing:
				m.clearPendingCount()
				m.composeEditing = false
				m.applyComposeFocus()
				m.setStatus("Exited writing mode")
				return m, nil
			case key.Matches(msg, m.keys.Esc):
				if m.hasUnsavedComposeChanges() && !m.composeDiscardArmed {
					m.composeDiscardArmed = true
					m.setStatus("Unsaved draft: ctrl+o save, ctrl+x send, esc discard")
					return m, nil
				}
				m.state = stateList
				m.resetComposeState()
				m.setStatus("Compose cancelled")
				return m, m.fetchMessages()
			case !m.composeEditing && m.captureCountPrefix(msg):
				return m, nil
			case !m.composeEditing && m.handleComposeMotion(msg):
				return m, nil
			case !m.composeEditing && isSingleRune(msg, 'o'):
				m.clearPendingCount()
				m.openComposeBody(false)
				return m, nil
			case !m.composeEditing && isSingleRune(msg, 'O'):
				m.clearPendingCount()
				m.openComposeBody(true)
				return m, nil
			case matchesUp(msg, m.keys.Up) && !m.composeEditing:
				count := m.consumeCount()
				if m.focusIndex == 0 && msg.Type == tea.KeyUp {
					m.cycleComposeAccount(-count)
					return m, nil
				}
				m.moveComposeFocus(-count)
				return m, nil
			case matchesDown(msg, m.keys.Down) && !m.composeEditing:
				count := m.consumeCount()
				if m.focusIndex == 0 && msg.Type == tea.KeyDown {
					m.cycleComposeAccount(count)
					return m, nil
				}
				m.moveComposeFocus(count)
				return m, nil
			case matchesLeft(msg, m.keys.Left) && !m.composeEditing && m.focusIndex == 0:
				m.cycleComposeAccount(-m.consumeCount())
				return m, nil
			case matchesRight(msg, m.keys.Right) && !m.composeEditing && m.focusIndex == 0:
				m.cycleComposeAccount(m.consumeCount())
				return m, nil
			case key.Matches(msg, m.keys.Enter) && !m.composeEditing && m.focusIndex == 0:
				m.clearPendingCount()
				m.focusIndex++
				m.composeEditing = true
				m.applyComposeFocus()
				return m, nil
			case key.Matches(msg, m.keys.Edit) && !m.composeEditing && m.focusIndex > 0:
				m.clearPendingCount()
				m.composeEditing = true
				m.applyComposeFocus()
				m.clearStatus()
				return m, nil
			case key.Matches(msg, m.keys.Enter) && !m.composeEditing && m.focusIndex > 0:
				m.clearPendingCount()
				m.composeEditing = true
				m.applyComposeFocus()
				m.clearStatus()
				return m, nil
			case key.Matches(msg, m.keys.Enter) && m.composeEditing && m.focusIndex < 3:
				// Stay in writing mode so the user keeps typing into the next field.
				m.focusIndex++
				m.applyComposeFocus()
				return m, nil
			case key.Matches(msg, m.keys.SaveDraft) && m.activeDraft != nil:
				m.clearPendingCount()
				if m.saveActiveDraftNow() {
					return m, m.closeComposeToList("Draft saved")
				}
				return m, nil
			case key.Matches(msg, m.keys.Send) && m.activeDraft != nil:
				m.clearPendingCount()
				if sendCmd, ok := m.sendActiveDraft(); ok {
					return m, sendCmd
				}
				return m, nil
			}

			if msg.String() == "tab" && !m.composeEditing {
				m.clearPendingCount()
				m.focusIndex = (m.focusIndex + 1) % 4
				m.applyComposeFocus()
				return m, nil
			}
			if msg.String() == "shift+tab" && !m.composeEditing {
				m.clearPendingCount()
				m.focusIndex--
				if m.focusIndex < 0 {
					m.focusIndex = 3
				}
				m.applyComposeFocus()
				return m, nil
			}
		}

		if !m.composeEditing {
			return m, nil
		}

		var cmds []tea.Cmd
		switch m.focusIndex {
		case 0:
			return m, nil
		case 1:
			m.toInput, cmd = m.toInput.Update(msg)
			cmds = append(cmds, cmd)
			if m.activeDraft != nil {
				m.activeDraft.To = trimRecipients(strings.Split(m.toInput.Value(), ","))
			}
		case 2:
			m.subjectInput, cmd = m.subjectInput.Update(msg)
			cmds = append(cmds, cmd)
			if m.activeDraft != nil {
				m.activeDraft.Subject = m.subjectInput.Value()
			}
		case 3:
			m.bodyInput, cmd = m.bodyInput.Update(msg)
			cmds = append(cmds, cmd)
			if m.activeDraft != nil {
				m.activeDraft.Body = m.bodyInput.Value()
			}
		}

		return m, tea.Batch(cmds...)
	}

	if m.searchActive {
		switch msg := msg.(type) {
		case tea.KeyMsg:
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
					m.prepareFreshMessageFetch()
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
				m.statusMessage = ""
				m.statusError = false
				m.prepareFreshMessageFetch()
				m.messages = nil
				m.allMessages = nil
				m.listCursor = 0
				return m, m.fetchMessages()
			}
			return m, m.searchDebounceCmd()
		case messagesLoadedMsg, loadingTickMsg, undoExpiredMsg, tea.WindowSizeMsg, searchDebounceMsg, syncCompletedMsg, demoSeededMsg, attachmentsSavedMsg, externalOpenedMsg,
			unsubscribedMsg, invitationAnsweredMsg, outboxDueMsg, outboxFlushedMsg, maintenanceTickMsg, maintenanceDoneMsg,
			mailArrivedMsg, watchRetryMsg, decryptedMsg:
			// Let async runtime messages flow to the main dispatcher below.
		default:
			m.searchInput, cmd = m.searchInput.Update(msg)
			return m, cmd
		}
	}

	switch msg := msg.(type) {
	case tea.KeyMsg:
		if m.state != stateSidebar || !sidebarConsumesTagHotkey(m, msg) {
			if m.captureCountPrefix(msg) {
				return m, nil
			}
			if handled, motionCmd := m.handleBrowseMotion(msg); handled {
				return m, motionCmd
			}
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
		case m.state == stateSidebar && strings.TrimSpace(m.activeTagID) != "" && keyMatches(msg, m.keys.Esc):
			m.activeTagID = ""
			m.setStatus("Tag filter cleared")
			m.prepareFreshMessageFetch()
			return m, m.fetchMessages()
		case keyMatches(msg, m.keys.Esc) && m.state == stateSidebar && strings.TrimSpace(m.activeAccountID) != "":
			if _, ok := m.selectedAccountID(); ok {
				m.sidebarCursor = 0
			}
			m.activeAccountID = ""
			m.setStatus("Account scope cleared")
			m.prepareFreshMessageFetch()
			return m, m.fetchMessages()
		case m.state == stateSidebar && sidebarConsumesTagHotkey(m, msg):
			if tagID, ok := findSidebarTagByHotkey(m, msg.Runes[0]); ok {
				m.activeTagID = tagID
				m.setStatus("Tag selected: " + strings.ReplaceAll(tagID, "_", " "))
				m.prepareFreshMessageFetch()
				return m, m.fetchMessages()
			}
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
				return m, m.fetchMessagesForID(snapshots[0].ID)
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
			if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
				return m, nil
			}
			selected := m.messages[m.listCursor]
			if selected == nil {
				return m, nil
			}
			m.markSelectedMessageRead(context.Background())
			m.setStatus("Message marked as read")
			m.prepareFreshMessageFetch()
			return m, m.fetchMessagesForID(selected.ID)
		case keyMatches(msg, m.keys.Esc) && strings.TrimSpace(m.searchQuery) != "":
			clearCmd := m.clearSearch()
			m.setStatus("Search cleared")
			return m, clearCmd
		case keyMatches(msg, m.keys.Enter):
			m.clearPendingCount()
			if m.state == stateSidebar {
				oldState := m.state
				m.nextFocus()
				if oldState == stateSidebar && m.state == stateList {
					m.prepareFreshMessageFetch()
					return m, m.fetchMessages()
				}
				return m, nil
			}
			if draft, ok := m.selectedDraft(); ok {
				m.markSelectedMessageRead(context.Background())
				m.enterComposeState(draft, 1)
				m.setComposeContext("Draft", "Resume where you left off.")
				m.composeEditing = false
				m.setStatus("Editing draft")
				return m, nil
			}
			if m.state == stateList {
				if _, ok := m.selectedMessage(); ok {
					m.nextFocus()
					m.markSelectedMessageRead(context.Background())
					m.syncContentViewport(true)
					return m, nil
				}
			}
		case matchesUp(msg, m.keys.Up):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(-count)
			}
			if m.state == stateList {
				if m.listCursor > 0 {
					m.listCursor = max(0, m.listCursor-count)
					m.markSelectedMessageRead(context.Background())
					m.syncContentViewport(true)
				}
				return m, m.maybeFetchMoreMessages()
			}
			m.contentViewport.SetYOffset(max(m.contentViewport.YOffset-count, 0))
		case matchesDown(msg, m.keys.Down):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(count)
			}
			if m.state == stateList {
				if m.listCursor < len(m.messages)-1 {
					m.listCursor = min(len(m.messages)-1, m.listCursor+count)
					m.markSelectedMessageRead(context.Background())
					m.syncContentViewport(true)
				}
				return m, m.maybeFetchMoreMessages()
			}
			m.contentViewport.SetYOffset(m.contentViewport.YOffset + count)
		case matchesRight(msg, m.keys.Right):
			count := m.consumeCount()
			oldState := m.state
			for range count {
				m.nextFocus()
			}
			if oldState == stateSidebar && m.state == stateList {
				m.prepareFreshMessageFetch()
				return m, m.fetchMessages()
			}
			if oldState == stateList && m.state == stateContent {
				m.markSelectedMessageRead(context.Background())
				m.syncContentViewport(true)
			}
		case matchesLeft(msg, m.keys.Left):
			count := m.consumeCount()
			for range count {
				m.prevFocus()
			}
		case keyMatches(msg, m.keys.CycleFocus):
			m.clearPendingCount()
			return m.cycleFocusPane()
		case keyMatches(msg, m.keys.PageUp):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(-10 * count)
			}
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = max(0, m.listCursor-(10*count))
				m.markSelectedMessageRead(context.Background())
				m.syncContentViewport(true)
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.PageUp()
			}
		case keyMatches(msg, m.keys.PageDown):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(10 * count)
			}
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = min(len(m.messages)-1, m.listCursor+(10*count))
				m.markSelectedMessageRead(context.Background())
				m.syncContentViewport(true)
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.PageDown()
			}
		case keyMatches(msg, m.keys.HalfUp):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(-5 * count)
			}
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = max(0, m.listCursor-(5*count))
				m.markSelectedMessageRead(context.Background())
				m.syncContentViewport(true)
				return m, m.maybeFetchMoreMessages()
			}
			for range count {
				m.contentViewport.HalfPageUp()
			}
		case keyMatches(msg, m.keys.HalfDown):
			count := m.consumeCount()
			if m.state == stateSidebar {
				return m.sidebarMoveBy(5 * count)
			}
			if m.state == stateList {
				if len(m.messages) == 0 {
					return m, nil
				}
				m.listCursor = min(len(m.messages)-1, m.listCursor+(5*count))
				m.markSelectedMessageRead(context.Background())
				m.syncContentViewport(true)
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
				m.setStatus("Showing the whole conversation")
			} else {
				m.setStatus("Showing this message")
			}
			return m, nil
		case keyMatches(msg, m.keys.Links):
			m.clearPendingCount()
			if m.state == stateContent {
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
			if _, ok := m.selectedMessage(); !ok {
				m.setError("Select a message before generating an AI reply")
				return m, nil
			}
			if m.assistant == nil {
				m.setError("AI drafting is not configured — add an ai provider/template in config")
				return m, nil
			}
			m.openAIReplyPrompt(false)
			return m, nil
		case matchesReply(msg, m.keys.Reply):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				draft := compose.BuildReply(&selected, compose.ReplyOptions{Self: []string{m.senderForAccount(selected.AccountID)}})
				m.enterComposeState(&models.Message{AccountID: selected.AccountID, From: m.senderForAccount(selected.AccountID), ThreadID: draft.ThreadID, Meta: draft.Meta(), Subject: draft.Subject, To: draft.To, Cc: draft.Cc, Body: draft.Body}, 3)
				m.setComposeContext("Reply", "Type above the quoted message.")
				m.composeEditing = true
				m.moveReplyCursorToStart()
				m.clearStatus()
			}
		case matchesReplyAll(msg, m.keys.ReplyAll):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				draft := compose.BuildReply(&selected, compose.ReplyOptions{ReplyAll: true, Self: []string{m.senderForAccount(selected.AccountID)}})
				m.enterComposeState(&models.Message{AccountID: selected.AccountID, From: m.senderForAccount(selected.AccountID), ThreadID: draft.ThreadID, Meta: draft.Meta(), Subject: draft.Subject, To: draft.To, Cc: draft.Cc, Body: draft.Body}, 3)
				m.setComposeContext("Reply all", "Type above the quoted message.")
				m.composeEditing = true
				m.moveReplyCursorToStart()
				m.clearStatus()
			}
		case matchesForward(msg, m.keys.Forward):
			m.clearPendingCount()
			if selected, ok := m.selectedMessage(); ok {
				draft := compose.BuildForward(&selected, nil, "")
				m.enterComposeState(&models.Message{AccountID: selected.AccountID, From: m.senderForAccount(selected.AccountID), ThreadID: draft.ThreadID, Subject: draft.Subject, To: draft.To, Body: draft.Body}, 1)
				m.setComposeContext("Forward", "Add recipients, then edit the forwarded message below.")
				m.composeEditing = true
				m.applyComposeFocus()
				m.clearStatus()
			}
		case matchesCompose(msg, m.keys.Compose):
			m.clearPendingCount()
			m.enterComposeState(&models.Message{AccountID: m.defaultAcctID, From: m.defaultFrom, Subject: "", To: []string{}, Body: ""}, 0)
			m.setComposeContext("Composer", "Write now, save when ready.")
			m.composeEditing = false
			m.clearStatus()
		}
	case aiDraftGeneratedMsg:
		m.finishAIGeneration()
		if msg.draft == nil {
			return m, nil
		}
		m.enterComposeState(msg.draft, msg.focusIndex)
		m.setComposeContext(msg.title, msg.hint)
		m.composeEditing = msg.composeEditing
		m.applyComposeFocus()
		if msg.moveCursorTop {
			m.moveReplyCursorToStart()
		}
		m.setStatus(msg.status)
		return m, nil
	case aiDraftFailedMsg:
		m.finishAIGeneration()
		if msg.err != nil {
			m.setError(msg.err.Error())
		}
		return m, nil
	case syncCompletedMsg:
		if msg.err != nil {
			m.setError("Sync failed: " + msg.err.Error())
		} else {
			m.setStatus(fmt.Sprintf("Synced %d messages", msg.count))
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
			m.setError("Deleted locally, but the server move failed: " + msg.err.Error())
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
			m.setStatus(fmt.Sprintf("Saved %d attachment(s) to %s", msg.count, msg.dir))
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
			m.messages = append([]*models.Message{}, m.allMessages...)
			m.applyLoadedCursor(msg.targetCursor, msg.targetID)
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
		} else if len(m.messages) == 0 && !m.statusError {
			m.setStatus("No messages found")
		}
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
		return m, nil
	case searchDebounceMsg:
		if msg.token != m.searchToken || !m.searchDebouncing || strings.TrimSpace(msg.query) != strings.TrimSpace(m.searchQuery) {
			return m, nil
		}
		m.searchDebouncing = false
		m.prepareFreshMessageFetch()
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
			if strings.Contains(m.statusMessage, "Press u to undo") {
				m.clearStatus()
			}
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.syncContentViewport(false)
	}

	return m, nil
}

func (m *Model) enterComposeState(draft *models.Message, focusIndex int) {
	if draft != nil && draft.ID == "" {
		// A new draft (not one reopened from the store) starts with the
		// account's signature under where the user types.
		draft.Body = compose.WithSignature(draft.Body, m.signatureFor(draft.AccountID))
	}
	m.state = stateCompose
	m.activeDraft = draft
	m.composeBaseline = cloneMessage(draft)
	m.loadKnownAddresses()
	m.pendingMotion = ""
	m.pendingCount = ""
	m.toInput.SetValue(strings.Join(draft.To, ", "))
	m.subjectInput.SetValue(draft.Subject)
	m.bodyInput.SetValue(draft.Body)
	m.setComposeContext(defaultComposeContext(draft))
	m.composeEditing = false
	m.focusIndex = focusIndex
	m.applyComposeFocus()
}

func (m *Model) setComposeContext(title, hint string) {
	m.composeTitle = title
	m.composeHint = hint
}

func defaultComposeContext(draft *models.Message) (string, string) {
	if draft != nil && strings.TrimSpace(draft.ID) != "" {
		return "Draft", "Resume where you left off."
	}
	return "Composer", "Write now, save when ready."
}

func (m *Model) applyComposeFocus() {
	switch m.focusIndex {
	case 0:
		m.toInput.Blur()
		m.subjectInput.Blur()
		m.bodyInput.Blur()
	case 1:
		m.toInput.Focus()
		m.subjectInput.Blur()
		m.bodyInput.Blur()
	case 2:
		m.toInput.Blur()
		m.subjectInput.Focus()
		m.bodyInput.Blur()
	default:
		m.toInput.Blur()
		m.subjectInput.Blur()
		m.bodyInput.Focus()
	}
}

func (m *Model) openComposeBody(atTop bool) {
	m.focusIndex = 3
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

func (m *Model) moveComposeFocus(step int) {
	if step == 0 {
		return
	}
	m.focusIndex += step
	if m.focusIndex < 0 {
		m.focusIndex = 0
	}
	if m.focusIndex > 3 {
		m.focusIndex = 3
	}
	m.applyComposeFocus()
}

func isSingleRune(msg tea.KeyMsg, value rune) bool {
	return msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == value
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
	return len(trimRecipients(draft.To)) > 0 || len(trimRecipients(draft.Cc)) > 0 || len(trimRecipients(draft.Bcc)) > 0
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
		slices.Equal(trimRecipients(left.Bcc), trimRecipients(right.Bcc))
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
	m.activeDraft = nil
	m.composeBaseline = nil
	m.composeEditing = false
	m.composeDiscardArmed = false
	m.pendingMotion = ""
	m.pendingCount = ""
}

func (m *Model) jumpToComposeField(index int) {
	if index < 0 {
		index = 0
	}
	if index > 3 {
		index = 3
	}
	m.focusIndex = index
	m.applyComposeFocus()
}

func sidebarConsumesTagHotkey(m Model, msg tea.KeyMsg) bool {
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return false
	}
	// Movement keys always win over tag hotkeys so vim-style navigation stays
	// predictable (e.g. l moves focus to the list instead of picking an l-tag).
	if keyMatches(msg, m.keys.Up) || keyMatches(msg, m.keys.Down) ||
		keyMatches(msg, m.keys.Left) || keyMatches(msg, m.keys.Right) ||
		keyMatches(msg, m.keys.Top) || keyMatches(msg, m.keys.Bottom) {
		return false
	}
	// With an agent set up, P always reviews its proposals; a p-tag keeps
	// its lowercase hotkey.
	if m.agent != nil && keyMatches(msg, m.keys.Agent) {
		return false
	}
	_, ok := findSidebarTagByHotkey(m, msg.Runes[0])
	return ok
}

func (m *Model) sidebarMoveBy(delta int) (Model, tea.Cmd) {
	if delta == 0 {
		return *m, nil
	}
	steps := delta
	if steps < 0 {
		steps = -steps
	}
	direction := 1
	if delta < 0 {
		direction = -1
	}
	moved := false
	for range steps {
		if !m.moveSidebarSelectionOne(direction) {
			break
		}
		moved = true
	}
	if !moved {
		return *m, nil
	}
	return *m, m.fetchMessages()
}

func (m *Model) moveSidebarSelectionOne(step int) bool {
	tags := sidebarTags(*m)
	if step > 0 {
		return m.moveSidebarSelectionForward(tags)
	}
	return m.moveSidebarSelectionBackward(tags)
}

func (m *Model) moveSidebarSelectionForward(tags []sidebarSectionRow) bool {
	if strings.TrimSpace(m.activeTagID) != "" {
		index := sidebarActiveTagIndex(*m, tags)
		if index >= 0 && index < len(tags)-1 {
			m.activeTagID = tags[index+1].value
			return true
		}
		return false
	}
	if m.sidebarCursor < len(m.sidebarItems)-1 {
		m.sidebarCursor++
		return true
	}
	if len(tags) > 0 {
		m.activeTagID = tags[0].value
		return true
	}
	return false
}

func (m *Model) moveSidebarSelectionBackward(tags []sidebarSectionRow) bool {
	if strings.TrimSpace(m.activeTagID) != "" {
		index := sidebarActiveTagIndex(*m, tags)
		if index > 0 {
			m.activeTagID = tags[index-1].value
			return true
		}
		if index == 0 {
			m.activeTagID = ""
			if len(m.sidebarItems) > 0 {
				m.sidebarCursor = len(m.sidebarItems) - 1
			}
			return true
		}
		m.activeTagID = ""
		return len(m.sidebarItems) > 0
	}
	if m.sidebarCursor > 0 {
		m.sidebarCursor--
		return true
	}
	return false
}

func (m *Model) sidebarJumpToTop() (Model, tea.Cmd) {
	if len(m.sidebarItems) == 0 {
		return *m, nil
	}
	m.activeTagID = ""
	m.sidebarCursor = 0
	return *m, m.fetchMessages()
}

func (m *Model) sidebarJumpToBottom() (Model, tea.Cmd) {
	tags := sidebarTags(*m)
	if len(tags) > 0 {
		m.activeTagID = tags[len(tags)-1].value
		return *m, m.fetchMessages()
	}
	if len(m.sidebarItems) == 0 {
		return *m, nil
	}
	m.activeTagID = ""
	m.sidebarCursor = len(m.sidebarItems) - 1
	return *m, m.fetchMessages()
}

func sidebarActiveTagIndex(m Model, tags []sidebarSectionRow) int {
	active := strings.TrimSpace(m.activeTagID)
	for index, row := range tags {
		if strings.EqualFold(strings.TrimSpace(row.value), active) {
			return index
		}
	}
	return -1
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
			m.jumpToComposeField(3)
		}
		return true
	case isSingleRune(msg, '0'):
		m.pendingMotion = ""
		m.jumpToComposeField(0)
		return true
	case isSingleRune(msg, '$'):
		m.pendingMotion = ""
		m.jumpToComposeField(3)
		return true
	default:
		return false
	}
}

// gotoMailboxTargets maps the second key of a g-prefixed goto chord to a
// mailbox command (vim-style: gi=inbox, gs=sent, gd=drafts, ga=archive,
// gt=trash, g!=spam, go=outbox, gz=snoozed). Note: in the sidebar a tag hotkey can shadow the chord.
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
			return true, m.jumpToTop()
		}
		m.pendingMotion = "g"
		return true, nil
	case keyMatches(msg, m.keys.Top):
		if m.state == stateList || m.state == stateContent {
			if count := m.consumeExplicitCount(); count > 0 {
				return true, m.jumpToIndexedPosition(count - 1)
			}
		}
		return true, m.jumpToTop()
	case keyMatches(msg, m.keys.Bottom) || isSingleRune(msg, 'G'):
		if m.state == stateList || m.state == stateContent {
			if count := m.consumeExplicitCount(); count > 0 {
				return true, m.jumpToIndexedPosition(count - 1)
			}
		}
		return true, m.jumpToBottom()
	case isSingleRune(msg, '0'):
		return true, m.jumpToTop()
	case isSingleRune(msg, '$'):
		return true, m.jumpToBottom()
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
	m.markSelectedMessageRead(context.Background())
	m.syncContentViewport(true)
	m.setStatus(m.searchStatusMessage())
	return m.maybeFetchMoreMessages()
}

func (m *Model) jumpToListViewport(target listViewportJump) (bool, tea.Cmd) {
	if m.state != stateList || len(m.messages) == 0 {
		return false, nil
	}
	listHeight := m.height
	if listHeight <= 0 {
		listHeight = 20
	}
	start, end := listWindowRange(*m, listHeight)
	if end <= start {
		return true, nil
	}
	jumpIndex := start
	switch target {
	case listViewportTop:
		jumpIndex = start
	case listViewportMiddle:
		jumpIndex = start + (end-start-1)/2
	case listViewportBottom:
		jumpIndex = end - 1
	}
	m.listCursor = jumpIndex
	m.markSelectedMessageRead(context.Background())
	m.syncContentViewport(true)
	return true, nil
}

func (m *Model) jumpToTop() tea.Cmd {
	switch m.state {
	case stateSidebar:
		_, cmd := m.sidebarJumpToTop()
		return cmd
	case stateList:
		if len(m.messages) == 0 {
			return nil
		}
		m.listCursor = 0
		m.markSelectedMessageRead(context.Background())
		m.syncContentViewport(true)
		return nil
	case stateContent:
		m.contentViewport.GotoTop()
		return nil
	case stateCompose:
		m.jumpToComposeField(0)
		return nil
	case stateSetup:
		return nil
	}
	return nil
}

func (m *Model) jumpToBottom() tea.Cmd {
	switch m.state {
	case stateSidebar:
		_, cmd := m.sidebarJumpToBottom()
		return cmd
	case stateList:
		if len(m.messages) == 0 {
			return nil
		}
		m.listCursor = len(m.messages) - 1
		m.markSelectedMessageRead(context.Background())
		m.syncContentViewport(true)
		return nil
	case stateContent:
		m.contentViewport.GotoBottom()
		return nil
	case stateCompose:
		m.jumpToComposeField(3)
		return nil
	case stateSetup:
		return nil
	}
	return nil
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
		m.markSelectedMessageRead(context.Background())
		m.syncContentViewport(true)
		return m.maybeFetchMoreMessages()
	case stateContent:
		lineCount := max(contentLineCount(m.wrappedBody), 1)
		m.contentViewport.SetYOffset(min(lineCount-1, index))
		return nil
	case stateCompose:
		m.jumpToComposeField(index)
		return nil
	case stateSidebar, stateSetup:
		return nil
	}
	return nil
}

func (m Model) selectedMessage() (models.Message, bool) {
	if m.state < stateList || len(m.messages) == 0 || m.listCursor >= len(m.messages) {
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
		IsDeleted:   msg.IsDeleted,
		Labels:      append([]string{}, msg.Labels...),
		Size:        msg.Size,
		Attachments: attachments,
		UID:         msg.UID,
		Mailbox:     msg.Mailbox,
		Flags:       msg.Flags,
		Meta:        msg.Meta.Clone(),
	}, true
}

func (m Model) isTrashSelection() bool {
	if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(currentMailboxTitle(m)), "Trash") {
		return true
	}
	selected := m.messages[m.listCursor]
	return selected != nil && selected.IsDeleted
}

func (m Model) selectedDraft() (*models.Message, bool) {
	if m.state < stateList || len(m.messages) == 0 || m.listCursor >= len(m.messages) {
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
	m.state = stateList
	m.searchActive = false
	m.searchDebouncing = false
	m.searchQuery = term
	m.searchInput.SetValue(term)
	m.searchToken++
	m.announceSearchKind = kind
	m.announceSearchTerm = term
	m.prepareFreshMessageFetch()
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
	m.resetComposeState()
	m.state = stateList
	m.setStatus("Switched to " + titleCaseASCII(command))
	m.prepareFreshMessageFetch()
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

// closeComposeToList leaves the composer and reloads the message list.
func (m *Model) closeComposeToList(status string) tea.Cmd {
	m.state = stateList
	m.resetComposeState()
	m.setStatus(status)
	return m.fetchMessages()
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
	if updated != nil {
		m.messages[index] = updated
		return
	}
	selected.IsRead = true
	m.messages[index] = selected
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

func (m *Model) nextFocus() {
	if m.state < stateContent {
		m.state++
	}
}

// cycleFocusPane rotates focus sidebar → list → reader → sidebar (ctrl+h),
// replaying the same side effects as the arrow-key transitions.
func (m *Model) cycleFocusPane() (Model, tea.Cmd) {
	switch m.state {
	case stateSidebar:
		m.state = stateList
		m.prepareFreshMessageFetch()
		return *m, m.fetchMessages()
	case stateList:
		m.state = stateContent
		m.markSelectedMessageRead(context.Background())
		m.syncContentViewport(true)
		return *m, nil
	case stateContent, stateCompose, stateSetup:
		m.state = stateSidebar
		return *m, nil
	default:
		m.state = stateSidebar
		return *m, nil
	}
}

func (m *Model) prevFocus() {
	if m.state > stateSidebar {
		m.state--
	}
}

func (m *Model) setStatus(message string) {
	m.statusMessage = message
	m.statusError = false
}

func (m *Model) setError(message string) {
	m.statusMessage = message
	m.statusError = true
}

func (m *Model) clearStatus() {
	m.statusMessage = ""
	m.statusError = false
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
			AccountID: accountID,
			From:      from,
			To:        to,
			Cc:        cc,
			Bcc:       bcc,
			Subject:   subject,
			Body:      body,
			Labels:    []string{"draft"},
			ThreadID:  m.activeDraft.ThreadID,
			Meta:      m.activeDraft.Meta.Clone(),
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
		m.composeBaseline = cloneMessage(created)
		return created, nil
	}

	updated, err := m.service.UpdateDraft(ctx, m.activeDraft.ID, &models.UpdateMessageRequest{
		AccountID: &accountID,
		From:      &from,
		Subject:   &subject,
		To:        &to,
		Cc:        &cc,
		Bcc:       &bcc,
		Body:      &body,
	})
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
	m.composeBaseline = cloneMessage(updated)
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
	// Parse the body once here, on the selection/content change, and cache it.
	// View() runs on every keystroke and spinner tick, so it must never re-parse
	// the message body itself.
	m.renderedDoc = m.computeMessageDocument()
	m.renderedBodyID = m.currentMessageID()
	if m.renderedDoc == nil {
		m.contentMessageID = ""
		m.wrappedBody = ""
		m.wrappedBodyWidth = 0
		m.wrappedBodyExpand = m.expandURLs
		m.readerLinks = nil
		m.contentViewport.SetContent("")
		m.contentViewport.YOffset = 0
		return
	}

	_, _, contentWidth := paneWidths(*m, m.width)
	_, bodyWidth, bodyHeight := contentViewportLayout(*m, contentWidth, max(0, m.height))
	if bodyWidth < 1 {
		bodyWidth = contentWidth - 4
	}
	if bodyHeight < 1 {
		bodyHeight = 1
	}

	// Lay the body out once here, then cache it, so the reader never runs a line
	// off-screen, wrapped links still open in full, and View() never re-renders
	// a large body per frame.
	view := renderReaderDocument(m.renderedDoc, bodyWidth, m.expandURLs)
	m.wrappedBody = view.text
	m.readerLinks = view.links
	m.wrappedBodyWidth = bodyWidth
	m.wrappedBodyExpand = m.expandURLs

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

// computeMessageDocument parses the selected message's body and appends its
// attachment list; it returns nil when nothing is selected.
func (m Model) computeMessageDocument() *maildoc.Document {
	if len(m.messages) == 0 || m.listCursor < 0 || m.listCursor >= len(m.messages) {
		return nil
	}
	msg := m.messages[m.listCursor]
	if msg == nil {
		return nil
	}

	if m.preview != nil && m.preview.messageID == msg.ID {
		return m.preview.doc
	}
	if m.threadView {
		if thread := m.threadMessages(msg); len(thread) > 1 {
			return m.threadDocument(thread, msg.ID)
		}
	}
	doc := m.getFilteredDocument(msg)
	if count := m.threadSize(msg); count > 1 {
		doc.Blocks = append([]maildoc.Block{threadNotice(count)}, doc.Blocks...)
	}

	var items [][]maildoc.Block
	for _, att := range msg.Attachments {
		if att == nil || att.Inline {
			continue // images embedded in the body are shown there, not listed
		}
		sizeKB := max(att.Size/1024, 1)
		text := fmt.Sprintf("□ %s (%d KB)", att.Filename, sizeKB)
		items = append(items, []maildoc.Block{{
			Kind:    maildoc.BlockParagraph,
			Inlines: []maildoc.Inline{{Kind: maildoc.InlineText, Text: text}},
		}})
	}
	if len(items) > 0 {
		doc.Blocks = append(doc.Blocks,
			maildoc.Block{Kind: maildoc.BlockRule},
			maildoc.Block{Kind: maildoc.BlockParagraph, Inlines: []maildoc.Inline{{Kind: maildoc.InlineText, Text: "Attachments:"}}},
			maildoc.Block{Kind: maildoc.BlockList, Items: items, Start: 1},
		)
	}
	return doc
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
	m.applySearchInputStyles(false)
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
	m.applySearchInputStyles(true)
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
	m.applySearchInputStyles(false)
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
	m.searchInput.Prompt = "/ "
	m.searchInput.Placeholder = "subject, sender, body"
	m.applySearchInputStyles(false)
	m.searchInput.SetValue("")
	m.searchInput.Blur()
	m.prepareFreshMessageFetch()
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
			return m, m.closeComposeToList("Compose cancelled")
		}
		return m, m.quitCmd()
	case "q!":
		if m.state == stateCompose {
			return m, m.closeComposeToList("Draft discarded")
		}
		return m, m.quitCmd()
	case "w":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to save")
			return m, nil
		}
		if m.saveActiveDraftNow() {
			m.setStatus("Draft saved")
		}
		return m, nil
	case "wq", "x":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("Unknown command: " + command)
			return m, nil
		}
		if m.saveActiveDraftNow() {
			return m, m.closeComposeToList("Draft saved")
		}
		return m, nil
	case "send":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to send")
			return m, nil
		}
		if cmd, ok := m.sendActiveDraft(); ok {
			return m, cmd
		}
		return m, nil
	case "send-at", "send-later":
		if m.state != stateCompose || m.activeDraft == nil {
			m.setError("No draft to schedule")
			return m, nil
		}
		return m, m.scheduleActiveDraft(argument)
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
		m.enterComposeState(&models.Message{AccountID: m.defaultAcctID, From: m.defaultFrom, Subject: "", To: []string{}, Body: ""}, 0)
		m.setComposeContext("Composer", "Write now, save when ready.")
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
		m.setStatus("Generating AI draft...")
		return m, m.withAILoadingIndicator(m.generateComposeAIDraft(options))
	case "reply-ai":
		options, err := parseAICommandOptions(argument)
		if err != nil {
			m.setError(err.Error())
			return m, nil
		}
		m.prepareAIGeneration("AI reply")
		m.setStatus("Generating AI reply...")
		return m, m.withAILoadingIndicator(m.generateReplyAIDraft(options, false))
	case "reply-all-ai":
		options, err := parseAICommandOptions(argument)
		if err != nil {
			m.setError(err.Error())
			return m, nil
		}
		m.prepareAIGeneration("AI reply-all")
		m.setStatus("Generating AI reply-all...")
		return m, m.withAILoadingIndicator(m.generateReplyAIDraft(options, true))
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
	// A row that names no mailbox (a tag) keeps every message it was given.
	box, ok := models.ParseMailbox(currentMailboxTitle(m))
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

	m.lastAction = action
	m.armUndoBatch(snapshots, string(action))
	m.setStatus(repeatableActionStatus(action, len(snapshots)))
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
		IsDeleted: message.IsDeleted,
		Labels:    append([]string{}, message.Labels...),
		ThreadID:  message.ThreadID,
		Size:      message.Size,
		Meta:      message.Meta.Clone(),
	}
}

func (m Model) searchStatusMessage() string {
	return fmt.Sprintf("Search: %d of %d messages • n/N next/prev", len(m.messages), len(m.allMessages))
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
