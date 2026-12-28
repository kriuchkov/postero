package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/kriuchkov/postero/internal/core/models"
)

// Chrome glyphs: drawn by the TUI itself, never taken from mail content. Each
// measures one cell. They are never passed through sanitizeCellText,
// truncateText or emojiText (which rewrite ★ ✓ ⚠ in message text) and never
// followed by VS16 (U+FE0F), so terminals keep their text presentation.
const (
	glyphUnread      = "●"
	glyphStar        = "★"
	glyphAnswered    = "↩"
	glyphForwarded   = "↪"
	glyphSnoozed     = "⧗"
	glyphOutbox      = "⇡"
	glyphDraft       = "✎"
	glyphWaiting     = "◆"
	glyphWarn        = "⚠"
	glyphCheck       = "✓"
	glyphCross       = "✗"
	glyphPrompt      = "❯"
	glyphBar         = "▌"
	glyphMore        = "⋯"
	glyphDropDown    = "▾"
	glyphThreadOther = "○"
	glyphRuleThick   = "━"
	glyphRuleThin    = "─"
	glyphFrameV      = "│"
	glyphCornerTL    = "╭"
	glyphCornerTR    = "╮"
	glyphCornerBL    = "╰"
	glyphCornerBR    = "╯"
	glyphDot         = "·"
	glyphDash        = "—"
	glyphQuoteFold   = "▸"
	glyphArrow       = "→"
	glyphRailFirst   = "┌"
	glyphRailMiddle  = "├"
	glyphRailLast    = "└"
)

// chromeGlyphs is every chrome glyph, as one string. The width scan
// (realdata_scan_test.go) counts these runes as one cell.
const chromeGlyphs = glyphUnread + glyphStar + glyphAnswered + glyphForwarded + glyphSnoozed + glyphOutbox +
	glyphDraft + glyphWaiting + glyphWarn + glyphCheck + glyphCross + glyphPrompt + glyphBar + glyphMore +
	glyphDropDown + glyphThreadOther + glyphRuleThick + glyphRuleThin + glyphFrameV + glyphCornerTL +
	glyphCornerTR + glyphCornerBL + glyphCornerBR + glyphDot + glyphDash + glyphQuoteFold + glyphArrow +
	glyphRailFirst + glyphRailMiddle + glyphRailLast

// isChromeGlyph reports whether r is one of the TUI's own one-cell glyphs.
func isChromeGlyph(r rune) bool {
	return strings.ContainsRune(chromeGlyphs, r)
}

// rowGlyph is the one glyph a list row shows for a message, with its colour.
// The first match wins: ⚠ ◆ ⇡ ⧗ ✎ ★ ● ↩ ✓. A star outranks the unread dot:
// it is set by hand, and an unread row still says so in bold. A folder's own
// state is not repeated inside it (no ⚠ in Spam, ⇡ in Outbox, ⧗ in Snoozed,
// ✎ in Drafts).
// It returns "" for a message with nothing to show.
func rowGlyph(m Model, msg *models.Message) (string, lipgloss.TerminalColor) {
	p := m.styles.Palette
	if msg == nil {
		return "", p.Text
	}
	folder := m.currentFolder()
	crypto := msg.Meta.Crypto
	switch {
	case folder != "Spam" && (msg.IsSpam || signatureBroken(crypto)):
		return glyphWarn, p.Danger
	case invitationAwaitingAnswer(msg.Meta.Calendar):
		return glyphWaiting, p.Highlight
	case folder != "Outbox" && models.HasLabel(msg.Labels, models.OutboxLabel):
		return glyphOutbox, p.Snooze
	case folder != "Snoozed" && models.HasLabel(msg.Labels, models.SnoozedLabel) && !msg.Meta.SnoozedUntil.IsZero():
		return glyphSnoozed, p.Snooze
	case folder != "Drafts" && msg.IsDraft:
		return glyphDraft, p.SubText
	case msg.IsStarred:
		return glyphStar, p.Highlight
	case !msg.IsRead && !msg.IsDraft:
		return glyphUnread, p.Primary
	case msg.Flags.Answered:
		return glyphAnswered, p.SubText
	case crypto != nil && crypto.Signed && crypto.SignatureValid:
		return glyphCheck, p.OK
	}
	return "", p.Text
}

// signatureBroken reports a signature that was checked and failed. An
// "opaque" error means it could not be checked, which is not a warning.
func signatureBroken(status *models.CryptoStatus) bool {
	return status != nil && status.Signed && !status.SignatureValid &&
		status.SignatureError != "" && !strings.HasPrefix(status.SignatureError, "opaque")
}

// invitationAwaitingAnswer reports a calendar invitation nobody answered yet.
func invitationAwaitingAnswer(event *models.CalendarEvent) bool {
	return event.IsInvitation() && event.Response == "" && event.Status != "CANCELLED"
}
