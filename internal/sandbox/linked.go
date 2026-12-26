package sandbox

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gitx"
)

// The copy has its own installed packages and other large directories, because a
// command can change them. If that would take too long, it has links to the real ones.
// A command that writes through such a link, or that knows the path of the project,
// changes the project itself. That cannot be prevented here, but it can be noticed.

// link says what a path of the copy stands for.
type link struct {
	from, to string
	of       string // the path that Git ignores
}

// On a disk that can clone files, 30,000 take about four seconds, mostly to delete them
// again. Elsewhere, copying them takes about as long on Linux, and ten on Windows.
var (
	maxCloneFiles = 30_000
	maxCloneTime  = 30 * time.Second // on a slow disk
	maxCloneBytes = int64(1 << 30)   // if the disk cannot clone them
)

// affordable says which of the ignored paths can be cloned, and which even copied. The
// smallest come first, so that a lot of data does not leave the packages without a copy.
func (b *Box) affordable() (clone, copy map[string]bool) {
	of := map[string]string{}
	var paths []string
	for _, l := range slices.Concat(b.linked, b.hidden) {
		of[l.from] = l.of
		paths = append(paths, l.from)
	}
	files, bytes := map[string]int{}, map[string]int64{}
	for p, st := range list(func(string) bool { return false }, paths...) {
		for d := p; ; d = filepath.Dir(d) {
			if top, ok := of[d]; ok {
				files[top]++
				bytes[top] += st.size
				break
			}
		}
	}
	tops := slices.Sorted(maps.Values(of))
	slices.SortStableFunc(tops, func(p, q string) int { return files[p] - files[q] })
	clone, copy = map[string]bool{}, map[string]bool{}
	var allFiles int
	var allBytes int64
	for _, p := range slices.Compact(tops) {
		if allFiles += files[p]; allFiles > maxCloneFiles {
			break
		}
		clone[p] = true
		if allBytes+bytes[p] <= maxCloneBytes {
			allBytes += bytes[p]
			copy[p] = true
		}
	}
	return clone, copy
}

// addLinked brings in what addExtra has left for last, and returns the ignored paths of
// which the copy now has its own.
func (b *Box) addLinked() (own map[string]bool, err error) {
	b.before = b.linkedFiles()
	b.fixed = map[string]bool{}
	for _, p := range b.files {
		b.fixed[strings.ToLower(path.Clean(p))] = false
	}
	for _, l := range slices.Concat(b.linked, b.packages) {
		p, _ := filepath.Rel(b.Dir, l.to)
		b.fixed[strings.ToLower(filepath.ToSlash(p))] = true
	}
	own = map[string]bool{}
	done := map[string]bool{}
	clone, copy := b.affordable()
	var rest []link
	for _, l := range slices.Concat(b.linked, b.hidden) {
		if clone[l.of] && fsx.Clone(l.from, l.to) == nil {
			done[l.to], own[l.of] = true, true
		} else if copy[l.of] {
			rest = append(rest, l)
		}
	}
	for i, ok := range b.copyTrees(rest) {
		if ok {
			done[rest[i].to], own[rest[i].of] = true, true
		}
	}
	for _, l := range b.linked {
		if done[l.to] {
			b.moveScripts(l.to)
		} else if err := fsx.Link(l.from, l.to); err != nil {
			return own, err
		}
	}
	for _, l := range b.packages {
		if rel, ok := inside(b.Root, l.from); ok {
			if p, err := fsx.Real(filepath.Join(b.Dir, rel)); err == nil {
				l.from = p
			}
		}
		if err := fsx.Link(l.from, l.to); err != nil {
			return own, err
		}
	}
	if len(own) > 0 {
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
	return own, nil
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
		again := &Box{Root: b.Root, Dir: b.Dir, ctx: b.ctx, stamps: map[string]stamp{}}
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
		if bin, ok = b.own(filepath.Join(venv, "Scripts")); !ok { // on Windows
			return
		}
	}
	move := mover(b.Root, b.Dir)
	// On Windows, the programs that uv makes have the path of Python in them, after a zero, and
	// its length somewhere else. They also take a path relative to themselves, and more than one
	// backslash counts as one, so they get a path that is as long as the old one.
	at, _ := filepath.Rel(b.Dir, venv)
	ofUv := regexp.MustCompile(`(?i)\x00` + regexp.QuoteMeta(filepath.Join(b.Root, at, "Scripts")) + `\\pythonw?\.exe`)
	sameLength := func(m []byte) []byte {
		name := bytes.LastIndexByte(m, '\\') + 1
		return []byte("\x00." + strings.Repeat(`\`, name-2) + string(m[name:]))
	}
	entries, _ := os.ReadDir(bin)
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			continue // Python itself is a link to a program outside
		}
		p := filepath.Join(bin, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		start, end := 0, len(data)
		if bytes.Contains(data, []byte{0}) {
			// On Windows, pip.exe is a program, then a line with the Python to use, then a zip file.
			end = max(0, bytes.Index(data, []byte("\nPK\x03\x04")))
			if start = bytes.LastIndex(data[:end], []byte("#!")); start < 0 {
				start, end = 0, 0
			}
		}
		moved := ofUv.ReplaceAllFunc([]byte(string(data[:start])+move(string(data[start:end]))+string(data[end:])), sameLength)
		if !bytes.Equal(moved, data) {
			os.WriteFile(p, moved, fi.Mode().Perm())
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
