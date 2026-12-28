# Trust, Privacy and Security

[← README](../README.md)

## Who really sent it

### The sender check

The reader header shows what the receiving mail server
recorded about the sender — its DKIM, SPF and DMARC verdicts — as *verified*,
*not verified* or *(!) suspicious*. Only the topmost `Authentication-Results`
header is believed: it is the one your server added; lower ones could have
been written by the sender. The check also flags From lines built to mislead —
a display name holding a different address or domain — and a `Reply-To` that
sends your answers somewhere else.

### OpenPGP and S/MIME

Postero uses your local GnuPG (`brew install gnupg`):
`gpg` for OpenPGP, `gpgsm` for S/MIME. Keys and passphrases never pass through
Postero — gpg-agent asks for passphrases itself.

- Signed mail is verified when it syncs and the reader shows who signed it, or
  why the signature fails (altered message, unknown or expired key).
- Encrypted mail stays encrypted in the local store. `D` decrypts it for
  reading; the plaintext lives only while the reader shows that message.
- `pgp:` on an account signs outgoing mail (PGP/MIME) and encrypts it when
  every recipient has a valid key; `smime:` does the same with S/MIME
  certificates through `gpgsm` (signed `smime.p7s`, enveloped `smime.p7m`). If
  encryption was possible but fails, the message is not sent — it never falls
  back to cleartext silently.
- Inside the TUI the terminal belongs to Postero, so gpg-agent needs a
  graphical passphrase prompt. If it has none, decrypting and signing say so and
  how to set one up (`brew install pinentry-mac` and a `pinentry-program` line
  in `~/.gnupg/gpg-agent.conf`); Postero never changes your gpg configuration.

## Secret storage

Postero keeps every secret out of `config.yaml`. There are exactly two places a secret can live:

- the **OS keychain** (macOS Keychain, Linux Secret Service, Windows Credential Manager), or
- the output of a **`*_cmd`** you configure (e.g. `pass`, `gpg`, a vault CLI).

Environment variables are **not** a secret source — they leak through `/proc/<pid>/environ` and are inherited by child processes.

A `*_cmd` must **fetch** the secret from a store — it must never contain a literal secret as an argument (that would expose it in the process list, `ps`). Postero rejects `echo`/`printf`/`print` commands at config validation for this reason. Use `pass show …`, `security find-generic-password …`, `secret-tool lookup …`, or `gpg -d …`.

| Secret | Keychain writer | Command alternative |
| --- | --- | --- |
| Mailbox password | `pstr auth set <account>` (or the setup wizard) | `password_cmd` (per account or per protocol) |
| AI provider API key | `pstr auth set-ai <provider>` | `api_key_cmd` |
| OAuth2 client secret | `pstr auth set-secret <account>` (or `auth add`/`auth login` flags) | `client_secret_cmd` |
| OAuth2 tokens | stored automatically after `pstr auth login` | — |

For IMAP/SMTP passwords the resolution order is: refreshed OAuth2 token (for `auth_type: oauth2`) → `password_cmd` → OS keychain.

Any legacy inline secret still present in the file (`password:`, `api_key:`, `client_secret:`) is **ignored on load with a one-line warning** — move it to the keychain or a `*_cmd`. If the OS keychain is unavailable (e.g. a headless session), the setup wizard refuses to save rather than fall back to plaintext; configure a `*_cmd` instead.

## Transport & on-disk security

- **TLS is required for real servers.** IMAP and SMTP connections verify the server certificate (TLS 1.2+, hostname checked). With `tls: false`, or if a server does not offer STARTTLS when TLS is requested, Postero **refuses** to send your password or mail rather than transmitting them in cleartext. Plaintext is permitted only for loopback hosts (`localhost`/`127.0.0.1`) for local testing. Provider presets always use TLS.
- **Local data is owner-only.** The process runs with a `0077` umask, so the config file, the SQLite database (including its `-wal`/`-shm` sidecars) and saved attachments are created `0600` in `0700` directories — not readable by other local users. Attachments are saved to `~/Downloads` without overwriting existing files.
- **AI is off until you configure a provider.** Drafts are made only when you ask for one, the digest when you run it, and triage when you run it or set `agent.triage_template`. A *hosted* provider (OpenAI, Google Gemini, Anthropic Claude) gets the message text over HTTPS (non-HTTPS endpoints are refused). A *local agent* provider (`type: command` or `openclaw`) is a CLI on your own machine: Postero sends nothing itself, and where the text goes from there depends on the agent and its model.

Mail handed to an AI model is treated as hostile input: see
[Mail is untrusted input](ai.md#mail-is-untrusted-input) and the
[MCP security model](mcp.md#security-model).
