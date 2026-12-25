package store

import (
	"os"
	"syscall"
	"unsafe"
)

var lockFile = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// tryLock fails if another process holds the lock. Closing the file releases it.
func tryLock(f *os.File) error {
	const failImmediately, exclusive = 1, 2
	var at syscall.Overlapped
	if ok, _, err := lockFile.Call(f.Fd(), failImmediately|exclusive, 0, 1, 0, uintptr(unsafe.Pointer(&at))); ok == 0 {
		return err
	}
	return nil
}
