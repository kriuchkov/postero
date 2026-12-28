package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-faster/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

// runCommand types :command in W and runs it.
func runCommand(t *testing.T, m Model, command string) Model {
	t.Helper()
	m.composeEditing = false
	m.applyComposeFocus()
	m = updateModel(t, m, keyRune(':'))
	for _, r := range command {
		m = updateModel(t, m, keyRune(r))
	}
	return updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
}

func TestAttachAndDetachInCompose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.txt")
	require.NoError(t, os.WriteFile(path, []byte("hello"), 0o600))
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Report"}, focusBody)
	require.False(t, m.hasUnsavedComposeChanges())

	m = runCommand(t, m, "attach "+path)
	require.Len(t, m.activeDraft.Attachments, 1)
	assert.Equal(t, "Attached report.txt (5 B)", m.statusMessage)
	assert.Contains(t, composeRowWith(composeRows(t, m), "   files"), "report.txt 5 B")
	assert.True(t, m.hasUnsavedComposeChanges(), "a new file is an unsaved change, so esc asks before it is lost")

	m = runCommand(t, m, "detach")
	assert.Empty(t, m.activeDraft.Attachments)
	assert.Equal(t, "Removed report.txt", m.statusMessage)

	m = runCommand(t, m, "attach "+path)
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})
	require.Len(t, service.composeCalls, 1)
	require.Len(t, service.composeCalls[0].Attachments, 1, "saving the draft keeps its file")
	assert.Equal(t, []byte("hello"), service.composeCalls[0].Attachments[0].Data)
}

func TestAttachRefusesWhatCannotBeSent(t *testing.T) {
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.enterComposeState(&models.Message{AccountID: "personal"}, focusBody)

	m = runCommand(t, m, "attach "+t.TempDir())
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "is a directory")
	m = runCommand(t, m, "attach")
	assert.Contains(t, m.statusMessage, "Attach what?")
	m = runCommand(t, m, "detach")
	assert.Equal(t, "The draft has no files", m.statusMessage)
	assert.Empty(t, m.activeDraft.Attachments)
}

func TestAttachPathCompletes(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"report-2025.pdf", "report-2026.pdf", ".hidden"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "notes"), 0o700))
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.enterComposeState(&models.Message{AccountID: "personal"}, focusBody)
	m.composeEditing = false
	m = updateModel(t, m, keyRune(':'))
	typeAndTab := func(text string) string {
		m.searchInput.SetValue(text)
		m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
		return m.searchInput.Value()
	}

	assert.Equal(t, "attach "+dir+"/notes/", typeAndTab("attach "+dir+"/no"), "one match, a directory with its /")
	assert.Equal(t, "attach "+dir+"/report-202", typeAndTab("attach "+dir+"/re"), "several: what they share")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "attach "+dir+"/report-2025.pdf", m.searchInput.Value(), "then each tab shows the next")
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyTab})
	assert.Equal(t, "attach "+dir+"/report-2026.pdf", m.searchInput.Value())
	assert.Equal(t, "attach "+dir+"/.x", typeAndTab("attach "+dir+"/.x"), "nothing matches: the text stays")
	assert.NotContains(t, typeAndTab("attach "+dir+"/"), ".hidden", "hidden files only for a dot")
}

func TestForwardCarriesTheFiles(t *testing.T) {
	full := &models.Message{
		ID: "inv", AccountID: "personal", Subject: "Invoice", From: "billing@example.com", To: []string{"me@example.com"},
		Body: "See the invoice.", Labels: []string{"inbox"},
		Attachments: []*models.Attachment{{Filename: "invoice.pdf", MimeType: "application/pdf", Data: []byte("pdf")}},
	}
	row := *full
	row.Attachments = nil
	row.AttachmentSummary = []models.AttachmentInfo{{Filename: "invoice.pdf", Size: 3}}
	service := &messageServiceStub{inbox: []*models.Message{full}}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.messages = []*models.Message{&row}
	m.state = stateList

	m = updateModel(t, m, keyRune('f'))
	require.Equal(t, stateCompose, m.state)
	require.Len(t, m.activeDraft.Attachments, 1, "the list row had only the names; the data loads for the forward")
	assert.Equal(t, []byte("pdf"), m.activeDraft.Attachments[0].Data)
	assert.Equal(t, "Forwarding with 1 file", m.statusMessage)
	assert.Contains(t, composeRowWith(composeRows(t, m), "   files"), "invoice.pdf 3 B")
}

// failingGet is a store that cannot read a full message.
type failingGet struct {
	*messageServiceStub
}

func (failingGet) GetMessage(context.Context, string) (*models.Message, error) {
	return nil, errors.New("database is locked")
}

// TestForwardWithoutItsFilesDoesNotOpen: a forward that lost its files on the
// way must not look like one that has none.
func TestForwardWithoutItsFilesDoesNotOpen(t *testing.T) {
	row := &models.Message{
		ID: "inv", AccountID: "personal", Subject: "Invoice", Body: "See the invoice.", Labels: []string{"inbox"},
		AttachmentSummary: []models.AttachmentInfo{{Filename: "invoice.pdf", Size: 3}},
	}
	service := &messageServiceStub{inbox: []*models.Message{row}}
	m := testModelWithService(service)
	m.service = failingGet{service}
	m.messages = []*models.Message{row}
	m.state = stateList

	m = updateModel(t, m, keyRune('f'))
	assert.Equal(t, stateList, m.state)
	assert.True(t, m.statusError)
	assert.Equal(t, "Could not load the message's files", m.statusMessage)
}

func TestReopenedDraftShowsAndKeepsItsFiles(t *testing.T) {
	draft := &models.Message{
		ID: "draft-7", AccountID: "personal", Subject: "Contract", To: []string{"user@example.com"}, IsDraft: true,
		AttachmentSummary: []models.AttachmentInfo{{Filename: "contract.pdf", Size: 2048}},
	}
	service := &messageServiceStub{inbox: []*models.Message{draft}}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.messages = []*models.Message{draft}
	m.state = stateList

	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.Equal(t, stateCompose, m.state)
	assert.Contains(t, ansi.Strip(composeRowWith(composeRows(t, m), "   files")), "contract.pdf 2 KB")
	assert.False(t, m.hasUnsavedComposeChanges())

	updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})
	require.Len(t, service.updateDraftCalls, 1)
	assert.Nil(t, service.updateDraftCalls[0].dto.Attachments, "files never loaded here are kept as stored")
}

func TestSendAsksAboutAMissingFile(t *testing.T) {
	service := &messageServiceStub{inbox: sampleMessages(), composedDraftID: "draft-42"}
	m := testModelWithService(service)
	m.width, m.height = 120, 30
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Body: "The report is attached."}, focusBody)

	// No subject and no file: both are asked about, one after the other.
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	require.NotNil(t, m.choice)
	assert.Equal(t, "Send without a subject?", m.choice.title)
	m = updateModel(t, m, keyRune('y'))
	require.NotNil(t, m.choice)
	assert.Equal(t, "Send without a file?", m.choice.title)
	assert.Empty(t, service.sendCalls)

	// a opens :attach.
	m = updateModel(t, m, keyRune('a'))
	assert.True(t, m.commandActive)
	assert.Equal(t, "attach ", m.searchInput.Value())
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyEsc})

	m.activeDraft.Subject = "Report"
	m = updateModel(t, m, tea.KeyMsg{Type: tea.KeyCtrlX})
	require.NotNil(t, m.choice)
	m = updateModel(t, m, keyRune('y'))
	assert.Equal(t, []string{"draft-42"}, service.sendCalls)
}
