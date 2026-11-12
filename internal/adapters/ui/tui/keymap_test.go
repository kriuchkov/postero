package tui

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"

	"github.com/kriuchkov/postero/internal/config"
)

func TestParseBindingKeys(t *testing.T) {
	t.Parallel()

	fallback := []string{"q", "ctrl+c"}
	assert.Equal(t, fallback, parseBindingKeys("", fallback), "blank input keeps defaults")
	assert.Equal(t, fallback, parseBindingKeys("  ,  , ", fallback), "only separators keeps defaults")
	assert.Equal(t, []string{"x"}, parseBindingKeys("x", fallback))
	assert.Equal(t, []string{"x", "ctrl+q"}, parseBindingKeys(" x , ctrl+q ", fallback), "entries are trimmed")
}

func TestKeyMapFromConfigOverridesOnlyConfiguredActions(t *testing.T) {
	t.Parallel()

	bindings := keyMapFromConfig(config.KeybindingsConfig{
		Quit:   "x,ctrl+q",
		Search: "?",
	})

	assert.Equal(t, []string{"x", "ctrl+q"}, bindings.Quit.Keys())
	assert.Equal(t, []string{"?"}, bindings.Search.Keys())
	// Unconfigured actions keep their defaults.
	assert.Equal(t, []string{"c"}, bindings.Compose.Keys())
	assert.Equal(t, []string{"@"}, bindings.Scope.Keys())
}

func TestKeyMapHasPreviewScopeAndHelpButNoCycleFocus(t *testing.T) {
	t.Parallel()

	keys := defaultKeyMap()
	assert.Equal(t, []string{" "}, keys.Preview.Keys(), "a terminal sends space as \" \"")
	assert.Equal(t, "space", keys.Preview.Help().Key)
	assert.Equal(t, []string{"@"}, keys.Scope.Keys())
	assert.Equal(t, []string{"?"}, keys.Help.Keys())
	assert.Equal(t, "←→", keys.Left.Help().Key)
	assert.Equal(t, "tabs", keys.Right.Help().Desc)
	for _, group := range keys.FullHelp() {
		for _, binding := range group {
			assert.NotContains(t, binding.Keys(), "ctrl+h", "ctrl+h is unbound (D14)")
		}
	}
}

func TestKeyMapFromConfigEmptyKeepsDefaults(t *testing.T) {
	t.Parallel()

	defaults := defaultKeyMap()
	bindings := keyMapFromConfig(config.KeybindingsConfig{})

	assert.Equal(t, defaults.Quit.Keys(), bindings.Quit.Keys())
	assert.Equal(t, defaults.Delete.Keys(), bindings.Delete.Keys())
	assert.Equal(t, defaults.MarkRead.Keys(), bindings.MarkRead.Keys())
}

func TestFullHelpIncludesAllGroups(t *testing.T) {
	t.Parallel()

	groups := defaultKeyMap().FullHelp()
	assert.NotEmpty(t, groups)
	total := 0
	for _, group := range groups {
		total += len(group)
	}
	assert.GreaterOrEqual(t, total, 20, "full help should surface the bulk of the bindings")
}

// TestKeyLinesFollowRebindings: the key lines show the keys the user bound,
// as the ? help does, and keep their drop orders.
func TestKeyLinesFollowRebindings(t *testing.T) {
	m := testModel()
	m.keys = keyMapFromConfig(config.KeybindingsConfig{Reply: "e", Search: "ctrl+f", Quit: "Q", Delete: "x"})
	m.width, m.height = 160, 36
	keys := ansi.Strip(renderKeyLine(m, 160))
	for _, want := range []string{"e reply", "x trash", "ctrl+f search", "Q quit"} {
		assert.Contains(t, keys, want)
	}
	assert.NotContains(t, keys, " r reply")
	narrow := fitKeyItems(browseKeyItems(m, tierWide), 60)
	assert.Equal(t, -1, indexKeyItem(narrow, "q"), "a rebound key still drops in its place")
	assert.Equal(t, -1, indexKeyItem(narrow, "d"))
}
