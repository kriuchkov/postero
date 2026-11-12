package message

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"

	"github.com/go-faster/errors"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
	"github.com/kriuchkov/postero/internal/core/models"
)

const (
	pgpBegin = "-----BEGIN PGP MESSAGE-----"
	pgpEnd   = "-----END PGP MESSAGE-----"
)

// DecryptMessage opens an encrypted message for reading and returns it with
// the plaintext in place of the ciphertext. Nothing is saved: the store keeps
// the message encrypted, as it arrived.
func (s *Service) DecryptMessage(ctx context.Context, id string) (*models.Message, error) {
	if s.crypto == nil {
		return nil, errors.New("decryption is not available")
	}
	msg, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, coreerrors.MessageNotFound(id)
	}
	status := msg.Meta.Crypto
	if status == nil || !status.Encrypted {
		return nil, errors.New("this message is not encrypted")
	}
	ciphertext := findCiphertext(msg, status.Kind)
	if ciphertext == nil {
		return nil, errors.New("the encrypted part of this message is missing")
	}

	content, err := s.crypto.Decrypt(ctx, status.Kind, ciphertext)
	if err != nil {
		return nil, err
	}
	opened := cloneMessage(msg)
	opened.Body, opened.HTML, opened.Attachments = content.Body, content.HTML, content.Attachments
	opened.Meta.Crypto.Decrypted = true
	if signature := content.Signature; signature != nil {
		opened.Meta.Crypto.Signed = true
		opened.Meta.Crypto.SignatureValid = signature.Valid
		opened.Meta.Crypto.Signer = signature.Signer
		opened.Meta.Crypto.SignatureError = signature.Problem
	}
	return opened, nil
}

// findCiphertext locates the encrypted payload: the armored block of a
// PGP/MIME part or an inline body, or the S/MIME smime.p7m part.
func findCiphertext(msg *models.Message, kind string) []byte {
	if kind == models.CryptoSMIME {
		for _, attachment := range msg.Attachments {
			mimeType := strings.ToLower(attachment.MimeType)
			if strings.Contains(mimeType, "pkcs7-mime") || strings.EqualFold(filepath.Ext(attachment.Filename), ".p7m") {
				return attachment.Data
			}
		}
		return nil
	}
	for _, attachment := range msg.Attachments {
		if block := armoredBlock(attachment.Data); block != nil {
			return block
		}
	}
	return armoredBlock([]byte(msg.Body))
}

func armoredBlock(data []byte) []byte {
	start := bytes.Index(data, []byte(pgpBegin))
	end := bytes.Index(data, []byte(pgpEnd))
	if start < 0 || end < start {
		return nil
	}
	return data[start : end+len(pgpEnd)]
}
