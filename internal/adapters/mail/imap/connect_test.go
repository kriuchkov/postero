package imap

import (
	"context"
	"net"
	"strconv"
	"testing"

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
