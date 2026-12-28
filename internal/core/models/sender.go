package models

import (
	"net/mail"
	"regexp"
	"strings"
)

// AuthResults is what the receiving mail server recorded about who sent a
// message (the Authentication-Results header, RFC 8601): the SPF, DKIM and
// DMARC verdicts and the domains they vouch for. Result values are the RFC
// keywords — pass, fail, softfail, neutral, none, temperror, permerror.
type AuthResults struct {
	Server     string `json:"server,omitempty"`
	SPF        string `json:"spf,omitempty"`
	DKIM       string `json:"dkim,omitempty"`
	DMARC      string `json:"dmarc,omitempty"`
	DKIMDomain string `json:"dkim_domain,omitempty"`
	FromDomain string `json:"from_domain,omitempty"`
}

// AuthPass is the Authentication-Results keyword for a check that passed.
const AuthPass = "pass"

// SenderTrust is the reader's verdict on the From address.
type SenderTrust int

const (
	// SenderUnverified means nothing vouches for the sender either way.
	SenderUnverified SenderTrust = iota
	// SenderVerified means an aligned DKIM signature or DMARC pass vouches
	// that the From domain really sent the message.
	SenderVerified
	// SenderSuspicious means authentication failed or the From line is built
	// to mislead.
	SenderSuspicious
)

// SenderCheck is the verdict plus the reasons behind it, for display.
type SenderCheck struct {
	Trust    SenderTrust
	Summary  string
	Warnings []string
}

var (
	domainInText  = regexp.MustCompile(`(?i)\b((?:[\p{L}\p{N}-]+\.)+\p{L}{2,})\b`)
	addressInText = regexp.MustCompile(`[^\s<>"@]+@[^\s<>"@]+\.[^\s<>"@]+`)
)

// CheckSender judges the From line of a message: whether the server's
// authentication results vouch for its domain, and whether the display name
// or Reply-To try to point somewhere else.
func CheckSender(message *Message) SenderCheck {
	check := SenderCheck{Summary: "not verified: the server recorded no authentication results"}
	if message == nil {
		return check
	}
	name, address := splitAddress(message.From)
	fromDomain := domainOf(address)

	if auth := message.Meta.Auth; auth != nil {
		check = judgeAuth(auth, fromDomain)
	}

	if other := addressInText.FindString(name); other != "" && !strings.EqualFold(other, address) {
		check.Warnings = append(check.Warnings, "the name shows another address: "+other)
	} else if named := domainInText.FindString(name); named != "" && fromDomain != "" && !domainsAligned(named, fromDomain) {
		check.Warnings = append(check.Warnings, "the name mentions "+strings.ToLower(named)+" but the mail is from "+fromDomain)
	}
	for _, replyTo := range message.Meta.ReplyTo {
		_, replyAddress := splitAddress(replyTo)
		if replyDomain := domainOf(replyAddress); replyDomain != "" && fromDomain != "" && !domainsAligned(replyDomain, fromDomain) {
			check.Warnings = append(check.Warnings, "replies go to "+replyAddress)
		}
	}
	if len(check.Warnings) > 0 && check.Trust == SenderUnverified {
		check.Trust = SenderSuspicious
	}
	return check
}

func judgeAuth(auth *AuthResults, fromDomain string) SenderCheck {
	dkimAligned := auth.DKIM == AuthPass && auth.DKIMDomain != "" && fromDomain != "" && domainsAligned(auth.DKIMDomain, fromDomain)
	switch {
	case auth.DMARC == "fail":
		return SenderCheck{Trust: SenderSuspicious, Summary: "DMARC failed: " + fromDomain + " does not vouch for this message"}
	case auth.DMARC == AuthPass || dkimAligned:
		vouch := "DMARC " + AuthPass
		if dkimAligned {
			vouch = "DKIM " + auth.DKIMDomain
		}
		return SenderCheck{Trust: SenderVerified, Summary: "verified: " + vouch}
	case auth.SPF == "fail" && auth.DKIM != "pass":
		return SenderCheck{
			Trust:   SenderSuspicious,
			Summary: "SPF failed and no DKIM signature: the sending server is not allowed for " + fromDomain,
		}
	case auth.DKIM == AuthPass && auth.DKIMDomain != "":
		return SenderCheck{Summary: "not verified: signed by " + auth.DKIMDomain + ", not by " + fromDomain}
	default:
		return SenderCheck{Summary: "not verified: no aligned DKIM signature or DMARC pass"}
	}
}

// domainsAligned reports whether two domains belong together: equal, or one a
// subdomain of the other (DMARC's relaxed alignment, without a public suffix
// list).
func domainsAligned(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSuffix(a, ".")), strings.ToLower(strings.TrimSuffix(b, "."))
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

func splitAddress(value string) (string, string) {
	parsed, err := mail.ParseAddress(strings.TrimSpace(value))
	if err != nil {
		return "", strings.Trim(strings.TrimSpace(value), "<>")
	}
	return parsed.Name, parsed.Address
}

func domainOf(address string) string {
	if at := strings.LastIndex(address, "@"); at >= 0 {
		return strings.ToLower(address[at+1:])
	}
	return ""
}
