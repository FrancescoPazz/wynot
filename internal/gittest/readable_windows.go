package gittest

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

var (
	advapi32     = syscall.NewLazyDLL("advapi32.dll")
	getSecurity  = advapi32.NewProc("GetNamedSecurityInfoW")
	securityText = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	allowed      = regexp.MustCompile(`\(A;[^;]*;[^;]*;[^;]*;[^;]*;([^)]*)\)`)
)

// Readable lists what other users can read in dir, itself included, and who
// they are. The system and administrators always can.
func Readable(t testing.TB, dir string) (found []string) {
	t.Helper()
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me, err := user.User.Sid.String()
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rules, err := permissions(p)
		if err != nil {
			return err
		}
		entries := allowed.FindAllStringSubmatch(rules, -1)
		if len(entries) == 0 {
			t.Fatalf("%s: no permissions found in %q", p, rules)
		}
		for _, e := range entries {
			// LA is short for the built-in administrator, whose number is always 500.
			if e[1] != "SY" && e[1] != "BA" && e[1] != me && !(e[1] == "LA" && strings.HasSuffix(me, "-500")) {
				found = append(found, p+" by "+e[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// permissions returns who may do what with p, in the notation of Windows.
func permissions(p string) (string, error) {
	const file, accessList, revision = 1, 4, 1
	name, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	var desc uintptr
	if e, _, _ := getSecurity.Call(uintptr(unsafe.Pointer(name)), file, accessList, 0, 0, 0, 0, uintptr(unsafe.Pointer(&desc))); e != 0 {
		return "", syscall.Errno(e)
	}
	defer syscall.LocalFree(syscall.Handle(desc))
	var text *uint16
	var n uint32
	if ok, _, err := securityText.Call(desc, revision, accessList, uintptr(unsafe.Pointer(&text)), uintptr(unsafe.Pointer(&n))); ok == 0 {
		return "", err
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(text)))
	return syscall.UTF16ToString(unsafe.Slice(text, n)), nil
}
