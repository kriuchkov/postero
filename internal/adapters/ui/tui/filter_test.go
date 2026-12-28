package tui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/config"
	"github.com/kriuchkov/postero/internal/core/models"
)

func TestApplyFilterCmdPipesThroughCommand(t *testing.T) {
	t.Parallel()

	out, err := applyFilterCmd("tr a-z A-Z", "hello filter")
	require.NoError(t, err)
	assert.Equal(t, "HELLO FILTER", out)
}

func TestApplyFilterCmdEmptyCommandReturnsInput(t *testing.T) {
	t.Parallel()

	out, err := applyFilterCmd("   ", "unchanged")
	require.NoError(t, err)
	assert.Equal(t, "unchanged", out)
}

func TestApplyFilterCmdMissingBinaryFails(t *testing.T) {
	t.Parallel()

	_, err := applyFilterCmd("definitely-not-a-real-binary-42", "input")
	require.Error(t, err)
}

func TestGetFilteredDocumentUsesConfiguredFilters(t *testing.T) {
	t.Parallel()

	m := Model{config: &config.Config{Filters: map[string]string{
		"text/html":  "tr a-z A-Z",
		"text/plain": "tr a-z A-Z",
	}}}

	// HTML filter wins when HTML content exists.
	msg := &models.Message{Body: "plain body", HTML: "<p>html</p>"}
	assert.Equal(t, "<P>HTML</P>", strings.TrimSpace(m.getFilteredDocument(msg).Markdown()))

	// Plain filter applies when there is no HTML.
	msg = &models.Message{Body: "plain body"}
	assert.Equal(t, "PLAIN BODY", strings.TrimSpace(m.getFilteredDocument(msg).Markdown()))
}

func TestGetFilteredDocumentFallsBackWhenFilterFails(t *testing.T) {
	t.Parallel()

	m := Model{config: &config.Config{Filters: map[string]string{
		"text/plain": "definitely-not-a-real-binary-42",
	}}}

	msg := &models.Message{Body: "raw body"}
	assert.Equal(t, "raw body", m.getFilteredDocument(msg).Markdown())
}

func TestGetFilteredDocumentDefaults(t *testing.T) {
	t.Parallel()

	var m Model // nil config
	assert.Equal(t, "body", m.getFilteredDocument(&models.Message{Body: "body"}).Markdown())
	// With no external filter, HTML is converted to readable Markdown (never raw tags).
	assert.Equal(t, "html", m.getFilteredDocument(&models.Message{HTML: "<p>html</p>"}).Markdown())
	assert.Equal(t, "No content.", m.getFilteredDocument(&models.Message{}).Markdown())
}

func TestGetFilteredDocumentConvertsHTMLOnlyMessage(t *testing.T) {
	t.Parallel()

	var m Model
	out := m.getFilteredDocument(&models.Message{HTML: "<h1>Title</h1><p>Hello <strong>world</strong></p>"}).Markdown()
	assert.Contains(t, out, "# Title")
	assert.Contains(t, out, "Hello **world**")
	assert.NotContains(t, out, "<")
}

func TestGetFilteredDocumentPrefersHTMLPart(t *testing.T) {
	t.Parallel()

	var m Model
	doc := m.getFilteredDocument(&models.Message{
		Body: "Plain: https://track.example/c/1?x=" + strings.Repeat("A", 40),
		HTML: `<p>Rich <a href="https://track.example/c/1">link</a></p>`,
	})
	assert.Equal(t, "Rich [link](https://track.example/c/1)", doc.Markdown())
}

func TestGetFilteredDocumentNeverReadsPlainTextAsMarkup(t *testing.T) {
	t.Parallel()

	var m Model
	doc := m.getFilteredDocument(&models.Message{Body: "[bank.com](https://evil.example) **x**"})
	require.Len(t, doc.Blocks, 1)
	for _, inline := range doc.Blocks[0].Inlines {
		assert.NotEqual(t, "bank.com", inline.Text, "plain text must not become a link labelled by the sender")
	}
}
