package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/FrancescoPazz/wynot/internal/fsx"
)

// Copying installed packages and other large directories would take too long, so
// the copy has links to the real ones. A command that writes into them changes
// the project itself. That cannot be prevented here, but it can be noticed.

// link makes dst stand for src, which is in the project.
func (b *Box) link(src, dst string) error {
	if err := fsx.Link(src, dst); err != nil {
		return err
	}
	if fi, err := os.Lstat(dst); err == nil && fsx.IsLink(dst, fi.Mode()) { // on Windows a file is copied
		b.linked = append(b.linked, src)
	}
	return nil
}

// Watch remembers what the linked files are like, for Changed.
func (b *Box) Watch() { b.before = b.linkedFiles() }

// Changed returns the files of the project that are not as they were when Watch
// was called, relative to it. Another program may have changed them too.
func (b *Box) Changed() []string {
	if b.before == nil {
		return nil
	}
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

// linkedFiles lists the files behind the links, except caches. What cannot be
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
	for _, p := range b.linked {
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
