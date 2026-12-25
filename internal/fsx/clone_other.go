//go:build !darwin

package fsx

import "errors"

// Clone is only for macOS so far. Some disks of Linux and Windows could do it too,
// but one file at a time.
func Clone(from, to string) error { return errors.ErrUnsupported }
