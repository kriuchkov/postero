# Commands Reference

[← README](../README.md)

`pstr` without a command opens the TUI. `pstr <command> --help` lists every flag, and `make man` writes
man pages into [`docs/man`](man).

`<id>` is a message ID as `list` and `search` print it. `--account` takes an account's name or email.

## Reading

### `sync`

Fetches new mail from the IMAP servers.

```bash
pstr sync
pstr sync --account Outlook
```

### `list`

Prints a mailbox, pinned mail first, as the TUI does.

```bash
pstr list
pstr list --mailbox archive --limit 10
pstr list --label work --format json
```

- `--mailbox`: `inbox` (default), `all`, `archive`, `drafts`, `sent`, `spam`, `trash` or `flagged`
- `--account`, `--label`, `--limit` (25), `--offset`, `--format text|json`

### `search`

Searches subject, sender and content.

```bash
pstr search invoice --account Gmail --unread
pstr search invoice --format json | jq -r '.[].id' | pstr archive --stdin-ids
```

- `--account`, `--label`, `--unread`, `--limit` (50), `--offset`, `--format text|json`

### `show`

Prints one message with its headers, labels, attachments and body. `--mark-read` marks it read first,
`--format json` prints it for scripts.

### `thread`

Prints the whole conversation a message belongs to, oldest first: `--limit` (50), `--format text|json`.

## Writing

### `compose`

```bash
pstr compose --account Gmail --to user@example.com --subject "Hello" --attach ./invoice.pdf
pstr compose --to anna@example.com --subject "Plan" --body "See you" --send-at "tomorrow 9:00"
```

Saves a draft unless `--send` or `--send-at <when>` is given.

- `--to`, `--cc`, `--bcc`, `--subject`, `--body`, `--attach` (repeat it for more files)
- `--account`, `--no-signature`

### `reply`, `forward`

```bash
pstr reply msg-001 --all --body "Works for me" --send
pstr forward msg-001 --to accounts@example.com --send
```

Both save a draft unless `--send` is given. A forward carries the message's files. A reply goes to the
message's `Reply-To` when it has one.

### `compose ai`, `reply ai`

A draft written by the AI [template](ai.md#drafting) of the config.

```bash
pstr compose ai --to user@example.com --instruction "Draft a short project kickoff email"
pstr reply ai msg-001 --template reply-default --instruction "Politely accept and ask for the agenda" --all
```

- `--instruction`, `--template`, `--var key=value`, `--subject` and `--body` as hints, `--send`

### `outbox`

Lists mail waiting to be sent. `outbox flush` sends what is due and wakes snoozed mail (for cron, when
neither the TUI nor the menu bar icon runs). `outbox cancel <id>` turns a message back into a draft.

## Triage

### `archive`, `trash`, `spam`, `delete`, `read`, `star`, `pin`

Take one or more IDs, or read them from stdin with `--stdin-ids`.

```bash
pstr archive msg-001 msg-002
pstr star msg-001
```

`star` and `pin` toggle. `trash` can be undone; `delete` removes the message from the local store for good.

### `snooze`

```bash
pstr snooze msg-001 "fri 10:00"
```

### `unsubscribe`

Shows how the list lets you leave. `--yes` does it; `--via one-click|mail|page` picks another way the
list offers (a page's address is printed, never visited).

### `invite`

Answers a meeting invitation: `pstr invite <id> accept|decline|tentative`.

### `rules`

Lists the filing rules of the config. `rules apply` runs them over stored mail and reports what would
change; `--yes` saves it. `--mailbox` (inbox), `--account`.

## AI

### `digest`

Summarizes unread mail and says what needs a reply: `--account`, `--limit` (25), `--instruction`,
`--template`, `--format text|json`. See [Inbox digest](ai.md#inbox-digest).

### `mcp`

Serves the mailbox to an AI agent on stdin/stdout. See [AI agents](mcp.md).

### `agent`

The human side of AI agents:

```bash
pstr agent proposals                 # pending; --status all|applied|rejected|failed
pstr agent approve <id>              # a send or an unsubscribe is shown first and needs --yes
pstr agent reject <id>
pstr agent audit --limit 100         # what agents did, newest first
pstr agent run                       # triage unread mail once
```

## Setup

### `auth`

- `auth set <account>` - Save a mailbox password in the OS keychain
- `auth set-ai <provider>` - Save an AI provider's API key in the keychain
- `auth set-secret <account>` - Save an OAuth2 client secret in the keychain
- `auth add <provider>` - Create or update an account of a known provider in `config.yaml`; `--login` starts the OAuth2 login right after
- `auth login <account>` - Run the OAuth2 login and save the token in the keychain
- `auth delete <account>` - Remove the account's password, token and client secret

```bash
pstr auth add gmail --name personal --email user@example.com
pstr auth set personal
```

### `config`

- `config init <provider>` - Print a starter config for a known provider
- `config validate` - Check the config and say what to fix

### `tray`

The macOS menu bar icon: `tray` runs it, `tray install` and `tray uninstall` manage starting it at login.

### `completion`

Prints a completion script for bash, zsh, fish or PowerShell.
