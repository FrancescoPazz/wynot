package sandbox

import (
	"context"
	"errors"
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
)

// Here the copy has its own installed packages and large directories.
func TestInstalledPackagesAreCopied(t *testing.T) {
	parent, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(parent, "app")
	gittest.Write(t, parent, "shared/s", "outside\n")
	gittest.Write(t, d, ".gitignore", "node_modules\n.venv\nuploads\n", "packages/web/a", "1\n",
		"node_modules/pkg/i.js", "pkg\n", "node_modules/@org/lib/i.js", "lib\n", "node_modules/.prisma/client/i.js", "made\n", "node_modules/.cache/c", "c\n",
		"node_modules/.pnpm/foo@1/node_modules/foo/i.js", "foo\n", "node_modules/.pnpm/bar@1/node_modules/bar/i.js", "bar\n",
		".venv/lib/x.py", "x\n", ".venv/pyvenv.cfg", "", "scripts/run", "#!"+d+"/run\n", "uploads/big", "", "uploads/deep/u", "u\n")
	os.Truncate(filepath.Join(d, "uploads/big"), maxCopyBytes+1)
	if !symlink(t, ".pnpm/foo@1/node_modules/foo", filepath.Join(d, "node_modules/foo")) {
		t.Skip("cannot make links here")
	}
	symlink(t, "../../bar@1/node_modules/bar", filepath.Join(d, "node_modules/.pnpm/foo@1/node_modules/bar"))
	symlink(t, "../../../node_modules/.pnpm/foo@1/node_modules/foo", filepath.Join(d, "packages/web/node_modules/foo"))
	symlink(t, filepath.Join(d, "scripts"), filepath.Join(d, ".venv/bin")) // its scripts are adapted, but not the project's own
	symlink(t, "../../shared/s", filepath.Join(d, "uploads/out"))
	symlink(t, filepath.Join(d, "uploads/deep/u"), filepath.Join(d, "uploads/in"))
	gittest.Git(t, d, "init", "-q")
	before := everything(t, d)
	b := box(t, d)
	r := run(t, b, "gone node_modules/.cache", "cat node_modules/pkg/i.js node_modules/@org/lib/i.js node_modules/.prisma/client/i.js node_modules/foo/i.js",
		"cat node_modules/.pnpm/foo@1/node_modules/bar/i.js .venv/lib/x.py uploads/deep/u uploads/in uploads/out")
	if want := "pkg\nlib\nmade\nfoo\nbar\nx\nu\nu\noutside\n"; !r.Passed || r.Output != want {
		t.Fatalf("%+v", r)
	}
	r = run(t, b, "put node_modules/pkg/i.js 1", "put node_modules/@org/lib/new.js 2", "put node_modules/.prisma/client/i.js 3", "put node_modules/foo/i.js 4",
		"put node_modules/.pnpm/foo@1/node_modules/bar/i.js 5", "put .venv/lib/x.py 6", "put uploads/in 7", "rm uploads/big uploads/out",
		"cat node_modules/pkg/i.js packages/web/node_modules/foo/i.js uploads/deep/u")
	if want := "1\n4\n7\n"; !r.Passed || r.Output != want {
		t.Fatalf("%+v", r)
	}
	if got := b.Changed(); len(got) > 0 {
		t.Errorf("nothing in the project has changed, but got %q", got)
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// If a command installs something, the next run has to start with what was there before.
func TestOneRunCannotChangeThePackagesOfTheNext(t *testing.T) {
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n.venv\nuploads\n", "packages/web/a", "a\n",
		"node_modules/.package-lock.json", "l\n", "node_modules/.bin/tool", "t\n", "node_modules/pkg/i.js", "p\n", "node_modules/@org/lib/i.js", "o\n", "node_modules/.pnpm/foo@1/i.js", "f\n",
		".venv/pyvenv.cfg", "", ".venv/bin/pip", "#!"+d+"/.venv/bin/python\n", ".venv/lib/x.py", "x\n", "uploads/big", "", "uploads/u", "u\n")
	os.Truncate(filepath.Join(d, "uploads/big"), maxCopyBytes+1)
	if !symlink(t, ".pnpm/foo@1", filepath.Join(d, "node_modules/foo")) {
		t.Skip("cannot make links here")
	}
	symlink(t, filepath.Join(d, "uploads/u"), filepath.Join(d, "uploads/in"))
	before := everything(t, d)
	b := box(t, d)
	if err := b.Apply(nil); err != nil {
		t.Fatal(err)
	}
	const all = "cat node_modules/.package-lock.json node_modules/.bin/tool node_modules/pkg/i.js node_modules/@org/lib/i.js node_modules/foo/i.js .venv/bin/pip .venv/lib/x.py uploads/u uploads/in"
	want := "l\nt\np\no\nf\n#!" + b.Dir + "/.venv/bin/python\nx\nu\nu\n"
	for i, change := range [][]string{
		{"put node_modules/pkg/i.js 2", "put node_modules/pkg/new.js 2", "put node_modules/.package-lock.json 2"},
		{"rm node_modules/@org node_modules/foo", "put node_modules/.pnpm/foo@1/i.js 2"},
		{"rm node_modules .venv"},
		{"put .venv/lib/new.py 2"},
		{"put .venv/lib/x.py 2"}, // the same size
		{"rm .venv/lib/x.py", "put .venv/bin/pip 2"},
		{"rm uploads/in", "put uploads/in 2", "put uploads/u 2"},
	} {
		if r := run(t, b, append([]string{all}, change...)...); !r.Passed || r.Output != want {
			t.Fatalf("before change %d: %+v", i, r)
		}
		if err := b.Apply(nil); err != nil {
			t.Fatal(err)
		}
		if r := run(t, b, all, "gone node_modules/pkg/new.js", "gone .venv/lib/new.py"); !r.Passed || r.Output != want {
			t.Fatalf("after change %d: %+v", i, r)
		}
	}

	// This is not a change, and making everything again takes time.
	run(t, b, "put node_modules/.package-lock.json l", "put node_modules/pkg/i.js p", "rm node_modules/.bin/tool", "put node_modules/.bin/tool t", "rm node_modules/pkg/i.js", "put node_modules/pkg/i.js p")
	for _, p := range []string{"node_modules/.vite/deps/x.js", "node_modules/.cache/x", "node_modules/pkg/__pycache__/x.pyc"} {
		gittest.Write(t, b.Dir, p, "made by a run\n")
	}
	if err := b.Apply(nil); err != nil {
		t.Fatal(err)
	}
	if r := run(t, b, "cat node_modules/.vite/deps/x.js node_modules/.cache/x node_modules/pkg/__pycache__/x.pyc"); !r.Passed {
		t.Errorf("the packages were copied again for no reason: %+v", r)
	}
	if got := b.Changed(); len(got) > 0 {
		t.Errorf("nothing in the project has changed, but got %q", got)
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// Scripts such as pip name the Python of the environment they were installed in.
func TestVirtualEnvironmentsUseTheirOwnPython(t *testing.T) {
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", ".venv\n", "a", "1\n")
	venv := filepath.Join(d, ".venv")
	python, bin := "python3", "bin"
	if runtime.GOOS == "windows" {
		python, bin = "python", "Scripts"
	}
	if out, err := exec.Command(python, "-m", "venv", "--without-pip", venv).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	const where = "import sys; print(sys.prefix)"
	commands := []Command{
		{Args: []string{filepath.Join(venv, bin, "python"), "-c", where}},
		{Args: []string{"sh", "-c", ". .venv/" + bin + "/activate && python -c '" + where + "'"}},
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(venv, "bin/where"), []byte("#!"+venv+"/bin/python\n"+where+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		commands = append(commands, Command{Args: []string{filepath.Join(venv, "bin/where")}}, Command{Args: []string{"sh", "-c", ". .venv/bin/activate && where"}})
	}
	before := everything(t, d)
	b := box(t, d)
	for _, c := range commands {
		r, err := b.Run(context.Background(), c, ".", os.Environ(), 10*time.Second)
		if err != nil || !r.Passed {
			t.Fatalf("%+v %v", r, err)
		}
		for line := range strings.Lines(r.Output) {
			if want := filepath.Join(b.Dir, ".venv"); strings.TrimSpace(line) != want {
				t.Errorf("%q: got %q, want %q", c.Args, line, want)
			}
		}
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

// The programs that uv makes on Windows, such as pytest.exe, have the path of Python in them:
// in the middle, or, if uv is older, at the end. Its length must not change.
func TestProgramsOfUvUseThePythonOfTheCopy(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("elsewhere, uv makes scripts")
	}
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	bin := filepath.Join(d, `.venv\Scripts`)
	program := func(python string) string {
		return "MZ\x00\x01\x00" + python + "PK\x03\x04__main__.py#!" + python + "\n# -*- coding: utf-8 -*-\n\x00\x00" + python + "g\x00\x00\x00UVSC"
	}
	const outside = `C:\Program Files\Python\python.exe`
	gittest.Write(t, d, ".gitignore", ".venv\n", "a", "1\n", ".venv/pyvenv.cfg", "", ".venv/Scripts/python.exe", "p\n",
		".venv/Scripts/tool.exe", program(bin+`\python.exe`),
		".venv/Scripts/window.exe", program(strings.ToLower(bin)+`\pythonw.exe`),
		".venv/Scripts/other.exe", program(outside))
	before := everything(t, d)
	b := box(t, d)
	for name, python := range map[string]string{"tool": "python.exe", "window": "pythonw.exe"} {
		was, _ := os.ReadFile(filepath.Join(bin, name+".exe"))
		now, err := os.ReadFile(filepath.Join(b.Dir, ".venv/Scripts", name+".exe"))
		if err != nil || len(now) != len(was) {
			t.Fatalf("%s: %d bytes, not %d, %v", name, len(now), len(was), err)
		}
		size := len(bin) + 1 + len(python)
		for _, at := range []int{5, len(now) - 8 - size} {
			// uv takes a path that is not absolute as one next to the program.
			got := string(now[at : at+size])
			if filepath.IsAbs(got) || filepath.Clean(got) != python {
				t.Errorf("%s uses %q", name, got)
			}
			copy(now[at:], was[at:at+size])
		}
		if string(now) != string(was) {
			t.Errorf("%s: something else has changed: %q", name, now)
		}
	}
	if other, _ := os.ReadFile(filepath.Join(b.Dir, ".venv/Scripts/other.exe")); string(other) != program(outside) {
		t.Errorf("%q", other)
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}

func TestLinksWhatCannotBeCopied(t *testing.T) {
	linked := func(b *Box) bool {
		t.Helper()
		if r := run(t, b, "cat node_modules/pkg/i.js"); r.Output != "p\n" {
			t.Fatalf("%+v", r)
		}
		pkg := filepath.Join(b.Dir, "node_modules/pkg")
		fi, err := os.Lstat(pkg)
		if err != nil {
			t.Fatal(err)
		}
		return fsx.IsLink(pkg, fi.Mode())
	}
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n", "a", "1\n", "node_modules/pkg/i.js", "p\n", "node_modules/pkg/j.js", "p\n")
	if linked(box(t, d)) {
		t.Error("two files can be copied")
	}
	defer func(n int) { maxCloneFiles = n }(maxCloneFiles)
	maxCloneFiles = 1
	if !linked(box(t, d)) {
		t.Error("these are too many files to copy")
	}
	maxCloneFiles = 2
	os.Chmod(filepath.Join(d, "node_modules/pkg/j.js"), 0)
	if _, err := os.ReadFile(filepath.Join(d, "node_modules/pkg/j.js")); err != nil && !linked(box(t, d)) {
		t.Error("a file that cannot be read cannot be copied")
	}
	os.Chmod(filepath.Join(d, "node_modules/pkg/j.js"), 0o644)
	if fsx.Clone(filepath.Join(d, "a"), filepath.Join(d, "b")) == nil {
		return // neither the size nor the time matters
	}
	defer func(n int64, d time.Duration) { maxCloneBytes, maxCloneTime = n, d }(maxCloneBytes, maxCloneTime)
	maxCloneBytes = 3
	if !linked(box(t, d)) {
		t.Error("this is too much data to copy")
	}
	maxCloneBytes, maxCloneTime = 4, -1 // not 0: a clock can stand still for a moment
	if !linked(box(t, d)) {
		t.Error("this takes too long")
	}
}

// npm does not trust its own list of packages if a directory is newer than that.
func TestCopiesKeepTheirTimes(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n", "a", "1\n", "node_modules/pkg/lib/i.js", "p\n")
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	if fsx.Clone(filepath.Join(d, "a"), filepath.Join(d, "b")) == nil {
		t.Skip("cloned directories are new, so npm looks at the packages themselves")
	}
	paths := []string{"node_modules/pkg/lib/i.js", "node_modules/pkg/lib", "node_modules/pkg"}
	for _, p := range paths {
		if err := os.Chtimes(filepath.Join(d, p), at, at); err != nil {
			t.Fatal(err)
		}
	}
	b := box(t, d)
	for _, p := range paths {
		if fi, err := os.Lstat(filepath.Join(b.Dir, p)); err != nil || !fi.ModTime().Equal(at) {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
}

// Ctrl-C does not wait for all packages, and leaves nothing behind.
func TestStopsCopying(t *testing.T) {
	d, tmp := t.TempDir(), t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\n", "a", "1\n", "node_modules/pkg/i.js", "p\n")
	r := repo(t, d)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp) // on Windows
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New(ctx, r); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if (&Box{Root: d, Dir: tmp, ctx: ctx}).copyTrees([]link{{from: filepath.Join(d, "node_modules"), to: filepath.Join(tmp, "copy")}})[0] {
		t.Error("it went on")
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) > 0 {
		t.Errorf("%v are left, %v", left, err)
	}
}

// Too much data in one place is no reason to leave the packages in another without a copy.
func TestCopiesTheSmallOnesFirst(t *testing.T) {
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "node_modules\ndata\n.venv\n", "a", "1\n", "data/big", "", "data/1", "1\n", "data/2", "2\n", "data/3", "3\n",
		"node_modules/pkg/i.js", "p\n", "node_modules/pkg/__pycache__/x", "x\n", "web/node_modules/pkg/i.js", "w\n", "web/a", "a\n", ".venv/lib/x.py", "x\n")
	os.Truncate(filepath.Join(d, "data/big"), maxCopyBytes+1)
	defer func(n int) { maxCloneFiles = n }(maxCloneFiles)
	maxCloneFiles = 6
	b := box(t, d)
	const all = "cat node_modules/pkg/i.js web/node_modules/pkg/i.js .venv/lib/x.py data/1"
	r := run(t, b, all, "put node_modules/pkg/i.js 2", "put web/node_modules/pkg/i.js 2", "put .venv/lib/x.py 2")
	if got := b.Changed(); !r.Passed || len(got) > 0 {
		t.Fatalf("%q changed: %+v", got, r)
	}
	if err := b.Apply(nil); err != nil {
		t.Fatal(err)
	}
	if r := run(t, b, all, "put data/1 2"); !r.Passed || r.Output != "p\nw\nx\n1\n" {
		t.Fatalf("%+v", r)
	}
	if got := b.Changed(); !slices.Equal(got, []string{"data/1"}) {
		t.Fatalf("got %q: this one should be a link, and noticed", got)
	}
}

// On Windows, the programs of a virtual environment have the path of its Python in them.
func TestLaunchersUseThePythonOfTheCopy(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only there")
	}
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	launcher := func(root string) string {
		return "MZ\x00stub #!not this\x00" + `#!"` + root + `\.venv\Scripts\python.exe" -E` + "\r\nPK\x03\x04 " + d + `\.venv` + "\x00"
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", ".venv\n", "a", "1\n", ".venv/pyvenv.cfg", "", ".venv/Scripts/pip.exe", launcher(d), ".venv/Scripts/python.exe", "MZ\x00 #! "+d+" \x00", ".venv/Scripts/activate.bat", "set VIRTUAL_ENV="+d+`\.venv`)
	before := everything(t, d)
	b := box(t, d)
	for p, want := range map[string]string{"pip.exe": launcher(b.Dir), "python.exe": "MZ\x00 #! " + d + " \x00", "activate.bat": "set VIRTUAL_ENV=" + b.Dir + `\.venv`} {
		if got, err := os.ReadFile(filepath.Join(b.Dir, ".venv/Scripts", p)); err != nil || string(got) != want {
			t.Errorf("%s: got %q, want %q (%v)", p, got, want, err)
		}
	}
	if after := everything(t, d); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
}
