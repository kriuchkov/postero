#!/bin/bash
# Records the animated SVGs of the README: assets/demo.svg at the top and one per part under it
# (demo_read, demo_write, demo_ai, demo_triage, demo_search). Runs pstr in demo mode (ctrl+d in the first-run
# wizard loads a sample inbox) in a detached tmux, captures each screen with its colors and turns
# the captures into SVGs with demo/ansi_svg.py. demo.svg also holds the screens its links lead to,
# so it can be explored by clicking when opened on its own.
# Run from the repository root: demo/demo_svg.sh [out_dir]   (needs go, tmux and python3)
# DEMO_FRAMES=dir keeps the captured screens there.
set -euo pipefail

cols=140
rows=26
out="${1:-assets}"
frames="${DEMO_FRAMES:-$(mktemp -d)}"
mkdir -p "$frames"
frames="$(cd "$frames" && pwd)"
tmp="$(mktemp -d)"
sock="postero-demo-$$"

tm() { tmux -u -L "$sock" -f /dev/null "$@"; }
cleanup() {
  tm kill-server 2>/dev/null || true
  rm -rf "$tmp"
  [[ -n "${DEMO_FRAMES:-}" ]] || rm -rf "$frames"
}
trap cleanup EXIT

# -mod=mod: a stale local vendor/ (it is gitignored) must not break the build.
go build -mod=mod -o "$tmp/pstr" ./cmd/pstr

tm new-session -d -s demo -x "$cols" -y "$rows" "exec sleep 3600"
tm set-option -g remain-on-exit on
tm set-option -g default-size "${cols}x${rows}"

# Demo mode dates the sample mail from the moment it loads, so the times on the screens would
# differ if they were recorded one after another. Instead every recording gets a window of its
# own, all of them load the inbox in the same second, and then they run side by side.
wins=()
# win: a new window for the next steps, with pstr at the first-run wizard. It runs under env -i in
# a temp HOME of its own and cd'd into it (pstr also reads ./config.yaml), so no real config or
# mail can reach the recording. The sample inbox and the AI agent of demo/ are all it has.
win() {
  local home="$tmp/home${#wins[@]}"
  mkdir -p "$home/.config/postero" "$home/demo"
  cp demo/config.yaml "$home/.config/postero/"
  cp demo/reply_agent.sh "$home/demo/"
  head -c 188416 /dev/zero > "$home/report.pdf"  # something to attach
  steps="$home.steps"
  : > "$steps"
  wins+=("$(tm new-window -d -P -F '#{window_id}' -t demo: "$(printf '%q ' env -i HOME="$home" PATH=/usr/bin:/bin \
    TERM=xterm-256color COLORTERM=truecolor LANG=en_US.UTF-8 TZ=UTC sh -c 'cd "$HOME" && exec "$@"' sh "$tmp/pstr")")")
}
# The steps of the window: key KEYS... presses keys, typ TEXT types, demo loads the sample inbox
# (in all windows at once) and shot NAME SECONDS KEY CAPTION [LINKS] makes the screen NAME, shown
# for SECONDS in the loop (0 leaves it to links) under the KEY that leads to it. LINKS: see
# ansi_svg.py.
step() { printf '%s\t%s\n' "$1" "$2" >> "$steps"; }
key() { step key "$*"; }
typ() { step type "$1"; }
demo() { step demo ""; }
shot() {
  step shot "$dir/$1.ansi"
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$1" "$1.ansi" "$2" "$3" "$4" "${5:-}" >> "$dir/screens.tsv"
}
# into NAME: the next shots go to $frames/NAME.
into() {
  dir="$frames/$1"
  rm -rf "$dir" && mkdir -p "$dir"
}
# state NAME KEY CAPTION LINKS [KEYS...]: a window of its own that loads the inbox, presses KEYS
# and shoots, for a screen that links lead to.
state() {
  local name=$1 label=$2 caption=$3 links=$4
  shift 4
  win
  demo
  if (( $# )); then key "$@"; fi
  shot "$name" 0 "$label" "$caption" "$links"
}

ask="accept warmly and say I'll set up my account today"

# A walk through each part, for the sections under the demo.
into read
win
demo
shot 1 2.6 "ctrl+d" "a sample inbox: today, yesterday and earlier"
key Space
shot 2 2.8 "space" "peek at a message without leaving the list"
key j
shot 3 2.4 "j" "the next one, still in the preview"
key Enter
shot 4 2.8 "enter" "read it full screen"

into write
win
demo
key c j i
typ "anna@example.com"
key Enter Enter
typ "Quarterly report"
key Enter
typ "Hi Anna, the report is attached."
shot 1 3.0 "c" "write a message, vim-style: i writes, esc moves"
key C-x
shot 2 3.2 "ctrl+x" "it mentions a file but has none, so postero asks first"
key a
typ "~/rep"
key Tab
shot 3 2.6 "a" "attach one: tab completes the path"
key Enter C-x
shot 4 3.2 "ctrl+x" "sent in ten seconds, unless u takes it back"

into ai
win
demo
key Enter
shot 1 2.4 "enter" "open a message"
key A
typ "$ask"
shot 2 3.4 "A" "tell an AI agent what the reply should say"
key Enter
shot 3 4.0 "enter" "its draft lands above the quote, ready to edit"

into triage
win
demo
key p
shot 1 2.6 "p" "pin a message to the top"
key a
shot 2 2.6 "a" "archive it in one key"
key u
shot 3 2.2 "u" "and undo that"
key z
shot 4 3.0 "z" "snooze one until later"
key Escape g d
shot 5 2.4 "gd" "go to drafts"

into search
win
demo
key /
typ meeting
shot 1 2.6 "/" "search as you type"
key Enter
shot 2 2.4 "enter" "the matches, n/N to step through them"
key Escape :
shot 3 2.6 ":" "commands, with completion"
key Escape "?"
shot 4 3.0 "?" "every key, one ? away"

# The demo: a tour, then the screens its links lead to.
into demo
tabs="^Inbox=inbox;^Snoozed=snoozed;^Drafts=drafts;^Sent=sent;^Outbox=outbox;^Archive=archive;^Spam=spam;^Trash=trash"
list_keys="enter read=reader;space preview=preview;r reply=reply;a archive=archived;d trash=trashed;z snooze=snooze"
list_keys+=";/ search=search;? help=help"
preview_keys="j/k neighbour=preview-next;r reply=reply;a archive=archived;d trash=trashed;z snooze=snooze"
preview_keys+=";A ai reply=ai-ask;enter full=reader;space close=inbox"
reader_keys="r reply=reply;A ai reply=ai-ask;esc back=inbox"
ask_keys="enter generate=ai-draft;esc cancel=reply-normal"
draft_keys="A ask again=ai-ask"

win
shot tour-setup 3.0 "pstr" "the first run: add an account, or press ctrl+d for a sample inbox" "ctrl+d demo=inbox"
demo
shot tour-inbox 3.0 "ctrl+d" "demo mode: a sample inbox, no account needed" "$tabs;$list_keys"
key Space
shot tour-preview 2.6 "space" "peek at a message without leaving the list" "$tabs;$preview_keys"
key Enter
shot tour-reader 2.6 "enter" "read it full screen" "$tabs;$reader_keys"
key A
typ "$ask"
shot tour-ask 3.4 "A" "tell an AI agent what the reply should say" "$ask_keys"
key Enter
shot tour-draft 4.0 "enter" "its draft lands above the quote, ready to edit" "$draft_keys"
key Escape Escape Escape Escape /
typ meeting
shot tour-search 2.6 "/" "search as you type" "$tabs;esc clear=inbox"
key Escape "?"
shot tour-help 3.0 "?" "every key, one ? away" "esc close=inbox"

state inbox "ctrl+d" "demo mode: a sample inbox, no account needed" "$tabs;$list_keys"
state preview "space" "peek at a message without leaving the list" "$tabs;$preview_keys" Space
state preview-next "j" "the next one, still in the preview" "$tabs;j/k neighbour=preview;space close=inbox" Space j
state reader "enter" "read it full screen" "$tabs;$reader_keys" Enter
state reply "r" "reply: write above the quote" "esc normal=reply-normal" r
state reply-normal "esc" "vim-style modes: esc leaves writing" "i edit field=reply;A ai reply=ai-ask;esc close=inbox" r Escape
win
demo
key Enter A
typ "$ask"
shot ai-ask 0 "A" "tell an AI agent what the reply should say" "$ask_keys"
win
demo
key Enter A
typ "$ask"
key Enter
shot ai-draft 0 "enter" "its draft lands above the quote, ready to edit" "$draft_keys"
state archived "a" "archived in one key; u brings it back" "$tabs;u undo=inbox" a
state trashed "d" "moved to the trash; u brings it back" "$tabs;u undo=inbox" d
state snooze "z" "snooze until later: it comes back on time" "esc cancel=inbox" z
win
demo
key /
typ meeting
shot search 0 "/" "search as you type" "$tabs;esc clear=inbox"
state help "?" "every key, one ? away" "esc close=inbox" "?"
state snoozed "gz" "snoozed mail waits here until its time" "$tabs;tab mailbox=drafts" g z
state drafts "gd" "drafts, kept locally until you send them" "$tabs;tab mailbox=sent" g d
state sent "gs" "sent mail" "$tabs;tab mailbox=outbox" g s
state outbox "go" "the outbox: scheduled mail, retried until it goes" "$tabs;tab mailbox=archive" g o
state archive "ga" "the archive" "$tabs;tab mailbox=spam" g a
state spam "g!" "spam" "$tabs;tab mailbox=trash" g "!"
state trash "gt" "the trash" "$tabs;tab mailbox=inbox" g t

# run WINDOW STEPS PART: runs the steps before the demo step (PART=pre) or after it (post).
run() {
  local id=$1 part=pre op arg k
  local -a keys
  while IFS=$'\t' read -r op arg; do
    if [[ $op == demo ]]; then
      part=post
      continue
    fi
    [[ $part == "$3" ]] || continue
    case $op in
      key)
        read -ra keys <<< "$arg"
        for k in "${keys[@]}"; do tm send-keys -t "$id" "$k"; sleep 0.6; done
        ;;
      type)
        # A key at a time: a burst comes in as one key, and the word "up" would read as ↑.
        for (( k = 0; k < ${#arg}; k++ )); do tm send-keys -t "$id" -l "${arg:k:1}"; sleep 0.03; done
        sleep 0.6
        ;;
      shot) sleep 1; tm capture-pane -t "$id" -e -p > "$arg" ;;
    esac
  done < "$2"
}

sleep 2
for i in "${!wins[@]}"; do run "${wins[$i]}" "$tmp/home$i.steps" pre; done
# All windows load the inbox in the same second, so the times match from screen to screen.
while (( 10#$(date +%S) > 45 )); do sleep 1; done
now=$(date +%S)
while [[ $(date +%S) == "$now" ]]; do sleep 0.05; done
for id in "${wins[@]}"; do tm send-keys -t "$id" C-d; done
sleep 2
for i in "${!wins[@]}"; do run "${wins[$i]}" "$tmp/home$i.steps" post & done
wait

svg() {
  local name="$1" file="$2"
  shift 2
  python3 demo/ansi_svg.py "$frames/$name/screens.tsv" "$@" > "$out/$file"
  echo "wrote $out/$file"
}
mkdir -p "$out"
svg demo demo.svg --type "pstr" --title "postero: the first run, demo mode, reading, an AI reply and search in the terminal"
svg read demo_read.svg --title "postero: the inbox, a preview, the next message and the reader"
svg write demo_write.svg --title "postero: writing a message, attaching a file and undo send"
svg ai demo_ai.svg --title "postero: a reply drafted by an AI agent from a short request"
svg triage demo_triage.svg --title "postero: pin, archive, undo, snooze and the mailboxes"
svg search demo_search.svg --title "postero: search, commands and the help"
