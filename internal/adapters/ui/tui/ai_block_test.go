package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

func aiBlockModel(t *testing.T) (Model, *draftAssistantStub) {
	t.Helper()
	service := &messageServiceStub{inbox: sampleMessages()}
	assistant := &draftAssistantStub{response: &models.GeneratedDraft{Subject: "Re: Subject 1", Body: "Sure, that works."}}
	m := testModelWithService(service)
	m.assistant = assistant
	m.config = &config.Config{AI: config.AIConfig{
		DefaultReplyTemplate: "reply",
		Templates:            map[string]config.AITemplateConfig{"reply": {Provider: "openai"}},
	}}
	m.width, m.height = 120, 40
	m.state = stateList
	return m, assistant
}

// generateFromBlock types instruction into the open AI block, sends it and
// feeds the assistant's answer back.
func generateFromBlock(t *testing.T, m Model, instruction string) Model {
	t.Helper()
	require.Equal(t, aiRequest, m.aiBlock)
	m.aiPromptInput.SetValue(instruction)
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	require.Equal(t, aiGenerating, m.aiBlock)
	return updateModel(t, m, cmd())
}

func TestReplyAIKeyOpensComposeWithBlock(t *testing.T) {
	m, assistant := aiBlockModel(t)

	m = updateModel(t, m, keyRune('A'))

	require.Equal(t, stateCompose, m.state, "A opens the reply, as r does")
	assert.Equal(t, aiRequest, m.aiBlock, "the AI block asks for the request first")
	assert.True(t, m.aiPromptInput.Focused())
	assert.Empty(t, m.aiPromptInput.Value())
	require.NotNil(t, m.activeDraft)
	assert.Equal(t, "Re: Subject 1", m.activeDraft.Subject)
	assert.Contains(t, m.activeDraft.Body, "> Body 1", "the reply quotes the message")
	require.NotNil(t, m.composeOriginal)
	assert.Equal(t, "msg-1", m.composeOriginal.ID)
	assert.Empty(t, assistant.requests, "nothing is sent before enter")
	assert.NotContains(t, ansi.Strip(m.View()), "Reply with AI", "no popup any more")
}

func TestReplyAIKeyWithoutAssistantErrors(t *testing.T) {
	m, _ := aiBlockModel(t)
	m.assistant = nil

	m = updateModel(t, m, keyRune('A'))

	assert.Equal(t, stateList, m.state)
	assert.Equal(t, aiHidden, m.aiBlock)
	assert.Contains(t, m.statusMessage, "not configured")
}

func TestAIBlockSubmitInsertsAboveQuote(t *testing.T) {
	m, assistant := aiBlockModel(t)
	m = updateModel(t, m, keyRune('r'))
	require.True(t, m.composeEditing)
	m = typeString(t, m, "Hi Sender,")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.False(t, m.composeEditing)

	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "Politely decline and suggest next week")

	require.Len(t, assistant.requests, 1)
	request := assistant.requests[0]
	assert.Equal(t, "reply", request.Mode)
	assert.Equal(t, "Politely decline and suggest next week", request.Instruction)
	require.NotNil(t, request.Original)
	assert.Equal(t, "msg-1", request.Original.ID)

	body := m.bodyInput.Value()
	assert.Equal(t, body, m.activeDraft.Body)
	user := strings.Index(body, "Hi Sender,")
	generated := strings.Index(body, "Sure, that works.")
	quote := strings.Index(body, "wrote:")
	require.GreaterOrEqual(t, user, 0, "the user's text is kept")
	assert.Less(t, user, generated, "the draft goes after the user's text")
	assert.Less(t, generated, quote, "and above the quote")
	assert.Equal(t, aiDone, m.aiBlock)
	assert.Equal(t, statusAIInserted, m.statusMessage)
	assert.False(t, m.composeEditing, "normal mode on the body")
	assert.Equal(t, focusBody, m.focusIndex)
	assert.Equal(t, strings.Count(body[:generated], "\n"), m.bodyInput.Line(), "the cursor sits on the inserted text")
}

func TestAIBlockEscCancelsRequestThenHides(t *testing.T) {
	m, assistant := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, aiHidden, m.aiBlock, "esc on the request cancels it")
	assert.Equal(t, statusAICancelled, m.statusMessage)
	assert.Equal(t, stateCompose, m.state, "compose stays open")
	assert.Empty(t, assistant.requests)

	// While a request runs esc cancels it; its late answer is ignored.
	m = updateModel(t, m, keyRune('A'))
	m.aiPromptInput.SetValue("shorter")
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, aiGenerating, m.aiBlock)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, aiHidden, m.aiBlock)
	before := m.bodyInput.Value()
	m = updateModel(t, m, cmd())
	assert.Equal(t, before, m.bodyInput.Value(), "a cancelled request inserts nothing")

	// A shown block hides on esc before compose closes.
	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "accept")
	require.Equal(t, aiDone, m.aiBlock)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.Equal(t, aiHidden, m.aiBlock)
	assert.Equal(t, stateCompose, m.state)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	assert.True(t, m.composeDiscardArmed, "then esc arms the discard of the changed draft")
}

func TestAIBlockAskAgainReplacesUnchangedInsertion(t *testing.T) {
	m, assistant := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "accept")
	require.Contains(t, m.bodyInput.Value(), "Sure, that works.")

	m = updateModel(t, m, keyRune('A'))
	require.Equal(t, aiRequest, m.aiBlock, "A asks again")
	assert.Equal(t, "accept", m.aiPromptInput.Value(), "prefilled with the last request")
	assistant.response = &models.GeneratedDraft{Body: "Second answer."}
	m = generateFromBlock(t, m, "accept, shorter")

	body := m.bodyInput.Value()
	assert.NotContains(t, body, "Sure, that works.", "the unchanged insertion is replaced")
	assert.Equal(t, 1, strings.Count(body, "Second answer."))
	assert.Contains(t, body, "wrote:")
}

func TestAIBlockAskAgainKeepsEditedInsertion(t *testing.T) {
	m, assistant := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "accept")

	// The user edits the inserted text.
	edited := strings.Replace(m.bodyInput.Value(), "Sure, that works.", "Sure, that works for me.", 1)
	m.bodyInput.SetValue(edited)
	m.activeDraft.Body = edited

	m = updateModel(t, m, keyRune('A'))
	assistant.response = &models.GeneratedDraft{Body: "Second answer."}
	m = generateFromBlock(t, m, "again")

	body := m.bodyInput.Value()
	assert.Contains(t, body, "Sure, that works for me.", "an edited insertion is the user's text now")
	assert.Contains(t, body, "Second answer.")
	assert.Less(t, strings.Index(body, "Second answer."), strings.Index(body, "wrote:"))
}

func TestAIBlockLateResultIgnoredAfterClose(t *testing.T) {
	m, _ := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))
	m.aiPromptInput.SetValue("accept")
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	late := cmd()

	// Close compose (esc cancels the request, esc again closes; the
	// draft is unchanged so nothing is armed), then open a new reply.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateList, m.state)
	m = updateModel(t, m, keyRune('r'))
	before := m.bodyInput.Value()

	m = updateModel(t, m, late)
	assert.Equal(t, before, m.bodyInput.Value(), "a result for a closed compose never lands in another draft")
	assert.Equal(t, aiHidden, m.aiBlock)

	// The draft key alone also guards: a result carrying the current token
	// but another session is dropped.
	stale := aiReplyTextMsg{token: m.aiRequestToken, draftKey: m.composeSession - 1, body: "stale"}
	m.aiBlock = aiGenerating
	m = updateModel(t, m, stale)
	assert.NotContains(t, m.bodyInput.Value(), "stale")
}

func TestAIBlockRendersStates(t *testing.T) {
	m, _ := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))

	view := ansi.Strip(m.View())
	rows := strings.Split(view, "\n")
	require.Len(t, rows, m.height)
	assert.Contains(t, view, "AI REPLY   openai · enter generate · esc cancel")
	assert.Contains(t, view, "❯ "+aiRequestPlaceholder[:1], "the placeholder shows in the empty input")
	assert.Contains(t, view, aiExplainRequest)
	assert.Equal(t, " enter generate   esc cancel", strings.TrimRight(rows[len(rows)-1], " "))

	m.aiPromptInput.SetValue("accept")
	m, _ = updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	view = ansi.Strip(m.View())
	assert.Regexp(t, `AI REPLY   openai · [\x{2800}-\x{28FF}] writing…`, view)
	assert.Contains(t, view, "❯ accept")

	m.aiBlock = aiFailed
	m.aiError = "quota exceeded"
	view = ansi.Strip(m.View())
	assert.Contains(t, view, "AI REPLY   openai · A ask again · esc hide")
	assert.Contains(t, view, "✗ quota exceeded")

	m.aiBlock = aiDone
	view = ansi.Strip(m.View())
	assert.Contains(t, view, "A ask again · esc hide")
	assert.Contains(t, view, "The draft above was written from this request")
	for index, row := range strings.Split(view, "\n") {
		assert.LessOrEqual(t, ansi.StringWidth(row), m.width, "row %d", index)
	}
}

func TestAIBlockCollapsesOnLowTerminal(t *testing.T) {
	m, _ := aiBlockModel(t)
	m.width, m.height = 160, 24
	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "accept")
	require.Equal(t, aiDone, m.aiBlock)

	g := composeGeom(m)
	assert.True(t, g.aiCollapsed)
	assert.Equal(t, 1, g.aiRows)
	assert.GreaterOrEqual(t, g.editor, aiCollapseBelow)
	rows := strings.Split(ansi.Strip(m.View()), "\n")
	require.Len(t, rows, 24)
	block := rows[len(rows)-3]
	assert.True(t, strings.HasPrefix(block, " AI REPLY   ❯ accept"), "one row: %q", block)
	assert.True(t, strings.HasSuffix(block, "openai · A ask again · esc hide "), "one row: %q", block)
	assert.Empty(t, strings.TrimSpace(rows[len(rows)-2]), "a blank row above the key line")
	assert.NotContains(t, strings.Join(rows, "\n"), "╭")

	m.height = 40
	assert.False(t, composeGeom(m).aiCollapsed, "a tall terminal keeps the box")
}

func TestAIDraftGoesAboveSignature(t *testing.T) {
	value := "\n\n-- \nAnna\n\nOn Tue, Anna wrote:\n> hi"
	out, line, col := insertAIDraft(value, "", "Generated text.")
	assert.Equal(t, "Generated text.\n\n-- \nAnna\n\nOn Tue, Anna wrote:\n> hi", out)
	assert.Equal(t, 0, line)
	assert.Equal(t, len([]rune("Generated text.")), col)

	value = "Hello,\n\n-- \nAnna\n\nOn Tue, Anna wrote:\n> hi"
	out, line, _ = insertAIDraft(value, "", "Line one.\nLine two.")
	assert.Equal(t, "Hello,\n\nLine one.\nLine two.\n\n-- \nAnna\n\nOn Tue, Anna wrote:\n> hi", out)
	assert.Equal(t, 3, line, "the cursor ends on the last inserted line")

	// A new message with only a signature.
	out, _, _ = insertAIDraft("\n\n-- \nAnna", "", "Draft.")
	assert.Equal(t, "Draft.\n\n-- \nAnna", out)

	// A forward: the marker is the boundary.
	out, _, _ = insertAIDraft("FYI\n\n"+forwardedMarker+"\nFrom: x", "", "See below.")
	assert.Equal(t, "FYI\n\nSee below.\n\n"+forwardedMarker+"\nFrom: x", out)
}

// TestAIBlockCancelledAskAgainKeepsShownRequest: esc on an ask again that is
// running puts the block back to the draft it showed and to the request
// that draft came from.
func TestAIBlockCancelledAskAgainKeepsShownRequest(t *testing.T) {
	m, _ := aiBlockModel(t)
	m = updateModel(t, m, keyRune('A'))
	m = generateFromBlock(t, m, "accept")
	require.Equal(t, aiDone, m.aiBlock)

	m = updateModel(t, m, keyRune('A'))
	m.aiPromptInput.SetValue("decline politely")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, aiGenerating, m.aiBlock)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	assert.Equal(t, aiDone, m.aiBlock)
	assert.Equal(t, "accept", m.aiInstruction, "the request of the draft still inserted")
	assert.Contains(t, ansi.Strip(m.View()), glyphPrompt+" accept")
	assert.NotContains(t, ansi.Strip(m.View()), "decline politely")

	// S4-R5: an ask again that failed, then a cancelled one, still leads
	// back to the request of the draft that is inserted.
	failAskAgain := func(m Model) Model {
		t.Helper()
		assistant, ok := m.assistant.(*draftAssistantStub)
		require.True(t, ok)
		assistant.err = assert.AnError
		m = updateModel(t, m, keyRune('A'))
		m = generateFromBlock(t, m, "decline politely")
		require.Equal(t, aiFailed, m.aiBlock)
		require.Equal(t, "decline politely", m.aiInstruction, "the failure shows the request that failed")
		assistant.err = nil
		return m
	}
	assertShowsAccept := func(m Model, path string) {
		t.Helper()
		assert.Equal(t, aiDone, m.aiBlock, path)
		assert.Equal(t, "accept", m.aiInstruction, path)
		view := ansi.Strip(m.View())
		assert.Contains(t, view, glyphPrompt+" accept", path)
		assert.NotContains(t, view, "decline politely", path)
		assert.NotContains(t, view, "third try", path)
	}

	// The failure, then A and esc on the request.
	failed := failAskAgain(m)
	cancelled := updateModel(t, updateModel(t, failed, keyRune('A')), tea.KeyMsg{Type: tea.KeyEsc})
	assertShowsAccept(cancelled, "A, esc on the request")

	// The failure, then A, enter and esc while it runs.
	failed = updateModel(t, failed, keyRune('A'))
	failed.aiPromptInput.SetValue("third try")
	failed = updateModel(t, failed, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, aiGenerating, failed.aiBlock)
	cancelled = updateModel(t, failed, tea.KeyMsg{Type: tea.KeyEsc})
	assertShowsAccept(cancelled, "A, enter, esc while it runs")
}

// TestInsertAIDraftNeverRewritesOtherCopies: ask again replaces the previous
// insertion only as the single whole-line copy above the quote; a copy in
// the quote, or a second one in the user's text, is left alone.
func TestInsertAIDraftNeverRewritesOtherCopies(t *testing.T) {
	quote := "On Tue, Anna wrote:\n> Hi\nSure."

	// The insertion was edited away; the quote still has the same line.
	value := "Sure, that works for me.\n\n" + quote
	out, _, _ := insertAIDraft(value, "Sure.", "New.")
	assert.True(t, strings.HasSuffix(out, quote), "the quote is not rewritten:\n%s", out)
	assert.Contains(t, out, "Sure, that works for me.")
	assert.Contains(t, out, "New.")

	// The user typed the same text the insertion had: two copies, neither
	// is known to be the insertion.
	value = "Sure.\n\nSure.\n\n" + quote
	out, _, _ = insertAIDraft(value, "Sure.", "New.")
	assert.Equal(t, 2, strings.Count(strings.TrimSuffix(out, quote), "Sure."), "both copies stay:\n%s", out)
	assert.Contains(t, out, "New.")

	// Inside a longer line of the user's it is not the insertion either.
	value = "I said Sure. yesterday\n\n" + quote
	out, _, _ = insertAIDraft(value, "Sure.", "New.")
	assert.Contains(t, out, "I said Sure. yesterday")

	// The single unchanged copy above the quote is replaced in place.
	value = "Hi\n\nSure.\n\n" + quote
	out, _, _ = insertAIDraft(value, "Sure.", "New.")
	assert.Equal(t, "Hi\n\nNew.\n\n"+quote, out)
}

// TestReplyAIKeyInComposeWithoutAssistantErrors: inside a reply, A refuses
// at once without an assistant, as it does from B, D and R (D38).
func TestReplyAIKeyInComposeWithoutAssistantErrors(t *testing.T) {
	m, _ := aiBlockModel(t)
	m.assistant = nil
	m = updateModel(t, m, keyRune('r'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateCompose, m.state)

	m = updateModel(t, m, keyRune('A'))
	assert.Equal(t, aiHidden, m.aiBlock, "no request box")
	assert.Equal(t, statusKindError, m.statusKind)
	assert.Contains(t, m.statusMessage, "AI drafting is not configured")
}

// TestReplyAICommandInComposeWithoutSelectionSendsNothing: `:reply-ai` in an
// open reply whose list lost its selection fails with the selection error
// and never asks the assistant.
func TestReplyAICommandInComposeWithoutSelectionSendsNothing(t *testing.T) {
	m, assistant := aiBlockModel(t)
	m = updateModel(t, m, keyRune('r'))
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	require.Equal(t, stateCompose, m.state)
	m.messages = nil

	m = updateModel(t, m, keyRune(':'))
	require.True(t, m.commandActive)
	m.searchInput.SetValue("reply-ai")
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	m = updateModel(t, m, cmd())

	assert.Empty(t, assistant.requests, "no request is sent")
	assert.Equal(t, statusKindError, m.statusKind)
	assert.Equal(t, "Select a message before generating an AI reply", m.statusMessage)
	assert.Equal(t, aiHidden, m.aiBlock)
	assert.Equal(t, stateCompose, m.state, "the reply stays open")
}

// TestAIBlockCollapsedRowKeepsTheRequest: at 40 columns the collapsed row
// keeps the label and the request; the provider and then whole key hints
// give way, never part of one (spec-rw §3.6).
func TestAIBlockCollapsedRowKeepsTheRequest(t *testing.T) {
	m, _ := aiBlockModel(t)
	m.aiBlock = aiDone
	m.aiInstruction = "accept and confirm the meeting time"
	for _, width := range []int{160, 60, 40, 30} {
		row := ansi.Strip(renderAIBlockRow(m, width))
		assert.LessOrEqual(t, lipgloss.Width(row), width)
		assert.True(t, strings.HasPrefix(row, " AI REPLY   ❯ acc"), "%d: %q", width, row)
		assert.Equal(t, strings.Count(row, "esc"), strings.Count(row, "esc hide"), "%d: a hint is never cut: %q", width, row)
		assert.Equal(t, strings.Count(row, "A as"), strings.Count(row, "A ask again"), "%d: a hint is never cut: %q", width, row)
	}
	assert.Contains(t, ansi.Strip(renderAIBlockRow(m, 160)), "A ask again · esc hide")
	assert.NotContains(t, ansi.Strip(renderAIBlockRow(m, 40)), "openai", "the provider goes first")
}
