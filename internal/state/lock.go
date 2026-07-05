package state

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/trevorphillipscoding/nvy/internal/env"
)

// lockPath is a dedicated lock file, separate from the JSON data files. It must
// be distinct: the data files are replaced via atomic rename, which would break
// any flock held on the old inode.
func lockPath() string { return filepath.Join(env.StateDir(), ".lock") }

// withLock runs fn while holding an exclusive, cross-process advisory lock on the
// state directory. This serialises the load → mutate → save cycles in state.go so
// two concurrent `nvy global`/`nvy local` invocations can't read the same map and
// clobber each other's writes (a lost update).
//
// Reads (GetGlobal, LookupShim, …) deliberately do NOT take the lock: writers
// commit via atomic rename, so a lock-free reader always sees a complete old or
// new file. Keeping reads lock-free matters for the hot shim path.
func withLock(fn func() error) error {
	if err := os.MkdirAll(env.StateDir(), 0700); err != nil {
		return fmt.Errorf("creating state dir: %w", err)
	}
	f, err := os.OpenFile(lockPath(), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return fmt.Errorf("opening state lock: %w", err)
	}
	defer func() { _ = f.Close() }()

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("acquiring state lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	return fn()
}
