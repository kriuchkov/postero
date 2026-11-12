package tui

import (
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/kriuchkov/postero/internal/config"
)

// aiBlockState is the AI REPLY block at the bottom of W (spec-rw §3.6).
type aiBlockState int

const (
	// aiHidden: no block.
	aiHidden aiBlockState = iota
	// aiRequest: the ❯ input has the keyboard (A, or ask again).
	aiRequest
	// aiGenerating: the request was sent; a spinner shows until it lands.
	aiGenerating
	// aiDone: the draft was inserted above the quote.
	aiDone
	// aiFailed: the request failed; the error shows in the block.
	aiFailed
)

// The AI block's fixed texts (spec-rw §3.6).
const (
	aiRequestPlaceholder = "e.g. politely accept and ask for the agenda"
	aiExplainRequest     = "The draft goes above the quote; your own text is not changed."
	aiExplainDone        = "The draft above was written from this request and put above the quote. " +
		"Your own text is left as is — edit as usual."
	statusAIInserted   = "AI draft inserted"
	errAINotConfigured = "AI drafting is not configured — add an ai provider/template in config"
	statusAICancelled  = "AI reply cancelled"
	// aiBlockRowsFull is the expanded box: a border row, the title, the
	// request, the explanation and the bottom border.
	aiBlockRowsFull = 5
	// aiCollapseBelow is the editor height under which an inserted draft's
	// block folds to one row.
	aiCollapseBelow = 12
	// forwardedMarker starts the forwarded message in a forward's body.
	forwardedMarker = "---------- Forwarded message ----------"
)

// openReplyWithAIBlock is A from B, D or R (D38): today's checks, then the
// reply exactly as r opens it, with the AI block asking for the request.
func (m Model) openReplyWithAIBlock() Model {
	selected, ok := m.selectedMessage()
	if !ok {
		m.setError("Select a message before generating an AI reply")
		return m
	}
	if m.assistant == nil {
		m.setError(errAINotConfigured)
		return m
	}
	m.openReply(selected, false, "Reply")
	m.composeEditing = false
	m.applyComposeFocus()
	m.openAIBlock(true)
	return m
}

// openAIBlock puts the block in the request state with the ❯ input focused:
// empty when A was pressed outside compose (fromList), otherwise prefilled
// with the last request for "ask again".
func (m *Model) openAIBlock(fromList bool) {
	if m.composeOriginal == nil || m.aiBlock == aiGenerating {
		// A answers replies only (D43); a running request is cancelled with
		// esc, not replaced.
		return
	}
	if m.assistant == nil {
		// As from B, D and R: refuse at once (D38).
		m.setError(errAINotConfigured)
		return
	}
	m.aiBlock = aiRequest
	value := m.aiInstruction
	if fromList {
		value = ""
	}
	m.aiPromptInput.SetValue(value)
	m.aiPromptInput.CursorEnd()
	m.aiPromptInput.Focus()
	m.clearStatus()
	m.layoutCompose()
}

// submitAIBlock sends the request typed into the block (enter).
func (m Model) submitAIBlock() (tea.Model, tea.Cmd) {
	m.aiPromptInput.Blur()
	label := "AI reply"
	if m.aiPromptReplyAll {
		label = "AI reply-all"
	}
	return m, m.startAIBlockGeneration(m.aiPromptInput.Value(), label, "Generating "+label+"…")
}

// startAIBlockGeneration sends instruction for the reply being written and
// shows the block generating. The request the block showed until now is
// kept, so cancelling this one puts it back.
func (m *Model) startAIBlockGeneration(instruction, label, status string) tea.Cmd {
	m.aiShownRequest = m.aiInstruction
	m.aiInstruction = strings.TrimSpace(instruction)
	m.prepareAIGeneration(label)
	m.aiBlock = aiGenerating
	m.aiError = ""
	m.layoutCompose()
	m.setStatus(status)
	return m.withAILoadingIndicator(m.generateReplyAIText(m.aiInstruction, m.aiTemplate, m.aiPromptReplyAll))
}

// cancelAIRequest is esc on the request or while it runs (D41): the block
// goes back to what it showed before (the last insertion, the last error, or
// nothing), and a result still on its way is ignored (D40).
func (m *Model) cancelAIRequest() {
	if m.aiBlock == aiGenerating {
		m.aiRequestToken++
		m.finishAIGeneration()
		// The block goes back to the draft (or the error) it showed, and
		// so to the request that draft came from (spec-rw §3.6).
		m.aiInstruction = m.aiShownRequest
	}
	m.aiPromptInput.Blur()
	switch {
	case m.aiInserted != "":
		m.aiBlock = aiDone
		// Done shows the request its draft came from, whatever was asked
		// (or failed) since.
		m.aiInstruction = m.aiInsertedFrom
	case m.aiError != "":
		m.aiBlock = aiFailed
	default:
		m.aiBlock = aiHidden
	}
	m.layoutCompose()
	m.setStatus(statusAICancelled)
}

// hideAIBlock is esc on a shown block (its `esc hide`).
func (m *Model) hideAIBlock() {
	m.aiBlock = aiHidden
	m.aiPromptInput.Blur()
	m.layoutCompose()
}

// resetAIBlock forgets the block of the compose session that ends; a request
// still running for it is dropped.
func (m *Model) resetAIBlock() {
	if m.aiBlock == aiGenerating {
		m.aiRequestToken++
		m.finishAIGeneration()
	}
	m.aiBlock = aiHidden
	m.aiInstruction = ""
	m.aiShownRequest = ""
	m.aiInserted = ""
	m.aiInsertedFrom = ""
	m.aiError = ""
	m.aiTemplate = ""
	m.aiPromptReplyAll = false
	m.aiPromptInput.Blur()
	m.aiPromptInput.SetValue("")
}

// applyAIReply inserts a generated reply into the body (spec-rw §3.6): above
// the quote and the signature, never over the user's text; "ask again"
// replaces the previous insertion only while it is unchanged. The body is
// then focused in normal mode with the cursor after the inserted text.
func (m *Model) applyAIReply(subject, body string) {
	value, line, col := insertAIDraft(m.bodyInput.Value(), m.aiInserted, body)
	m.aiInserted = strings.TrimSpace(body)
	m.aiInsertedFrom = m.aiInstruction
	m.setBodyValueAt(value, line, col)
	m.activeDraft.Body = value
	if strings.TrimSpace(m.activeDraft.Subject) == "" && strings.TrimSpace(subject) != "" {
		m.activeDraft.Subject = strings.TrimSpace(subject)
		m.subjectInput.SetValue(m.activeDraft.Subject)
	}
	m.aiBlock = aiDone
	m.aiError = ""
	m.composeEditing = false
	m.focusIndex = focusBody
	m.applyComposeFocus()
	m.layoutCompose()
	m.setOK(statusAIInserted)
}

// insertAIDraft puts text into value above the quote and the signature and
// returns the new value with the cursor position (logical line, rune column)
// at the end of the inserted text. When previous (the last insertion) is
// still in value unchanged it is replaced in place instead.
func insertAIDraft(value, previous, text string) (string, int, int) {
	text = strings.TrimSpace(text)
	textLines := strings.Split(text, "\n")
	lines := strings.Split(value, "\n")
	boundary := quoteBoundaryLine(value)
	if previous = strings.TrimSpace(previous); previous != "" {
		// Only the user's region is searched, and only a single whole-line
		// match counts: the same text in the quote, inside a line, or twice
		// is not known to be the insertion, and the user's text is never
		// rewritten (D39).
		region := value
		if boundary >= 0 {
			region = strings.Join(lines[:boundary], "\n")
		}
		if at, ok := soleLineMatch(region, previous); ok {
			out := value[:at] + text + value[at+len(previous):]
			end := value[:at] + text
			return out, strings.Count(end, "\n"), len([]rune(end[strings.LastIndex(end, "\n")+1:]))
		}
	}

	if boundary < 0 {
		boundary = len(lines)
	}
	signature := boundary
	for index := range boundary {
		if lines[index] == "-- " {
			signature = index
			break
		}
	}
	userEnd := 0
	for index := range signature {
		if strings.TrimSpace(lines[index]) != "" {
			userEnd = index + 1
		}
	}

	var out []string
	var cursorLine int
	if userEnd == 0 {
		// Nothing typed yet: the draft starts the body, one blank line above
		// the signature or the quote.
		first := 0
		for first < len(lines) && strings.TrimSpace(lines[first]) == "" {
			first++
		}
		out = append(out, textLines...)
		cursorLine = len(textLines) - 1
		if first < len(lines) {
			out = append(out, "")
			out = append(out, lines[first:]...)
		}
	} else {
		out = append(out, lines[:userEnd]...)
		out = append(out, "")
		out = append(out, textLines...)
		cursorLine = len(out) - 1
		out = append(out, lines[userEnd:]...)
	}
	return strings.Join(out, "\n"), cursorLine, len([]rune(textLines[len(textLines)-1]))
}

// soleLineMatch is the byte offset of needle in haystack when it occurs
// there exactly once as whole lines (starting a line and ending one).
func soleLineMatch(haystack, needle string) (int, bool) {
	found, count := -1, 0
	for from := 0; from <= len(haystack)-len(needle); {
		at := strings.Index(haystack[from:], needle)
		if at < 0 {
			break
		}
		at += from
		end := at + len(needle)
		if (at == 0 || haystack[at-1] == '\n') && (end == len(haystack) || haystack[end] == '\n') {
			found = at
			count++
		}
		from = at + 1
	}
	return found, count == 1
}

// quoteBoundaryLine is the index of the logical line where the quote starts:
// the reply attribution (`On … wrote:`), the first line starting with `>`, or
// the forwarded-message marker. It is -1 when the body has no quote.
func quoteBoundaryLine(value string) int {
	for index, line := range strings.Split(value, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, ">"),
			strings.HasPrefix(trimmed, "On ") && strings.HasSuffix(trimmed, "wrote:"),
			trimmed == forwardedMarker:
			return index
		}
	}
	return -1
}

// providerLabel names the AI provider the reply template uses, for the
// block's title: the reply template's provider, else the only configured
// provider, else "".
func providerLabel(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	if template, ok := cfg.AI.Templates[strings.TrimSpace(cfg.AI.DefaultReplyTemplate)]; ok {
		if provider := strings.TrimSpace(template.Provider); provider != "" {
			return provider
		}
	}
	if len(cfg.AI.Providers) == 1 {
		names := make([]string, 0, 1)
		for name := range cfg.AI.Providers {
			names = append(names, name)
		}
		sort.Strings(names)
		return names[0]
	}
	return ""
}

// renderAIBlock draws the block at width cells: the 5-row box, or the
// one-row form when collapsed (spec-rw §3.6).
func renderAIBlock(m Model, width int, collapsed bool) []string {
	if width <= 0 {
		return nil
	}
	if collapsed {
		return []string{renderAIBlockRow(m, width)}
	}
	contentW := max(width-6, 0)
	// The faint frame with a 1-column margin outside on both sides.
	frame := roundedFrame([]string{aiBlockTitle(m), aiBlockPrompt(m, contentW), aiBlockExplanation(m)},
		max(width-2, 4), frameStyle{color: m.styles.Palette.Faint, pad: 1, tail: "…"})
	rows := strings.Split(frame, "\n")
	for i, row := range rows {
		rows[i] = " " + row + " "
	}
	return rows
}

// aiBlockTitle is the block's first row: `AI REPLY   openai · ` and the
// keys of the state.
func aiBlockTitle(m Model) string {
	p := m.styles.Palette
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	accent := lipgloss.NewStyle().Foreground(p.Highlight)
	title := lipgloss.NewStyle().Foreground(p.SubText).Bold(true).Render("AI REPLY") + muted.Render("   ")
	if provider := providerLabel(m.config); provider != "" {
		title += muted.Render(provider + " " + glyphDot + " ")
	}
	return title + aiBlockKeys(m, accent, muted)
}

// aiBlockKeys are the inline hints of the block's state: the key in accent,
// the words muted.
func aiBlockKeys(m Model, accent, muted lipgloss.Style) string {
	return strings.Join(aiBlockKeyHints(m, accent, muted), muted.Render(" "+glyphDot+" "))
}

// aiBlockKeyHints are aiBlockKeys one hint at a time, so a narrow row can
// drop whole hints.
func aiBlockKeyHints(m Model, accent, muted lipgloss.Style) []string {
	switch m.aiBlock {
	case aiRequest:
		return []string{accent.Render("enter") + muted.Render(" generate"), accent.Render("esc") + muted.Render(" cancel")}
	case aiGenerating:
		return []string{accent.Render(loadingFrames[m.aiLoadingFrame%len(loadingFrames)]) + muted.Render(" writing…")}
	case aiHidden, aiDone, aiFailed:
	}
	return []string{accent.Render("A") + muted.Render(" ask again"), accent.Render("esc") + muted.Render(" hide")}
}

// aiBlockPrompt is the ❯ row: the focused input while the request is typed,
// the request sent otherwise.
func aiBlockPrompt(m Model, width int) string {
	p := m.styles.Palette
	prompt := lipgloss.NewStyle().Foreground(p.Highlight).Render(glyphPrompt + " ")
	if m.aiBlock == aiRequest {
		input := m.aiPromptInput
		fitComposeInput(&input, aiPromptWidth(m, width+6, false))
		return prompt + input.View()
	}
	return prompt + lipgloss.NewStyle().Foreground(p.Text).Render(ansi.Truncate(sanitizeCellText(m.aiInstruction), max(width-2, 0), "…"))
}

// aiBlockExplanation is the block's third row.
func aiBlockExplanation(m Model) string {
	p := m.styles.Palette
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	switch m.aiBlock {
	case aiRequest:
		return muted.Render(aiExplainRequest)
	case aiDone:
		return muted.Render(aiExplainDone)
	case aiFailed:
		return lipgloss.NewStyle().Foreground(p.Danger).Render(glyphCross + " " + sanitizeCellText(m.aiError))
	case aiHidden, aiGenerating:
	}
	return ""
}

// aiPromptWidth is the width the ❯ input is drawn at in a block width cells
// wide: the box's content less `❯ ` and the cursor cell, or the room the
// collapsed row leaves. layoutCompose sizes the stored input with it, so the
// input windows its value at the width it is drawn at.
func aiPromptWidth(m Model, width int, collapsed bool) int {
	if collapsed {
		left, right := aiBlockRowEnds(m, width)
		return max(width-lipgloss.Width(left)-lipgloss.Width(right)-len(keyLineGap)-1, 1)
	}
	return max(width-6-lipgloss.Width(glyphPrompt+" ")-1, 1)
}

// aiBlockRowRequestMin is what the collapsed row keeps for the request
// before its right end gives way.
const aiBlockRowRequestMin = 12

// aiBlockRowEnds are the collapsed row's fixed ends at width cells:
// ` AI REPLY   ❯ ` and the provider with the state's keys. When the request
// would get fewer than aiBlockRowRequestMin cells, the right end gives way a
// whole segment at a time: the provider, then the first key hint, then all
// of it. A hint is never cut (spec-rw §3.6).
func aiBlockRowEnds(m Model, width int) (string, string) {
	p := m.styles.Palette
	muted := lipgloss.NewStyle().Foreground(p.SubText)
	accent := lipgloss.NewStyle().Foreground(p.Highlight)
	left := " " + lipgloss.NewStyle().Foreground(p.SubText).Bold(true).Render("AI REPLY") + "   " + accent.Render(glyphPrompt+" ")
	hints := aiBlockKeyHints(m, accent, muted)
	sep := muted.Render(" " + glyphDot + " ")
	var rights []string
	if provider := providerLabel(m.config); provider != "" {
		rights = append(rights, muted.Render(provider)+sep+strings.Join(hints, sep)+" ")
	}
	rights = append(rights, strings.Join(hints, sep)+" ", hints[len(hints)-1]+" ", "")
	need := aiBlockRowRequestMin
	if m.aiBlock != aiRequest {
		need = min(need, max(lipgloss.Width(sanitizeCellText(m.aiInstruction)), 1))
	}
	for _, right := range rights {
		if width-lipgloss.Width(left)-lipgloss.Width(right)-len(keyLineGap) >= need {
			return left, right
		}
	}
	return left, ""
}

// renderAIBlockRow is the collapsed block: one row with no border.
func renderAIBlockRow(m Model, width int) string {
	p := m.styles.Palette
	text := lipgloss.NewStyle().Foreground(p.Text)

	left, right := aiBlockRowEnds(m, width)
	room := width - lipgloss.Width(left) - lipgloss.Width(right) - len(keyLineGap)
	request := sanitizeCellText(m.aiInstruction)
	if m.aiBlock == aiFailed {
		request = glyphCross + " " + sanitizeCellText(m.aiError)
	}
	if room > 0 && m.aiBlock == aiRequest {
		input := m.aiPromptInput
		fitComposeInput(&input, aiPromptWidth(m, width, true))
		left += input.View()
	} else if room > 0 {
		style := text
		if m.aiBlock == aiFailed {
			style = lipgloss.NewStyle().Foreground(p.Danger)
		}
		left += style.Render(ansi.Truncate(request, room, "…"))
	}
	if lipgloss.Width(left)+lipgloss.Width(right) > width {
		return ansi.Truncate(left+right, width, "")
	}
	return padCells(left, width-lipgloss.Width(right)) + right
}
