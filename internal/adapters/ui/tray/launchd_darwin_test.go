//go:build darwin && cgo

package tray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlistRunsTrayAndSurvivesQuit: the agent must start `pstr tray` at login
// but must not resurrect it after the user quits from the menu, or Quit would
// do nothing visible.
func TestPlistRunsTrayAndSurvivesQuit(t *testing.T) {
	t.Parallel()

	plist := plistContent("/usr/local/bin/pstr")

	assert.Contains(t, plist, "<string>/usr/local/bin/pstr</string>")
	assert.Contains(t, plist, "<string>tray</string>")
	assert.Contains(t, plist, "<key>RunAtLoad</key>\n\t<true/>")
	assert.Contains(t, plist, "<key>SuccessfulExit</key>\n\t\t<false/>",
		"quitting from the menu must not restart the icon")
	assert.Contains(t, plist, agentLabel)
}

// TestPlistEscapesThePath keeps a path with XML metacharacters from producing a
// plist launchd refuses to parse.
func TestPlistEscapesThePath(t *testing.T) {
	t.Parallel()

	plist := plistContent(`/Users/x/Apps & Tools/pstr`)

	assert.Contains(t, plist, "Apps &amp; Tools")
	assert.NotContains(t, plist, "Apps & Tools")
}

// TestLooksUnstableFlagsBuildDirectories: a login agent pointing into a source
// tree breaks on the next rebuild, so install warns about it.
func TestLooksUnstableFlagsBuildDirectories(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o600))
	assert.True(t, looksUnstable(filepath.Join(dir, "pstr")), "a source tree is not a stable home")

	//nolint:usetesting // the system temp dir itself is what is checked, not a per-test one.
	assert.True(t, looksUnstable(filepath.Join(os.TempDir(), "pstr")))
	assert.False(t, looksUnstable("/usr/local/bin/pstr"))
}

func TestPlistPathIsAPerUserLaunchAgent(t *testing.T) {
	t.Parallel()

	path := plistPath()
	assert.True(t, strings.HasSuffix(path, filepath.Join("Library", "LaunchAgents", agentLabel+".plist")), path)
}
