package maildoc

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromHTMLBuildsBlocks(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<h2>Title</h2>
<blockquote><p>quoted</p><blockquote>deeper</blockquote></blockquote>
<ol start="3"><li>three<ul><li>nested</li></ul></li><li>four</li></ol>
<pre>  keep   spaces
	tab</pre><hr>`)

	require.Len(t, doc.Blocks, 5)
	assert.Equal(t, BlockHeading, doc.Blocks[0].Kind)
	assert.Equal(t, 2, doc.Blocks[0].Level)

	quote := doc.Blocks[1]
	require.Equal(t, BlockQuote, quote.Kind)
	require.Len(t, quote.Children, 2)
	assert.Equal(t, BlockQuote, quote.Children[1].Kind, "nested quotes stay nested")

	list := doc.Blocks[2]
	require.Equal(t, BlockList, list.Kind)
	assert.True(t, list.Ordered)
	assert.Equal(t, 3, list.Start)
	require.Len(t, list.Items, 2)
	require.Len(t, list.Items[0], 2, "an item holds its text and its nested list")
	assert.Equal(t, BlockList, list.Items[0][1].Kind)

	assert.Equal(t, BlockPre, doc.Blocks[3].Kind)
	assert.Equal(t, "  keep   spaces\n    tab", doc.Blocks[3].Text)
	assert.Equal(t, BlockRule, doc.Blocks[4].Kind)
}

func TestFromHTMLTellsDataTablesFromLayout(t *testing.T) {
	t.Parallel()
	data := FromHTML(`<table><tr><th>Plan</th><th>Price</th></tr><tr><td>100 GB</td><td>1 200 ₽</td></tr></table>`)
	require.Len(t, data.Blocks, 1)
	require.Equal(t, BlockTable, data.Blocks[0].Kind)
	assert.True(t, data.Blocks[0].Rows[0][0].Header)
	assert.Equal(t, "1 200 ₽", plainText(data.Blocks[0].Rows[1][1].Inlines))

	layout := FromHTML(`<table><tr><td><table><tr><td>logo</td></tr></table></td><td>Hello</td></tr>
<tr><td>a</td><td>b</td></tr></table>`)
	for _, block := range layout.Blocks {
		assert.NotEqual(t, BlockTable, block.Kind, "tables used for layout are flattened")
	}
	assert.Contains(t, layout.Markdown(), "Hello")
}

func TestFromHTMLStylesAndButtons(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<p><span style="font-weight: 700">bold</span> <small>fine print</small>
<span style="font-size:10px">tiny</span> <s>old</s></p>
<table><tr><td bgcolor="#f60"><a href="https://ex.example/go">Register</a></td></tr></table>
<p><a href="https://ex.example/a" style="background-color:#00f;padding:8px">Pay</a></p>`)

	inlines := doc.Blocks[0].Inlines
	styleOf := func(text string) Style {
		for _, inline := range inlines {
			if strings.TrimSpace(inline.Text) == text {
				return inline.Style
			}
		}
		t.Fatalf("no run %q in %+v", text, inlines)
		return 0
	}
	assert.Equal(t, Bold, styleOf("bold"))
	assert.Equal(t, Muted, styleOf("fine print"))
	assert.Equal(t, Muted, styleOf("tiny"))
	assert.Equal(t, Strike, styleOf("old"))

	var buttons []string
	for _, block := range doc.Blocks {
		for _, inline := range block.Inlines {
			if inline.Kind == InlineLink && inline.Button {
				buttons = append(buttons, inline.Text)
			}
		}
	}
	assert.Equal(t, []string{"Register", "Pay"}, buttons)
}

func TestFromHTMLCountsWhatItRemoves(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<div style="display:none">pre</div><p hidden>x</p>
<img src="https://t.example/o.gif" width="1" height="1">
<img src="https://cdn.example/a.png" alt="A"><img src="https://cdn.example/b.png">
<img src="cid:logo" alt="Logo">`)

	assert.Equal(t, Stats{HiddenElements: 2, RemoteImages: 2, EmbeddedImages: 1, TrackingPixels: 1}, doc.Stats)
}

func TestFromHTMLBoundsWork(t *testing.T) {
	t.Parallel()
	// Deeper than the tree parser accepts: the text still comes through, the
	// markup never does.
	deep := strings.Repeat("<div>", 5000) + "<script>x()</script>bottom" + strings.Repeat("</div>", 5000)
	doc := FromHTML(deep)
	assert.True(t, doc.Stats.Truncated)
	assert.Equal(t, "bottom", doc.Markdown())

	// Deep, but within what the parser accepts: our own depth bound applies.
	nested := strings.Repeat("<span>", 400) + "inner" + strings.Repeat("</span>", 400)
	assert.True(t, FromHTML(nested).Stats.Truncated)

	huge := "<p>" + strings.Repeat("a ", MaxInputBytes) + "</p>"
	assert.True(t, FromHTML(huge).Stats.Truncated)

	wide := "<p>" + strings.Repeat("<b>x</b>", maxNodes) + "</p>"
	assert.True(t, FromHTML(wide).Stats.Truncated)
}

func TestFromHTMLDropsZeroWidthFiller(t *testing.T) {
	t.Parallel()
	doc := FromHTML("<p>Hi&zwnj;&nbsp;&zwnj;&nbsp;\u034f there\u00ad</p>")
	assert.Equal(t, "Hi there", doc.Markdown())
}

func TestFromTextQuotesAndLinks(t *testing.T) {
	t.Parallel()
	doc := FromText(
		"Sure, Thursday works.\n\nOn Tue, Ivan wrote:\n> Can we meet?\n> > Send the contract\n> > by Friday.\nSee https://example.com/x.",
	)

	require.Len(t, doc.Blocks, 3)
	assert.Equal(t, BlockParagraph, doc.Blocks[0].Kind)
	quote := doc.Blocks[1]
	require.Equal(t, BlockQuote, quote.Kind)
	require.Len(t, quote.Children, 2)
	assert.Equal(t, BlockQuote, quote.Children[1].Kind)

	last := doc.Blocks[2].Inlines
	require.Len(t, last, 3)
	assert.Equal(t, InlineLink, last[1].Kind)
	assert.True(t, last[1].Bare)
	assert.Equal(t, "https://example.com/x", last[1].URL, "trailing punctuation is not part of the URL")
}

func TestFromTextBoundsQuoteDepth(t *testing.T) {
	t.Parallel()
	doc := FromText(strings.Repeat(">", 10_000) + " deep")
	depth := 0
	for blocks := doc.Blocks; len(blocks) > 0 && blocks[0].Kind == BlockQuote; blocks = blocks[0].Children {
		depth++
	}
	assert.Equal(t, maxQuoteDepth, depth)
}

func TestMarkdownListsQuotesAndTables(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<ol><li>one</li><li>two</li></ol><blockquote>q</blockquote>
<table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>`)
	assert.Equal(t, "1. one\n2. two\n> q\nA | B\n1 | 2", doc.Markdown())
}

func TestSafePageRemovesEverythingActive(t *testing.T) {
	t.Parallel()
	page := SafePage("Hi <b>", `<html><head><style>body{background:url(https://t.example/bg.png)} @import "x.css";</style>
<meta http-equiv="refresh" content="0;url=https://evil.example"><base href="https://evil.example/"></head>
<body onload="steal()"><script>alert(1)</script><iframe src="https://evil.example"></iframe>
<form action="https://evil.example"><input name="password"><button>Log in</button></form>
<a href="javascript:alert(1)" onclick="x()">js</a> <a href="https://ok.example/">ok</a>
<img src="https://t.example/pixel.gif" width="1" height="1"><img src="https://cdn.example/banner.png" alt="Banner">
<img src="cid:logo@x" alt="Logo"><div style="width:expression(alert(1));background:u\72l(https://t.example)">x</div>
<svg><script>alert(2)</script></svg><style>.a{}</style ><p>text</p></body></html>`,
		func(id string) (string, []byte, bool) {
			if id == "logo@x" {
				return "image/png", []byte("PNG"), true
			}
			return "", nil, false
		})

	lower := strings.ToLower(page)
	for _, banned := range []string{
		"<script", "alert(", "onload", "onclick", "<iframe", "<form", "<input", "<meta http-equiv=\"refresh",
		"<base", "javascript:", "https://t.example", "https://evil.example", "@import", "expression(", "<svg",
	} {
		assert.NotContainsf(t, lower, banned, "the safe page must not contain %q", banned)
	}
	assert.Contains(t, page, `Content-Security-Policy" content="default-src 'none'`)
	assert.Contains(t, page, `<meta name="referrer" content="no-referrer">`)
	assert.Contains(t, page, "<title>Hi &lt;b&gt;</title>")
	assert.Contains(t, page, `<a href="https://ok.example/" target="_blank" rel="noopener noreferrer">ok</a>`)
	assert.Contains(t, page, `src="data:image/png;base64,UE5H"`, "a cid: image is inlined from its part")
	assert.Contains(t, page, `alt="Banner"`, "a remote image keeps its alt text but loses its source")
	assert.Contains(t, page, "Log in", "the words of an unwrapped element survive")
	assert.Contains(t, page, "1 remote image(s) not loaded")
	assert.Contains(t, page, "<p>text</p>")
}

func TestSafeTextPageEscapes(t *testing.T) {
	t.Parallel()
	page := SafeTextPage("t", "<script>alert(1)</script>")
	assert.NotContains(t, page, "<script>")
	assert.Contains(t, page, "&lt;script&gt;")
}

func TestFromHTMLOwnStyleOverridesInherited(t *testing.T) {
	t.Parallel()
	// Mail builders wrap the whole layout in font-size: 1px to kill spacing in
	// Outlook, then set the real size on the text. That text is not small print.
	doc := FromHTML(`<table style="font-size: 1px"><tr><td><div style="font-size:1px">` +
		`<div style="font-size: 14px">ООО «Пример»</div><span>spacer</span></div></td></tr></table>` +
		`<div style="font-weight:bold"><span style="font-weight: normal">plain</span> <em style="font-style:normal">upright</em></div>`)

	styles := map[string]Style{}
	for _, block := range doc.Blocks {
		for _, inline := range block.Inlines {
			styles[strings.TrimSpace(inline.Text)] = inline.Style
		}
	}
	assert.Equal(t, Style(0), styles["ООО «Пример»"], "a normal size set on the text wins over the wrapper")
	assert.Equal(t, Muted, styles["spacer"], "text that really is 1px stays small print")
	assert.Equal(t, Style(0), styles["plain"], "font-weight: normal undoes an inherited bold")
	assert.Equal(t, Bold, styles["upright"], "font-style: normal undoes <em>, the bold is still inherited")
}

func TestFromHTMLZeroFontSizeIsInheritedNotFinal(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<div style="font-size:0px;color:#f0f1f3">\u034f \u200c preheader filler</div>` +
		`<table><tr><td style="font-size:0;text-align:left"><img src="https://cdn/a.png" alt="Banner">` +
		`<div style="font-size:16px">Ваш заказ уже собран</div></td></tr></table>`)

	out := doc.Markdown()
	assert.NotContains(t, out, "preheader", "text left at zero size is dropped")
	assert.Contains(t, out, "Ваш заказ уже собран", "a cell zeroed for layout still shows text that sets its own size")
	assert.Contains(t, out, "[img: Banner]", "images are not text: a zero font size does not hide them")
	assert.Equal(t, 1, doc.Stats.HiddenElements)
}

func spaced(doc *Document) []bool {
	gaps := make([]bool, len(doc.Blocks))
	for i, block := range doc.Blocks {
		gaps[i] = block.SpaceBefore
	}
	return gaps
}

func TestFromHTMLReadsLayoutSpacing(t *testing.T) {
	t.Parallel()
	// The shape of a transactional mail: rows of cells whose padding sets the
	// rhythm, a spacer cell, and a label sitting 8px above its value.
	doc := FromHTML(`<table>
<tr><td style="font-size:32px;padding-bottom:24px">Активация</td></tr>
<tr><td style="padding-bottom: 24px">Здравствуйте!</td></tr>
<tr><td>Ваш код</td></tr>
<tr><td height="32" style="font-size:0;line-height:0">&nbsp;</td></tr>
<tr><td>Тестовый набор</td></tr>
<tr><td style="padding:24px 0 0">Загляните после обеда</td></tr>
<tr><td style="padding-top:8px">ABCDE-12345</td></tr>
</table>`)

	require.Len(t, doc.Blocks, 6)
	assert.Equal(t, []bool{false, true, true, true, true, false}, spaced(doc))
}

func TestFromHTMLHonoursMarginResets(t *testing.T) {
	t.Parallel()
	// Browser defaults space paragraphs apart; a reset — inline or in the
	// mail's stylesheet — keeps them together, as the mail is actually shown.
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<p>one</p><p>two</p>`)))
	assert.Equal(t, []bool{false, false}, spaced(FromHTML(`<p style="margin:0">one</p><p style="margin:0">two</p>`)))
	assert.Equal(t, []bool{false, false}, spaced(FromHTML(`<style>td { color: red } p, h1 { margin: 0 }</style><p>one</p><p>two</p>`)))
	// A rule for small screens does not apply to the reader.
	assert.Equal(
		t,
		[]bool{false, true},
		spaced(FromHTML(`<style>@media (max-width: 600px) { p { margin: 0 } }</style><p>one</p><p>two</p>`)),
	)
	// Margins on plain divs are read as well.
	assert.Equal(t, []bool{false, true}, spaced(FromHTML(`<div>one</div><div style="margin-top: 1.5em">two</div>`)))
}

func TestFromHTMLKeepsOneBlankLineForStackedBreaks(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<p style="margin:0">Спасибо за покупку.<br><br><br>Внимание!<br>Строка</p>`)
	require.Len(t, doc.Blocks, 1)
	kinds := []InlineKind{}
	for _, inline := range doc.Blocks[0].Inlines {
		kinds = append(kinds, inline.Kind)
	}
	assert.Equal(t, []InlineKind{InlineText, InlineBreak, InlineBreak, InlineText, InlineBreak, InlineText}, kinds)
}

func TestWithoutQuotedTailDropsTheQuoteAndItsAttribution(t *testing.T) {
	t.Parallel()
	plain := FromText("Thanks, Thursday works.\n\nOn Tue, Ivan wrote:\n> Can we meet?\n> > Earlier")
	assert.Equal(t, "Thanks, Thursday works.", plain.WithoutQuotedTail().Markdown())

	html := FromHTML(`<p>Sure.</p><p>Вт, 22 сент. 2026 г. в 10:00, Иван пишет:</p><blockquote>Созвонимся?</blockquote>`)
	assert.Equal(t, "Sure.", html.WithoutQuotedTail().Markdown())

	// A quote in the middle of a message is part of what it says.
	inline := FromHTML(`<p>You said:</p><blockquote>ship it</blockquote><p>Agreed.</p>`)
	assert.Equal(t, inline.Markdown(), inline.WithoutQuotedTail().Markdown())
	// A message that is only a quote keeps it.
	only := FromText("> just a quote")
	assert.Len(t, only.WithoutQuotedTail().Blocks, 1)
}

func TestOnlyLinkFindsABlockThatIsOneLink(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<p><a href="https://ex.example/a">Read more</a></p>
<p>See <a href="https://ex.example/b">the plan</a>.</p>
<p><a href="https://ex.example/c">one</a> <a href="https://ex.example/d">two</a></p>`)
	require.Len(t, doc.Blocks, 3)

	link, ok := doc.Blocks[0].OnlyLink()
	assert.True(t, ok)
	assert.Equal(t, "Read more", link.Text)
	_, ok = doc.Blocks[1].OnlyLink()
	assert.False(t, ok, "a link inside a sentence is not the whole block")
	_, ok = doc.Blocks[2].OnlyLink()
	assert.False(t, ok, "two links are not one")
}

func TestWithoutEchoesDropsRepeatedLinksAndTheSubject(t *testing.T) {
	t.Parallel()
	doc := FromHTML(`<p><a href="https://t.example/1"><img src="https://cdn.example/logo.png" alt="Brand Plus"></a></p>
<p style="margin-top:16px"><a href="https://t.example/2">Brand Plus</a></p>
<h2><a href="https://t.example/3">Special price until  December 1</a></h2>
<p>Thanks for staying with us.</p>`)
	require.Len(t, doc.Blocks, 4)

	tidy := doc.WithoutEchoes("Special price until December 1")
	require.Len(t, tidy.Blocks, 2)
	assert.Equal(t, "Brand Plus", plainText(tidy.Blocks[0].Inlines))
	assert.Equal(t, "Thanks for staying with us.", plainText(tidy.Blocks[1].Inlines))
	assert.Equal(t, doc.Stats, tidy.Stats)
	assert.Len(t, doc.Blocks, 4, "the original document is left alone")
}

func TestWithoutEchoesKeepsWhatTheMessageSays(t *testing.T) {
	t.Parallel()
	// Text that is not a link stays, even said twice.
	twice := FromHTML(`<p>Thank you!</p><p>Thank you!</p>`)
	assert.Len(t, twice.WithoutEchoes("Hi").Blocks, 2)

	// A link after other content is not a repeat of the block before that.
	apart := FromHTML(`<p><a href="https://t.example/1">Shop</a></p><ul><li>x</li></ul><p><a href="https://t.example/2">Shop</a></p>`)
	assert.Len(t, apart.WithoutEchoes("Hi").Blocks, 3)

	// A message that only says its subject keeps it.
	only := FromHTML(`<p>Lunch at 1?</p>`)
	assert.Len(t, only.WithoutEchoes("Lunch at 1?").Blocks, 1)

	// The subject far down the message is part of the text.
	far := FromHTML(`<p>a</p><p>b</p><p>c</p><p>d</p><p>Weekly digest</p>`)
	assert.Len(t, far.WithoutEchoes("Weekly digest").Blocks, 5)
}

func TestWithoutEchoesKeepsTheGapOfADroppedBlock(t *testing.T) {
	t.Parallel()
	doc := &Document{Blocks: []Block{
		{Kind: BlockParagraph, Inlines: []Inline{{Kind: InlineText, Text: "Intro"}}},
		{Kind: BlockParagraph, SpaceBefore: true, Inlines: []Inline{{Kind: InlineText, Text: "News"}}},
		{Kind: BlockParagraph, Inlines: []Inline{{Kind: InlineText, Text: "Body"}}},
	}}
	tidy := doc.WithoutEchoes("News")
	require.Len(t, tidy.Blocks, 2)
	assert.True(t, tidy.Blocks[1].SpaceBefore, "the gap above the dropped block stays above the next one")
}
