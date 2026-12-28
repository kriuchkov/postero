package smtp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"time"

	gomail "github.com/emersion/go-message/mail"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
)

// WithProtection makes the repository sign and/or encrypt what it sends
// (OpenPGP, RFC 3156).
func (r *Repository) WithProtection(crypto ports.MessageCrypto, policy models.ProtectionPolicy) *Repository {
	r.crypto = crypto
	r.policy = policy
	return r
}

// protect wraps the message in PGP/MIME or S/MIME, as the policy says. It
// encrypts when the policy asks and every recipient (and the sender, to read
// their own copy) has a usable key, and signs when the policy asks. When
// neither applies the plain payload goes out as before; when protecting was
// possible but failed, nothing is sent — a message meant to be private must
// not leak out in the clear.
func (r *Repository) protect(ctx context.Context, from string, message *models.Message, recipients []string, plain []byte) ([]byte, error) {
	if r.crypto == nil || (!r.policy.Sign && !r.policy.Encrypt) {
		return plain, nil
	}
	kind := r.policy.Kind
	if kind != models.CryptoSMIME {
		kind = models.CryptoPGP
	}
	encryptTo := append(append([]string{}, recipients...), addressOf(from))
	encrypt := r.policy.Encrypt && r.crypto.CanEncrypt(ctx, kind, encryptTo)
	if !encrypt && !r.policy.Sign {
		return plain, nil
	}

	entity, err := protectedEntity(message)
	if err != nil {
		return nil, err
	}
	headers, err := outerHeaders(from, message)
	if err != nil {
		return nil, err
	}
	var part []byte
	if kind == models.CryptoSMIME {
		part, err = r.smimePart(ctx, entity, encrypt, encryptTo)
	} else {
		part, err = r.pgpPart(ctx, entity, encrypt, encryptTo)
	}
	if err != nil {
		return nil, err
	}

	// part is a whole MIME entity (its own Content-* headers, a blank line,
	// the body): the message's headers go on top of it.
	var out bytes.Buffer
	for _, header := range headers {
		out.WriteString(header + "\r\n")
	}
	out.Write(part)
	return out.Bytes(), nil
}

// pgpPart is the PGP/MIME entity (RFC 3156): multipart/encrypted, signed
// inside the OpenPGP message when asked, or multipart/signed.
func (r *Repository) pgpPart(ctx context.Context, entity []byte, encrypt bool, encryptTo []string) ([]byte, error) {
	boundary := newBoundary()
	var part bytes.Buffer
	if encrypt {
		signKey := ""
		if r.policy.Sign {
			signKey = r.policy.Key
		}
		ciphertext, err := r.crypto.Encrypt(ctx, models.CryptoPGP, encryptTo, signKey, entity)
		if err != nil {
			return nil, err
		}
		part.WriteString(`Content-Type: multipart/encrypted; protocol="application/pgp-encrypted"; boundary="` + boundary + "\"\r\n\r\n")
		part.WriteString("This is an OpenPGP/MIME encrypted message (RFC 4880 and 3156)\r\n")
		part.WriteString("--" + boundary + "\r\nContent-Type: application/pgp-encrypted\r\n")
		part.WriteString("Content-Description: PGP/MIME version identification\r\n\r\nVersion: 1\r\n\r\n")
		part.WriteString("--" + boundary + "\r\nContent-Type: application/octet-stream; name=\"encrypted.asc\"\r\n")
		part.WriteString(
			"Content-Description: OpenPGP encrypted message\r\nContent-Disposition: inline; filename=\"encrypted.asc\"\r\n\r\n",
		)
		part.Write(crlf(ciphertext))
		part.WriteString("\r\n--" + boundary + "--\r\n")
		return part.Bytes(), nil
	}
	signature, err := r.crypto.Sign(ctx, models.CryptoPGP, r.policy.Key, entity)
	if err != nil {
		return nil, err
	}
	part.WriteString(
		`Content-Type: multipart/signed; micalg=pgp-sha256; protocol="application/pgp-signature"; boundary="` + boundary + "\"\r\n\r\n",
	)
	part.WriteString("This is an OpenPGP/MIME signed message (RFC 4880 and 3156)\r\n")
	part.WriteString("--" + boundary + "\r\n")
	part.Write(entity)
	part.WriteString("\r\n--" + boundary + "\r\n")
	part.WriteString("Content-Type: application/pgp-signature; name=\"signature.asc\"\r\n")
	part.WriteString(
		"Content-Description: OpenPGP digital signature\r\nContent-Disposition: attachment; filename=\"signature.asc\"\r\n\r\n",
	)
	part.Write(crlf(signature))
	part.WriteString("\r\n--" + boundary + "--\r\n")
	return part.Bytes(), nil
}

// smimePart is the S/MIME entity (RFC 8551): multipart/signed with a
// detached smime.p7s signature, and — when encrypting — that (or the plain
// entity) enveloped in an application/pkcs7-mime smime.p7m.
func (r *Repository) smimePart(ctx context.Context, entity []byte, encrypt bool, encryptTo []string) ([]byte, error) {
	part := entity
	if r.policy.Sign {
		signature, err := r.crypto.Sign(ctx, models.CryptoSMIME, r.policy.Key, entity)
		if err != nil {
			return nil, err
		}
		boundary := newBoundary()
		var signed bytes.Buffer
		signed.WriteString(
			`Content-Type: multipart/signed; protocol="application/pkcs7-signature"; micalg=sha-256; boundary="` + boundary + "\"\r\n\r\n",
		)
		signed.WriteString("This is an S/MIME signed message\r\n")
		signed.WriteString("--" + boundary + "\r\n")
		signed.Write(entity)
		signed.WriteString("\r\n--" + boundary + "\r\n")
		signed.WriteString("Content-Type: application/pkcs7-signature; name=\"smime.p7s\"\r\nContent-Transfer-Encoding: base64\r\n")
		signed.WriteString("Content-Disposition: attachment; filename=\"smime.p7s\"\r\n\r\n")
		signed.WriteString(base64Lines(signature))
		signed.WriteString("--" + boundary + "--\r\n")
		part = signed.Bytes()
	}
	if !encrypt {
		return part, nil
	}
	ciphertext, err := r.crypto.Encrypt(ctx, models.CryptoSMIME, encryptTo, "", part)
	if err != nil {
		return nil, err
	}
	var enveloped bytes.Buffer
	enveloped.WriteString("Content-Type: application/pkcs7-mime; smime-type=enveloped-data; name=\"smime.p7m\"\r\n")
	enveloped.WriteString("Content-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=\"smime.p7m\"\r\n\r\n")
	enveloped.WriteString(base64Lines(ciphertext))
	return enveloped.Bytes(), nil
}

// base64Lines encodes binary data in 76-character CRLF lines (RFC 2045).
func base64Lines(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var lines strings.Builder
	for len(encoded) > 76 {
		lines.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	lines.WriteString(encoded + "\r\n")
	return lines.String()
}

// protectedEntity is the message body as a MIME entity that survives any
// relay unchanged — 7-bit transfer encodings and CRLF line ends — since a
// signature breaks on a single re-encoded byte.
func protectedEntity(message *models.Message) ([]byte, error) {
	message = withRenderedHTML(message)
	if len(message.Attachments) == 0 && strings.TrimSpace(message.HTML) == "" {
		var encoded bytes.Buffer
		writer := quotedprintable.NewWriter(&encoded)
		if _, err := writer.Write([]byte(strings.ReplaceAll(message.Body, "\r\n", "\n"))); err != nil {
			return nil, errors.Wrap(err, "encode body")
		}
		if err := writer.Close(); err != nil {
			return nil, errors.Wrap(err, "encode body")
		}
		return crlf(
			[]byte("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n" + encoded.String()),
		), nil
	}

	var buffer bytes.Buffer
	writer, err := gomail.CreateWriter(&buffer, gomail.Header{})
	if err != nil {
		return nil, errors.Wrap(err, "create mime writer")
	}
	if err := writeInlineParts(writer, message); err != nil {
		return nil, err
	}
	if err := writeAttachments(writer, message.Attachments); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, errors.Wrap(err, "close mime writer")
	}
	return crlf(buffer.Bytes()), nil
}

// outerHeaders are the message's own headers, which stay outside the
// signed or encrypted entity.
func outerHeaders(from string, message *models.Message) ([]string, error) {
	values := [][2]string{
		{"Date", time.Now().Format(time.RFC1123Z)},
		{"From", from},
		{"To", strings.Join(message.To, ", ")},
		{"Cc", strings.Join(message.Cc, ", ")},
		{"Subject", encodeHeaderText(message.Subject)},
		{"Message-Id", "<" + messageID(from, message) + ">"},
		{"In-Reply-To", formatMessageIDs(threadingIDs(message.Meta.InReplyTo))},
		{"References", formatMessageIDs(threadingIDs(message.Meta.References...))},
		{"MIME-Version", "1.0"},
	}
	var headers []string
	for _, pair := range values {
		value := sanitizeHeaderValue(pair[1])
		if value == "" {
			continue
		}
		if (pair[0] == "To" || pair[0] == "Cc") && value != "" {
			if _, err := mail.ParseAddressList(value); err != nil {
				return nil, errors.Wrapf(err, "invalid %s header", strings.ToLower(pair[0]))
			}
		}
		headers = append(headers, pair[0]+": "+value)
	}
	return headers, nil
}

func encodeHeaderText(value string) string {
	for _, r := range value {
		if r > 127 {
			return mimeWordEncoder.Encode("utf-8", value)
		}
	}
	return value
}

func addressOf(from string) string {
	if parsed, err := mail.ParseAddress(from); err == nil {
		return parsed.Address
	}
	return strings.TrimSpace(from)
}

func newBoundary() string {
	var random [12]byte
	_, _ = rand.Read(random[:])
	return "pstr-" + hex.EncodeToString(random[:])
}

func crlf(data []byte) []byte {
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(normalized, []byte("\n"), []byte("\r\n"))
}
