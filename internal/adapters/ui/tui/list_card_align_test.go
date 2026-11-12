package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// TestCardRowsShareLeftGutterInAllStates guards the "лишние отступы"
// regression: in every cursor state and read/unread combination, each column
// (sender, subject, files, account, date) starts at the same cell, so the
// rows read as one table.
func TestCardRowsShareLeftGutterInAllStates(t *testing.T) {
	m := testModel()
	m.now = func() time.Time { return time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC) }

	modes := map[string]listCursorMode{
		"active": listCursorActive,
		"visual": listCursorVisual,
		"none":   listCursorNone,
	}
	for _, width := range []int{160, 110, 80, 50} {
		cols := listRowColumns(m, width)
		want := map[string]int{"SENDERTOKEN": rowLead, "SUBJECTTOKEN": rowLead + cols.from}
		if cols.files > 0 {
			want["pdf"] = rowLead + cols.from + cols.subject + 2
		}
		if cols.account > 0 {
			want["work"] = rowLead + cols.from + cols.subject + cols.files + 2
		}
		if cols.date > 0 {
			want["09:00"] = width - 1 - len("09:00")
		}
		for name, mode := range modes {
			for _, read := range []bool{true, false} {
				msg := &models.Message{
					ID:          "align-1",
					AccountID:   "work",
					From:        "SENDERTOKEN <s@example.com>",
					Subject:     "SUBJECTTOKEN",
					Body:        "PREVIEWTOKEN body text",
					Labels:      []string{"inbox"},
					Attachments: []*models.Attachment{{Filename: "a.pdf"}},
					Date:        time.Date(2026, 7, 31, 9, 0, 0, 0, time.UTC),
					IsRead:      read,
				}
				line := ansi.Strip(renderMessageRow(m, msg, cols, mode))
				where := name + "/read=" + boolLabel(read)
				require.Equalf(t, width, lipgloss.Width(line), "%s at %d: the row fills the width", where, width)
				for token, col := range want {
					before, _, found := strings.Cut(line, token)
					require.Truef(t, found, "%s at %d: %s not rendered in %q", where, width, token, line)
					assert.Equalf(t, col, lipgloss.Width(before), "%s at %d: %s starts at col %d", where, width, token, col)
				}
			}
		}
	}
}

func boolLabel(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
