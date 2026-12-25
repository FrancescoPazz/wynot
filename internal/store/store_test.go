package store

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/FrancescoPazz/wynot/internal/gittest"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/state"
)

func setup(t *testing.T) (*gitx.Repo, string) {
	t.Helper()
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("WYNOT_HOME", home)
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r, err := gitx.Find(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r, home
}

func open(t *testing.T, r *gitx.Repo) (*Project, func()) {
	t.Helper()
	p, done, err := OpenProject(r)
	if err != nil {
		t.Fatal(err)
	}
	return p, done
}

func TestRecordRemembersPassAndFirstFailure(t *testing.T) {
	r, _ := setup(t)
	p, done := open(t, r)
	at := func(tree string) *state.State { return &state.State{Tree: tree, Time: time.Now()} }
	e := Entry{Command: "x", Dir: "."}
	p.Record("id", e, true, at("good1"))
	p.Record("id", e, true, at("good2"))
	p.Record("id", e, false, at("bad1"))
	p.Record("id", e, false, at("bad2"))
	done()

	p, done = open(t, r) // from disk
	defer done()
	got := p.Entries["id"]
	if got.GoodTree != "good2" || got.BadTree != "bad1" || !got.Failing || got.Passes != 2 {
		t.Fatalf("%+v", got)
	}
	if s, err := p.State(got.Good); err != nil || s.Tree != "good2" {
		t.Fatalf("%+v %v", s, err)
	}
	if id, _ := p.LastFailure(); id != "id" {
		t.Fatal("last failure not found")
	}
	p.Record("id", e, true, at("good3"))
	if id, _ := p.LastFailure(); id != "" {
		t.Fatal("still failing after a pass")
	}
}

func TestOnlyTheUserCanRead(t *testing.T) {
	r, home := setup(t)
	home = filepath.Join(home, "new")
	t.Setenv("WYNOT_HOME", home)
	p, done := open(t, r)
	defer done()
	p.Record("id", Entry{}, true, &state.State{Time: time.Now()})
	if runtime.GOOS != "windows" { // files have no mode there
		filepath.Walk(home, func(path string, fi os.FileInfo, err error) error {
			if fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s has mode %v", path, fi.Mode())
			}
			return nil
		})
	}
	// Git gives its own files the usual permissions, but inside a directory nobody else can enter.
	if _, err := r.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if got := gittest.Readable(t, home); len(got) > 0 {
		t.Errorf("others can read %q", got)
	}
}

func TestDamagedHistoryStartsOver(t *testing.T) {
	r, _ := setup(t)
	p, done := open(t, r)
	os.WriteFile(filepath.Join(p.dir, "history.json"), []byte("{nonsense"), 0o600)
	done()
	p, done = open(t, r)
	defer done()
	if len(p.Entries) != 0 {
		t.Fatalf("%v", p.Entries)
	}
}

func TestOneAtATime(t *testing.T) {
	r, _ := setup(t)
	_, done := open(t, r)
	defer done()
	if _, _, err := OpenProject(r); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v", err)
	}
}

func TestDir(t *testing.T) {
	t.Setenv("WYNOT_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	want := filepath.Join(os.Getenv("HOME"), ".local", "share", "wynot")
	if runtime.GOOS == "windows" {
		want = filepath.Join(os.Getenv("LOCALAPPDATA"), "wynot")
	}
	if got, err := Dir(); got != want || err != nil {
		t.Errorf("got %q %v, want %q", got, err, want)
	}
}

func TestForget(t *testing.T) {
	r, home := setup(t)
	p, done := open(t, r)
	p.Record("id", Entry{}, true, &state.State{Time: time.Now()})
	done()
	if err := ForgetAll(); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(home); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}
