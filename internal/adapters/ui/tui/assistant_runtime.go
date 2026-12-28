package tui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
)

type aiDraftGeneratedMsg struct {
	token          int // the aiRequestToken of the request that produced it
	draft          *models.Message
	title          string
	status         string
	focusIndex     int
	composeEditing bool
}

type aiDraftFailedMsg struct {
	token int
	err   error
}

type aiCommandOptions struct {
	template    string
	instruction string
}

func parseCommandPrompt(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	parts := strings.Fields(trimmed)
	if len(parts) == 0 {
		return "", ""
	}
	command := strings.ToLower(parts[0])
	argument := strings.TrimSpace(strings.TrimPrefix(trimmed, parts[0]))
	return command, argument
}

func parseAICommandOptions(raw string) (aiCommandOptions, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return aiCommandOptions{}, nil
	}

	parts := strings.Fields(trimmed)
	if len(parts) == 0 {
		return aiCommandOptions{}, nil
	}

	first := parts[0]
	switch {
	case strings.HasPrefix(first, "--template="):
		value := strings.TrimSpace(strings.TrimPrefix(first, "--template="))
		if value == "" {
			return aiCommandOptions{}, errors.New("template name is required after --template")
		}
		return aiCommandOptions{template: value, instruction: strings.TrimSpace(strings.Join(parts[1:], " "))}, nil
	case strings.HasPrefix(first, "-t="):
		value := strings.TrimSpace(strings.TrimPrefix(first, "-t="))
		if value == "" {
			return aiCommandOptions{}, errors.New("template name is required after -t")
		}
		return aiCommandOptions{template: value, instruction: strings.TrimSpace(strings.Join(parts[1:], " "))}, nil
	case strings.HasPrefix(first, "template="):
		value := strings.TrimSpace(strings.TrimPrefix(first, "template="))
		if value == "" {
			return aiCommandOptions{}, errors.New("template name is required after template=")
		}
		return aiCommandOptions{template: value, instruction: strings.TrimSpace(strings.Join(parts[1:], " "))}, nil
	case first == "--template" || first == "-t":
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			return aiCommandOptions{}, errors.Errorf("template name is required after %s", first)
		}
		return aiCommandOptions{
			template:    strings.TrimSpace(parts[1]),
			instruction: strings.TrimSpace(strings.Join(parts[2:], " ")),
		}, nil
	default:
		return aiCommandOptions{instruction: trimmed}, nil
	}
}

func (m Model) generateComposeAIDraft(options aiCommandOptions) tea.Cmd {
	if m.assistant == nil {
		token := m.aiRequestToken
		return func() tea.Msg {
			return aiDraftFailedMsg{token: token, err: errors.New("AI drafting is not configured")}
		}
	}

	accountID := strings.TrimSpace(m.defaultAcctID)
	from := strings.TrimSpace(m.defaultFrom)
	var draft *models.Message
	if m.activeDraft != nil {
		draft = cloneMessage(m.activeDraft)
		accountID = firstNonEmptyTrimmed(draft.AccountID, accountID)
		from = firstNonEmptyTrimmed(draft.From, from, m.senderForAccount(accountID))
	} else {
		draft = &models.Message{
			AccountID: accountID,
			From:      firstNonEmptyTrimmed(from, m.senderForAccount(accountID)),
			To:        []string{},
			Cc:        []string{},
			Bcc:       []string{},
		}
	}

	request := models.GenerateDraftRequest{
		Mode:        "compose",
		Template:    strings.TrimSpace(options.template),
		AccountID:   accountID,
		From:        draft.From,
		To:          append([]string(nil), draft.To...),
		Cc:          append([]string(nil), draft.Cc...),
		Bcc:         append([]string(nil), draft.Bcc...),
		Subject:     strings.TrimSpace(draft.Subject),
		Body:        strings.TrimSpace(draft.Body),
		Instruction: strings.TrimSpace(options.instruction),
	}

	token := m.aiRequestToken
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), aiRequestTimeout)
		defer cancel()
		generated, err := m.assistant.GenerateDraft(ctx, request)
		if err != nil {
			return aiDraftFailedMsg{token: token, err: err}
		}
		if generated == nil {
			return aiDraftFailedMsg{token: token, err: errors.New("the assistant returned no draft")}
		}
		draft.Subject = firstNonEmptyTrimmed(generated.Subject, draft.Subject)
		draft.Body = generated.Body
		draft.AccountID = firstNonEmptyTrimmed(draft.AccountID, accountID)
		draft.From = firstNonEmptyTrimmed(draft.From, from, m.senderForAccount(draft.AccountID))
		return aiDraftGeneratedMsg{
			token:          token,
			draft:          draft,
			title:          "AI Compose",
			status:         "AI draft ready",
			focusIndex:     focusBody,
			composeEditing: true,
		}
	}
}

// aiReplyTextMsg is the text the assistant wrote for the reply open in
// compose; the AI block inserts it above the quote (D39).
type aiReplyTextMsg struct {
	token    int // the aiRequestToken of the request that produced it
	draftKey int // the composeSession it was asked for (D40)
	subject  string
	body     string
}

// aiRequestTimeout bounds one GenerateDraft call (D40).
const aiRequestTimeout = 2 * time.Minute

// generateReplyAIText asks the assistant for a reply to the message the open
// reply answers. The result lands as aiReplyTextMsg; it never opens compose.
func (m Model) generateReplyAIText(instruction, template string, replyAll bool) tea.Cmd {
	token := m.aiRequestToken
	if m.assistant == nil {
		return func() tea.Msg {
			return aiDraftFailedMsg{token: token, err: errors.New("AI drafting is not configured")}
		}
	}
	if m.composeOriginal == nil || m.activeDraft == nil {
		return func() tea.Msg {
			return aiDraftFailedMsg{token: token, err: errors.New("Select a message before generating an AI reply")}
		}
	}

	original := cloneMessage(m.composeOriginal)
	accountID := firstNonEmptyTrimmed(m.activeDraft.AccountID, original.AccountID, m.defaultAcctID)
	from := firstNonEmptyTrimmed(m.activeDraft.From, m.senderForAccount(accountID), m.defaultFrom)
	request := models.GenerateDraftRequest{
		Mode:        "reply",
		Template:    strings.TrimSpace(template),
		AccountID:   accountID,
		From:        from,
		Subject:     strings.TrimSpace(original.Subject),
		Body:        strings.TrimSpace(original.Body),
		Instruction: strings.TrimSpace(instruction),
		ReplyAll:    replyAll,
		Original:    original,
	}
	assistant := m.assistant
	draftKey := m.composeSession
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), aiRequestTimeout)
		defer cancel()
		generated, err := assistant.GenerateDraft(ctx, request)
		if err != nil {
			return aiDraftFailedMsg{token: token, err: err}
		}
		if generated == nil {
			return aiDraftFailedMsg{token: token, err: errors.New("the assistant returned no draft")}
		}
		return aiReplyTextMsg{token: token, draftKey: draftKey, subject: generated.Subject, body: generated.Body}
	}
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
