package tui

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/when"
)

// actionTimeout bounds a network action started from a prompt (an
// unsubscribe request, an invitation reply).
const actionTimeout = 30 * time.Second

// choiceOption is one answer of a choice prompt, picked by its key.
type choiceOption struct {
	key   rune
	label string
	run   func(Model) (Model, tea.Cmd)
}

// choicePrompt is a small modal that says what is about to happen and waits
// for a one-key answer. Anything that leaves the machine — a request to a
// mailing list, a reply to an organizer — goes through one, so nothing is
// sent by accident.
type choicePrompt struct {
	title   string
	lines   []string
	options []choiceOption
}

func (m Model) updateChoice(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if keyMatches(msg, m.keys.Esc) || isSingleRune(msg, 'q') {
		m.choice = nil
		m.setStatus("Cancelled")
		return m, nil
	}
	if msg.Type == tea.KeyRunes && len(msg.Runes) == 1 {
		for _, option := range m.choice.options {
			if option.key == msg.Runes[0] {
				m.choice = nil
				return option.run(m)
			}
		}
	}
	return m, nil
}

// renderChoice draws the prompt as a window in the D frame language: an
// accent frame with no fill, the title as a bold muted heading, what will
// happen, then the answers (key muted, label text). esc is on the key line.
func (m Model) renderChoice() string {
	p := m.styles.Palette
	width := panelWidth(m.width, 80)
	inner := max(width-4, 1)
	heading := lipgloss.NewStyle().Foreground(p.SubText).Bold(true)
	text := lipgloss.NewStyle().Foreground(p.Text)
	muted := lipgloss.NewStyle().Foreground(p.SubText)

	rows := []string{heading.Render(truncateText(m.choice.title, inner)), ""}
	for _, line := range m.choice.lines {
		for wrapped := range strings.SplitSeq(wrapToWidth(sanitizeWidthText(line, false), inner), "\n") {
			rows = append(rows, text.Render(wrapped))
		}
	}
	rows = append(rows, "")
	for _, option := range m.choice.options {
		rows = append(rows, muted.Render(string(option.key))+text.Render("  "+truncateText(option.label, max(inner-3, 1))))
	}
	return m.accentFrame(rows, width, "")
}

func cancelOption() choiceOption {
	return choiceOption{key: 'n', label: "cancel", run: func(m Model) (Model, tea.Cmd) {
		m.setStatus("Cancelled")
		return m, nil
	}}
}

// unsubscribedMsg reports an unsubscribe request.
type unsubscribedMsg struct {
	id     string
	result models.UnsubscribeResult
	err    error
}

// openUnsubscribePrompt says exactly how leaving the list will happen before
// anything is sent.
func (m *Model) openUnsubscribePrompt() {
	selected, ok := m.selectedMessage()
	if !ok {
		return
	}
	target := selected.Meta.Unsubscribe
	sender := senderName(selected.From)
	from := m.senderForAccount(selected.AccountID)
	prompt := &choicePrompt{title: "Unsubscribe from " + sender}

	switch target.Method() {
	case models.UnsubscribeNone:
		m.setError("This message offers no way to unsubscribe")
		return
	case models.UnsubscribeOneClick:
		prompt.lines = []string{
			"Postero sends a one-click request to " + displayHost(target.HTTPS) + ".",
			"No web page is opened and no cookies are sent.",
		}
		prompt.options = []choiceOption{{key: 'y', label: "unsubscribe", run: unsubscribeRun(selected.ID, from, models.UnsubscribeOneClick)}}
	case models.UnsubscribeMail:
		mailto, _ := target.MailtoTarget()
		prompt.lines = []string{"Postero sends an unsubscribe mail to " + mailto.Address + " from " + from + "."}
		prompt.options = []choiceOption{{key: 'y', label: "send it", run: unsubscribeRun(selected.ID, from, models.UnsubscribeMail)}}
	case models.UnsubscribeWeb:
		prompt.lines = []string{
			"This list only offers a web page on " + displayHost(target.HTTPS) + ".",
			"Opening it tells the sender this address reads its mail.",
		}
		prompt.options = []choiceOption{openUnsubscribePageOption('y', target.HTTPS)}
	}
	prompt.options = append(prompt.options, cancelOption())
	m.choice = prompt
}

// openUnsubscribePageOption opens the list's unsubscribe page in the browser.
func openUnsubscribePageOption(key rune, url string) choiceOption {
	return choiceOption{key: key, label: "open the page in the browser", run: func(m Model) (Model, tea.Cmd) {
		m.setStatus("Opening " + displayHost(url) + "…")
		return m, openExternalCmd(url, "unsubscribe page")
	}}
}

// unsubscribeRun leaves the list by method, which the prompt named.
func unsubscribeRun(id, from string, method models.UnsubscribeMethod) func(Model) (Model, tea.Cmd) {
	return func(m Model) (Model, tea.Cmd) {
		m.setStatus("Unsubscribing…")
		service := m.service
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
			defer cancel()
			result, err := service.UnsubscribeVia(ctx, id, from, method)
			return unsubscribedMsg{id: id, result: result, err: err}
		}
	}
}

// openUnsubscribeFallback follows a failed one-click request: it says what
// failed and offers the other ways the list gives (RFC 2369: another URL is
// used when the first failed), still nothing without the user's key.
func (m *Model) openUnsubscribeFallback(id string, failure error) bool {
	msg := m.messageByID(id)
	if msg == nil {
		return false
	}
	target := msg.Meta.Unsubscribe
	from := m.senderForAccount(msg.AccountID)
	prompt := &choicePrompt{
		title: "Unsubscribe from " + senderName(msg.From),
		lines: []string{"The one-click request failed: " + failure.Error() + "."},
	}
	for _, method := range target.Methods() {
		switch method {
		case models.UnsubscribeMail:
			mailto, _ := target.MailtoTarget()
			prompt.options = append(prompt.options, choiceOption{
				key: 'm', label: "send an unsubscribe mail to " + mailto.Address + " from " + from,
				run: unsubscribeRun(id, from, models.UnsubscribeMail),
			})
		case models.UnsubscribeWeb:
			prompt.lines = append(prompt.lines, "Opening the page on "+displayHost(target.HTTPS)+" tells the sender this address reads its mail.")
			prompt.options = append(prompt.options, openUnsubscribePageOption('o', target.HTTPS))
		case models.UnsubscribeNone, models.UnsubscribeOneClick:
		}
	}
	if len(prompt.options) == 0 {
		return false
	}
	prompt.options = append(prompt.options, cancelOption())
	m.choice = prompt
	return true
}

// messageByID is the listed message with id, else the stored one.
func (m Model) messageByID(id string) *models.Message {
	for _, msg := range m.messages {
		if msg != nil && msg.ID == id {
			return msg
		}
	}
	if m.service == nil {
		return nil
	}
	msg, err := m.service.GetMessage(context.Background(), id)
	if err != nil {
		return nil
	}
	return msg
}

func (m Model) handleUnsubscribed(msg unsubscribedMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		if msg.result.Method == models.UnsubscribeOneClick && m.openUnsubscribeFallback(msg.id, msg.err) {
			m.setError("One-click unsubscribe failed")
			return m, nil
		}
		m.setError("Unsubscribe failed: " + msg.err.Error())
		return m, nil
	}
	switch msg.result.Method {
	case models.UnsubscribeMail:
		m.setOK("Unsubscribe mail sent to " + msg.result.Target)
	case models.UnsubscribeOneClick, models.UnsubscribeWeb, models.UnsubscribeNone:
		m.setOK("Unsubscribed via " + displayHost(msg.result.Target))
	}
	return m, m.fetchMessagesForID(msg.id)
}

// invitationAnsweredMsg reports a reply to a meeting invitation.
type invitationAnsweredMsg struct {
	id       string
	response models.CalendarResponse
	err      error
}

func (m *Model) openInvitationPrompt() {
	selected, ok := m.selectedMessage()
	if !ok {
		return
	}
	event := selected.Meta.Calendar
	if !event.IsInvitation() {
		m.setError("This message carries no invitation to answer")
		return
	}
	from := m.senderForAccount(selected.AccountID)
	lines := []string{event.Summary}
	if when := eventWhen(event, nil, true); when != "" {
		lines = append(lines, when)
	}
	lines = append(lines, "The answer goes to "+event.Organizer+" from "+from+".")
	answer := func(response models.CalendarResponse) func(Model) (Model, tea.Cmd) {
		return func(m Model) (Model, tea.Cmd) {
			m.setStatus("Sending your answer…")
			service, id := m.service, selected.ID
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
				defer cancel()
				return invitationAnsweredMsg{id: id, response: response, err: service.RespondToInvitation(ctx, id, from, response)}
			}
		}
	}
	m.choice = &choicePrompt{
		title: "Answer the invitation",
		lines: lines,
		options: []choiceOption{
			{key: 'a', label: "accept", run: answer(models.CalendarAccept)},
			{key: 't', label: "tentative", run: answer(models.CalendarTentative)},
			{key: 'd', label: "decline", run: answer(models.CalendarDecline)},
		},
	}
}

func (m Model) handleInvitationAnswered(msg invitationAnsweredMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		m.setError("Could not answer the invitation: " + msg.err.Error())
		return m, nil
	}
	m.setOK("Answer sent: " + strings.ToLower(string(msg.response)))
	return m, m.fetchMessagesForID(msg.id)
}

// openSnoozePrompt offers the usual snooze times; :snooze <when> takes any.
func (m *Model) openSnoozePrompt() {
	if _, ok := m.selectedMessage(); !ok {
		return
	}
	now := m.clock()
	prompt := &choicePrompt{title: "Snooze until", lines: []string{"Or type :snooze <when> — 2h, tomorrow 14:00, fri."}}
	for i, preset := range when.Presets(now) {
		at := preset.At
		prompt.options = append(prompt.options, choiceOption{
			key:   rune('1' + i),
			label: preset.Label + " — " + humanTime(at, now),
			run: func(m Model) (Model, tea.Cmd) {
				return m.snoozeSelected(at)
			},
		})
	}
	m.choice = prompt
}

// snoozeSelected hides the selected message until at. It is undoable like the
// other moves out of the inbox.
func (m Model) snoozeSelected(at time.Time) (Model, tea.Cmd) {
	selected, ok := m.selectedMessage()
	if !ok || m.service == nil {
		return m, nil
	}
	snapshot := cloneMessage(&selected)
	if _, err := m.service.Snooze(context.Background(), selected.ID, at); err != nil {
		m.setError("Snooze failed: " + err.Error())
		return m, nil
	}
	m.removeMessageAtCursor()
	m.landReader()
	m.setOK("Snoozed until " + humanTime(at, m.clock()) + " — u undoes")
	m.armUndoBatch([]*models.Message{snapshot}, "snooze")
	m.syncContentViewport(true)
	return m, tea.Batch(m.undoCountdownCmd(), m.fetchMailboxCountsCmd())
}

// snoozeCommand handles ":snooze <when>".
func (m Model) snoozeCommand(argument string) (Model, tea.Cmd) {
	at, err := when.Parse(argument, m.clock())
	if err != nil {
		m.setError(err.Error())
		return m, nil
	}
	return m.snoozeSelected(at)
}

// secondsLabel renders a short duration for the status line.
func secondsLabel(d time.Duration) string {
	return strconv.Itoa(int(d.Round(time.Second).Seconds())) + "s"
}

// answerInvitationCommand handles ":accept", ":decline" and ":tentative",
// through the same confirmation as I.
func (m Model) answerInvitationCommand(command string) Model {
	m.openInvitationPrompt()
	if m.choice == nil {
		return m
	}
	for _, option := range m.choice.options {
		if strings.HasPrefix(command, option.label) {
			m.choice.options = []choiceOption{{key: 'y', label: "send " + option.label, run: option.run}, cancelOption()}
			break
		}
	}
	return m
}
