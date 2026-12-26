package sandbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gittest"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/state"
)

// The commands that run in the copy are this very program, so no shell is needed.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "do" {
		for _, step := range os.Args[2:] {
			if err := do(strings.Fields(step)); err != nil {
				fmt.Printf("%s: %v\n", step, err)
				os.Exit(1)
			}
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "args" {
		fmt.Printf("%q", os.Args[2:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func do(w []string) error {
	switch w[0] {
	case "cat":
		for _, p := range w[1:] {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			os.Stdout.Write(b)
		}
	case "mkdir":
		return os.Mkdir(w[1], 0o755)
	case "put":
		return os.WriteFile(w[1], []byte(w[2]+"\n"), 0o644)
	case "rm":
		for _, p := range w[1:] {
			if err := os.RemoveAll(p); err != nil {
				return err
			}
		}
	case "link":
		return fsx.Link(w[1], w[2])
	case "gone":
		if _, err := os.Lstat(w[1]); !os.IsNotExist(err) {
			return fmt.Errorf("it is there (%v)", err)
		}
	case "beat": // shows that it is alive by writing to a file, which it keeps open
		f, err := os.OpenFile(w[1], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		for end := time.Now().Add(time.Minute); err == nil && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			_, err = f.WriteString(".")
		}
		return err
	case "start": // runs "beat" in the background, and returns as soon as it writes
		before := size(w[1])
		cmd := exec.Command(os.Args[0], "do", "beat "+w[1])
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			return err
		}
		for size(w[1]) <= before {
			time.Sleep(time.Millisecond)
		}
	default:
		return errors.New("no such step")
	}
	return nil
}

func size(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// symlink makes a link to a file. On Windows that takes a privilege, so it says whether it worked.
func symlink(t *testing.T, target, link string) bool {
	t.Helper()
	os.MkdirAll(filepath.Dir(link), 0o755)
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	return err == nil
}

func box(t *testing.T, dir string) *Box {
	t.Helper()
	b, err := New(t.Context(), repo(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func repo(t *testing.T, dir string) *gitx.Repo {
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
	return r
}

// inBothWays runs a test with links to what is installed, as if that were too large, and with copies.
func inBothWays(t *testing.T, test func(t *testing.T, links bool)) {
	defer func(n int) { maxCloneFiles = n }(maxCloneFiles)
	t.Run("copies", func(t *testing.T) { test(t, false) })
	maxCloneFiles = 0
	t.Run("links", func(t *testing.T) { test(t, true) })
}

func steps(s ...string) Command {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return Command{Args: append([]string{self, "do"}, s...)}
}

func run(t *testing.T, b *Box, s ...string) Result {
	t.Helper()
	r, err := b.Run(context.Background(), steps(s...), ".", os.Environ(), 10*time.Second)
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
		fi, err := os.Lstat(p) // not d.Info: Windows updates the times in its listings later
		if err != nil {
			return err
		}
		mtime := fi.ModTime()
		if strings.Contains(filepath.ToSlash(p), "/.git/objects/") {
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
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n.venv\ndist\n.env\ndata\ndev.db\n", "src/a", "1\n", "dev.db", "", "node_modules/pkg/i.js", "p\n",
		"node_modules/.cache/c", "c\n", "node_modules/.package-lock.json", "l\n", "node_modules/.bin/tool", "t\n", ".venv/bin/x", "x\n", "dist/o", "o\n", "data/d", "d\n", ".env", "S=1\n")
	os.Truncate(filepath.Join(d, "dev.db"), 70_000_000)
	program := "node_modules/.bin/pkg"
	if !symlink(t, filepath.Join("..", "pkg", "i.js"), filepath.Join(d, program)) {
		program = "node_modules/pkg/i.js"
	}
	overlay := map[string]*File{"src/a": {Data: []byte("0\n"), Mode: 0o644}, "src/new": {Data: []byte("n"), Mode: 0o644}}
	if symlink(t, filepath.Join("src", "a"), filepath.Join(d, "link")) {
		overlay["link"] = nil
	}
	gittest.Commit(t, d)
	before := everything(t, d)
	b := box(t, d)
	if err := b.Apply(overlay); err != nil {
		t.Fatal(err)
	}
	r := run(t, b, "cat src/a src/new "+program+" .env data/d dist/o", "gone link",
		"put src/a dirty", "put dist/o dirty", "put data/d dirty", "put .env dirty", "put dev.db dirty",
		"put node_modules/.package-lock.json dirty", "put node_modules/.bin/tool dirty", "rm node_modules/.bin/pkg", "rm node_modules src .venv", "put made x")
	if want := "0\nnp\nS=1\nd\no\n"; !r.Passed || r.Output != want {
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
		t.Fatalf("project changed: %d lines before, %d after", len(was), strings.Count(after, "\n")+1)
	}
	if _, err := os.Stat(b.tmp); !os.IsNotExist(err) {
		t.Fatal("copy was not removed")
	}
}

// An older version can have files where the copy now has a link to the real directory.
func TestOldFilesStayOutOfWhatIsLinked(t *testing.T) {
	inBothWays(t, func(t *testing.T, links bool) {
		d := t.TempDir()
		gittest.Git(t, d, "init", "-q")
		gittest.Write(t, d, ".gitignore", "node_modules\nvendor\nuploads\nsmall\n", "src/a", "1\n", "node_modules/pkg/i.js", "p\n", "node_modules/@org/lib/i.js", "p\n",
			"vendor/deep/lib", "v\n", "uploads/big", "", "uploads/u", "u\n", "small/s", "s\n")
		os.Truncate(filepath.Join(d, "uploads/big"), maxCopyBytes+1)
		if err := fsx.Link(t.TempDir(), filepath.Join(d, "node_modules", "global")); err != nil {
			t.Fatal(err)
		}
		before := everything(t, d)
		b := box(t, d)
		for p, want := range map[string]string{
			"src/a": "", "small/s": "", "small/new": "", "vendors/lib": "", "node_modules/gone/i.js": "",
			"vendor/deep/lib": "vendor", "vendor/new": "vendor", "vendor": "vendor", "Vendor/deep/lib": "Vendor", "uploads/u": "uploads",
			"node_modules/pkg/i.js": "node_modules/pkg", "node_modules/@org/lib/i.js": "node_modules/@org/lib", "node_modules/global/i.js": "node_modules/global",
		} {
			if got := b.Fixed(p); got != want {
				t.Errorf("Fixed(%q) is %q, want %q", p, got, want)
			}
		}
		// Nobody should ask for these, but they must not get through either.
		for _, p := range []string{"vendor/deep/lib", "vendor/new/x", "uploads/u", "node_modules/pkg/i.js", "node_modules/global/i.js"} {
			b.overlay = map[string]*File{}
			if err := b.Apply(map[string]*File{p: {Data: []byte("old\n"), Mode: 0o644}}); err == nil && links {
				t.Errorf("%s was written through a link", p)
			}
			b.overlay = map[string]*File{}
			b.Apply(map[string]*File{p: nil})
		}
		if after := everything(t, d); after != before {
			t.Fatalf("the project was\n%s\nand is\n%s", before, after)
		}
	})
}

// Putting the copy right again must not go through a link that the command has made.
func TestLinksThatTheCommandMakes(t *testing.T) {
	d, out := t.TempDir(), t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\ndist\n", "web/a", "1\n", "web/dist/o", "o\n", "web/node_modules/pkg/i.js", "p\n")
	gittest.Write(t, out, "a", "other\n", "dist/o", "other\n", "node_modules/pkg/i.js", "other\n")
	before := everything(t, out)
	b := box(t, d)
	if r := run(t, b, "rm web", "link "+out+" web", "cat web/a"); r.Output != "other\n" {
		t.Fatalf("%+v", r)
	}
	if err := b.Apply(map[string]*File{"web/a": {Data: []byte("0\n"), Mode: 0o644}}); err == nil {
		t.Error("a file was written through the link")
	}
	if _, err := b.DropOutput(); err == nil {
		t.Error("a directory was deleted through the link")
	}
	if after := everything(t, out); after != before {
		t.Fatalf("before:\n%s\nafter:\n%s", before, after)
	}
}

// Deleting the copy must not go through links either, wherever they lead.
func TestDeletesOnlyTheCopy(t *testing.T) {
	d, out := t.TempDir(), t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n", "a", "1\n", "sub/b", "2\n", "node_modules/pkg/lib/i.js", "p\n")
	gittest.Write(t, out, "a", "other\n", "sub/b", "other\n")
	project, before := everything(t, d), everything(t, out)
	b := box(t, d)
	if r := run(t, b, "link "+out+" sub/out", "link "+out+"/sub node_modules/pkg/lib/out", "link "+d+" project", "link "+b.Dir+" sub/up"); !r.Passed {
		t.Fatalf("%+v", r)
	}
	os.Chmod(filepath.Join(b.Dir, "a"), 0o444)
	os.Chmod(filepath.Join(b.Dir, "node_modules/pkg/lib"), 0o555)
	os.Chmod(filepath.Join(b.Dir, "node_modules/pkg"), 0)
	if err := b.Close(); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(b.tmp); !os.IsNotExist(err) {
		t.Errorf("the copy is still there: %v", err)
	}
	if after := everything(t, out); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
	if after := everything(t, d); after != project {
		t.Errorf("the project was:\n%s\nand is:\n%s", project, after)
	}
}

// Where installed packages and large directories are links, a command can change the real ones.
func TestNoticesChangesInWhatIsLinked(t *testing.T) {
	inBothWays(t, func(t *testing.T, links bool) {
		d := t.TempDir()
		gittest.Git(t, d, "init", "-q")
		gittest.Write(t, d, ".gitignore", "node_modules\n.venv\nuploads\nhuge\n", "a", "1\n", "node_modules/.package-lock.json", "l\n",
			"node_modules/pkg/i.js", "p\n", "node_modules/pkg/old.js", "p\n", "node_modules/@org/lib/i.js", "p\n", "node_modules/other/i.js", "p\n",
			"node_modules/.bun/lib@1/node_modules/lib/i.js", "p\n", "node_modules/.prisma/client/i.js", "p\n", "node_modules/.vite/deps/x.js", "x\n",
			".venv/lib/x.py", "x\n", ".venv/lib/__pycache__/x.pyc", "x\n", "uploads/big", "", "uploads/deep/u", "u\n")
		os.Truncate(filepath.Join(d, "uploads/big"), maxCopyBytes+1)
		if err := fsx.Link(filepath.Join(d, "node_modules/.bun/lib@1/node_modules/lib"), filepath.Join(d, "node_modules/lib")); err != nil {
			t.Fatal(err)
		}
		change := []string{"put node_modules/pkg/i.js q", "rm node_modules/pkg/old.js", "put node_modules/@org/lib/new.js x", "put node_modules/lib/i.js q", "put .venv/lib/x.py dirty", "put uploads/deep/u dirty"}
		want := []string{".venv/lib/x.py", "node_modules/.bun/lib@1/node_modules/lib/i.js", "node_modules/.prisma/client/i.js", "node_modules/@org/lib/new.js", "node_modules/pkg/i.js", "node_modules/pkg/old.js", "uploads/deep/u"}
		if links && runtime.GOOS == "linux" { // elsewhere a single file is always copied
			gittest.Write(t, d, "huge", "")
			os.Truncate(filepath.Join(d, "huge"), maxCopyFile+1)
			change, want = append(change, "put huge x"), slices.Insert(want, 1, "huge")
		}
		b := box(t, d)
		if r := run(t, b, "put a dirty", "put node_modules/.package-lock.json dirty", "rm node_modules/other", "gone node_modules/.vite", "put .venv/lib/__pycache__/x.pyc dirty"); !r.Passed {
			t.Fatalf("%+v", r)
		}
		if got := b.Changed(); len(got) > 0 {
			t.Fatalf("nothing in the project has changed, but got %q", got)
		}
		if !links { // the copy has its own, but a script that knows the path can still change these
			t.Chdir(d)
			for _, step := range change {
				if err := do(strings.Fields(step)); err != nil {
					t.Fatal(err)
				}
			}
		} else if r := run(t, b, append(change, "gone node_modules/.prisma")...); !r.Passed {
			t.Fatalf("%+v", r)
		}
		gittest.Write(t, d, "node_modules/.prisma/client/i.js", "q\n") // as a package does that knows its real path
		if got := b.Changed(); !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestOnlyTheUserCanReadTheCopy(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "1\n", ".env", "S=1\n")
	b := box(t, d)
	if got := gittest.Readable(t, b.tmp); len(got) > 0 {
		t.Fatalf("others can read %q", got)
	}
}

// Servers leave sockets and pipes in ignored directories. They cannot be copied,
// but everything next to them can.
func TestCopiesWhatIsNextToASocket(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "tmp\n", "tmp/a", "a\n", "tmp/m/c", "c\n", "tmp/z", "z\n")
	t.Chdir(d) // the path of a socket has to be short
	for _, p := range []string{"tmp/b", "tmp/m/b"} {
		l, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
	}
	if r := run(t, box(t, d), "cat tmp/a tmp/m/c tmp/z", "gone tmp/b"); !r.Passed || r.Output != "a\nc\nz\n" {
		t.Fatalf("%+v", r)
	}
}

func TestApplySwitchesBackAndForth(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "now\n", "dir/f", "f\n")
	b := box(t, d)
	if got := run(t, b, "cat a dir/f").Output; got != "now\nf\n" {
		t.Fatalf("got %q", got)
	}
	// "dir" used to be a file.
	old := map[string]*File{"a": {Data: []byte("old\n"), Mode: 0o644}, "dir/f": nil, "dir": {Data: []byte("file\n"), Mode: 0o644}}
	for range 3 {
		if err := b.Apply(old); err != nil {
			t.Fatal(err)
		}
		if got := run(t, b, "cat a dir").Output; got != "old\nfile\n" {
			t.Fatalf("got %q", got)
		}
		if err := b.Apply(nil); err != nil {
			t.Fatal(err)
		}
		if got := run(t, b, "cat a dir/f").Output; got != "now\nf\n" {
			t.Fatalf("got %q", got)
		}
	}
}

// What is in the way of a file, such as build output, comes back with the directory it was in.
func TestApplyChangesKinds(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "local\ndist\nnode_modules\n", "conf/x", "x\n", "conf/y", "y\n", "conf/local", "mine\n", "conf/dist/o", "o\n", "conf/node_modules/pkg/i.js", "p\n", "plain", "now\n")
	gittest.Commit(t, d)
	before := everything(t, d)
	b := box(t, d)
	f := func(s string) *File { return &File{Data: []byte(s + "\n"), Mode: 0o644} }
	const all = "cat conf/x conf/y conf/local conf/dist/o conf/node_modules/pkg/i.js plain"
	for i, step := range []struct {
		overlay map[string]*File
		do      []string
		want    string
	}{
		{map[string]*File{"conf": f("file"), "conf/x": nil, "conf/y": nil}, []string{"cat conf plain"}, "file\nnow\n"},
		{map[string]*File{"conf": f("other"), "conf/x": nil, "conf/y": nil}, []string{"cat conf plain", "put conf dirty"}, "other\nnow\n"},
		{nil, []string{all, "put conf/x dirty", "put conf/local dirty"}, "x\ny\nmine\no\np\nnow\n"},
		{map[string]*File{"plain": nil, "plain/a": f("a"), "plain/b/c": f("c")}, []string{"cat plain/a plain/b/c conf/x conf/local", "put plain/b/made output"}, "a\nc\nx\nmine\n"},
		{map[string]*File{"conf": f("file"), "conf/x": nil, "conf/y": nil}, []string{"cat conf plain", "rm conf", "mkdir conf", "put conf/x junk"}, "file\nnow\n"},
		{map[string]*File{"conf": f("file"), "conf/x": nil, "conf/y": nil, "plain": nil}, []string{"cat conf"}, "file\n"},
		{map[string]*File{"plain": nil, "plain/a": f("a")}, []string{"cat plain/a plain/b/made conf/x"}, "a\noutput\nx\n"},
		{map[string]*File{"conf/x": nil}, []string{"gone conf/x", "cat conf/y plain"}, "y\nnow\n"},
		{nil, []string{all}, "x\ny\nmine\no\np\nnow\n"},
		{map[string]*File{"conf": f("file"), "conf/x": nil, "conf/y": nil}, []string{"cat conf"}, "file\n"},
	} {
		if err := b.Apply(step.overlay); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if r := run(t, b, step.do...); !r.Passed || r.Output != step.want {
			t.Fatalf("step %d: got %+v, want %q", i, r, step.want)
		}
	}
	if dropped, err := b.DropOutput(); err != nil || !dropped {
		t.Fatalf("%v %v", dropped, err)
	}
	if r := run(t, b, "gone conf/dist", "cat conf/x conf/local"); !r.Passed || r.Output != "x\nmine\n" {
		t.Errorf("%+v", r)
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// Where Conf and conf are the same name, a version has to get the one that it had.
func TestApplySpellsNames(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "local\n", "Conf/sub/x", "x\n", "Conf/sub/local", "mine\n", "Conf/y", "y\n", "README", "new\n", "Only/local", "mine\n")
	gittest.Commit(t, d)
	b := box(t, d)
	names := func() string {
		var out []string
		filepath.WalkDir(b.Dir, func(p string, d fs.DirEntry, err error) error {
			if data, err := os.ReadFile(p); err == nil {
				rel, _ := filepath.Rel(b.Dir, p)
				out = append(out, filepath.ToSlash(rel)+"="+strings.TrimSpace(string(data)))
			}
			return nil
		})
		return strings.Join(out, " ")
	}
	if !b.anyCase {
		if b.Clash("README", "Readme") || !b.Clash("Conf", "Conf/x") || b.Clash("Conf", "conf2/x") {
			t.Error("here these are different files")
		}
		return
	}
	if !b.Clash("README", "Readme") || !b.Clash("conf", "Conf/x") || b.Clash("conf", "conf2/x") {
		t.Error("here these are the same file")
	}
	start := names()
	f := func(s string) *File { return &File{Data: []byte(s + "\n"), Mode: 0o644} }
	for i, step := range []struct {
		overlay map[string]*File
		has     []string
	}{
		{map[string]*File{"Readme": f("old"), "README": nil}, []string{"Readme=old"}},
		{map[string]*File{"conf/Sub/x": f("x"), "Conf/sub/x": nil, "conf/y": f("y"), "Conf/y": nil}, []string{"conf/Sub/x=x", "conf/Sub/local=mine", "conf/y=y"}},
		{nil, nil},
		{map[string]*File{"conf": f("file"), "Conf/sub/x": nil, "Conf/y": nil, "only": f("file")}, []string{"conf=file", "only=file"}},
		{map[string]*File{"conf": f("file"), "Conf/sub/x": nil, "Conf/y": nil}, []string{"conf=file", "Only/local=mine"}},
		{nil, nil},
	} {
		for p := range step.overlay {
			if now, err := b.Read(p); err != nil || (now == nil) != (step.overlay[p] != nil) {
				t.Errorf("step %d: %s is %+v in the project, %v", i, p, now, err)
			}
		}
		for range 2 { // the second time, only what the command changed is put back
			if err := b.Apply(step.overlay); err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			got := names()
			for _, p := range step.has {
				if !strings.Contains(" "+got+" ", " "+p+" ") {
					t.Errorf("step %d: no %s in %s", i, p, got)
				}
			}
			if step.overlay == nil && got != start {
				t.Errorf("step %d: got %s, want %s", i, got, start)
			}
			for _, p := range []string{"Conf/sub/local", "conf/Sub/local"} {
				if _, err := os.Stat(filepath.Join(b.Dir, p)); err == nil {
					gittest.Write(t, b.Dir, p, "dirty\n")
				}
			}
		}
	}
}

// A link to a directory hides nothing: what is behind it does not belong to the project.
func TestReadStopsAtLinks(t *testing.T) {
	d, out := t.TempDir(), t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, out, "x", "outside\n", "sub/y", "outside\n")
	gittest.Write(t, d, ".gitignore", "ignored*\n", "file", "1\n", "ignored-file", "1\n")
	if err := fsx.Link(out, filepath.Join(d, "ignored")); err != nil {
		t.Fatal(err)
	}
	b := box(t, d)
	for _, p := range []string{"ignored/x", "ignored/sub/y", "ignored-file/x", "file/x", "file/sub/y"} {
		if f, err := b.Read(p); f != nil || err != nil {
			t.Errorf("%s: %+v %v", p, f, err)
		}
		top, _, _ := strings.Cut(p, "/")
		if got := b.Fixed(p); top != "file" && got != top || top == "file" && got != "" {
			t.Errorf("Fixed(%q) is %q: only what Git ignores has to stay", p, got)
		}
		if got := b.Fixed(top); got != "" {
			t.Errorf("Fixed(%q) is %q, but it can be replaced", top, got)
		}
	}
}

func TestOneRunCannotAffectTheNext(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "1\n", "b", "1\n", "c", "1\n", "d", "1\n")
	b := box(t, d)
	ov := map[string]*File{"b": {Data: []byte("2\n"), Mode: 0o644}}
	if err := b.Apply(ov); err != nil {
		t.Fatal(err)
	}
	run(t, b, "put a x", "put b x", "rm c", "start d") // the last one is still writing at the end
	if err := b.Apply(ov); err != nil {
		t.Fatal(err)
	}
	if got := run(t, b, "cat a b c d").Output; got != "1\n2\n1\n1\n" {
		t.Fatalf("got %q", got)
	}
}

func TestNoticesAChangeInTheSameInstant(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "1\n", "b", "1\n")
	b := box(t, d)
	ov := map[string]*File{"b": {Data: []byte("2\n"), Mode: 0o644}}
	apply := func() {
		t.Helper()
		if err := b.Apply(ov); err != nil {
			t.Fatal(err)
		}
	}
	apply()
	run(t, b, "put a longer")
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
	if got := run(t, b, "cat a b").Output; got != "1\n2\n" {
		t.Fatalf("got %q", got)
	}
}

// A relative link does not lead to the same place from the copy if that is outside the project.
func TestLinksOutOfTheProject(t *testing.T) {
	top, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(top, "code", "app")
	gittest.Write(t, top, "far", "far\n", "code/near/new", "new\n", "code/near/old", "old\n", "code/app/in", "original\n", "code/app/.gitignore", "ignored\n")
	near := filepath.Join("..", "near", "new")
	if !symlink(t, near, filepath.Join(d, "near")) {
		t.Skip("needs the privilege to make links")
	}
	symlink(t, filepath.Join("..", "..", "..", "far"), filepath.Join(d, "sub", "far"))
	symlink(t, near, filepath.Join(d, "ignored"))
	symlink(t, filepath.Join("..", "in"), filepath.Join(d, "sub", "in"))
	symlink(t, filepath.Join(d, "in"), filepath.Join(d, "absolute"))
	gittest.Git(t, d, "init", "-q")
	b := box(t, d)
	in := &File{Data: []byte("swapped\n"), Mode: 0o644}
	link := func(target string) *File { return &File{Data: []byte(target), Mode: fs.ModeSymlink} }
	const cat = "cat near sub/far ignored sub/in absolute"
	for i, step := range []struct {
		overlay map[string]*File
		want    string
	}{
		{map[string]*File{"in": in}, "new\nfar\nnew\nswapped\nswapped\n"},
		{map[string]*File{"in": in, "near": link(filepath.Join("..", "near", "old"))}, "old\nfar\nnew\nswapped\nswapped\n"},
		{map[string]*File{"near": link("in"), "absolute": link(near)}, "original\nfar\nnew\noriginal\nnew\n"},
		{nil, "new\nfar\nnew\noriginal\noriginal\n"},
	} {
		if err := b.Apply(step.overlay); err != nil {
			t.Fatal(err)
		}
		if r := run(t, b, cat, "rm near sub/far ignored absolute"); !r.Passed || r.Output != step.want { // which the next step has to repair
			t.Errorf("step %d: got %+v, want %q", i, r, step.want)
		}
	}
	for p, want := range map[string]string{"near": near, "absolute": filepath.Join(d, "in")} {
		if f, err := b.Read(p); err != nil || string(f.Data) != want {
			t.Errorf("%s leads to %q in the project, but got %+v %v", p, want, f, err)
		}
	}
}

func TestWorkspacesLoadTheCopy(t *testing.T) {
	parent := t.TempDir()
	d := filepath.Join(parent, "app")
	gittest.Write(t, parent, "app/.gitignore", "node_modules\n", "app/packages/lib/i", "original\n", "app/node_modules/dep/i", "dep\n", "app2/i", "neighbour\n")
	gittest.Git(t, d, "init", "-q")
	link := func(target, name string) { // the way npm does it
		t.Helper()
		at := filepath.Join(d, "node_modules", filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(at), 0o755)
		var err error
		if runtime.GOOS == "windows" {
			err = fsx.Link(filepath.Join(parent, target), at)
		} else if target, err = filepath.Rel(filepath.Dir(at), filepath.Join(parent, target)); err == nil {
			err = os.Symlink(target, at)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	link("app/packages/lib", "@org/lib")
	link("app2", "neighbour")
	b := box(t, d)
	b.Apply(map[string]*File{"packages/lib/i": {Data: []byte("swapped\n"), Mode: 0o644}})
	if got := run(t, b, "cat node_modules/@org/lib/i node_modules/dep/i node_modules/neighbour/i").Output; got != "swapped\ndep\nneighbour\n" {
		t.Fatalf("got %q", got)
	}
}

func TestEditablePythonInstall(t *testing.T) {
	name, program := "python3", "bin/python"
	if runtime.GOOS == "windows" {
		name, program = "python", "Scripts/python.exe"
	}
	if exec.Command(name, "--version").Run() != nil { // Windows has one that only opens the store
		t.Skip("needs " + name)
	}
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", ".venv\n", "src/mypkg/__init__.py", "V = \"original\"\n", "other/flat/__init__.py", "V = \"original\"\n")
	if out, err := exec.Command(name, "-m", "venv", "--without-pip", filepath.Join(d, ".venv")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	sp := state.SitePackages(filepath.Join(d, ".venv"))
	if len(sp) != 1 {
		t.Fatalf("got %q", sp)
	}
	gittest.Write(t, sp[0], "__editable__.mypkg.pth", filepath.Join(d, "src")+"\n",
		"__editable___flat_finder.py", "MAPPING = {'flat': '"+strings.ReplaceAll(filepath.Join(d, "other", "flat"), `\`, `\\`)+"'}\n")
	b := box(t, d)
	b.Apply(map[string]*File{
		"src/mypkg/__init__.py":  {Data: []byte("V = 'swapped'\n"), Mode: 0o644},
		"other/flat/__init__.py": {Data: []byte("V = 'swapped'\n"), Mode: 0o644},
	})
	python := Command{Args: []string{filepath.Join(d, ".venv", program), "-c", "import os; os.chdir('/'); import mypkg, flat; print(mypkg.V, flat.V)"}}
	r, err := b.Run(context.Background(), python, ".", os.Environ(), 10*time.Second)
	if err != nil || strings.TrimSpace(r.Output) != "swapped swapped" {
		t.Fatalf("got %+v %v", r, err)
	}
}

func TestRunStopsEverythingItStarted(t *testing.T) {
	d, log := t.TempDir(), t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "1\n")
	b := box(t, d)
	one, two := filepath.Join(log, "one"), filepath.Join(log, "two")
	stopped := func(files ...string) {
		t.Helper()
		time.Sleep(50 * time.Millisecond) // a write that had already begun can still arrive
		var before []int64
		for _, f := range files {
			before = append(before, size(f))
		}
		time.Sleep(200 * time.Millisecond)
		for i, f := range files {
			if before[i] == 0 || size(f) != before[i] {
				t.Fatalf("%s: %d bytes, then %d: it did not start, or it is still running", filepath.Base(f), before[i], size(f))
			}
		}
	}
	start := time.Now()
	r, err := b.Run(context.Background(), steps("start "+one, "beat "+two), ".", os.Environ(), 2*time.Second)
	if err != nil || !r.TimedOut || r.Passed {
		t.Fatalf("%+v %v", r, err)
	}
	stopped(one, two)
	r = run(t, b, "start "+one, "cat a")
	if !r.Passed || r.Output != "1\n" || time.Since(start) > 8*time.Second {
		t.Fatalf("%+v after %s", r, time.Since(start))
	}
	stopped(one)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	had := size(two)
	go func() {
		for size(two) == had {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	if _, err := b.Run(ctx, steps("beat "+two), ".", os.Environ(), time.Minute); err == nil {
		t.Fatal("expected cancellation")
	}
	stopped(two)
}

func TestMoveRoot(t *testing.T) {
	from, to := "/a/app", "/T"
	cases := map[string]string{
		"/a/app":                       "/T",
		"/a/app/bin:/usr/bin:/a/app/x": "/T/bin:/usr/bin:/T/x",
		"/a/app2:/a/app":               "/a/app2:/T",
		"/x/a/app":                     "/x/a/app",
		"--root=/a/app/src":            "--root=/T/src",
		"file:///a/app/x":              "file:///a/app/x",
		"":                             "",
	}
	if runtime.GOOS == "windows" {
		from, to = `C:\Dev\app`, `D:\T\app`
		cases = map[string]string{
			`C:\Dev\app`:                           `D:\T\app`,
			`c:\dev\APP\src`:                       `D:\T\app\src`,
			`C:/Dev/app/src`:                       `D:/T/app/src`,
			`{"dir":"C:\\Dev\\app\\src"}`:          `{"dir":"D:\\T\\app\\src"}`,
			`C:\Dev\app\bin;C:\Windows;C:\Dev\app`: `D:\T\app\bin;C:\Windows;D:\T\app`,
			`C:\Dev\app2;C:\Dev\app`:               `C:\Dev\app2;D:\T\app`,
			`--root=C:\Dev\app`:                    `--root=D:\T\app`,
			`file:///C:/Dev/app`:                   `file:///C:/Dev/app`,
			`C:\Dev`:                               `C:\Dev`,
		}
	}
	move := mover(from, to)
	for in, want := range cases {
		if got := move(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestEnviron(t *testing.T) {
	sep := string(os.PathListSeparator)
	root, copy := filepath.FromSlash("/a/app"), filepath.FromSlash("/T")
	python := "PYTHONPATH"
	if runtime.GOOS == "windows" {
		root, copy, python = `C:`+root, `C:`+copy, "PythonPath" // letter case does not matter there
	}
	b := &Box{Root: root, Dir: copy, pyPath: []string{filepath.Join(copy, "src")}}
	got := b.environ([]string{"PWD=" + root, "X=" + filepath.Join(root, "x"), python + "=" + filepath.Join(root, "lib")}, copy)
	want := []string{"X=" + filepath.Join(copy, "x"), "PYTHONPATH=" + filepath.Join(copy, "src") + sep + filepath.Join(copy, "lib"),
		"PWD=" + copy, "PYTHONDONTWRITEBYTECODE=1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestLookPath(t *testing.T) {
	d := t.TempDir()
	gittest.Write(t, d, "one/other", "", "two/tool", "", "wd/local", "", "wd/bin/rel", "")
	ext, path := "", "PATH="
	if runtime.GOOS == "windows" {
		gittest.Write(t, d, "two/tool.cmd", "", "wd/local.bat", "", "wd/bin/rel.exe", "")
		path = "Path="
	}
	for _, p := range []string{"two/tool", "wd/local", "wd/bin/rel"} {
		os.Chmod(filepath.Join(d, p), 0o755)
	}
	at := func(p, e string) string {
		if runtime.GOOS == "windows" {
			ext = e
		}
		return filepath.Join(d, filepath.FromSlash(p)) + ext
	}
	env := []string{"A=b", path + strings.Join([]string{filepath.Join(d, "one"), filepath.Join(d, "two"), "bin"}, string(os.PathListSeparator))}
	for name, want := range map[string]string{"tool": at("two/tool", ".cmd"), "rel": at("wd/bin/rel", ".exe"), "missing": "missing", "other": "other"} {
		if got := lookPath(name, env, filepath.Join(d, "wd")); !strings.EqualFold(got, want) {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
	want := "./local"
	if runtime.GOOS == "windows" {
		want = at("wd/local", ".bat")
	}
	if got := lookPath("./local", env, filepath.Join(d, "wd")); !strings.EqualFold(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// npm and most other tools are batch files on Windows. cmd reads their
// arguments, and must neither change them nor run what is in them.
func TestArgumentsArriveUnchanged(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script, text := "my tools/show", "#!/bin/sh\nexec '"+self+"' args \"$@\"\n"
	if runtime.GOOS == "windows" {
		script, text = "my tools/show.cmd", "@\""+self+"\" args %*\r\n"
	}
	gittest.Write(t, d, script, text)
	os.Chmod(filepath.Join(d, script), 0o755)
	b := box(t, d)
	args := []string{"plain", "a b", "", "a|b", "x&echo.INJECTED", "50%", "%OS%", `say "hi"`, "a^b", "(x)", "!x!", "a;b,c=d", `C:\dir\`, `C:\my dir\`, "é"}
	env := append(os.Environ(), "PATH="+filepath.Join(b.Dir, "my tools")+string(os.PathListSeparator)+os.Getenv("PATH"))
	show := func(args ...string) string {
		r, err := b.Run(context.Background(), Command{Args: append([]string{"show"}, args...)}, ".", env, 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return r.Output
	}
	if got, want := show(args...), fmt.Sprintf("%q", args); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// Programs on Windows do not agree on how to read a single quote, but it must not let anything run.
	if got := show(`"&echo.INJECTED`, "last"); strings.Contains(got, "\n") || !strings.HasPrefix(got, `["\"&echo.INJECTED`) {
		t.Errorf("got %s", got)
	}
}
