package sandbox

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gitx"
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

// addLinked brings in what addExtra has left for last, and reports whether any of it
// could be cloned.
func (b *Box) addLinked() (cloned bool, err error) {
	b.before = b.linkedFiles()
	b.fixed = map[string]bool{}
	for _, p := range b.files {
		b.fixed[strings.ToLower(path.Clean(p))] = false
	}
	for _, l := range slices.Concat(b.linked, b.packages) {
		p, _ := filepath.Rel(b.Dir, l.to)
		b.fixed[strings.ToLower(filepath.ToSlash(p))] = true
	}
	clone := func(l link) bool {
		ok := len(b.before) <= maxCloneFiles && fsx.Clone(l.from, l.to) == nil
		cloned = cloned || ok
		return ok
	}
	for _, l := range b.linked {
		if clone(l) {
			b.moveScripts(l.to)
		} else if err := fsx.Link(l.from, l.to); err != nil {
			return cloned, err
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
			return cloned, err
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
	return cloned, nil
}

// repairClones puts back the clones that the command has changed, for example by
// installing other packages: the next run would find those.
func (b *Box) repairClones() error {
	for p, was := range b.clones {
		if b.isAside(p) {
			continue
		}
		if now := b.listClones(p); b.sameClones(was, now) {
			b.clones[p] = now
			continue
		}
		again := &Box{Root: b.Root, Dir: b.Dir, stamps: map[string]stamp{}}
		full, err := b.path(p)
		if err == nil {
			err = removeAll(full)
		}
		if err == nil {
			err = again.addExtra(p)
		}
		if err == nil {
			_, err = again.addLinked()
		}
		if err != nil {
			return fmt.Errorf("copying %s again: %w", p, err)
		}
		b.clones[p] = b.listClones(p)
	}
	return nil
}

// listClones lists the files in the copy at p, an ignored path, except caches.
func (b *Box) listClones(p string) map[string]stamp {
	return list(func(name string) bool {
		return cacheDirs.MatchString(name) || name[0] == '.' && gitx.IsOutputDir(name)
	}, filepath.Join(b.Dir, p))
}

// sameClones compares the content of what was written since, because installing
// what is already there writes some files again.
func (b *Box) sameClones(was, now map[string]stamp) bool {
	if len(was) != len(now) {
		return false
	}
	for p, st := range now {
		old, ok := was[p]
		if !ok || st.size != old.size || st.mode != old.mode {
			return false
		}
		if st.mtime.Equal(old.mtime) {
			continue
		}
		if st.size > 1<<20 {
			return false // cloning it again is faster than reading it
		}
		rel, _ := filepath.Rel(b.Dir, p)
		real := filepath.Join(b.Root, rel)
		have, err := readFile(p)
		want, err2 := readFile(real)
		if err != nil || err2 != nil || have == nil || want == nil {
			return false
		}
		if st.mode&fs.ModeSymlink != 0 {
			want.Data = []byte(moveTarget(string(want.Data), real, b.Root, b.Dir))
		}
		if !bytes.Equal(have.Data, want.Data) {
			return false
		}
	}
	return true
}

// Fixed returns what p, relative to the project, belongs to if that is too large to
// copy, and "" otherwise. An older version of the project can have other files there,
// from before Git ignored them, but writing them would change the project itself.
// The same goes for what was in a directory where there is an ignored file or link now.
func (b *Box) Fixed(p string) string {
	for d := p; d != "."; d = path.Dir(d) {
		if all, ok := b.fixed[strings.ToLower(d)]; ok && (all || d != p) { // most disks ignore case
			return d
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
	var paths []string
	for _, l := range b.linked {
		paths = append(paths, l.from)
	}
	for _, l := range b.hidden {
		if slices.Contains(stores, filepath.Base(l.from)) {
			paths = append(paths, l.from)
		}
	}
	return list(cacheDirs.MatchString, paths...)
}

// list lists all files in some directories. A path can also be a single file.
func list(skip func(name string) bool, paths ...string) map[string]stamp {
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
			case skip(e.Name()):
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
	for _, p := range paths {
		if st, err := stampOf(p); err == nil && !st.mode.IsDir() {
			mu.Lock()
			files[p] = st
			mu.Unlock()
		} else {
			walk(p)
		}
	}
	wg.Wait()
	return files
}
