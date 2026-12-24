package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func sh(t *testing.T, dir, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-ec", script)
	cmd.Dir = dir
	// The last three stop Git from tidying up .git in the background after a commit.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=maintenance.auto", "GIT_CONFIG_VALUE_0=false")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return string(out)
}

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
	return sh(t, dir, `find .git -type f -exec cksum {} + | sort; git stash list; git status --porcelain`)
}

func TestSnapshotNeverTouchesTheUsersGit(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo a>a; echo b>b; git add .; git commit -qm 1; echo c>c; echo aa>a; git add a; echo aaa>a; rm b`)
	before := fingerprint(t, d)
	r := open(t, d)
	first := snap(t, r)
	sh(t, d, `echo z>z`)
	second := snap(t, r)
	sh(t, d, `rm z`)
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

func TestSecretsAndHugeFilesStayOut(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo a>a; git add .; git commit -qm 1
		echo TOKEN=x>.env; echo k>server.pem; echo ok>.env.example; echo '{}'>credentials.json
		mkdir -p node_modules/x; echo j>node_modules/x/i.js
		dd if=/dev/zero of=huge bs=1048576 count=6 2>/dev/null`)
	r := open(t, d)
	c, err := r.Diff("HEAD", snap(t, r))
	if err != nil || paths(c) != ".env.example" {
		t.Fatalf("got %q %v", paths(c), err)
	}
}

func TestWithoutGit(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `echo '{}'>package.json; echo 1>x.js; mkdir -p node_modules/a src; echo 1>node_modules/a/i.js; echo 1>src/y.js; echo S=1>.env`)
	r := open(t, filepath.Join(d, "src"))
	if r.IsGit {
		t.Fatal("should not be a git repo")
	}
	one := snap(t, r)
	sh(t, d, `echo 2>x.js; rm src/y.js; echo 1>src/z.js`)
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
	sh(t, d, `git init -q; mkdir -p 'dir with space'; printf 'x\n'>'dir with space/ünï "q".txt'; ln -s a link; printf '#!/bin/sh\n'>run; chmod +x run; git add .; git commit -qm 1`)
	r := open(t, filepath.Join(d, "dir with space"))
	base := snap(t, r)
	sh(t, d, `printf 'y\n'>>'dir with space/ünï "q".txt'; rm link; ln -s b link; chmod -x run; mkdir nested; cd nested; git init -q; echo n>n`)
	c, err := r.Diff(base, snap(t, r))
	if err != nil || paths(c) != `dir with space/ünï "q".txt link run` {
		t.Fatalf("got %q %v", paths(c), err)
	}
}

func TestMergeConflictAndEmptyRepo(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q -b main; echo new>f`)
	r := open(t, d)
	snap(t, r) // no commits, no index
	sh(t, d, `git add .; git commit -qm 0; git checkout -qb o; echo o>f; git commit -qam o; git checkout -q main; echo m>f; git commit -qam m; git merge o >/dev/null || true; git status --porcelain | grep -q UU`)
	snap(t, r) // conflicted index
}

func TestSweepKeepsWhatIsNeeded(t *testing.T) {
	d := t.TempDir()
	sh(t, d, `git init -q; echo a>a; git add .; git commit -qm 1; mkdir s; echo keep>s/k`)
	r := open(t, d)
	keep := snap(t, r)
	sh(t, d, `echo drop>s/k`)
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
	sh(t, d, `mkdir m; cd m; git init -q; echo a>a; git add .; git commit -qm 1; git worktree add -q ../w; echo b>../w/a`)
	r := open(t, filepath.Join(d, "w"))
	c, err := r.Diff("HEAD", snap(t, r))
	if err != nil || paths(c) != "a" {
		t.Fatalf("got %q %v", paths(c), err)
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
	sh(t, d, `git init -q; printf 'dist\nvendor/*.tmp\n' > .gitignore; mkdir -p .venv/bin .venv/lib dist pkg/node_modules/a vendor
		echo '*' > .venv/.gitignore; touch .venv/pyvenv.cfg .venv/bin/python .venv/lib/x dist/a dist/b pkg/node_modules/a/i.js pkg/x vendor/kept vendor/y.tmp
		echo S=1 > .env; git add .gitignore pkg/x vendor/kept; git commit -qm 1`)
	r := open(t, d)
	snap(t, r)
	got, err := r.Ignored()
	if want := []string{".env", ".venv/", "dist/", "pkg/node_modules/", "vendor/y.tmp"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}
