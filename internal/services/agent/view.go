package agent

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/htmlmd"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// Bounds on the header fields an agent sees. They are written by strangers
// just like the body, so they are neutralized and bounded the same way.
const (
	headerRunes   = 300
	addressRunes  = 200
	filenameRunes = 200
	snippetRunes  = 160
	// summarySubjectRunes bounds a subject quoted in a proposal summary.
	summarySubjectRunes = 60
)

// sanitizedText is a body or a header after it went through the pipeline, with
// a record of what was taken out.
type sanitizedText struct {
	text         string
	removedLines int
	redactions   int
	truncated    bool
}

// view turns a stored message into what the agent may see. withBody decides
// between the whole (sanitized) body and a short snippet.
//
// A snippet view (a search hit) carries neither attachments nor the truncated
// flag: stores return search hits without their attachments, and the flag
// describes the whole body, so either would tell the agent something untrue
// about a message it has not read. read_message gives both.
func (s *Service) view(msg *models.Message, withBody bool) models.AgentMessage {
	check := models.CheckSender(msg)
	subject := s.sanitizeHeader(msg.Subject)
	body := s.sanitizeBody(msg)

	out := models.AgentMessage{
		ID:           msg.ID,
		ThreadID:     msg.ThreadID,
		AccountID:    msg.AccountID,
		From:         senderText(msg.From),
		To:           headerList(msg.To),
		Cc:           headerList(msg.Cc),
		Subject:      subject.text,
		Date:         msg.Date,
		Labels:       headerList(msg.Labels),
		Unread:       !msg.IsRead,
		Starred:      msg.IsStarred,
		Draft:        msg.IsDraft,
		MailingList:  msg.Meta.Unsubscribe != nil,
		SenderTrust:  trustName(check.Trust),
		Sender:       senderReason(check),
		Redactions:   subject.redactions + body.redactions,
		RemovedLines: subject.removedLines + body.removedLines,
	}
	if withBody {
		out.Body = body.text
		out.Attachments = attachmentNames(msg.Attachments)
		out.Truncated = body.truncated
	} else {
		out.Snippet = snippet(body.text)
	}
	return out
}

// sanitizeBody runs a body through the pipeline: HTML to Markdown (which also
// drops what the sender hid from a human reader), neutralization of anything
// aimed at the model, secret redaction, and the size bound.
//
// Neutralization keeps twice the bound so redaction sees a secret whole even
// when the final cut would fall through it; the cut happens last, on text that
// no longer holds the secret.
func (s *Service) sanitizeBody(msg *models.Message) sanitizedText {
	neutral := models.NeutralizeUntrusted(readableBody(msg), 2*s.policy.MaxBodyChars)
	out := sanitizedText{text: neutral.Text, removedLines: neutral.RemovedLines, truncated: neutral.Truncated}
	if s.policy.RedactSecrets {
		out.text, out.redactions = redactSecrets(out.text)
	}
	var cut bool
	out.text, cut = truncateRunes(out.text, s.policy.MaxBodyChars)
	out.truncated = out.truncated || cut
	return out
}

// sanitizeHeader neutralizes and, per policy, redacts a one-line header: a
// subject is as good a place for an instruction or a sign-in code as a body.
func (s *Service) sanitizeHeader(value string) sanitizedText {
	neutral := models.NeutralizeUntrusted(value, headerRunes)
	out := sanitizedText{text: oneLine(neutral.Text), removedLines: neutral.RemovedLines, truncated: neutral.Truncated}
	if s.policy.RedactSecrets {
		out.text, out.redactions = redactSecrets(out.text)
	}
	return out
}

// readableBody picks the part a human reader sees — the HTML part, converted —
// so the agent reads what the user reads, not a plain alternative a sender
// can fill with something else.
func readableBody(msg *models.Message) string {
	htmlBody, plainBody := msg.HTML, msg.Body
	if htmlmd.LooksLikeHTML(plainBody) {
		if strings.TrimSpace(htmlBody) == "" {
			htmlBody = plainBody
		}
		plainBody = ""
	}
	if strings.TrimSpace(htmlBody) != "" {
		return maildoc.FromHTML(htmlBody).Markdown()
	}
	if len(plainBody) > maildoc.MaxInputBytes {
		plainBody = strings.ToValidUTF8(plainBody[:maildoc.MaxInputBytes], "")
	}
	return plainBody
}

// senderText is the From line as the agent sees it. A display name built as an
// instruction is removed by neutralization; the address is kept either way so
// the agent still knows who wrote.
func senderText(from string) string {
	if text := oneLine(models.NeutralizeUntrusted(from, addressRunes).Text); text != "" {
		return text
	}
	if parsed, err := mail.ParseAddress(strings.TrimSpace(from)); err == nil {
		return oneLine(models.NeutralizeUntrusted(parsed.Address, addressRunes).Text)
	}
	return ""
}

func headerList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text := oneLine(models.NeutralizeUntrusted(value, addressRunes).Text); text != "" {
			out = append(out, text)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func trustName(trust models.SenderTrust) string {
	switch trust {
	case models.SenderVerified:
		return "verified"
	case models.SenderSuspicious:
		return "suspicious"
	case models.SenderUnverified:
		return "unverified"
	default:
		return "unverified"
	}
}

// senderReason is the sender check in words. Its warnings quote the From line,
// so it is neutralized like any other header.
func senderReason(check models.SenderCheck) string {
	parts := append([]string{check.Summary}, check.Warnings...)
	return oneLine(models.NeutralizeUntrusted(strings.Join(parts, "; "), headerRunes).Text)
}

// attachmentNames lists files attached to the message; inline parts (images
// the HTML shows) are part of the body, not attachments.
func attachmentNames(attachments []*models.Attachment) []string {
	var names []string
	for _, attachment := range attachments {
		if attachment == nil || attachment.Inline {
			continue
		}
		name := oneLine(models.NeutralizeUntrusted(attachment.Filename, filenameRunes).Text)
		if name == "" {
			name = "(unnamed)"
		}
		names = append(names, name)
	}
	return names
}

// snippet is the start of a sanitized body on one line.
func snippet(body string) string {
	text, cut := truncateRunes(strings.Join(strings.Fields(body), " "), snippetRunes)
	if cut {
		return text + "…"
	}
	return text
}

// oneLine collapses a value to a single line: a header never needs a line
// break, and one inside a proposal summary could fake a second entry.
func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

// cleanText is for text an agent writes that a human reads (a proposal's
// reason, a label): no control characters — a terminal escape could repaint
// the approval screen — no invisible or bidi characters, one line, bounded.
func cleanText(value string, maxRunes int) string {
	text, _ := truncateRunes(oneLine(stripControls(value, false)), maxRunes)
	return text
}

// cleanBody is cleanText for a draft body: line breaks and tabs stay, every
// other control and invisible character goes. A human reviews the draft
// before it is sent, and should see exactly what would be sent.
func cleanBody(value string) string {
	return stripControls(strings.ReplaceAll(value, "\r\n", "\n"), true)
}

// stripControls drops invisible and bidi characters and turns control
// characters into spaces (keeping "\n" and "\t" when keepLines is set).
func stripControls(value string, keepLines bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x2064, r >= 0x2066 && r <= 0x2069, r == 0xFEFF:
			return -1
		case keepLines && (r == '\n' || r == '\t'):
			return r
		case unicode.IsControl(r):
			return ' '
		default:
			return r
		}
	}, value)
}

// truncateRunes cuts s to at most maxRunes runes; maxRunes <= 0 means no bound.
func truncateRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	return strings.TrimSpace(firstRunes(s, maxRunes)), true
}
