package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/pkg/maildoc"
)

// A reply usually ends with the whole conversation before it, quoted. R folds
// that tail away under a notice line, so the reply is what is read; Q shows
// it, and it folds again when R is left. The conversation view (t) already
// drops every message's quote, and D shows the message as it is.

// quotedTail is doc without the quote of earlier mail it ends with, and how
// many lines that quote takes at width. The lines are 0 when there is no
// such quote, in the conversation view, and outside R.
func (m Model) quotedTail(doc *maildoc.Document, width int) (*maildoc.Document, int) {
	if doc == nil || m.state != stateContent || m.threadView || len(doc.Blocks) < 2 ||
		doc.Blocks[len(doc.Blocks)-1].Kind != maildoc.BlockQuote {
		return doc, 0
	}
	folded := doc.WithoutQuotedTail()
	if len(folded.Blocks) == 0 {
		// Nothing but a quote: folding it would leave nothing to read.
		return doc, 0
	}
	// The quote blocks folded away (the "… wrote:" line above them is not
	// counted), as many lines as they take at width.
	var quotes []maildoc.Block
	for _, block := range doc.Blocks[len(folded.Blocks):] {
		if block.Kind == maildoc.BlockQuote {
			quotes = append(quotes, block)
		}
	}
	lines := 0
	view := renderReaderDocument(&maildoc.Document{Blocks: quotes}, width, m.expandURLs, readerOpts{})
	for line := range strings.SplitSeq(view.body, "\n") {
		if strings.Trim(ansi.Strip(line), " >") != "" {
			lines++
		}
	}
	if lines == 0 {
		return doc, 0
	}
	return folded, lines
}

// toggleQuote is Q in R: the folded quote is shown, or the shown one folded,
// with the view kept where it was.
func (m *Model) toggleQuote() {
	id := m.currentMessageID()
	switch {
	case m.readerQuoteLines == 0:
		m.setStatus("No quoted text to fold")
		return
	case m.quoteShownFor == id:
		m.quoteShownFor = ""
		m.syncContentViewport(false)
		m.setStatus("Quote folded")
	default:
		m.quoteShownFor = id
		m.syncContentViewport(false)
		m.setStatus("Quote shown")
	}
}
