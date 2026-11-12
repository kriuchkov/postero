package models

import (
	"net/url"
	"strings"
)

// UnsubscribedLabel marks a message whose mailing list the user has left.
const UnsubscribedLabel = "unsubscribed"

// Unsubscribe is how a mailing list says to leave it (List-Unsubscribe,
// RFC 2369, and List-Unsubscribe-Post, RFC 8058).
type Unsubscribe struct {
	// HTTPS is the list's https unsubscribe URL.
	HTTPS string `json:"https,omitempty"`
	// Mailto is the list's mailto: unsubscribe URL.
	Mailto string `json:"mailto,omitempty"`
	// OneClick means the HTTPS URL accepts a bare POST (RFC 8058): leaving the
	// list takes no web page, no cookies and no confirmation form.
	OneClick bool `json:"one_click,omitempty"`
}

// UnsubscribeMethod is how the client can act on an Unsubscribe.
type UnsubscribeMethod int

const (
	UnsubscribeNone UnsubscribeMethod = iota
	// UnsubscribeOneClick posts to the HTTPS URL; nothing is rendered.
	UnsubscribeOneClick
	// UnsubscribeMail sends the list's unsubscribe message.
	UnsubscribeMail
	// UnsubscribeWeb only offers a web page, which the user opens themselves.
	UnsubscribeWeb
)

// Method picks the safest way to unsubscribe: a one-click POST, else a mail,
// else the web page as the last resort.
func (u *Unsubscribe) Method() UnsubscribeMethod {
	switch {
	case u == nil:
		return UnsubscribeNone
	case u.OneClick && u.HTTPS != "":
		return UnsubscribeOneClick
	case u.Mailto != "":
		return UnsubscribeMail
	case u.HTTPS != "":
		return UnsubscribeWeb
	default:
		return UnsubscribeNone
	}
}

// MailtoTarget is a parsed mailto: URL.
type MailtoTarget struct {
	Address string
	Subject string
	Body    string
}

// MailtoTarget parses the mailto: URL into the message to send.
func (u *Unsubscribe) MailtoTarget() (MailtoTarget, bool) {
	if u == nil || u.Mailto == "" {
		return MailtoTarget{}, false
	}
	parsed, err := url.Parse(u.Mailto)
	if err != nil || !strings.EqualFold(parsed.Scheme, "mailto") {
		return MailtoTarget{}, false
	}
	address := parsed.Opaque
	if address == "" {
		address = parsed.Path
	}
	address, _ = url.PathUnescape(address)
	if !strings.Contains(address, "@") {
		return MailtoTarget{}, false
	}
	query := parsed.Query()
	subject := query.Get("subject")
	if subject == "" {
		subject = "unsubscribe"
	}
	return MailtoTarget{Address: address, Subject: subject, Body: query.Get("body")}, true
}

// ParseUnsubscribe reads the List-Unsubscribe and List-Unsubscribe-Post header
// values. Only https and mailto targets are kept: an http URL would send the
// unsubscribe request — which proves the address is read — in cleartext.
func ParseUnsubscribe(listUnsubscribe, listUnsubscribePost string) *Unsubscribe {
	result := &Unsubscribe{}
	for part := range strings.SplitSeq(listUnsubscribe, ",") {
		target := strings.Trim(strings.TrimSpace(part), "<>")
		target = strings.Join(strings.Fields(target), "")
		lower := strings.ToLower(target)
		switch {
		case strings.HasPrefix(lower, "https://") && result.HTTPS == "":
			if parsed, err := url.Parse(target); err == nil && parsed.Host != "" {
				result.HTTPS = target
			}
		case strings.HasPrefix(lower, "mailto:") && result.Mailto == "":
			result.Mailto = target
		}
	}
	result.OneClick = result.HTTPS != "" &&
		strings.EqualFold(strings.Join(strings.Fields(listUnsubscribePost), ""), "List-Unsubscribe=One-Click")
	if result.HTTPS == "" && result.Mailto == "" {
		return nil
	}
	return result
}

// UnsubscribeResult reports what an unsubscribe did.
type UnsubscribeResult struct {
	Method UnsubscribeMethod
	// Target is where it went: the URL posted to or opened, or the address
	// the unsubscribe mail was sent to.
	Target string
}
