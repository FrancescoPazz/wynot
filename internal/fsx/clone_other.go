//go:build !darwin

package fsx

import "errors"

// Clone is only for macOS. Some disks of Linux and Windows can do it too, but one file at
// a time, and Copy already makes use of that.
func Clone(from, to string) error { return errors.ErrUnsupported }
