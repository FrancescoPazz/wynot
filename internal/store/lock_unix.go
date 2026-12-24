//go:build unix

package store

import (
	"os"
	"syscall"
)

// tryLock fails if another process holds the lock. Closing the file releases it.
func tryLock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
