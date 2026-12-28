package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSortPinnedFirstKeepsTheOrderWithinEachGroup(t *testing.T) {
	t.Parallel()
	messages := []*Message{{ID: "new"}, {ID: "pinned-new", IsPinned: true}, nil, {ID: "old"}, {ID: "pinned-old", IsPinned: true}}
	SortPinnedFirst(messages)
	ids := make([]string, 0, len(messages))
	for _, msg := range messages {
		if msg == nil {
			ids = append(ids, "<nil>")
			continue
		}
		ids = append(ids, msg.ID)
	}
	assert.Equal(t, []string{"pinned-new", "pinned-old", "new", "<nil>", "old"}, ids)
}
