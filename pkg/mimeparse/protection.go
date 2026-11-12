package mimeparse

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"strings"

	"github.com/emersion/go-message/textproto"

	"github.com/kriuchkov/postero/internal/core/models"
)

// Parse takes a raw message apart, and notes the OpenPGP or S/MIME
// protection it carries: the signed bytes and signature of a signed message
// (verified later, by the crypto adapter), or that it is encrypted (decrypted
// only when the user asks).
func Parse(data []byte) (Message, error) {
	parsed, err := parseEntity(bytes.NewReader(data))
	if err != nil {
		return parsed, err
	}
	inspectProtection(data, &parsed)
	return parsed, nil
}

const (
	pgpMessageArmor = "-----BEGIN PGP MESSAGE-----"
	pgpSignedArmor  = "-----BEGIN PGP SIGNED MESSAGE-----"
	pgpSignatureEnd = "-----END PGP SIGNATURE-----"
)

func inspectProtection(data []byte, parsed *Message) {
	header, body, err := splitEntity(data)
	if err != nil {
		return
	}
	mediaType, params, _ := mime.ParseMediaType(header.Get("Content-Type"))
	protocol := strings.ToLower(params["protocol"])

	switch mediaType {
	case "multipart/signed":
		kind := signatureKind(protocol)
		if kind == "" {
			return
		}
		parsed.Meta.Crypto = &models.CryptoStatus{Kind: kind, Signed: true}
		parts := splitMultipart(body, params["boundary"])
		if len(parts) < 2 {
			parsed.Meta.Crypto.SignatureError = "the signed message is malformed"
			return
		}
		signature, err := partBody(parts[1])
		if err != nil {
			parsed.Meta.Crypto.SignatureError = "the signature part is malformed"
			return
		}
		parsed.Signed = &models.SignedPart{Kind: kind, Data: canonicalCRLF(parts[0]), Signature: signature}
	case "multipart/encrypted":
		if protocol == "application/pgp-encrypted" {
			parsed.Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}
		}
	case "application/pkcs7-mime", "application/x-pkcs7-mime":
		switch strings.ToLower(params["smime-type"]) {
		case "signed-data":
			parsed.Meta.Crypto = &models.CryptoStatus{
				Kind: models.CryptoSMIME, Signed: true, SignatureError: "opaque S/MIME signatures are not checked",
			}
		default:
			parsed.Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoSMIME, Encrypted: true}
		}
	default:
		inspectInlinePGP(parsed)
	}
}

// inspectInlinePGP recognises OpenPGP written straight into a text body.
func inspectInlinePGP(parsed *Message) {
	switch {
	case strings.Contains(parsed.Plain, pgpMessageArmor):
		parsed.Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoPGP, Encrypted: true}
	case strings.Contains(parsed.Plain, pgpSignedArmor):
		start := strings.Index(parsed.Plain, pgpSignedArmor)
		end := strings.Index(parsed.Plain, pgpSignatureEnd)
		if end < start {
			return
		}
		block := parsed.Plain[start : end+len(pgpSignatureEnd)]
		parsed.Meta.Crypto = &models.CryptoStatus{Kind: models.CryptoPGP, Signed: true}
		parsed.Signed = &models.SignedPart{Kind: models.CryptoPGP, Data: []byte(block + "\n")}
	}
}

func signatureKind(protocol string) string {
	switch protocol {
	case "application/pgp-signature":
		return models.CryptoPGP
	case "application/pkcs7-signature", "application/x-pkcs7-signature":
		return models.CryptoSMIME
	default:
		return ""
	}
}

// splitEntity separates a MIME entity's header from its body.
func splitEntity(data []byte) (textproto.Header, []byte, error) {
	reader := bufio.NewReader(bytes.NewReader(data))
	header, err := textproto.ReadHeader(reader)
	if err != nil {
		return textproto.Header{}, nil, err
	}
	body, err := io.ReadAll(reader)
	return header, body, err
}

// splitMultipart returns the parts of a multipart body exactly as they were
// transmitted — a signature covers these bytes, so they are not decoded. The
// line break before each delimiter belongs to the delimiter (RFC 2046).
func splitMultipart(body []byte, boundary string) [][]byte {
	if boundary == "" {
		return nil
	}
	dash := []byte("--" + boundary)
	var parts [][]byte
	for at := delimiterAt(body, dash, 0); at >= 0; {
		after := body[at+len(dash):]
		if bytes.HasPrefix(after, []byte("--")) {
			break // the closing delimiter
		}
		lineEnd := bytes.IndexByte(after, '\n')
		if lineEnd < 0 {
			break
		}
		start := at + len(dash) + lineEnd + 1
		next := delimiterAt(body, dash, start)
		if next < 0 {
			break
		}
		end := next
		if end > start && body[end-1] == '\n' {
			end--
			if end > start && body[end-1] == '\r' {
				end--
			}
		}
		parts = append(parts, body[start:end])
		at = next
	}
	return parts
}

// delimiterAt finds the next delimiter line: the boundary marker at the start
// of a line.
func delimiterAt(body, dash []byte, from int) int {
	for from <= len(body) {
		index := bytes.Index(body[from:], dash)
		if index < 0 {
			return -1
		}
		at := from + index
		if at == 0 || body[at-1] == '\n' {
			return at
		}
		from = at + 1
	}
	return -1
}

// partBody decodes a part's body by its Content-Transfer-Encoding.
func partBody(part []byte) ([]byte, error) {
	header, body, err := splitEntity(part)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(header.Get("Content-Transfer-Encoding")), "base64") {
		compact := strings.Join(strings.Fields(string(body)), "")
		return base64.StdEncoding.DecodeString(compact)
	}
	return body, nil
}

// canonicalCRLF gives text the CRLF line endings a MIME signature is
// computed over, whatever the transport did to them.
func canonicalCRLF(data []byte) []byte {
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(normalized, []byte("\n"), []byte("\r\n"))
}
