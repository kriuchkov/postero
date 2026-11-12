// Package gpg implements message crypto with the local GnuPG tools: gpg for
// OpenPGP, gpgsm for S/MIME. Keys stay in the user's keyring and passphrases
// go to gpg-agent's own prompt; Postero only hands data in and reads results.
package gpg

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/internal/core/ports"
	"github.com/kriuchkov/postero/pkg/mimeparse"
)

const (
	// verifyTimeout bounds a signature check (no passphrase involved).
	verifyTimeout = 20 * time.Second
	// secretTimeout bounds decrypting and signing, which may wait for the
	// user at gpg-agent's passphrase prompt.
	secretTimeout = 2 * time.Minute
	statusPrefix  = "[GNUPG:] "
)

// errNotInstalled is returned when the tool an operation needs is missing.
var errNotInstalled = errors.New("GnuPG is not installed (brew install gnupg)")

// Client runs gpg and gpgsm. A missing tool makes the matching operations
// fail with a clear error instead of breaking the app.
type Client struct {
	gpg   string
	gpgsm string
	// home, when set, is used as GNUPGHOME (tests use a throwaway keyring).
	home string
}

// New finds gpg and gpgsm on PATH.
func New() ports.MessageCrypto {
	return NewWithHome("")
}

// NewWithHome uses a specific GnuPG home directory.
func NewWithHome(home string) *Client {
	client := &Client{home: home}
	client.gpg, _ = exec.LookPath("gpg")
	client.gpgsm, _ = exec.LookPath("gpgsm")
	return client
}

type result struct {
	stdout []byte
	status []string
	// pinentryFailed means gpg-agent could not show its passphrase prompt.
	pinentryFailed bool
	err            error
}

// run executes a GnuPG tool without a shell, with status lines on stderr.
func (c *Client) run(ctx context.Context, tool string, stdin []byte, args ...string) result {
	if tool == "" {
		return result{err: errNotInstalled}
	}
	// The tool path comes from a PATH lookup and every argument is fixed or
	// validated (exactAddress, a configured key id); no shell runs.
	argv := append([]string{"--batch", "--no-tty", "--status-fd", "2"}, args...)
	cmd := exec.CommandContext(ctx, tool, argv...)
	if c.home != "" {
		cmd.Env = append(os.Environ(), "GNUPGHOME="+c.home)
	}
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var status []string
	for line := range strings.SplitSeq(stderr.String(), "\n") {
		if after, ok := strings.CutPrefix(line, statusPrefix); ok {
			status = append(status, after)
		}
	}
	return result{stdout: stdout.Bytes(), status: status, pinentryFailed: pinentryFailed(stderr.String()), err: err}
}

// Verify checks a signature. A clearsigned text is verified as is; a detached
// signature is written to a private temp file for the tool to read.
func (c *Client) Verify(ctx context.Context, signed models.SignedPart) models.SignatureResult {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()

	tool := c.gpg
	if signed.Kind == models.CryptoSMIME {
		tool = c.gpgsm
	}
	if signed.Signature == nil {
		return signatureFromStatus(c.run(ctx, tool, signed.Data, "--verify", "-"))
	}
	dir, err := os.MkdirTemp("", "postero-verify-")
	if err != nil {
		return models.SignatureResult{Problem: "could not prepare the check: " + err.Error()}
	}
	defer os.RemoveAll(dir)
	signaturePath := filepath.Join(dir, "signature")
	if err := os.WriteFile(signaturePath, signed.Signature, 0o600); err != nil {
		return models.SignatureResult{Problem: "could not prepare the check: " + err.Error()}
	}
	if signed.Kind != models.CryptoSMIME {
		return signatureFromStatus(c.run(ctx, tool, signed.Data, "--verify", signaturePath, "-"))
	}
	// gpgsm does not read the signed data from stdin ("-" is not stdin to
	// it), so the data goes into the same private directory as the
	// signature, removed right after.
	dataPath := filepath.Join(dir, "data")
	if err := os.WriteFile(dataPath, signed.Data, 0o600); err != nil {
		return models.SignatureResult{Problem: "could not prepare the check: " + err.Error()}
	}
	return signatureFromStatus(c.run(ctx, tool, nil, "--verify", signaturePath, dataPath))
}

// signatureFromStatus reads a verdict from GnuPG's machine-readable status:
// valid only with both GOODSIG and VALIDSIG and nothing contradicting them.
func signatureFromStatus(res result) models.SignatureResult {
	var verdict models.SignatureResult
	good, valid, certified := false, false, false
	for _, line := range res.status {
		fields := strings.SplitN(line, " ", 3)
		switch fields[0] {
		case "GOODSIG":
			good = true
			if len(fields) == 3 {
				verdict.Signer = fields[2]
			}
		case "VALIDSIG":
			valid = true
		case "TRUST_FULLY", "TRUST_ULTIMATE":
			certified = true
		case "BADSIG":
			verdict.Problem = "the signature does not match the message — it was altered or forged"
		case "EXPKEYSIG":
			verdict.Problem = "the signing key has expired"
		case "REVKEYSIG":
			verdict.Problem = "the signing key was revoked"
		case "EXPSIG":
			verdict.Problem = "the signature has expired"
		case "NO_PUBKEY":
			verdict.Problem = "the signer's key is not in your keyring"
		case "ERRSIG":
			if verdict.Problem == "" {
				verdict.Problem = "the signature could not be checked"
			}
		}
	}
	verdict.Valid = good && valid && verdict.Problem == ""
	switch {
	case verdict.Valid && !certified:
		verdict.Signer += " (key not certified by you)"
	case !verdict.Valid && verdict.Problem == "":
		verdict.Problem = "no valid signature"
		if res.err != nil {
			verdict.Problem = "the signature could not be checked"
		}
	}
	return verdict
}

// Decrypt opens a message. PGP/MIME and S/MIME decrypt to a MIME entity,
// which is taken apart like any message; inline PGP decrypts to text.
func (c *Client) Decrypt(ctx context.Context, kind string, ciphertext []byte) (models.DecryptedContent, error) {
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()

	tool := c.gpg
	if kind == models.CryptoSMIME {
		tool = c.gpgsm
	}
	res := c.run(ctx, tool, ciphertext, "--decrypt")
	if errors.Is(res.err, errNotInstalled) {
		return models.DecryptedContent{}, res.err
	}
	if res.err != nil {
		return models.DecryptedContent{}, errors.Errorf("decryption failed: %s", decryptProblem(res))
	}
	content := models.DecryptedContent{}
	if looksLikeMIME(res.stdout) {
		parsed, err := mimeparse.Parse(res.stdout)
		if err != nil {
			return content, errors.Wrap(err, "read the decrypted message")
		}
		content.Body, content.HTML, content.Attachments = parsed.Plain, parsed.HTML, parsed.Attachments
		if parsed.Signed != nil {
			// Signed, then encrypted (how S/MIME and some PGP/MIME clients
			// do both): the signature is inside the plaintext.
			verdict := c.Verify(ctx, *parsed.Signed)
			content.Signature = &verdict
		}
	} else {
		content.Body = string(res.stdout)
	}
	if content.Signature == nil && hasSignature(res.status) {
		verdict := signatureFromStatus(res)
		content.Signature = &verdict
	}
	return content, nil
}

// pinentryHint says how to let gpg-agent ask for a passphrase while the TUI
// holds the terminal. Postero never edits the gpg configuration itself.
const pinentryHint = "gpg-agent could not show its passphrase prompt — the terminal belongs to Postero, " +
	"so gpg needs a graphical one (macOS: brew install pinentry-mac, then add " +
	"\"pinentry-program $(brew --prefix)/bin/pinentry-mac\" to ~/.gnupg/gpg-agent.conf and run gpgconf --kill gpg-agent)"

// pinentryFailed recognises gpg-agent failing to run its prompt: no usable
// pinentry, or a terminal pinentry without a terminal of its own.
func pinentryFailed(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "no pinentry") || strings.Contains(lower, "inappropriate ioctl for device")
}

func decryptProblem(res result) string {
	if res.pinentryFailed {
		return pinentryHint
	}
	for _, line := range res.status {
		switch {
		case strings.HasPrefix(line, "NO_SECKEY"):
			return "none of your keys can open it"
		case strings.HasPrefix(line, "BAD_PASSPHRASE"), strings.HasPrefix(line, "MISSING_PASSPHRASE"):
			return "the passphrase was not given"
		}
	}
	return "gpg could not open it"
}

func hasSignature(status []string) bool {
	for _, line := range status {
		if strings.HasPrefix(line, "GOODSIG") || strings.HasPrefix(line, "BADSIG") || strings.HasPrefix(line, "ERRSIG") {
			return true
		}
	}
	return false
}

func looksLikeMIME(data []byte) bool {
	head := strings.ToLower(string(data[:min(len(data), 1024)]))
	return strings.HasPrefix(head, "content-type:") || strings.Contains(head, "\ncontent-type:")
}

// CanEncrypt reports whether every recipient has a key the tool will encrypt
// to without asking. OpenPGP: a valid (marginal, full or ultimate) key able to
// encrypt. S/MIME: gpgsm accepts the recipient — a trial encryption of nothing,
// which checks the certificate chain the same way a real one would.
func (c *Client) CanEncrypt(ctx context.Context, kind string, recipients []string) bool {
	if len(recipients) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	for _, recipient := range recipients {
		selector, ok := exactAddress(recipient)
		if !ok {
			return false
		}
		if kind == models.CryptoSMIME {
			if res := c.run(ctx, c.gpgsm, nil, "--encrypt", "--recipient", selector); res.err != nil {
				return false
			}
			continue
		}
		res := c.run(ctx, c.gpg, nil, "--with-colons", "--list-keys", selector)
		if res.err != nil || !hasUsableEncryptionKey(res.stdout) {
			return false
		}
	}
	return true
}

func hasUsableEncryptionKey(colons []byte) bool {
	for line := range strings.SplitSeq(string(colons), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 12 || fields[0] != "pub" {
			continue
		}
		validity, capabilities := fields[1], fields[11]
		if strings.ContainsAny(validity, "mfu") && strings.Contains(capabilities, "E") {
			return true
		}
	}
	return false
}

// Sign makes a detached SHA-256 signature: armored for OpenPGP, binary CMS
// for S/MIME (the caller base64-encodes it into the smime.p7s part).
func (c *Client) Sign(ctx context.Context, kind, key string, data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	var res result
	if kind == models.CryptoSMIME {
		res = c.run(ctx, c.gpgsm, data, "--detach-sign", "--digest-algo", "SHA256", "--local-user", key)
	} else {
		res = c.run(ctx, c.gpg, data, "--armor", "--detach-sign", "--digest-algo", "SHA256", "--local-user", key)
	}
	if errors.Is(res.err, errNotInstalled) {
		return nil, res.err
	}
	if res.pinentryFailed {
		return nil, errors.Errorf("signing failed: %s", pinentryHint)
	}
	if res.err != nil {
		return nil, errors.Errorf("signing failed with key %q: %s", key, firstStatusProblem(res.status))
	}
	return res.stdout, nil
}

// Encrypt encrypts to the recipients' exact addresses. OpenPGP output is
// armored and signed when signKey is set; S/MIME output is binary CMS and
// never signed here (S/MIME signs the entity before encrypting it).
func (c *Client) Encrypt(ctx context.Context, kind string, recipients []string, signKey string, data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	tool, args := c.gpg, []string{"--armor", "--encrypt"}
	if kind == models.CryptoSMIME {
		tool, args = c.gpgsm, []string{"--encrypt"}
	}
	for _, recipient := range recipients {
		selector, ok := exactAddress(recipient)
		if !ok {
			return nil, errors.Errorf("cannot encrypt to %q", recipient)
		}
		args = append(args, "--recipient", selector)
	}
	if signKey != "" && kind != models.CryptoSMIME {
		args = append(args, "--sign", "--local-user", signKey)
	}
	res := c.run(ctx, tool, data, args...)
	if errors.Is(res.err, errNotInstalled) {
		return nil, res.err
	}
	if res.pinentryFailed {
		return nil, errors.Errorf("encryption failed: %s", pinentryHint)
	}
	if res.err != nil {
		return nil, errors.Errorf("encryption failed: %s", firstStatusProblem(res.status))
	}
	return res.stdout, nil
}

func firstStatusProblem(status []string) string {
	for _, line := range status {
		for _, marker := range []string{"INV_RECP", "INV_SGNR", "NO_SECKEY", "BAD_PASSPHRASE", "FAILURE"} {
			if strings.HasPrefix(line, marker) {
				return strings.ToLower(line)
			}
		}
	}
	return "gpg refused"
}

// exactAddress turns an address into the "<addr>" form that makes gpg match
// the e-mail of a user ID exactly — not a substring of some other key — and
// that cannot be mistaken for an option.
func exactAddress(address string) (string, bool) {
	address = strings.TrimSpace(address)
	if open := strings.LastIndex(address, "<"); open >= 0 && strings.HasSuffix(address, ">") {
		address = address[open+1 : len(address)-1]
	}
	if !strings.Contains(address, "@") || strings.ContainsAny(address, " \t\r\n<>") {
		return "", false
	}
	return "<" + address + ">", true
}
