package message

import (
	"context"
	"net/mail"
	"slices"
	"strings"

	"github.com/kriuchkov/postero/internal/core/models"
)

// addressScanLimit bounds how much recent mail the address list is built from.
const addressScanLimit = 2000

// sentWeight counts a recipient of your own mail above a sender who wrote to
// you: people you write to are who you will write to next.
const sentWeight = 3

// addressLister is an optional store capability: listing the address columns
// of recent mail without loading bodies. The sqlite store implements it.
type addressLister interface {
	RecentAddresses(ctx context.Context, limit int) ([]models.AddressUse, error)
}

// KnownAddresses ranks the addresses of recent mail — recipients of sent mail
// above senders — for completing recipients.
func (s *Service) KnownAddresses(ctx context.Context, limit int) ([]string, error) {
	uses, err := s.recentAddressUses(ctx)
	if err != nil {
		return nil, err
	}

	type entry struct {
		display string
		score   int
		order   int
	}
	entries := map[string]*entry{}
	add := func(raw string, weight, order int) {
		parsed, err := mail.ParseAddress(strings.TrimSpace(raw))
		if err != nil || parsed.Address == "" {
			return
		}
		key := strings.ToLower(parsed.Address)
		current, ok := entries[key]
		if !ok {
			current = &entry{display: parsed.Address, order: order}
			entries[key] = current
		}
		// The first sighting may have been a bare address in another case
		// ("ANNA@example.com"); a named one still replaces it.
		if parsed.Name != "" && strings.EqualFold(current.display, parsed.Address) {
			current.display = (&mail.Address{Name: parsed.Name, Address: parsed.Address}).String()
		}
		current.score += weight
	}
	for order, use := range uses {
		if use.Sent {
			for _, recipient := range use.Recipients {
				add(recipient, sentWeight, order)
			}
			continue
		}
		add(use.From, 1, order)
	}

	ranked := make([]*entry, 0, len(entries))
	for _, e := range entries {
		ranked = append(ranked, e)
	}
	slices.SortFunc(ranked, func(a, b *entry) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return a.order - b.order // more recent first
	})
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	result := make([]string, len(ranked))
	for i, e := range ranked {
		result[i] = strings.ReplaceAll(e.display, `"`, "")
	}
	return result, nil
}

func (s *Service) recentAddressUses(ctx context.Context) ([]models.AddressUse, error) {
	if lister, ok := s.repository.(addressLister); ok {
		return lister.RecentAddresses(ctx, addressScanLimit)
	}
	messages, err := s.repository.Search(ctx, models.SearchCriteria{Limit: addressScanLimit})
	if err != nil {
		return nil, err
	}
	uses := make([]models.AddressUse, 0, len(messages))
	for _, msg := range messages {
		uses = append(uses, models.AddressUse{
			From:       msg.From,
			Recipients: append(append([]string{}, msg.To...), msg.Cc...),
			Sent:       models.HasLabel(msg.Labels, string(models.MailboxSent)),
		})
	}
	return uses, nil
}
