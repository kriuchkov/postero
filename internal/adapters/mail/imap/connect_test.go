package imap

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreerrors "github.com/kriuchkov/postero/internal/core/errors"
)

// TestConnectReportsAnUnreachableServerShortly: a refused dial is a
// connection failure (the caller may retry) that names the server once,
// without the dial's own `dial tcp …: connect:` chain.
func TestConnectReportsAnUnreachableServerShortly(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())

	err = NewRepository().Connect(context.Background(), "127.0.0.1", port, "me", "secret", "", true)
	require.ErrorIs(t, err, coreerrors.ErrConnectionFailed)
	assert.Equal(t, "can't reach 127.0.0.1:"+strconv.Itoa(port)+": connection refused", err.Error())
}

// scriptedServer is a plaintext IMAP server on loopback: it greets, then
// answers each command with what answer returns for its name; "" is silence.
// It returns its port.
func scriptedServer(t *testing.T, greeting string, answer func(command string) string) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if greeting != "" {
			_, _ = io.WriteString(conn, greeting+"\r\n")
		}
		lines := bufio.NewScanner(conn)
		for lines.Scan() {
			fields := strings.Fields(lines.Text())
			if len(fields) < 2 {
				continue
			}
			if reply := answer(strings.ToUpper(fields[1])); reply != "" {
				_, _ = io.WriteString(conn, strings.ReplaceAll(reply, "TAG", fields[0])+"\r\n")
			}
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

func answerLogin(command string) string {
	switch command {
	case "CAPABILITY":
		return "* CAPABILITY IMAP4rev1\r\nTAG OK done"
	case "LOGIN":
		return "TAG OK done"
	}
	return ""
}

// within fails the test when run has not returned after limit.
func within(t *testing.T, limit time.Duration, run func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		require.FailNow(t, "still waiting for a server that does not answer")
		return nil
	}
}

func TestConnectGivesUpOnASilentServer(t *testing.T) {
	t.Parallel()
	port := scriptedServer(t, "", answerLogin)
	repo := &Repository{timeout: 50 * time.Millisecond}
	err := within(t, 5*time.Second, func() error {
		return repo.Connect(context.Background(), "127.0.0.1", port, "me", "secret", "", false)
	})
	require.ErrorIs(t, err, coreerrors.ErrConnectionFailed)
}

// TestMoveToTrashGivesUpOnASilentServer: the caller holds the account's lock
// for the move, so a server that stops answering must not hold it for good.
func TestMoveToTrashGivesUpOnASilentServer(t *testing.T) {
	t.Parallel()
	port := scriptedServer(t, "* OK ready", answerLogin)
	repo := &Repository{timeout: 200 * time.Millisecond}
	require.NoError(t, repo.Connect(context.Background(), "127.0.0.1", port, "me", "secret", "", false))
	err := within(t, 5*time.Second, func() error {
		_, err := repo.MoveToTrash(context.Background(), "INBOX", 7)
		_ = repo.Disconnect(context.Background())
		return err
	})
	require.Error(t, err)
}

// TestFetchMayTakeLongerThanAShortCommand: the limit is not for loading mail.
func TestFetchMayTakeLongerThanAShortCommand(t *testing.T) {
	t.Parallel()
	port := scriptedServer(t, "* OK ready", func(command string) string {
		if command == "SELECT" || command == "EXAMINE" {
			time.Sleep(600 * time.Millisecond)
			return "TAG NO no such mailbox"
		}
		return answerLogin(command)
	})
	repo := &Repository{timeout: 200 * time.Millisecond}
	require.NoError(t, repo.Connect(context.Background(), "127.0.0.1", port, "me", "secret", "", false))
	_, err := repo.Fetch(context.Background(), "INBOX", 10)
	require.ErrorContains(t, err, "no such mailbox", "the server's own late answer, not a timeout")
}
