package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// The benchmarks time what a key costs on each screen: the update and the
// frame after it, over the adversarial mailbox with its ~120 KB HTML message.
//
//	go test -run '^$' -bench . ./internal/adapters/ui/tui

// benchModel is B over the adversarial mailbox with the cursor on the big
// HTML message.
func benchModel(b *testing.B) Model {
	b.Helper()
	m := testModelWithService(&messageServiceStub{inbox: adversarialMessages()})
	m.width, m.height = 160, 40
	m.state = stateList
	m.listCursor = 1 // bightml-1
	m.syncContentViewport(true)
	return m
}

// benchKeys sends keys in turn and draws a frame after each.
func benchKeys(b *testing.B, m Model, keys ...tea.KeyMsg) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		next, _ := m.Update(keys[i%len(keys)])
		m = next.(Model)
		_ = m.View()
	}
}

func benchPress(b *testing.B, m Model, key tea.KeyMsg) Model {
	b.Helper()
	next, _ := m.Update(key)
	return next.(Model)
}

func BenchmarkListFrame(b *testing.B) {
	m := benchModel(b)
	b.ReportAllocs()
	for b.Loop() {
		_ = m.View()
	}
}

func BenchmarkListMove(b *testing.B) {
	benchKeys(b, benchModel(b), keyRune('j'), keyRune('k'))
}

func BenchmarkPreviewFrame(b *testing.B) {
	m := benchPress(b, benchModel(b), spaceKey)
	require.True(b, m.previewOpen)
	b.ReportAllocs()
	for b.Loop() {
		_ = m.View()
	}
}

func BenchmarkPreviewStep(b *testing.B) {
	m := benchPress(b, benchModel(b), spaceKey)
	require.True(b, m.previewOpen)
	benchKeys(b, m, keyRune('j'), keyRune('k'))
}

func BenchmarkReaderOpen(b *testing.B) {
	m := benchModel(b)
	benchKeys(b, m, tea.KeyMsg{Type: tea.KeyEnter}, keyRune('h'))
}

func BenchmarkReaderScroll(b *testing.B) {
	m := benchPress(b, benchModel(b), tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(b, stateContent, m.state)
	benchKeys(b, m, keyRune('j'), keyRune('k'))
}

func BenchmarkReaderStep(b *testing.B) {
	m := benchPress(b, benchModel(b), tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(b, stateContent, m.state)
	benchKeys(b, m, keyRune('J'), keyRune('K'))
}

func BenchmarkComposeType(b *testing.B) {
	m := benchModel(b)
	line := strings.Repeat("Строка длинного письма, которая переносится по словам. ", 4) + "\n"
	m.enterComposeState(&models.Message{AccountID: "personal", Subject: "x", Body: strings.Repeat(line, 200)}, focusBody)
	m.composeEditing = true
	m.applyComposeFocus()
	benchKeys(b, m, keyRune('x'), tea.KeyMsg{Type: tea.KeyBackspace})
}

func BenchmarkHelpFrame(b *testing.B) {
	m := benchPress(b, benchModel(b), keyRune('?'))
	require.True(b, m.helpOpen)
	b.ReportAllocs()
	for b.Loop() {
		_ = m.View()
	}
}
