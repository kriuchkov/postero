package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactSecretsMasksWhatWouldLetSomeoneActAsTheUser(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		in    string
		want  string
		count int
	}{
		{
			name:  "code after the word",
			in:    "Your verification code is 482913.",
			want:  "Your verification code is [redacted code].",
			count: 1,
		},
		{
			name:  "code before the word",
			in:    "482913 is your Acme login code",
			want:  "[redacted code] is your Acme login code",
			count: 1,
		},
		{
			name:  "russian code",
			in:    "Ваш код подтверждения: 4829",
			want:  "Ваш код подтверждения: [redacted code]",
			count: 1,
		},
		{
			name:  "grouped code with a dash",
			in:    "Код: 123-456",
			want:  "Код: [redacted code]",
			count: 1,
		},
		{
			name:  "grouped code with a space",
			in:    "Use code 1234 5678 to sign in",
			want:  "Use code [redacted code] to sign in",
			count: 1,
		},
		{
			name:  "code on its own line",
			in:    "Your one-time code for Acme:\n\n90210\n\nIt expires in 10 minutes.",
			want:  "Your one-time code for Acme:\n\n[redacted code]\n\nIt expires in 10 minutes.",
			count: 1,
		},
		{
			name:  "pin",
			in:    "Your new PIN 7351 is active",
			want:  "Your new PIN [redacted code] is active",
			count: 1,
		},
		{
			name:  "reset link keeps only the host",
			in:    "Reset your password: https://acme.example/reset?token=abc123XYZ.",
			want:  "Reset your password: [redacted link to acme.example].",
			count: 1,
		},
		{
			name:  "magic link in markdown",
			in:    "[Sign in](https://Login.Acme.example/m/magic?t=XYZ)",
			want:  "[Sign in]([redacted link to login.acme.example])",
			count: 1,
		},
		{
			name:  "confirm link",
			in:    "Confirm: https://accounts.example.com/email/confirm/8f3a9c",
			want:  "Confirm: [redacted link to accounts.example.com]",
			count: 1,
		},
		{
			name:  "oauth code parameter",
			in:    "https://app.example.com/callback?state=1&code=Zm9vYmFy",
			want:  "[redacted link to app.example.com]",
			count: 1,
		},
		{
			name:  "credentials in the url",
			in:    "Files: https://bob:s3cret@files.example.com/share",
			want:  "Files: [redacted link to files.example.com]",
			count: 1,
		},
		{
			name:  "link without a scheme",
			in:    "Or paste www.acme.example/login?next=/inbox into your browser",
			want:  "Or paste [redacted link to www.acme.example] into your browser",
			count: 1,
		},
		{
			name:  "api token",
			in:    "Your API token: sk-live-9f8e7d6c5b4a",
			want:  "Your API token: [redacted password]",
			count: 1,
		},
		{
			name:  "password after a colon",
			in:    "Login: bob\nPassword: hunter2",
			want:  "Login: bob\nPassword: [redacted password]",
			count: 1,
		},
		{
			name:  "russian password",
			in:    "Ваш пароль: Qw3rty!",
			want:  "Ваш пароль: [redacted password]",
			count: 1,
		},
		{
			name:  "password after is",
			in:    "Your temporary password is X7!kq9z",
			want:  "Your temporary password is [redacted password]",
			count: 1,
		},
		{
			name:  "card with spaces",
			in:    "Card: 4111 1111 1111 1111 exp 12/29",
			want:  "Card: [redacted card] exp 12/29",
			count: 1,
		},
		{
			name:  "card with dashes",
			in:    "paid with 5555-5555-5555-4444",
			want:  "paid with [redacted card]",
			count: 1,
		},
		{
			name:  "card without separators",
			in:    "number 4012888888881881 on file",
			want:  "number [redacted card] on file",
			count: 1,
		},
		{
			name:  "several at once",
			in:    "Code 482913. Or open https://acme.example/verify?c=1 — password: pa55word",
			want:  "Code [redacted code]. Or open [redacted link to acme.example] — password: [redacted password]",
			count: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, count := redactSecrets(tc.in)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.count, count)
		})
	}
}

func TestRedactSecretsLeavesOrdinaryNumbersAndLinksAlone(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"Your order 123456 has shipped.",
		"Order #98765432 — use promo code SAVE20 at checkout.",
		"Order number 12345678: your tracking code will follow.",
		"Meeting on 2026-09-24 at 14:30 in room 4012.",
		"The code freeze starts on 24.09.2026.",
		"Code review is due in 2026.",
		"Call +1 555 123 4567 to verify your booking.",
		"Our ZIP code 94103 changed.",
		"Invoice 2024-0012, total $1,234.56 (code 10%).",
		"Error code 5001 means the disk is full.",
		"Total: 12500 RUB, 3 items.",
		"The password is required to open the file.",
		"Read https://example.com/blog/post-1 for more.",
		"Profile: https://example.com/authors/jane",
		"Docs at www.example.com/guide/start.",
		"Your token is valid for another week.",
		"Card ending 4242 was charged.",
		"Order id 1234567890123 is confirmed.",
		"Reference 4111 1111 1111 1112 (not a card).",
		"See you at 10:00, building 5, floor 3.",
		"Заказ 5566778 передан в доставку, код ПВЗ будет позже.",
	} {
		got, count := redactSecrets(text)
		assert.Equal(t, text, got, "no secret in %q", text)
		assert.Zero(t, count, text)
	}
}

// TestRedactSecretsCoversCommonFormats holds the formats a first version let
// through: a keyword far before the code, sign-in wording, codes with letters,
// passwords behind a few words or a bare space, codes in three groups, and
// magic links whose URL says nothing but whose label does.
func TestRedactSecretsCoversCommonFormats(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "russian label far before the code",
			in:   "Ваш код подтверждения для входа в аккаунт Госуслуги: 482913",
			want: "Ваш код подтверждения для входа в аккаунт Госуслуги: [redacted code]",
		},
		{
			name: "english label far before the code",
			in:   "The one-time passcode you asked for to finish setting up your new profile at Acme: 551902",
			want: "The one-time passcode you asked for to finish setting up your new profile at Acme: [redacted code]",
		},
		{name: "sign in after the code", in: "Use 482913 to sign in to Slack", want: "Use [redacted code] to sign in to Slack"},
		{name: "login before the code", in: "Your Acme login: 7731", want: "Your Acme login: [redacted code]"},
		{name: "russian sign in", in: "Для входа введите 90412", want: "Для входа введите [redacted code]"},
		{name: "letters and digits", in: "Your verification code: X7KD2P", want: "Your verification code: [redacted code]"},
		{name: "letters and digits first", in: "7HK2P9 is your Acme code", want: "[redacted code] is your Acme code"},
		{name: "three groups", in: "Вход в Сбербанк Онлайн. Код: 55 21 93", want: "Вход в Сбербанк Онлайн. Код: [redacted code]"},
		{name: "password after a space", in: "Ваш временный пароль 7Hk!2pQ", want: "Ваш временный пароль [redacted password]"},
		{name: "password after words and a colon", in: "Пароль для входа: Qw7!zzzz", want: "Пароль для входа: [redacted password]"},
		{
			name: "password after words and is",
			in:   "Your password for Acme is Xy7!pq9",
			want: "Your password for Acme is [redacted password]",
		},
		{name: "api key after a space", in: "API key sk-live-abc123 for staging", want: "API key [redacted password] for staging"},
		{
			name: "markdown magic link with an opaque path",
			in:   "[Sign in to Slack](https://slack.com/z/abc123def456ghi)",
			want: "[Sign in to Slack]([redacted link to slack.com])",
		},
		{
			name: "markdown link labelled here",
			in:   "To log in, click [here](https://app.example.com/e/k29dj3)",
			want: "To log in, click [here]([redacted link to app.example.com])",
		},
		{
			name: "bare link after log in",
			in:   "Click to log in: https://app.example.com/e/k29dj3",
			want: "Click to log in: [redacted link to app.example.com]",
		},
		{
			name: "link on the line after the words",
			in:   "Нажмите, чтобы войти:\n\nhttps://id.example.ru/m/1q2w3e",
			want: "Нажмите, чтобы войти:\n\n[redacted link to id.example.ru]",
		},
		{
			name: "opaque token without any words",
			in:   "https://app.example.com/e/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0",
			want: "[redacted link to app.example.com]",
		},
		{
			name: "long hex token",
			in:   "Open https://share.example.com/f/9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08 today",
			want: "Open [redacted link to share.example.com] today",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, count := redactSecrets(tc.in)
			assert.Equal(t, tc.want, got)
			assert.Positive(t, count)
		})
	}
}

func TestRedactSecretsLeavesLookalikesAlone(t *testing.T) {
	t.Parallel()

	for _, text := range []string{
		"New sign-in to your account from iPhone15 in Berlin at 10PM.",
		"Your login from Windows 10 on 24.09.2026 at 14:30.",
		"Call 8005551234 if you did not ask for a code.",
		"Password reset instructions: follow the link below.",
		"Change your password at https://acme.example/settings/security",
		"Your password must be at least 12 characters long.",
		"Read https://example.com/blog/how-we-sign-our-releases-2026 for details.",
		"Watch https://video.example.com/watch?v=dQw4w9WgXcQ tonight.",
		"Event ID 550e8400-e29b-41d4-a716-446655440000 at https://status.example.com/incidents/550e8400-e29b-41d4-a716-446655440000",
		"Use promo code SAVE20 or coupon WINTER25 at checkout.",
		"VERIFY YOUR ADDRESS BEFORE FRIDAY.",
		"The RTX4090 review is out.",
		"https://example.com",
	} {
		got, count := redactSecrets(text)
		assert.Equal(t, text, got, "no secret in %q", text)
		assert.Zero(t, count, text)
	}
}

func TestLuhn(t *testing.T) {
	t.Parallel()

	assert.True(t, luhnValid("4111111111111111"))
	assert.True(t, luhnValid("5555555555554444"))
	assert.True(t, luhnValid("378282246310005"))
	assert.False(t, luhnValid("4111111111111112"))
	assert.False(t, luhnValid("1234567890123"))
}

func TestRuneWindows(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "кода", lastRunes("ваш кода", 4))
	assert.Equal(t, "ваш", firstRunes("ваш кода", 3))
	assert.Equal(t, "ab", lastRunes("ab", 5))
	assert.Equal(t, "ab", firstRunes("ab", 5))
}
