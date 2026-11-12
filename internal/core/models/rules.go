package models

import "strings"

// MailRule files incoming mail. Every non-empty condition must match (a
// case-insensitive substring; ListOnly requires a mailing-list message), then
// every action applies. A rule without conditions matches nothing — a
// catch-all that archives the whole inbox is never what was meant.
type MailRule struct {
	Name     string
	From     string
	To       string
	Subject  string
	Account  string
	ListOnly bool

	Label    string
	Archive  bool
	MarkRead bool
	Spam     bool
	Star     bool
}

// Matches reports whether the rule applies to a message.
func (r MailRule) Matches(message *Message) bool {
	if message == nil || (r.From == "" && r.To == "" && r.Subject == "" && r.Account == "" && !r.ListOnly) {
		return false
	}
	recipients := strings.Join(append(append([]string{}, message.To...), message.Cc...), ",")
	switch {
	case r.From != "" && !containsFold(message.From, r.From),
		r.To != "" && !containsFold(recipients, r.To),
		r.Subject != "" && !containsFold(message.Subject, r.Subject),
		r.Account != "" && !strings.EqualFold(message.AccountID, r.Account),
		r.ListOnly && message.Meta.Unsubscribe == nil:
		return false
	}
	return true
}

// Apply performs the rule's actions on a message.
func (r MailRule) Apply(message *Message) {
	if label := strings.TrimSpace(r.Label); label != "" && !HasLabel(message.Labels, label) {
		message.Labels = append(message.Labels, label)
	}
	if r.Archive {
		message.Labels = withoutLabel(message.Labels, string(MailboxInbox))
		if !HasLabel(message.Labels, string(MailboxArchive)) {
			message.Labels = append(message.Labels, string(MailboxArchive))
		}
	}
	if r.Spam {
		message.IsSpam, message.Flags.Junk = true, true
		message.Labels = withoutLabel(message.Labels, string(MailboxInbox))
		if !HasLabel(message.Labels, string(MailboxSpam)) {
			message.Labels = append(message.Labels, string(MailboxSpam))
		}
	}
	if r.MarkRead {
		message.IsRead, message.Flags.Seen = true, true
	}
	if r.Star {
		message.IsStarred, message.Flags.Flagged = true, true
	}
}

// ApplyRules runs every matching rule on a message, in order, and returns the
// names of the rules that applied.
func ApplyRules(rules []MailRule, message *Message) []string {
	var applied []string
	for _, rule := range rules {
		if rule.Matches(message) {
			rule.Apply(message)
			applied = append(applied, rule.Name)
		}
	}
	return applied
}

func withoutLabel(labels []string, remove string) []string {
	kept := labels[:0:0]
	for _, label := range labels {
		if !strings.EqualFold(strings.TrimSpace(label), remove) {
			kept = append(kept, label)
		}
	}
	return kept
}

// RuleReport says what running rules over stored mail did (or would do).
type RuleReport struct {
	// Considered is how many messages the scope held.
	Considered int
	// Changed is how many messages the rules changed (or would change).
	Changed int
	// ByRule counts the changed messages per rule name.
	ByRule map[string]int
	// Examples are the subjects of a few changed messages, per rule.
	Examples map[string][]string
}
