package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// maxThreadMessages bounds how much of a conversation the reader lays out.
const maxThreadMessages = 50

// threadMessages loads the conversation a message belongs to, oldest first.
// Trashed messages stay out of it, as they do out of every other view.
func (m Model) threadMessages(msg *models.Message) []*models.Message {
	if m.service == nil || msg == nil || strings.TrimSpace(msg.ThreadID) == "" {
		return nil
	}
	notDeleted := false
	thread, err := m.service.SearchMessages(context.Background(), models.SearchCriteria{
		ThreadID:  msg.ThreadID,
		AccountID: msg.AccountID,
		IsDeleted: &notDeleted,
		Limit:     maxThreadMessages,
	})
	if err != nil {
		return nil
	}
	slices.SortStableFunc(thread, func(a, b *models.Message) int { return a.Date.Compare(b.Date) })
	return thread
}

// threadSize counts the messages of a conversation without loading them.
func (m Model) threadSize(msg *models.Message) int {
	if m.service == nil || msg == nil || strings.TrimSpace(msg.ThreadID) == "" {
		return 0
	}
	notDeleted := false
	count, err := m.service.CountMessages(context.Background(), models.SearchCriteria{
		ThreadID:  msg.ThreadID,
		AccountID: msg.AccountID,
		IsDeleted: &notDeleted,
	})
	if err != nil {
		return 0
	}
	return count
}

// threadDocument lays a whole conversation out as one document: each message
// under a "sender · date" line, without the quote of earlier mail it ends
// with — those messages are already on screen above it.
func (m Model) threadDocument(thread []*models.Message, currentID string) *maildoc.Document {
	doc := &maildoc.Document{}
	for i, msg := range thread {
		marker := ""
		if msg.ID == currentID {
			marker = "› "
		}
		header := maildoc.Block{
			Kind:        maildoc.BlockParagraph,
			SpaceBefore: i > 0,
			Inlines: []maildoc.Inline{
				{Kind: maildoc.InlineText, Text: marker + senderName(msg.From), Style: maildoc.Bold},
				{Kind: maildoc.InlineText, Text: " · " + msg.Date.Format("Mon, 02 Jan 2006 15:04"), Style: maildoc.Muted},
			},
		}
		if i > 0 {
			doc.Blocks = append(doc.Blocks, maildoc.Block{Kind: maildoc.BlockRule, SpaceBefore: true})
		}
		doc.Blocks = append(doc.Blocks, header)

		body := m.getFilteredDocument(msg).WithoutQuotedTail()
		for j, block := range body.Blocks {
			block.SpaceBefore = block.SpaceBefore && j > 0
			doc.Blocks = append(doc.Blocks, block)
		}
		addStats(&doc.Stats, body.Stats)
	}
	return doc
}

func addStats(total *maildoc.Stats, more maildoc.Stats) {
	total.HiddenElements += more.HiddenElements
	total.RemoteImages += more.RemoteImages
	total.EmbeddedImages += more.EmbeddedImages
	total.TrackingPixels += more.TrackingPixels
	total.Truncated = total.Truncated || more.Truncated
}

// threadNotice tells the reader a message is one of several, and how to see
// them all.
func threadNotice(count int) maildoc.Block {
	return maildoc.Block{
		Kind: maildoc.BlockParagraph,
		Inlines: []maildoc.Inline{{
			Kind:  maildoc.InlineText,
			Text:  "Part of a conversation of " + strconv.Itoa(count) + " messages — t shows it all",
			Style: maildoc.Muted,
		}},
	}
}

// senderName is the display name of an address, or the address itself.
func senderName(from string) string {
	from = strings.TrimSpace(from)
	if name, _, ok := strings.Cut(from, "<"); ok && strings.TrimSpace(name) != "" {
		return strings.Trim(strings.TrimSpace(name), `"`)
	}
	return strings.Trim(from, "<>")
}
