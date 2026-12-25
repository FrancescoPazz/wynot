package gitx

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gittest"
)

func open(t *testing.T, dir string) *Repo {
	t.Helper()
	r, err := Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Open(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return r
}

func snap(t *testing.T, r *Repo) string {
	t.Helper()
	s, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func paths(c []Change) string {
	var p []string
	for _, x := range c {
		p = append(p, x.Path)
	}
	slices.Sort(p)
	return strings.Join(p, " ")
}

// fingerprint covers everything in .git that a user could notice changing.
func fingerprint(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(filepath.Join(dir, ".git"), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		fmt.Fprintf(&out, "%s %x\n", p, sha256.Sum256(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String() + gittest.Git(t, dir, "stash", "list") + gittest.Git(t, dir, "status", "--porcelain")
}

func TestSnapshotNeverTouchesTheUsersGit(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "a\n", "b", "b\n")
	gittest.Commit(t, d)
	gittest.Write(t, d, "c", "c\n", "a", "aa\n")
	gittest.Git(t, d, "add", "a")
	gittest.Write(t, d, "a", "aaa\n")
	gittest.Remove(t, d, "b")
	before := fingerprint(t, d)
	r := open(t, d)
	first := snap(t, r)
	gittest.Write(t, d, "z", "z\n")
	second := snap(t, r)
	gittest.Remove(t, d, "z")
	if after := fingerprint(t, d); after != before {
		t.Fatalf(".git changed:\n%s\n---\n%s", before, after)
	}
	c, err := r.Diff("HEAD", first)
	if err != nil || paths(c) != "a b c" {
		t.Fatalf("%v %v", paths(c), err)
	}
	c, _ = r.Diff(first, second)
	if paths(c) != "z" {
		t.Fatalf("got %v", paths(c))
	}
	b, err := r.Blobs([]string{c[0].NewSHA})
	if err != nil || string(b[c[0].NewSHA]) != "z\n" {
		t.Fatalf("%q %v", b, err)
	}
}

// Git compares times by the second, and has a way to notice what changes in the
// second in which it wrote its index. Working on a copy of the index must keep it.
func TestNoticesAChangeInTheSecondOfTheCommit(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	nextSecond := func() { // and a bit, because the clock of file systems can be some milliseconds late
		time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(1050 * time.Millisecond)))
	}
	nextSecond()
	gittest.Write(t, d, "a", "1\n")
	gittest.Commit(t, d)
	gittest.Write(t, d, "a", "2\n")
	nextSecond()
	r := open(t, d)
	if c, err := r.Diff("HEAD", snap(t, r)); err != nil || paths(c) != "a" {
		t.Fatalf("got %q %v", paths(c), err)
	}
}

func TestSecretsAndHugeFilesStayOut(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "a\n")
	gittest.Commit(t, d)
	gittest.Write(t, d, ".env", "TOKEN=x\n", "server.pem", "k\n", ".env.example", "ok\n", "credentials.json", "{}\n",
		"node_modules/x/i.js", "j\n", "huge", strings.Repeat("\x00", 6<<20))
	r := open(t, d)
	c, err := r.Diff("HEAD", snap(t, r))
	if err != nil || paths(c) != ".env.example" {
		t.Fatalf("got %q %v", paths(c), err)
	}
}

func TestWithoutGit(t *testing.T) {
	d := t.TempDir()
	gittest.Write(t, d, "package.json", "{}\n", "x.js", "1\n", "node_modules/a/i.js", "1\n", "src/y.js", "1\n", ".env", "S=1\n")
	r := open(t, filepath.Join(d, "src"))
	if r.IsGit {
		t.Fatal("should not be a git repo")
	}
	one := snap(t, r)
	gittest.Write(t, d, "x.js", "2\n", "src/z.js", "1\n")
	gittest.Remove(t, d, "src/y.js")
	c, err := r.Diff(one, snap(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(c); got != "src/z.js x.js" && got != "src/y.js src/z.js x.js" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
		t.Fatal("created a .git in the user's project")
	}
}

func TestEdgeCases(t *testing.T) {
	d := t.TempDir()
	name, want := `dir with space/ünï "q".txt`, `dir with space/ünï "q".txt link run`
	if runtime.GOOS == "windows" { // no quotes in names there, and nothing marks a file as executable
		name, want = "dir with space/ünï q.txt", "dir with space/ünï q.txt link"
	}
	link, run := filepath.Join(d, "link"), filepath.Join(d, "run")
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, name, "x\n", "run", "#!/bin/sh\n")
	os.Chmod(run, 0o755)
	if err := os.Symlink("a", link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		want = strings.TrimSuffix(want, " link") // links need a privilege there
	}
	gittest.Commit(t, d)
	r := open(t, filepath.Join(d, "dir with space"))
	base := snap(t, r)
	gittest.Write(t, d, name, "x\ny\n", "nested/n", "n\n")
	os.Remove(link)
	os.Symlink("b", link)
	os.Chmod(run, 0o644)
	gittest.Git(t, filepath.Join(d, "nested"), "init", "-q")
	c, err := r.Diff(base, snap(t, r))
	if err != nil || paths(c) != want {
		t.Fatalf("got %q %v, want %q", paths(c), err, want)
	}
}

func TestMergeConflictAndEmptyRepo(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q", "-b", "main")
	gittest.Write(t, d, "f", "new\n")
	r := open(t, d)
	snap(t, r) // no commits, no index
	gittest.Commit(t, d)
	gittest.Git(t, d, "checkout", "-qb", "o")
	gittest.Write(t, d, "f", "o\n")
	gittest.Commit(t, d)
	gittest.Git(t, d, "checkout", "-q", "main")
	gittest.Write(t, d, "f", "m\n")
	gittest.Commit(t, d)
	gittest.Command(d, "merge", "o").Run() // fails, as it should
	if s := gittest.Git(t, d, "status", "--porcelain"); s != "UU f\n" {
		t.Fatalf("expected a conflict, got %q", s)
	}
	snap(t, r) // conflicted index
}

func TestSweepKeepsWhatIsNeeded(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, "a", "a\n")
	gittest.Commit(t, d)
	gittest.Write(t, d, "s/k", "keep\n")
	r := open(t, d)
	keep := snap(t, r)
	gittest.Write(t, d, "s/k", "drop\n")
	drop := snap(t, r)
	c, _ := r.Diff(keep, drop)
	if err := r.Sweep([]string{keep}); err != nil {
		t.Fatal(err)
	}
	b, err := r.Blobs([]string{c[0].OldSHA, c[0].NewSHA})
	if err != nil {
		t.Fatal(err)
	}
	if string(b[c[0].OldSHA]) != "keep\n" || b[c[0].NewSHA] != nil {
		t.Fatalf("got %q", b)
	}
}

func TestWorktree(t *testing.T) {
	d := t.TempDir()
	gittest.Write(t, d, "m/a", "a\n")
	gittest.Git(t, filepath.Join(d, "m"), "init", "-q")
	gittest.Commit(t, filepath.Join(d, "m"))
	gittest.Git(t, filepath.Join(d, "m"), "worktree", "add", "-q", "../w")
	gittest.Write(t, d, "w/a", "b\n")
	r := open(t, filepath.Join(d, "w"))
	c, err := r.Diff("HEAD", snap(t, r))
	if err != nil || paths(c) != "a" {
		t.Fatalf("got %q %v", paths(c), err)
	}
}

func TestFindFollowsLinks(t *testing.T) {
	d, err := fsx.Real(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, via := filepath.Join(d, "real"), filepath.Join(d, "via")
	gittest.Write(t, real, "git/sub/f", "", "plain/package.json", "{}", "plain/sub/f", "")
	gittest.Git(t, filepath.Join(real, "git"), "init", "-q")
	if err := fsx.Link(real, via); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"git", "plain"} {
		r, err := Find(filepath.Join(via, name, "sub"))
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(real, name); r.Root != want || r.IsGit != (name == "git") {
			t.Errorf("got %+v, want %s", r, want)
		}
	}
}

func TestLongPaths(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	long := strings.Repeat("a long name for a directory/", 12) + "f" // Windows programs often stop at 260 characters
	gittest.Write(t, d, long, "x\n")
	r := open(t, d)
	snap(t, r)
	if files, err := r.Files(); err != nil || !slices.Equal(files, []string{long}) {
		t.Fatalf("got %q %v", files, err)
	}
}

func TestSecretNames(t *testing.T) {
	for p, want := range map[string]bool{
		".env": true, "a/.env.local": true, ".env.example": false, "x.pem": true, "src/env.ts": false,
		"environment.ts": false, "credentials.json": true, "key.go": false, ".envrc": true,
	} {
		if LooksSecret(p) != want {
			t.Errorf("LooksSecret(%q) = %v", p, !want)
		}
	}
}

func TestIgnoredListsEachThingOnce(t *testing.T) {
	d := t.TempDir()
	gittest.Git(t, d, "init", "-q")
	gittest.Write(t, d, ".gitignore", "dist\nvendor/*.tmp\n", ".venv/.gitignore", "*\n", ".venv/pyvenv.cfg", "", ".venv/bin/python", "",
		".venv/lib/x", "", "dist/a", "", "dist/b", "", "pkg/node_modules/a/i.js", "", "pkg/x", "", "vendor/kept", "", "vendor/y.tmp", "", ".env", "S=1\n")
	gittest.Git(t, d, "add", ".gitignore", "pkg/x", "vendor/kept")
	gittest.Git(t, d, "commit", "-qm", "1")
	r := open(t, d)
	snap(t, r)
	got, err := r.Ignored()
	if want := []string{".env", ".venv/", "dist/", "pkg/node_modules/", "vendor/y.tmp"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}
