package maildoc

import (
	"encoding/base64"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// SafePagePolicy is the Content-Security-Policy of a safe page: nothing may
// load or run except the inline styles the mail's layout needs and images
// already embedded in the page. It backs up the sanitizer — a construct the
// sanitizer misses still cannot fetch or execute anything.
const SafePagePolicy = "default-src 'none'; img-src data:; style-src 'unsafe-inline'; " +
	"form-action 'none'; base-uri 'none'; frame-ancestors 'none'"

// maxEmbeddedImageBytes bounds one embedded image inlined into a safe page.
const maxEmbeddedImageBytes = 5 << 20

// EmbeddedImage resolves a cid: reference to the image part it names.
type EmbeddedImage func(contentID string) (mimeType string, data []byte, ok bool)

// isSafeElement reports elements that are kept, with their attributes
// filtered. Anything else is unwrapped (its content kept) unless dropped.
func isSafeElement(tag string) bool {
	switch tag {
	case "a", "abbr", "b", tagQuote, "br", "caption", "center", "code", "col", "colgroup",
		"dd", "del", tagDiv, "dl", "dt", "em", "font", "h1", "h2", "h3", "h4", "h5", "h6", "hr",
		"i", tagImg, "ins", "kbd", "li", "ol", "p", tagPre, "s", "small", "span", "strike",
		"strong", "sub", "sup", tagTable, tagTbody, "td", tagTfoot, "th", tagThead, "tr", "u",
		"ul", tagStyle:
		return true
	}
	return false
}

// isDroppedElement reports elements removed with everything inside them.
func isDroppedElement(tag string) bool {
	switch tag {
	case "script", "noscript", "iframe", "frame", "frameset", "object", "embed", "applet",
		"template", "svg", "math", "input", "select", "textarea", "option", "link", "meta",
		"base", tagTitle, "audio", "video", "source", "track", "canvas", "portal":
		return true
	}
	return false
}

func isSafeAttribute(key string) bool {
	switch key {
	case "align", "valign", "width", "height", "bgcolor", "color", "border", "cellpadding",
		"cellspacing", "colspan", "rowspan", "dir", "lang", tagTitle, "alt", "class", "face",
		"size", "start", "type", "span", "nowrap":
		return true
	}
	return false
}

func isImageMIME(mimeType string) bool {
	switch mimeType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

var (
	cssURL      = regexp.MustCompile(`(?i)url\s*\([^)]*\)?`)
	cssDanger   = regexp.MustCompile(`(?i)expression\s*\(|@import|behaviou?r\s*:|-moz-binding|javascript:|vbscript:`)
	embeddedSrc = regexp.MustCompile(`^data:image/(png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$`)
)

// SafePage turns an HTML mail body into a standalone page that is safe to open
// in a browser: scripts, forms, frames and event handlers removed, links kept
// only for http(s) and mailto (opening in a new tab, sending no referrer),
// remote images and CSS url()s dropped so opening the page reports nothing to
// the sender, and embedded cid: images inlined as data: URLs.
func SafePage(title, input string, embedded EmbeddedImage) string {
	if len(input) > MaxInputBytes {
		input = input[:MaxInputBytes]
	}
	root, err := html.Parse(strings.NewReader(input))
	if err != nil {
		return safeTextPage(title, tokenText(input))
	}
	s := &sanitizer{embedded: embedded}
	var styles, body []*html.Node
	collect(root, &styles, &body)
	for _, node := range append(styles, body...) {
		s.sanitize(node, 0)
	}

	var sb strings.Builder
	sb.WriteString(pageHead(title))
	for _, style := range styles {
		_ = html.Render(&sb, style)
	}
	sb.WriteString("</head><body>")
	sb.WriteString(s.banner())
	for _, node := range body {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			_ = html.Render(&sb, child)
		}
	}
	sb.WriteString("</body></html>")
	return sb.String()
}

// SafeTextPage wraps a plain-text body in a safe page.
func SafeTextPage(title, text string) string {
	return safeTextPage(title, text)
}

func safeTextPage(title, text string) string {
	return pageHead(title) + "</head><body><pre style=\"white-space:pre-wrap\">" +
		html.EscapeString(text) + "</pre></body></html>"
}

func pageHead(title string) string {
	return `<!doctype html><html><head><meta charset="utf-8">` +
		`<meta http-equiv="Content-Security-Policy" content="` + SafePagePolicy + `">` +
		`<meta name="referrer" content="no-referrer">` +
		`<title>` + html.EscapeString(title) + `</title>` +
		`<style>.pstr-banner{font:13px -apple-system,system-ui,sans-serif;background:#fff3cd;` +
		`color:#664d03;border-bottom:1px solid #ffe69c;padding:6px 12px;margin:0 0 8px}</style>`
}

// collect finds the <style> elements (wherever the parser put them) and the
// <body> element of a parsed document.
func collect(node *html.Node, styles, body *[]*html.Node) {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			collect(child, styles, body)
			continue
		}
		switch child.Data {
		case tagStyle:
			*styles = append(*styles, child)
		case "body":
			*body = append(*body, child)
		default:
			if child.Data == "head" || child.Data == "html" {
				collect(child, styles, body)
			}
		}
	}
}

type sanitizer struct {
	embedded     EmbeddedImage
	remoteImages int
	nodes        int
}

func (s *sanitizer) banner() string {
	text := "Postero safe view: scripts, forms and remote content are blocked."
	if s.remoteImages > 0 {
		text += " " + strconv.Itoa(s.remoteImages) + " remote image(s) not loaded."
	}
	return `<div class="pstr-banner">` + html.EscapeString(text) + `</div>`
}

// sanitize filters node's subtree in place.
func (s *sanitizer) sanitize(node *html.Node, depth int) {
	if node.Type == html.ElementNode && node.Data == tagStyle {
		s.sanitizeStyleElement(node)
		return
	}
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		s.nodes++
		switch {
		case s.nodes > maxNodes || depth > maxDepth:
			node.RemoveChild(child)
		case child.Type == html.TextNode:
		case child.Type != html.ElementNode:
			node.RemoveChild(child) // comments, doctypes
		case child.Namespace != "" || isDroppedElement(child.Data):
			node.RemoveChild(child)
		case !isSafeElement(child.Data):
			// Unknown or unsafe wrapper (form, button, body-level oddities):
			// keep what it holds, lose the element itself.
			s.sanitize(child, depth+1)
			for grandchild := child.FirstChild; grandchild != nil; {
				following := grandchild.NextSibling
				child.RemoveChild(grandchild)
				node.InsertBefore(grandchild, child)
				grandchild = following
			}
			node.RemoveChild(child)
		case child.Data == tagImg && !s.image(child):
			node.RemoveChild(child)
		default:
			s.attributes(child)
			s.sanitize(child, depth+1)
		}
		child = next
	}
}

func (s *sanitizer) sanitizeStyleElement(node *html.Node) {
	var css strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			css.WriteString(child.Data)
		}
	}
	for node.FirstChild != nil {
		node.RemoveChild(node.FirstChild)
	}
	node.Attr = nil
	// The renderer writes <style> content raw, so "</style" must not survive.
	clean := strings.ReplaceAll(sanitizeCSS(css.String()), "<", "")
	node.AppendChild(&html.Node{Type: html.TextNode, Data: clean})
}

// sanitizeCSS removes everything in a stylesheet that can fetch or run
// something. Backslashes go first: CSS escapes ("u\72l(") can spell any of it.
func sanitizeCSS(css string) string {
	css = strings.ReplaceAll(css, `\`, "")
	css = cssURL.ReplaceAllString(css, "none")
	return cssDanger.ReplaceAllString(css, "")
}

func (s *sanitizer) attributes(node *html.Node) {
	kept := node.Attr[:0]
	for _, a := range node.Attr {
		key := strings.ToLower(a.Key)
		if a.Namespace != "" {
			continue
		}
		switch {
		case node.Data == "a" && key == "href":
			if href := strings.Join(strings.Fields(a.Val), ""); isSafeHref(href) {
				kept = append(kept, html.Attribute{Key: "href", Val: href})
			}
		case node.Data == tagImg && key == "src":
			kept = append(kept, a) // already resolved by image
		case key == tagStyle:
			// An inline style that escapes or reaches for anything active is
			// dropped whole: a half-cleaned declaration is not worth the risk.
			if !strings.Contains(a.Val, `\`) && !cssDanger.MatchString(a.Val) {
				kept = append(kept, html.Attribute{Key: tagStyle, Val: cssURL.ReplaceAllString(a.Val, "none")})
			}
		case isSafeAttribute(key):
			kept = append(kept, html.Attribute{Key: key, Val: a.Val})
		}
	}
	node.Attr = kept
	if node.Data == "a" {
		node.Attr = append(node.Attr,
			html.Attribute{Key: "target", Val: "_blank"},
			html.Attribute{Key: "rel", Val: "noopener noreferrer"},
		)
	}
}

func isSafeHref(href string) bool {
	lower := strings.ToLower(href)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:")
}

// image resolves an <img> source to something the page may show: an embedded
// cid: part inlined as a data: URL, or a data: image already in the mail.
// Remote sources are dropped. It returns false when the image should go.
func (s *sanitizer) image(node *html.Node) bool {
	if isPixel(attr(node, "width")) || isPixel(attr(node, "height")) {
		return false
	}
	src := strings.TrimSpace(attr(node, "src"))
	resolved := ""
	lower := strings.ToLower(src)
	switch {
	case strings.HasPrefix(lower, "cid:"):
		resolved = s.embeddedImage(src[len("cid:"):])
	case embeddedSrc.MatchString(lower) && len(src) <= maxEmbeddedImageBytes*4/3:
		resolved = src
	case src != "":
		s.remoteImages++
	}
	var attrs []html.Attribute
	for _, a := range node.Attr {
		if !strings.EqualFold(a.Key, "src") {
			attrs = append(attrs, a)
		}
	}
	if resolved != "" {
		attrs = append(attrs, html.Attribute{Key: "src", Val: resolved})
	}
	node.Attr = attrs
	return true
}

func (s *sanitizer) embeddedImage(contentID string) string {
	if s.embedded == nil {
		return ""
	}
	mimeType, data, ok := s.embedded(strings.Trim(strings.TrimSpace(contentID), "<>"))
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if !ok || !isImageMIME(mimeType) || len(data) == 0 || len(data) > maxEmbeddedImageBytes {
		return ""
	}
	return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
}
