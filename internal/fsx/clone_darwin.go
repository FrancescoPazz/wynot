package fsx

import (
	"os"
	"syscall"
	"unsafe"
)

// Clone copies a file, or a directory with all that is in it, to a path that does
// not exist yet. The copy shares its data with the original until one of them is
// changed, so it takes no space. Not every disk can do that. If it fails, nothing
// is left behind.
func Clone(from, to string) error {
	src, err := syscall.BytePtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := syscall.BytePtrFromString(to)
	if err != nil {
		return err
	}
	const clonefileat = 462
	here := -2 // AT_FDCWD, which does not matter for absolute paths
	_, _, e := syscall.Syscall6(clonefileat, uintptr(here), uintptr(unsafe.Pointer(src)), uintptr(here), uintptr(unsafe.Pointer(dst)), 0, 0)
	if e != 0 {
		if e != syscall.EEXIST {
			os.RemoveAll(to)
		}
		return &os.LinkError{Op: "clone", Old: from, New: to, Err: e}
	}
	return nil
}
