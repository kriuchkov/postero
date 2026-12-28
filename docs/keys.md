# Keys

[← README](../README.md)

The TUI is keyboard-first with vim-style movement. Folders are tabs across the top of the screen, the
message list fills the window under them, a box at the bottom shows the start of the selected message,
and the last row lists the keys of what you are looking at. `?` shows every key.

## The list at a glance

A row shows one sign for its message, the first of these that applies:

| Sign | Meaning |
| --- | --- |
| `⚠` | spam, or a signature that does not match |
| `◆` | an invitation waiting for your answer |
| `⇡` | waiting in the Outbox |
| `⧗` | snoozed |
| `✎` | a draft |
| `★` | starred |
| `●` | unread (the row is bold too) |
| `↩` | answered |
| `✓` | signed, and the signature is valid |

Sent, Drafts and Outbox name who the mail goes to; elsewhere your own mail reads `→ name`. From 120
columns the list has headings and a files column; narrower terminals drop columns, and the folder tabs
fold into one menu.

## Moving around

- `Tab` / `Shift+Tab`, `l` / `h` or `→` / `←` - Next or previous folder tab (the account and tag filter carry over; a count such as `3l` moves several tabs)
- `j` / `k` or `↓` / `↑` - Move within the list, or scroll the message
- Counts work with motions: `5j`, `3gg`, `2G`
- `gg` or `Home`, `G` or `End` - Top and bottom
- `0` / `$` - Start and end
- `H` / `M` / `L` - Top, middle and bottom of the screen
- `Ctrl+u` / `Ctrl+d` - Half a page up or down; `PgUp` / `PgDn` - a page
- `gi` / `gs` / `gd` - Jump to Inbox, Sent or Drafts
- `ga` / `gt` / `g!` - Jump to Archive, Trash or Spam
- `go` / `gz` - Jump to the Outbox or Snoozed mail
- `@` - Pick the account or a tag: `j` / `k` and `Enter`, a digit for an account, a tag's letter for that tag, `Esc` to close
- `?` - Every key, grouped; `j` / `k` scroll, `Esc` closes

## Reading

- `Space` - Preview the selected message over the list: `↑` / `↓` scroll its text, `j` / `k` step to the neighbouring messages, `Enter` reads it full screen, `Space`, `q` or `Esc` closes
- `Enter` - Read the message full screen (or edit the selected draft); `h`, `←` or `Esc` goes back
- `J` / `K` - The next or previous message, without going back to the list
- `Space` in the reader - A page down, and at the end of the message the next one
- `Q` - Show the quoted conversation a reply ends with, or fold it again
- `t` - The whole conversation, and again for the single message
- `L` - The message's links: `j` / `k` to move, `Enter` to open, `y` to copy the full URL
- `U` - Full URLs instead of hosts
- `B` - A sanitized copy in the browser: scripts, forms, frames and remote content are removed and blocked by a Content-Security-Policy, so the page cannot report the open to the sender
- `v` - The attachments: preview text files, open safe types after a confirmation, save any
- `s` - Save the attachments to `~/Downloads`
- `D` - Decrypt an OpenPGP or S/MIME message for reading

Moving the cursor does not mark mail read; opening a message does, in the reader or the preview.

## Triage

- `a` - Archive
- `d` - Move to trash (drafts too), or delete for good in Trash. The message moves to the server's trash as well; if the server can't be reached, the next sync moves it
- `!` - Mark as spam
- `z` - Snooze: later today, tomorrow, the weekend or next week (`:snooze <when>` for any time)
- `m` - Mark read, or unread again
- `F` - Star, or take the star off
- `p` - Pin to the top of the list, or unpin. Pinned mail sits under PINNED above the days in every folder it is in. The pin is kept in the local store only (IMAP has no flag for it)
- `X` - Unsubscribe from the list the message came from (asks first, says how)
- `I` - Answer a meeting invitation (accept, tentative, decline)
- `u` - Undo the last delete, archive or spam action, or take back a message just sent
- `.` - Repeat the last archive, trash, spam or delete on the current selection
- `P` - Review what AI agents proposed: `y` approves, `n` rejects (see [AI agents](mcp.md))

`V` selects a range: `j` / `k`, counts and `gg` / `G` extend it, `d` / `a` / `!` act on all of it (`u`
undoes), `m` marks it read or unread, and `Esc`, `V` or `q` leaves without acting.

`yy` copies the message body, `ys` the subject, `yf` the sender's address.

## Searching

- `/` - Search the mailbox as you type; `Enter` keeps the result
- `n` / `N` - The next or previous hit
- `*` / `#` - Mail from the same sender, or with the same subject (Re: and Fwd: aside)
- `Esc` - Clear the search, then the tag filter, then the account

## Writing

- `c` - Compose
- `r` / `R` - Reply, reply all
- `f` - Forward, with the message's files
- `A` - Reply with AI: type a request, `Enter` writes the draft above the quote, `A` asks again, `Esc` cancels or hides the block

Compose has a normal mode for moving and a writing mode for text.

- `i` or `Enter` - Write in the selected field; `Esc` leaves writing, and `Esc` again closes compose
- `j` / `k` or `Tab`, counts, `gg`, `G` - Move between account, to, cc, subject and body
- `h` / `l` or `←` / `→` on the account - Switch the sending account
- `Tab` while writing in to or cc - Complete the address from people you have exchanged mail with
- `E` or `:edit` - Write the body in `$VISUAL` or `$EDITOR`
- `:attach <path>` - Attach a file; `Tab` completes the path. `:detach [name]` takes one off
- `Ctrl+o` or `:w` - Save the draft; `:wq` / `:x` saves and closes
- `Ctrl+x` or `:send` - Send. It waits `compose.undo_send_seconds` (10 by default) in the Outbox, and `u` takes it back
- `:send-at <when>` - Schedule it: `2h`, `tomorrow 9:00`, `mon 10:00`, `2026-10-01 14:00`
- `:q` - Close (refused with unsaved changes); `:q!` discards the draft

## Command line

`:` opens it, with completion and history. Besides the compose commands above: `compose`, `compose-ai`,
`reply-ai`, `reply-all-ai`, `inbox`, `sent`, `drafts`, `archive`, `trash`, `spam`, `outbox`, `snoozed`,
`snooze <when>`, `unsubscribe`, `accept`, `decline`, `tentative`, `unsend`, `refresh`, `setup`, `demo`,
`help`, `quit`.

The AI commands take a request and, if you like, a template: `:compose-ai Draft a short kickoff email`,
`:reply-ai --template reply-default Politely accept and confirm`.

## Your own keys

These can be changed in `config.yaml`; separate several keys with commas (`"d,delete"`):

```yaml
keybindings:
  compose: "c"
  reply: "r"
  forward: "f"
  search: "/"
  delete: "d"
  mark_read: "m"
  refresh: "ctrl+r"
  quit: "q"
```
