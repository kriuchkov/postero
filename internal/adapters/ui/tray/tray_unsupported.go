//go:build !darwin || !cgo

package tray

import (
	"context"
	"io"

	"github.com/go-faster/errors"
)

// errUnsupported explains why the icon is missing rather than failing silently.
var errUnsupported = errors.New(
	"the menu bar icon needs macOS and a cgo-enabled build (go build on macOS enables cgo by default)")

// Run reports that the menu bar integration is unavailable. It is implemented
// with the macOS status bar API through cgo, so it is compiled out of other
// platforms and of CGO-disabled builds (the cross-compiled Linux and Windows
// release binaries). On macOS, `go build` enables cgo by default.
func Run(context.Context, Dependencies) error {
	return errUnsupported
}

// Install and Uninstall manage the macOS login agent, and share Run's platform
// requirements.
func Install(context.Context, io.Writer) error { return errUnsupported }

func Uninstall(context.Context, io.Writer) error { return errUnsupported }
