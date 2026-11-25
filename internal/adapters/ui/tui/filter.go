package tui

import (
	"bytes"
	"context"
	"os/exec"
	"strings"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/htmlmd"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// getFilteredDocument parses a message body for the reader. An HTML part is
// parsed as HTML; a plain part, and anything an external filter produced, as
// plain text — which is never read as markup.
func (m Model) getFilteredDocument(msg *models.Message) *maildoc.Document {
	htmlBody, plainBody := msg.HTML, msg.Body
	// Some servers deliver HTML in the plain Body field, or the "plain" alternative
	// is itself HTML. Whenever the plain part looks like HTML, route it through the
	// converter so the reader never shows raw tags.
	if htmlmd.LooksLikeHTML(plainBody) {
		if strings.TrimSpace(htmlBody) == "" {
			htmlBody = plainBody
		}
		plainBody = ""
	}

	// Honour an explicit external filter first (e.g. w3m), if configured.
	if out, ok := m.applyExternalFilter("text/html", htmlBody); ok {
		return maildoc.FromText(out)
	}
	if out, ok := m.applyExternalFilter("text/plain", plainBody); ok {
		return maildoc.FromText(out)
	}

	// Prefer the HTML part: it carries the structure (quotes, lists, tables,
	// link text) the reader can now show safely, while the plain alternative of
	// a marketing mail is often a wall of raw tracking URLs. Its layout echoes
	// (a logo's alt text over the same name, the subject as a headline) go.
	if strings.TrimSpace(htmlBody) != "" {
		return maildoc.FromHTML(htmlBody).WithoutEchoes(msg.Subject)
	}
	if strings.TrimSpace(plainBody) != "" {
		return maildoc.FromText(plainBody)
	}
	return maildoc.FromText("No content.")
}

// applyExternalFilter runs a configured filter command for the given MIME type
// over content, returning (output, true) on success.
func (m Model) applyExternalFilter(mimeType, content string) (string, bool) {
	if m.config == nil || strings.TrimSpace(content) == "" {
		return "", false
	}
	cmdStr, ok := m.config.Filters[mimeType]
	if !ok || cmdStr == "" {
		return "", false
	}
	out, err := applyFilterCmd(cmdStr, content)
	if err != nil {
		return "", false
	}
	return out, true
}

func applyFilterCmd(command string, input string) (string, error) {
	// Simple command split by spaces
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return input, nil
	}

	binary, err := exec.LookPath(parts[0])
	if err != nil {
		return "", err
	}

	cmd := exec.CommandContext(context.Background(), binary, parts[1:]...)
	cmd.Stdin = strings.NewReader(input)

	var out bytes.Buffer
	cmd.Stdout = &out

	err = cmd.Run()
	if err != nil {
		return "", err
	}

	return out.String(), nil
}
