// Package sandbox builds a throwaway copy of a project in which old and new
// versions of files can be swapped freely and a command can be run repeatedly.
// The real project is only ever read.
package sandbox

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/state"
)

const (
	maxCopyBytes = 64 << 20 // larger directories Git ignores are linked, not copied
	maxCopyFiles = 5000
	maxCopyFile  = 1 << 30 // the same for a single file, such as a database
)

// File is the content of one path. A nil *File means the path does not exist.
type File struct {
	Data []byte // the target, for symbolic links
	Mode fs.FileMode
}

// Equal compares content and mode.
func (f *File) Equal(g *File) bool {
	if f == nil || g == nil {
		return f == g
	}
	return f.Mode == g.Mode && bytes.Equal(f.Data, g.Data)
}

// Box is a copy of a project.
type Box struct {
	Root string // the real project
	Dir  string // the copy

	// Left lists build output and caches that exist in the project but were
	// deliberately not copied. Copied lists build output that was.
	Left, Copied []string

	tmp     string
	overlay map[string]*File // what currently differs from the project
	orig    map[string]*File // project content of every path ever overlaid
	stamps  map[string]stamp // to notice files that the command itself modified
	wrote   map[string]*File // what we wrote after the first copy, for the same reason
	pyPath  []string

	linked   []link           // what is too large to copy
	hidden   []link           // directories in node_modules that are only there if they can be cloned
	packages []link           // links in node_modules to other packages
	files    []string         // ignored files, and links
	fixed    map[string]bool  // the paths of all these but hidden in the project, in lower case; false if files
	before   map[string]stamp // the files behind linked, when the copy was made

	clones map[string]map[string]stamp // the files in every ignored path of the copy that has clones
	aside  map[string]string           // where directories are that have made room for a file, by Key

	anyCase bool              // the disk sees Conf and conf as the same name
	names   map[string]string // only then: the files of the project, by Key
	dirs    map[string]string // only then: how directories are spelled in the copy now, by Key
}

type stamp struct {
	size  int64
	mtime time.Time
	mode  fs.FileMode
}

// New copies a project. The repository must have a fresh snapshot.
func New(r *gitx.Repo) (*Box, error) {
	files, err := r.Files()
	if err != nil {
		return nil, err
	}
	extra, err := r.Ignored()
	if err != nil {
		return nil, err
	}
	removeStale()
	// Private, because the copy has .env files in it.
	tmp := filepath.Join(os.TempDir(), "wynot-"+rand.Text()[:12])
	if err := fsx.MkdirPrivate(tmp); err != nil {
		return nil, err
	}
	if tmp, err = fsx.Real(tmp); err != nil {
		return nil, err
	}
	// Some tools derive names from the directory, so keep the last component.
	b := &Box{Root: r.Root, Dir: filepath.Join(tmp, filepath.Base(r.Root)), tmp: tmp,
		overlay: map[string]*File{}, orig: map[string]*File{}, stamps: map[string]stamp{}, wrote: map[string]*File{}, aside: map[string]string{}}
	_, err = os.Lstat(filepath.Join(filepath.Dir(tmp), strings.ToUpper(filepath.Base(tmp))))
	if b.anyCase = err == nil; b.anyCase {
		b.names, b.dirs = map[string]string{}, map[string]string{}
		for _, p := range files {
			b.names[b.Key(p)] = p
		}
		for _, p := range slices.Concat(files, extra) {
			for d := path.Dir(p); d != "."; d = path.Dir(d) {
				b.dirs[b.Key(d)] = d
			}
		}
	}
	if err := b.fill(files, extra); err != nil {
		b.Close()
		return nil, err
	}
	return b, nil
}

// removeStale deletes copies left behind by runs that were killed.
func removeStale() {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "wynot-*"))
	for _, d := range old {
		if fi, err := os.Lstat(d); err == nil && fi.IsDir() && time.Since(fi.ModTime()) > 48*time.Hour {
			os.RemoveAll(d)
		}
	}
}

// Close deletes the copy. Links into the project are removed, not followed.
func (b *Box) Close() error { return removeAll(b.tmp) }

func removeAll(dir string) error {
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

func (b *Box) fill(files, extra []string) error {
	if err := os.MkdirAll(b.Dir, 0o755); err != nil {
		return err
	}
	var mu sync.Mutex
	var firstErr error
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for p := range jobs {
				st, err := copyPath(filepath.Join(b.Root, p), filepath.Join(b.Dir, p), b.Root, b.Dir)
				var link *File
				if err == nil && st.mode&fs.ModeSymlink != 0 { // the one in the copy can be different
					link, err = readFile(filepath.Join(b.Root, p))
				}
				mu.Lock()
				if err == nil {
					b.stamps[p] = st
					if link != nil {
						b.orig[p] = link
					}
				} else if !os.IsNotExist(err) && firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		})
	}
	for _, p := range files {
		fi, err := os.Lstat(filepath.Join(b.Root, p))
		if err == nil && fi.IsDir() { // a submodule
			extra = append(extra, p+"/")
			continue
		}
		jobs <- p
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return fmt.Errorf("copying the project: %w", firstErr)
	}
	var large []string
	for _, p := range extra {
		n := len(b.linked) + len(b.hidden)
		if err := b.addExtra(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("copying %s: %w", p, err)
		}
		if len(b.linked)+len(b.hidden) > n {
			large = append(large, p)
		}
	}
	cloned, err := b.addLinked()
	if err != nil {
		return fmt.Errorf("copying the project: %w", err)
	}
	if cloned {
		b.clones = map[string]map[string]stamp{}
		for _, p := range large {
			b.clones[p] = b.listClones(p)
		}
	}
	b.findEditableInstalls(extra)
	return nil
}

var cacheDirs = regexp.MustCompile(`^(__pycache__|\..*cache|\.tox|\.nox|\.hypothesis|coverage|htmlcov|\.idea|\.vs|\.DS_Store|\.git)$`)

// addExtra brings in something Git does not track.
func (b *Box) addExtra(p string) error {
	src, dst := filepath.Join(b.Root, p), filepath.Join(b.Dir, p)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	base := filepath.Base(p)
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		return err
	case cacheDirs.MatchString(base):
		if base != ".git" {
			b.Left = append(b.Left, p)
		}
		return nil
	case !fi.IsDir():
		if fi.Size() > maxCopyFile {
			b.linked = append(b.linked, link{src, dst})
			return nil
		}
		b.files = append(b.files, p)
		st, err := copyPath(src, dst, b.Root, b.Dir)
		if err == nil && st.mode&fs.ModeIrregular == 0 { // a junction has nothing to repair
			b.stamps[p] = st
		}
		return err
	case base == "node_modules":
		return b.linkNodeModules(src, dst)
	case gitx.IsDependencyDir(p):
		b.linked = append(b.linked, link{src, dst})
		return nil
	case !small(src):
		if gitx.IsOutputDir(p) {
			b.Left = append(b.Left, p)
			return nil
		}
		b.linked = append(b.linked, link{src, dst})
		return nil
	}
	if gitx.IsOutputDir(p) {
		b.Copied = append(b.Copied, p)
	}
	return b.copyDir(src, dst)
}

func (b *Box) copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return unlessGone(err)
		}
		rel, _ := filepath.Rel(src, path)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			if d.Name() == "node_modules" {
				if err := b.linkNodeModules(path, to); err != nil {
					return err
				}
				return filepath.SkipDir
			}
			return os.MkdirAll(to, 0o755)
		}
		_, err = copyPath(path, to, b.Root, b.Dir)
		return unlessGone(err)
	})
}

// unlessGone is for files that disappear while they are copied, and for sockets and
// pipes: the rest of the directory is still wanted.
func unlessGone(err error) error {
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func small(dir string) bool {
	var size int64
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if fi, err := d.Info(); err == nil {
			size += fi.Size()
		}
		if n++; n > maxCopyFiles || size > maxCopyBytes {
			return fs.SkipAll
		}
		return nil
	})
	return err == nil && n <= maxCopyFiles && size <= maxCopyBytes
}

// stores are where Bun and Deno keep the packages that node_modules has links to,
// and where Prisma puts the client that it generates.
var stores = []string{".bun", ".deno", ".prisma"}

// linkNodeModules makes a real node_modules whose entries link to the original
// ones. Entries that point back into the project, as workspaces do, are linked
// to the copy instead, otherwise tests would load the unmodified sources.
// Files and .bin are copied, because installing packages writes to them.
func (b *Box) linkNodeModules(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "@") && e.IsDir():
			if err := b.linkNodeModules(from, to); err != nil {
				return err
			}
		case name == ".bin" && e.IsDir():
			if err := b.copyDir(from, to); err != nil {
				return err
			}
		case e.Type().IsRegular():
			if _, err := copyPath(from, to, b.Root, b.Dir); err != nil {
				return err
			}
		case strings.HasPrefix(name, ".") && e.IsDir() && name != ".pnpm" && name != ".store":
			// Let the copy grow its own .vite and .cache, and also its own stores, or
			// installing packages would change the real ones. Links still lead there.
			if !cacheDirs.MatchString(name) && !gitx.IsOutputDir(name) {
				b.hidden = append(b.hidden, link{from, to})
			}
		case fsx.IsLink(from, e.Type()):
			real, err := fsx.Real(from)
			if err != nil {
				continue // dangling
			}
			rel, ok := inside(b.Root, real)
			if !ok || gitx.InDir(filepath.ToSlash(rel), []string{"node_modules"}) {
				b.packages = append(b.packages, link{real, to})
			} else if err := fsx.Link(filepath.Join(b.Dir, rel), to); err != nil {
				return err
			}
		default:
			b.linked = append(b.linked, link{from, to})
		}
	}
	return nil
}

func inside(root, p string) (rel string, ok bool) {
	rel, err := filepath.Rel(root, p)
	return rel, err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var quoted = regexp.MustCompile(`['"]((?:/|[A-Za-z]:[\\/])[^'"]+)['"]`)

// findEditableInstalls looks for Python packages installed with "pip install -e"
// from this very project. They hard-code the original path, which would make
// tests import the wrong sources, so the copy's paths are put in front.
func (b *Box) findEditableInstalls(extra []string) {
	venvs := []string{os.Getenv("VIRTUAL_ENV"), filepath.Join(b.Root, ".venv"), filepath.Join(b.Root, "venv")}
	for _, p := range extra {
		if base := filepath.Base(p); base == ".venv" || base == "venv" {
			venvs = append(venvs, filepath.Join(b.Root, p))
		}
	}
	add := func(p string) {
		if rel, ok := inside(b.Root, p); ok || filepath.Clean(p) == b.Root {
			if to := filepath.Join(b.Dir, rel); !slices.Contains(b.pyPath, to) {
				b.pyPath = append(b.pyPath, to)
			}
		}
	}
	for _, v := range venvs {
		if v == "" {
			continue
		}
		for _, sp := range state.SitePackages(v) {
			pths, _ := filepath.Glob(filepath.Join(sp, "*.pth"))
			for _, f := range pths {
				data, _ := os.ReadFile(f)
				for line := range strings.Lines(string(data)) {
					if line = strings.TrimSpace(line); filepath.IsAbs(line) {
						add(line)
					}
				}
			}
			finders, _ := filepath.Glob(filepath.Join(sp, "__editable__*.py"))
			for _, f := range finders {
				data, _ := os.ReadFile(f)
				for _, m := range quoted.FindAllSubmatch(data, -1) {
					add(filepath.Dir(strings.ReplaceAll(string(m[1]), `\\`, `\`)))
				}
			}
		}
	}
}

// moveTarget returns what a link in the copy has to say to lead where the one at p,
// in the project, leads with target: into the copy instead of the project, but to
// the same place outside.
func moveTarget(target, p, root, copyRoot string) string {
	abs := target
	if !filepath.IsAbs(target) {
		abs = filepath.Join(filepath.Dir(p), target)
	}
	rel, ok := inside(root, abs)
	ok = ok || rel == "."
	switch {
	case ok && filepath.IsAbs(target):
		return filepath.Join(copyRoot, rel)
	case !ok:
		return abs
	}
	return target
}

// copyPath copies a regular file or a link with its mode and mtime.
func copyPath(src, dst, root, copyRoot string) (stamp, error) {
	fi, err := os.Lstat(src)
	if err != nil {
		return stamp{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return stamp{}, err
	}
	if fsx.IsLink(src, fi.Mode()) {
		target, err := os.Readlink(src)
		if err != nil {
			return stamp{}, err
		}
		target = moveTarget(target, src, root, copyRoot)
		link := os.Symlink
		if fi.Mode()&fs.ModeSymlink == 0 {
			link = fsx.Link // a junction
		}
		if err := link(target, dst); err != nil {
			return stamp{}, err
		}
		return stampOf(dst)
	}
	if !fi.Mode().IsRegular() {
		return stamp{}, fs.ErrNotExist // sockets and pipes: nothing to copy
	}
	in, err := os.Open(src)
	if err != nil {
		return stamp{}, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm()|0o200)
	if err != nil {
		return stamp{}, err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return stamp{}, err
	}
	if err := out.Close(); err != nil {
		return stamp{}, err
	}
	if err := os.Chtimes(dst, fi.ModTime(), fi.ModTime()); err != nil {
		return stamp{}, err
	}
	return stampOf(dst)
}

func stampOf(p string) (stamp, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return stamp{}, err
	}
	return stamp{fi.Size(), fi.ModTime(), fi.Mode()}, nil
}

// Key returns the same for all ways to spell a path that mean the same file in the copy.
func (b *Box) Key(p string) string {
	if b.anyCase {
		return strings.ToLower(p)
	}
	return p
}

// Clash reports whether two paths cannot exist together: one would be a directory that
// the other is in, or the disk sees them as the same file.
func (b *Box) Clash(p, q string) bool {
	p, q = b.Key(p)+"/", b.Key(q)+"/"
	return strings.HasPrefix(p, q) || strings.HasPrefix(q, p)
}

// Taken returns the file of the project that the disk would find instead of p, if it
// has another name, and "" otherwise.
func (b *Box) Taken(p string) string {
	if name := b.names[b.Key(p)]; name != p {
		return name
	}
	return ""
}

// Read returns the project's own version of a path, as it was copied.
func (b *Box) Read(p string) (*File, error) {
	if f, ok := b.orig[p]; ok {
		return f, nil
	}
	if b.Taken(p) != "" {
		b.orig[p] = nil
		return nil, nil
	}
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if fi, err := os.Lstat(filepath.Join(b.Dir, d)); err == nil && !fi.IsDir() {
			b.orig[p] = nil
			return nil, nil // below a file there is nothing, and what is behind a link has another path
		}
	}
	f, err := readFile(filepath.Join(b.Dir, p))
	if err != nil {
		return nil, err
	}
	b.orig[p] = f
	return f, nil
}

func readFile(p string) (*File, error) {
	fi, err := os.Lstat(p)
	if os.IsNotExist(err) || (err == nil && fi.IsDir()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		t, err := os.Readlink(p)
		return &File{Data: []byte(t), Mode: fs.ModeSymlink}, err
	}
	data, err := os.ReadFile(p)
	return &File{Data: data, Mode: fi.Mode().Perm()}, err
}

// Apply makes the copy equal to the project except for the given paths.
func (b *Box) Apply(overlay map[string]*File) error {
	if err := b.repair(); err != nil {
		return err
	}
	// Deletions first, so that a file can take the place of a directory.
	var writes []string
	for _, p := range b.paths(overlay) {
		want, ok := overlay[p]
		if !ok {
			want = b.orig[p]
		}
		have, ok := b.overlay[p]
		if !ok {
			var err error
			if have, err = b.Read(p); err != nil {
				return err
			}
		}
		switch {
		case want.Equal(have):
		case want == nil:
			if err := b.write(p, nil); err != nil {
				return err
			}
		default:
			writes = append(writes, p)
		}
	}
	for _, p := range writes {
		want, ok := overlay[p]
		if !ok {
			want = b.orig[p]
		}
		if err := b.spell(path.Dir(p)); err != nil {
			return err
		}
		if err := b.write(p, want); err != nil {
			return err
		}
	}
	b.overlay = overlay
	return nil
}

func (b *Box) paths(overlay map[string]*File) []string {
	var ps []string
	for p := range b.overlay {
		ps = append(ps, p)
	}
	for p := range overlay {
		if _, ok := b.overlay[p]; !ok {
			ps = append(ps, p)
		}
	}
	slices.Sort(ps)
	return ps
}

// path returns where p is in the copy, so that it can be written or deleted. That is
// an error if a link on the way leads out of the copy, for example into the project.
func (b *Box) path(p string) (string, error) {
	full := filepath.Join(b.Dir, p)
	dir := filepath.Dir(full)
	for {
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			break
		}
		dir = filepath.Dir(dir)
	}
	real, err := fsx.Real(dir)
	if err != nil {
		return "", err
	}
	if _, ok := inside(b.Dir, real); !ok && real != b.Dir {
		return "", fmt.Errorf("%s is behind a link that leads out of the copy", p)
	}
	return full, nil
}

func (b *Box) write(p string, f *File) error {
	full, err := b.path(p)
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(full); err == nil && fi.IsDir() && f != nil && os.Remove(full) != nil {
		// What is left in there does not belong to any version: packages, build output.
		to := filepath.Join(b.tmp, rand.Text())
		if err := fsx.Retry(func() error { return os.Rename(full, to) }); err != nil {
			return err
		}
		if _, ok := b.aside[b.Key(p)]; !ok { // otherwise the command has just made this one
			b.aside[b.Key(p)] = to
		}
	}
	if err := fsx.Retry(func() error { return os.Remove(full) }); err != nil && !os.IsNotExist(err) && f == nil {
		return err
	}
	if f == nil {
		delete(b.stamps, p)
		delete(b.wrote, p)
		if from, ok := b.aside[b.Key(p)]; ok {
			delete(b.aside, b.Key(p))
			if name, ok := b.dirs[b.Key(p)]; ok {
				full = filepath.Join(b.Dir, name)
			}
			return fsx.Retry(func() error { return os.Rename(from, full) })
		}
		// Like Git, do not leave empty directories behind.
		for d := filepath.Dir(full); d != b.Dir && os.Remove(d) == nil; {
			d = filepath.Dir(d)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if f.Mode&fs.ModeSymlink != 0 {
		err = os.Symlink(moveTarget(string(f.Data), filepath.Join(b.Root, p), b.Root, b.Dir), full)
	} else if err = os.WriteFile(full, f.Data, f.Mode.Perm()|0o200); err == nil {
		err = os.Chmod(full, f.Mode.Perm()|0o200)
	}
	if err != nil {
		return err
	}
	b.wrote[p] = f
	b.stamps[p], err = stampOf(full)
	return err
}

// spell gives a directory of the copy, and those it is in, exactly these names. It can
// still be there under another one if it has files that belong to no version.
func (b *Box) spell(d string) error {
	if !b.anyCase || d == "." {
		return nil
	}
	if err := b.spell(path.Dir(d)); err != nil {
		return err
	}
	was, ok := b.dirs[b.Key(d)]
	b.dirs[b.Key(d)] = d
	if !ok || was == d {
		return nil
	}
	full, err := b.path(d)
	if err != nil {
		return err
	}
	err = fsx.Retry(func() error { return os.Rename(filepath.Join(b.Dir, was), full) })
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// repair puts back project files that the command changed while running, so
// that one run cannot influence the next. New files are left alone: they are
// usually build output that makes the following runs faster.
func (b *Box) repair() error {
	if err := b.repairClones(); err != nil {
		return err
	}
	for p, want := range b.stamps {
		if b.isAside(p) {
			continue
		}
		if have, err := stampOf(filepath.Join(b.Dir, p)); err == nil && have == want && b.asWritten(p) {
			continue
		}
		f, ok := b.overlay[p]
		if !ok {
			if f, ok = b.orig[p]; !ok {
				var err error
				if f, err = readFile(filepath.Join(b.Root, p)); err != nil {
					return err
				}
			}
		}
		if f == nil {
			continue
		}
		if err := b.write(p, f); err != nil {
			return err
		}
	}
	return nil
}

// isAside reports whether p is in a directory that has made room for a file.
func (b *Box) isAside(p string) bool {
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if _, ok := b.aside[b.Key(d)]; ok {
			return true
		}
	}
	return false
}

// asWritten checks the content of a file that we wrote ourselves. Its stamp is
// not enough: if the command changes the file right after us, a coarse clock
// gives both changes the same time.
func (b *Box) asWritten(p string) bool {
	want := b.wrote[p]
	if want == nil {
		return true
	}
	data := want.Data
	if want.Mode&fs.ModeSymlink != 0 {
		data = []byte(moveTarget(string(data), filepath.Join(b.Root, p), b.Root, b.Dir))
	}
	have, err := readFile(filepath.Join(b.Dir, p))
	return err == nil && have != nil && bytes.Equal(have.Data, data)
}

// DropOutput deletes build output from the copy and reports whether any existed.
func (b *Box) DropOutput() (bool, error) {
	if err := b.Apply(nil); err != nil { // so that all of it is there
		return false, err
	}
	for _, p := range b.Copied {
		full, err := b.path(p)
		if err == nil {
			err = fsx.Retry(func() error { return os.RemoveAll(full) })
		}
		if err != nil {
			return false, err
		}
	}
	return len(b.Copied) > 0, nil
}
