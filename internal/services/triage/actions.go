package triage

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
)

// Kinds of action the model may suggest. Everything else — sending, deleting,
// forwarding, approving — is outside triage's vocabulary and is dropped.
const (
	kindArchive     = "archive"
	kindLabel       = "label"
	kindSnooze      = "snooze"
	kindMarkRead    = "mark_read"
	kindUnsubscribe = "unsubscribe"
	kindDraftReply  = "draft_reply"
)

const (
	// maxActionsPerMessage and maxTotalActions bound what one answer can do,
	// so a model steered by one message cannot bury the inbox in proposals.
	maxActionsPerMessage = 2
	maxTotalActions      = 40
	// maxRawActions bounds how much of a runaway answer is even looked at.
	maxRawActions = 200
	// maxResponseBytes bounds the answer as a whole.
	maxResponseBytes = 1 << 20

	maxReasonRunes = 300
	maxLabelRunes  = 64
	maxReplyRunes  = 8000
	// maxSnoozeAhead keeps a snooze from hiding mail for good.
	maxSnoozeAhead = 366 * 24 * time.Hour
	// quoteRunes bounds model-chosen text echoed into TriageReport.Skipped.
	quoteRunes = 64
)

// modelResponse is the only shape the model may answer with. Actions is a
// pointer so an answer without the list is told apart from an empty one.
type modelResponse struct {
	Actions *[]modelAction `json:"actions"`
}

type modelAction struct {
	MessageID string `json:"message_id"`
	Kind      string `json:"kind"`
	Label     string `json:"label,omitempty"`
	Until     string `json:"until,omitempty"`
	Reason    string `json:"reason"`
	ReplyBody string `json:"reply_body,omitempty"`
}

// plannedAction is an action that passed validation, resolved to a real
// message id.
type plannedAction struct {
	alias     string
	messageID string
	kind      string
	proposal  models.ProposalKind
	label     string
	until     time.Time
	reason    string
	replyBody string
}

// parseResponse reads the model's answer strictly: one JSON object, bare or as
// the only content of a ```json fence, with no unknown fields and nothing after
// it. A model that answers with anything else has not done what it was asked,
// and guessing at its meaning is how injected text becomes an action.
func parseResponse(raw string) ([]modelAction, error) {
	if len(raw) > maxResponseBytes {
		return nil, errors.Errorf("triage: model output is larger than %d bytes", maxResponseBytes)
	}
	payload, err := unfence(raw)
	if err != nil {
		return nil, err
	}

	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	var response modelResponse
	if err := decoder.Decode(&response); err != nil {
		return nil, errors.Wrap(err, "triage: parse model output")
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("triage: model output continues after the JSON object")
	}
	if response.Actions == nil {
		return nil, errors.New(`triage: model output has no "actions" list`)
	}
	return *response.Actions, nil
}

// unfence returns the JSON payload of an answer that is either bare JSON or a
// single fenced block tagged json (or untagged). Prose around a fence, a second
// fence or a fence in another language is rejected.
func unfence(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("triage: model returned nothing")
	}
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed, nil
	}

	opening, rest, ok := strings.Cut(trimmed, "\n")
	if !ok {
		return "", errors.New("triage: model output is an unterminated code fence")
	}
	if tag := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(opening, "```"))); tag != "" && tag != "json" {
		return "", errors.Errorf("triage: model output is fenced as %s, not json", strconv.Quote(clip(tag)))
	}
	body, ok := strings.CutSuffix(strings.TrimSpace(rest), "```")
	if !ok {
		return "", errors.New("triage: model output is an unterminated code fence")
	}
	if strings.Contains(body, "```") {
		return "", errors.New("triage: model output holds more than one code fence")
	}
	return strings.TrimSpace(body), nil
}

// planActions validates the model's actions and keeps those triage may file.
// Each dropped action is explained in the returned list.
func planActions(
	actions []modelAction,
	shown []shownMessage,
	policy models.AgentPolicy,
	now time.Time,
) ([]plannedAction, []string) {
	ids := make(map[string]string, len(shown))
	for _, entry := range shown {
		ids[entry.alias] = entry.message.ID
	}

	var skipped []string
	if len(actions) > maxRawActions {
		skipped = append(skipped, fmt.Sprintf("%d actions beyond the first %d ignored", len(actions)-maxRawActions, maxRawActions))
		actions = actions[:maxRawActions]
	}

	maxTotal := min(len(shown)*maxActionsPerMessage, maxTotalActions)
	perMessage := make(map[string]int, len(shown))
	seen := make(map[string]bool)
	plan := make([]plannedAction, 0, min(len(actions), maxTotal))

	for i, raw := range actions {
		action, err := validateAction(raw, ids, policy, now)
		if err == nil {
			key := action.alias + "\x00" + action.kind
			switch {
			case seen[key]:
				err = errors.New("duplicate of an earlier action")
			case perMessage[action.alias] >= maxActionsPerMessage:
				err = errors.Errorf("more than %d actions for one message", maxActionsPerMessage)
			case len(plan) >= maxTotal:
				err = errors.Errorf("more than %d actions in one run", maxTotal)
			default:
				seen[key] = true
				perMessage[action.alias]++
				plan = append(plan, action)
				continue
			}
		}
		skipped = append(skipped, fmt.Sprintf("action %d (%s on %s): %v", i+1, quote(raw.Kind), quote(raw.MessageID), err))
	}
	return plan, skipped
}

// validateAction checks one action against the messages shown, the closed set
// of kinds and the policy. The message id must be an alias the prompt used:
// an answer that names any other mail — a real id lifted from a message body,
// another account's mail — is exactly what an injection would try.
func validateAction(raw modelAction, ids map[string]string, policy models.AgentPolicy, now time.Time) (plannedAction, error) {
	alias := strings.TrimSpace(raw.MessageID)
	messageID, ok := ids[alias]
	if !ok {
		return plannedAction{}, errors.New("not one of the messages shown")
	}
	action := plannedAction{alias: alias, messageID: messageID, kind: strings.ToLower(strings.TrimSpace(raw.Kind))}

	action.reason = cleanLine(raw.Reason, maxReasonRunes)
	if action.reason == "" {
		return plannedAction{}, errors.New("no reason given")
	}

	if action.kind == kindDraftReply {
		if !policy.Allows(models.AgentTierDraft) {
			return plannedAction{}, errors.New("the agent policy does not grant drafting")
		}
		body, err := cleanReply(raw.ReplyBody)
		if err != nil {
			return plannedAction{}, err
		}
		action.replyBody = body
		return action, nil
	}

	proposal, ok := organizeKind(action.kind)
	if !ok {
		return plannedAction{}, errors.New("not a kind triage may suggest")
	}
	action.proposal = proposal
	if !policy.Allows(models.AgentTierOrganize) {
		return plannedAction{}, errors.New("the agent policy does not grant organizing")
	}
	// Triage only proposes. Under a policy that applies organize actions at
	// once, filing one would act on the mailbox without a human, so it is
	// dropped instead. Unsubscribe is always a proposal.
	if proposal != models.ProposalUnsubscribe && !policy.ApproveOrganize {
		return plannedAction{}, errors.New("the agent policy would apply it without approval")
	}

	var err error
	switch action.kind {
	case kindLabel:
		action.label, err = validateLabel(raw.Label)
	case kindSnooze:
		action.until, err = validateUntil(raw.Until, now)
	}
	if err != nil {
		return plannedAction{}, err
	}
	return action, nil
}

// organizeKind maps an action kind to the proposal it files. Send is not in
// the map: a send is asked for through RequestSend, which triage never calls.
func organizeKind(kind string) (models.ProposalKind, bool) {
	switch kind {
	case kindArchive:
		return models.ProposalArchive, true
	case kindLabel:
		return models.ProposalLabel, true
	case kindSnooze:
		return models.ProposalSnooze, true
	case kindMarkRead:
		return models.ProposalMarkRead, true
	case kindUnsubscribe:
		return models.ProposalUnsubscribe, true
	default:
		return "", false
	}
}

// validateLabel accepts a user tag only. Labels double as mailbox membership
// here — "outbox" queues mail for sending, "trash" and "spam" move it, and
// ai-draft marks what an agent may edit and ask to send — so a label that names
// any of them would be an action wearing a label's clothes.
func validateLabel(raw string) (string, error) {
	label := strings.TrimSpace(raw)
	switch {
	case label == "":
		return "", errors.New("label is empty")
	case utf8.RuneCountInString(label) > maxLabelRunes:
		return "", errors.Errorf("label is longer than %d characters", maxLabelRunes)
	case strings.IndexFunc(label, func(r rune) bool { return unicode.IsControl(r) || isInvisible(r) }) >= 0:
		return "", errors.New("label holds control or invisible characters")
	case strings.HasPrefix(label, `\`) || strings.HasPrefix(label, "$"):
		// IMAP system flags and keywords ($Junk, \Deleted) are not tags.
		return "", errors.Errorf("label %s is reserved", strconv.Quote(label))
	case models.IsSystemMailboxLabel(label) || strings.EqualFold(label, models.AgentDraftLabel):
		return "", errors.Errorf("label %s is reserved", strconv.Quote(label))
	}
	return label, nil
}

func validateUntil(raw string, now time.Time) (time.Time, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return time.Time{}, errors.New("snooze needs an until time")
	}
	until, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, errors.New("until is not an RFC 3339 time")
	}
	if !until.After(now) {
		return time.Time{}, errors.New("until is not in the future")
	}
	if until.After(now.Add(maxSnoozeAhead)) {
		return time.Time{}, errors.New("until is more than a year away")
	}
	return until, nil
}

// cleanReply keeps a reply body readable for the person approving it: line
// breaks survive, control and invisible characters (which can make a draft
// read differently from what it says) do not.
func cleanReply(raw string) (string, error) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\r", "\n")
	body := strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r), isInvisible(r):
			return -1
		default:
			return r
		}
	}, normalized))
	if body == "" {
		return "", errors.New("draft_reply needs a reply_body")
	}
	if utf8.RuneCountInString(body) > maxReplyRunes {
		return "", errors.Errorf("reply_body is longer than %d characters", maxReplyRunes)
	}
	return body, nil
}

// cleanLine folds model text onto one bounded line with no control or
// invisible characters, for fields a human reads in a list.
func cleanLine(raw string, maxRunes int) string {
	stripped := strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r), isInvisible(r):
			return -1
		default:
			return r
		}
	}, raw)
	line := strings.Join(strings.Fields(stripped), " ")
	if runes := []rune(line); len(runes) > maxRunes {
		line = strings.TrimSpace(string(runes[:maxRunes]))
	}
	return line
}

// isInvisible reports characters that render as nothing but change how text
// reads: zero-width characters and bidi controls.
func isInvisible(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F, // zero width space … right-to-left mark
		r >= 0x202A && r <= 0x202E, // bidi embedding and override
		r >= 0x2060 && r <= 0x2064, // word joiner, invisible operators
		r >= 0x2066 && r <= 0x2069, // bidi isolates
		r == 0x00AD, r == 0x180E, r == 0xFEFF:
		return true
	default:
		return false
	}
}

// quote renders model- or mail-chosen text for TriageReport.Skipped: bounded and
// escaped, so it cannot forge extra report lines or hide characters.
func quote(text string) string {
	return strconv.Quote(clip(text))
}

func clip(text string) string {
	if runes := []rune(text); len(runes) > quoteRunes {
		return string(runes[:quoteRunes]) + "..."
	}
	return text
}
