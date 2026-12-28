package maildoc

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// gapThreshold is the vertical space, in CSS pixels, that becomes one blank
// line in the reader. Tighter spacing (a label sitting 8px above its value)
// stays on consecutive lines; more is never more than one blank line.
const gapThreshold = 12

// defaultFontPx converts em/rem lengths, as a browser does with its default
// 16px font.
const defaultFontPx = 16

var cssLength = regexp.MustCompile(`^(-?\d*\.?\d+)(px|pt|em|rem|%)?$`)

// defaultMargins are the vertical margins a browser gives elements before any
// stylesheet applies (as top/bottom pixel pairs). Mail builders usually reset
// them inline or in a <style> block, which is read too.
func defaultMargins(tag string) (float64, float64, bool) {
	switch tag {
	case "p", "ul", "ol", tagQuote, tagPre, "dl":
		return defaultFontPx, defaultFontPx, true
	case "h1":
		return 21, 21, true
	case "h2":
		return 20, 20, true
	case "h3", "h4", "h5", "h6":
		return 19, 19, true
	case "hr":
		return 8, 8, true
	}
	return 0, 0, false
}

func isBlockLevel(tag string) bool {
	switch tag {
	case "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", tagQuote, tagPre, tagTable, "hr", "td", "th":
		return true
	}
	return isBlockElement(tag)
}

// margins holds the vertical margins a stylesheet rule sets for a tag.
type margins struct {
	top, bottom       float64
	hasTop, hasBottom bool
}

// verticalSpace is the space an element puts above and below its content: its
// margins (inline style, else a <style> rule for its tag, else the browser
// default) plus its padding.
func (p *htmlParser) verticalSpace(node *html.Node) (float64, float64) {
	top, bottom, _ := defaultMargins(node.Data)
	if rule, ok := p.sheet[node.Data]; ok {
		if rule.hasTop {
			top = rule.top
		}
		if rule.hasBottom {
			bottom = rule.bottom
		}
	}
	declarations := parseDeclarations(attr(node, "style"))
	if m := boxSides(declarations, "margin"); m.hasTop || m.hasBottom {
		if m.hasTop {
			top = m.top
		}
		if m.hasBottom {
			bottom = m.bottom
		}
	}
	padding := boxSides(declarations, "padding")
	return top + padding.top, bottom + padding.bottom
}

// spacerHeight reports an element that exists only to push content apart: a
// cell or block with a height, no text and no images ("<td height=24>&nbsp;").
func spacerHeight(node *html.Node) (float64, bool) {
	switch node.Data {
	case "td", "th", "tr", tagDiv, "p", tagTable:
	default:
		return 0, false
	}
	height, ok := cssPixels(attr(node, "height"))
	if value, set := parseDeclarations(attr(node, "style"))["height"]; set {
		height, ok = cssPixels(value)
	}
	if !ok || height <= 0 || strings.TrimSpace(textOf(node)) != "" || containsElement(node, tagImg) {
		return 0, false
	}
	return height, true
}

func containsElement(node *html.Node, tag string) bool {
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && (child.Data == tag || containsElement(child, tag)) {
			return true
		}
	}
	return false
}

// boxSides reads the vertical sides of a margin or padding: the shorthand
// ("24px 0", "0 0 16px") and the -top/-bottom longhands, later ones winning.
func boxSides(declarations map[string]string, property string) margins {
	var sides margins
	if value, ok := declarations[property]; ok {
		values := strings.Fields(value)
		if len(values) > 0 {
			sides.top, sides.hasTop = cssPixels(values[0])
			sides.bottom, sides.hasBottom = sides.top, sides.hasTop
		}
		if len(values) > 2 {
			sides.bottom, sides.hasBottom = cssPixels(values[2])
		}
	}
	if value, ok := declarations[property+"-top"]; ok {
		sides.top, sides.hasTop = cssPixels(value)
	}
	if value, ok := declarations[property+"-bottom"]; ok {
		sides.bottom, sides.hasBottom = cssPixels(value)
	}
	return sides
}

// parseDeclarations splits an inline style into lowercase property → value.
func parseDeclarations(style string) map[string]string {
	declarations := map[string]string{}
	for declaration := range strings.SplitSeq(strings.ToLower(style), ";") {
		property, value, ok := strings.Cut(declaration, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "!important"))
		declarations[strings.TrimSpace(property)] = value
	}
	return declarations
}

// cssPixels converts a CSS length to pixels. Percentages and auto count as
// zero; anything unparsable is not a length.
func cssPixels(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	if value == "auto" {
		return 0, true
	}
	match := cssLength.FindStringSubmatch(value)
	if match == nil {
		return 0, false
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	switch match[2] {
	case "pt":
		number *= 4.0 / 3.0
	case "em", "rem":
		number *= defaultFontPx
	case "%":
		number = 0
	}
	return max(number, 0), true
}

// sheetMargins reads the vertical margins that top-level <style> rules set on
// bare tag selectors ("p { margin: 0 }", "h1, h2 { margin: 0 0 8px }").
// Rules inside @media and other at-blocks are skipped: they apply to some
// screens only, and the reader is not one of them.
func sheetMargins(root *html.Node) map[string]margins {
	sheet := map[string]margins{}
	var walk func(node *html.Node)
	walk = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && child.Data == tagStyle && child.FirstChild != nil {
				for _, rule := range topLevelRules(child.FirstChild.Data) {
					sides := boxSides(parseDeclarations(rule.body), "margin")
					if !sides.hasTop && !sides.hasBottom {
						continue
					}
					for selector := range strings.SplitSeq(strings.ToLower(rule.selectors), ",") {
						tag := strings.TrimSpace(selector)
						if _, _, known := defaultMargins(tag); known {
							sheet[tag] = mergeMargins(sheet[tag], sides)
						}
					}
				}
				continue
			}
			walk(child)
		}
	}
	walk(root)
	return sheet
}

func mergeMargins(current, next margins) margins {
	if next.hasTop {
		current.top, current.hasTop = next.top, true
	}
	if next.hasBottom {
		current.bottom, current.hasBottom = next.bottom, true
	}
	return current
}

type cssRule struct {
	selectors string
	body      string
}

// topLevelRules splits a stylesheet into its top-level rules, skipping
// comments and everything nested in an at-block.
func topLevelRules(css string) []cssRule {
	var rules []cssRule
	depth, start, inAtBlock := 0, 0, false
	for i := 0; i < len(css); i++ {
		switch {
		case strings.HasPrefix(css[i:], "/*"):
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return rules
			}
			i += end + 3
			if depth == 0 {
				start = i + 1
			}
		case css[i] == '{':
			if depth == 0 {
				inAtBlock = strings.HasPrefix(strings.TrimSpace(css[start:i]), "@")
				if !inAtBlock {
					rules = append(rules, cssRule{selectors: css[start:i]})
				}
				start = i + 1
			}
			depth++
		case css[i] == '}':
			depth--
			if depth == 0 {
				if !inAtBlock && len(rules) > 0 {
					rules[len(rules)-1].body = css[start:i]
				}
				start = i + 1
			}
			depth = max(depth, 0)
		}
	}
	return rules
}
