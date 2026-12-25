//go:build unix

package gittest

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// Readable lists what other users can read in dir, itself included.
func Readable(t testing.TB, dir string) (found []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			found = append(found, p)
		} else if d.IsDir() {
			return filepath.SkipDir // nobody gets past it
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
