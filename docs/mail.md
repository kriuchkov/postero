# Reading and Mail Flow

[← README](../README.md)

## Reading HTML mail

Mail is written by strangers, so the reader shows the structure of an HTML
message — headings, bold and italic, lists, quotes, data tables, buttons —
without trusting any of it: colours and fonts come from the theme, never the
message, remote images are never fetched, and content the sender hid from a
mail client (preheaders, zero-size text) is dropped rather than revealed. A
line at the top says what was removed. Plain-text mail is never read as
markup, so a literal `[bank.com](https://…)` stays text.

Links keep their text with a footnote number, and a list under the message
shows the host each one really opens. A link whose text names a different site
than its target is marked `[n !]`, and a host spelled with non-Latin letters is
flagged too. Newsletters read without the noise of their layout: links to one
address share a number, many links to one host (a click tracker) are one
`[1–40] host` row in the list, a line that is a link as a whole makes only its
`[n]` clickable (terminals underline clickable text), and a repeated logo name
or a headline that repeats the subject is dropped.

- `L` - List the message's links; `j`/`k` to move, `Enter` to open, `y` to copy the full URL
- `U` - Show full URLs instead of hosts
- `B` - Open a sanitized copy in the browser: scripts, forms, frames and remote
  content are removed and blocked by a Content-Security-Policy, so the page
  cannot report the open to the sender; images embedded in the message are shown

A reply that ends with the conversation before it, quoted, reads without that tail: a line says how
many quoted lines are folded, and `Q` shows them. `B` always shows the message as it was sent.

An external renderer can take over: see [HTML rendering](recipes/html-rendering.md). Its output is
kept for the messages read last, so moving through the list does not run it again.

## Conversations

Replies sent from Postero carry `In-Reply-To` and
`References`, so they land in the right conversation in Gmail, Apple Mail and
Outlook, and synced mail is filed by the conversation it belongs to. A message
that is part of one says so; `t` lays the whole conversation out oldest first,
each reply without the quote of what is already on screen. A reply goes to the
message's `Reply-To` when the sender set one (a mailing list, a help desk).

## Before a message goes

Sending (`ctrl+x`, `:send`, `:send-at`) checks the draft first. A message with nobody in to, cc or bcc
stays open on the *to* field. One without a subject, or one that mentions an attachment and carries
none, asks before it leaves.

## Outbox, undo send, scheduled send

`Ctrl+x` puts a message in the Outbox
for a few seconds (`compose.undo_send_seconds`) — `u` takes it back as a draft.
`:send-at <when>` in the composer (or `pstr compose --send-at`) schedules it. A
send that fails (offline, server down) stays in the Outbox and is retried after
1, 5, 15 minutes and then hourly. Quitting the TUI sends what is still waiting
rather than dropping it. The TUI and the menu bar icon both work the Outbox;
`pstr outbox flush` does it from cron when neither runs.

## Snooze

`z` hides a message until later today, tomorrow, the weekend or
next week; `:snooze <when>` takes any time. It comes back to the inbox unread.

## Unsubscribe

`X` leaves a mailing list the safest way it offers: a
one-click request (RFC 8058 — a bare POST, no page, no cookies), else an
unsubscribe mail. A list that only offers a web page is never visited for you:
Postero says so and opens it only if you confirm, since visiting it tells the
sender the address is read. When the one-click request fails (the list's link
answers 404, say), Postero says why and offers the list's other ways — its
unsubscribe mail or its page — and sends nothing until you pick one; in the
CLI, `pstr unsubscribe <id> --via mail` (or `page`) does the same.

## Rules

`rules:` in the config files newly synced mail by sender, recipient,
subject, account or mailing-list status: add a label, archive, mark read, flag
as spam or star. A rule runs once, when mail arrives; your own moves after that
are not undone. `pstr rules` lists them; `pstr rules apply` runs them over mail
that is already here (it reports what would change; `--yes` saves it).

## Invitations

Meeting invitations show their time and place in the reader
header; `I` sends your answer to the organizer as a standard iTIP reply their
calendar applies.

## Read, unread and starred

`m` marks a message read or unread again, `F` stars it. Both are kept in the local store: a sync leaves
your mark alone until the flag changes on the server, say because you read the message on a phone, and
then takes the newer one.

## Attachments

In compose, `:attach ~/path/to/file` adds a file (`Tab` completes the path) and `:detach` takes the
last one off, or the one you name. A forward carries the files of the message it forwards. The files of
a message may come to 25 MB, what most mail servers accept.

`v` lists them. Text files (txt, csv, json, …) are previewed in
the reader as text, HTML attachments open in the sanitized browser view, and
PDFs, images and office documents open in their default app after a
confirmation. Executables, scripts and archives are never opened — save them
with `s`.

## Push instead of polling

While the TUI or the menu bar icon runs, it keeps
an IMAP IDLE connection per account and syncs the moment mail arrives.

## Signatures and completion

`signature:` on an account is added under new
mail and replies (and swapped when you change the sending account); `Tab`
completes recipients from the people you write to most.
