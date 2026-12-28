# AI Agents (MCP)

[← README](../README.md)

`pstr mcp` serves your mailbox to an AI agent over the
[Model Context Protocol](https://modelcontextprotocol.io) on stdin/stdout. The
agent can search and read mail, write drafts, organize mail and *ask* for a
draft to be sent. What it may do is bounded by a policy you set, and a human
approves anything that leaves the mailbox.

Connect Claude Code (any MCP client that runs a stdio server works the same way):

```bash
claude mcp add postero -- pstr mcp
```

## Configuration

The `agent:` section of `config.yaml` bounds what an agent may do:

```yaml
agent:
  tiers: [read, draft]            # add organize and send to grant more
  accounts: []                    # empty = every account
  exclude_labels: [private]       # never shown to an agent
  approve_organize: true          # organize actions wait for approval
  allowed_recipients: ["@example.com"]  # sends may only go here
  max_sends_per_hour: 10          # 0 = no send proposals at all
  redact_secrets: true            # mask codes, reset links, passwords, cards
  max_body_chars: 8000
  triage_template: "triage"       # pstr agent run; also the menu bar icon on new mail
```

## Tiers

Capabilities are granted one tier at a time under `agent.tiers`. Only `read`
and `draft` are on by default.

| Tier | MCP tools | What happens |
| --- | --- | --- |
| `read` | `search_messages`, `read_message`, `read_thread`, `list_my_proposals` | Sanitized, redacted mail in scope. Reading does not mark mail read. |
| `draft` | `create_draft`, `update_draft` | Drafts labelled `ai-draft`. An agent can edit only its own drafts, and never while a send is pending. |
| `organize` | `archive`, `add_label`, `snooze`, `mark_read`, `propose_unsubscribe` | With `approve_organize: true` (the default) these become proposals. Otherwise they apply at once. Unsubscribing is always a proposal, one list at a time; a list that unsubscribes by mail also needs `send` and counts against `allowed_recipients` and `max_sends_per_hour`. |
| `send` | `request_send` | Always a proposal: the draft leaves only after you approve it. It is bounded by `allowed_recipients` and `max_sends_per_hour`. |

No tool can approve a proposal or read the audit log.

## The approval queue

Proposals wait for you in two places:

- **TUI**: press `P`. The panel lists pending proposals with what each one
  really touches: the messages an organize action names, the URL or the
  address, subject and body an unsubscribe goes to, and for a send the full
  envelope and the body exactly as it is sent (`space` and `b` scroll a long
  one). `y` approves and `n` rejects. A send is refused if its draft changed
  after it was shown, if its recipients do not all fit on screen, or until every
  line of its body has been on screen. The footer shows how many proposals are
  waiting.
- **CLI**:

```bash
pstr agent proposals                 # pending; --status all|applied|rejected|failed, --format json
pstr agent approve prop-…            # archive/label/snooze/mark read apply at once
pstr agent approve prop-… --yes      # a send or unsubscribe is shown first and needs --yes
pstr agent reject prop-…
pstr agent audit --limit 100         # what agents did, newest first
```

An approved send goes to the Outbox. It leaves with the next flush: the TUI,
the menu bar icon or `pstr outbox flush`. Before it is queued, the draft is
checked again: it must still be an agent draft in scope, and every recipient
must still pass the allowlist.

## What the agent sees

Mail is written by strangers, and the agent reading it holds tools. Everything
an agent reads goes through the same defenses as the
[digest](ai.md#mail-is-untrusted-input), plus a few more:

- **Scope.** The agent sees only mail from `agent.accounts` (all accounts when
  empty), never mail with an `exclude_labels` label (`private` by default),
  and never the trash. Searches leave spam out unless the agent asks for the
  spam mailbox by name. Mail out of scope and mail that does not exist return
  the same "not found", so an agent cannot probe for it.
- **Neutralized.** Instruction-shaped lines, chat-template markers and
  invisible or bidi characters are removed from bodies and headers. The HTML
  part is read the way the reader shows it, without content the sender hid.
  Every result is labelled as untrusted data.
- **Redacted** (`redact_secrets`, on by default). One-time codes, sign-in,
  reset and magic links, passwords, tokens and card numbers are masked before
  the agent sees them. Reply drafts quote only that redacted text, so an agent
  cannot mail out a code it was never shown, and a search finds only text the
  agent is shown, so it cannot guess a masked code one search at a time.
- **Bounded.** Bodies are cut at `max_body_chars`. Senders are rated
  `verified`, `unverified` or `suspicious` from the server's DKIM/SPF/DMARC
  verdict and from how the From line is built.

## Audit log

Every agent call is recorded with its time, the agent's name (`triage`, or
`mcp:` followed by the name the MCP client gives, so no client can pass as
triage or as you), the action, clipped arguments, the outcome (`ok`, `denied`
or `error`) and the messages it touched. What an agent tried and was refused —
a tool the policy switches off, a tool that does not exist, arguments that do
not validate — is recorded as `denied` too. Decisions are recorded as `human`. The
log is kept next to your mail: in the SQLite database, or under
`<data_path>/agent/` with the file backend, owner-only in both cases. Read it
with `pstr agent audit`.

## Triage

`pstr agent run` has the configured AI look at unread inbox mail once and
suggest archive, label, snooze, mark read or unsubscribe actions, plus reply
drafts. Every suggestion is filed as a proposal or an `ai-draft`, whatever
`approve_organize` says. Triage never sends and never approves. The model sees
messages under aliases rather than real ids. Its answer is parsed strictly, and
an action on mail it was not shown, or of any other kind, is dropped and listed
under *Skipped*. Each message is triaged once: mail an earlier run considered is
not shown again.

The AI template is chosen from `agent.triage_template`, else the only template
with `mode: triage`, else the only configured provider. The template's
`provider`, `temperature` and `system_prompt` are used. Triage builds its own
prompt, and its security rules are always appended. With `triage_template` set,
and `read` plus `draft` or `organize` granted, the
[menu bar icon](../README.md#menu-bar-icon-macos) also runs triage in the background when
new mail arrives.

## Security model

- **The agent never sends.** A send is a proposal, bounded by an allowlist and
  an hourly limit, and checked again when you approve it.
- **The agent never approves.** Deciding proposals and reading the audit log
  are not MCP tools. Only the TUI and `pstr agent` can do them.
- **Only real tags.** `add_label` refuses mailbox names such as `outbox`, which
  would queue a draft for sending, as well as `ai-draft` and IMAP flags.
- **Only its own drafts.** An agent edits only drafts it wrote (`ai-draft`),
  never yours, and never one with a pending send.
- **Hostile arguments are refused.** Control characters, header injection and
  bidi overrides in anything an agent sends are rejected. Recipients must be
  single valid addresses.
- **The human sees the truth.** Summaries, reasons and agent names are shown as
  untrusted text, sanitized for the terminal, next to what the action really
  touches.

This limits what a steered agent can do. It cannot make a model immune to what
it reads, which is why sending always goes through you.
