// Package rules runs filing rules over mail already in the store. Sync files
// new mail as it arrives; this is for mail that came before a rule existed.
package rules

import (
	"context"
	"slices"
	"strings"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

const (
	// pageSize is how many messages are read from the store at a time.
	pageSize = 200
	// examplesPerRule bounds the subjects a report quotes per rule.
	examplesPerRule = 3
)

// Service implements ports.RuleApplier over a message store.
type Service struct {
	store ports.MessageRepository
}

// NewService returns a rule applier over the store.
func NewService(store ports.MessageRepository) *Service {
	return &Service{store: store}
}

// ApplyRules runs the rules over every message in scope. With dryRun nothing
// is saved: the report says what would change. Trashed mail is never touched.
func (s *Service) ApplyRules(
	ctx context.Context,
	rules []models.MailRule,
	scope models.SearchCriteria,
	dryRun bool,
) (models.RuleReport, error) {
	report := models.RuleReport{ByRule: map[string]int{}, Examples: map[string][]string{}}
	if len(rules) == 0 {
		return report, nil
	}
	notDeleted := false
	scope.IsDeleted = &notDeleted
	scope.Limit = pageSize

	// Page by offset over a snapshot of ids first: saving a changed message
	// can move it out of the scope (archiving it out of the inbox), which
	// would shift the pages under a live offset.
	var ids []string
	for offset := 0; ; offset += pageSize {
		scope.Offset = offset
		page, err := s.store.Search(ctx, scope)
		if err != nil {
			return report, errors.Wrap(err, "list messages")
		}
		for _, msg := range page {
			ids = append(ids, msg.ID)
		}
		if len(page) < pageSize {
			break
		}
	}

	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		msg, err := s.store.GetByID(ctx, id)
		if err != nil || msg == nil {
			continue // removed since the listing
		}
		report.Considered++
		before := state(msg)
		applied := models.ApplyRules(rules, msg)
		if len(applied) == 0 || state(msg) == before {
			continue
		}
		report.Changed++
		for _, name := range applied {
			report.ByRule[name]++
			if len(report.Examples[name]) < examplesPerRule {
				report.Examples[name] = append(report.Examples[name], msg.Subject)
			}
		}
		if dryRun {
			continue
		}
		if err := s.store.Save(ctx, msg); err != nil {
			return report, errors.Wrapf(err, "save message %s", msg.ID)
		}
	}
	return report, nil
}

// state is what a rule can change about a message, for telling a real change
// from a rule that matched mail already filed.
func state(msg *models.Message) string {
	labels := append([]string(nil), msg.Labels...)
	slices.Sort(labels)
	flags := []bool{msg.IsRead, msg.IsSpam, msg.IsStarred}
	out := ""
	var outSb99 strings.Builder
	for _, label := range labels {
		outSb99.WriteString(label + "\x00")
	}
	out += outSb99.String()
	var outSb102 strings.Builder
	for _, flag := range flags {
		if flag {
			outSb102.WriteString("1")
		} else {
			outSb102.WriteString("0")
		}
	}
	out += outSb102.String()
	return out
}
