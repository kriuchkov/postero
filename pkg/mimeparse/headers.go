package mimeparse

import (
	"regexp"
	"strings"

	imail "github.com/emersion/go-message/mail"

	"github.com/kriuchkov/postero/internal/core/models"
)

// maxReferencesKept bounds the References stored per message; a runaway chain
// in a hostile message must not bloat every row that threads under it.
const maxReferencesKept = 50

var headerComment = regexp.MustCompile(`\([^()]*\)`)

// headerMeta reads the headers the reader and threading need. Everything here
// was written by strangers except the topmost Authentication-Results, which
// the receiving server added last — so only that one is believed.
func headerMeta(header imail.Header) models.MessageMeta {
	meta := models.MessageMeta{
		InReplyTo:   FirstID(header.Get("In-Reply-To")),
		References:  models.ParseMessageIDs(header.Get("References")),
		Unsubscribe: models.ParseUnsubscribe(header.Get("List-Unsubscribe"), header.Get("List-Unsubscribe-Post")),
		Auth:        parseAuthResults(header.Get("Authentication-Results")),
	}
	if len(meta.References) > maxReferencesKept {
		meta.References = append(meta.References[:1], meta.References[len(meta.References)-maxReferencesKept+1:]...)
	}
	if addresses, err := header.AddressList("Reply-To"); err == nil {
		for _, address := range addresses {
			meta.ReplyTo = append(meta.ReplyTo, address.String())
		}
	}
	return meta
}

// FirstID is the first Message-ID of a header value, without brackets.
func FirstID(value string) string {
	if ids := models.ParseMessageIDs(value); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// parseAuthResults reads an Authentication-Results value (RFC 8601):
// "authserv-id; spf=pass smtp.mailfrom=a.com; dkim=pass header.d=a.com;
// dmarc=pass header.from=a.com". Of several DKIM results the passing one is
// kept, since one good signature is what vouches for the message.
func parseAuthResults(value string) *models.AuthResults {
	value = headerComment.ReplaceAllString(value, " ")
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ";")
	results := &models.AuthResults{Server: strings.TrimSpace(strings.Fields(parts[0] + " ")[0])}
	found := false
	for _, part := range parts[1:] {
		fields := strings.Fields(strings.ToLower(part))
		if len(fields) == 0 {
			continue
		}
		method, result, ok := strings.Cut(fields[0], "=")
		if !ok {
			continue
		}
		props := map[string]string{}
		for _, field := range fields[1:] {
			if key, val, isProp := strings.Cut(field, "="); isProp {
				props[key] = strings.Trim(val, `"`)
			}
		}
		switch method {
		case "spf":
			results.SPF, found = result, true
		case "dkim":
			if results.DKIM == models.AuthPass {
				continue
			}
			results.DKIM, found = result, true
			results.DKIMDomain = firstNonEmpty(props["header.d"], domainPart(props["header.i"]))
		case "dmarc":
			results.DMARC, found = result, true
			results.FromDomain = props["header.from"]
		}
	}
	if !found {
		return nil
	}
	return results
}

func domainPart(identity string) string {
	if at := strings.LastIndex(identity, "@"); at >= 0 {
		return identity[at+1:]
	}
	return identity
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
