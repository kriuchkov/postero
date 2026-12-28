// Package when reads the times people type when they snooze a message or
// schedule one: "2h", "tomorrow", "mon 9:00", "15:30", "2026-10-01 10:00".
// Russian day words work too ("завтра", "пн").
package when

import (
	"strconv"
	"strings"
	"time"

	"github.com/go-faster/errors"
)

// defaultHour is when a day without a time starts: the morning, when mail is
// read.
const defaultHour = 9

// Parse reads a time relative to now. The result is always in the future.
func Parse(input string, now time.Time) (time.Time, error) {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(input)))
	if len(fields) == 0 {
		return time.Time{}, errors.New("say when: e.g. 2h, tomorrow, mon 9:00, 15:30")
	}
	if len(fields) == 1 {
		if d, ok := parseDuration(fields[0]); ok {
			return now.Add(d), nil
		}
	}

	day, ok := parseDay(fields[0], now)
	rest := fields[1:]
	if !ok {
		day, rest = dateOnly(now), fields
	}
	hour, minute := defaultHour, 0
	if len(rest) > 0 {
		var err error
		if hour, minute, err = parseClock(strings.Join(rest, "")); err != nil {
			return time.Time{}, err
		}
	}
	at := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, now.Location())
	if !at.After(now) {
		if ok {
			return time.Time{}, errors.Errorf("%s is in the past", at.Format("Mon 02 Jan 15:04"))
		}
		at = at.AddDate(0, 0, 1) // a bare time that has passed means tomorrow
	}
	return at, nil
}

func parseDuration(value string) (time.Duration, bool) {
	units := map[string]time.Duration{
		"m": time.Minute, "min": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
		"м": time.Minute, "мин": time.Minute, "ч": time.Hour, "д": 24 * time.Hour, "н": 7 * 24 * time.Hour,
	}
	digits := strings.TrimRightFunc(value, func(r rune) bool { return r < '0' || r > '9' })
	unit, ok := units[strings.TrimPrefix(value, digits)]
	count, err := strconv.Atoi(digits)
	if !ok || err != nil || count <= 0 || count > 10_000 {
		return 0, false
	}
	return time.Duration(count) * unit, true
}

// parseDay reads a day word or date.
func parseDay(field string, now time.Time) (time.Time, bool) {
	today := dateOnly(now)
	switch field {
	case "today", "сегодня":
		return today, true
	case "tomorrow", "завтра":
		return today.AddDate(0, 0, 1), true
	}
	if weekday, ok := weekdays()[field]; ok {
		ahead := (int(weekday) - int(now.Weekday()) + 7) % 7
		if ahead == 0 {
			ahead = 7 // "mon" said on a Monday means next Monday
		}
		return today.AddDate(0, 0, ahead), true
	}
	for _, layout := range []string{"2006-01-02", "02.01.2006", "02.01"} {
		if parsed, err := time.ParseInLocation(layout, field, now.Location()); err == nil {
			if layout == "02.01" {
				parsed = time.Date(now.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, now.Location())
				if parsed.Before(today) {
					parsed = parsed.AddDate(1, 0, 0)
				}
			}
			return parsed, true
		}
	}
	return time.Time{}, false
}

func weekdays() map[string]time.Weekday {
	return map[string]time.Weekday{
		"mon": time.Monday, "monday": time.Monday, "пн": time.Monday, "понедельник": time.Monday,
		"tue": time.Tuesday, "tuesday": time.Tuesday, "вт": time.Tuesday, "вторник": time.Tuesday,
		"wed": time.Wednesday, "wednesday": time.Wednesday, "ср": time.Wednesday, "среда": time.Wednesday,
		"thu": time.Thursday, "thursday": time.Thursday, "чт": time.Thursday, "четверг": time.Thursday,
		"fri": time.Friday, "friday": time.Friday, "пт": time.Friday, "пятница": time.Friday,
		"sat": time.Saturday, "saturday": time.Saturday, "сб": time.Saturday, "суббота": time.Saturday,
		"sun": time.Sunday, "sunday": time.Sunday, "вс": time.Sunday, "воскресенье": time.Sunday,
	}
}

func parseClock(value string) (int, int, error) {
	value = strings.TrimPrefix(strings.TrimPrefix(value, "at"), "в")
	hourText, minuteText, hasMinutes := strings.Cut(value, ":")
	hour, err := strconv.Atoi(hourText)
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, errors.Errorf("%q is not a time of day", value)
	}
	minute := 0
	if hasMinutes {
		if minute, err = strconv.Atoi(minuteText); err != nil || minute < 0 || minute > 59 {
			return 0, 0, errors.Errorf("%q is not a time of day", value)
		}
	}
	return hour, minute, nil
}

func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// Preset is a snooze choice offered without typing.
type Preset struct {
	Label string
	At    time.Time
}

// Presets offers later today, tomorrow morning, the weekend and next week.
func Presets(now time.Time) []Preset {
	today := dateOnly(now)
	morning := func(day time.Time) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), defaultHour, 0, 0, 0, now.Location())
	}
	saturday := today.AddDate(0, 0, (int(time.Saturday)-int(now.Weekday())+7)%7)
	if !morning(saturday).After(now) {
		saturday = saturday.AddDate(0, 0, 7)
	}
	monday := today.AddDate(0, 0, (int(time.Monday)-int(now.Weekday())+7)%7)
	if !morning(monday).After(now) {
		monday = monday.AddDate(0, 0, 7)
	}
	return []Preset{
		{Label: "Later today", At: now.Add(3 * time.Hour).Truncate(time.Minute)},
		{Label: "Tomorrow morning", At: morning(today.AddDate(0, 0, 1))},
		{Label: "This weekend", At: morning(saturday)},
		{Label: "Next week", At: morning(monday)},
	}
}
