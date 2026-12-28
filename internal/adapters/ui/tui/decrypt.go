package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// decryptTimeout leaves time for gpg-agent's passphrase prompt.
const decryptTimeout = 3 * actionTimeout

type decryptedMsg struct {
	id      string
	message *models.Message
	err     error
}

// decryptSelected opens the selected encrypted message. The passphrase is
// asked by gpg-agent's own prompt, not by Postero.
func (m Model) decryptSelected() (Model, tea.Cmd) {
	selected, ok := m.selectedMessage()
	if !ok || selected.Meta.Crypto == nil || !selected.Meta.Crypto.Encrypted {
		m.setError("This message is not encrypted")
		return m, nil
	}
	m.setStatus("Decrypting… (gpg may ask for your passphrase)")
	service, id := m.service, selected.ID
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), decryptTimeout)
		defer cancel()
		message, err := service.DecryptMessage(ctx, id)
		return decryptedMsg{id: id, message: message, err: err}
	}
}

// handleDecrypted shows the plaintext in the reader like an attachment
// preview: in memory only, gone when the reader leaves the message.
func (m Model) handleDecrypted(msg decryptedMsg) Model {
	if msg.err != nil {
		m.setError(msg.err.Error())
		return m
	}
	notice := "Decrypted for reading — not stored; leaving the message discards it."
	if status := msg.message.Meta.Crypto; status != nil && status.Signed {
		if status.SignatureValid {
			notice += " Signed by " + status.Signer + "."
		} else if status.SignatureError != "" {
			notice += " (!) Signature: " + status.SignatureError + "."
		}
	}
	// Parsed past the document cache: the plaintext goes with the preview.
	body, _ := m.parseDocument(msg.message)
	doc := &maildoc.Document{Stats: body.Stats, Blocks: append([]maildoc.Block{{
		Kind:    maildoc.BlockParagraph,
		Inlines: []maildoc.Inline{{Kind: maildoc.InlineText, Text: notice, Style: maildoc.Muted}},
	}}, body.Blocks...)}
	m.preview = &attachmentPreview{messageID: msg.id, name: "decrypted", doc: doc, body: body}
	m.syncContentViewport(true)
	m.setStatus("Decrypted")
	return m
}
