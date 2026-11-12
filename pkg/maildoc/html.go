package maildoc

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var (
	// hiddenStyle matches inline CSS that hides an element from a mail client:
	// preheaders, spam-filter padding and prompt-injection text all hide this
	// way. It runs over the style lowercased with whitespace removed.
	hiddenStyle = regexp.MustCompile(
		`(^|;)(display:none|visibility:hidden|mso-hide:all|opacity:0(\.0+)?(!important)?(;|$))`,
	)
	collapsedHeight = regexp.MustCompile(`(^|;)max-height:0(px)?(!important)?(;|$)`)
	fontSizeStyle   = regexp.MustCompile(`(^|;)font-size:(\d+(?:\.\d+)?)(px|pt|em|rem|%)?`)
	fontWeightStyle = regexp.MustCompile(`(^|;)font-weight:([a-z0-9]+)`)
	fontStyleStyle  = regexp.MustCompile(`(^|;)font-style:([a-z]+)`)
	backgroundStyle = regexp.MustCompile(`(^|;)(background|background-color):`)
)

// HTML element names used in more than one place.
const (
	tagImg   = "img"
	tagTable = "table"
	tagStyle = "style"
	tagTitle = "title"
	tagTbody = "tbody"
	tagTfoot = "tfoot"
	tagThead = "thead"
	tagDiv   = "div"
	tagQuote = "blockquote"
	tagPre   = "pre"
)

// isSkippedElement reports elements that never carry readable content.
func isSkippedElement(tag string) bool {
	switch tag {
	case "script", tagStyle, "head", tagTitle, "noscript", "iframe", "object", "embed", "applet",
		"template", "svg", "math", "input", "select", "textarea":
		return true
	}
	return false
}

// isBlockElement reports elements that start and end a paragraph.
func isBlockElement(tag string) bool {
	switch tag {
	case "p", tagDiv, "section", "article", "header", "footer", "main", "aside", "nav", "center",
		"address", "figure", "figcaption", "dl", "dt", "dd", "tr", tagTbody, tagThead, tagTfoot,
		"caption", "details", "summary", "fieldset", "legend", "form", "li", "body", "html":
		return true
	}
	return false
}

// tagTextStyle maps presentational tags onto text attributes.
func tagTextStyle(tag string) Style {
	switch tag {
	case "b", "strong":
		return Bold
	case "i", "em", "cite", "var":
		return Italic
	case "u", "ins":
		return Underline
	case "s", "strike", "del":
		return Strike
	case "code", "kbd", "samp", "tt":
		return Code
	case "small":
		return Muted
	}
	return 0
}

type context struct {
	style  Style
	inLink bool
	// zeroSize is the element that set font-size: 0 on this text, or nil.
	// Like any CSS size it is inherited until an element sets its own: mail
	// layout zeroes the font on cells to kill the gaps between images and
	// sets the real size on the text inside, while preheaders and spam
	// padding stay at zero — and are dropped.
	zeroSize *html.Node
}

type htmlParser struct {
	stats Stats
	nodes int
	// zeroSizeCounted marks zero-size elements already counted as hidden.
	zeroSizeCounted map[*html.Node]bool
	// sheet is the vertical margins the mail's <style> sets per tag.
	sheet map[string]margins
}

// FromHTML parses an HTML mail body. It never fails: input the parser cannot
// make sense of still yields whatever text it holds.
func FromHTML(input string) *Document {
	parser := &htmlParser{}
	if len(input) > MaxInputBytes {
		input = input[:MaxInputBytes]
		parser.stats.Truncated = true
	}
	root, err := html.Parse(strings.NewReader(input))
	if err != nil {
		// The parser refuses pathological input (an element stack deeper than
		// it allows). Fall back to the text alone — never the raw markup.
		doc := FromText(tokenText(input))
		doc.Stats.Truncated = true
		return doc
	}
	parser.sheet = sheetMargins(root)
	b := &builder{}
	parser.children(b, root, context{}, 0)
	return &Document{Blocks: tightenLists(b.finish()), Stats: parser.stats}
}

func (p *htmlParser) children(b *builder, node *html.Node, ctx context, depth int) {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		p.walk(b, child, ctx, depth+1)
	}
}

func (p *htmlParser) walk(b *builder, node *html.Node, ctx context, depth int) {
	p.nodes++
	if p.nodes > maxNodes || depth > maxDepth {
		p.stats.Truncated = true
		return
	}
	switch node.Type {
	case html.TextNode:
		text := collapseSpace(node.Data)
		if ctx.zeroSize != nil {
			p.countZeroSize(ctx.zeroSize, text)
			return
		}
		if ctx.inLink {
			b.text(text, ctx.style)
			return
		}
		b.textWithURLs(text, ctx.style)
	case html.ElementNode:
		p.element(b, node, ctx, depth)
	case html.DocumentNode:
		p.children(b, node, ctx, depth)
	case html.ErrorNode, html.CommentNode, html.DoctypeNode, html.RawNode:
	}
}

func (p *htmlParser) element(b *builder, node *html.Node, ctx context, depth int) {
	if node.Namespace != "" || isSkippedElement(node.Data) {
		return
	}
	if isHidden(node) {
		p.stats.HiddenElements++
		return
	}
	ctx.style = cssStyle(node, ctx.style|tagTextStyle(node.Data))
	if size, ok := ownFontSize(node); ok {
		ctx.zeroSize = nil
		if size == 0 {
			ctx.zeroSize = node
		}
	}

	if height, ok := spacerHeight(node); ok {
		b.space(height)
		return
	}
	if !isBlockLevel(node.Data) {
		p.content(b, node, ctx, depth)
		return
	}
	// A cell flows inline with the rest of its row; every other block starts
	// and ends a paragraph. Either way its margins and padding are recorded.
	cell := node.Data == "td" || node.Data == "th"
	top, bottom := p.verticalSpace(node)
	if !cell {
		b.flush()
	}
	b.space(top)
	p.content(b, node, ctx, depth)
	if !cell {
		b.flush()
	}
	b.space(bottom)
}

// content converts an element's own content, without its surrounding space.
func (p *htmlParser) content(b *builder, node *html.Node, ctx context, depth int) {
	switch node.Data {
	case tagImg:
		p.image(b, node, ctx)
	case "br":
		if ctx.inLink {
			b.text(" ", ctx.style)
			return
		}
		b.lineBreak()
	case "hr":
		b.block(Block{Kind: BlockRule})
	case "a":
		p.link(b, node, ctx, depth)
	case "h1", "h2", "h3", "h4", "h5", "h6":
		p.heading(b, node, ctx, depth)
	case "ul", "ol":
		p.list(b, node, ctx, depth)
	case tagQuote:
		sub := &builder{}
		p.children(sub, node, ctx, depth)
		if children := sub.finish(); len(children) > 0 {
			b.block(Block{Kind: BlockQuote, Children: children})
		}
	case tagPre:
		if text := p.preText(node, depth); strings.TrimSpace(text) != "" {
			b.block(Block{Kind: BlockPre, Text: text})
		}
	case tagTable:
		p.table(b, node, ctx, depth)
	case "td", "th":
		// A cell of a layout table: its content reads inline with its row.
		p.children(b, node, ctx, depth)
		b.text(" ", ctx.style)
	default:
		p.children(b, node, ctx, depth)
	}
}

// isHidden reports whether the sender hid the element: the hidden attribute, or
// inline CSS that removes it from view.
func isHidden(node *html.Node) bool {
	if hasAttr(node, "hidden") {
		return true
	}
	style := compactStyle(node)
	if style == "" {
		return false
	}
	if hiddenStyle.MatchString(style) {
		return true
	}
	return collapsedHeight.MatchString(style) && strings.Contains(style, "overflow:hidden")
}

// countZeroSize counts a zero-size element as hidden the first time it turns
// out to hold text.
func (p *htmlParser) countZeroSize(origin *html.Node, text string) {
	if strings.TrimSpace(text) == "" || p.zeroSizeCounted[origin] {
		return
	}
	if p.zeroSizeCounted == nil {
		p.zeroSizeCounted = map[*html.Node]bool{}
	}
	p.zeroSizeCounted[origin] = true
	p.stats.HiddenElements++
}

// ownFontSize is the font size an element sets in its inline style, in its
// own unit; ok is false when it sets none.
func ownFontSize(node *html.Node) (float64, bool) {
	match := fontSizeStyle.FindStringSubmatch(compactStyle(node))
	if match == nil {
		return 0, false
	}
	size, err := strconv.ParseFloat(match[2], 64)
	return size, err == nil
}

// cssStyle applies an element's inline CSS to the style it inherits. As in
// CSS, the element's own declarations win: a child that sets font-size: 14px
// is not small print just because a wrapper set font-size: 1px (a common
// Outlook spacing hack), and font-weight: normal undoes an inherited bold.
func cssStyle(node *html.Node, inherited Style) Style {
	style := inherited
	if node.Data == "font" && (attr(node, "size") == "1" || attr(node, "size") == "-2") {
		style |= Muted
	}
	css := compactStyle(node)
	if css == "" {
		return style
	}
	if match := fontWeightStyle.FindStringSubmatch(css); match != nil {
		switch match[2] {
		case "bold", "bolder", "600", "700", "800", "900":
			style |= Bold
		default:
			style &^= Bold
		}
	}
	if match := fontStyleStyle.FindStringSubmatch(css); match != nil {
		if match[2] == "italic" || match[2] == "oblique" {
			style |= Italic
		} else {
			style &^= Italic
		}
	}
	if strings.Contains(css, "line-through") {
		style |= Strike
	}
	if match := fontSizeStyle.FindStringSubmatch(css); match != nil {
		size, _ := strconv.ParseFloat(match[2], 64)
		switch {
		case size == 0:
			// Zero is not small print but invisible: see context.zeroSize.
		case (match[3] == "px" && size <= 11) || (match[3] == "pt" && size <= 8):
			style |= Muted
		default:
			style &^= Muted
		}
	}
	return style
}

// image counts the image and leaves its alt text: bare inside a link (the alt
// is the link's label), as an image placeholder elsewhere. Nothing is fetched.
func (p *htmlParser) image(b *builder, node *html.Node, ctx context) {
	if isPixel(attr(node, "width")) || isPixel(attr(node, "height")) {
		p.stats.TrackingPixels++
		return
	}
	src := strings.ToLower(strings.TrimSpace(attr(node, "src")))
	switch {
	case strings.HasPrefix(src, "cid:"), strings.HasPrefix(src, "data:"):
		p.stats.EmbeddedImages++
	case src != "":
		p.stats.RemoteImages++
	}
	alt := strings.TrimSpace(collapseSpace(attr(node, "alt")))
	if alt == "" {
		return
	}
	if ctx.inLink {
		b.text(" "+alt+" ", ctx.style)
		return
	}
	b.image(alt)
}

func isPixel(size string) bool {
	size = strings.TrimSuffix(strings.TrimSpace(size), "px")
	return size == "0" || size == "1"
}

func (p *htmlParser) link(b *builder, node *html.Node, ctx context, depth int) {
	sub := &builder{}
	p.children(sub, node, context{style: ctx.style, inLink: true}, depth)
	inlines := flattenBlocks(sub.blocks, sub.inlines)
	label := plainText(inlines)
	if label == "" {
		// Nothing to click on: an image link whose image has no alt text. Its
		// target is almost always a tracking redirect, so it is dropped rather
		// than shown as a bare URL.
		return
	}

	// Browsers strip whitespace inside a URL; doing the same keeps a target
	// split across lines whole.
	href := strings.Join(strings.Fields(attr(node, "href")), "")
	lower := strings.ToLower(href)
	switch {
	case ctx.inLink:
		b.text(label, ctx.style) // a nested anchor is not a link of its own
	case strings.HasPrefix(lower, "mailto:"):
		b.text(mailtoText(label, href[len("mailto:"):]), ctx.style)
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		b.link(Inline{
			Kind:   InlineLink,
			Text:   label,
			URL:    href,
			Style:  ctx.style | commonStyle(inlines),
			Bare:   label == href,
			Button: isButton(node),
		})
	default:
		// javascript:, data:, cid:, file:, custom app schemes and relative
		// links have nothing safe to open: keep the words, drop the target.
		b.text(label, ctx.style)
	}
}

// mailtoText shows a mailto link as its text plus the address it writes to,
// unless the text already is that address. It is never made clickable.
func mailtoText(label, target string) string {
	address, _, _ := strings.Cut(target, "?")
	address = strings.TrimSpace(collapseSpace(address))
	if address == "" || strings.Contains(strings.ToLower(label), strings.ToLower(address)) {
		return label
	}
	return label + " <" + address + ">"
}

// commonStyle is the style every text run of a link label shares.
func commonStyle(inlines []Inline) Style {
	style, seen := Style(0), false
	for _, inline := range inlines {
		if inline.Kind != InlineText || strings.TrimSpace(inline.Text) == "" {
			continue
		}
		if !seen {
			style, seen = inline.Style, true
			continue
		}
		style &= inline.Style
	}
	return style
}

// isButton reports whether a link is drawn as a call-to-action button: a role
// or class that says so, a background of its own, or the lone content of a
// coloured cell (the "bulletproof button" pattern).
func isButton(node *html.Node) bool {
	if strings.EqualFold(attr(node, "role"), "button") {
		return true
	}
	class := strings.ToLower(attr(node, "class"))
	if strings.Contains(class, "btn") || strings.Contains(class, "button") {
		return true
	}
	if backgroundStyle.MatchString(compactStyle(node)) {
		return true
	}
	parent := node.Parent
	if parent == nil || (parent.Data != "td" && parent.Data != "th") {
		return false
	}
	if attr(parent, "bgcolor") == "" && !backgroundStyle.MatchString(compactStyle(parent)) {
		return false
	}
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if child != node && (child.Type == html.ElementNode ||
			(child.Type == html.TextNode && strings.TrimSpace(child.Data) != "")) {
			return false
		}
	}
	return true
}

func (p *htmlParser) heading(b *builder, node *html.Node, ctx context, depth int) {
	sub := &builder{}
	p.children(sub, node, ctx, depth)
	inlines := trimInlines(flattenBlocks(sub.blocks, sub.inlines))
	if len(inlines) == 0 {
		return
	}
	b.block(Block{Kind: BlockHeading, Level: int(node.Data[1] - '0'), Inlines: inlines})
}

func (p *htmlParser) list(b *builder, node *html.Node, ctx context, depth int) {
	list := Block{Kind: BlockList, Ordered: node.Data == "ol", Start: 1}
	if start, err := strconv.Atoi(strings.TrimSpace(attr(node, "start"))); err == nil && start > 0 && start < 1_000_000 {
		list.Start = start
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		p.nodes++
		if p.nodes > maxNodes {
			p.stats.Truncated = true
			break
		}
		if child.Type == html.ElementNode && isHidden(child) {
			p.stats.HiddenElements++
			continue
		}
		sub := &builder{}
		switch {
		case child.Type == html.ElementNode && child.Data == "li":
			p.children(sub, child, context{style: cssStyle(child, ctx.style), inLink: ctx.inLink}, depth+1)
		case child.Type == html.ElementNode && (child.Data == "ul" || child.Data == "ol") && len(list.Items) > 0:
			// A list nested directly in a list (invalid, but common) belongs to
			// the item before it.
			p.list(sub, child, ctx, depth+1)
			list.Items[len(list.Items)-1] = append(list.Items[len(list.Items)-1], sub.finish()...)
			continue
		default:
			p.walk(sub, child, ctx, depth+1)
		}
		if item := sub.finish(); len(item) > 0 {
			list.Items = append(list.Items, item)
		}
	}
	if len(list.Items) > 0 {
		b.block(list)
	}
}

func (p *htmlParser) preText(node *html.Node, depth int) string {
	var sb strings.Builder
	var walk func(node *html.Node, depth int)
	walk = func(node *html.Node, depth int) {
		p.nodes++
		if p.nodes > maxNodes || depth > maxDepth {
			p.stats.Truncated = true
			return
		}
		switch {
		case node.Type == html.TextNode:
			sb.WriteString(node.Data)
		case node.Type == html.ElementNode && node.Data == "br":
			sb.WriteByte('\n')
		case node.Type == html.ElementNode && (isSkippedElement(node.Data) || isHidden(node)):
		default:
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				walk(child, depth+1)
			}
		}
	}
	walk(node, depth)
	text := strings.ReplaceAll(strings.ReplaceAll(sb.String(), "\r\n", "\n"), "\t", "    ")
	return strings.Trim(text, "\n")
}

// table renders a data table as a table, and any other table — mail layout is
// built from nested tables — as the flow of its cells.
func (p *htmlParser) table(b *builder, node *html.Node, ctx context, depth int) {
	if rows, ok := dataTableRows(node); ok {
		table := Block{Kind: BlockTable}
		for _, row := range rows {
			cells := []Cell{}
			for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
				if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
					continue
				}
				sub := &builder{}
				p.children(sub, cell, ctx, depth+2)
				cells = append(cells, Cell{
					Inlines: trimInlines(flattenBlocks(sub.blocks, sub.inlines)),
					Header:  cell.Data == "th" || (row.Parent != nil && row.Parent.Data == tagThead),
				})
			}
			table.Rows = append(table.Rows, cells)
		}
		b.block(table)
		return
	}
	b.flush()
	p.children(b, node, ctx, depth)
	b.flush()
}

// dataTableRows returns a table's rows when it holds data rather than layout:
// header cells, a rectangular grid of at least two rows and two columns, short
// cells, and no nested tables. Everything else is page layout.
func dataTableRows(node *html.Node) ([]*html.Node, bool) {
	var rows []*html.Node
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode {
			continue
		}
		switch child.Data {
		case "tr":
			rows = append(rows, child)
		case tagThead, tagTbody, tagTfoot:
			for row := child.FirstChild; row != nil; row = row.NextSibling {
				if row.Type == html.ElementNode && row.Data == "tr" {
					rows = append(rows, row)
				}
			}
		}
	}
	if len(rows) < 2 || len(rows) > maxTableRows {
		return nil, false
	}
	columns, headers := -1, false
	for _, row := range rows {
		count := 0
		for cell := row.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
				continue
			}
			if cell.Data == "th" || row.Parent.Data == tagThead {
				headers = true
			}
			if attr(cell, "colspan") != "" || attr(cell, "rowspan") != "" || containsTable(cell) ||
				len([]rune(strings.TrimSpace(textOf(cell)))) > 80 {
				return nil, false
			}
			count++
		}
		if columns == -1 {
			columns = count
		}
		if count != columns {
			return nil, false
		}
	}
	return rows, headers && columns >= 2 && columns <= maxTableCols
}

func containsTable(node *html.Node) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && (child.Data == tagTable || containsTable(child)) {
			return true
		}
	}
	return false
}

func textOf(node *html.Node) string {
	var sb strings.Builder
	var walk func(node *html.Node)
	walk = func(node *html.Node) {
		if sb.Len() > 256 {
			return
		}
		if node.Type == html.TextNode {
			sb.WriteString(node.Data)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return collapseSpace(sb.String())
}

func compactStyle(node *html.Node) string {
	style := attr(node, "style")
	if style == "" {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(style), ""))
}

func hasAttr(node *html.Node, name string) bool {
	for _, a := range node.Attr {
		if strings.EqualFold(a.Key, name) {
			return true
		}
	}
	return false
}

func attr(node *html.Node, name string) string {
	for _, a := range node.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val
		}
	}
	return ""
}

// tokenText extracts the readable text of HTML with the tokenizer, which keeps
// no element stack and so copes with input the tree parser rejects. Block tags
// become line breaks; script, style and other non-content elements are skipped.
func tokenText(input string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(input))
	var sb strings.Builder
	skip := 0
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			return sb.String()
		case html.TextToken:
			if skip == 0 {
				sb.WriteString(collapseSpace(string(tokenizer.Text())))
			}
		case html.StartTagToken:
			name, _ := tokenizer.TagName()
			if isSkippedElement(string(name)) {
				skip++
			} else if isBlockElement(string(name)) || string(name) == "br" {
				sb.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := tokenizer.TagName()
			if isSkippedElement(string(name)) && skip > 0 {
				skip--
			} else if isBlockElement(string(name)) {
				sb.WriteByte('\n')
			}
		case html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
		}
	}
}
