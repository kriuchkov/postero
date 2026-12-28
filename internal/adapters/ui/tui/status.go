package tui

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// statusKind is what a status message reports, which decides its glyph and
// colour: plain information, a completed action, an error, or something still
// in flight (a send inside its undo window).
type statusKind int

const (
	statusKindInfo statusKind = iota
	statusKindOK
	statusKindError
	statusKindPending
)

// setStatus shows an informational message.
func (m *Model) setStatus(message string) {
	m.setStatusKind(statusKindInfo, message)
}

// setOK shows that an action completed (archived, sent, saved, synced…).
func (m *Model) setOK(message string) {
	m.setStatusKind(statusKindOK, message)
}

// setPending shows something still in flight, such as a send that can be
// undone.
func (m *Model) setPending(message string) {
	m.setStatusKind(statusKindPending, message)
}

func (m *Model) setError(message string) {
	m.setStatusKind(statusKindError, message)
}

// setRetryError shows an error that ctrl+r retries (a failed sync); the
// status slot adds ` · ctrl+r retry`.
func (m *Model) setRetryError(message string) {
	m.setStatusKind(statusKindError, message)
	m.statusRetry = true
}

func (m *Model) clearStatus() {
	m.setStatusKind(statusKindInfo, "")
}

// setStatusKind replaces the status. A new status is never tied to an undo
// window; armUndoBatch ties the current one after it is set.
func (m *Model) setStatusKind(kind statusKind, message string) {
	m.statusMessage = message
	m.statusKind = kind
	m.statusError = kind == statusKindError
	m.statusUndoToken = 0
	m.statusRetry = false
	m.statusSetAt = m.clock()
}

// How long a status stands before the next key press clears it: a status
// takes the room of every key but enter and ?, so it must not stay there.
const (
	statusLifetime      = 5 * time.Second
	statusErrorLifetime = 10 * time.Second
)

// statusStale reports a status the next key press clears: one that has
// been on screen its lifetime and still says something only for reading.
// A status tied to `u undo` or `ctrl+r retry`, a send in flight and the
// compose discard warning stay until what they offer is over.
func (m Model) statusStale(now time.Time) bool {
	if m.statusMessage == "" || m.statusSetAt.IsZero() || m.statusUndoToken != 0 || m.statusRetry ||
		m.statusKind == statusKindPending || m.composeDiscardArmed {
		return false
	}
	lifetime := statusLifetime
	if m.statusKind == statusKindError {
		lifetime = statusErrorLifetime
	}
	return now.Sub(m.statusSetAt) >= lifetime
}

// undoTails are the endings that kept status strings (D8) use to offer undo.
// The slot draws its own ` · u undo`, so it drops them to say it once.
var undoTails = []string{". Press u to undo", " — u undoes", " — u to undo"}

func withoutUndoTail(message string) string {
	for _, tail := range undoTails {
		if trimmed, ok := strings.CutSuffix(message, tail); ok {
			return trimmed
		}
	}
	return message
}

// statusSuffixes are the hints after the status (spec-main §2.12):
// ` · ctrl+r retry` for a retryable error, ` · u undo` while an undo window is
// open, ` · . repeat` while `.` would repeat the last action (not beside an
// error).
func statusSuffixes(m Model) []string {
	p := m.styles.Palette
	text := lipgloss.NewStyle().Foreground(p.Text)
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	var parts []string
	hint := func(key, action string) {
		parts = append(parts, text.Render(" · "), muted.Render(key), text.Render(" "+action))
	}
	if m.statusKind == statusKindError && m.statusRetry && m.statusMessage != "" {
		hint("ctrl+r", "retry")
	}
	if m.undoOffered() {
		hint("u", "undo")
	}
	browsing := m.state == stateList || m.state == stateContent
	// Next to an error, `. repeat` would read as "repeat what failed"; it
	// returns with the next status.
	failed := m.statusKind == statusKindError && m.statusMessage != ""
	if m.lastAction != repeatableActionNone && browsing && !failed && m.listCursor >= 0 && m.listCursor < len(m.messages) {
		hint(".", "repeat")
	}
	return parts
}

// undoOffered reports whether `u` undoes something right now.
func (m Model) undoOffered() bool {
	return m.pendingUndo != nil || m.pendingSend != nil
}

// renderStatusSlot draws the status for the right end of the key line, at
// most maxW cells wide: a busy spinner, the current message with its kind's
// glyph, or the idle sync stamp, followed by the undo hint while an undo
// window is open. It returns "" when there is nothing to show.
func renderStatusSlot(m Model, maxW int, wt tier) string {
	if maxW <= 0 {
		return ""
	}
	p := m.styles.Palette
	muted := lipgloss.NewStyle().Foreground(p.SubText)

	var parts []string
	switch {
	case m.statusMessage != "":
		// A busy operation that announced itself (`Generating AI reply…`,
		// `Syncing accounts...`) keeps the spinner in front of its message.
		if m.statusKind == statusKindInfo && m.busyLabel() != "" {
			// The busy label is muted, like the bare label below.
			parts = append(parts, busySpinner(m), muted.Render(" "+m.statusMessage))
		} else {
			parts = append(parts, statusMessageSegments(m)...)
		}
		parts = append(parts, statusSuffixes(m)...)
	case m.busyLabel() != "":
		parts = append(parts, busySpinner(m), muted.Render(" "+m.busyLabel()))
	case !m.lastSyncAt.IsZero() && wt != tierNarrow && wt != tierTiny:
		stamp := m.lastSyncAt.Format("15:04")
		if wt == tierWide {
			stamp = "synced " + stamp
		}
		parts = append(parts, lipgloss.NewStyle().Foreground(p.OK).Render(glyphCheck), muted.Render(" "+stamp))
		parts = append(parts, statusSuffixes(m)...)
	default:
		// Nothing to report, but `u` or `.` still works: show the hints
		// alone, without the leading ` · `.
		if suffixes := statusSuffixes(m); len(suffixes) > 1 {
			parts = append(parts, suffixes[1:]...)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	slot := strings.Join(parts, "") + " "
	if lipgloss.Width(slot) > maxW {
		return ansi.Truncate(slot, maxW, "…")
	}
	return slot
}

// busySpinner is the current spinner frame in accent: the AI's own frame
// while it generates, otherwise the loading frame.
func busySpinner(m Model) string {
	frame := m.loadingFrame
	if m.aiGenerating {
		frame = m.aiLoadingFrame
	}
	return lipgloss.NewStyle().Foreground(m.styles.Palette.Highlight).Render(loadingFrames[frame%len(loadingFrames)])
}

// statusMessageSegments is the status message with its kind's glyph. While
// the slot offers ` · u undo`, the message's own undo tail is left out.
func statusMessageSegments(m Model) []string {
	p := m.styles.Palette
	text := lipgloss.NewStyle().Foreground(p.Text)
	message := m.statusMessage
	if m.undoOffered() {
		message = withoutUndoTail(message)
	}
	switch m.statusKind {
	case statusKindOK:
		return []string{lipgloss.NewStyle().Foreground(p.OK).Render(glyphCheck), text.Render(" " + message)}
	case statusKindError:
		return []string{lipgloss.NewStyle().Foreground(p.Danger).Render(glyphCross + " " + message)}
	case statusKindPending:
		return []string{lipgloss.NewStyle().Foreground(p.Snooze).Render(glyphOutbox), text.Render(" " + message)}
	case statusKindInfo:
	}
	return []string{text.Render(message)}
}

// busyLabel names what is running in the background, or "".
func (m Model) busyLabel() string {
	switch {
	case m.aiGenerating:
		label := strings.TrimSpace(m.aiLoadingLabel)
		if label == "" {
			label = "AI draft"
		}
		return label
	case m.syncing:
		return "syncing"
	case m.messagesLoading && m.fetchOffset > 0:
		return "loading more"
	case m.messagesLoading:
		return "loading"
	}
	return ""
}
