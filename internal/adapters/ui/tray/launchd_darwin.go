//go:build darwin && cgo

package tray

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-faster/errors"
)

const (
	agentLabel   = "com.kriuchkov.postero.tray"
	agentDirPerm = 0o750
	// The plist holds nothing secret, but it is user-scoped configuration;
	// keep it owner-only like the rest of Postero's files.
	agentFilePerm = 0o600

	bootoutPolls    = 20
	bootoutInterval = 100 * time.Millisecond
	// launchctlTimeout bounds one launchctl call, so a wedged launchd cannot
	// hang install or uninstall.
	launchctlTimeout = 10 * time.Second
)

// Install writes a LaunchAgent so the menu bar icon starts at login (and now),
// then loads it. Progress goes to w so the CLI stays a thin wrapper.
func Install(ctx context.Context, w io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "resolve executable")
	}
	if looksUnstable(exe) {
		fmt.Fprintf(w, "Warning: %s looks like a build directory. Move the binary somewhere stable "+
			"(e.g. /usr/local/bin or brew install) and run install again, or the icon breaks on the next rebuild.\n", exe)
	}

	path := plistPath()
	if err := os.MkdirAll(filepath.Dir(path), agentDirPerm); err != nil {
		return errors.Wrap(err, "create LaunchAgents directory")
	}
	if err := os.WriteFile(path, []byte(plistContent(exe)), agentFilePerm); err != nil {
		return errors.Wrap(err, "write launch agent")
	}
	if err := reloadAgent(ctx, path); err != nil {
		return err
	}

	fmt.Fprintf(w, "Menu bar icon installed. It starts at login; quit it any time from the icon.\n%s\n", path)
	return nil
}

// Uninstall stops the agent and removes it, so the icon does not come back at
// the next login.
func Uninstall(ctx context.Context, w io.Writer) error {
	_ = launchctl(ctx, "bootout", serviceTarget())

	if err := os.Remove(plistPath()); err != nil && !os.IsNotExist(err) {
		return errors.Wrap(err, "remove launch agent")
	}
	fmt.Fprintln(w, "Menu bar icon removed from login items.")
	return nil
}

func plistPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	return filepath.Join(home, "Library", "LaunchAgents", agentLabel+".plist")
}

// plistContent runs `pstr tray` at login and restarts it only after a crash —
// KeepAlive on SuccessfulExit=false keeps the Quit menu item meaningful.
func plistContent(exe string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>tray</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`, escapeXML(agentLabel), escapeXML(exe))
}

func escapeXML(value string) string {
	var out strings.Builder
	if err := xml.EscapeText(&out, []byte(value)); err != nil {
		return value
	}
	return out.String()
}

// looksUnstable reports whether the binary sits somewhere a login agent should
// not point at: a temp dir, or a source tree where the next build replaces it.
func looksUnstable(exe string) bool {
	if strings.HasPrefix(exe, os.TempDir()) {
		return true
	}
	dir := filepath.Dir(exe)
	for _, marker := range []string{"go.mod", ".git"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// reloadAgent replaces any loaded copy: launchd's teardown is asynchronous, so
// wait for the old instance to go before bootstrapping the new plist.
func reloadAgent(ctx context.Context, path string) error {
	target := serviceTarget()
	if agentLoaded(ctx, target) {
		_ = launchctl(ctx, "bootout", target)
		for range bootoutPolls {
			if !agentLoaded(ctx, target) {
				break
			}
			time.Sleep(bootoutInterval)
		}
	}

	domain := "gui/" + strconv.Itoa(os.Getuid())
	if err := launchctl(ctx, "bootstrap", domain, path); err == nil {
		return nil
	}
	// bootstrap can fail transiently while the old instance finishes exiting.
	time.Sleep(bootoutInterval)
	callCtx, cancel := context.WithTimeout(ctx, launchctlTimeout)
	defer cancel()
	if output, err := exec.CommandContext(callCtx, "launchctl", "bootstrap", domain, path).CombinedOutput(); err != nil {
		return errors.Wrapf(err, "launchctl bootstrap: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

func agentLoaded(ctx context.Context, target string) bool {
	return launchctl(ctx, "print", target) == nil
}

func serviceTarget() string {
	return fmt.Sprintf("gui/%d/%s", os.Getuid(), agentLabel)
}

func launchctl(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, launchctlTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "launchctl", args...).Run()
}

// acquireSingleInstanceLock keeps a second icon from appearing when the login
// agent is already running one. The lock is released when the process exits.
func acquireSingleInstanceLock() (*os.File, bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	dir := filepath.Join(home, "Library", "Application Support", "Postero")
	if err := os.MkdirAll(dir, agentDirPerm); err != nil {
		return nil, true // cannot lock: better one extra icon than none
	}
	file, err := os.OpenFile(filepath.Join(dir, "tray.lock"), os.O_CREATE|os.O_RDWR, agentFilePerm)
	if err != nil {
		return nil, true
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, false
	}
	return file, true
}
