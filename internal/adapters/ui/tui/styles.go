package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/kriuchkov/postero/internal/config"
)

// Palette holds the colour tokens of the boards' palette (Catppuccin Mocha).
// Defaults are CompleteColor values with ANSI-256 and ANSI-16 fallbacks; a
// colour the user sets in theme.* is used as given.
type Palette struct {
	Primary   lipgloss.TerminalColor // unread marker, link footnotes
	Secondary lipgloss.TerminalColor // kept for theme compatibility; no role
	Text      lipgloss.TerminalColor
	SubText   lipgloss.TerminalColor // muted: dates, previews, key names
	Highlight lipgloss.TerminalColor // accent: selection bar, active tab, agent marker
	Faint     lipgloss.TerminalColor // lines and frames only, never text
	Surface   lipgloss.TerminalColor // solid fill behind the selected/hovered card
	OK        lipgloss.TerminalColor
	Danger    lipgloss.TerminalColor
	Snooze    lipgloss.TerminalColor
	Tag       lipgloss.TerminalColor
	// Accounts colour accounts by their index in config order, cycling.
	Accounts []lipgloss.TerminalColor
}

// Styles carry the palette every screen draws with.
type Styles struct {
	Palette Palette
}

func DefaultStyles() Styles {
	return StylesFromTheme(config.ThemeConfig{})
}

// Board palette defaults: true colour, ANSI-256 and ANSI-16 values.
var (
	boardText  = lipgloss.CompleteColor{TrueColor: "#cdd6f4", ANSI256: "189", ANSI: "7"}
	boardMuted = lipgloss.CompleteColor{TrueColor: "#9399b2", ANSI256: "103", ANSI: "8"}
	boardFaint = lipgloss.CompleteColor{TrueColor: "#45475a", ANSI256: "239", ANSI: "8"}
	// ANSI-16 surface is 0, not 8: muted and faint text are 8 there, and text
	// on an 8 background would vanish on the selected row.
	boardSurface  = lipgloss.CompleteColor{TrueColor: "#232636", ANSI256: "235", ANSI: "0"}
	boardAccent   = lipgloss.CompleteColor{TrueColor: "#f9e2af", ANSI256: "223", ANSI: "11"}
	boardUnread   = lipgloss.CompleteColor{TrueColor: "#89b4fa", ANSI256: "111", ANSI: "12"}
	boardOK       = lipgloss.CompleteColor{TrueColor: "#a6e3a1", ANSI256: "151", ANSI: "10"}
	boardDanger   = lipgloss.CompleteColor{TrueColor: "#f38ba8", ANSI256: "211", ANSI: "9"}
	boardSnooze   = lipgloss.CompleteColor{TrueColor: "#fab387", ANSI256: "216", ANSI: "3"}
	boardTag      = lipgloss.CompleteColor{TrueColor: "#cba6f7", ANSI256: "183", ANSI: "13"}
	boardAccount1 = lipgloss.CompleteColor{TrueColor: "#94e2d5", ANSI256: "116", ANSI: "14"}
	boardAccount2 = lipgloss.CompleteColor{TrueColor: "#f5c2e7", ANSI256: "218", ANSI: "5"}
)

// legacyThemeDefaults are the colours older versions wrote into every new
// config file. A theme value equal to its key's legacy default (any case) is
// treated as unset, so those users get the board palette too.
func legacyThemeDefault(key string) string {
	switch key {
	case "primary":
		return "#FF00FF"
	case "secondary":
		return "#00FFFF"
	case "text":
		return "#F6F6F6"
	case "sub_text":
		return "#B8B8B8"
	case "highlight":
		return "#FFFFFF"
	case "faint":
		return "#4A4A4A"
	}
	return ""
}

// themeColor resolves one theme key: the user's value as a plain colour, or
// the board default when it is unset or still the legacy default.
func themeColor(key, value string, fallback lipgloss.CompleteColor) lipgloss.TerminalColor {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if legacy := legacyThemeDefault(key); legacy != "" && strings.EqualFold(value, legacy) {
		return fallback
	}
	return lipgloss.Color(value)
}

func themeAccountColors(values []string) []lipgloss.TerminalColor {
	colors := make([]lipgloss.TerminalColor, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			colors = append(colors, lipgloss.Color(value))
		}
	}
	if len(colors) == 0 {
		return []lipgloss.TerminalColor{boardAccount1, boardAccount2}
	}
	return colors
}

func StylesFromTheme(theme config.ThemeConfig) Styles {
	palette := Palette{
		Primary:   themeColor("primary", theme.Primary, boardUnread),
		Secondary: themeColor("secondary", theme.Secondary, boardFaint),
		Text:      themeColor("text", theme.Text, boardText),
		SubText:   themeColor("sub_text", theme.SubText, boardMuted),
		Highlight: themeColor("highlight", theme.Highlight, boardAccent),
		Faint:     themeColor("faint", theme.Faint, boardFaint),
		Surface:   themeColor("surface", theme.Surface, boardSurface),
		OK:        themeColor("ok", theme.OK, boardOK),
		Danger:    themeColor("danger", theme.Danger, boardDanger),
		Snooze:    themeColor("snooze", theme.Snooze, boardSnooze),
		Tag:       themeColor("tag", theme.Tag, boardTag),
		Accounts:  themeAccountColors(theme.Accounts),
	}

	return Styles{Palette: palette}
}

// accountColor is the colour of an account: Palette.Accounts cycled by the
// account's index in config order. An unknown account gets muted text.
func accountColor(m Model, accountID string) lipgloss.TerminalColor {
	colors := m.styles.Palette.Accounts
	if len(colors) == 0 {
		return m.styles.Palette.SubText
	}
	for index, name := range m.accountNames {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(accountID)) {
			return colors[index%len(colors)]
		}
	}
	return m.styles.Palette.SubText
}
