package models

import "time"

// Labels of the local-only mailboxes.
const (
	// OutboxLabel marks mail queued to be sent.
	OutboxLabel = "outbox"
	// SnoozedLabel marks mail hidden from the inbox until Meta.SnoozedUntil.
	SnoozedLabel = "snoozed"
)

// OutboxReport says what one pass over the outbox did.
type OutboxReport struct {
	Sent   int
	Failed int
	// LastError is the most recent failure, for the status line.
	LastError string
}

// NextSendAttempt is when a message that has failed attempts times should be
// tried again: after a minute, five, fifteen, then every hour.
func NextSendAttempt(now time.Time, attempts int) time.Time {
	return now.Add(retryDelay(attempts))
}

func retryDelay(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return time.Minute
	case attempts == 2:
		return 5 * time.Minute
	case attempts == 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

// AddressUse is one message's addresses, as far as completing recipients
// cares: who wrote it, who it went to, and whether the user sent it.
type AddressUse struct {
	From       string
	Recipients []string
	Sent       bool
}
