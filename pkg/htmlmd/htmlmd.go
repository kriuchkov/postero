// Package htmlmd converts email HTML into readable Markdown-ish plain text.
//
// It is intentionally lossy: it keeps the important content (text, headings,
// links, lists, quotes) and drops presentation. The parsing and filtering live
// in pkg/maildoc; this package is the text view of that document, for callers
// that want a string (reply quoting, the AI digest).
package htmlmd

import (
	"strings"

	"github.com/kriuchkov/postero/pkg/maildoc"
)

// LooksLikeHTML reports whether s appears to contain an HTML document/fragment.
func LooksLikeHTML(s string) bool {
	l := strings.ToLower(s)
	for _, marker := range []string{"<!doctype html", "<html", "<body", "<div", "<table", "<p>", "<p ", "<br"} {
		if strings.Contains(l, marker) {
			return true
		}
	}
	return false
}

// ToMarkdown converts an HTML string into Markdown-ish plain text.
func ToMarkdown(input string) string {
	return maildoc.FromHTML(input).Markdown()
}
