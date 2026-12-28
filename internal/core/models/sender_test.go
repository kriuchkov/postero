package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckSender(t *testing.T) {
	t.Parallel()
	auth := func(dkim, dkimDomain, dmarc, spf string) *AuthResults {
		return &AuthResults{DKIM: dkim, DKIMDomain: dkimDomain, DMARC: dmarc, SPF: spf}
	}
	cases := []struct {
		name     string
		message  Message
		trust    SenderTrust
		contains string
	}{
		{
			"aligned DKIM",
			Message{From: "Bank <news@mail.bank.example>", Meta: MessageMeta{Auth: auth("pass", "bank.example", "", "")}},
			SenderVerified,
			"DKIM bank.example",
		},
		{"DMARC pass", Message{From: "a@x.example", Meta: MessageMeta{Auth: auth("", "", "pass", "")}}, SenderVerified, "DMARC pass"},
		{
			"DMARC fail",
			Message{From: "a@bank.example", Meta: MessageMeta{Auth: auth("pass", "evil.example", "fail", "pass")}},
			SenderSuspicious,
			"DMARC failed",
		},
		{
			"SPF fail, no DKIM",
			Message{From: "a@bank.example", Meta: MessageMeta{Auth: auth("none", "", "none", "fail")}},
			SenderSuspicious,
			"SPF failed",
		},
		{
			"signed by someone else",
			Message{From: "a@bank.example", Meta: MessageMeta{Auth: auth("pass", "mailer.example", "none", "pass")}},
			SenderUnverified,
			"signed by mailer.example",
		},
		{"no results recorded", Message{From: "a@bank.example"}, SenderUnverified, "no authentication results"},
	}
	for _, tc := range cases {
		check := CheckSender(&tc.message)
		assert.Equalf(t, tc.trust, check.Trust, tc.name)
		assert.Containsf(t, check.Summary, tc.contains, tc.name)
	}
}

func TestCheckSenderFlagsMisleadingFromLines(t *testing.T) {
	t.Parallel()
	check := CheckSender(&Message{From: `"support@bank.example" <x@evil.example>`})
	assert.Equal(t, SenderSuspicious, check.Trust)
	assert.Contains(t, check.Warnings, "the name shows another address: support@bank.example")

	check = CheckSender(&Message{From: `"PayPal.com Security" <alert@evil.example>`})
	assert.Contains(t, check.Warnings, "the name mentions paypal.com but the mail is from evil.example")

	check = CheckSender(&Message{
		From: "Boss <boss@corp.example>",
		Meta: MessageMeta{
			Auth:    &AuthResults{DKIM: "pass", DKIMDomain: "corp.example"},
			ReplyTo: []string{"Boss <boss.private@gmail.example>"},
		},
	})
	assert.Equal(t, SenderVerified, check.Trust, "a verified sender stays verified")
	assert.Contains(t, check.Warnings, "replies go to boss.private@gmail.example")

	quiet := CheckSender(
		&Message{From: "Облако 360 <hello@news.shop.example>", Meta: MessageMeta{ReplyTo: []string{"noreply@shop.example"}}},
	)
	assert.Empty(t, quiet.Warnings, "a reply-to on the same organisation is normal")
}

func TestParseUnsubscribe(t *testing.T) {
	t.Parallel()
	u := ParseUnsubscribe("<mailto:leave@list.example?subject=stop>, <https://list.example/u?x=1>", "List-Unsubscribe=One-Click")
	assert.Equal(t, UnsubscribeOneClick, u.Method())
	target, ok := u.MailtoTarget()
	assert.True(t, ok)
	assert.Equal(t, MailtoTarget{Address: "leave@list.example", Subject: "stop"}, target)

	assert.Equal(t, UnsubscribeMail, ParseUnsubscribe("<mailto:leave@list.example>, <https://list.example/u>", "").Method(),
		"without one-click the mail is safer than a web page")
	assert.Equal(t, UnsubscribeWeb, ParseUnsubscribe("<https://list.example/u>", "").Method())
	assert.Nil(t, ParseUnsubscribe("<http://list.example/u>", "List-Unsubscribe=One-Click"), "cleartext http is not used")
	assert.Equal(t, UnsubscribeNone, (*Unsubscribe)(nil).Method())
	target, _ = ParseUnsubscribe("<mailto:leave@list.example>", "").MailtoTarget()
	assert.Equal(t, "unsubscribe", target.Subject)
}

func TestParseUnsubscribeKeepsCommasInsideBrackets(t *testing.T) {
	t.Parallel()
	u := ParseUnsubscribe(
		"<https://list.example/u?ids=1,2,3&t=a,b>, <mailto:leave@list.example?subject=stop,now>",
		"List-Unsubscribe=One-Click",
	)
	require.NotNil(t, u)
	assert.Equal(t, "https://list.example/u?ids=1,2,3&t=a,b", u.HTTPS)
	assert.Equal(t, "mailto:leave@list.example?subject=stop,now", u.Mailto)

	folded := ParseUnsubscribe("<https://list.example/u?id=\r\n 12345> (web), <mailto:leave@list.example>", "")
	require.NotNil(t, folded)
	assert.Equal(t, "https://list.example/u?id=12345", folded.HTTPS, "a folded header loses its whitespace, a comment is ignored")

	bare := ParseUnsubscribe("https://list.example/u, mailto:leave@list.example", "")
	require.NotNil(t, bare)
	assert.Equal(t, "https://list.example/u", bare.HTTPS, "a value without brackets still splits on commas")
	assert.Equal(t, "mailto:leave@list.example", bare.Mailto)
}

func TestMailRules(t *testing.T) {
	t.Parallel()
	newsletter := func() *Message {
		return &Message{
			From:    "News <news@shop.example>",
			Subject: "Sale",
			Labels:  []string{"inbox"},
			Meta:    MessageMeta{Unsubscribe: &Unsubscribe{HTTPS: "https://x"}},
		}
	}
	rules := []MailRule{
		{Name: "shop", From: "@shop.example", ListOnly: true, Label: "promo", Archive: true, MarkRead: true},
		{Name: "never", Subject: "invoice", Star: true},
		{Name: "empty", Label: "everything"},
	}
	msg := newsletter()
	assert.Equal(t, []string{"shop"}, ApplyRules(rules, msg))
	assert.Equal(t, []string{"promo", "archive"}, msg.Labels)
	assert.True(t, msg.IsRead)
	assert.False(t, msg.IsStarred)

	personal := &Message{From: "friend@shop.example", Labels: []string{"inbox"}}
	assert.Empty(t, ApplyRules(rules[:1], personal), "list-only rules skip personal mail")

	spam := newsletter()
	MailRule{From: "shop", Spam: true}.Apply(spam)
	assert.True(t, spam.IsSpam)
	assert.Equal(t, []string{"spam"}, spam.Labels)
}

func TestNextSendAttemptBacksOff(t *testing.T) {
	t.Parallel()
	now := testTime()
	assert.Equal(t, now.Add(retryDelay(1)), NextSendAttempt(now, 1))
	assert.True(t, NextSendAttempt(now, 2).After(NextSendAttempt(now, 1)))
	assert.Equal(t, NextSendAttempt(now, 4), NextSendAttempt(now, 40), "the last delay repeats")
}
