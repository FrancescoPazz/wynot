// Package gitx takes content snapshots of a project using Git plumbing.
//
// Nothing in the user's own .git directory is ever added, changed or removed.
// Snapshots use a private index and a private object directory that borrows the
// project's existing objects, so the index, stash, refs and reflog stay as they
// are and unchanged files cost no extra disk space. (Git does refresh the
// timestamp of objects it reuses, which protects them from garbage collection.)
package gitx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/FrancescoPazz/wynot/internal/fsx"
)

// MaxUntracked is the largest untracked file whose content is snapshotted.
const MaxUntracked = 5 << 20

const maxUntrackedFiles = 20000

// Repo is a project directory, with or without Git.
type Repo struct {
	Root  string // absolute, symlinks resolved
	IsGit bool

	gitDir  string
	objects string // the project's own object directory ("" without Git)
	private string // where wynot keeps its index and objects for this project
}

var manifests = []string{
	"package.json", "go.mod", "Cargo.toml", "pyproject.toml", "setup.py", "requirements.txt",
	"Makefile", "CMakeLists.txt", "pom.xml", "build.gradle", "build.gradle.kts", "build.sbt",
	"Gemfile", "composer.json", "mix.exs", "deno.json", "Package.swift", "pubspec.yaml",
}

// ErrNoProject means the directory does not belong to anything recognisable.
var ErrNoProject = errors.New("not inside a project (no Git repository or build file found)")

// Find locates the project that contains dir.
func Find(dir string) (*Repo, error) {
	dir, err := fsx.Real(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	cmd.Env = cleanEnv()
	if out, err := cmd.Output(); err == nil {
		l := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
		if len(l) == 3 && l[0] != "" {
			common := l[2]
			if !filepath.IsAbs(common) {
				common = filepath.Join(dir, common)
			}
			root, err := fsx.Real(l[0])
			if err != nil {
				return nil, err
			}
			return &Repo{Root: root, IsGit: true, gitDir: l[1], objects: filepath.Join(common, "objects")}, nil
		}
	}
	home, _ := os.UserHomeDir()
	home, _ = fsx.Real(home)
	for d := dir; d != home && d != filepath.Dir(d); d = filepath.Dir(d) {
		for _, m := range manifests {
			if _, err := os.Stat(filepath.Join(d, m)); err == nil {
				return &Repo{Root: d}, nil
			}
		}
	}
	return nil, ErrNoProject
}

// Open prepares the private storage used for snapshots.
func (r *Repo) Open(private string) error {
	r.private = private
	if err := os.MkdirAll(filepath.Join(private, "objects"), 0o700); err != nil {
		return err
	}
	if r.IsGit {
		return nil
	}
	r.gitDir = filepath.Join(private, "shadow.git")
	if _, err := os.Stat(filepath.Join(r.gitDir, "HEAD")); err == nil {
		return nil
	}
	cmd := exec.Command("git", "init", "-q", "--bare", "--template=", r.gitDir)
	cmd.Env = cleanEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v: %s", err, bytes.TrimSpace(out))
	}
	info := filepath.Join(r.gitDir, "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	ignore := append(slices.Clone(dependencyDirs), outputDirs...)
	ignore = append(ignore, ".env", ".env.*", "*.log", "*.pyc", ".DS_Store")
	return os.WriteFile(filepath.Join(info, "exclude"), []byte(strings.Join(ignore, "\n")+"\n"), 0o600)
}

func cleanEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_SSL") && !strings.HasPrefix(kv, "GIT_CONFIG")
	})
	return append(env, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0")
}

func (r *Repo) command(args ...string) *exec.Cmd {
	base := []string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "core.safecrlf=false",
		"-c", "core.quotePath=false", "-c", "core.bare=false", "-c", "advice.addEmbeddedRepo=false",
		"-c", "core.longpaths=true"} // without it, Git on Windows leaves out files with long paths
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Dir = r.Root
	cmd.Env = append(cleanEnv(),
		"GIT_DIR="+r.gitDir,
		"GIT_WORK_TREE="+r.Root,
		"GIT_INDEX_FILE="+filepath.Join(r.private, "index"),
		"GIT_OBJECT_DIRECTORY="+filepath.Join(r.private, "objects"),
	)
	if r.objects != "" {
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+quoteAlternate(r.objects))
	}
	return cmd
}

// quoteAlternate protects paths that contain the list separator.
func quoteAlternate(p string) string {
	if strings.ContainsAny(p, ":\"\\") {
		return strconv.Quote(p)
	}
	return p
}

func (r *Repo) run(stdin []byte, args ...string) ([]byte, error) {
	cmd := r.command(args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		return out.Bytes(), fmt.Errorf("git %s: %v: %s", args[0], err, msg)
	}
	return out.Bytes(), nil
}

// Snapshot records the current content of every file that belongs to the
// project, committed or not, and returns the ID of the resulting tree.
func (r *Repo) Snapshot() (string, error) {
	if r.IsGit {
		// Starting from the user's index lets Git skip files it knows are clean.
		if err := copyFile(filepath.Join(r.gitDir, "index"), filepath.Join(r.private, "index")); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	if _, err := r.run(nil, "add", "-u", "--ignore-errors", "--", "."); err != nil && r.hasIndex() {
		return "", err
	}
	out, err := r.run(nil, "ls-files", "-o", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	var add bytes.Buffer
	n := 0
	for _, p := range splitNul(out) {
		if n >= maxUntrackedFiles {
			break
		}
		if strings.HasSuffix(p, "/") || InDir(p, neverSource) || LooksSecret(p) {
			continue
		}
		fi, err := os.Lstat(filepath.Join(r.Root, p))
		if err != nil || fi.Size() > MaxUntracked || !(fi.Mode().IsRegular() || fi.Mode()&os.ModeSymlink != 0) {
			continue
		}
		add.WriteString(p)
		add.WriteByte(0)
		n++
	}
	if n > 0 {
		if _, err := r.run(add.Bytes(), "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
			return "", err
		}
	}
	out, err = r.run(nil, "write-tree", "--missing-ok")
	return strings.TrimSpace(string(out)), err
}

// LinksAreFiles reports whether Git writes a symbolic link as a file that has
// its target in it, as it does on Windows without the privilege to make links.
func (r *Repo) LinksAreFiles() bool {
	out, _ := r.run(nil, "config", "--type=bool", "--get", "core.symlinks")
	return strings.TrimSpace(string(out)) == "false"
}

func (r *Repo) hasIndex() bool {
	_, err := os.Stat(filepath.Join(r.private, "index"))
	return err == nil
}

// Change is one file that differs between two trees.
type Change struct {
	Path, OldPath    string // they differ only for renames
	OldSHA, NewSHA   string // "" when the file does not exist on that side
	OldMode, NewMode string
}

// Submodule reports whether the change is a moved submodule pointer.
func (c Change) Submodule() bool { return c.OldMode == "160000" || c.NewMode == "160000" }

// Diff lists the files that differ between two trees or commits.
func (r *Repo) Diff(from, to string) ([]Change, error) {
	out, err := r.run(nil, "diff-tree", "-r", "-z", "-M", "--raw", "--no-commit-id", from+"^{tree}", to+"^{tree}")
	if err != nil {
		return nil, err
	}
	var changes []Change
	f := splitNul(out)
	for i := 0; i < len(f); {
		meta := strings.Fields(strings.TrimPrefix(f[i], ":"))
		if len(meta) != 5 || i+1 >= len(f) {
			return nil, fmt.Errorf("unexpected diff-tree output %q", f[i])
		}
		c := Change{OldMode: meta[0], NewMode: meta[1], OldSHA: meta[2], NewSHA: meta[3], OldPath: f[i+1], Path: f[i+1]}
		i += 2
		if meta[4][0] == 'R' || meta[4][0] == 'C' {
			c.Path = f[i]
			i++
		}
		if meta[4][0] == 'A' {
			c.OldSHA = ""
		}
		if meta[4][0] == 'D' {
			c.NewSHA = ""
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// Blobs reads the content of many objects at once.
func (r *Repo) Blobs(shas []string) (map[string][]byte, error) {
	res := map[string][]byte{}
	if len(shas) == 0 {
		return res, nil
	}
	cmd := r.command("cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer cmd.Wait()
	rd := bufio.NewReader(stdout)
	for range shas {
		head, err := rd.ReadString('\n')
		if err != nil {
			return nil, err
		}
		f := strings.Fields(head)
		if len(f) == 2 { // "<sha> missing": the commit was garbage collected
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected cat-file output %q", head)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, err
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(rd, b); err != nil {
			return nil, err
		}
		if _, err := rd.Discard(1); err != nil {
			return nil, err
		}
		res[f[0]] = b
	}
	return res, nil
}

// Filtered reads one object the way a checkout would write it, for LFS files.
func (r *Repo) Filtered(sha, path string) ([]byte, error) {
	return r.run(nil, "cat-file", "--filters", "--path="+path, sha)
}

// Files lists every path in the last snapshot.
func (r *Repo) Files() ([]string, error) {
	out, err := r.run(nil, "ls-files", "-z")
	return slices.Compact(splitNul(out)), err
}

// Ignored lists what is not part of the last snapshot. Directories end in "/"
// and are not entered; nothing is listed twice.
func (r *Repo) Ignored() ([]string, error) {
	var paths []string
	for _, args := range [][]string{
		{"ls-files", "-o", "-i", "--exclude-standard", "--directory", "-z"},
		// Not ignored, but deliberately left out of the snapshot.
		{"ls-files", "-o", "--exclude-standard", "--directory", "-z"},
	} {
		out, err := r.run(nil, args...)
		if err != nil {
			return nil, err
		}
		paths = append(paths, splitNul(out)...)
	}
	files, err := r.Files()
	if err != nil {
		return nil, err
	}
	return tidy(paths, files), nil
}

// tidy replaces paths inside installed dependencies by the directory as a
// whole. Git lists such paths one by one when the directory contains a
// .gitignore of its own, as Python virtual environments do.
func tidy(paths, tracked []string) []string {
	hasTracked := map[string]bool{}
	for _, f := range tracked {
		for d := path.Dir(f); d != "." && !hasTracked[d]; d = path.Dir(d) {
			hasTracked[d] = true
		}
	}
	for i, p := range paths {
		for j := range p {
			if p[j] == '/' && IsDependencyDir(p[:j]) && !hasTracked[p[:j]] {
				paths[i] = p[:j+1]
				break
			}
		}
	}
	slices.Sort(paths) // a directory sorts right before everything inside it
	var out []string
	for _, p := range paths {
		if n := len(out); n > 0 && (out[n-1] == p || strings.HasSuffix(out[n-1], "/") && strings.HasPrefix(p, out[n-1])) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// Commit describes one commit.
type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Time    int64  `json:"time"`
}

const commitFormat = "--format=%h%x00%s%x00%an%x00%ct"

func parseCommit(out []byte) (Commit, bool) {
	f := strings.Split(strings.TrimRight(string(out), "\n"), "\x00")
	if len(f) != 4 {
		return Commit{}, false
	}
	t, _ := strconv.ParseInt(f[3], 10, 64)
	return Commit{f[0], f[1], f[2], t}, true
}

// Resolve looks up a commit by any name Git understands.
func (r *Repo) Resolve(ref string) (Commit, bool) {
	if !r.IsGit || strings.HasPrefix(ref, "-") {
		return Commit{}, false
	}
	out, err := r.run(nil, "log", "-1", commitFormat, ref, "--")
	if err != nil {
		return Commit{}, false
	}
	return parseCommit(out)
}

// Shallow reports whether the repository is missing older commits.
func (r *Repo) Shallow() bool {
	out, err := r.run(nil, "rev-parse", "--is-shallow-repository")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// SameTree reports whether two trees or commits have identical content.
func (r *Repo) SameTree(a, b string) bool {
	out, err := r.run(nil, "rev-parse", a+"^{tree}", b+"^{tree}")
	f := strings.Fields(string(out))
	return err == nil && len(f) == 2 && f[0] == f[1]
}

// Between lists the first-parent commits after from up to and including to,
// oldest first. ok is false when from is not an ancestor of to.
func (r *Repo) Between(from, to string) (cs []Commit, ok bool) {
	if _, err := r.run(nil, "merge-base", "--is-ancestor", from, to); err != nil {
		return nil, false
	}
	out, err := r.run(nil, "log", "--first-parent", "--reverse", commitFormat, from+".."+to, "--")
	if err != nil {
		return nil, false
	}
	for l := range strings.Lines(string(out)) {
		if c, ok := parseCommit([]byte(l)); ok {
			cs = append(cs, c)
		}
	}
	return cs, true
}

// Sweep deletes private objects that none of the given trees need.
func (r *Repo) Sweep(keep []string) error {
	live := map[string]bool{}
	for _, t := range keep {
		out, err := r.run(nil, "ls-tree", "-r", "-t", "-z", t)
		if err != nil {
			return err
		}
		live[t] = true
		for _, l := range splitNul(out) {
			if f := strings.Fields(l); len(f) >= 3 {
				live[f[2]] = true
			}
		}
	}
	dir := filepath.Join(r.private, "objects")
	fans, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, fan := range fans {
		if len(fan.Name()) != 2 {
			continue
		}
		files, _ := os.ReadDir(filepath.Join(dir, fan.Name()))
		for _, f := range files {
			if !live[fan.Name()+f.Name()] {
				os.Remove(filepath.Join(dir, fan.Name(), f.Name()))
			}
		}
	}
	return nil
}

func splitNul(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

// copyFile keeps the time of the file. Git rechecks what has changed since it
// wrote its index, and takes the time of the file for that moment.
func copyFile(from, to string) error {
	fi, err := os.Stat(from)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	tmp := to + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
		return err
	}
	return fsx.Retry(func() error { return os.Rename(tmp, to) })
}
