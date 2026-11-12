package models

// CryptoStatus records what OpenPGP or S/MIME protection a message carried and
// what checking it found. It is filled when the message is read, never trusted
// from the message itself.
type CryptoStatus struct {
	// Kind is "pgp" or "smime".
	Kind string `json:"kind,omitempty"`

	Signed bool `json:"signed,omitempty"`
	// SignatureValid is set only when the signature verified against a key
	// the local keyring holds; Signer names that key's owner.
	SignatureValid bool   `json:"signature_valid,omitempty"`
	Signer         string `json:"signer,omitempty"`
	SignatureError string `json:"signature_error,omitempty"`

	Encrypted    bool   `json:"encrypted,omitempty"`
	Decrypted    bool   `json:"decrypted,omitempty"`
	DecryptError string `json:"decrypt_error,omitempty"`
}

// Kinds of message protection.
const (
	CryptoPGP   = "pgp"
	CryptoSMIME = "smime"
)

// SignedPart is what verifying a signature needs: the signed bytes exactly as
// transmitted (canonical CRLF) and the detached signature — nil for an inline
// clearsigned text. It travels from the fetch to verification and is never
// stored.
type SignedPart struct {
	Kind      string
	Data      []byte
	Signature []byte
}

// SignatureResult is what a signature check found.
type SignatureResult struct {
	Valid  bool
	Signer string
	// Problem says why the signature is not valid (bad signature, unknown
	// key, expired key, ...).
	Problem string
}

// DecryptedContent is an encrypted message opened for reading. It is shown,
// never stored: the plaintext lives only as long as the reader shows it.
type DecryptedContent struct {
	Body        string
	HTML        string
	Attachments []*Attachment
	// Signature is set when the ciphertext was also signed.
	Signature *SignatureResult
}

// ProtectionPolicy is how an account protects the mail it sends.
type ProtectionPolicy struct {
	// Kind is CryptoPGP (PGP/MIME) or CryptoSMIME.
	Kind string
	// Key is the signing key or certificate (ID, fingerprint or address).
	Key     string
	Sign    bool
	Encrypt bool
}
