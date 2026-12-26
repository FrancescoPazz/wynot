package hunt

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/FrancescoPazz/wynot/internal/ddmin"
	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/linediff"
	"github.com/FrancescoPazz/wynot/internal/sandbox"
	"github.com/FrancescoPazz/wynot/internal/state"
)

// unit is one change that can be undone on its own.
type unit struct {
	env   *state.Change
	paths []string // whole files, when part is false

	part bool // only one hunk of paths[0]
	hunk linediff.Hunk

	line []int // where it was split off from: a position at every level
}

func (u unit) within(v unit) bool {
	return len(u.line) >= len(v.line) && slices.Equal(u.line[:len(v.line)], v.line)
}

// narrowing reduces the difference between two versions.
type narrowing struct {
	*hunter
	bad    version
	likely int                      // the first units are the ones worth looking at first
	oldFS  map[string]*sandbox.File // relative to now
	badFS  map[string]*sandbox.File // relative to now
	units  []unit
	inWay  map[string][]string // changed paths that cannot exist together with another one
}

func (h *hunter) newNarrowing(good, bad version, files bool, env []state.Change) (*narrowing, error) {
	s := &narrowing{hunter: h, bad: bad}
	var err error
	if s.oldFS, err = h.overlay(good); err != nil {
		return nil, err
	}
	if s.badFS, err = h.overlay(bad); err != nil {
		return nil, err
	}
	for i := range env {
		s.units = append(s.units, unit{env: &env[i]})
	}
	if !files {
		for i := range s.units {
			s.units[i].line = []int{i}
		}
		return s, nil
	}
	tree := bad.tree
	if tree == "" {
		tree = h.Now.Tree
	}
	changes, err := h.diff(good.tree, tree)
	if err != nil {
		return nil, err
	}
	changed := map[string][]string{}
	for _, c := range changes {
		for _, p := range []string{c.Path, c.OldPath} {
			if k := h.box.Key(p); !slices.Contains(changed[k], p) {
				changed[k] = append(changed[k], p)
			}
		}
	}
	s.inWay = map[string][]string{}
	for k, ps := range changed {
		for d := k; d != "."; d = path.Dir(d) {
			for _, q := range changed[d] { // a file or a link in one version, a directory in the other
				for _, p := range ps {
					if p != q {
						s.inWay[p], s.inWay[q] = append(s.inWay[p], q), append(s.inWay[q], p)
					}
				}
			}
		}
	}
	var fileUnits []unit
	for _, c := range changes {
		if c.Submodule() {
			continue
		}
		u := unit{paths: []string{c.Path}}
		if c.OldPath != c.Path {
			u.paths = append(u.paths, c.OldPath)
		}
		fileUnits = append(fileUnits, u)
	}
	// Neighbouring files stay together: they tend to depend on each other. New
	// files go last, since they did not exist when the command worked.
	rank := func(u unit) int {
		n := 4 * class(u.paths[0])
		if n == source && !mentioned(u.paths[0], h.output) {
			n += 2
		}
		if len(u.paths) == 1 && s.content(s.oldFS, u.paths[0]) == nil {
			n++
		}
		return n
	}
	slices.SortStableFunc(fileUnits, func(a, b unit) int { return rank(a) - rank(b) })
	s.units = append(s.units, fileUnits...)
	for i := range s.units {
		s.units[i].line = []int{i}
	}
	return s, nil
}

func (s *narrowing) content(fs map[string]*sandbox.File, p string) *sandbox.File {
	if f, ok := fs[p]; ok {
		return f
	}
	f, _ := s.box.Read(p)
	return f
}

// config is the bad version with some units undone.
func (s *narrowing) config(undone []unit) config {
	var env []state.Change
	parts := map[string][]linediff.Hunk{}
	for _, u := range undone {
		if u.env != nil {
			env = append(env, *u.env)
		} else if u.part {
			parts[u.paths[0]] = append(parts[u.paths[0]], u.hunk)
		}
	}
	c := s.undo(s.badFS, env)
	for _, u := range undone {
		if u.env == nil && !u.part {
			for _, p := range u.paths {
				s.put(c.files, p)
			}
		}
	}
	for p, hunks := range parts {
		bad := s.content(s.badFS, p)
		slices.SortStableFunc(hunks, func(a, b linediff.Hunk) int {
			return cmp.Or(a.NewStart-b.NewStart, a.OldStart-b.OldStart)
		})
		data := linediff.Undo(linediff.Lines(bad.Data), hunks, func(int) bool { return true })
		c.files[p] = &sandbox.File{Data: data, Mode: bad.Mode}
	}
	return c
}

// put adds the good version of a path to files, and takes away what is in its way.
func (s *narrowing) put(files map[string]*sandbox.File, p string) {
	f := s.content(s.oldFS, p)
	files[p] = f
	if f != nil {
		for _, other := range s.inWay[p] {
			files[other] = nil
		}
	}
}

// narrow reduces the units to a minimal set, in ever smaller pieces: files,
// blocks of lines, lines. Undoing all units is known to work.
func (s *narrowing) narrow(ctx context.Context) error {
	all := s.units
	iso := ddmin.Isolation[unit]{Split: s.split, Probe: s.try(ctx)}
	found, err := iso.Run(s.tiers())
	s.units = iso.Best
	if err != nil {
		if len(iso.Best) == len(all) && len(iso.Rest) > 0 {
			s.units = iso.Rest // not proven, but the rest has been cleared
		}
		return err
	}
	if !found {
		// No single change is to blame. Find the smallest group that is.
		if err := s.group(ctx, iso.Rest); err != nil {
			return err
		}
	}
	return s.singleLine(ctx)
}

// tiers groups the units: source files first, those that the error message
// mentions ahead of the others, then tests, then documentation and data.
func (s *narrowing) tiers() [][][]unit {
	var named, src, test, rest []unit
	for _, u := range s.units {
		switch {
		case u.env != nil:
			src = append(src, u)
		case class(u.paths[0]) == tests:
			test = append(test, u)
		case class(u.paths[0]) == prose:
			rest = append(rest, u)
		case mentioned(u.paths[0], s.output):
			named = append(named, u)
		default:
			src = append(src, u)
		}
	}
	return [][][]unit{{named, src}, {test}, {rest}}
}

func (s *narrowing) try(ctx context.Context) func(undone, suspects, frame []unit) (ddmin.Outcome, error) {
	return func(undone, suspects, frame []unit) (ddmin.Outcome, error) {
		return s.probe(ctx, s.config(undone), s.rep.Undoing(len(frame), cells(suspects, frame), cells(undone, frame), what(undone)))
	}
}

// cells maps units to positions in the frame they were split off from.
func cells(us, frame []unit) []int {
	var out []int
	for i, f := range frame {
		if slices.ContainsFunc(us, func(u unit) bool { return u.within(f) }) {
			out = append(out, i)
		}
	}
	return out
}

// what names some units in a few words: "3 files", "1 edit in main.go".
func what(us []unit) string {
	files, edits, vars := 0, 0, 0
	paths := map[string]bool{}
	for _, u := range us {
		switch {
		case u.env != nil:
			vars++
		case u.part:
			edits++
			paths[u.paths[0]] = true
		default:
			files++
			paths[u.paths[0]] = true
		}
	}
	count := func(n int, noun string) string {
		if n == 1 {
			return "1 " + noun
		}
		return fmt.Sprintf("%d %ss", n, noun)
	}
	switch {
	case vars == len(us):
		return count(vars, "variable")
	case edits == len(us) && len(paths) == 1:
		return count(edits, "edit") + " in " + path.Base(us[0].paths[0])
	case edits == len(us):
		return count(edits, "edit")
	case files == 1 && len(us) == 1:
		return path.Base(us[0].paths[0])
	case files == len(us):
		return count(files, "file")
	}
	return count(len(us), "change")
}

// group runs the classic algorithm on the units that could not be cleared if
// undoing them is enough, and on everything that is known to work otherwise.
func (s *narrowing) group(ctx context.Context, rest []unit) error {
	if len(rest) > 0 && len(rest) < len(s.units) || len(rest) > 1 && rest[0].part {
		o, err := s.try(ctx)(rest, rest, rest)
		if err != nil {
			return err
		}
		if o == ddmin.Passes {
			s.units = rest
		}
	}
	for {
		if err := s.reduce(ctx); err != nil {
			return err
		}
		var finer []unit
		for _, u := range s.units {
			if parts := s.split(u); len(parts) > 0 {
				finer = append(finer, parts...)
			} else {
				finer = append(finer, u)
			}
		}
		if len(finer) == len(s.units) {
			s.units = finer
			return nil
		}
		s.units = finer
	}
}

func (s *narrowing) reduce(ctx context.Context) error {
	frame := s.units
	pick := func(ids []int) []unit {
		var us []unit
		for _, i := range ids {
			us = append(us, frame[i])
		}
		return us
	}
	ids := make([]int, len(frame))
	for i := range ids {
		ids[i] = i
	}
	suspects := ids
	ids, err := ddmin.Minimize(ids, func(undone []int) (bool, error) {
		o, err := s.probe(ctx, s.config(pick(undone)), s.rep.Undoing(len(frame), suspects, undone, what(pick(undone))))
		if o == ddmin.Passes {
			suspects = undone
		}
		return o == ddmin.Passes, err
	})
	slices.Sort(ids)
	s.units = pick(ids)
	return err
}

// split breaks a file into blocks of changed lines, and a block in which lines
// were replaced one for one into single lines.
func (s *narrowing) split(u unit) []unit {
	if u.env != nil || len(u.paths) != 1 {
		return nil
	}
	var hunks []linediff.Hunk
	if u.part {
		if hunks = linediff.Refine([]linediff.Hunk{u.hunk}); len(hunks) < 2 {
			return nil
		}
	} else {
		old, bad := s.content(s.oldFS, u.paths[0]), s.content(s.badFS, u.paths[0])
		if old == nil || bad == nil || old.Mode != bad.Mode || old.Mode&fs.ModeSymlink != 0 ||
			linediff.IsBinary(old.Data) || linediff.IsBinary(bad.Data) {
			return nil
		}
		hunks, _ = linediff.Diff(linediff.Lines(old.Data), linediff.Lines(bad.Data))
	}
	var us []unit
	for i, k := range hunks {
		us = append(us, unit{paths: u.paths, part: true, hunk: k, line: append(slices.Clone(u.line), i)})
	}
	return us
}

// Blocks of this size are worth narrowing down to a single line. Smaller ones
// are easier to understand as a whole, larger ones would take too long.
const minBlock, maxBlock = 12, 60

// singleLine tries to explain a larger block of added or removed lines by just
// one of them. Half a block is rarely valid code, so often there is none.
func (s *narrowing) singleLine(ctx context.Context) error {
	if len(s.units) != 1 || !s.units[0].part {
		return nil
	}
	whole := s.units
	k := whole[0].hunk
	n := len(k.Old) + len(k.New)
	if (len(k.Old) > 0 && len(k.New) > 0) || n < minBlock || n > maxBlock {
		return nil
	}
	var lines []unit
	for i := range k.New {
		lines = append(lines, unit{paths: whole[0].paths, part: true, hunk: linediff.Hunk{OldStart: k.OldStart, NewStart: k.NewStart + i, New: k.New[i : i+1]}})
	}
	for i := range k.Old {
		lines = append(lines, unit{paths: whole[0].paths, part: true, hunk: linediff.Hunk{OldStart: k.OldStart + i, NewStart: k.NewStart, Old: k.Old[i : i+1]}})
	}
	for i := range lines {
		lines[i].line = []int{i}
	}
	limit := s.MaxRuns
	s.MaxRuns = min(limit, s.runs+30)
	iso := ddmin.Isolation[unit]{Split: func(unit) []unit { return nil }, Probe: s.try(ctx)}
	found, err := iso.Run([][][]unit{{lines}})
	s.MaxRuns = limit
	if found {
		s.units = iso.Best
	}
	if errors.Is(err, ddmin.ErrBudget) {
		err = nil // the block itself is already an answer
	}
	return err
}

// culprits describes the remaining units for people.
func (s *narrowing) culprits() []Culprit {
	var out []Culprit
	units := slices.Clone(s.units)
	slices.SortStableFunc(units, func(a, b unit) int {
		if !a.part || !b.part {
			return 0
		}
		return cmp.Or(strings.Compare(a.paths[0], b.paths[0]), a.hunk.NewStart-b.hunk.NewStart)
	})
	for _, u := range units {
		var commit *gitx.Commit
		pending := false
		if v, ok := s.origin(u); ok && u.env == nil {
			commit, pending = v.commit, v.tree == ""
		}
		switch {
		case u.env != nil:
			out = append(out, Culprit{Kind: string(u.env.Kind), Path: u.env.File, Name: u.env.Name, Detail: u.env.Detail})
			continue
		case u.part:
			line := u.hunk.NewStart
			if at, ok := s.position(u); ok {
				line = at
			}
			c := Culprit{Kind: "lines", Path: u.paths[0], Line: line + 1, Removed: chomp(u.hunk.Old), Added: chomp(u.hunk.New), Commit: commit, Pending: pending}
			if n := len(out); n > 0 && out[n-1].Kind == "lines" && out[n-1].Path == c.Path && out[n-1].Line+max(len(out[n-1].Added), 0) == c.Line &&
				len(c.Added) > 0 && len(out[n-1].Added) > 0 && sameCommit(out[n-1].Commit, commit) {
				out[n-1].Added = append(out[n-1].Added, c.Added...)
				out[n-1].Removed = append(out[n-1].Removed, c.Removed...)
				continue
			}
			out = append(out, c)
		default:
			c := Culprit{Kind: "file", Path: u.paths[0], Detail: "changed", Commit: commit, Pending: pending}
			old, bad := s.content(s.oldFS, u.paths[0]), s.content(s.badFS, u.paths[0])
			switch {
			case len(u.paths) == 2:
				c.Detail = "was renamed from " + u.paths[1]
			case old == nil:
				c.Detail = "is new"
			case bad == nil && slices.ContainsFunc(s.inWay[u.paths[0]], func(p string) bool { return len(p) > len(u.paths[0]) }):
				c.Detail = "is a directory now"
			case bad == nil:
				c.Detail = "was deleted"
			case old.Mode != bad.Mode:
				c.Detail = "has different permissions"
			}
			out = append(out, c)
		}
	}
	return out
}

func sameCommit(a, b *gitx.Commit) bool {
	return a == b || a != nil && b != nil && a.SHA == b.SHA
}

// origin finds the version that introduced a change. Usually there is only one
// candidate, but some commits may have been impossible to test.
func (s *narrowing) origin(u unit) (version, bool) {
	for i := 1; i < len(s.span); i++ {
		if i == len(s.span)-1 && i == 1 {
			return s.span[i], true
		}
		files, err := s.overlay(s.span[i])
		if err != nil {
			return version{}, false
		}
		if s.present(u, files) {
			return s.span[i], true
		}
	}
	return version{}, false
}

// present reports whether a version already contains a change.
func (s *narrowing) present(u unit, files map[string]*sandbox.File) bool {
	if u.env != nil {
		return false
	}
	f, bad := s.content(files, u.paths[0]), s.content(s.badFS, u.paths[0])
	if !u.part || f == nil {
		return f.Equal(bad)
	}
	if len(u.hunk.New) > 0 {
		return strings.Contains(string(f.Data), strings.Join(u.hunk.New, ""))
	}
	return !strings.Contains(string(f.Data), strings.Join(u.hunk.Old, ""))
}

func chomp(ls []string) []string {
	var out []string
	for _, l := range ls {
		for len(l) > 0 && (l[len(l)-1] == '\n' || l[len(l)-1] == '\r') {
			l = l[:len(l)-1]
		}
		out = append(out, l)
	}
	return out
}

// position finds where a block of the bad version is in the current file. It
// fails when the lines have been edited since.
func (s *narrowing) position(u unit) (line int, ok bool) {
	p := u.paths[0]
	bad := s.content(s.badFS, p)
	now, err := s.box.Read(p)
	if err != nil || now == nil || bad == nil {
		return 0, false
	}
	hunks, ok := linediff.Diff(linediff.Lines(bad.Data), linediff.Lines(now.Data))
	if !ok {
		return 0, false
	}
	start, end := u.hunk.NewStart, u.hunk.NewStart+len(u.hunk.New)
	shift := 0
	for _, k := range hunks {
		kEnd := k.OldStart + len(k.Old)
		if kEnd < start || (kEnd == start && start < end) {
			shift += len(k.New) - len(k.Old)
		} else if k.OldStart < end || (k.OldStart <= end && start == end) {
			return 0, false
		}
	}
	return start + shift, true
}

// translate undoes the culprits in the project as it is now.
func (s *narrowing) translate() (map[string]*sandbox.File, bool) {
	parts := map[string][]linediff.Hunk{}
	out := map[string]*sandbox.File{}
	for _, u := range s.units {
		switch {
		case u.env != nil:
			return nil, false
		case u.part:
			at, ok := s.position(u)
			if !ok {
				return nil, false
			}
			k := u.hunk
			k.NewStart = at
			parts[u.paths[0]] = append(parts[u.paths[0]], k)
		default:
			for _, p := range u.paths {
				if _, changed := s.badFS[p]; changed {
					return nil, false // edited again later
				}
				s.put(out, p)
			}
		}
	}
	for p := range s.badFS {
		for q, f := range out {
			if f != nil && p != q && s.box.Clash(p, q) {
				if now, _ := s.box.Read(p); now != nil {
					return nil, false // something else is there now
				}
			}
		}
	}
	for p, hunks := range parts {
		now, err := s.box.Read(p)
		if err != nil || now == nil {
			return nil, false
		}
		data := linediff.Undo(linediff.Lines(now.Data), hunks, func(int) bool { return true })
		out[p] = &sandbox.File{Data: data, Mode: now.Mode}
	}
	return out, true
}
