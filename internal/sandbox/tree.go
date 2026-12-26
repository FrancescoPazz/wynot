package sandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
)

// walk visits things, some of them at the same time: with many small files, most of the
// time is spent waiting. What visit returns comes next.
func walk[T any](visit func(T) []T, start ...T) {
	var wg sync.WaitGroup
	others := make(chan struct{}, 8)
	var all func([]T)
	all = func(ts []T) {
		for _, t := range ts {
			select {
			case others <- struct{}{}:
				wg.Go(func() { all(visit(t)); <-others })
			default:
				all(visit(t))
			}
		}
	}
	all(start)
	wg.Wait()
}

// list lists all files in some directories. A path can also be a single file.
func list(skip func(name string) bool, paths ...string) map[string]stamp {
	files := map[string]stamp{}
	var mu sync.Mutex
	add := func(p string, fi fs.FileInfo) {
		mu.Lock()
		defer mu.Unlock()
		files[p] = stamp{fi.Size(), fi.ModTime(), fi.Mode()}
	}
	var dirs []string
	for _, p := range paths {
		if fi, err := os.Lstat(p); err == nil && !fi.IsDir() {
			add(p, fi)
		} else {
			dirs = append(dirs, p)
		}
	}
	walk(func(dir string) (next []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if skip(e.Name()) {
				continue
			} else if e.IsDir() {
				next = append(next, p)
			} else if fi, err := e.Info(); err == nil {
				add(p, fi)
			}
		}
		return next
	}, dirs...)
	return files
}

var errSlow = errors.New("this takes too long")

// copyTrees copies directories, where the disk cannot clone them, and reports which of
// them it could copy. Nothing is left of the others.
func (b *Box) copyTrees(links []link) []bool {
	type dir struct {
		from, to string
		of       int
	}
	began := time.Now()
	var mu sync.Mutex
	done := make([]bool, len(links))
	times := map[string]time.Time{}
	var dirs []dir
	for i, l := range links {
		done[i] = true
		dirs = append(dirs, dir{l.from, l.to, i})
	}
	walk(func(d dir) (next []dir) {
		fi, err := os.Lstat(d.from)
		var entries []fs.DirEntry
		if err == nil {
			entries, err = os.ReadDir(d.from)
		}
		if err == nil {
			err = os.Mkdir(d.to, 0o755)
		}
		for _, e := range entries {
			if err == nil {
				err = b.ctx.Err()
			}
			if err == nil && time.Since(began) > maxCloneTime {
				err = errSlow
			}
			if err != nil {
				break
			}
			from, to := filepath.Join(d.from, e.Name()), filepath.Join(d.to, e.Name())
			if e.IsDir() {
				next = append(next, dir{from, to, d.of})
			} else {
				_, err = copyPath(from, to, b.Root, b.Dir)
				err = unlessGone(err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			done[d.of] = false
			return nil
		}
		times[d.to] = fi.ModTime()
		return next
	}, dirs...)
	// npm does not trust its list of packages if a directory is newer.
	for p, at := range times {
		os.Chtimes(p, at, at)
	}
	for i, l := range links {
		if !done[i] {
			removeAll(l.to)
		}
	}
	return done
}

// removeAll deletes a directory. Links in it are removed, not followed.
func removeAll(dir string) error {
	if root, err := os.OpenRoot(dir); err == nil {
		empty(root, make(chan struct{}, 8))
	}
	remove := func() error { return os.RemoveAll(dir) }
	if err := fsx.Retry(remove); err == nil {
		return nil
	}
	// Some tools make directories read-only.
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	return remove()
}

// empty deletes what it can in a directory, several things at the same time, and closes
// it. A Root cannot be left through a link, not even one that has just been made.
func empty(root *os.Root, others chan struct{}) {
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return
	}
	entries, _ := f.ReadDir(-1)
	f.Close()
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, e := range entries {
		if !e.IsDir() {
			root.Remove(e.Name())
			continue
		}
		sub, err := root.OpenRoot(e.Name())
		if err != nil {
			continue
		}
		remove := func() { empty(sub, others); root.Remove(e.Name()) }
		select {
		case others <- struct{}{}:
			wg.Go(func() { remove(); <-others })
		default:
			remove()
		}
	}
}
