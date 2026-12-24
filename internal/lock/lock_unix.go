//go:build unix

package lock

import (
	"fmt"
	"os"
	"syscall"
)

// File takes an exclusive lock on path, waiting for any holder. The lock
// ends with the returned func, or with the process, so it never goes stale.
func File(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock: %w", err)
	}
	return func() { f.Close() }, nil
}
