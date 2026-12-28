package mimeparse

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kriuchkov/postero/internal/core/models"
)

func crlfLines(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n"))
}

func TestParseExtractsTheSignedBytesExactly(t *testing.T) {
	t.Parallel()
	raw := crlfLines(
		"From: ivan@example.com",
		`Content-Type: multipart/signed; micalg=pgp-sha256; protocol="application/pgp-signature"; boundary="sig"`,
		"",
		"This is an OpenPGP/MIME signed message",
		"--sig",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Hello, --sig is not a delimiter mid-line",
		"",
		"--sig",
		"Content-Type: application/pgp-signature; name=signature.asc",
		"",
		"-----BEGIN PGP SIGNATURE-----",
		"iQEz",
		"-----END PGP SIGNATURE-----",
		"",
		"--sig--",
		"",
	)
	parsed, err := Parse(raw)
	require.NoError(t, err)
	require.NotNil(t, parsed.Signed)
	assert.Equal(t, models.CryptoPGP, parsed.Signed.Kind)
	assert.Equal(t, string(crlfLines(
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Hello, --sig is not a delimiter mid-line",
		"",
	)), string(parsed.Signed.Data), "the signed entity, up to (not including) the CRLF before the delimiter")
	assert.Equal(t, "-----BEGIN PGP SIGNATURE-----\r\niQEz\r\n-----END PGP SIGNATURE-----\r\n", string(parsed.Signed.Signature))
	assert.Contains(t, parsed.Plain, "Hello")
	require.NotNil(t, parsed.Meta.Crypto)
	assert.True(t, parsed.Meta.Crypto.Signed)
}

func TestParseDecodesSMIMESignatures(t *testing.T) {
	t.Parallel()
	raw := crlfLines(
		`Content-Type: multipart/signed; protocol="application/pkcs7-signature"; micalg=sha-256; boundary=b`,
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		"hi",
		"--b",
		"Content-Type: application/pkcs7-signature; name=smime.p7s",
		"Content-Transfer-Encoding: base64",
		"",
		"AAEC",
		"AwQ=",
		"--b--",
	)
	parsed, err := Parse(raw)
	require.NoError(t, err)
	require.NotNil(t, parsed.Signed)
	assert.Equal(t, models.CryptoSMIME, parsed.Signed.Kind)
	assert.Equal(t, []byte{0, 1, 2, 3, 4}, parsed.Signed.Signature)
}

func TestParseMarksEncryptedMail(t *testing.T) {
	t.Parallel()
	pgpMIME := crlfLines(
		`Content-Type: multipart/encrypted; protocol="application/pgp-encrypted"; boundary=e`,
		"",
		"--e",
		"Content-Type: application/pgp-encrypted",
		"",
		"Version: 1",
		"--e",
		"Content-Type: application/octet-stream; name=encrypted.asc",
		"",
		"-----BEGIN PGP MESSAGE-----",
		"hQEM",
		"-----END PGP MESSAGE-----",
		"--e--",
	)
	parsed, err := Parse(pgpMIME)
	require.NoError(t, err)
	assert.Equal(t, &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}, parsed.Meta.Crypto)

	smime := crlfLines(
		`Content-Type: application/pkcs7-mime; smime-type=enveloped-data; name=smime.p7m`,
		"Content-Transfer-Encoding: base64",
		"",
		"AAEC",
	)
	parsed, err = Parse(smime)
	require.NoError(t, err)
	assert.Equal(t, &models.CryptoStatus{Kind: models.CryptoSMIME, Encrypted: true}, parsed.Meta.Crypto)

	inline := crlfLines("Content-Type: text/plain", "", "-----BEGIN PGP MESSAGE-----", "hQEM", "-----END PGP MESSAGE-----")
	parsed, err = Parse(inline)
	require.NoError(t, err)
	assert.True(t, parsed.Meta.Crypto.Encrypted)

	clearsigned := crlfLines(
		"Content-Type: text/plain",
		"",
		"-----BEGIN PGP SIGNED MESSAGE-----",
		"Hash: SHA256",
		"",
		"hi",
		"-----BEGIN PGP SIGNATURE-----",
		"x",
		"-----END PGP SIGNATURE-----",
	)
	parsed, err = Parse(clearsigned)
	require.NoError(t, err)
	require.NotNil(t, parsed.Signed)
	assert.Nil(t, parsed.Signed.Signature, "a clearsigned text carries its own signature")
}
