package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// The body of the draft in W can be written in the user's own editor: E in
// normal mode or :edit hands it over in a private temporary file, and what
// the editor saves comes back as the body.

// editorFinishedMsg is the editor closing on the body of compose session
// session, written to path; before is the body it was given.
type editorFinishedMsg struct {
	session int
	path    string
	before  string
	err     error
}

// editorCommand is the user's editor: $VISUAL, then $EDITOR, then vi. Its
// arguments split on spaces, so `code --wait` works as an editor.
func editorCommand(getenv func(string) string) []string {
	for _, name := range []string{"VISUAL", "EDITOR"} {
		if fields := strings.Fields(getenv(name)); len(fields) > 0 {
			return fields
		}
	}
	return []string{"vi"}
}

// runEditor hands the editor process to Bubble Tea, which gives it the
// terminal until it exits. It is a seam for tests.
var runEditor = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
	return tea.ExecProcess(cmd, done)
}

// editBodyInEditor writes the body to a private temporary file and opens it
// in the editor; the .eml name lets editors highlight the quote as mail.
func (m *Model) editBodyInEditor() tea.Cmd {
	if m.state != stateCompose || m.activeDraft == nil {
		m.setError("The editor opens on a draft in compose")
		return nil
	}
	dir, err := privateDir("compose")
	if err != nil {
		m.setError("Could not open the editor: " + err.Error())
		return nil
	}
	file, err := os.CreateTemp(dir, "postero-*.eml")
	if err != nil {
		m.setError("Could not open the editor: " + err.Error())
		return nil
	}
	body := m.bodyInput.Value()
	_, err = file.WriteString(body)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(file.Name())
		m.setError("Could not open the editor: " + err.Error())
		return nil
	}
	m.composeEditing = false
	m.applyComposeFocus()
	argv := append(editorCommand(os.Getenv), file.Name())
	//nolint:gosec // G204: the user's own editor, run on a file of ours.
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	session, path := m.composeSession, file.Name()
	return runEditor(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{session: session, path: path, before: body, err: err}
	})
}

// handleEditorFinished takes the body back from the editor. An editor that
// failed (vim's :cq) leaves the body as it was; the file goes either way.
func (m *Model) handleEditorFinished(msg editorFinishedMsg) {
	data, readErr := os.ReadFile(msg.path)
	_ = os.Remove(msg.path)
	if m.state != stateCompose || m.activeDraft == nil || msg.session != m.composeSession {
		return
	}
	switch {
	case msg.err != nil:
		m.setError("The editor did not finish (" + msg.err.Error() + "): the body is as it was")
		return
	case readErr != nil:
		m.setError("Could not read the editor's file: " + readErr.Error())
		return
	}
	body := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasSuffix(msg.before, "\n") {
		// Editors end a saved file with a newline the body did not have.
		body = strings.TrimSuffix(body, "\n")
	}
	if body == m.bodyInput.Value() {
		m.setStatus("The body is unchanged")
		return
	}
	m.setBodyValueAt(body, m.bodyInput.Line(), 0)
	m.activeDraft.Body = body
	m.focusIndex = focusBody
	m.applyComposeFocus()
	m.layoutCompose()
	m.setOK("Body updated from the editor")
}
