<p align="center">
  <img src="assets/logo.svg" width="96" height="96" alt="" />
</p>

<h1 align="center">Postero</h1>

<p align="center">
  <a href="https://github.com/kriuchkov/postero/releases">
    <img src="https://img.shields.io/github/v/release/kriuchkov/postero?style=flat-square" alt="Release" />
  </a>
  <a href="LICENSE">
    <img src="https://img.shields.io/github/license/kriuchkov/postero?style=flat-square" alt="License" />
  </a>
  <a href="https://github.com/kriuchkov/postero/stargazers">
    <img src="https://img.shields.io/github/stars/kriuchkov/postero?style=flat-square" alt="Stars" />
  </a>
  <a href="go.mod">
    <img src="https://img.shields.io/github/go-mod/go-version/kriuchkov/postero?style=flat-square&logo=go&label=Go" alt="Go Version" />
  </a>
  <a href="https://github.com/kriuchkov/postero/actions">
    <img src="https://img.shields.io/github/actions/workflow/status/kriuchkov/postero/ci.yml?style=flat-square&label=tests" alt="CI" />
  </a>
  <a href="docs/ai.md">
    <img src="https://img.shields.io/badge/OpenClaw-ready-0A84FF?style=flat-square" alt="OpenClaw" />
  </a>
  <a href="docs/mcp.md">
    <img src="https://img.shields.io/badge/MCP-server-0A84FF?style=flat-square&logo=modelcontextprotocol&logoColor=white" alt="MCP" />
  </a>
</p>

<p align="center">
  <a href="#features"><strong>Features</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#quick-start"><strong>Quick Start</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#keys"><strong>Keys</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#commands"><strong>Commands</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#ai"><strong>AI</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#mcp-server"><strong>MCP</strong></a>
  <br />
  <a href="#configuration"><strong>Configuration</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#theming"><strong>Theme</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#security"><strong>Security</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#menu-bar-icon-macos"><strong>Menu Bar</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#shell-completion"><strong>Shell</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#architecture"><strong>Architecture</strong></a>
  <span>&nbsp;•&nbsp;</span>
  <a href="#license"><strong>License</strong></a>
</p>

## Features

<a href="assets/demo.svg?raw=true#inbox"><img src="assets/demo.svg" width="100%" alt="Postero in the terminal: the first-run wizard drops into demo mode, then a preview, the reader, a reply drafted by an AI agent, search and the help" /></a>
<p align="center"><sub>Click the demo to explore it: the mailbox tabs and the underlined keys switch screens.</sub></p>

<details>
<summary><b>read</b>: the inbox, a preview, the next message, full screen</summary>
<br />
<a href="assets/demo.svg?raw=true#preview"><img src="assets/demo_read.svg" width="100%" alt="The sample inbox, a message in the preview, the next one and the reader" /></a>
</details>
<details>
<summary><b>write</b>: vim-style modes, attach a file, a check before it goes, undo send</summary>
<br />
<a href="assets/demo.svg?raw=true#reply"><img src="assets/demo_write.svg" width="100%" alt="A new message, the question about the missing attachment, the file attached and the message waiting to be sent" /></a>
</details>
<details>
<summary><b>AI reply</b>: tell an agent what to say, its draft lands above the quote</summary>
<br />
<a href="assets/demo.svg?raw=true#ai-ask"><img src="assets/demo_ai.svg" width="100%" alt="A message, the AI reply request and the draft the agent wrote above the quote" /></a>
</details>
<details>
<summary><b>triage</b>: pin, archive and undo, snooze, the mailboxes</summary>
<br />
<a href="assets/demo.svg?raw=true#archived"><img src="assets/demo_triage.svg" width="100%" alt="A message pinned to the top, archived and brought back with undo, the snooze picker and the drafts" /></a>
</details>
<details>
<summary><b>search</b>: search as you type, commands and every key in the help</summary>
<br />
<a href="assets/demo.svg?raw=true#search"><img src="assets/demo_search.svg" width="100%" alt="Search as you type, the matches, the command line and the help" /></a>
</details>

**Postero** (`pstr`) is an email client for the terminal. It reads, sorts, searches and sends mail over IMAP and SMTP from an interactive terminal UI with vim-style keys, and does the same from the command line for scripts.

Features include:

- **Keyboard first** - Vim-style movement, counts, visual selection and undo; `?` shows every key
- **Fits any terminal** - From a full screen to a 60-column split, with a preview over the list and a reader without distractions
- **Safe HTML reading** - Headings, lists, tables and links without remote images, hidden text or trackers; misleading links are flagged
- **Conversations** - Replies thread in every client, `t` shows the whole exchange, and long quotes fold away
- **Undo send, schedule, snooze** - An Outbox that retries, `:send-at`, and mail that comes back when you need it
- **Checks before sending** - Asks when there is no recipient, no subject, or no file where the text promises one
- **Who really sent it** - The server's DKIM, SPF and DMARC verdict, and warnings about From lines built to mislead
- **OpenPGP and S/MIME** - Signatures verified, encrypted mail read on demand, outgoing mail signed and encrypted through your own gpg
- **AI on your terms** - Drafts, a digest of unread mail and triage with Claude, OpenAI, Gemini or an agent you run yourself
- **MCP server** - Let an AI agent search mail and write drafts within the limits you set; nothing is sent without your approval
- **Secrets stay in the keychain** - Passwords, keys and tokens are never written to the config
- **Single binary** - SQLite or plain JSON files on disk, no server, no browser

## Quick Start

### Installation

#### Homebrew (macOS & Linux)

```bash
brew install kriuchkov/tap/postero
```

#### Go Install

```bash
go install github.com/kriuchkov/postero/cmd/pstr@latest
```

#### Build from source

```bash
go build -o pstr ./cmd/pstr
```

#### Download Binary

Download the latest release from the [Releases](https://github.com/kriuchkov/postero/releases) page.

The Linux and Windows release binaries are built without SQLite: set [`storage.backend: file`](#storage-backends) there, or build from source with cgo.

### Try it without an account

```bash
pstr
```

Press `Ctrl+d` in the first-run wizard for **demo mode**: a sample inbox to read, search and answer. It needs no account and no network, and the sample mail is removed before the first real sync.

### Add your account

The wizard asks for two things:

1. Your email. Servers, ports and TLS are filled in for Gmail, Outlook, Yahoo, iCloud, Fastmail and Yandex; other domains ask for the two hosts.
2. Your app password. It goes to the OS keychain, not into the config file.

`Enter` saves the account and syncs the inbox. `:setup` in the TUI adds another one. Step-by-step guides: [Gmail](docs/recipes/gmail.md), [Outlook](docs/recipes/outlook.md), [passwords from `pass`](docs/recipes/pass-integration.md).

### Basic Usage

Read and answer mail in the TUI:

```bash
pstr
```

Or work from the shell:

```bash
pstr sync                                  # fetch new mail
pstr list --mailbox archive --limit 10     # print a mailbox
pstr search invoice --unread               # find messages
pstr show msg-001                          # print one
pstr reply msg-001 --all --body "Works for me" --send
pstr compose --to anna@example.com --subject "Plan" --attach ./plan.pdf --send-at "tomorrow 9:00"
```

Commands take and print message IDs, so they pipe:

```bash
pstr search newsletter --format json | jq -r '.[].id' | pstr archive --stdin-ids
```

## Keys

| Where | Keys |
| --- | --- |
| Move | `j` `k` messages, `Tab` or `h` `l` folders, `gg` `G` ends, `gi` `gs` `gd` … jump to a folder, `@` account or tag |
| Read | `Space` preview, `Enter` full screen, `J` `K` next and previous message, `t` conversation, `Q` quoted text, `L` links, `v` files |
| Triage | `a` archive, `d` trash, `!` spam, `z` snooze, `m` read or unread, `F` star, `p` pin, `X` unsubscribe, `u` undo, `V` select a range |
| Write | `c` compose, `r` `R` reply, `f` forward, `A` reply with AI, `E` your `$EDITOR`, `:attach` a file, `Ctrl+x` send |
| Find | `/` search, `n` `N` hits, `*` same sender, `#` same subject |
| Help | `?` every key, `:` commands |

[**→ All keys**](docs/keys.md)

How mail behaves around them (threads, the Outbox, snooze, unsubscribing, filing rules, invitations, attachments) is described in [Reading and mail flow](docs/mail.md).

## Configuration

Postero reads a YAML file and environment variables.

**Priority Order:**

1. Command-line flags
2. Environment variables
3. Configuration file (`~/.config/postero/config.yaml` or `./config.yaml`)
4. Default values

### Configuration File

Example `config.yaml`:

```yaml
accounts:
  - name: "personal"
    provider: "gmail"            # fills in servers, ports, TLS and OAuth2
    email: "user@example.com"
    signature: |
      Jane Doe
  - name: "work"
    email: "jane@company.example"
    imap: { host: "imap.company.example", port: 993, tls: true }
    smtp: { host: "smtp.company.example", port: 465, tls: true }
    password_cmd: ["pass", "show", "email/work"]

storage:
  backend: sqlite

compose:
  undo_send_seconds: 10          # how long u can take a message back

rules:                           # file new mail as it arrives
  - name: newsletters
    list: true
    label: news
    archive: true

filters:                         # optional external renderer
  text/html: "w3m -T text/html -dump"

tui:
  list_page_size: 30
```

`pstr config init gmail` prints a starter config and `pstr config validate` checks yours. Every option is explained in [postero.yaml.example](postero.yaml.example).

### Environment Variables

- `POSTERO_CONFIG_DIR`: Where `config.yaml` is (default: `~/.config/postero`)
- `POSTERO_DATA_PATH`: Where mail is stored (default: `data` in the config directory)
- `POSTERO_STORAGE_BACKEND`: `sqlite` or `file`
- `POSTERO_COMPOSE_UNDO_SEND_SECONDS`: The undo window for sent mail (default: `10`)
- `POSTERO_TUI_LIST_PAGE_SIZE`: Messages loaded per page (default: `30`)
- `POSTERO_TUI_LIST_PREFETCH_AHEAD`: How close to the end the next page loads (default: `5`)
- `POSTERO_TUI_LOADING_TICK_MS`: Spinner speed (default: `120`)
- `POSTERO_TRAY_SYNC_INTERVAL_MINUTES`: How often the menu bar icon syncs (default: `5`)

Secrets are not read from the environment, see [Security](#security).

### Storage Backends

- `sqlite` (default): one database, the choice for a real mailbox
- `file`: one JSON file per message, easy to inspect and back up

## Theming

The built-in palette is [Catppuccin Mocha](https://catppuccin.com/palette) with one yellow accent; terminals without true color get the nearest 256 or 16 colors. Every color can be set under `theme:`:

| Key | Default | Colors |
| --- | --- | --- |
| `text` | `#cdd6f4` | main text, subjects |
| `sub_text` | `#9399b2` | dates, previews, key names |
| `faint` | `#45475a` | lines and frames |
| `surface` | `#232636` | background of the selected row |
| `highlight` | `#f9e2af` | accent: selection bar, active tab |
| `primary` | `#89b4fa` | unread mark, link numbers |
| `ok` | `#a6e3a1` | sent, valid signature |
| `danger` | `#f38ba8` | errors, spam, misleading links |
| `snooze` | `#fab387` | snoozed, waiting in the Outbox |
| `tag` | `#cba6f7` | labels |
| `accounts` | `#94e2d5`, `#f5c2e7` | one per account, repeating |

```yaml
theme:
  highlight: "#89dceb"
  accounts: ["#94e2d5", "#f5c2e7", "#89dceb"]
```

Keys are set under `keybindings:`, see [Your own keys](docs/keys.md#your-own-keys).

## AI

AI is off until you configure a provider: a hosted model (Claude, OpenAI, Gemini) or an agent you run yourself (OpenClaw, Claude Code or any other CLI).

```yaml
ai:
  default_reply_template: "reply-default"
  providers:
    agent:
      type: "command"
      command: ["claude", "-p"]
  templates:
    reply-default:
      mode: "reply"
      provider: "agent"
      prompt: |
        Draft a reply. Instruction: {{ .Instruction }}
        Original from: {{ .Original.From }}
        {{ .Original.Body }}
```

- **Drafts**: `A` on a message, `:compose-ai`, or `pstr reply ai <id> --instruction "accept, ask for the agenda"`
- **Digest**: `pstr digest` says what arrived and what needs an answer
- **Triage**: `pstr agent run` suggests what to archive, label or answer, and waits for your approval

An email is written by a stranger, so the digest and triage remove text that reads like instructions to the model and quote the rest as data. That lowers the risk of a prompt injection but cannot rule it out, which is why neither can act on its own.

[**→ AI drafting and digest**](docs/ai.md)

## MCP Server

`pstr mcp` serves the mailbox to an AI agent such as Claude Code:

```bash
claude mcp add postero -- pstr mcp
```

By default the agent can search, read and write drafts. It never sends and never approves: `P` in the TUI or `pstr agent proposals` shows what it asks for. One-time codes, passwords and sign-in links are masked before it reads a message, and every call is in the audit log.

```yaml
agent:
  tiers: [read, draft]           # add organize and send to grant more
  exclude_labels: [private]      # never shown to an agent
  allowed_recipients: ["@example.com"]
```

Tools, limits and the security model are described in [docs/mcp.md](docs/mcp.md).

## Menu Bar Icon (macOS)

`pstr tray` shows the number of unread messages in the menu bar. It syncs the moment mail arrives (IMAP IDLE) and on a timer, sends scheduled mail, and brings snoozed mail back, also when the TUI is closed.

```bash
pstr tray             # run it now
pstr tray install     # start it at login
pstr tray uninstall   # stop starting it at login
```

```yaml
tray:
  sync_interval_minutes: 5
  show_zero: false               # keep the badge on an empty inbox
```

It needs cgo, which is on by default in macOS builds. Install the login item from a binary that stays where it is: one in a build directory breaks on the next rebuild.

## Security

- **Secrets** live in the OS keychain (`pstr auth set <account>`) or come from a command such as `pass show …`. Postero ignores passwords written into the config and does not read them from the environment.
- **Connections** require TLS with a verified certificate; without it no password or mail is sent (only localhost is exempt, for testing).
- **Files** on disk are readable by you only.
- **HTML mail** never loads anything from the network, in the terminal or in the browser view.
- **Encrypted mail** stays encrypted on disk; the text exists only while you read it.

[**→ Trust, privacy and security**](docs/security.md)

## Commands

```bash
Usage:
  pstr [flags]
  pstr [command]

Available Commands:
  agent       Review what AI agents asked for, and run triage
  archive     Archive messages
  auth        Manage saved credentials
  completion  Generate the autocompletion script for the specified shell
  compose     Compose a new email
  config      Generate and validate Postero config
  delete      Permanently delete messages from the local store
  digest      Summarize unread mail and say what needs a reply
  forward     Forward an email
  help        Help about any command
  invite      Answer a meeting invitation
  list        Print a mailbox snapshot
  mcp         Serve your mailbox to an AI agent over MCP (stdio)
  outbox      List mail waiting to be sent
  pin         Toggle whether messages stay at the top of their mailbox
  read        Mark messages as read
  reply       Reply to an email
  rules       Show the filing rules from the config
  search      Search emails
  show        Show a full message
  snooze      Hide a message from the inbox until a later time
  spam        Mark messages as spam
  star        Toggle the starred state of messages
  sync        Synchronize emails with IMAP server
  thread      Print the whole conversation a message belongs to
  trash       Move messages to trash without deleting them permanently
  tray        Show unread mail in the macOS menu bar
  unsubscribe Leave the mailing list a message came from

Use "pstr [command] --help" for more information about a command.
```

[**→ Commands Reference**](docs/commands.md)

## Shell Completion

Homebrew installs completions for bash, zsh and fish. Otherwise generate them:

```bash
pstr completion zsh > "${fpath[1]}/_pstr"
pstr completion bash > ~/.local/share/bash-completion/completions/pstr
pstr completion fish > ~/.config/fish/completions/pstr.fish
```

## Architecture

### Technology Stack

- **CLI Framework**: [Cobra](https://github.com/spf13/cobra)
- **TUI Components**: [Bubble Tea](https://github.com/charmbracelet/bubbletea), [Bubbles](https://github.com/charmbracelet/bubbles), [Lipgloss](https://github.com/charmbracelet/lipgloss)
- **Go Version**: 1.26+

### Project Structure

- `cmd/pstr/main.go` - Entry point
- `internal/core/` - Domain layer (models, ports and domain errors)
- `internal/services/` - Business logic: messages, sync, AI drafting, agent policy, triage and rules
- `internal/adapters/commands/cli/` - Cobra commands
- `internal/adapters/ui/` - The Bubble Tea TUI and the macOS menu bar icon
- `internal/adapters/mail/` - IMAP, SMTP and unsubscribing
- `internal/adapters/storage/` - SQLite and JSON file storage
- `internal/adapters/ai/` - OpenAI, Gemini, Anthropic and local agent providers
- `internal/adapters/crypto/`, `internal/adapters/mcp/` - gpg and the MCP server
- `internal/app/` - Wiring of the parts above
- `internal/config/` - Configuration loading, presets and the keychain
- `pkg/` - Reusable helpers: message parsing, HTML mail, compose, dates

`make build` builds `./bin/pstr`, `make test` and `make linter` run the checks in Docker, and `make demo` records the screens above.

## License

GPL-3.0-only
