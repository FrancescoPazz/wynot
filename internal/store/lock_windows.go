package store

import (
	"errors"
	"os"
)

// Not done yet: it needs LockFileEx. Until then nothing can be opened.
func tryLock(f *os.File) error { return errors.ErrUnsupported }
