package agent

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Markers that stand in for a secret. They say what was there, so an agent can
// still tell the user "the sign-in code is in that message" without ever
// holding the code itself.
const (
	redactedCode     = "[redacted code]"
	redactedPassword = "[redacted password]" //nolint:gosec // the marker that replaces a password, not a credential.
	redactedCard     = "[redacted card]"
	redactedPrefix   = "[redacted"
)

// How far around a number to look for the word that makes it a one-time code.
// Codes are announced right next to themselves ("your code is 482913",
// "482913 is your verification code"); a wider window starts catching order
// numbers that merely share a paragraph with the word "code". A code written
// as the value of a label ("Код подтверждения для входа в Госуслуги: 482913")
// is judged by the whole label instead, up to labelContext runes back.
const (
	codeContextBefore = 40
	codeContextAfter  = 30
	referenceContext  = 24
	labelContext      = 120
)

// How much text around a URL says what it is for: the words just before a
// bare URL ("Click to log in: https://…"), or a Markdown link's label and the
// words before it ("To sign in, click [here](https://…)").
const (
	linkContextBefore = 40
	linkLabelRunes    = 200
)

// Lengths of a letter-and-digit run in a URL that reads as a key rather than a
// word: any such run this long, or a shorter one that mixes digits with upper-
// and lower-case letters the way base64 does.
const (
	opaqueTokenRunes    = 32
	mixedCaseTokenRunes = 20
)

// The shapes of a code and a password value: a code of capitals and digits is
// 4–10 characters, one of bare digits at most 8 (longer is a phone or an
// account number); a password handed over without a colon has 6 or more.
const (
	minAlphanumericCode   = 4
	maxAlphanumericCode   = 10
	maxDigitCode          = 8
	minPasswordValueRunes = 6
)

// Years look like four-digit codes but are far more common in mail than
// four-digit codes are; they are left alone.
const (
	firstYear = 1900
	lastYear  = 2099
)

// passwordKeyword is the word a password or key is handed over after.
const passwordKeyword = `(\bpass(?:word|wd|code|phrase)|парол[ьяем]+|\b(?:access\s+|api\s+|auth\s+|bearer\s+)?token|\bapi[\s_-]?key|` +
	`\b(?:secret\s+key|client\s+secret)|токен)`

var (
	// linkPattern matches an http(s) URL, or one written "www.…" without a
	// scheme, in plain text or inside a Markdown link target. Parentheses end
	// it: maildoc percent-encodes them inside targets, so a ")" is always the
	// end of one.
	linkPattern = regexp.MustCompile(`(?i)\b(?:https?://|www\.)[^\s<>"'()\[\]{}|\\^\x60]+`)
	// secretLinkWord matches what makes a URL a key rather than an address:
	// sign-in, reset and magic links, confirmations, invitations and tokens.
	secretLinkWord = regexp.MustCompile(
		`(?i)log-?_?in|sign-?_?in|logon|reset|passw|magic|confirm|verif|token|activat|recover|unlock|invit|one-?_?time|authenticat|authoriz`,
	)
	// secretLinkToken matches short words that are only secret on their own
	// ("/auth/", "?otp=") — as substrings they would hit "author" or "hotpot".
	secretLinkToken = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:auth|oauth2?|sso|otp|2fa|mfa|jwt)(?:[^a-z0-9]|$)`)
	// secretLinkParam matches query parameters that carry a credential.
	secretLinkParam = regexp.MustCompile(`(?i)[?&#;](?:code|key|apikey|sig|signature|hash|ticket|nonce|session|sid|secret|access)=`)
	// secretLinkContext matches the words around a URL that make it a key
	// whatever its path says: a magic link is often an opaque short path
	// ("https://slack.com/z/abc123") under "Sign in to Slack".
	secretLinkContext = regexp.MustCompile(
		`(?i)sign[\s_-]?in|log[\s_-]?in|log[\s_-]?on|verif|confirm|reset|magic|one[\s_-]?time|activat|unlock|authenticat|` +
			`войти|войдите|вход|подтверд|сброс|восстанов|активир|авториз`,
	)

	// The password patterns match a password or key handed over in the text,
	// each as (keyword)(what separates it from the value)(value).
	// passwordAfterSeparator: "Password: hunter2", "your temporary password
	// is X7!k", "API key: sk-…".
	passwordAfterSeparator = regexp.MustCompile(`(?i)` + passwordKeyword + `(\s*[:=：]\s*|\s+(?:is|—|это)\s+)(\S+)`)
	// passwordAfterWords: a few words in between — "Пароль для входа:
	// Qw7!zzzz", "your password for Acme is Xy7!pq9".
	passwordAfterWords = regexp.MustCompile(
		`(?i)` + passwordKeyword + `((?:[ \t]+[^\s:=：]+){1,4}?(?:[ \t]*[:=：][ \t]*|[ \t]+(?:is|—|это|-)[ \t]+))(\S+)`,
	)
	// passwordAfterSpace: nothing but a space — "Ваш временный пароль 7Hk!2pQ".
	passwordAfterSpace = regexp.MustCompile(`(?i)` + passwordKeyword + `([ \t]+)(\S+)`)
	// strongSeparator is a ":" or "=" right after the keyword: whatever
	// follows it is the value, even a plain word.
	strongSeparator = regexp.MustCompile(`^\s*[:=：]\s*$`)

	// cardPattern matches 13–19 digits, optionally grouped by spaces or
	// dashes, starting like a payment card number (2–6: Mir, Visa,
	// Mastercard, Amex, Discover, UnionPay …). Luhn decides the rest.
	cardPattern = regexp.MustCompile(`\b[2-6]\d{3}(?:[ -]?\d){9,15}\b`)

	// codeCandidate matches what a one-time code looks like: 4–8 digits,
	// grouped digits (123 456, 1234-5678, 55 21 93), or 4–10 capital letters
	// and digits mixed (X7KD2P). Longer alternatives come first so a grouped
	// code is taken whole.
	codeCandidate = regexp.MustCompile(
		`\b(?:\d{4}[ -]\d{4}|\d{3}[ -]\d{3}|\d{2}(?:[ -]\d{2}){2,3}|\d{4,8}|[A-Z0-9]{4,10})\b`,
	)
	// codeKeyword is the word that makes a number next to it a one-time code.
	// Go's \b is ASCII-only, so the Russian stems are matched as substrings.
	codeKeyword = regexp.MustCompile(
		`(?i)\b(?:codes?|otp|passcode|pin|verification|verify|2fa|mfa|one[- ]time|sign[- ]?ins?|log[- ]?ins?|log[- ]?on|` +
			`authenticat\w*)\b|код|подтвержд|одноразов|проверочн|вход|войти|войдите`,
	)
	// referenceWord names a number that is a reference, not a secret: an order,
	// an invoice, a postcode, a promo code. It must end right before the
	// number.
	referenceWord = regexp.MustCompile(
		`(?i)(?:^|[^\p{L}\p{N}])(?:order|invoice|ticket|tracking|account|acct|booking|reservation|ref|reference|case|customer|` +
			`member|policy|item|sku|id|no|nr|number|zip|zip\s*code|postal\s*code|post\s*code|postcode|area\s*code|` +
			`country\s*code|error\s*code|status\s*code|promo\s*code|discount\s*code|coupon(?:\s*code)?|voucher(?:\s*code)?|` +
			`номер|заказ\p{L}*|сч[её]т\p{L}*|индекс|промокод)\s*(?:#|№|:|\.)?\s*$`,
	)
	// unitSuffix marks a number with a unit or an ordinal glued to it ("10PM",
	// "15TH", "4K", "500MB") — a quantity, not a code.
	unitSuffix = regexp.MustCompile(`(?i)^\d+(?:st|nd|rd|th|am|pm|h|hr|hrs|m|min|mins|s|sec|secs|d|x|k|kb|mb|gb|tb|px)$`)
)

// redactSecrets masks what would let whoever reads the text act as the user:
// one-time codes, sign-in and reset links, passwords and card numbers. It
// returns the masked text and how many secrets were masked.
//
// The order matters. Links go first so digits inside a URL are not mistaken
// for codes; cards before codes so a card number is masked whole rather than
// in four-digit pieces.
func redactSecrets(text string) (string, int) {
	total := 0
	for _, redact := range []func(string) (string, int){redactLinks, redactPasswords, redactCards, redactCodes} {
		var count int
		text, count = redact(text)
		total += count
	}
	return text, total
}

// redactLinks replaces a secret-bearing URL with its host: the agent may know
// that "acme.example sent a sign-in link", but not the link. A URL is secret
// by what it says (a sign-in or reset path, a credential parameter, a long
// opaque token) or by what the text around it says ("Sign in to Slack").
func redactLinks(text string) (string, int) {
	matches := linkPattern.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	var b strings.Builder
	last, count := 0, 0
	for _, m := range matches {
		match := text[m[0]:m[1]]
		link := strings.TrimRight(match, ".,;:!?*_")
		host, rest, userinfo := splitLink(link)
		if !userinfo && !isSecretLink(rest, text[:m[0]]) {
			continue
		}
		if host == "" {
			host = "an unknown host"
		}
		b.WriteString(text[last:m[0]])
		b.WriteString("[redacted link to " + host + "]")
		b.WriteString(match[len(link):])
		last = m[1]
		count++
	}
	if count == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), count
}

// splitLink splits a URL into its lowercased host (with port) and everything
// after it. userinfo reports a "user:password@" part, which is a credential
// whatever the rest says.
func splitLink(link string) (string, string, bool) {
	after := link
	if _, rest, found := strings.Cut(link, "://"); found {
		after = rest
	}
	end := strings.IndexAny(after, "/?#")
	authority, rest := after, ""
	if end >= 0 {
		authority, rest = after[:end], after[end:]
	}
	userinfo := false
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority, userinfo = authority[at+1:], true
	}
	return strings.ToLower(authority), rest, userinfo
}

// isSecretLink decides a URL with no credential in its authority. A bare host
// carries no key, whatever the text around it says.
func isSecretLink(rest, before string) bool {
	if rest == "" || rest == "/" {
		return false
	}
	return isSecretLinkPath(rest) || hasOpaqueToken(rest) || secretLinkContext.MatchString(linkContext(before))
}

func isSecretLinkPath(rest string) bool {
	return secretLinkWord.MatchString(rest) || secretLinkToken.MatchString(rest) || secretLinkParam.MatchString(rest)
}

// linkContext is the text that says what a URL is for: a Markdown link's label
// with the words before it, or the words before a bare URL. Line breaks do not
// end it: "Click below to sign in:" is often a line of its own above the link.
func linkContext(before string) string {
	if strings.HasSuffix(before, "](") {
		window := lastRunes(before[:len(before)-len("](")], linkLabelRunes)
		if open := strings.LastIndex(window, "["); open >= 0 {
			return lastRunes(window[:open], linkContextBefore) + " " + window[open+1:]
		}
		return window
	}
	return lastRunes(before, linkContextBefore)
}

// hasOpaqueToken reports a run of letters and digits in a URL that reads as a
// key rather than a word: a long hex or base64 token, as magic links, invites
// and shared-document links carry. Slugs ("how-to-reset-2026") and UUIDs are
// split by their dashes into short runs and do not count.
func hasOpaqueToken(rest string) bool {
	start := -1
	for i := 0; i <= len(rest); i++ {
		if i < len(rest) && isASCIIAlnum(rest[i]) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && isOpaqueRun(rest[start:i]) {
			return true
		}
		start = -1
	}
	return false
}

func isOpaqueRun(run string) bool {
	if len(run) < mixedCaseTokenRunes {
		return false
	}
	var digit, upper, lower bool
	for i := range len(run) {
		switch c := run[i]; {
		case c >= '0' && c <= '9':
			digit = true
		case c >= 'A' && c <= 'Z':
			upper = true
		default:
			lower = true
		}
	}
	if !digit || (!upper && !lower) {
		return false
	}
	return len(run) >= opaqueTokenRunes || (upper && lower)
}

func isASCIIAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// redactPasswords masks the value handed over after a password or key word.
// After a bare ":" or "=" right after the keyword the value is masked whatever
// it is; in every other form — "is", a few words in between, a plain space —
// the value must also look like a password (see looksLikePassword), so "the
// password is required" and "password reset instructions" survive.
func redactPasswords(text string) (string, int) {
	total := 0
	for _, pattern := range []*regexp.Regexp{passwordAfterSeparator, passwordAfterWords, passwordAfterSpace} {
		var count int
		text, count = redactPasswordValues(text, pattern)
		total += count
	}
	return text, total
}

func redactPasswordValues(text string, pattern *regexp.Regexp) (string, int) {
	matches := pattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	var b strings.Builder
	last, count := 0, 0
	for _, m := range matches {
		separator := text[m[4]:m[5]]
		valueStart, valueEnd := m[6], m[7]
		value := text[valueStart:valueEnd]
		if strings.HasPrefix(value, redactedPrefix) {
			continue
		}
		if !strongSeparator.MatchString(separator) && !looksLikePassword(value) {
			continue
		}
		b.WriteString(text[last:valueStart])
		b.WriteString(redactedPassword)
		last = valueEnd
		count++
	}
	if count == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), count
}

// looksLikePassword reports a word that reads as a password: six characters or
// more with a digit or a symbol, and not a link (a settings page named after
// "change your password" is not the password).
func looksLikePassword(value string) bool {
	value = strings.TrimRight(value, ".,;!?")
	if utf8.RuneCountInString(value) < minPasswordValueRunes {
		return false
	}
	// "password at https://…" splits the link at its colon: "//…" is the
	// rest of a link, not a value.
	lower := strings.ToLower(value)
	if strings.Contains(lower, "://") || strings.HasPrefix(lower, "//") || strings.HasPrefix(lower, "www.") {
		return false
	}
	return strings.IndexFunc(value, func(r rune) bool { return !unicode.IsLetter(r) }) >= 0
}

// redactCards masks card numbers: 13–19 digits with a valid Luhn check digit.
func redactCards(text string) (string, int) {
	count := 0
	out := cardPattern.ReplaceAllStringFunc(text, func(match string) string {
		digits := strings.NewReplacer(" ", "", "-", "").Replace(match)
		if len(digits) < 13 || len(digits) > 19 || !luhnValid(digits) {
			return match
		}
		count++
		return redactedCard
	})
	return out, count
}

// luhnValid reports whether the digits end in a valid Luhn check digit.
func luhnValid(digits string) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// redactCodes masks one-time codes: short numbers, or short runs of capitals
// and digits, announced as a code.
func redactCodes(text string) (string, int) {
	matches := codeCandidate.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	var b strings.Builder
	last, count := 0, 0
	for _, m := range matches {
		if !isCodeShaped(text[m[0]:m[1]]) || !isOneTimeCode(text, m[0], m[1]) {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(redactedCode)
		last = m[1]
		count++
	}
	if count == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), count
}

// isCodeShaped keeps what codeCandidate matched only if it can be a code: a
// run of capitals and digits needs both (a word in capitals is a word, a run
// of digits is judged as a number), and a number with a unit or an ordinal
// glued to it ("10PM") is a quantity.
func isCodeShaped(candidate string) bool {
	if strings.IndexFunc(candidate, func(r rune) bool { return r >= 'A' && r <= 'Z' }) < 0 {
		// Digits, maybe grouped. An ungrouped run is a code up to 8 digits
		// long; the capitals-and-digits alternative must not stretch that to
		// a 10-digit phone number.
		return strings.ContainsAny(candidate, " -") || len(candidate) <= maxDigitCode
	}
	if len(candidate) < minAlphanumericCode || len(candidate) > maxAlphanumericCode {
		return false
	}
	return strings.ContainsAny(candidate, "0123456789") && !unitSuffix.MatchString(candidate)
}

func isOneTimeCode(text string, start, end int) bool {
	if isYear(text[start:end]) {
		return false
	}
	before, after := text[:start], text[end:]
	if partOfLargerNumber(before, after) || referenceWord.MatchString(lastRunes(before, referenceContext)) {
		return false
	}
	return codeKeyword.MatchString(lastRunes(before, codeContextBefore)) ||
		codeKeyword.MatchString(firstRunes(after, codeContextAfter)) ||
		codeKeyword.MatchString(labelBefore(before))
}

// labelBefore is the label a value is written after ("… для входа в аккаунт
// Госуслуги: 482913"): the text from the start of its sentence or line to the
// colon right before the value, or "" when the value does not follow a colon.
func labelBefore(before string) string {
	trimmed := strings.TrimRight(before, " \t")
	label, found := strings.CutSuffix(trimmed, ":")
	if !found {
		if label, found = strings.CutSuffix(trimmed, "："); !found {
			return ""
		}
	}
	label = lastRunes(label, labelContext)
	if cut := strings.LastIndexAny(label, ".!?;\n"); cut >= 0 {
		label = label[cut+1:]
	}
	return label
}

func isYear(candidate string) bool {
	if len(candidate) != 4 {
		return false
	}
	year, err := strconv.Atoi(candidate)
	return err == nil && year >= firstYear && year <= lastYear
}

// partOfLargerNumber reports whether the candidate is one piece of a date, a
// time, a phone number, an amount or a reference ("#1234").
func partOfLargerNumber(before, after string) bool {
	prev, prevSize := utf8.DecodeLastRuneInString(before)
	if strings.ContainsRune("#№$€£¥₽+", prev) {
		return true
	}
	if prevSize > 0 && (strings.ContainsRune("-/.:,", prev) || prev == ' ') {
		if beforePrev, _ := utf8.DecodeLastRuneInString(before[:len(before)-prevSize]); unicode.IsDigit(beforePrev) {
			return true
		}
	}
	next, nextSize := utf8.DecodeRuneInString(after)
	if next == '%' {
		return true
	}
	if nextSize > 0 && strings.ContainsRune("-/.:,", next) {
		if afterNext, _ := utf8.DecodeRuneInString(after[nextSize:]); unicode.IsDigit(afterNext) {
			return true
		}
	}
	return false
}

// lastRunes is the tail of s, at most n runes long.
func lastRunes(s string, n int) string {
	count := 0
	for i := len(s); i > 0; {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
		count++
		if count == n {
			return s[i:]
		}
	}
	return s
}

// firstRunes is the head of s, at most n runes long.
func firstRunes(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
