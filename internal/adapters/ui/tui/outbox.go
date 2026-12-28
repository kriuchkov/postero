package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/compose"
	"github.com/kriuchkov/postero/pkg/when"
)

const (
	// maintenanceInterval is how often the TUI wakes snoozed mail and sends
	// what the outbox has due.
	maintenanceInterval = 30 * time.Second
	// flushTimeout bounds one pass over the outbox.
	flushTimeout = 2 * time.Minute
)

// pendingSend is a message sent a moment ago, still waiting out its undo
// window in the outbox.
type pendingSend struct {
	id    string
	token int
	due   time.Time
}

type outboxDueMsg struct{ token int }

type outboxFlushedMsg struct {
	report models.OutboxReport
	err    error
}

type maintenanceTickMsg struct{}

type maintenanceDoneMsg struct {
	woken  int
	report models.OutboxReport
	err    error
}

// undoSendWindow is how long a sent message can still be taken back
// (compose.undo_send_seconds, 10 by default). Without a config it is zero.
func (m Model) undoSendWindow() time.Duration {
	if m.config == nil {
		return 0
	}
	return time.Duration(max(m.config.Compose.UndoSendSeconds, 0)) * time.Second
}

// The checks sendWhenReady runs before a draft goes, in order; each prompt's
// y goes on with the checks after it.
const (
	checkSubject = iota
	checkFiles
	checksDone
)

// sendWhenReady runs send (ctrl+x, :send, :send-at) once the draft can go. A
// draft with nobody to go to stays open with the to field in writing mode;
// one without a subject, or one that mentions a file it does not carry, asks
// first.
func (m Model) sendWhenReady(send func(*Model) tea.Cmd) (Model, tea.Cmd) {
	return m.sendChecked(send, checkSubject)
}

func (m Model) sendChecked(send func(*Model) tea.Cmd, from int) (Model, tea.Cmd) {
	draft := m.activeDraft
	if draft == nil {
		return m, nil
	}
	if !models.HasRecipients(draft) {
		m.focusComposeField(focusTo)
		m.setError("Add a recipient: the message has no to, cc or bcc")
		return m, nil
	}
	if m.statusError {
		// The recipient asked for is there now; the next question stands alone.
		m.clearStatus()
	}
	goOn := func(next int) func(Model) (Model, tea.Cmd) {
		return func(m Model) (Model, tea.Cmd) { return m.sendChecked(send, next) }
	}
	if from <= checkSubject && strings.TrimSpace(draft.Subject) == "" {
		m.choice = &choicePrompt{
			title: "Send without a subject?",
			lines: []string{"The message has no subject: mail without one is easily skipped or filtered."},
			options: []choiceOption{
				{key: 'y', label: "send it", run: goOn(checkFiles)},
				{key: 'n', label: "add a subject", run: func(m Model) (Model, tea.Cmd) {
					m.focusComposeField(focusSubject)
					m.clearStatus()
					return m, nil
				}},
			},
		}
		return m, nil
	}
	if from <= checkFiles && len(attachmentInfos(draft)) == 0 && compose.MentionsAttachment(draft.Body) {
		m.choice = &choicePrompt{
			title: "Send without a file?",
			lines: []string{"The message mentions an attachment, but no file is attached."},
			options: []choiceOption{
				{key: 'y', label: "send it", run: goOn(checksDone)},
				{key: 'a', label: "attach a file (:attach)", run: func(m Model) (Model, tea.Cmd) {
					m.composeEditing = false
					m.applyComposeFocus()
					m.openCommandPrompt()
					m.searchInput.SetValue("attach ")
					m.searchInput.CursorEnd()
					m.commandDraft = m.searchInput.Value()
					return m, nil
				}},
			},
		}
		return m, nil
	}
	return m, send(&m)
}

// focusComposeField puts compose in writing mode on field (focusTo, ...).
func (m *Model) focusComposeField(field int) {
	m.focusIndex = field
	m.composeEditing = true
	m.applyComposeFocus()
}

// sendActiveDraftCmd is sendActiveDraft for sendWhenReady.
func sendActiveDraftCmd(m *Model) tea.Cmd {
	cmd, _ := m.sendActiveDraft()
	return cmd
}

// sendActiveDraft sends the draft being composed. With an undo window it goes
// to the outbox first and leaves when the window closes; u in the meantime
// brings it back as a draft.
func (m *Model) sendActiveDraft() (tea.Cmd, bool) {
	window := m.undoSendWindow()
	if window <= 0 || m.service == nil {
		if !m.sendActiveDraftNow() {
			return nil, false
		}
		return m.closeComposeToOrigin(statusKindOK, "Message sent"), true
	}
	draft, ok := m.queueActiveDraft(m.clock().Add(window))
	if !ok {
		return nil, false
	}
	m.sendToken++
	m.pendingSend = &pendingSend{id: draft.ID, token: m.sendToken, due: draft.Meta.SendAt}
	token := m.sendToken
	return tea.Batch(
		m.closeComposeToOrigin(statusKindPending, "Sending in "+secondsLabel(window)+" — u to undo"),
		tea.Tick(window, func(time.Time) tea.Msg { return outboxDueMsg{token: token} }),
	), true
}

// scheduleActiveDraft queues the draft for a later time (":send-at").
func (m *Model) scheduleActiveDraft(argument string) tea.Cmd {
	at, err := when.Parse(argument, m.clock())
	if err != nil {
		m.setError(err.Error())
		return nil
	}
	if _, ok := m.queueActiveDraft(at); !ok {
		return nil
	}
	return m.closeComposeToOrigin(statusKindOK, "Scheduled to send "+humanTime(at, m.clock()))
}

func (m *Model) queueActiveDraft(sendAt time.Time) (*models.Message, bool) {
	draft, err := m.persistActiveDraft(context.Background())
	if err != nil {
		m.setError(err.Error())
		return nil, false
	}
	if draft == nil || draft.ID == "" {
		m.setError("draft was not saved")
		return nil, false
	}
	queued, err := m.service.QueueMessage(context.Background(), draft.ID, sendAt)
	if err != nil {
		m.setError(err.Error())
		return nil, false
	}
	return queued, true
}

// undoSend takes the pending message out of the outbox and reopens it.
func (m Model) undoSend() (Model, tea.Cmd) {
	pending := m.pendingSend
	m.pendingSend = nil
	draft, err := m.service.CancelQueued(context.Background(), pending.id)
	if err != nil {
		m.setError("Too late to undo: " + err.Error())
		return m, nil
	}
	return m.reopenDraft(draft, "Sending cancelled — the draft is back.")
}

// unsendSelected cancels a queued message chosen in the Outbox (":unsend").
func (m Model) unsendSelected() (Model, tea.Cmd) {
	selected, ok := m.selectedMessage()
	if !ok || !models.HasLabel(selected.Labels, models.OutboxLabel) {
		m.setError("Select a message in the Outbox to unsend")
		return m, nil
	}
	if m.pendingSend != nil && m.pendingSend.id == selected.ID {
		m.pendingSend = nil
	}
	draft, err := m.service.CancelQueued(context.Background(), selected.ID)
	if err != nil {
		m.setError("Could not unsend: " + err.Error())
		return m, nil
	}
	return m.reopenDraft(draft, "Unsent — the draft is back.")
}

func (m Model) reopenDraft(draft *models.Message, hint string) (Model, tea.Cmd) {
	if full, err := m.service.GetMessage(context.Background(), draft.ID); err == nil && full != nil {
		draft = full
	}
	m.enterComposeState(draft, focusBody)
	m.setComposeTitle("Composer")
	m.composeEditing = false
	m.setStatus(hint)
	return m, nil
}

func (m Model) handleOutboxDue(msg outboxDueMsg) (Model, tea.Cmd) {
	if m.pendingSend == nil || m.pendingSend.token != msg.token {
		return m, nil // undone, or superseded by a newer send
	}
	if m.outboxFlushing {
		// Another pass is running; look again in a moment rather than send
		// the same message from two passes.
		token := msg.token
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return outboxDueMsg{token: token} })
	}
	m.pendingSend = nil
	return m, m.flushOutboxCmd(m.clock())
}

// flushOutboxCmd sends what the outbox has due by now. Only one pass runs at
// a time, so a message is never handed to SMTP twice by this process.
func (m *Model) flushOutboxCmd(now time.Time) tea.Cmd {
	if m.service == nil || m.outboxFlushing {
		return nil
	}
	m.outboxFlushing = true
	service := m.service
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
		defer cancel()
		report, err := service.FlushOutbox(ctx, now)
		return outboxFlushedMsg{report: report, err: err}
	}
}

func (m Model) handleOutboxFlushed(msg outboxFlushedMsg) (Model, tea.Cmd) {
	m.outboxFlushing = false
	switch {
	case msg.err != nil:
		m.setError("Sending failed: " + msg.err.Error())
	case msg.report.Failed > 0:
		m.setError("Sending failed: " + msg.report.LastError + " — it stays in the Outbox and will be retried")
	case msg.report.Sent == 1:
		m.setOK("Message sent")
	case msg.report.Sent > 1:
		m.setOK(fmt.Sprintf("%d messages sent", msg.report.Sent))
	default:
		return m, nil
	}
	return m, tea.Batch(m.fetchMessages(), m.fetchMailboxCountsCmd())
}

// quitCmd leaves the TUI. A message still inside its undo window is sent
// first: quitting is not a reason to lose mail the user meant to send.
func (m *Model) quitCmd() tea.Cmd {
	if m.pendingSend == nil || m.service == nil {
		return tea.Quit
	}
	due := m.pendingSend.due
	m.pendingSend = nil
	m.setStatus("Sending before quitting…")
	service := m.service
	return tea.Sequence(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
		defer cancel()
		report, err := service.FlushOutbox(ctx, due)
		return outboxFlushedMsg{report: report, err: err}
	}, tea.Quit)
}

func maintenanceTickCmd() tea.Cmd {
	return tea.Tick(maintenanceInterval, func(time.Time) tea.Msg { return maintenanceTickMsg{} })
}

// maintenanceCmd wakes snoozed mail that is due and sends what the outbox
// has due — scheduled mail, and retries of failed sends.
func (m *Model) maintenanceCmd() tea.Cmd {
	if m.service == nil || m.outboxFlushing {
		return nil
	}
	m.outboxFlushing = true
	service := m.service
	clock := m.clock
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
		defer cancel()
		now := clock()
		woken, err := service.WakeSnoozed(ctx, now)
		if err != nil {
			return maintenanceDoneMsg{err: err}
		}
		report, err := service.FlushOutbox(ctx, now)
		return maintenanceDoneMsg{woken: woken, report: report, err: err}
	}
}

func (m Model) handleMaintenanceDone(msg maintenanceDoneMsg) (Model, tea.Cmd) {
	m.outboxFlushing = false
	cmds := []tea.Cmd{maintenanceTickCmd()}
	switch {
	case msg.err != nil:
		// Background work stays quiet; the next tick tries again.
	case msg.report.Failed > 0:
		m.setError("Sending failed: " + msg.report.LastError + " — it stays in the Outbox and will be retried")
	case msg.report.Sent > 0 || msg.woken > 0:
		m.setOK(maintenanceStatus(msg))
	}
	if msg.report.Sent > 0 || msg.report.Failed > 0 || msg.woken > 0 {
		cmds = append(cmds, m.fetchMessages(), m.fetchMailboxCountsCmd())
	}
	return m, tea.Batch(cmds...)
}

func maintenanceStatus(msg maintenanceDoneMsg) string {
	switch {
	case msg.report.Sent > 0 && msg.woken > 0:
		return fmt.Sprintf("%d scheduled message(s) sent · %d snoozed message(s) back in the inbox", msg.report.Sent, msg.woken)
	case msg.report.Sent > 0:
		return fmt.Sprintf("%d scheduled message(s) sent", msg.report.Sent)
	default:
		return fmt.Sprintf("%d snoozed message(s) back in the inbox", msg.woken)
	}
}
