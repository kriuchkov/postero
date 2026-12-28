// Package ical reads meeting invitations (iCalendar, RFC 5545, as carried in
// mail by iMIP, RFC 6047) and writes the attendee's reply.
//
// It is deliberately small: the first VEVENT of a calendar, the properties a
// reader shows and a reply needs. An invitation is attacker-controlled input,
// so the parser bounds its work and the writer escapes everything it echoes.
package ical

import (
	"strconv"
	"strings"
	"time"

	"github.com/kriuchkov/postero/internal/core/models"
)

// maxCalendarBytes bounds the calendar data parsed.
const maxCalendarBytes = 1 << 20

type property struct {
	name   string
	params map[string]string
	value  string
}

// Parse reads the first event of a calendar. It returns nil when there is no
// event.
func Parse(data []byte) *models.CalendarEvent {
	if len(data) > maxCalendarBytes {
		data = data[:maxCalendarBytes]
	}
	event := &models.CalendarEvent{}
	inEvent, seen := false, false
	for _, line := range unfold(string(data)) {
		prop, ok := parseLine(line)
		if !ok {
			continue
		}
		switch {
		case prop.name == "METHOD" && !inEvent:
			event.Method = strings.ToUpper(strings.TrimSpace(prop.value))
		case prop.name == "BEGIN" && strings.EqualFold(prop.value, "VEVENT"):
			if seen {
				return event
			}
			inEvent, seen = true, true
		case prop.name == "END" && strings.EqualFold(prop.value, "VEVENT"):
			inEvent = false
		case inEvent:
			applyProperty(event, prop)
		}
	}
	if !seen {
		return nil
	}
	return event
}

func applyProperty(event *models.CalendarEvent, prop property) {
	switch prop.name {
	case "UID":
		event.UID = strings.TrimSpace(prop.value)
	case "SEQUENCE":
		event.Sequence, _ = strconv.Atoi(strings.TrimSpace(prop.value))
	case "SUMMARY":
		event.Summary = unescape(prop.value)
	case "LOCATION":
		event.Location = unescape(prop.value)
	case "DESCRIPTION":
		event.Description = unescape(prop.value)
	case "STATUS":
		event.Status = strings.ToUpper(strings.TrimSpace(prop.value))
	case "DTSTART":
		event.Start, event.AllDay = parseTime(prop)
	case "DTEND":
		event.End, _ = parseTime(prop)
	case "ORGANIZER":
		event.Organizer = mailtoAddress(prop.value)
	case "ATTENDEE":
		if address := mailtoAddress(prop.value); address != "" {
			event.Attendees = append(event.Attendees, address)
		}
	}
}

// unfold joins folded lines (a line break followed by a space or tab
// continues the previous line) and splits the result into lines.
func unfold(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\n ", "")
	data = strings.ReplaceAll(data, "\n\t", "")
	return strings.Split(data, "\n")
}

func parseLine(line string) (property, bool) {
	colon := valueColon(line)
	if colon < 0 {
		return property{}, false
	}
	head, value := line[:colon], line[colon+1:]
	parts := strings.Split(head, ";")
	prop := property{name: strings.ToUpper(strings.TrimSpace(parts[0])), params: map[string]string{}, value: value}
	for _, param := range parts[1:] {
		if key, val, ok := strings.Cut(param, "="); ok {
			prop.params[strings.ToUpper(key)] = strings.Trim(val, `"`)
		}
	}
	return prop, prop.name != ""
}

// valueColon finds the colon that starts a property value, skipping colons
// inside quoted parameter values (CN="Team: Ops").
func valueColon(line string) int {
	quoted := false
	for i, r := range line {
		switch r {
		case '"':
			quoted = !quoted
		case ':':
			if !quoted {
				return i
			}
		}
	}
	return -1
}

func parseTime(prop property) (time.Time, bool) {
	value := strings.TrimSpace(prop.value)
	if strings.EqualFold(prop.params["VALUE"], "DATE") || len(value) == len("20060102") {
		parsed, err := time.ParseInLocation("20060102", value, time.Local)
		return parsed, err == nil
	}
	if strings.HasSuffix(value, "Z") {
		parsed, _ := time.Parse("20060102T150405Z", value)
		return parsed.Local(), false
	}
	location := time.Local
	if tzid := prop.params["TZID"]; tzid != "" {
		if loaded, err := time.LoadLocation(tzid); err == nil {
			location = loaded
		}
	}
	parsed, _ := time.ParseInLocation("20060102T150405", value, location)
	return parsed.Local(), false
}

func mailtoAddress(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > len("mailto:") && strings.EqualFold(value[:len("mailto:")], "mailto:") {
		value = value[len("mailto:"):]
	}
	if !strings.Contains(value, "@") || strings.ContainsAny(value, " \t<>") {
		return ""
	}
	return strings.ToLower(value)
}

func unescape(value string) string {
	return strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`).Replace(value)
}

func escape(value string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", "").Replace(value)
}

// Reply writes the iTIP REPLY an attendee sends back to the organizer (RFC
// 5546): the event's identity, the attendee and their answer. Values that
// came from the invitation are escaped or, for identifiers, stripped of line
// breaks, so an invitation cannot smuggle properties into the reply.
func Reply(event *models.CalendarEvent, attendee string, response models.CalendarResponse, now time.Time) []byte {
	stamp := now.UTC().Format("20060102T150405Z")
	lines := []string{
		"BEGIN:VCALENDAR",
		"PRODID:-//Postero//Mail//EN",
		"VERSION:2.0",
		"METHOD:REPLY",
		"BEGIN:VEVENT",
		"UID:" + identifier(event.UID),
		"SEQUENCE:" + strconv.Itoa(event.Sequence),
		"DTSTAMP:" + stamp,
	}
	if !event.Start.IsZero() {
		lines = append(lines, formatTime("DTSTART", event.Start, event.AllDay))
	}
	if !event.End.IsZero() {
		lines = append(lines, formatTime("DTEND", event.End, event.AllDay))
	}
	lines = append(lines,
		"SUMMARY:"+escape(event.Summary),
		"ORGANIZER:mailto:"+identifier(event.Organizer),
		"ATTENDEE;PARTSTAT="+string(response)+":mailto:"+identifier(attendee),
		"END:VEVENT",
		"END:VCALENDAR",
	)
	var sb strings.Builder
	for _, line := range lines {
		sb.WriteString(fold(line))
	}
	return []byte(sb.String())
}

func identifier(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
}

func formatTime(name string, t time.Time, allDay bool) string {
	if allDay {
		return name + ";VALUE=DATE:" + t.Format("20060102")
	}
	return name + ":" + t.UTC().Format("20060102T150405Z")
}

// fold wraps a content line at 75 octets, as RFC 5545 requires, without
// splitting a UTF-8 character.
func fold(line string) string {
	var sb strings.Builder
	width := 0
	for _, r := range line {
		size := len(string(r))
		if width+size > 75 {
			sb.WriteString("\r\n ")
			width = 1
		}
		sb.WriteRune(r)
		width += size
	}
	sb.WriteString("\r\n")
	return sb.String()
}
