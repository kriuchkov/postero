// Package mimeparse takes a fetched message apart: its text and HTML bodies,
// its attachments, what its headers say, and the OpenPGP/S/MIME structure a
// verifier needs. It is shared by the adapters that meet raw MIME — the IMAP
// adapter for fetched mail, the crypto adapter for decrypted content — so
// neither depends on the other.
package mimeparse

import (
	stderrors "errors"
	"io"
	"strings"

	imail "github.com/emersion/go-message/mail"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/ical"
)

// Message is a fetched message taken apart: its text and HTML bodies,
// its attachments, and what its headers say.
type Message struct {
	Plain       string
	HTML        string
	Attachments []*models.Attachment
	Meta        models.MessageMeta
	// Signed carries the signed part and signature of a multipart/signed or
	// clearsigned message, for verification; it is never stored.
	Signed *models.SignedPart
}

func parseEntity(reader io.Reader) (Message, error) {
	var parsed Message
	mr, err := imail.CreateReader(reader)
	if err != nil {
		// Fallback to raw readout
		data, readErr := io.ReadAll(reader)
		if readErr != nil {
			return parsed, errors.Wrap(readErr, "read raw message body")
		}
		parsed.Plain = string(data)
		return parsed, errors.Wrap(err, "parse message body")
	}
	parsed.Meta = headerMeta(mr.Header)

	for {
		p, err := mr.NextPart()
		if stderrors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(p.Body)
		switch h := p.Header.(type) {
		case *imail.InlineHeader:
			parsed.addInlinePart(h, b)
		case *imail.AttachmentHeader:
			parsed.addAttachmentPart(h, b)
		}
	}

	return parsed, nil
}

func (p *Message) addInlinePart(h *imail.InlineHeader, b []byte) {
	contentType, _, _ := h.ContentType()
	switch {
	case strings.HasPrefix(contentType, "text/plain"):
		if p.Plain == "" {
			p.Plain = string(b)
		}
	case strings.HasPrefix(contentType, "text/html"):
		if p.HTML == "" {
			p.HTML = string(b)
		}
	case isCalendar(contentType):
		p.readCalendar(b)
	case strings.HasPrefix(contentType, "image/") && contentID(&h.Header) != "":
		// An image the HTML body shows through "cid:" — kept so the safe
		// browser view can inline it without fetching anything.
		_, params, _ := h.ContentDisposition()
		filename := params["filename"]
		if filename == "" {
			filename = contentID(&h.Header)
		}
		p.Attachments = append(p.Attachments, &models.Attachment{
			Filename:  filename,
			MimeType:  contentType,
			Size:      int64(len(b)),
			Data:      b,
			ContentID: contentID(&h.Header),
			Inline:    true,
		})
	case !strings.HasPrefix(contentType, "text/") && !strings.HasPrefix(contentType, "multipart/"):
		// An inline part nothing displays — the encrypted.asc of a PGP/MIME
		// message, a stray PDF — is kept as a file, not dropped.
		_, params, _ := h.ContentDisposition()
		filename := params["filename"]
		if filename == "" {
			filename = "unnamed_attachment"
		}
		p.Attachments = append(p.Attachments, &models.Attachment{
			Filename: filename,
			MimeType: contentType,
			Size:     int64(len(b)),
			Data:     b,
		})
	}
}

func (p *Message) addAttachmentPart(h *imail.AttachmentHeader, b []byte) {
	filename, _ := h.Filename()
	contentType, _, _ := h.ContentType()
	if isCalendar(contentType) {
		p.readCalendar(b)
	}

	id := contentID(&h.Header)
	disposition, _, _ := h.ContentDisposition()
	// An image with a Content-ID that is not explicitly an attachment is part
	// of the HTML body ("cid:"), not a file to list.
	inline := id != "" && strings.HasPrefix(contentType, "image/") && disposition != "attachment"
	switch {
	case filename != "":
	case inline:
		filename = id
	default:
		filename = "unnamed_attachment"
	}

	p.Attachments = append(p.Attachments, &models.Attachment{
		Filename:  filename,
		MimeType:  contentType,
		Size:      int64(len(b)),
		Data:      b,
		ContentID: id,
		Inline:    inline,
	})
}

func isCalendar(contentType string) bool {
	return strings.EqualFold(contentType, "text/calendar") || strings.EqualFold(contentType, "application/ics")
}

// readCalendar keeps the first invitation a message carries.
func (p *Message) readCalendar(data []byte) {
	if p.Meta.Calendar == nil {
		p.Meta.Calendar = ical.Parse(data)
	}
}

// contentID is a part's Content-ID without its angle brackets.
func contentID(header interface{ Get(key string) string }) string {
	return strings.Trim(strings.TrimSpace(header.Get("Content-Id")), "<>")
}
