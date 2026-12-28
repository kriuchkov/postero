package when

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testNow is Wednesday, 24 Sep 2026, 10:30.
func testNow() time.Time { return time.Date(2026, 9, 24, 10, 30, 0, 0, time.UTC) }

func TestParse(t *testing.T) {
	t.Parallel()
	now := testNow()
	cases := map[string]time.Time{
		"2h":               now.Add(2 * time.Hour),
		"30m":              now.Add(30 * time.Minute),
		"3d":               now.Add(72 * time.Hour),
		"2ч":               now.Add(2 * time.Hour),
		"tomorrow":         time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC),
		"tomorrow 14:00":   time.Date(2026, 9, 25, 14, 0, 0, 0, time.UTC),
		"завтра 8:15":      time.Date(2026, 9, 25, 8, 15, 0, 0, time.UTC),
		"fri":              time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC),
		"wed":              time.Date(2026, 9, 30, 9, 0, 0, 0, time.UTC),
		"пн 10":            time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC),
		"15:30":            time.Date(2026, 9, 24, 15, 30, 0, 0, time.UTC),
		"9:00":             time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC),
		"2026-10-01 18:00": time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC),
		"01.10":            time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
	}
	for input, want := range cases {
		got, err := Parse(input, now)
		require.NoErrorf(t, err, input)
		assert.Truef(t, want.Equal(got), "%q: want %s, got %s", input, want, got)
	}
	for _, bad := range []string{"", "someday", "25:00", "2026-01-01", "today 8:00", "-5h"} {
		_, err := Parse(bad, now)
		assert.Errorf(t, err, "%q must be rejected", bad)
	}
}

func TestPresetsAreInTheFuture(t *testing.T) {
	t.Parallel()
	now := testNow()
	for _, preset := range Presets(now) {
		assert.Truef(t, preset.At.After(now), "%s", preset.Label)
	}
	saturdayMorning := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	assert.True(
		t,
		Presets(saturdayMorning)[2].At.Equal(time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)),
		"on Saturday morning the weekend preset is next Saturday",
	)
}
