package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/go-faster/errors"

	"github.com/kriuchkov/postero/internal/core/models"
	"github.com/kriuchkov/postero/pkg/htmlmd"
	"github.com/kriuchkov/postero/pkg/maildoc"
)

// openExternal hands a URL or file path to the desktop's default handler. It is
// a seam for tests; production shells out to the platform opener.
var openExternal = func(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(context.Background(), "open", target)
	case "windows":
		cmd = exec.CommandContext(context.Background(), "rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.CommandContext(context.Background(), "xdg-open", target)
	}
	return cmd.Run()
}

// externalOpenedMsg reports the result of handing something to the desktop.
type externalOpenedMsg struct {
	what string
	err  error
}

func openExternalCmd(target, what string) tea.Cmd {
	return func() tea.Msg {
		return externalOpenedMsg{what: what, err: openExternal(target)}
	}
}

// openLinkPanel lists the links of the message being read, so they can be
// opened or copied from the keyboard with the full URL in view first.
func (m *Model) openLinkPanel() {
	if len(m.readerLinks) == 0 {
		m.setStatus("No links in this message")
		return
	}
	m.linkPanelActive = true
	m.linkPanelCursor = 0
}

func (m Model) updateLinkPanel(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyMatches(msg, m.keys.Esc), isSingleRune(msg, 'q'), isSingleRune(msg, 'L'):
		m.linkPanelActive = false
	case msg.Type == tea.KeyDown, isSingleRune(msg, 'j'):
		m.linkPanelCursor = min(m.linkPanelCursor+1, len(m.readerLinks)-1)
	case msg.Type == tea.KeyUp, isSingleRune(msg, 'k'):
		m.linkPanelCursor = max(m.linkPanelCursor-1, 0)
	case keyMatches(msg, m.keys.Enter), isSingleRune(msg, 'o'):
		if link, ok := m.selectedPanelLink(); ok {
			m.linkPanelActive = false
			m.setStatus("Opening " + displayHost(link.url) + "…")
			return m, openExternalCmd(link.url, "link")
		}
	case isSingleRune(msg, 'y'):
		if link, ok := m.selectedPanelLink(); ok {
			if err := clipboardWriteAll(link.url); err != nil {
				m.setError("Copy failed: " + err.Error())
			} else {
				m.setStatus("Copied " + displayHost(link.url) + " link")
			}
		}
	}
	return m, nil
}

func (m Model) selectedPanelLink() (readerLink, bool) {
	if m.linkPanelCursor < 0 || m.linkPanelCursor >= len(m.readerLinks) {
		return readerLink{}, false
	}
	return m.readerLinks[m.linkPanelCursor], true
}

// renderLinkPanel draws the link list as a centered modal. Like the AI reply
// popup, every row is a single style over plain text at the full width, so the
// Surface background has no gaps.
func (m Model) renderLinkPanel() string {
	p := m.styles.Palette
	boxWidth := clampInt(m.width-8, 44, 96)
	contentWidth := max(boxWidth-2, 24)
	inner := contentWidth - 4
	surface := lipgloss.NewStyle().Background(p.Surface)
	row := surface.Width(contentWidth)
	margin := "  "
	blank := row.Render("")

	rows := []string{
		blank,
		row.Foreground(p.Highlight).Bold(true).Render(margin + "Links (" + strconv.Itoa(len(m.readerLinks)) + ")"),
		blank,
	}

	visible := max(min(len(m.readerLinks), m.height-14), 1)
	first := clampInt(m.linkPanelCursor-visible/2, 0, max(len(m.readerLinks)-visible, 0))
	hostWidth := min(28, inner/3)
	for i := first; i < first+visible && i < len(m.readerLinks); i++ {
		link := m.readerLinks[i]
		number := "·"
		if link.number > 0 {
			number = strconv.Itoa(link.number)
		}
		flag := ""
		if link.misleading() || !isASCII(urlHost(link.url)) {
			flag = " (!)"
		}
		lead := "  "
		style := row.Foreground(p.Text)
		if i == m.linkPanelCursor {
			lead = "› "
			style = row.Foreground(p.Highlight).Bold(true)
		}
		label := truncateText(link.label, max(inner-hostWidth-len(number)-lipgloss.Width(flag)-6, 8))
		left := lead + number + " " + label + flag
		host := truncateText(displayHost(link.url), hostWidth)
		gap := max(inner-lipgloss.Width(left)-lipgloss.Width(host), 1)
		rows = append(rows, style.Render(margin+left+strings.Repeat(" ", gap)+host))
	}

	rows = append(rows, blank)
	if link, ok := m.selectedPanelLink(); ok {
		urlLines := strings.Split(wrapToWidth(sanitizeWidthText(link.url, false), inner), "\n")
		for _, line := range urlLines[:min(3, len(urlLines))] {
			rows = append(rows, row.Foreground(p.SubText).Render(margin+line))
		}
		if link.misleading() {
			rows = append(rows, row.Foreground(p.Highlight).Render(margin+"(!) the link text names a different site"))
		}
	}
	rows = append(rows,
		blank,
		row.Foreground(p.SubText).Render(margin+"enter open  ·  y copy url  ·  esc close"),
		blank,
	)

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(p.Primary).
		BorderBackground(p.Surface).
		Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

// safeViewMaxAge is how long a rendered safe view stays on disk; older ones are
// removed the next time a message is opened in the browser.
const safeViewMaxAge = time.Hour

// openSafeView writes the selected message as a sanitized page (see
// maildoc.SafePage) to a private temp directory and opens it in the browser.
// Nothing in the page can load from the network or run, so it can show the
// mail's layout and embedded images without reporting anything to the sender.
func (m Model) openSafeView() (tea.Model, tea.Cmd) {
	selected, ok := m.selectedMessage()
	if !ok {
		m.setError("Select a message to view in the browser")
		return m, nil
	}
	// List rows are summaries without attachment blobs; the embedded images
	// live there, so load the full message first.
	if len(selected.Attachments) == 0 && m.service != nil {
		if full, err := m.service.GetMessage(context.Background(), selected.ID); err == nil && full != nil {
			selected = *full
		}
	}
	m.setStatus("Opening safe view in the browser…")
	return m, func() tea.Msg {
		dir, err := privateDir("safe-view")
		if err != nil {
			return externalOpenedMsg{what: "safe view", err: err}
		}
		path, err := writeSafeView(selected, dir, time.Now())
		if err != nil {
			return externalOpenedMsg{what: "safe view", err: err}
		}
		return externalOpenedMsg{what: "safe view", err: openExternal(path)}
	}
}

// userCacheDir is a seam for tests; production uses the user's own cache
// directory (~/Library/Caches on macOS, ~/.cache on Linux).
var userCacheDir = os.UserCacheDir

// privateDir is an owner-only directory for files Postero hands to other apps
// (a safe view for the browser, an attachment for its viewer). It lives in the
// user's own cache, never in a shared temp directory: a /tmp path another user
// could create first would receive the mail. A symlink or a non-directory in
// its place is refused; looser permissions are tightened.
func privateDir(name string) (string, error) {
	base, err := userCacheDir()
	if err != nil {
		return "", errors.Wrap(err, "find the cache directory")
	}
	dir := filepath.Join(base, "postero", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", errors.Wrap(err, "create private directory")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", errors.Wrap(err, "check private directory")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.Errorf("%s is not a private directory; refusing to write mail there", dir)
	}
	if info.Mode().Perm() != 0o700 {
		//nolint:gosec // G302: a directory needs its execute bit; 0700 is owner-only.
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", errors.Wrap(err, "restrict private directory")
		}
	}
	return dir, nil
}

// writeSafeView writes the page into dir (see privateDir), clearing out pages
// older than safeViewMaxAge first.
func writeSafeView(msg models.Message, dir string, now time.Time) (string, error) {
	removeStaleFiles(dir, now)

	page := safeViewPage(msg)
	sum := sha256.Sum256([]byte(msg.ID + "\x00" + page))
	path := filepath.Join(dir, "message-"+hex.EncodeToString(sum[:8])+".html")
	if err := os.WriteFile(path, []byte(page), 0o600); err != nil {
		return "", errors.Wrap(err, "write safe view")
	}
	return path, nil
}

func safeViewPage(msg models.Message) string {
	body := msg.HTML
	if strings.TrimSpace(body) == "" && htmlmd.LooksLikeHTML(msg.Body) {
		body = msg.Body
	}
	if strings.TrimSpace(body) == "" {
		return maildoc.SafeTextPage(msg.Subject, msg.Body)
	}
	return maildoc.SafePage(msg.Subject, body, func(contentID string) (string, []byte, bool) {
		for _, att := range msg.Attachments {
			if att != nil && att.ContentID != "" && strings.EqualFold(att.ContentID, contentID) {
				return att.MimeType, att.Data, true
			}
		}
		return "", nil, false
	})
}

// removeStaleFiles deletes the files in dir older than safeViewMaxAge: by
// then the browser or viewer has long read them.
func removeStaleFiles(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) > safeViewMaxAge {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
