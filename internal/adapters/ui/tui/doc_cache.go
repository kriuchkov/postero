package tui

import (
	"slices"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// docCacheSize is how many parsed messages stay at hand: enough to walk up
// and down a screen of the list without parsing any of them twice.
const docCacheSize = 32

// docCache keeps the documents parsed last, so stepping back to a message
// neither parses its HTML again nor runs an external filter again. Documents
// are never changed once parsed, so one is shared by everything that shows
// it. Only stored mail goes in: decrypted text is parsed past the cache
// (parseDocument), since it may not outlive the message being on screen.
type docCache struct {
	entries []docCacheEntry // the one used last is at the end
}

// docCacheEntry is a parsed message with the source it was parsed from: a
// reload that brings a changed body misses.
type docCacheEntry struct {
	id, subject, html, body string
	doc                     *maildoc.Document
}

func (e docCacheEntry) of(msg *models.Message) bool {
	return e.id == msg.ID && e.subject == msg.Subject && e.html == msg.HTML && e.body == msg.Body
}

// get returns the document parsed from msg as it is now, or nil.
func (c *docCache) get(msg *models.Message) *maildoc.Document {
	if c == nil {
		return nil
	}
	index := slices.IndexFunc(c.entries, func(e docCacheEntry) bool { return e.of(msg) })
	if index < 0 {
		return nil
	}
	entry := c.entries[index]
	c.entries = append(slices.Delete(c.entries, index, index+1), entry)
	return entry.doc
}

// put keeps doc as what msg parses to, in place of an older version of the
// message, and lets the document used longest ago go.
func (c *docCache) put(msg *models.Message, doc *maildoc.Document) {
	if c == nil || msg.ID == "" {
		return
	}
	c.entries = slices.DeleteFunc(c.entries, func(e docCacheEntry) bool { return e.id == msg.ID })
	if len(c.entries) >= docCacheSize {
		c.entries = slices.Delete(c.entries, 0, len(c.entries)-docCacheSize+1)
	}
	c.entries = append(c.entries, docCacheEntry{id: msg.ID, subject: msg.Subject, html: msg.HTML, body: msg.Body, doc: doc})
}
