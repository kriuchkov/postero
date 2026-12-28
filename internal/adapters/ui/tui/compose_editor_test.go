package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func TestEditorCommand(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	assert.Equal(t, []string{"nvim"}, editorCommand(env(map[string]string{"VISUAL": "nvim", "EDITOR": "nano"})))
	assert.Equal(t, []string{"code", "--wait"}, editorCommand(env(map[string]string{"EDITOR": " code --wait "})))
	assert.Equal(t, []string{"vi"}, editorCommand(env(nil)))
}

// fakeEditor stands in for the editor: it records the command and, run,
// writes write over the file the way an editor saving it would.
func fakeEditor(t *testing.T, write string, fail error) *[]string {
	t.Helper()
	var argv []string
	orig, origCache := runEditor, userCacheDir
	cache := t.TempDir()
	userCacheDir = func() (string, error) { return cache, nil }
	runEditor = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		argv = cmd.Args
		return func() tea.Msg {
			path := cmd.Args[len(cmd.Args)-1]
			require.NoError(t, os.WriteFile(path, []byte(write), 0o600))
			return done(fail)
		}
	}
	t.Cleanup(func() { runEditor, userCacheDir = orig, origCache })
	return &argv
}

func composeForEditor(t *testing.T) Model {
	t.Helper()
	m := testModelWithService(&messageServiceStub{inbox: sampleMessages()})
	m.width, m.height = 120, 30
	m.enterComposeState(&models.Message{AccountID: "personal", To: []string{"user@example.com"}, Subject: "Notes", Body: "Draft line"}, focusTo)
	m.composeEditing = false
	m.applyComposeFocus()
	return m
}

func TestEditorWritesTheBody(t *testing.T) {
	t.Setenv("VISUAL", "myeditor --flag")
	argv := fakeEditor(t, "Written in the editor\nSecond line\n", nil)
	m := composeForEditor(t)

	m, cmd := updateModelWithCmd(t, m, keyRune('E'))
	require.NotNil(t, cmd)
	m = updateModel(t, m, cmd())

	require.Len(t, *argv, 3)
	assert.Equal(t, []string{"myeditor", "--flag"}, (*argv)[:2])
	assert.Equal(t, ".eml", filepath.Ext((*argv)[2]))
	assert.NoFileExists(t, (*argv)[2], "the temporary file goes once the body is back")
	assert.Equal(t, "Written in the editor\nSecond line", m.activeDraft.Body, "the newline the editor adds at the end is dropped")
	assert.Equal(t, "Written in the editor\nSecond line", m.bodyInput.Value())
	assert.Equal(t, focusBody, m.focusIndex)
	assert.Equal(t, "Body updated from the editor", m.statusMessage)
	assert.True(t, m.hasUnsavedComposeChanges())
}

func TestEditorThatFailsLeavesTheBody(t *testing.T) {
	argv := fakeEditor(t, "half-written", &exec.ExitError{})
	m := composeForEditor(t)

	m = updateModel(t, m, keyRune(':'))
	for _, r := range "edit" {
		m = updateModel(t, m, keyRune(r))
	}
	m, cmd := updateModelWithCmd(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd, ":edit opens the editor too")
	m = updateModel(t, m, cmd())
	require.NotEmpty(t, *argv)
	assert.Equal(t, "Draft line", m.activeDraft.Body)
	assert.True(t, m.statusError)
	assert.Contains(t, m.statusMessage, "the body is as it was")
	assert.NoFileExists(t, (*argv)[len(*argv)-1])
}

func TestEditorClosingOnAnotherDraftIsIgnored(t *testing.T) {
	argv := fakeEditor(t, "for the old draft", nil)
	m := composeForEditor(t)
	m, cmd := updateModelWithCmd(t, m, keyRune('E'))
	require.NotNil(t, cmd)
	msg := cmd()

	m.enterComposeState(&models.Message{AccountID: "personal", Body: "New draft"}, focusBody)
	m = updateModel(t, m, msg)
	assert.Equal(t, "New draft", m.activeDraft.Body)
	assert.NoFileExists(t, (*argv)[len(*argv)-1])
}

func TestEInWritingModeIsALetter(t *testing.T) {
	argv := fakeEditor(t, "", nil)
	m := composeForEditor(t)
	m.focusIndex = focusBody
	m.composeEditing = true
	m.applyComposeFocus()
	m = updateModel(t, m, keyRune('E'))
	assert.Empty(t, *argv)
	assert.Contains(t, m.bodyInput.Value(), "E")
}
