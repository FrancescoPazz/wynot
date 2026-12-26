//go:build unix

// Package fsx hides what differs between the file systems of macOS, Linux and
// Windows: links, permissions and files that are in use.
package fsx

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Link makes to stand for from, which must be an absolute path.
func Link(from, to string) error { return os.Symlink(from, to) }

// Copy copies a regular file with its time. The copy can be written to. On Linux this
// takes no space if the disk can share the data of two files.
func Copy(from, to string, fi fs.FileInfo) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, fi.ModTime(), fi.ModTime())
}

// IsLink reports whether p, with the mode that Lstat or ReadDir gave, is a link.
func IsLink(p string, m fs.FileMode) bool { return m&fs.ModeSymlink != 0 }

// Real returns the path of p without any links.
func Real(p string) (string, error) { return filepath.EvalSymlinks(p) }

// MkdirPrivate creates a directory, and those it is in, that nobody else can enter.
func MkdirPrivate(p string) error { return os.MkdirAll(p, 0o700) }

// Retry repeats what failed because another program had the file open.
func Retry(f func() error) error { return f() }
