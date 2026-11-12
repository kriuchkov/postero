package smtp

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/adapters/crypto/gpg"
	"github.com/kriuchkov/postero/internal/adapters/crypto/gpg/gpgtest"
	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/mimeparse"
)

func protectedMessage() *models.Message {
	return &models.Message{
		ID: "draft-7", To: []string{"anna@example.com"}, Subject: "План на четверг",
		Body: "Привет! Созвонимся в 15:00.\nСтрока с = знаком и длинная " + string(bytes.Repeat([]byte("очень "), 20)),
		Meta: models.MessageMeta{InReplyTo: "a@x"},
	}
}

// TestSignedMailVerifiesOnTheOtherSide sends a signed message through the
// payload builder, reads it back the way a fetched message is read, and checks
// the signature with gpg — the whole round trip a recipient's client makes.
func TestSignedMailVerifiesOnTheOtherSide(t *testing.T) {
	crypto := gpg.NewWithHome(gpgtest.Keyring(t, "Anna <anna@example.com>"))
	repo := (&Repository{}).WithProtection(crypto, models.ProtectionPolicy{Key: "anna@example.com", Sign: true})
	message := protectedMessage()
	plain, err := buildMessagePayload("Anna <anna@example.com>", message)
	require.NoError(t, err)

	out, err := repo.protect(context.Background(), "Anna <anna@example.com>", message, []string{"anna@example.com"}, plain)
	require.NoError(t, err)
	assert.Contains(t, string(out), "In-Reply-To: <a@x>", "threading headers stay outside the signed part")
	assert.Contains(t, string(out), "Subject: =?utf-8?q?", "non-ASCII headers are encoded")

	parsed, err := mimeparse.Parse(out)
	require.NoError(t, err)
	require.NotNil(t, parsed.Signed)
	verdict := crypto.Verify(context.Background(), *parsed.Signed)
	assert.True(t, verdict.Valid, verdict.Problem)
	assert.Equal(t, message.Body, strings.ReplaceAll(parsed.Plain, "\r\n", "\n"), "MIME text travels with CRLF line ends")
}

func TestEncryptedMailOpensOnTheOtherSide(t *testing.T) {
	crypto := gpg.NewWithHome(gpgtest.Keyring(t, "Anna <anna@example.com>"))
	repo := (&Repository{}).WithProtection(crypto, models.ProtectionPolicy{Key: "anna@example.com", Sign: true, Encrypt: true})
	message := protectedMessage()
	plain, err := buildMessagePayload("anna@example.com", message)
	require.NoError(t, err)

	out, err := repo.protect(context.Background(), "anna@example.com", message, []string{"anna@example.com"}, plain)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "Созвонимся", "the body never travels in the clear")

	parsed, err := mimeparse.Parse(out)
	require.NoError(t, err)
	require.NotNil(t, parsed.Meta.Crypto)
	assert.True(t, parsed.Meta.Crypto.Encrypted)
	var ciphertext []byte
	for _, attachment := range parsed.Attachments {
		if bytes.Contains(attachment.Data, []byte("BEGIN PGP MESSAGE")) {
			ciphertext = attachment.Data
		}
	}
	require.NotNil(t, ciphertext)
	content, err := crypto.Decrypt(context.Background(), models.CryptoPGP, ciphertext)
	require.NoError(t, err)
	assert.Equal(t, message.Body, strings.ReplaceAll(content.Body, "\r\n", "\n"))
	require.NotNil(t, content.Signature)
	assert.True(t, content.Signature.Valid)
}

// fakeCrypto records what protect asked for.
type fakeCrypto struct {
	ports.MessageCrypto

	canEncrypt bool
	signed     int
	encrypted  int
}

func (f *fakeCrypto) CanEncrypt(context.Context, string, []string) bool { return f.canEncrypt }
func (f *fakeCrypto) Sign(context.Context, string, string, []byte) ([]byte, error) {
	f.signed++
	return []byte("-----BEGIN PGP SIGNATURE-----\nx\n-----END PGP SIGNATURE-----\n"), nil
}

func (f *fakeCrypto) Encrypt(context.Context, string, []string, string, []byte) ([]byte, error) {
	f.encrypted++
	return []byte("-----BEGIN PGP MESSAGE-----\nx\n-----END PGP MESSAGE-----\n"), nil
}

func TestProtectionPolicy(t *testing.T) {
	t.Parallel()
	message := protectedMessage()
	plain := []byte("plain payload")
	ctx := context.Background()

	// Encryption wanted but a recipient has no key, no signing: sent as is.
	crypto := &fakeCrypto{}
	out, err := (&Repository{}).WithProtection(crypto, models.ProtectionPolicy{Encrypt: true}).
		protect(ctx, "a@x.example", message, message.To, plain)
	require.NoError(t, err)
	assert.Equal(t, plain, out)

	// ...with signing: signed, not encrypted.
	crypto = &fakeCrypto{}
	out, err = (&Repository{}).WithProtection(crypto, models.ProtectionPolicy{Encrypt: true, Sign: true}).
		protect(ctx, "a@x.example", message, message.To, plain)
	require.NoError(t, err)
	assert.Equal(t, 1, crypto.signed)
	assert.Zero(t, crypto.encrypted)
	assert.Contains(t, string(out), "multipart/signed")

	// Every recipient has a key: encrypted (and signed inside).
	crypto = &fakeCrypto{canEncrypt: true}
	out, err = (&Repository{}).WithProtection(crypto, models.ProtectionPolicy{Encrypt: true, Sign: true}).
		protect(ctx, "a@x.example", message, message.To, plain)
	require.NoError(t, err)
	assert.Equal(t, 1, crypto.encrypted)
	assert.Contains(t, string(out), "multipart/encrypted")

	// No policy: untouched.
	out, err = (&Repository{}).protect(ctx, "a@x.example", message, message.To, plain)
	require.NoError(t, err)
	assert.Equal(t, plain, out)
}

// TestSMIMEMailRoundTrip signs and encrypts through the payload builder with
// a real gpgsm, reads the message back as a fetched one, opens it and checks
// the signature inside — what an S/MIME client on the other side does.
func TestSMIMEMailRoundTrip(t *testing.T) {
	crypto := gpg.NewWithHome(gpgtest.SMIMEKeyring(t, "CN=Anna Test,O=Postero", "anna@example.com"))
	ctx := context.Background()
	message := protectedMessage()
	plain, err := buildMessagePayload("anna@example.com", message)
	require.NoError(t, err)

	signedOnly := (&Repository{}).WithProtection(
		crypto,
		models.ProtectionPolicy{Kind: models.CryptoSMIME, Key: "anna@example.com", Sign: true},
	)
	out, err := signedOnly.protect(ctx, "anna@example.com", message, []string{"anna@example.com"}, plain)
	require.NoError(t, err)
	parsed, err := mimeparse.Parse(out)
	require.NoError(t, err)
	require.NotNil(t, parsed.Signed)
	assert.Equal(t, models.CryptoSMIME, parsed.Signed.Kind)
	verdict := crypto.Verify(ctx, *parsed.Signed)
	assert.True(t, verdict.Valid, verdict.Problem)

	both := (&Repository{}).WithProtection(
		crypto,
		models.ProtectionPolicy{Kind: models.CryptoSMIME, Key: "anna@example.com", Sign: true, Encrypt: true},
	)
	out, err = both.protect(ctx, "anna@example.com", message, []string{"anna@example.com"}, plain)
	require.NoError(t, err)
	assert.Contains(t, string(out), "application/pkcs7-mime; smime-type=enveloped-data")
	assert.NotContains(t, string(out), "Созвонимся")

	parsed, err = mimeparse.Parse(out)
	require.NoError(t, err)
	require.NotNil(t, parsed.Meta.Crypto)
	assert.Equal(t, &models.CryptoStatus{Kind: models.CryptoSMIME, Encrypted: true}, parsed.Meta.Crypto)
	require.Len(t, parsed.Attachments, 1)
	content, err := crypto.Decrypt(ctx, models.CryptoSMIME, parsed.Attachments[0].Data)
	require.NoError(t, err)
	assert.Equal(t, message.Body, strings.ReplaceAll(content.Body, "\r\n", "\n"))
	require.NotNil(t, content.Signature, "the signature inside the envelope is checked")
	assert.True(t, content.Signature.Valid, content.Signature.Problem)
}
