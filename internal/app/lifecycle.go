package app

import (
	stderrors "errors"
	"io"
	"sync"

	"github.com/kriuchkov/postero/internal/core/ports"
)

// openStores are the stores this process opened. Commands open their store
// through the constructors here and never close it themselves; Close releases
// them all once, as the process exits.
//
//nolint:gochecknoglobals // a process-wide lifecycle registry, closed at exit.
var openStores struct {
	mu      sync.Mutex
	closers []io.Closer
}

func trackStore(repo ports.MessageRepository) {
	closer, ok := repo.(io.Closer)
	if !ok {
		return
	}
	openStores.mu.Lock()
	defer openStores.mu.Unlock()
	openStores.closers = append(openStores.closers, closer)
}

// Close releases every store the process opened. For SQLite that checkpoints
// the write-ahead log, so no -wal/-shm files are left behind.
func Close() error {
	openStores.mu.Lock()
	closers := openStores.closers
	openStores.closers = nil
	openStores.mu.Unlock()

	var errs []error
	for _, closer := range closers {
		if err := closer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return stderrors.Join(errs...)
}
