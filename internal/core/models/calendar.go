package models

import "time"

// CalendarEvent is a meeting invitation (or update, or cancellation) carried
// by a message as a text/calendar part (iMIP, RFC 6047).
type CalendarEvent struct {
	// Method is the iTIP method: REQUEST (an invitation), CANCEL, REPLY, ...
	Method      string    `json:"method,omitempty"`
	UID         string    `json:"uid,omitempty"`
	Sequence    int       `json:"sequence,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	Location    string    `json:"location,omitempty"`
	Description string    `json:"description,omitempty"`
	Start       time.Time `json:"start,omitzero"`
	End         time.Time `json:"end,omitzero"`
	AllDay      bool      `json:"all_day,omitempty"`
	// Organizer and Attendees are e-mail addresses.
	Organizer string   `json:"organizer,omitempty"`
	Attendees []string `json:"attendees,omitempty"`
	Status    string   `json:"status,omitempty"`
	// Response is the answer the user sent (local state).
	Response CalendarResponse `json:"response,omitempty"`
}

// IsInvitation reports whether the event asks for an answer.
func (e *CalendarEvent) IsInvitation() bool {
	return e != nil && e.Method == "REQUEST" && e.UID != "" && e.Organizer != ""
}

// CalendarResponse is an attendee's answer to an invitation.
type CalendarResponse string

const (
	CalendarAccept    CalendarResponse = "ACCEPTED"
	CalendarDecline   CalendarResponse = "DECLINED"
	CalendarTentative CalendarResponse = "TENTATIVE"
)
