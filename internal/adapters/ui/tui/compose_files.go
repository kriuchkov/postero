package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/attach"
)

// The files of the draft in W. activeDraft.Attachments holds them with their
// data once compose has them; a draft reopened from the list has only its
// AttachmentSummary until a file is added or taken off (draftFiles).

// draftBaseline is the copy of a draft its unsaved changes are measured
// against, its files included.
func draftBaseline(draft *models.Message) *models.Message {
	baseline := cloneMessage(draft)
	if baseline != nil {
		baseline.AttachmentSummary = attachmentInfos(draft)
	}
	return baseline
}

// sameFiles reports whether two drafts carry the same files (by name and
// size, in order).
func sameFiles(left, right *models.Message) bool {
	return slices.EqualFunc(attachmentInfos(left), attachmentInfos(right), func(a, b models.AttachmentInfo) bool {
		return a.Filename == b.Filename && a.Size == b.Size
	})
}

// withAttachmentData is message with its attachments' data, loaded from the
// store when the list row has only their names. It reports false (with the
// error on the status line) when they could not be loaded.
func (m *Model) withAttachmentData(message models.Message) (models.Message, bool) {
	if len(message.Attachments) > 0 || len(message.AttachmentSummary) == 0 || m.service == nil {
		return message, true
	}
	full, err := m.service.GetMessage(context.Background(), message.ID)
	if err != nil || full == nil {
		m.setError("Could not load the message's files")
		return message, false
	}
	return *full, true
}

// draftFiles loads the files of the draft in W with their data, so one can
// be added or taken off without losing the rest. It reports false (with the
// error on the status line) when they could not be loaded.
func (m *Model) draftFiles() bool {
	draft := m.activeDraft
	if draft == nil {
		return false
	}
	if draft.Attachments != nil || len(draft.AttachmentSummary) == 0 || strings.TrimSpace(draft.ID) == "" || m.service == nil {
		return true
	}
	full, err := m.service.GetMessage(context.Background(), draft.ID)
	if err != nil || full == nil {
		m.setError("Could not load the draft's files")
		return false
	}
	draft.Attachments = append([]*models.Attachment{}, full.Attachments...)
	return true
}

// attachFile is :attach PATH in W: the file joins the draft, unless the
// draft would grow past what mail servers take.
func (m *Model) attachFile(path string) {
	if strings.TrimSpace(path) == "" {
		m.setError("Attach what? :attach ~/path/to/file (tab completes the path)")
		return
	}
	if !m.draftFiles() {
		return
	}
	attachment, err := attach.Load(path)
	if err != nil {
		m.setError(err.Error())
		return
	}
	files := append(slices.Clone(m.activeDraft.Attachments), attachment)
	if total := models.AttachmentBytes(files); total > models.MaxAttachmentBytes {
		m.setError("Not attached: " + coreerrors.AttachmentsTooLarge(total, models.MaxAttachmentBytes).Error())
		return
	}
	m.activeDraft.Attachments = files
	m.setOK("Attached " + attachment.Filename + " (" + sizeLabel(len(attachment.Data)) + ")")
}

// detachFile is :detach [NAME|N] in W: it takes the named file (or the
// N-th, or the last one) off the draft.
func (m *Model) detachFile(which string) {
	if !m.draftFiles() {
		return
	}
	files := m.activeDraft.Attachments
	if len(files) == 0 {
		m.setError("The draft has no files")
		return
	}
	which = strings.TrimSpace(which)
	index := len(files) - 1
	if which != "" {
		index = -1
		if n, err := strconv.Atoi(which); err == nil && n >= 1 && n <= len(files) {
			index = n - 1
		}
		for i, file := range files {
			if index < 0 && file != nil && strings.EqualFold(file.Filename, which) {
				index = i
			}
		}
		if index < 0 {
			m.setError("No file " + which + " on the draft")
			return
		}
	}
	name := files[index].Filename
	m.activeDraft.Attachments = slices.Delete(slices.Clone(files), index, index+1)
	m.setOK("Removed " + name)
}

// attachCompletion is where tab on `:attach PATH` is: the text it last put
// in (shown) and, while several entries matched, the entries (under head)
// and which one shows.
type attachCompletion struct {
	shown   string
	head    string
	matches []string
	index   int
}

// completeAttachArgument is tab on `:attach PATH`: the path is completed to
// the entries of its directory that start with what was typed. One match is
// taken whole (a directory with its `/`); several are taken to what they
// share, and from there each tab shows the next of them.
func (m *Model) completeAttachArgument(typed string) {
	c := &m.attachCompletion
	if typed == c.shown && len(c.matches) > 1 {
		c.index = (c.index + 1) % len(c.matches)
		c.shown = c.head + c.matches[c.index]
	} else {
		head, prefix, matches := attachPathMatches(typed)
		*c = attachCompletion{}
		switch {
		case len(matches) == 0:
			return
		case len(matches) == 1:
			c.shown = head + matches[0]
		default:
			c.head, c.matches = head, matches
			if shared := sharedPrefix(matches); len(shared) > len(prefix) {
				c.shown, c.index = head+shared, -1
			} else {
				c.shown = head + matches[0]
			}
		}
	}
	m.searchInput.SetValue("attach " + c.shown)
	m.commandDraft = m.searchInput.Value()
	m.commandHistoryIx = -1
	m.searchInput.CursorEnd()
}

// attachPathMatches are the entries of typed's directory that start with its
// last element (directories with a trailing `/`; hidden ones only when the
// element starts with a dot), sorted, with the typed head they follow.
func attachPathMatches(typed string) (string, string, []string) {
	expanded, err := attach.ExpandHome(typed)
	if err != nil {
		return "", "", nil
	}
	dir, prefix := filepath.Split(expanded)
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", nil
	}
	var matches []string
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".")) {
			continue
		}
		if entry.IsDir() {
			name += string(filepath.Separator)
		}
		matches = append(matches, name)
	}
	slices.Sort(matches)
	// The head is kept as typed (`~/`, a relative path), not as expanded.
	return typed[:len(typed)-len(prefix)], prefix, matches
}

// sharedPrefix is the longest start every value has.
func sharedPrefix(values []string) string {
	shared := values[0]
	for _, value := range values[1:] {
		for !strings.HasPrefix(value, shared) {
			shared = shared[:len(shared)-1]
		}
	}
	return shared
}
