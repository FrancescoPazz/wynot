//go:build unix

package sandbox

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/gitx"
)

func sh(t *testing.T, dir, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-ec", script)
	cmd.Dir = dir
	// The last three stop Git from tidying up .git in the background after a commit.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

func box(t *testing.T, dir string) *Box {
	t.Helper()
	r, err := gitx.Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(); err != nil {
		t.Fatal(err)
	}
	b, err := New(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func run(t *testing.T, b *Box, script string) Result {
	t.Helper()
	r, err := b.Run(context.Background(), Command{Line: script}, ".", os.Environ(), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// everything lists every file with its content, permissions and mtime. Git
// refreshes the mtime of objects it reuses, so those are left out.
func everything(t *testing.T, dir string) string {
	var out strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		mtime := fi.ModTime()
		if strings.Contains(p, "/.git/objects/") {
			mtime = time.Time{}
		}
		data, _ := os.ReadFile(p)
		link, _ := os.Readlink(p)
		fmt.Fprintf(&out, "%s %v %v %q %x\n", p, fi.Mode(), mtime, link, sha256.Sum256(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestTheProjectIsNeverModified(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; printf 'node_modules\n.venv\ndist\n.env\ndata\ndev.db\n' > .gitignore
		dd if=/dev/zero of=dev.db bs=1 count=0 seek=70000000 2>/dev/null
		mkdir -p src node_modules/pkg node_modules/.bin node_modules/.cache .venv/bin dist data
		echo 1 > src/a; echo p > node_modules/pkg/i.js; ln -s ../pkg/i.js node_modules/.bin/pkg; echo t > node_modules/.bin/tool; echo l > node_modules/.package-lock.json; echo c > node_modules/.cache/c
		echo x > .venv/bin/x; echo o > dist/o; echo d > data/d; echo S=1 > .env; ln -s src/a link; git add .; git commit -qm 1`)
	before := everything(t, d)
	b := box(t, d)
	if err := b.Apply(map[string]*File{"src/a": {Data: []byte("0\n"), Mode: 0o644}, "src/new": {Data: []byte("n"), Mode: 0o644}, "link": nil}); err != nil {
		t.Fatal(err)
	}
	r := run(t, b, `cat src/a src/new node_modules/.bin/pkg .env data/d dist/o; test ! -e link
		echo dirty > src/a; echo dirty > dist/o; echo dirty > data/d; echo dirty > .env; echo dirty >> dev.db
		echo dirty > node_modules/.package-lock.json; echo dirty > node_modules/.bin/tool; rm node_modules/.bin/pkg; rm -rf node_modules src; echo x > made`)
	if !r.Passed || !strings.HasPrefix(r.Output, "0\nnp\nS=1\nd\no\n") {
		t.Fatalf("%+v", r)
	}
	b.Close()
	if after := everything(t, d); after != before {
		was := strings.Split(before, "\n")
		for _, line := range strings.Split(after, "\n") {
			if !slices.Contains(was, line) {
				t.Errorf("changed: %s", line)
			}
		}
		t.Fatalf("project changed:\n%s\n---\n%s", before, after)
	}
	if _, err := os.Stat(b.tmp); !os.IsNotExist(err) {
		t.Fatal("copy was not removed")
	}
}

// Servers leave sockets and pipes in ignored directories. They cannot be copied,
// but everything next to them can.
func TestCopiesWhatIsNextToAPipe(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo tmp > .gitignore; echo 1 > a; git add .; git commit -qm 1
		mkdir -p tmp/m; echo a > tmp/a; mkfifo tmp/b tmp/m/b; echo c > tmp/m/c; echo z > tmp/z`)
	if r := run(t, box(t, d), `cat tmp/a tmp/m/c tmp/z; test ! -e tmp/b`); !r.Passed || r.Output != "a\nc\nz\n" {
		t.Fatalf("%+v", r)
	}
}

func TestApplySwitchesBackAndForth(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo now > a; mkdir dir; echo f > dir/f; git add .`)
	b := box(t, d)
	show := func() string { return run(t, b, `cat a; cat dir/f 2>/dev/null || cat dir 2>/dev/null || true`).Output }
	if got := show(); got != "now\nf\n" {
		t.Fatalf("got %q", got)
	}
	// "dir" used to be a file.
	old := map[string]*File{"a": {Data: []byte("old\n"), Mode: 0o644}, "dir/f": nil, "dir": {Data: []byte("file\n"), Mode: 0o644}}
	for range 3 {
		if err := b.Apply(old); err != nil {
			t.Fatal(err)
		}
		if got := show(); got != "old\nfile\n" {
			t.Fatalf("got %q", got)
		}
		if err := b.Apply(nil); err != nil {
			t.Fatal(err)
		}
		if got := show(); got != "now\nf\n" {
			t.Fatalf("got %q", got)
		}
	}
}

func TestOneRunCannotAffectTheNext(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo 1 > a; echo 1 > b; echo 1 > c; git add .`)
	b := box(t, d)
	ov := map[string]*File{"b": {Data: []byte("2\n"), Mode: 0o644}}
	if err := b.Apply(ov); err != nil {
		t.Fatal(err)
	}
	run(t, b, `echo x > a; echo x > b; rm c`)
	if err := b.Apply(ov); err != nil {
		t.Fatal(err)
	}
	if got := run(t, b, `cat a b c`).Output; got != "1\n2\n1\n" {
		t.Fatalf("got %q", got)
	}
}

func TestNoticesAChangeInTheSameInstant(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo 1 > a; echo 1 > b; git add .`)
	b := box(t, d)
	ov := map[string]*File{"b": {Data: []byte("2\n"), Mode: 0o644}}
	apply := func() {
		t.Helper()
		if err := b.Apply(ov); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	run(t, b, `echo longer > a`)
	apply() // now both files were written by us: b for the search, a to repair it
	for _, name := range []string{"a", "b"} {
		p := filepath.Join(b.Dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Clocks of file systems can be too coarse to tell two quick writes apart.
		if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	if got := run(t, b, `cat a b`).Output; got != "1\n2\n" {
		t.Fatalf("got %q", got)
	}
}

func TestWorkspacesLoadTheCopy(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo node_modules > .gitignore; mkdir -p packages/lib node_modules/@org node_modules/dep
		echo original > packages/lib/i; ln -s ../../packages/lib node_modules/@org/lib; echo dep > node_modules/dep/i; git add .`)
	b := box(t, d)
	b.Apply(map[string]*File{"packages/lib/i": {Data: []byte("swapped\n"), Mode: 0o644}})
	if got := run(t, b, `cat node_modules/@org/lib/i node_modules/dep/i`).Output; got != "swapped\ndep\n" {
		t.Fatalf("got %q", got)
	}
}

func TestEditablePythonInstall(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3")
	}
	d := t.TempDir()
	d, _ = filepath.EvalSymlinks(d)
	sh(t, d, `git init -q; echo .venv > .gitignore; mkdir -p src/mypkg other/flat; echo 'V = "original"' > src/mypkg/__init__.py; echo 'V = "original"' > other/flat/__init__.py
		python3 -m venv --without-pip .venv; sp=$(echo .venv/lib/python*/site-packages); echo "$PWD/src" > $sp/__editable__.mypkg.pth
		echo "MAPPING = {'flat': '$PWD/other/flat'}" > $sp/__editable___flat_finder.py; git add .`)
	b := box(t, d)
	b.Apply(map[string]*File{
		"src/mypkg/__init__.py":  {Data: []byte("V = 'swapped'\n"), Mode: 0o644},
		"other/flat/__init__.py": {Data: []byte("V = 'swapped'\n"), Mode: 0o644},
	})
	if r := run(t, b, `cd /; "$OLDPWD/.venv/bin/python" -c 'import mypkg, flat; print(mypkg.V, flat.V)'`); r.Output != "swapped swapped\n" {
		t.Fatalf("got %q", r.Output)
	}
}

func TestRunStopsEverythingItStarted(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo 1 > a; git add .`)
	b := box(t, d)
	start := time.Now()
	r, err := b.Run(context.Background(), Command{Line: `sleep 30 & sleep 30`}, ".", os.Environ(), 300*time.Millisecond)
	if err != nil || !r.TimedOut || r.Passed {
		t.Fatalf("%+v %v", r, err)
	}
	r = run(t, b, `sleep 31 & echo started`)
	if !r.Passed || time.Since(start) > 8*time.Second {
		t.Fatalf("%+v after %s", r, time.Since(start))
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := b.Run(ctx, Command{Line: `sleep 30`}, ".", os.Environ(), time.Minute); err == nil {
		t.Fatal("expected cancellation")
	}
	if out, _ := exec.Command("pgrep", "-f", "sleep 3[01]").Output(); len(out) > 0 {
		t.Fatalf("left processes behind: %s", out)
	}
}

func TestMoveRoot(t *testing.T) {
	for in, want := range map[string]string{
		"/a/app":                       "/T",
		"/a/app/bin:/usr/bin:/a/app/x": "/T/bin:/usr/bin:/T/x",
		"/a/app2:/a/app":               "/a/app2:/T",
		"/x/a/app":                     "/x/a/app",
		"--root=/a/app/src":            "--root=/T/src",
		"file:///a/app/x":              "file:///a/app/x",
		"":                             "",
	} {
		if got := moveRoot(in, "/a/app", "/T"); got != want {
			t.Errorf("moveRoot(%q) = %q, want %q", in, got, want)
		}
	}
}
