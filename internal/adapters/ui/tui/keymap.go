package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/key"

	"github.com/kriuchkov/postero/internal/config"
)

type keyMap struct {
	Up    key.Binding
	Down  key.Binding
	Left  key.Binding
	Right key.Binding
	// NextTab and PrevTab (tab, shift+tab) switch the mailbox tab in B, as
	// ←→ do.
	NextTab  key.Binding
	PrevTab  key.Binding
	Refresh  key.Binding
	Search   key.Binding
	MarkRead key.Binding
	Star     key.Binding
	Pin      key.Binding
	Undo     key.Binding
	Repeat   key.Binding
	// NextMessage and PrevMessage (J, K) read the next or previous message
	// in R and D without going back to the list.
	NextMessage key.Binding
	PrevMessage key.Binding
	// Quote (Q) shows or folds the quote of earlier mail a reply ends with.
	Quote      key.Binding
	PageUp     key.Binding
	PageDown   key.Binding
	HalfUp     key.Binding
	HalfDown   key.Binding
	Top        key.Binding
	Bottom     key.Binding
	Quit       key.Binding
	Compose    key.Binding
	Reply      key.Binding
	ReplyAll   key.Binding
	Forward    key.Binding
	Archive    key.Binding
	Spam       key.Binding
	Delete     key.Binding
	Edit       key.Binding
	Send       key.Binding
	SaveDraft  key.Binding
	Download   key.Binding
	ToggleURLs key.Binding
	Links      key.Binding
	SafeView   key.Binding
	Thread     key.Binding
	Unsub      key.Binding
	Snooze     key.Binding
	Invite     key.Binding
	Files      key.Binding
	Decrypt    key.Binding
	ReplyAI    key.Binding
	Agent      key.Binding // opens the review of what AI agents proposed
	Esc        key.Binding
	Enter      key.Binding
	// Preview (space) opens D, the preview overlay over the list
	// (preview.go).
	Preview key.Binding
	// Scope opens the @ picker: account scope and tag filter.
	Scope key.Binding
	// Help opens the ? overlay that lists FullHelp.
	Help key.Binding
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Left, k.Right, k.Enter, k.Search, k.Quit}
}

// FullHelp lists the bindings by group, in the order the ? overlay shows
// them (helpGroupNames names each group; help.go adds the chords that have no
// binding of their own).
func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.NextTab, k.PrevTab, k.Left, k.Right, k.Top, k.Bottom, k.HalfDown, k.HalfUp, k.PageDown, k.PageUp},
		{k.Enter, k.Preview, k.Scope, k.Search, k.Help},
		{k.Archive, k.Spam, k.Delete, k.Snooze, k.MarkRead, k.Star, k.Pin, k.Invite, k.Unsub},
		{k.Compose, k.Reply, k.ReplyAll, k.Forward, k.ReplyAI},
		{k.Undo, k.Repeat, k.Agent},
		{k.NextMessage, k.PrevMessage, k.Quote, k.Thread, k.Files, k.Download, k.Links, k.ToggleURLs, k.SafeView, k.Decrypt},
		{k.Edit, k.SaveDraft, k.Send},
		{k.Refresh, k.Quit},
	}
}

// defaultKeyMap keeps the builtin bindings compact around the main vim-like navigation flow.
func defaultKeyMap() keyMap {
	return keyMap{
		Up:          key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("k/↑", "up")),
		Down:        key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("j/↓", "down")),
		Left:        key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←→", "tabs")),
		Right:       key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("←→", "tabs")),
		NextTab:     key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab/⇧tab", "next/previous mailbox")),
		PrevTab:     key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("tab/⇧tab", "next/previous mailbox")),
		Refresh:     key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "refresh")),
		Search:      key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search")),
		MarkRead:    key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "read/unread")),
		Star:        key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "star/unstar")),
		Pin:         key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "pin to the top/unpin")),
		Undo:        key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "undo")),
		Repeat:      key.NewBinding(key.WithKeys("."), key.WithHelp(".", "repeat")),
		NextMessage: key.NewBinding(key.WithKeys("J"), key.WithHelp("J/K", "next/previous message")),
		PrevMessage: key.NewBinding(key.WithKeys("K"), key.WithHelp("J/K", "next/previous message")),
		Quote:       key.NewBinding(key.WithKeys("Q"), key.WithHelp("Q", "show/fold the quote")),
		PageUp:      key.NewBinding(key.WithKeys("pgup"), key.WithHelp("pgup", "page up")),
		PageDown:    key.NewBinding(key.WithKeys("pgdown"), key.WithHelp("pgdn", "page down")),
		HalfUp:      key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u", "half up")),
		HalfDown:    key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "half down")),
		Top:         key.NewBinding(key.WithKeys("home"), key.WithHelp("gg/home", "top")),
		Bottom:      key.NewBinding(key.WithKeys("end", "G"), key.WithHelp("G/end", "bottom")),
		Quit:        key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
		Compose:     key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "compose")),
		Reply:       key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "reply")),
		ReplyAll:    key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "reply all")),
		Forward:     key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "forward")),
		Archive:     key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "archive")),
		Spam:        key.NewBinding(key.WithKeys("!"), key.WithHelp("!", "spam")),
		Delete:      key.NewBinding(key.WithKeys("d", "delete"), key.WithHelp("d", "trash")),
		Edit:        key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "edit field")),
		Send:        key.NewBinding(key.WithKeys("ctrl+x"), key.WithHelp("ctrl+x", "send")),
		SaveDraft:   key.NewBinding(key.WithKeys("ctrl+o"), key.WithHelp("ctrl+o", "save draft")),
		Download:    key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "save attachments")),
		ToggleURLs:  key.NewBinding(key.WithKeys("U"), key.WithHelp("U", "full urls")),
		Links:       key.NewBinding(key.WithKeys("L"), key.WithHelp("L", "links")),
		SafeView:    key.NewBinding(key.WithKeys("B"), key.WithHelp("B", "safe view")),
		Thread:      key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "thread")),
		Unsub:       key.NewBinding(key.WithKeys("X"), key.WithHelp("X", "unsubscribe")),
		Snooze:      key.NewBinding(key.WithKeys("z"), key.WithHelp("z", "snooze")),
		Invite:      key.NewBinding(key.WithKeys("I"), key.WithHelp("I", "answer invitation")),
		Files:       key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "files")),
		Decrypt:     key.NewBinding(key.WithKeys("D"), key.WithHelp("D", "decrypt")),
		ReplyAI:     key.NewBinding(key.WithKeys("A"), key.WithHelp("A", "ai reply")),
		Agent:       key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "agent proposals")),
		Esc:         key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		Enter:       key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "read")),
		// A terminal sends space as KeySpace whose String() is " ".
		Preview: key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "preview")),
		Scope:   key.NewBinding(key.WithKeys("@"), key.WithHelp("@", "account")),
		Help:    key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
	}
}

func keyMapFromConfig(cfg config.KeybindingsConfig) keyMap {
	bindings := defaultKeyMap()
	bindings.Quit = newBinding(cfg.Quit, []string{"q", "ctrl+c"}, "quit")
	bindings.Refresh = newBinding(cfg.Refresh, []string{"ctrl+r"}, "refresh")
	bindings.Compose = newBinding(cfg.Compose, []string{"c"}, "compose")
	bindings.Reply = newBinding(cfg.Reply, []string{"r"}, "reply")
	bindings.Forward = newBinding(cfg.Forward, []string{"f"}, "forward")
	bindings.Search = newBinding(cfg.Search, []string{"/"}, "search")
	bindings.Delete = newBinding(cfg.Delete, []string{"d", "delete"}, "trash")
	bindings.MarkRead = newBinding(cfg.MarkRead, []string{"m"}, "read/unread")
	return bindings
}

func newBinding(raw string, fallback []string, description string) key.Binding {
	keys := parseBindingKeys(raw, fallback)
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(keys[0], description))
}

func parseBindingKeys(raw string, fallback []string) []string {
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	keys := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	if len(keys) == 0 {
		return fallback
	}
	return keys
}
