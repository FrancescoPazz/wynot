package fsx

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/gittest"
)

// This is the danger of links: whoever deletes the copy must not delete what
// the links stand for.
func TestDeletingACopyKeepsTheOriginal(t *testing.T) {
	ways := map[string]func(dir string) error{
		"RemoveAll": os.RemoveAll,
		"link only": func(dir string) error { return os.Remove(filepath.Join(dir, "deps", "pkg")) },
	}
	if runtime.GOOS == "windows" {
		ways["rmdir"] = func(dir string) error { return exec.Command("cmd", "/c", "rmdir", "/s", "/q", dir).Run() }
		ways["Remove-Item"] = func(dir string) error {
			return exec.Command("powershell", "-NoProfile", "-Command", "Remove-Item -Recurse -Force -LiteralPath '"+dir+"'").Run()
		}
	} else {
		ways["rm"] = func(dir string) error { return exec.Command("rm", "-rf", dir).Run() }
	}
	for name, remove := range ways {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			gittest.Write(t, d, "real/pkg/keep", "x", "copy/deps/other", "y")
			link := filepath.Join(d, "copy", "deps", "pkg")
			if err := Link(filepath.Join(d, "real", "pkg"), link); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(filepath.Join(link, "keep")); string(b) != "x" {
				t.Fatalf("the link does not work: %q %v", b, err)
			}
			if err := remove(filepath.Join(d, "copy")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(link); !os.IsNotExist(err) {
				t.Fatalf("the link is still there: %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(d, "real", "pkg", "keep")); string(b) != "x" {
				t.Fatalf("the original was damaged: %q %v", b, err)
			}
		})
	}
}

func TestLink(t *testing.T) {
	d := t.TempDir()
	gittest.Write(t, d, "dir/f", "in dir", "file", "alone")
	for _, name := range []string{"dir", "file"} {
		from, to := filepath.Join(d, name), filepath.Join(d, "to "+name)
		if err := Link(from, to); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Lstat(to)
		if err != nil {
			t.Fatal(err)
		}
		// On Windows a link to a file needs a privilege, so it is a copy.
		if got, want := IsLink(to, fi.Mode()), name == "dir" || runtime.GOOS != "windows"; got != want {
			t.Errorf("IsLink(%s) = %v", to, got)
		}
		if fi, err = os.Lstat(from); err != nil || IsLink(from, fi.Mode()) {
			t.Errorf("%s: %v, and it is not a link", from, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(d, "to file")); string(b) != "alone" {
		t.Errorf("got %q", b)
	}
}

func TestReal(t *testing.T) {
	d, err := Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Write(t, d, "Project/f", "")
	want := filepath.Join(d, "Project")
	if err := Link(want, filepath.Join(d, "via")); err != nil {
		t.Fatal(err)
	}
	ways := []string{want, filepath.Join(d, "via")}
	if runtime.GOOS == "windows" {
		ways = append(ways, strings.ToUpper(want), strings.ToLower(want), filepath.ToSlash(want))
	}
	for _, p := range ways {
		if got, err := Real(p); got != want || err != nil {
			t.Errorf("Real(%q) = %q %v, want %q", p, got, err, want)
		}
	}
	if _, err := Real(filepath.Join(d, "missing")); !os.IsNotExist(err) {
		t.Errorf("got %v", err)
	}
}

func TestMkdirPrivate(t *testing.T) {
	open := t.TempDir()
	if runtime.GOOS == "windows" { // everyone may read this directory and what is put into it
		if out, err := exec.Command("icacls", open, "/grant", "*S-1-1-0:(OI)(CI)R").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	} else {
		os.Chmod(open, 0o755)
	}
	d := filepath.Join(open, "a", "b")
	for range 2 { // it may be there already
		if err := MkdirPrivate(d); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Write(t, d, "sub/f", "secret")
	if got := gittest.Readable(t, filepath.Join(open, "a")); len(got) > 0 {
		t.Errorf("others can read %q", got)
	}
	if got := gittest.Readable(t, open); len(got) == 0 {
		t.Error("the check itself is broken")
	}
}

func TestRetry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { f.Close() }) // until then Windows does not let go of it
	if err := Retry(func() error { return os.Remove(p) }); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := Retry(func() error { return os.Remove(p) }); !os.IsNotExist(err) || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
}
