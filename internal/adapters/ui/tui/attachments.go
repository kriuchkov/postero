package tui

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// maxTextPreviewBytes bounds a text attachment shown in the reader.
const maxTextPreviewBytes = 512 << 10

// attachmentPreview is a text attachment shown in the reader in place of the
// message it belongs to.
type attachmentPreview struct {
	messageID string
	name      string
	doc       *maildoc.Document
}

// openAttachmentPanel lists the files attached to the selected message.
func (m *Model) openAttachmentPanel() {
	selected, ok := m.selectedMessage()
	if !ok {
		return
	}
	// List rows are summaries without attachment blobs.
	if m.service != nil {
		if full, err := m.service.GetMessage(context.Background(), selected.ID); err == nil && full != nil {
			selected = *full
		}
	}
	var files []*models.Attachment
	for _, attachment := range selected.Attachments {
		if attachment != nil && !attachment.Inline {
			files = append(files, attachment)
		}
	}
	if len(files) == 0 {
		m.setStatus("No attachments")
		return
	}
	m.attachments = files
	m.attachmentCursor = 0
	m.attachmentPanelActive = true
}

func (m Model) updateAttachmentPanel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyMatches(msg, m.keys.Esc), isSingleRune(msg, 'q'), isSingleRune(msg, 'v'):
		m.attachmentPanelActive = false
	case msg.Type == tea.KeyDown, isSingleRune(msg, 'j'):
		m.attachmentCursor = min(m.attachmentCursor+1, len(m.attachments)-1)
	case msg.Type == tea.KeyUp, isSingleRune(msg, 'k'):
		m.attachmentCursor = max(m.attachmentCursor-1, 0)
	case isSingleRune(msg, 's'):
		attachment := m.attachments[m.attachmentCursor]
		m.attachmentPanelActive = false
		m.setStatus("Saving " + attachment.Filename + "…")
		return m, saveAttachmentsCmd(models.Message{Attachments: []*models.Attachment{attachment}})
	case keyMatches(msg, m.keys.Enter), isSingleRune(msg, 'o'):
		m.attachmentPanelActive = false
		return m.openAttachment(m.attachments[m.attachmentCursor])
	}
	return m, nil
}

// attachmentKind is how an attachment may be opened.
type attachmentKind int

const (
	attachmentRefused attachmentKind = iota
	attachmentText
	attachmentHTML
	attachmentExternal
)

// classifyAttachment decides how an attachment can be opened. It is an
// allowlist over both the name and the declared type: the sender picks both,
// so a type that is safe to preview must not hide an executable name.
func classifyAttachment(attachment *models.Attachment) attachmentKind {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(attachment.Filename), "."))
	mimeType := strings.ToLower(strings.TrimSpace(strings.SplitN(attachment.MimeType, ";", 2)[0]))
	switch ext {
	case "txt", "csv", "tsv", "log", "md", "json", "xml", "ics", "diff", "patch":
		return attachmentText
	case "html", "htm":
		return attachmentHTML
	case "pdf", "png", "jpg", "jpeg", "gif", "webp", "heic", "docx", "xlsx", "pptx", "odt", "ods", "odp", "rtf":
		return attachmentExternal
	case "":
		if strings.HasPrefix(mimeType, "text/plain") || mimeType == "text/csv" {
			return attachmentText
		}
	}
	return attachmentRefused
}

func (m Model) openAttachment(attachment *models.Attachment) (Model, tea.Cmd) {
	switch classifyAttachment(attachment) {
	case attachmentText:
		data := attachment.Data
		if len(data) > maxTextPreviewBytes {
			data = data[:maxTextPreviewBytes]
		}
		if !utf8.Valid(data) {
			m.setError(attachment.Filename + " is not text — s saves it to Downloads")
			return m, nil
		}
		doc := maildoc.FromText(string(data))
		doc.Blocks = append([]maildoc.Block{{
			Kind: maildoc.BlockParagraph,
			Inlines: []maildoc.Inline{{
				Kind: maildoc.InlineText, Style: maildoc.Muted,
				Text: "Attachment " + attachment.Filename + " — v shows the list, esc returns to the message",
			}},
		}}, doc.Blocks...)
		m.preview = &attachmentPreview{messageID: m.currentMessageID(), name: attachment.Filename, doc: doc}
		m.syncContentViewport(true)
		return m, nil
	case attachmentHTML:
		m.setStatus("Opening " + attachment.Filename + " in the safe view…")
		page := maildoc.SafePage(attachment.Filename, string(attachment.Data), nil)
		return m, openPrivateFileCmd(attachment.Filename+".html", []byte(page), "safe view")
	case attachmentExternal:
		m.choice = &choicePrompt{
			title: "Open " + attachment.Filename,
			lines: []string{
				"It opens in your default app for " + strings.ToUpper(strings.TrimPrefix(filepath.Ext(attachment.Filename), ".")) + " files (" + sizeLabel(len(attachment.Data)) + ").",
				"Attachments come from the sender; open only what you expect.",
			},
			options: []choiceOption{{key: 'y', label: "open", run: func(m Model) (Model, tea.Cmd) {
				m.setStatus("Opening " + attachment.Filename + "…")
				return m, openPrivateFileCmd(attachment.Filename, attachment.Data, attachment.Filename)
			}}, cancelOption()},
		}
		return m, nil
	case attachmentRefused:
	}
	m.setError("Postero does not open " + attachment.Filename + " — s in the list saves it to Downloads")
	return m, nil
}

// openPrivateFileCmd writes data to an owner-only directory (see
// privateDir) and opens it with the desktop's default app. Files older than
// an hour are removed.
func openPrivateFileCmd(name string, data []byte, what string) tea.Cmd {
	return func() tea.Msg {
		dir, err := privateDir("attachments")
		if err != nil {
			return externalOpenedMsg{what: what, err: err}
		}
		removeStaleFiles(dir, time.Now())
		path := filepath.Join(dir, strconv.FormatInt(time.Now().UnixNano(), 36)+"-"+sanitizeAttachmentName(name))
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return externalOpenedMsg{what: what, err: errors.Wrap(err, "write attachment")}
		}
		return externalOpenedMsg{what: what, err: openExternal(path)}
	}
}

func sizeLabel(bytes int) string {
	switch {
	case bytes >= 1<<20:
		return strconv.FormatFloat(float64(bytes)/(1<<20), 'f', 1, 64) + " MB"
	case bytes >= 1<<10:
		return strconv.Itoa(bytes>>10) + " KB"
	default:
		return strconv.Itoa(bytes) + " B"
	}
}

// renderAttachmentPanel draws the attachment list as a modal.
func (m Model) renderAttachmentPanel() string {
	p := m.styles.Palette
	boxWidth := clampInt(m.width-8, 44, 90)
	contentWidth := max(boxWidth-2, 24)
	inner := contentWidth - 4
	surface := lipgloss.NewStyle().Background(p.Surface)
	row := surface.Width(contentWidth)
	margin := "  "
	blank := row.Render("")

	rows := []string{blank, row.Foreground(p.Highlight).Bold(true).Render(margin + "Attachments (" + strconv.Itoa(len(m.attachments)) + ")"), blank}
	visible := max(min(len(m.attachments), m.height-12), 1)
	first := clampInt(m.attachmentCursor-visible/2, 0, max(len(m.attachments)-visible, 0))
	for i := first; i < first+visible && i < len(m.attachments); i++ {
		attachment := m.attachments[i]
		lead, style := "  ", row.Foreground(p.Text)
		if i == m.attachmentCursor {
			lead, style = "› ", row.Foreground(p.Highlight).Bold(true)
		}
		note := sizeLabel(len(attachment.Data))
		if classifyAttachment(attachment) == attachmentRefused {
			note += " · save only"
		}
		name := truncateText(attachment.Filename, max(inner-lipgloss.Width(note)-4, 8))
		gap := max(inner-lipgloss.Width(lead+name)-lipgloss.Width(note), 1)
		rows = append(rows, style.Render(margin+lead+name+strings.Repeat(" ", gap)+note))
	}
	rows = append(rows, blank, row.Foreground(p.SubText).Render(margin+"enter open  ·  s save  ·  esc close"), blank)

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.Primary).
		BorderBackground(p.Surface).
		Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}
