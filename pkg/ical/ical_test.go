package ical

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

const invitation = "BEGIN:VCALENDAR\r\n" +
	"METHOD:REQUEST\r\n" +
	"BEGIN:VEVENT\r\n" +
	"UID:evt-42@calendar.example\r\n" +
	"SEQUENCE:2\r\n" +
	"SUMMARY:Quarterly planning\\, part 2\r\n" +
	"LOCATION:Room \"Neva\"\\; floor 3\r\n" +
	"DESCRIPTION:Agenda:\\nbudget\r\n" +
	" and hiring\r\n" +
	"DTSTART;TZID=Europe/Moscow:20260925T100000\r\n" +
	"DTEND;TZID=Europe/Moscow:20260925T113000\r\n" +
	"ORGANIZER;CN=\"Ivan: Ops\":mailto:Ivan@Example.com\r\n" +
	"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:me@example.com\r\n" +
	"END:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:second\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func TestParseInvitation(t *testing.T) {
	t.Parallel()
	event := Parse([]byte(invitation))
	require.NotNil(t, event)
	assert.Equal(t, "REQUEST", event.Method)
	assert.Equal(t, "evt-42@calendar.example", event.UID)
	assert.Equal(t, 2, event.Sequence)
	assert.Equal(t, "Quarterly planning, part 2", event.Summary)
	assert.Equal(t, `Room "Neva"; floor 3`, event.Location)
	assert.Equal(t, "Agenda:\nbudgetand hiring", event.Description, "folded lines are joined")
	moscow, _ := time.LoadLocation("Europe/Moscow")
	assert.True(t, event.Start.Equal(time.Date(2026, 9, 25, 10, 0, 0, 0, moscow)))
	assert.Equal(t, 90*time.Minute, event.End.Sub(event.Start))
	assert.Equal(t, "ivan@example.com", event.Organizer, "a colon inside a quoted parameter is not the value")
	assert.Equal(t, []string{"me@example.com"}, event.Attendees)
	assert.True(t, event.IsInvitation())
}

func TestParseAllDayAndMissing(t *testing.T) {
	t.Parallel()
	event := Parse([]byte("BEGIN:VEVENT\nUID:x\nDTSTART;VALUE=DATE:20261001\nEND:VEVENT\n"))
	require.NotNil(t, event)
	assert.True(t, event.AllDay)
	assert.Equal(t, 1, event.Start.Day())
	assert.Nil(t, Parse([]byte("BEGIN:VCALENDAR\nEND:VCALENDAR\n")))
}

func TestReplyEscapesWhatTheInvitationSaid(t *testing.T) {
	t.Parallel()
	event := &models.CalendarEvent{
		UID:       "evt-1\r\nATTENDEE;PARTSTAT=ACCEPTED:mailto:victim@example.com",
		Sequence:  3,
		Summary:   "Plan; review, and\nmore",
		Organizer: "ivan@example.com",
		Start:     time.Date(2026, 9, 25, 7, 0, 0, 0, time.UTC),
	}
	reply := string(Reply(event, "me@example.com", models.CalendarDecline, time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)))

	assert.Contains(t, reply, "METHOD:REPLY\r\n")
	assert.Contains(t, reply, "SEQUENCE:3\r\n")
	assert.Contains(t, reply, "DTSTART:20260925T070000Z\r\n")
	assert.Contains(t, reply, "SUMMARY:Plan\\; review\\, and\\nmore\r\n")
	assert.Contains(t, reply, "ATTENDEE;PARTSTAT=DECLINED:mailto:me@example.com\r\n")
	properties := 0
	for line := range strings.SplitSeq(reply, "\r\n") {
		if strings.HasPrefix(line, "ATTENDEE") {
			properties++
		}
	}
	assert.Equal(t, 1, properties, "an identifier cannot smuggle a second property in")
	for line := range strings.SplitSeq(strings.TrimSuffix(reply, "\r\n"), "\r\n") {
		assert.LessOrEqual(t, len(line), 75, "content lines are folded")
	}
	// The reply reads back as the same event.
	parsed := Parse([]byte(reply))
	require.NotNil(t, parsed)
	assert.Equal(t, "REPLY", parsed.Method)
	assert.Equal(t, "Plan; review, and\nmore", parsed.Summary)
}
