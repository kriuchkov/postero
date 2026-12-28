package gpg

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/adapters/crypto/gpg/gpgtest"
	"github.com/kriuchkov/postero/internal/core/models"
)

const entity = "Content-Type: text/plain; charset=utf-8\r\n\r\nПривет, Иван\r\n"

func TestSignAndVerify(t *testing.T) {
	client := NewWithHome(gpgtest.Keyring(t, "Anna <anna@example.com>"))
	ctx := context.Background()

	signature, err := client.Sign(ctx, models.CryptoPGP, "anna@example.com", []byte(entity))
	require.NoError(t, err)
	assert.Contains(t, string(signature), "BEGIN PGP SIGNATURE")

	verdict := client.Verify(ctx, models.SignedPart{Kind: models.CryptoPGP, Data: []byte(entity), Signature: signature})
	assert.True(t, verdict.Valid, verdict.Problem)
	assert.Equal(t, "Anna <anna@example.com>", verdict.Signer)

	tampered := client.Verify(ctx, models.SignedPart{Kind: models.CryptoPGP, Data: []byte(entity + "P.S. pay here"), Signature: signature})
	assert.False(t, tampered.Valid)
	assert.Contains(t, tampered.Problem, "altered or forged")

	stranger := NewWithHome(gpgtest.Keyring(t, "Mallory <mallory@example.com>"))
	unknown := stranger.Verify(ctx, models.SignedPart{Kind: models.CryptoPGP, Data: []byte(entity), Signature: signature})
	assert.False(t, unknown.Valid)
	assert.Equal(t, "the signer's key is not in your keyring", unknown.Problem)
}

func TestEncryptAndDecrypt(t *testing.T) {
	client := NewWithHome(gpgtest.Keyring(t, "Anna <anna@example.com>"))
	ctx := context.Background()

	assert.True(t, client.CanEncrypt(ctx, models.CryptoPGP, []string{"Anna <anna@example.com>"}))
	assert.False(
		t,
		client.CanEncrypt(ctx, models.CryptoPGP, []string{"anna@example.com", "nobody@example.com"}),
		"every recipient needs a key",
	)
	assert.False(t, client.CanEncrypt(ctx, models.CryptoPGP, []string{"--homedir=/tmp"}), "not an address, not an option")
	assert.False(t, client.CanEncrypt(ctx, models.CryptoPGP, []string{"example.com"}), "a substring does not select someone's key")

	ciphertext, err := client.Encrypt(ctx, models.CryptoPGP, []string{"anna@example.com"}, "anna@example.com", []byte(entity))
	require.NoError(t, err)
	assert.Contains(t, string(ciphertext), "BEGIN PGP MESSAGE")

	content, err := client.Decrypt(ctx, models.CryptoPGP, ciphertext)
	require.NoError(t, err)
	assert.Equal(t, "Привет, Иван\r\n", content.Body, "a decrypted MIME entity is taken apart")
	require.NotNil(t, content.Signature)
	assert.True(t, content.Signature.Valid)

	stranger := NewWithHome(gpgtest.Keyring(t, "Mallory <mallory@example.com>"))
	_, err = stranger.Decrypt(ctx, models.CryptoPGP, ciphertext)
	assert.ErrorContains(t, err, "none of your keys can open it")
}

func TestMissingGnuPG(t *testing.T) {
	t.Parallel()
	client := &Client{}
	_, err := client.Sign(context.Background(), models.CryptoPGP, "a@example.com", []byte("x"))
	require.ErrorContains(t, err, "GnuPG is not installed")
	assert.False(t, client.Verify(context.Background(), models.SignedPart{Data: []byte("x")}).Valid)
}

func TestPassphrasePromptFailureSaysHowToFixIt(t *testing.T) {
	client := NewWithHome(gpgtest.ProtectedKeyring(t, "Locked <locked@example.com>"))
	ctx := context.Background()

	_, err := client.Sign(ctx, models.CryptoPGP, "locked@example.com", []byte(entity))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pinentry-mac")

	ciphertext, err := client.Encrypt(ctx, models.CryptoPGP, []string{"locked@example.com"}, "", []byte(entity))
	require.NoError(t, err, "encrypting needs only the public key")
	_, err = client.Decrypt(ctx, models.CryptoPGP, ciphertext)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not show its passphrase prompt")
}

func TestSMIMESignVerifyEncryptDecrypt(t *testing.T) {
	client := NewWithHome(gpgtest.SMIMEKeyring(t, "CN=Anna Test,O=Postero", "anna@example.com"))
	ctx := context.Background()

	signature, err := client.Sign(ctx, models.CryptoSMIME, "anna@example.com", []byte(entity))
	require.NoError(t, err)
	verdict := client.Verify(ctx, models.SignedPart{Kind: models.CryptoSMIME, Data: []byte(entity), Signature: signature})
	assert.True(t, verdict.Valid, verdict.Problem)
	assert.Contains(t, verdict.Signer, "CN=Anna Test")
	tampered := client.Verify(ctx, models.SignedPart{Kind: models.CryptoSMIME, Data: []byte(entity + "x"), Signature: signature})
	assert.False(t, tampered.Valid)

	assert.True(t, client.CanEncrypt(ctx, models.CryptoSMIME, []string{"anna@example.com"}))
	assert.False(t, client.CanEncrypt(ctx, models.CryptoSMIME, []string{"nobody@example.com"}))

	ciphertext, err := client.Encrypt(ctx, models.CryptoSMIME, []string{"anna@example.com"}, "", []byte(entity))
	require.NoError(t, err)
	content, err := client.Decrypt(ctx, models.CryptoSMIME, ciphertext)
	require.NoError(t, err)
	assert.Equal(t, "Привет, Иван\r\n", content.Body)
}
