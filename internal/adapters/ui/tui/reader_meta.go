package tui

import (
	"strings"
	"time"

	"github.com/kriuchkov/postero/internal/core/models"
)

// metaTone is how a reader header row is coloured.
type metaTone int

const (
	toneNormal metaTone = iota
	toneGood
	toneQuiet
	toneWarning
)

type metaRow struct {
	label string
	value string
	tone  metaTone
}

// readerMetaRows are the header rows a message earns beyond From/To/Date:
// whether an AI agent wrote it, what vouches for its sender, how to leave its
// list, the event it carries, and its place in the outbox or the snooze
// queue. A row appears only when it has something to say.
func readerMetaRows(msg *models.Message, now time.Time) []metaRow {
	var rows []metaRow
	if row, ok := agentDraftRow(msg); ok {
		rows = append(rows, row)
	}
	if row, ok := senderRow(msg); ok {
		rows = append(rows, row)
	}
	if row, ok := cryptoRow(msg.Meta.Crypto); ok {
		rows = append(rows, row)
	}
	if row, ok := listRow(msg); ok {
		rows = append(rows, row)
	}
	if row, ok := eventRow(msg.Meta.Calendar); ok {
		rows = append(rows, row)
	}
	if models.HasLabel(msg.Labels, models.OutboxLabel) {
		rows = append(rows, outboxRow(msg, now))
	}
	if !msg.Meta.SnoozedUntil.IsZero() && models.HasLabel(msg.Labels, models.SnoozedLabel) {
		rows = append(rows, metaRow{label: "Snoozed", value: "until " + humanTime(msg.Meta.SnoozedUntil, now), tone: toneQuiet})
	}
	return rows
}

func senderRow(msg *models.Message) (metaRow, bool) {
	check := models.CheckSender(msg)
	if msg.Meta.Auth == nil && len(check.Warnings) == 0 {
		return metaRow{}, false
	}
	value := check.Summary
	if len(check.Warnings) > 0 {
		value += "; " + strings.Join(check.Warnings, "; ")
	}
	switch check.Trust {
	case models.SenderSuspicious:
		return metaRow{label: "Sender", value: "(!) " + value, tone: toneWarning}, true
	case models.SenderVerified:
		return metaRow{label: "Sender", value: value, tone: toneGood}, true
	case models.SenderUnverified:
	}
	return metaRow{label: "Sender", value: value, tone: toneQuiet}, true
}

func listRow(msg *models.Message) (metaRow, bool) {
	if models.HasLabel(msg.Labels, models.UnsubscribedLabel) {
		return metaRow{label: "List", value: "unsubscribed", tone: toneQuiet}, true
	}
	switch msg.Meta.Unsubscribe.Method() {
	case models.UnsubscribeOneClick:
		return metaRow{label: "List", value: "X unsubscribes (one-click)", tone: toneQuiet}, true
	case models.UnsubscribeMail:
		return metaRow{label: "List", value: "X unsubscribes (sends a mail)", tone: toneQuiet}, true
	case models.UnsubscribeWeb:
		return metaRow{label: "List", value: "X unsubscribes (opens the list's web page)", tone: toneQuiet}, true
	case models.UnsubscribeNone:
	}
	return metaRow{}, false
}

func eventRow(event *models.CalendarEvent) (metaRow, bool) {
	if event == nil {
		return metaRow{}, false
	}
	parts := []string{event.Summary}
	if when := eventTime(event); when != "" {
		parts = append(parts, when)
	}
	if event.Location != "" {
		parts = append(parts, event.Location)
	}
	switch {
	case event.Method == "CANCEL" || event.Status == "CANCELLED":
		parts = append(parts, "cancelled")
	case event.Response != "":
		parts = append(parts, "you "+strings.ToLower(string(event.Response)))
	case event.IsInvitation():
		parts = append(parts, "I to answer")
	}
	return metaRow{label: "Event", value: strings.Join(parts, " · ")}, true
}

func eventTime(event *models.CalendarEvent) string {
	if event.Start.IsZero() {
		return ""
	}
	if event.AllDay {
		return event.Start.Format("Mon 02 Jan 2006")
	}
	when := event.Start.Format("Mon 02 Jan 2006 15:04")
	if !event.End.IsZero() {
		if event.End.YearDay() == event.Start.YearDay() && event.End.Year() == event.Start.Year() {
			when += "–" + event.End.Format("15:04")
		} else {
			when += " – " + event.End.Format("Mon 02 Jan 15:04")
		}
	}
	return when
}

func outboxRow(msg *models.Message, now time.Time) metaRow {
	if msg.Meta.SendError != "" {
		return metaRow{
			label: "Outbox",
			value: "(!) sending failed: " + msg.Meta.SendError + " — retrying " + humanTime(msg.Meta.SendAt, now),
			tone:  toneWarning,
		}
	}
	return metaRow{label: "Outbox", value: "sends " + humanTime(msg.Meta.SendAt, now) + " — u cancels", tone: toneQuiet}
}

// humanTime says when something happens at the resolution a person plans by.
func humanTime(at, now time.Time) string {
	switch {
	case !at.After(now):
		return "now"
	case at.Sub(now) < time.Minute:
		return "in a moment"
	case at.YearDay() == now.YearDay() && at.Year() == now.Year():
		return "today at " + at.Format("15:04")
	case at.YearDay() == now.AddDate(0, 0, 1).YearDay():
		return "tomorrow at " + at.Format("15:04")
	default:
		return at.Format("Mon 02 Jan at 15:04")
	}
}

// cryptoRow says what OpenPGP or S/MIME protection a message carries and
// what checking it found.
func cryptoRow(status *models.CryptoStatus) (metaRow, bool) {
	if status == nil {
		return metaRow{}, false
	}
	kind := strings.ToUpper(status.Kind)
	if kind == "SMIME" {
		kind = "S/MIME"
	}
	switch {
	case status.Signed && status.SignatureValid:
		value := kind + " signed by " + status.Signer
		if status.Encrypted {
			value += " · encrypted — D decrypts"
		}
		return metaRow{label: "Crypto", value: value, tone: toneGood}, true
	case status.Signed && status.SignatureError != "" && !strings.HasPrefix(status.SignatureError, "opaque"):
		return metaRow{label: "Crypto", value: "(!) " + kind + " signature: " + status.SignatureError, tone: toneWarning}, true
	case status.Encrypted:
		return metaRow{label: "Crypto", value: kind + " encrypted — D decrypts it for reading (never stored)", tone: toneQuiet}, true
	case status.Signed:
		return metaRow{label: "Crypto", value: kind + " signed · " + status.SignatureError, tone: toneQuiet}, true
	}
	return metaRow{}, false
}
