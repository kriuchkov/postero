package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

func TestDocCacheServesAMessageUntilItChanges(t *testing.T) {
	m := testModel()
	msg := &models.Message{ID: "m1", Subject: "Hello", HTML: "<p>first</p>"}

	first := m.getFilteredDocument(msg)
	assert.Same(t, first, m.getFilteredDocument(msg), "parsed once")
	reloaded := *msg
	assert.Same(t, first, m.getFilteredDocument(&reloaded), "a reload with the same body hits")

	reloaded.HTML = "<p>second</p>"
	changed := m.getFilteredDocument(&reloaded)
	assert.Contains(t, changed.Markdown(), "second", "a changed body is parsed again")
	assert.Len(t, m.docs.entries, 1, "in place of the old version")
}

func TestDocCacheLetsTheOldestGo(t *testing.T) {
	m := testModel()
	message := func(i int) *models.Message {
		return &models.Message{ID: fmt.Sprintf("m%d", i), Body: fmt.Sprintf("body %d", i)}
	}
	kept := m.getFilteredDocument(message(0))
	for i := 1; i < docCacheSize; i++ {
		m.getFilteredDocument(message(i))
	}
	assert.Same(t, kept, m.getFilteredDocument(message(0)), "still cached, and now the one used last")

	m.getFilteredDocument(message(docCacheSize))
	assert.Len(t, m.docs.entries, docCacheSize)
	assert.Same(t, kept, m.docs.get(message(0)))
	assert.Nil(t, m.docs.get(message(1)), "the one used longest ago went")
}

// TestDocCacheNeverHoldsDecryptedText: the reader promises that plaintext
// goes when the message is left, so it must not stay behind in the cache.
func TestDocCacheNeverHoldsDecryptedText(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 40
	m.state = stateContent
	m.syncContentViewport(true)
	id := m.currentMessageID()

	m = m.handleDecrypted(decryptedMsg{id: id, message: &models.Message{ID: id, Body: "the plaintext secret"}})
	require.Contains(t, m.wrappedBody, "the plaintext secret", "R shows it")
	for _, entry := range m.docs.entries {
		assert.NotContains(t, entry.body+entry.html+entry.doc.Markdown(), "plaintext secret")
	}
}

// TestExternalFilterRunsOncePerMessage: moving down the list and back must
// not start the filter command again, and a filter that failed is retried.
func TestExternalFilterRunsOncePerMessage(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "runs")
	runs := func() int {
		data, _ := os.ReadFile(log)
		return strings.Count(string(data), "run")
	}
	filter := func(name, script string) map[string]string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho run >> '"+log+"'\n"+script+"\n"), 0o700))
		return map[string]string{"text/plain": path}
	}
	msg := &models.Message{ID: "m1", Body: "text"}

	m := testModel()
	m.config = &config.Config{Filters: filter("upper", "tr a-z A-Z")}
	for range 3 {
		assert.Contains(t, m.getFilteredDocument(msg).Markdown(), "TEXT")
	}
	assert.Equal(t, 1, runs())

	failing := testModel()
	failing.config = &config.Config{Filters: filter("failing", "exit 1")}
	for range 2 {
		assert.Contains(t, failing.getFilteredDocument(msg).Markdown(), "text", "the fallback is the message itself")
	}
	assert.Equal(t, 3, runs(), "a failed filter is tried again")
}

// TestListMoveLaysOutNoWholeMessage: B shows the excerpt only, so the reader's
// layout waits for R or D.
func TestListMoveLaysOutNoWholeMessage(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: adversarialMessages()})
	m.width, m.height = 160, 40
	m.state = stateList
	m.syncContentViewport(true)

	m = updateModel(t, m, keyRune('j'))
	assert.Equal(t, "bightml-1", m.currentMessageID())
	assert.NotEmpty(t, m.focusLines, "the excerpt is there")
	assert.Empty(t, m.wrappedBody)

	preview := updateModel(t, m, spaceKey)
	assert.NotEmpty(t, preview.wrappedBody, "D's link panel numbers the links from it")
}
