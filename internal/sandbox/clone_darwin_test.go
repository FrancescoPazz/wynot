package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	symlink(t, ".pnpm/foo@1/node_modules/foo", filepath.Join(d, "node_modules/foo"))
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

// Scripts such as pip name the Python of the environment they were installed in.
func TestVirtualEnvironmentsUseTheirOwnPython(t *testing.T) {
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", ".venv\n", "a", "1\n")
	venv := filepath.Join(d, ".venv")
	if out, err := exec.Command("python3", "-m", "venv", "--without-pip", venv).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	const where = "import sys; print(sys.prefix)"
	if err := os.WriteFile(filepath.Join(venv, "bin/where"), []byte("#!"+venv+"/bin/python\n"+where+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := everything(t, d)
	b := box(t, d)
	for _, c := range []Command{
		{Args: []string{filepath.Join(venv, "bin/where")}},
		{Args: []string{"sh", "-c", ". .venv/bin/activate && where && python -c '" + where + "'"}},
	} {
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

func TestLinksWhatCannotBeCopied(t *testing.T) {
	linked := func(b *Box) bool {
		t.Helper()
		if r := run(t, b, "cat node_modules/pkg/i.js"); r.Output != "p\n" {
			t.Fatalf("%+v", r)
		}
		fi, err := os.Lstat(filepath.Join(b.Dir, "node_modules/pkg"))
		if err != nil {
			t.Fatal(err)
		}
		return fsx.IsLink("", fi.Mode())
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
	if !linked(box(t, d)) {
		t.Error("a file that cannot be read cannot be copied")
	}
}
