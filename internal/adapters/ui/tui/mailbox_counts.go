package tui

import "github.com/kriuchkov/postero/internal/core/models"

// folderCount is a folder's total: the store-side count when it is
// known, otherwise the loaded messages in that folder. No tab shows it (the
// ruler shows the active tab's totals); it stays for a later Outbox badge.
func folderCount(m Model, mailbox string) int {
	// Store-side totals when we have them: counting loaded messages reports
	// only what the paged list has fetched so far.
	if count, ok := m.mailboxCounts.folders[mailbox]; ok {
		return count
	}
	count := 0
	for _, msg := range m.allMessages {
		if msg == nil {
			continue
		}
		if folderHasMessage(msg, mailbox) {
			count++
		}
	}
	return count
}

// folderHasMessage reports whether a loaded message counts towards a
// folder. It is the fallback used until the store-side counts arrive, so it
// asks the domain the same question the counting query asks.
func folderHasMessage(msg *models.Message, mailbox string) bool {
	box, ok := models.ParseMailbox(mailbox)
	if !ok {
		return false
	}
	return box.Contains(msg)
}
