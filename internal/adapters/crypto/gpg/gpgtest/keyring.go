// Package gpgtest creates throwaway GnuPG keyrings for tests, so crypto code
// is exercised against the real tools without touching the user's keys.
package gpgtest

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Keyring returns the home directory of a fresh keyring holding one
// passphrase-less key for uid ("Name <address>"). The test is skipped when
// GnuPG is not installed.
func Keyring(t *testing.T, uid string) string {
	t.Helper()
	return keyring(t, uid, "default")
}

func keyring(t *testing.T, uid, algorithm string) string {
	t.Helper()
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg is not installed")
	}
	// gpg-agent's socket path must stay short (macOS allows ~104 bytes), so
	// the home lives directly in the temp dir rather than under the test name.
	home, err := os.MkdirTemp("", "pg") //nolint:usetesting // t.TempDir's long path breaks gpg-agent's socket.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), "gpgconf", "--homedir", home, "--kill", "gpg-agent").Run()
		_ = os.RemoveAll(home)
	})
	cmd := exec.CommandContext(context.Background(), "gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-gen-key", uid, algorithm, "default", "never")
	cmd.Env = append(os.Environ(), "GNUPGHOME="+home)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate test key: %v\n%s", err, output)
	}
	return home
}

// ProtectedKeyring is a keyring whose key has a passphrase and whose
// gpg-agent cannot show a prompt — how gpg behaves under the TUI when only a
// terminal pinentry is configured.
func ProtectedKeyring(t *testing.T, uid string) string {
	t.Helper()
	home := Keyring(t, "Plain <plain@example.com>")
	cmd := exec.CommandContext(context.Background(), "gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "secret",
		"--quick-gen-key", uid, "default", "default", "never")
	cmd.Env = append(os.Environ(), "GNUPGHOME="+home)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate protected key: %v\n%s", err, output)
	}
	if err := os.WriteFile(home+"/gpg-agent.conf", []byte("pinentry-program /usr/bin/false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kill := exec.CommandContext(context.Background(), "gpgconf", "--homedir", home, "--kill", "gpg-agent")
	_ = kill.Run()
	return home
}

// SMIMEKeyring returns the home of a fresh gpgsm keyring holding a
// self-signed, passphrase-less certificate for dn and email, trusted as its
// own root. CRL checks are off: the test certificate has no revocation list.
// The certificate is made for a key gpg generated, because gpgsm before 2.5
// cannot generate one without asking for a passphrase.
func SMIMEKeyring(t *testing.T, dn, email string) string {
	t.Helper()
	if _, err := exec.LookPath("gpgsm"); err != nil {
		t.Skip("gpgsm is not installed")
	}
	home := keyring(t, "Key <key@example.com>", "rsa2048")
	write := func(name, content string) {
		if err := os.WriteFile(home+"/"+name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(tool string, args ...string) string {
		argv := append([]string{"--batch"}, args...)
		cmd := exec.CommandContext(context.Background(), tool, argv...)
		cmd.Env = append(os.Environ(), "GNUPGHOME="+home)
		var problems strings.Builder
		cmd.Stderr = &problems
		output, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", tool, args, err, problems.String())
		}
		return string(output)
	}
	// field is the tenth field of the first record of this type in a listing.
	field := func(listing, record string) string {
		for line := range strings.SplitSeq(listing, "\n") {
			if fields := strings.Split(line, ":"); len(fields) > 9 && fields[0] == record {
				return fields[9]
			}
		}
		t.Fatalf("no %s record in the listing:\n%s", record, listing)
		return ""
	}
	write("gpgsm.conf", "disable-crl-checks\ndisable-dirmngr\n")
	keygrip := field(run("gpg", "--with-colons", "--with-keygrip", "--list-secret-keys"), "grp")
	write("params", "Key-Type: RSA\nKey-Grip: "+keygrip+"\nKey-Usage: sign, encrypt\nSerial: random\n"+
		"Name-DN: "+dn+"\nName-Email: "+email+"\nHash-Algo: SHA256\n")
	write("cert.pem", run("gpgsm", "--armor", "--gen-key", home+"/params"))
	run("gpgsm", "--import", home+"/cert.pem")
	write("trustlist.txt", field(run("gpgsm", "--with-colons", "--list-keys", email), "fpr")+" S relax\n")
	return home
}
