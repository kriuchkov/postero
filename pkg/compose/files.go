package compose

import (
	"regexp"
	"strings"

	"github.com/kriuchkov/postero/internal/core/models"
)

// ForwardFiles are the attachments a forward carries: copies of the
// message's files. Parts the body shows inline (a logo, a signature image)
// stay behind, since the forward quotes the text without them.
func ForwardFiles(message *models.Message) []*models.Attachment {
	var files []*models.Attachment
	for _, attachment := range message.Attachments {
		if attachment == nil || attachment.Inline || len(attachment.Data) == 0 {
			continue
		}
		files = append(files, &models.Attachment{
			Filename: attachment.Filename,
			Size:     attachment.Size,
			MimeType: attachment.MimeType,
			Data:     append([]byte(nil), attachment.Data...),
		})
	}
	return files
}

// attachmentWords are how a message says a file comes with it.
// Go's \b knows ASCII words only, so the Cyrillic stems go without it.
var attachmentWords = regexp.MustCompile(`(?i)` +
	`\b(attached|attachment|attaching|enclosed)\b` + // English
	`|влож|прикреп|прилага` + // Russian: вложение, прикрепляю, прилагаю
	`|\banbei\b|\banhang` + // German
	`|pi[eè]ce jointe|ci-joint` + // French
	`|\badjunt`) // Spanish: adjunto

// MentionsAttachment reports whether the text the user wrote in body says a
// file comes with it. Quoted lines (`>`) and a forwarded message are not the
// user's words and do not count.
func MentionsAttachment(body string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "---------- Forwarded message") || attributionLine.MatchString(trimmed) {
			break
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		if attachmentWords.MatchString(trimmed) {
			return true
		}
	}
	return false
}

// attributionLine is the line a reply's quote starts with ("On …, … wrote:").
var attributionLine = regexp.MustCompile(`(?i)^on .+ wrote:$`)
