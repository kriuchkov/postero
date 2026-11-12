package tui

import "strings"

// renderContent draws R's body region at width × height cells. Compose has
// its own full-screen frame (renderCompose).
func renderContent(m Model, width, height int) string {
	return renderReader(m, width, height)
}

func contentLineCount(content string) int {
	if content == "" {
		return 0
	}
	return strings.Count(content, "\n") + 1
}
