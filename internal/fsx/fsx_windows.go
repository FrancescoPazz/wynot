// Package fsx hides what differs between the file systems of macOS, Linux and
// Windows: links, permissions and files that are in use.
package fsx

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	copyFile          = syscall.NewLazyDLL("kernel32.dll").NewProc("CopyFileW")
	getFinalPathName  = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")
	parseSecurityDesc = syscall.NewLazyDLL("advapi32.dll").NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

// Link makes to stand for from, which must be an absolute path. Symbolic links
// need a privilege on Windows, so directories get a junction and files a copy.
func Link(from, to string) error {
	if fi, err := os.Stat(from); err == nil && !fi.IsDir() {
		return Copy(from, to, fi)
	}
	if strings.HasPrefix(from, `\\`) {
		return os.Symlink(from, to) // junctions cannot point to another computer
	}
	if err := os.Mkdir(to, 0o755); err != nil {
		return err
	}
	if err := makeJunction(from, to); err != nil {
		os.Remove(to)
		return &os.LinkError{Op: "junction", Old: from, New: to, Err: err}
	}
	return nil
}

// Copy copies a regular file with its time. The copy can be written to. Windows does this
// three times as fast as opening both files, and some disks can share the data.
func Copy(from, to string, fi fs.FileInfo) error {
	src, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	if ok, _, err := copyFile.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 0); ok == 0 {
		return &os.LinkError{Op: "copy", Old: from, New: to, Err: err}
	}
	if fi.Mode()&0o200 == 0 {
		return os.Chmod(to, 0o666)
	}
	return nil
}

// makeJunction turns the empty directory dir into a junction.
func makeJunction(target, dir string) error {
	const (
		setReparsePoint = 0x900A4    // FSCTL_SET_REPARSE_POINT
		tag             = 0xA0000003 // IO_REPARSE_TAG_MOUNT_POINT
	)
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	// A REPARSE_DATA_BUFFER, in units of 16 bits: a header, the position and size
	// of two names, and the names: one for the system and one to show to people.
	name, shown := utf16.Encode([]rune(`\??\`+filepath.Clean(target))), utf16.Encode([]rune(filepath.Clean(target)))
	size, sizeShown := 2*len(name), 2*len(shown)
	b := []uint16{tag & 0xFFFF, tag >> 16, uint16(8 + size + 2 + sizeShown + 2), 0, 0, uint16(size), uint16(size + 2), uint16(sizeShown)}
	b = append(append(b, name...), 0)
	b = append(append(b, shown...), 0)
	var n uint32
	return syscall.DeviceIoControl(h, setReparsePoint, (*byte)(unsafe.Pointer(&b[0])), uint32(2*len(b)), nil, 0, &n, nil)
}

// IsLink reports whether p, with the mode that Lstat or ReadDir gave, is a
// link. Go does not call junctions links, only irregular.
func IsLink(p string, m fs.FileMode) bool {
	if m&fs.ModeIrregular != 0 {
		_, err := os.Readlink(p)
		return err == nil
	}
	return m&fs.ModeSymlink != 0
}

// Real returns the path of p without any links, junctions, short names or
// drives that stand for a directory, and with the letter case that is on disk.
func Real(p string) (string, error) {
	u, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := syscall.CreateFile(u, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: p, Err: err}
	}
	defer syscall.CloseHandle(h)
	b := make([]uint16, 512)
	for {
		n, _, _ := getFinalPathName.Call(uintptr(h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0)
		if n == 0 {
			return filepath.EvalSymlinks(p) // some file systems do not support it
		}
		if int(n) < len(b) {
			break
		}
		b = make([]uint16, n+1)
	}
	s := syscall.UTF16ToString(b)
	if share, ok := strings.CutPrefix(s, `\\?\UNC\`); ok {
		return `\\` + share, nil
	}
	return strings.TrimPrefix(s, `\\?\`), nil
}

// MkdirPrivate creates a directory, and those it is in, that nobody else can
// enter. Otherwise it would inherit the permissions of the one it is in, and
// even those of the user's own folders sometimes let other people read.
func MkdirPrivate(p string) error {
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return nil
	}
	if up := filepath.Dir(p); up != p {
		if err := MkdirPrivate(up); err != nil {
			return err
		}
	}
	me, err := userID()
	if err != nil {
		return err
	}
	// Full access for the system, administrators and the user; nothing is inherited.
	rules, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + me + ")")
	if err != nil {
		return err
	}
	var desc uintptr
	if ok, _, err := parseSecurityDesc.Call(uintptr(unsafe.Pointer(rules)), 1, uintptr(unsafe.Pointer(&desc)), 0); ok == 0 {
		return err
	}
	defer syscall.LocalFree(syscall.Handle(desc))
	attr := syscall.SecurityAttributes{SecurityDescriptor: desc}
	attr.Length = uint32(unsafe.Sizeof(attr))
	u, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	if err := syscall.CreateDirectory(u, &attr); err != nil {
		if fi, e := os.Stat(p); e == nil && fi.IsDir() {
			return nil // another process was faster
		}
		return &fs.PathError{Op: "mkdir", Path: p, Err: err}
	}
	return nil
}

func userID() (string, error) {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String()
}

// Retry repeats what failed because another program had the file open. An
// antivirus, or a command that was just stopped, lets go of it soon.
func Retry(f func() error) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := f()
		if !busy(err) || wait > time.Second {
			return err
		}
		time.Sleep(wait)
	}
}

func busy(err error) bool {
	var e syscall.Errno
	if !errors.As(err, &e) {
		return false
	}
	switch e {
	case syscall.ERROR_ACCESS_DENIED, syscall.ERROR_DIR_NOT_EMPTY, 32, 303: // sharing violation, delete pending
		return true
	}
	return false
}
