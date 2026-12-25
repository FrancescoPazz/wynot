package sandbox

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/FrancescoPazz/wynot/internal/fsx"
)

// Copying installed packages and other large directories would take too long, so
// the copy has links to the real ones, except where the disk can clone them. A
// command that writes through a link, or that knows the path of the project,
// changes the project itself. That cannot be prevented here, but it can be noticed.

// link says what a path of the copy stands for.
type link struct{ from, to string }

// Cloning takes no space, but some time for every file, and deleting them takes
// more. With this many it is about four seconds, or ten on an old Mac.
var maxCloneFiles = 30_000

// addLinked brings in what fill has left for last.
func (b *Box) addLinked() error {
	b.before = b.linkedFiles()
	b.fixed = map[string]bool{}
	for _, l := range slices.Concat(b.linked, b.packages) {
		p, _ := filepath.Rel(b.Dir, l.to)
		b.fixed[strings.ToLower(filepath.ToSlash(p))] = true
	}
	cloned := false
	clone := func(l link) bool {
		ok := len(b.before) <= maxCloneFiles && fsx.Clone(l.from, l.to) == nil
		cloned = cloned || ok
		return ok
	}
	for _, l := range b.linked {
		if clone(l) {
			b.moveScripts(l.to)
		} else if err := fsx.Link(l.from, l.to); err != nil {
			return err
		}
	}
	for _, l := range b.hidden {
		clone(l)
	}
	for _, l := range b.packages {
		if rel, ok := inside(b.Root, l.from); ok {
			if p, err := fsx.Real(filepath.Join(b.Dir, rel)); err == nil {
				l.from = p
			}
		}
		if err := fsx.Link(l.from, l.to); err != nil {
			return err
		}
	}
	if cloned {
		for p, st := range b.before {
			if st.mode&fs.ModeSymlink != 0 {
				b.moveLink(p)
			}
		}
	}
	// A single file, unlike a directory, has no paths in it that lead back to the project.
	b.linked = slices.DeleteFunc(b.linked, func(l link) bool {
		fi, err := os.Lstat(l.to)
		if err != nil || !fi.Mode().IsRegular() {
			return false
		}
		delete(b.before, l.from)
		return true
	})
	return nil
}

// Fixed returns what p, relative to the project, belongs to if that is too large to
// copy, and "" otherwise. An older version of the project can have other files there,
// from before Git ignored them, but writing them would change the project itself.
func (b *Box) Fixed(p string) string {
	for ; p != "."; p = path.Dir(p) {
		if b.fixed[strings.ToLower(p)] { // most disks ignore case
			return p
		}
	}
	return ""
}

// own returns the real path of what is at p, unless a link there leads out of the
// copy. Nothing may be written to such a path.
func (b *Box) own(p string) (string, bool) {
	real, err := fsx.Real(p)
	if err != nil {
		return "", false
	}
	_, ok := inside(b.Dir, real)
	return real, ok
}

// moveScripts changes the path of the project in the scripts of a virtual
// environment. Otherwise pip, for example, would install into the real one.
func (b *Box) moveScripts(venv string) {
	if _, err := os.Stat(filepath.Join(venv, "pyvenv.cfg")); err != nil {
		return
	}
	bin, ok := b.own(filepath.Join(venv, "bin"))
	if !ok {
		return
	}
	move := mover(b.Root, b.Dir)
	entries, _ := os.ReadDir(bin)
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			continue // Python itself is a link to a program outside
		}
		p := filepath.Join(bin, e.Name())
		data, err := os.ReadFile(p)
		if err != nil || strings.Contains(string(data), "\x00") {
			continue
		}
		if moved := move(string(data)); moved != string(data) {
			os.WriteFile(p, []byte(moved), fi.Mode().Perm())
		}
	}
}

// moveLink corrects the clone of the link at p.
func (b *Box) moveLink(p string) {
	target, err := os.Readlink(p)
	moved := moveTarget(target, p, b.Root, b.Dir)
	if err != nil || moved == target {
		return
	}
	at, _ := filepath.Rel(b.Root, p)
	if dir, ok := b.own(filepath.Dir(filepath.Join(b.Dir, at))); ok {
		to := filepath.Join(dir, filepath.Base(p))
		if os.Remove(to) == nil {
			os.Symlink(moved, to)
		}
	}
}

// Changed returns the files of the project, relative to it, that the copy has links
// to or clones of and that are not as they were when it was made. Another program
// may have changed them too.
func (b *Box) Changed() []string {
	now := b.linkedFiles()
	var changed []string
	add := func(p string) {
		rel, _ := filepath.Rel(b.Root, p)
		changed = append(changed, filepath.ToSlash(rel))
	}
	for p, was := range b.before {
		if now[p] != was {
			// Windows can be late to update its listings, so ask for the file itself.
			if st, err := stampOf(p); err != nil || st != was {
				add(p)
			}
		}
	}
	for p := range now {
		if _, ok := b.before[p]; !ok {
			add(p)
		}
	}
	slices.Sort(changed)
	return changed
}

// linkedFiles lists the files behind the links, and in stores, except caches. What cannot be
// read is left out: the command, run by the same user, can hardly change it.
func (b *Box) linkedFiles() map[string]stamp {
	files := map[string]stamp{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	others := make(chan struct{}, 8)
	var walk func(string)
	walk = func(dir string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			switch {
			case cacheDirs.MatchString(e.Name()):
			case !e.IsDir():
				if fi, err := e.Info(); err == nil {
					mu.Lock()
					files[p] = stamp{fi.Size(), fi.ModTime(), fi.Mode()}
					mu.Unlock()
				}
			default:
				select {
				case others <- struct{}{}:
					wg.Go(func() { walk(p); <-others })
				default:
					walk(p)
				}
			}
		}
	}
	for _, l := range b.linked {
		if st, err := stampOf(l.from); err == nil && !st.mode.IsDir() {
			mu.Lock()
			files[l.from] = st
			mu.Unlock()
		} else {
			walk(l.from)
		}
	}
	for _, l := range b.hidden {
		if slices.Contains(stores, filepath.Base(l.from)) {
			walk(l.from)
		}
	}
	wg.Wait()
	return files
}
