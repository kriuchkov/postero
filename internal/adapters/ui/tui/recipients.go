package tui

import (
	"context"
	"net/mail"
	"strings"
	"unicode"
)

// knownAddressLimit bounds the completion candidates kept per compose session.
const knownAddressLimit = 500

// maxRecipientSuggestions is how many completions the hint shows.
const maxRecipientSuggestions = 3

// loadKnownAddresses fetches the completion candidates once per compose
// session. It is a single local query over address columns.
func (m *Model) loadKnownAddresses() {
	m.knownAddresses = nil
	if m.service == nil {
		return
	}
	addresses, err := m.service.KnownAddresses(context.Background(), knownAddressLimit)
	if err == nil {
		m.knownAddresses = addresses
	}
}

// recipientToken is the address being typed: the text after the last comma.
func recipientToken(value string) string {
	if comma := strings.LastIndex(value, ","); comma >= 0 {
		value = value[comma+1:]
	}
	return strings.TrimSpace(value)
}

// recipientSuggestions are the known addresses that complete the one being
// typed — matching the start of the address or of a word in the name — minus
// the ones already on the line and the user's own.
func (m Model) recipientSuggestions() []string {
	if !m.composeEditing || m.focusIndex != 1 {
		return nil
	}
	token := strings.ToLower(recipientToken(m.toInput.Value()))
	if token == "" {
		return nil
	}
	skip := map[string]bool{}
	for _, own := range m.accountEmails {
		skip[strings.ToLower(own)] = true
	}
	for _, present := range m.activeDraftRecipients() {
		skip[strings.ToLower(present)] = true
	}

	var suggestions []string
	for _, candidate := range m.knownAddresses {
		parsed, err := mail.ParseAddress(candidate)
		if err != nil || skip[strings.ToLower(parsed.Address)] || !completes(parsed, token) {
			continue
		}
		suggestions = append(suggestions, candidate)
		if len(suggestions) == maxRecipientSuggestions {
			break
		}
	}
	return suggestions
}

func completes(address *mail.Address, token string) bool {
	if strings.HasPrefix(strings.ToLower(address.Address), token) {
		return true
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(address.Name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if strings.HasPrefix(word, token) {
			return true
		}
	}
	return false
}

func (m Model) activeDraftRecipients() []string {
	var addresses []string
	for raw := range strings.SplitSeq(m.toInput.Value(), ",") {
		if parsed, err := mail.ParseAddress(strings.TrimSpace(raw)); err == nil {
			addresses = append(addresses, parsed.Address)
		}
	}
	return addresses
}

// completeRecipient replaces the address being typed with the first
// suggestion and leaves the cursor ready for the next one.
func (m *Model) completeRecipient() bool {
	suggestions := m.recipientSuggestions()
	if len(suggestions) == 0 {
		return false
	}
	value := m.toInput.Value()
	prefix := ""
	if comma := strings.LastIndex(value, ","); comma >= 0 {
		prefix = strings.TrimRight(value[:comma+1], " ") + " "
	}
	m.toInput.SetValue(prefix + suggestions[0] + ", ")
	m.toInput.CursorEnd()
	if m.activeDraft != nil {
		m.activeDraft.To = trimRecipients(strings.Split(m.toInput.Value(), ","))
	}
	return true
}

// recipientHint renders the suggestions for the compose hint row.
func (m Model) recipientHint() string {
	suggestions := m.recipientSuggestions()
	if len(suggestions) == 0 {
		return ""
	}
	return "tab " + strings.Join(suggestions, " · ")
}
