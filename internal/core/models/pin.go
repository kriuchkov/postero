package models

import "slices"

// SortPinnedFirst moves the pinned messages ahead of the others and keeps the
// order within each group: what SearchCriteria.PinnedFirst asks of a store
// that sorts in memory.
func SortPinnedFirst(messages []*Message) {
	slices.SortStableFunc(messages, func(a, b *Message) int {
		return pinRank(a) - pinRank(b)
	})
}

func pinRank(msg *Message) int {
	if msg != nil && msg.IsPinned {
		return 0
	}
	return 1
}
