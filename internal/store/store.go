// Package store keeps what wynot remembers between runs, under the user's data
// directory. Everything is readable by the user only.
package store

import (
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/FrancescoPazz/wynot/internal/fsx"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/state"
)

const maxEntries = 60 // commands remembered per project

// ErrBusy means another wynot is at work in the same project.
var ErrBusy = errors.New("another wynot is running in this project")

// Dir is where everything lives.
func Dir() (string, error) {
	if d := os.Getenv("WYNOT_HOME"); d != "" {
		return filepath.Abs(d)
	}
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "wynot"), nil
	}
	if runtime.GOOS == "windows" {
		local, err := os.UserCacheDir() // %LOCALAPPDATA%
		return filepath.Join(local, "wynot"), err
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "wynot"), err
}

// Entry is what is known about one command in one directory.
type Entry struct {
	Command string `json:"command"` // as typed, for display and for running it again
	Shell   string `json:"shell,omitempty"`
	Dir     string `json:"dir"`              // relative to the project
	Masked  bool   `json:"masked,omitempty"` // it contained a secret that was not stored

	Passes   int       `json:"passes"`
	GoodAt   time.Time `json:"good_at,omitzero"`
	Good     string    `json:"good,omitempty"` // state file of the last pass
	GoodTree string    `json:"good_tree,omitempty"`

	Failing bool      `json:"failing"`
	BrokeAt time.Time `json:"broke_at,omitzero"` // first failure after the last pass
	Bad     string    `json:"bad,omitempty"`
	BadTree string    `json:"bad_tree,omitempty"`
	LastAt  time.Time `json:"last_at"`
}

// Project is the storage of one project.
type Project struct {
	dir     string
	Key     []byte
	Entries map[string]*Entry
}

// OpenProject opens the storage for a repository and prepares the repository
// for snapshots. The caller must call the returned function when done.
func OpenProject(r *gitx.Repo) (*Project, func(), error) {
	base, err := Dir()
	if err != nil {
		return nil, nil, err
	}
	sum := sha256.Sum256([]byte(r.Root))
	p := &Project{dir: filepath.Join(base, "projects", hex.EncodeToString(sum[:8]))}
	if err := fsx.MkdirPrivate(filepath.Join(p.dir, "states")); err != nil {
		return nil, nil, err
	}
	if p.Key, err = key(base); err != nil {
		return nil, nil, err
	}
	lock, err := os.OpenFile(filepath.Join(p.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, nil, err
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		err := tryLock(lock)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			lock.Close()
			return nil, nil, ErrBusy
		}
	}
	if err := r.Open(p.dir); err != nil {
		lock.Close()
		return nil, nil, err
	}
	os.WriteFile(filepath.Join(p.dir, "root"), []byte(r.Root+"\n"), 0o600)
	p.load()
	return p, func() { lock.Close() }, nil
}

// Peek reads what is known about a project without locking or creating anything.
func Peek(root string) *Project {
	base, err := Dir()
	if err != nil {
		return nil
	}
	sum := sha256.Sum256([]byte(root))
	p := &Project{dir: filepath.Join(base, "projects", hex.EncodeToString(sum[:8]))}
	p.load()
	return p
}

func (p *Project) load() {
	p.Entries = map[string]*Entry{}
	b, err := os.ReadFile(filepath.Join(p.dir, "history.json"))
	if err == nil {
		json.Unmarshal(b, &p.Entries) // a damaged history is the same as none
	}
	if p.Entries == nil {
		p.Entries = map[string]*Entry{}
	}
}

// key returns the random key that makes stored hashes useless to anyone else.
func key(base string) ([]byte, error) {
	f := filepath.Join(base, "key")
	if b, err := os.ReadFile(f); err == nil && len(b) == 32 {
		return b, nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	tmp := f + "." + hex.EncodeToString(b[:4])
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	// Link fails if another process got here first; then its key is the key.
	if err := os.Link(tmp, f); err != nil && !os.IsExist(err) {
		return nil, err
	}
	b, err := os.ReadFile(f)
	if err == nil && len(b) != 32 {
		err = errors.New("damaged key file " + f)
	}
	return b, err
}

// Record stores the outcome of a command together with the state it ran in.
func (p *Project) Record(id string, e Entry, passed bool, s *state.State) error {
	cur := p.Entries[id]
	if cur == nil {
		cur = &Entry{}
		p.Entries[id] = cur
	}
	cur.Command, cur.Shell, cur.Dir, cur.Masked, cur.LastAt = e.Command, e.Shell, e.Dir, e.Masked, time.Now()
	switch {
	case passed:
		f, err := p.saveState(s)
		if err != nil {
			return err
		}
		cur.Passes++
		cur.Good, cur.GoodTree, cur.GoodAt = f, s.Tree, s.Time
		cur.Failing, cur.Bad, cur.BadTree, cur.BrokeAt = false, "", "", time.Time{}
	case !cur.Failing:
		f, err := p.saveState(s)
		if err != nil {
			return err
		}
		cur.Failing, cur.Bad, cur.BadTree, cur.BrokeAt = true, f, s.Tree, s.Time
	}
	return p.save()
}

func (p *Project) save() error {
	ids := make([]string, 0, len(p.Entries))
	for id := range p.Entries {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return p.Entries[b].LastAt.Compare(p.Entries[a].LastAt) })
	for _, id := range ids[min(len(ids), maxEntries):] {
		delete(p.Entries, id)
	}
	b, err := json.MarshalIndent(p.Entries, "", " ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(p.dir, "history.json"), b)
}

func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return fsx.Retry(func() error { return os.Rename(tmp, path) })
}

func (p *Project) saveState(s *state.State) (string, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	name := hex.EncodeToString(sum[:12])
	f, err := os.OpenFile(filepath.Join(p.dir, "states", name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	z := gzip.NewWriter(f)
	if _, err := z.Write(b); err != nil {
		return "", err
	}
	return name, z.Close()
}

// State loads a stored state.
func (p *Project) State(name string) (*state.State, error) {
	if name == "" {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(filepath.Join(p.dir, "states", name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var s state.State
	return &s, json.NewDecoder(z).Decode(&s)
}

// LastFailure returns the command that failed most recently and has not
// passed since.
func (p *Project) LastFailure() (id string, e *Entry) {
	for k, x := range p.Entries {
		if x.Failing && (e == nil || x.LastAt.After(e.LastAt)) {
			id, e = k, x
		}
	}
	return
}

// Clean removes states and file contents that no entry refers to any more.
// It does nothing until enough of them have piled up.
func (p *Project) Clean(r *gitx.Repo) error {
	states, err := os.ReadDir(filepath.Join(p.dir, "states"))
	if err != nil || len(states) < 3*maxEntries {
		return err
	}
	used := map[string]bool{}
	var trees []string
	for _, e := range p.Entries {
		used[e.Good], used[e.Bad] = true, true
		for _, t := range []string{e.GoodTree, e.BadTree} {
			if t != "" {
				trees = append(trees, t)
			}
		}
	}
	if err := r.Sweep(trees); err != nil {
		return err
	}
	for _, s := range states {
		if !used[s.Name()] {
			os.Remove(filepath.Join(p.dir, "states", s.Name()))
		}
	}
	return nil
}

// Undo is a change that "wynot undo" can take back, and back again.
type Undo struct {
	Root  string     `json:"root"`
	Files []UndoFile `json:"files"`
}

// UndoFile replaces the content of one file. Nil means the file is absent.
type UndoFile struct {
	Path string  `json:"path"`
	From *string `json:"from"` // hash of the content that must be there
	To   []byte  `json:"to"`
	Gone bool    `json:"gone"` // delete the file instead
	Mode uint32  `json:"mode"`
}

// SaveUndo remembers the change that was just found.
func (p *Project) SaveUndo(u *Undo) error {
	f := filepath.Join(p.dir, "undo.json")
	if u == nil {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return writeFile(f, b)
}

// LoadUndo returns the last change found, or nil.
func (p *Project) LoadUndo() (*Undo, error) {
	b, err := os.ReadFile(filepath.Join(p.dir, "undo.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var u Undo
	return &u, json.Unmarshal(b, &u)
}

// Forget deletes everything known about this project.
func (p *Project) Forget() error { return fsx.Retry(func() error { return os.RemoveAll(p.dir) }) }

// ForgetAll deletes everything wynot has ever stored.
func ForgetAll() error {
	d, err := Dir()
	if err != nil {
		return err
	}
	for _, sub := range []string{"projects", "key"} {
		if err := fsx.Retry(func() error { return os.RemoveAll(filepath.Join(d, sub)) }); err != nil {
			return err
		}
	}
	return nil
}
